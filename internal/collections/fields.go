// Package collections holds collections: named sets of typed records for facts that need exact
// filters, counts and sums (docs/collections.md). A collection is a node of its own in the space tree
// (spaces.type 'collection') and takes its rights from there (internal/authz). Its schema is a field
// catalogue of its own, not a free JSON Schema, so that the server can tell for every change whether
// it only widens the schema or has to migrate the records. Every record keeps two parts: data, which
// always matches the current schema, and extra, which keeps what did not fit, so that nothing is lost
// and nothing is silently converted.
package collections

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// ErrInvalid marks input the caller can correct; the message says what is wrong.
var ErrInvalid = errors.New("invalid input")

func invalid(format string, a ...any) error {
	return errors.Join(ErrInvalid, fmt.Errorf(format, a...))
}

// Field types.
const (
	TypeText    = "text"
	TypeInteger = "integer"
	TypeNumber  = "number" // an exact decimal
	TypeDate    = "date"   // YYYY-MM-DD
	TypeBoolean = "boolean"
	TypeChoice  = "choice" // one of a fixed list of values
	TypeList    = "list"   // a list of texts
)

var fieldTypes = []string{TypeText, TypeInteger, TypeNumber, TypeDate, TypeBoolean, TypeChoice, TypeList}

// Steps that normalize a key value (see Field.Normalize).
const (
	NormTrim         = "trim"          // white space at both ends removed, runs inside collapsed
	NormCase         = "case"          // upper and lower case are the same
	NormUnicode      = "unicode"       // compatible Unicode forms are the same (NFKC)
	NormSeparators   = "separators"    // spaces, '-', '.', '/', '_' are removed
	NormLeadingZeros = "leading_zeros" // leading zeros of every run of digits are removed
)

var normSteps = []string{NormTrim, NormCase, NormUnicode, NormSeparators, NormLeadingZeros}

// Limits of a schema and its values.
const (
	MaxFields         = 300
	MaxKeyFields      = 3
	MaxCompareFields  = 5
	MaxChoices        = 500
	MaxChoiceLen      = 200
	DefaultTextLength = 20000
	MaxTextLength     = 200000
	MaxListItems      = 1000
	MaxListItemLen    = 1000
	MaxObjectBytes    = 256 << 10
	maxDescription    = 2000
	maxAliases        = 20
	maxDigits         = 30 // of an exact decimal
	maxSafeInteger    = 1<<53 - 1
)

