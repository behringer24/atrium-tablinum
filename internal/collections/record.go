package collections

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/behringer24/atrium-tablinum/internal/guard"
)

// ExtraValue is a value that did not fit the schema: an unknown column or a value that could not be
// converted. It keeps the original and says why it is not in data.
type ExtraValue struct {
	Value  any    `json:"value"`
	Reason string `json:"reason"`
}

// Reasons for values in extra.
const (
	reasonUnknown = "not in the schema"
	reasonRemoved = "field removed from the schema"
)

// Problem is something wrong with one value of a record. Field is empty for the record as a whole.
type Problem struct {
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

func (p Problem) String() string {
	if p.Field == "" {
		return p.Message
	}
	return p.Field + ": " + p.Message
}

func joinProblems(ps []Problem) string {
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = p.String()
	}
	return strings.Join(s, "; ")
}

// patchOpts says how values are read.
type patchOpts struct {
	// lenient parks unknown fields and values that do not fit in extra instead of refusing them.
	lenient bool
}

// applyPatch merges patch into data and extra. A nil value removes a field. A field that gets a valid
// value leaves extra. It returns the problems that refuse the record (strict mode) and those that only
// parked a value (lenient mode).
func (s Schema) applyPatch(data map[string]any, extra map[string]ExtraValue, patch map[string]any, o patchOpts) (refused, parked []Problem) {
	names := make([]string, 0, len(patch))
	for n := range patch {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		v := patch[name]
		f, known := s.Field(name)
		if !known {
			if v == nil {
				delete(extra, name)
				continue
			}
			if !o.lenient {
				refused = append(refused, Problem{name, "is not in the schema (lenient=true keeps it in extra, or extend the schema)"})
				continue
			}
			if utf8.RuneCountInString(name) > 200 {
				name = string([]rune(name)[:200])
			}
			extra[name] = ExtraValue{Value: v, Reason: reasonUnknown}
			parked = append(parked, Problem{name, reasonUnknown})
			continue
		}
		if v == nil {
			delete(data, name)
			delete(extra, name)
			continue
		}
		var (
			val any
			err error
		)
		if o.lenient {
			val, err = f.Convert(v)
		} else {
			val, err = f.Check(v)
		}
		switch {
		case err != nil && o.lenient:
			extra[name] = ExtraValue{Value: v, Reason: err.Error()}
			parked = append(parked, Problem{name, err.Error()})
		case err != nil:
			refused = append(refused, Problem{name, err.Error()})
		case val == nil: // an empty cell
			delete(data, name)
		default:
			data[name] = val
			delete(extra, name)
		}
	}
	return refused, parked
}

// complete checks what a stored record needs: every required field, the size, and no credentials,
// card numbers or (outside fields that allow them) IBANs in any text.
func (s Schema) complete(data map[string]any, extra map[string]ExtraValue, allowIBAN bool) []Problem {
	var out []Problem
	for _, f := range s.Fields {
		if f.Required {
			if _, ok := data[f.Name]; !ok {
				out = append(out, Problem{f.Name, "is required"})
			}
		}
	}
	if size := encodedSize(data) + encodedSize(extra); size > MaxObjectBytes {
		out = append(out, Problem{"", fmt.Sprintf("the record is larger than %d KB", MaxObjectBytes>>10)})
	}
	out = append(out, s.guardCheck(data, extra, allowIBAN)...)
	return out
}

// guardCheck runs the credential check of package guard over every text of a record. Only the values
// of a field that allows IBANs may hold IBANs, and only while the instance switch is on.
func (s Schema) guardCheck(data map[string]any, extra map[string]ExtraValue, allowIBAN bool) []Problem {
	var out []Problem
	check := func(name string, v any) {
		ibanOK := false
		if f, ok := s.Field(name); ok && f.AllowIBAN && allowIBAN {
			ibanOK = true
		}
		var kinds []string
		for _, t := range texts(v) {
			for _, fd := range guard.Scan(t) {
				if fd.Kind == "IBAN" && ibanOK {
					continue
				}
				if !containsStr(kinds, fd.Kind) {
					kinds = append(kinds, fd.Kind)
				}
			}
		}
		if len(kinds) > 0 {
			out = append(out, Problem{name, "probably contains " + strings.Join(kinds, ", ") +
				": credentials, keys and payment data do not belong here"})
		}
	}
	for _, n := range sortedKeys(data) {
		check(n, data[n])
	}
	for _, n := range sortedKeys(extra) {
		check(n, extra[n].Value)
		check(n, n) // the name of an unknown column is text from the caller as well
	}
	return out
}

func texts(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, it := range x {
			out = append(out, texts(it)...)
		}
		return out
	case map[string]any:
		var out []string
		for k, it := range x {
			out = append(out, k)
			out = append(out, texts(it)...)
		}
		return out
	}
	return nil
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func encodedSize(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return 0
	}
	return len(b)
}

// sameJSON compares two values by their JSON encoding (maps are encoded with sorted keys).
func sameJSON(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// decodeData reads a stored data column; numbers stay exact.
func decodeData(raw []byte) (map[string]any, error) {
	out := map[string]any{}
	if len(raw) == 0 {
		return out, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&out); err != nil {
		return nil, err
	}
	for k, v := range out {
		if n, ok := v.(json.Number); ok {
			out[k] = Number(n.String())
		}
	}
	return out, nil
}

func decodeExtra(raw []byte) (map[string]ExtraValue, error) {
	out := map[string]ExtraValue{}
	if len(raw) == 0 {
		return out, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func cloneData(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneExtra(m map[string]ExtraValue) map[string]ExtraValue {
	out := make(map[string]ExtraValue, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