var (
	nameRe   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	reserved = []string{"id", "key", "revision", "extra", "and", "or", "not", "created_at", "created_by", "updated_at", "updated_by"}
	dateRe   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	intRe    = regexp.MustCompile(`^[+-]?\d+$`)
	decRe    = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)$`)
)

// Field is one entry of the field catalogue.
type Field struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Required    bool   `json:"required,omitempty"`
	Description string `json:"description,omitempty"`
	// Unit names the unit or currency of a number ("EUR", "kg"); it is shown to assistants and
	// removed from imported values that carry it.
	Unit string `json:"unit,omitempty"`
	// Choices are the values of a choice field.
	Choices []string `json:"choices,omitempty"`
	// MaxLength limits a text (characters); 0 = DefaultTextLength.
	MaxLength int `json:"max_length,omitempty"`
	// DateFormats are the formats a date is read in by imports, e.g. "DD.MM.YYYY" (tokens YYYY, YY,
	// MM, M, DD, D); stored dates are always YYYY-MM-DD.
	DateFormats []string `json:"date_formats,omitempty"`
	// DecimalComma reads "1.234,56" in imports (comma as decimal separator).
	DecimalComma bool `json:"decimal_comma,omitempty"`
	// ListSeparator splits an imported cell into the items of a list; default ";".
	ListSeparator string `json:"list_separator,omitempty"`
	// Aliases are other column names that an import maps to this field.
	Aliases []string `json:"aliases,omitempty"`
	// Normalize lists the steps that normalize the value of a key field before it is compared.
	Normalize []string `json:"normalize,omitempty"`
	// AllowIBAN lets the values of a text field be IBANs. It needs the instance switch
	// collections.allow_iban_fields; card numbers and credentials are refused in any case.
	AllowIBAN bool `json:"allow_iban,omitempty"`
}

// Schema is the field catalogue of a collection with its key and compare fields.
type Schema struct {
	Fields []Field `json:"fields"`
	// Key lists the fields whose values identify a record (at most MaxKeyFields); empty = no key.
	Key []string `json:"key,omitempty"`
	// Compare lists the fields that point out likely duplicates when there is no key.
	Compare []string `json:"compare,omitempty"`
}

// Field returns the field with the name.
func (s Schema) Field(name string) (Field, bool) {
	for _, f := range s.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}

func (s Schema) isKey(name string) bool { return slices.Contains(s.Key, name) }

// Validate normalizes the schema and checks it. allowIBAN is the instance switch.
func (s *Schema) Validate(allowIBAN bool) error {
	if len(s.Fields) == 0 {
		return invalid("a collection needs at least one field")
	}
	if len(s.Fields) > MaxFields {
		return invalid("a collection has at most %d fields", MaxFields)
	}
	seen := map[string]bool{}
	for i := range s.Fields {
		f := &s.Fields[i]
		if err := f.validate(allowIBAN); err != nil {
			return err
		}
		if seen[f.Name] {
			return invalid("field %q appears twice", f.Name)
		}
		seen[f.Name] = true
	}
	s.Key = cleanNames(s.Key)
	s.Compare = cleanNames(s.Compare)
	if len(s.Key) > MaxKeyFields {
		return invalid("a key has at most %d fields", MaxKeyFields)
	}
	if len(s.Compare) > MaxCompareFields {
		return invalid("at most %d compare fields", MaxCompareFields)
	}
	for _, k := range s.Key {
		f, ok := s.Field(k)
		if !ok {
			return invalid("key field %q is not in the field list", k)
		}
		switch f.Type {
		case TypeText, TypeInteger, TypeDate, TypeChoice:
		default:
			return invalid("key field %q must be text, integer, date or choice", k)
		}
		if !f.Required {
			return invalid("key field %q must be required", k)
		}
	}
	for _, c := range s.Compare {
		f, ok := s.Field(c)
		if !ok {
			return invalid("compare field %q is not in the field list", c)
		}
		if f.Type == TypeList {
			return invalid("compare field %q cannot be a list", c)
		}
	}
	for _, f := range s.Fields {
		if len(f.Normalize) > 0 && !s.isKey(f.Name) {
			return invalid("field %q: normalize applies to key fields only", f.Name)
		}
	}
	return nil
}

func cleanNames(in []string) []string {
	out := make([]string, 0, len(in))
	for _, n := range in {
		n = strings.ToLower(strings.TrimSpace(n))
		if n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func (f *Field) validate(allowIBAN bool) error {
	f.Name = strings.ToLower(strings.TrimSpace(f.Name))
	f.Type = strings.ToLower(strings.TrimSpace(f.Type))
	if !nameRe.MatchString(f.Name) || slices.Contains(reserved, f.Name) {
		return invalid("field name %q: 1 to 63 characters from a-z, 0-9 and '_', starting with a letter; reserved are %s",
			f.Name, strings.Join(reserved, ", "))
	}
	if !slices.Contains(fieldTypes, f.Type) {
		return invalid("field %q: type must be one of %s", f.Name, strings.Join(fieldTypes, ", "))
	}
	f.Description = strings.TrimSpace(f.Description)
	if utf8.RuneCountInString(f.Description) > maxDescription {
		return invalid("field %q: the description has at most %d characters", f.Name, maxDescription)
	}
	f.Unit = strings.TrimSpace(f.Unit)
	if utf8.RuneCountInString(f.Unit) > 50 {
		return invalid("field %q: the unit has at most 50 characters", f.Name)
	}
	if f.Type == TypeChoice {
		if len(f.Choices) == 0 || len(f.Choices) > MaxChoices {
			return invalid("field %q: a choice field needs 1 to %d choices", f.Name, MaxChoices)
		}
		seen := map[string]bool{}
		for i, c := range f.Choices {
			c = strings.TrimSpace(c)
			if c == "" || utf8.RuneCountInString(c) > MaxChoiceLen || !utf8.ValidString(c) {
				return invalid("field %q: every choice needs 1 to %d characters", f.Name, MaxChoiceLen)
			}
			if seen[c] {
				return invalid("field %q: choice %q appears twice", f.Name, c)
			}
			seen[c] = true
			f.Choices[i] = c
		}
	} else if len(f.Choices) > 0 {
		return invalid("field %q: choices belong to choice fields only", f.Name)
	}
	if f.MaxLength < 0 || f.MaxLength > MaxTextLength {
		return invalid("field %q: max_length must be between 0 and %d", f.Name, MaxTextLength)
	}
	if f.MaxLength > 0 && f.Type != TypeText {
		return invalid("field %q: max_length belongs to text fields only", f.Name)
	}
	if len(f.DateFormats) > 0 {
		if f.Type != TypeDate {
			return invalid("field %q: date_formats belong to date fields only", f.Name)
		}
		for _, df := range f.DateFormats {
			if _, err := goLayout(df); err != nil {
				return invalid("field %q: %v", f.Name, err)
			}
		}
	}
	if f.DecimalComma && f.Type != TypeNumber && f.Type != TypeInteger {
		return invalid("field %q: decimal_comma belongs to number and integer fields only", f.Name)
	}
	if f.ListSeparator != "" && (f.Type != TypeList || utf8.RuneCountInString(f.ListSeparator) > 3) {
		return invalid("field %q: list_separator belongs to list fields and has at most 3 characters", f.Name)
	}
	if len(f.Aliases) > maxAliases {
		return invalid("field %q: at most %d aliases", f.Name, maxAliases)
	}
	for i, a := range f.Aliases {
		a = strings.TrimSpace(a)
		if a == "" || utf8.RuneCountInString(a) > 200 {
			return invalid("field %q: every alias needs 1 to 200 characters", f.Name)
		}
		f.Aliases[i] = a
	}
	for i, n := range f.Normalize {
		n = strings.ToLower(strings.TrimSpace(n))
		if !slices.Contains(normSteps, n) {
			return invalid("field %q: normalize steps are %s", f.Name, strings.Join(normSteps, ", "))
		}
		f.Normalize[i] = n
	}
	if f.AllowIBAN {
		if f.Type != TypeText {
			return invalid("field %q: allow_iban belongs to text fields only", f.Name)
		}
		if !allowIBAN {
			return invalid("field %q: IBAN fields are switched off on this instance (collections.allow_iban_fields)", f.Name)
		}
	}
	return nil
}

func (f Field) maxLength() int {
	if f.MaxLength > 0 {
		return f.MaxLength
	}
	return DefaultTextLength
}

// Check validates a value given as JSON (the strict path of write_objects) and returns it in the form
// it is stored in. Numbers may also come as decimal strings, so that large or exact values survive the
// JSON numbers of the clients. nil is not a value here: the caller decides what a missing value means.
func (f Field) Check(v any) (any, error) {
	switch f.Type {
	case TypeText:
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("expects text")
		}
		return s, f.checkText(s)
	case TypeInteger:
		n, err := canonicalNumber(v, true)
		if err != nil {
			return nil, fmt.Errorf("expects a whole number: %v", err)
		}
		return n, nil
	case TypeNumber:
		n, err := canonicalNumber(v, false)
		if err != nil {
			return nil, fmt.Errorf("expects a number: %v", err)
		}
		return n, nil
	case TypeDate:
		s, ok := v.(string)
		if !ok || !validDate(s) {
			return nil, fmt.Errorf("expects a date as YYYY-MM-DD")
		}
		return s, nil
	case TypeBoolean:
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("expects true or false")
		}
		return b, nil
	case TypeChoice:
		s, ok := v.(string)
		if !ok || !slices.Contains(f.Choices, s) {
			return nil, fmt.Errorf("expects one of: %s", strings.Join(f.Choices, ", "))
		}
		return s, nil
	case TypeList:
		items, ok := v.([]any)
		if !ok {
			if ss, ok2 := v.([]string); ok2 {
				items = make([]any, len(ss))
				for i, s := range ss {
					items[i] = s
				}
			} else {
				return nil, fmt.Errorf("expects a list of texts")
			}
		}
		if len(items) > MaxListItems {
			return nil, fmt.Errorf("a list has at most %d items", MaxListItems)
		}
		out := make([]any, 0, len(items))
		for _, it := range items {
			s, ok := it.(string)
			if !ok {
				return nil, fmt.Errorf("expects a list of texts")
			}
			if !utf8.ValidString(s) || strings.ContainsRune(s, 0) || utf8.RuneCountInString(s) > MaxListItemLen {
				return nil, fmt.Errorf("every item has at most %d characters", MaxListItemLen)
			}
			out = append(out, s)
		}
		return out, nil
	}
	return nil, fmt.Errorf("unknown type")
}

func (f Field) checkText(s string) error {
	if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return fmt.Errorf("contains invalid characters")
	}
	if utf8.RuneCountInString(s) > f.maxLength() {
		return fmt.Errorf("is longer than %d characters", f.maxLength())
	}
	return nil
}

// Convert reads a value from an import cell or from a lenient write: it accepts what Check accepts and,
// for text input, the usual ways of writing a value (decimal comma, date formats, yes/no, case of a
// choice, list separators). An empty text is no value (nil, nil). It never guesses: a number that could
// be read two ways, a date in an unknown format or an unknown choice is an error.
func (f Field) Convert(v any) (any, error) {
	if s, ok := v.(string); ok {
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, nil
		}
		return f.fromText(s)
	}
	return f.Check(v)
}

func (f Field) fromText(s string) (any, error) {
	switch f.Type {
	case TypeText:
		return s, f.checkText(s)
	case TypeInteger, TypeNumber:
		d, err := f.parseDecimal(s)
		if err != nil {
			return nil, err
		}
		return f.Check(d)
	case TypeDate:
		layouts := f.DateFormats
		if len(layouts) == 0 {
			layouts = []string{"YYYY-MM-DD", "DD.MM.YYYY"}
		}
		for _, df := range layouts {
			l, _ := goLayout(df)
			if t, err := time.Parse(l, s); err == nil {
				return t.Format("2006-01-02"), nil
			}
		}
		return nil, fmt.Errorf("is not a date in the format %s", strings.Join(layouts, " or "))
	case TypeBoolean:
		switch strings.ToLower(s) {
		case "true", "yes", "y", "ja", "j", "wahr", "x", "1":
			return true, nil
		case "false", "no", "n", "nein", "falsch", "0", "-":
			return false, nil
		}
		return nil, fmt.Errorf("is not yes or no")
	case TypeChoice:
		for _, c := range f.Choices {
			if c == s {
				return c, nil
			}
		}
		for _, c := range f.Choices {
			if strings.EqualFold(c, s) {
				return c, nil
			}
		}
		return nil, fmt.Errorf("is not one of: %s", strings.Join(f.Choices, ", "))
	case TypeList:
		sep := f.ListSeparator
		if sep == "" {
			sep = ";"
		}
		var items []any
		for _, it := range strings.Split(s, sep) {
			if it = strings.TrimSpace(it); it != "" {
				items = append(items, it)
			}
		}
		return f.Check(items)
	}
	return nil, fmt.Errorf("unknown type")
}

var (
	thousandsComma = regexp.MustCompile(`^[+-]?\d{1,3}(,\d{3})+(\.\d+)?$`)
	thousandsDot   = regexp.MustCompile(`^[+-]?\d{1,3}(\.\d{3})+(,\d+)?$`)
)

// parseDecimal reads a number written by a person: white space, apostrophes, currency signs and the unit
// of the field are dropped. Without decimal_comma a comma is accepted only as a thousands separator in
// groups of three ("1,234.5"), with decimal_comma a dot only in groups of three ("1.234,5"); anything
// else that mixes them is refused instead of guessed.
func (f Field) parseDecimal(s string) (string, error) {
	t := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r), r == '\'', r == '’', r == '€', r == '$', r == '£', r == '¥':
			return -1
		}
		return r
	}, s)
	if f.Unit != "" {
		t = strings.TrimSuffix(strings.TrimPrefix(t, strings.ReplaceAll(f.Unit, " ", "")), strings.ReplaceAll(f.Unit, " ", ""))
	}
	if f.DecimalComma {
		switch {
		case thousandsDot.MatchString(t):
			t = strings.ReplaceAll(t, ".", "")
		case strings.Contains(t, "."):
			return "", fmt.Errorf("is not a number with a decimal comma")
		}
		t = strings.Replace(t, ",", ".", 1)
	} else {
		switch {
		case thousandsComma.MatchString(t):
			t = strings.ReplaceAll(t, ",", "")
		case strings.Contains(t, ","):
			return "", fmt.Errorf("has a comma: if it is a decimal comma, the field needs decimal_comma")
		}
	}
	if !decRe.MatchString(t) {
		return "", fmt.Errorf("is not a number")
	}
	return t, nil
}

// canonicalNumber returns the value as an exact decimal string without leading zeros (and without a
// fraction for integers).
func canonicalNumber(v any, integer bool) (Number, error) {
	var s string
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return "", fmt.Errorf("not a finite number")
		}
		s = strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		s = strconv.Itoa(x)
	case int64:
		s = strconv.FormatInt(x, 10)
	case Number:
		s = string(x)
	case string:
		s = strings.TrimSpace(x)
	case interface{ String() string }: // json.Number
		s = x.String()
	default:
		return "", fmt.Errorf("not a number")
	}
	if !decRe.MatchString(s) {
		return "", fmt.Errorf("%q is not a decimal number", s)
	}
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimLeft(s, "+-")
	intPart, frac, _ := strings.Cut(s, ".")
	frac = strings.TrimRight(frac, "0")
	intPart = strings.TrimLeft(intPart, "0")
	if intPart == "" {
		intPart = "0"
	}
	if integer && frac != "" {
		return "", fmt.Errorf("has a fraction")
	}
	if len(intPart)+len(frac) > maxDigits {
		return "", fmt.Errorf("has more than %d digits", maxDigits)
	}
	out := intPart
	if frac != "" {
		out += "." + frac
	}
	if integer {
		if n, err := strconv.ParseInt(out, 10, 64); err != nil || n > maxSafeInteger {
			return "", fmt.Errorf("is too large")
		}
	}
	if neg && out != "0" {
		out = "-" + out
	}
	return Number(out), nil
}

// Number is an exact decimal. It is written to JSON as a number literal, unchanged.
type Number string

func (n Number) MarshalJSON() ([]byte, error) { return []byte(n), nil }
func (n Number) String() string               { return string(n) }

func validDate(s string) bool {
	if !dateRe.MatchString(s) {
		return false
	}
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

// goLayout turns a date format with the tokens YYYY, YY, MM, M, DD and D into a Go layout.
func goLayout(df string) (string, error) {
	df = strings.TrimSpace(df)
	if df == "" || len(df) > 20 {
		return "", fmt.Errorf("date format %q: use tokens like DD.MM.YYYY", df)
	}
	var b strings.Builder
	var sawY, sawM, sawD bool
	for i := 0; i < len(df); {
		switch {
		case strings.HasPrefix(df[i:], "YYYY"):
			b.WriteString("2006")
			i, sawY = i+4, true
		case strings.HasPrefix(df[i:], "YY"):
			b.WriteString("06")
			i, sawY = i+2, true
		case strings.HasPrefix(df[i:], "MM"):
			b.WriteString("01")
			i, sawM = i+2, true
		case strings.HasPrefix(df[i:], "M"):
			b.WriteString("1")
			i, sawM = i+1, true
		case strings.HasPrefix(df[i:], "DD"):
			b.WriteString("02")
			i, sawD = i+2, true
		case strings.HasPrefix(df[i:], "D"):
			b.WriteString("2")
			i, sawD = i+1, true
		case strings.ContainsRune("./- ", rune(df[i])):
			b.WriteByte(df[i])
			i++
		default:
			return "", fmt.Errorf("date format %q: only YYYY, YY, MM, M, DD, D and the separators . / - and space", df)
		}
	}
	if !sawY || !sawM || !sawD {
		return "", fmt.Errorf("date format %q needs a year, a month and a day", df)
	}
	return b.String(), nil
}

// keyText is the text form of a key or compare value before it is normalized.
func keyText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case Number:
		return string(x)
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

// normalize applies the steps of a key field to a value.
func normalize(s string, steps []string) string {
	if len(steps) == 0 {
		steps = []string{NormTrim}
	}
	for _, st := range steps {
		switch st {
		case NormTrim:
			s = strings.Join(strings.Fields(s), " ")
		case NormCase:
			s = strings.ToLower(s)
		case NormUnicode:
			s = norm.NFKC.String(s)
		case NormSeparators:
			s = strings.Map(func(r rune) rune {
				if unicode.IsSpace(r) || strings.ContainsRune("-./_", r) {
					return -1
				}
				return r
			}, s)
		case NormLeadingZeros:
			s = stripLeadingZeros(s)
		}
	}
	return s
}

// stripLeadingZeros removes the leading zeros of every run of ASCII digits ("P-00042" -> "P-42"); a
// run of zeros only becomes "0".
func stripLeadingZeros(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] < '0' || s[i] > '9' {
			_, size := utf8.DecodeRuneInString(s[i:])
			b.WriteString(s[i : i+size])
			i += size
			continue
		}
		j := i
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		run := strings.TrimLeft(s[i:j], "0")
		if run == "" {
			run = "0"
		}
		b.WriteString(run)
		i = j
	}
	return b.String()
}

// keySep joins the parts of a key of several fields.
const keySep = "\x1f"

// KeyOf returns the normalized key of a record; ok is false when the collection has no key. A key
// field without a value is an error.
func (s Schema) KeyOf(data map[string]any) (key string, ok bool, err error) {
	if len(s.Key) == 0 {
		return "", false, nil
	}
	parts := make([]string, len(s.Key))
	for i, k := range s.Key {
		v, has := data[k]
		if !has || v == nil {
			return "", true, fmt.Errorf("key field %q has no value", k)
		}
		f, _ := s.Field(k)
		parts[i] = normalize(keyText(v), f.Normalize)
		if parts[i] == "" {
			return "", true, fmt.Errorf("key field %q is empty after normalizing", k)
		}
	}
	return strings.Join(parts, keySep), true, nil
}

// KeyFor returns the normalized key that a record written with these values would have: the values of the
// key fields are read with their type, as a write reads them. A tool that keeps a collection up to date
// uses it to know which stored records its source still has.
func (s Schema) KeyFor(values map[string]any) (string, error) {
	if len(s.Key) == 0 {
		return "", invalid("this collection has no key")
	}
	patch := map[string]any{}
	for _, k := range s.Key {
		if v, ok := values[k]; ok {
			patch[k] = v
		}
	}
	data := map[string]any{}
	if refused, _ := s.applyPatch(data, map[string]ExtraValue{}, patch, patchOpts{}); len(refused) > 0 {
		return "", invalid("%s", joinProblems(refused))
	}
	key, _, err := s.KeyOf(data)
	if err != nil {
		return "", invalid("%s", err.Error())
	}
	return key, nil
}

// MatchOf returns the normalized value of the compare fields, or "" when there are none or one of them
// has no value.
func (s Schema) MatchOf(data map[string]any) string {
	if len(s.Compare) == 0 {
		return ""
	}
	parts := make([]string, len(s.Compare))
	for i, c := range s.Compare {
		v, has := data[c]
		if !has || v == nil {
			return ""
		}
		parts[i] = normalize(keyText(v), []string{NormUnicode, NormTrim, NormCase, NormSeparators})
		if parts[i] == "" {
			return ""
		}
	}
	return strings.Join(parts, keySep)
}

// ColumnName normalizes a column header or field name for matching: lower case, letters and digits
// only, with '_' between words.
func ColumnName(s string) string {
	s = strings.ToLower(norm.NFKC.String(strings.TrimSpace(s)))
	var b strings.Builder
	under := false
	for _, r := range s {
		switch {
		case r == 'ä':
			b.WriteString("ae")
			under = false
		case r == 'ö':
			b.WriteString("oe")
			under = false
		case r == 'ü':
			b.WriteString("ue")
			under = false
		case r == 'ß':
			b.WriteString("ss")
			under = false
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			under = false
		default:
			if !under && b.Len() > 0 {
				b.WriteByte('_')
				under = true
			}
		}
	}
	return strings.TrimRight(b.String(), "_")
}
