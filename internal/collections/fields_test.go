package collections

import (
	"strings"
	"testing"
)

func partnerSchema() Schema {
	return Schema{
		Fields: []Field{
			{Name: "partner_id", Type: TypeText, Required: true, Normalize: []string{NormTrim, NormCase, NormSeparators}},
			{Name: "company_name", Type: TypeText, Required: true, Aliases: []string{"Firma"}},
			{Name: "country", Type: TypeText},
			{Name: "status", Type: TypeChoice, Choices: []string{"active", "inactive", "prospect"}},
			{Name: "annual_revenue", Type: TypeNumber, Unit: "EUR", DecimalComma: true},
			{Name: "partner_since", Type: TypeDate, DateFormats: []string{"DD.MM.YYYY", "YYYY-MM-DD"}},
			{Name: "products", Type: TypeList},
			{Name: "premium", Type: TypeBoolean},
		},
		Key: []string{"partner_id"},
	}
}

func TestSchemaValidate(t *testing.T) {
	s := partnerSchema()
	if err := s.Validate(false); err != nil {
		t.Fatal(err)
	}
	bad := []Schema{
		{},
		{Fields: []Field{{Name: "id", Type: TypeText}}},
		{Fields: []Field{{Name: "Bad Name", Type: TypeText}}},
		{Fields: []Field{{Name: "a", Type: "money"}}},
		{Fields: []Field{{Name: "a", Type: TypeChoice}}},
		{Fields: []Field{{Name: "a", Type: TypeText}, {Name: "a", Type: TypeText}}},
		{Fields: []Field{{Name: "a", Type: TypeText}}, Key: []string{"a"}},                                 // key not required
		{Fields: []Field{{Name: "a", Type: TypeList, Required: true}}, Key: []string{"a"}},                 // list as key
		{Fields: []Field{{Name: "a", Type: TypeText, AllowIBAN: true}}},                                    // switch off
		{Fields: []Field{{Name: "a", Type: TypeDate, DateFormats: []string{"YYYY"}}}},                      // no month/day
		{Fields: []Field{{Name: "a", Type: TypeText, Normalize: []string{NormCase}}}},                      // not a key
		{Fields: []Field{{Name: "a", Type: TypeNumber, Required: true}}, Key: []string{"a"}},               // number as key
		{Fields: []Field{{Name: "a", Type: TypeText}}, Compare: []string{"missing"}},                       // unknown compare
		{Fields: []Field{{Name: "a", Type: TypeText, MaxLength: MaxTextLength + 1}}},                       // too long
		{Fields: []Field{{Name: "a", Type: TypeInteger, ListSeparator: ","}}},                              // separator on integer
		{Fields: []Field{{Name: "a", Type: TypeText, Choices: []string{"x"}}}},                             // choices on text
		{Fields: []Field{{Name: "a", Type: TypeText, Description: strings.Repeat("x", maxDescription+1)}}}, // description
	}
	for i, b := range bad {
		if err := b.Validate(false); err == nil {
			t.Errorf("case %d: invalid schema accepted", i)
		}
	}
	iban := Schema{Fields: []Field{{Name: "iban", Type: TypeText, AllowIBAN: true}}}
	if err := iban.Validate(true); err != nil {
		t.Fatalf("IBAN field with the switch on: %v", err)
	}
}

func TestCheckAndConvert(t *testing.T) {
	s := partnerSchema()
	_ = s.Validate(false)
	f := func(n string) Field { x, _ := s.Field(n); return x }
	num := f("annual_revenue")
	for in, want := range map[any]string{
		245000.5:                         "245000.5",
		"245000.10":                      "245000.1",
		"-0.0":                           "0",
		"000123":                         "123",
		"12345678901234567890.123456789": "12345678901234567890.123456789",
	} {
		got, err := num.Check(in)
		if err != nil || string(got.(Number)) != want {
			t.Errorf("Check(%v) = %v, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []any{"1,5", true, "abc", "1e5"} {
		if _, err := num.Check(in); err == nil {
			t.Errorf("Check(%v) accepted", in)
		}
	}
	// Decimal comma in imports, with thousands separators, currency and unit.
	for in, want := range map[string]string{
		"1.234,56 €": "1234.56",
		"245000":     "245000",
		"12,5":       "12.5",
		"1.234.567":  "1234567",
		"EUR 99,90":  "99.9",
	} {
		got, err := num.Convert(in)
		if err != nil || string(got.(Number)) != want {
			t.Errorf("Convert(%q) = %v, %v; want %s", in, got, err, want)
		}
	}
	if _, err := num.Convert("1,234.56"); err == nil {
		t.Error("an English number in a decimal comma field was accepted")
	}
	plain := Field{Name: "n", Type: TypeNumber}
	if got, err := plain.Convert("1,234.5"); err != nil || string(got.(Number)) != "1234.5" {
		t.Errorf("thousands comma: %v %v", got, err)
	}
	if _, err := plain.Convert("12,5"); err == nil {
		t.Error("a decimal comma without decimal_comma was guessed")
	}
	integer := Field{Name: "i", Type: TypeInteger}
	if _, err := integer.Check(1.5); err == nil {
		t.Error("fraction accepted as integer")
	}
	if _, err := integer.Check("9007199254740993"); err == nil {
		t.Error("integer beyond 2^53 accepted")
	}
	d := f("partner_since")
	if got, err := d.Convert("01.06.2021"); err != nil || got != "2021-06-01" {
		t.Errorf("date: %v %v", got, err)
	}
	if _, err := d.Check("01.06.2021"); err == nil {
		t.Error("strict check accepted a German date")
	}
	if _, err := d.Convert("2021-02-30"); err == nil {
		t.Error("impossible date accepted")
	}
	st := f("status")
	if got, err := st.Convert(" Active "); err != nil || got != "active" {
		t.Errorf("choice case: %v %v", got, err)
	}
	if _, err := st.Check("Active"); err == nil {
		t.Error("strict check accepted a choice in the wrong case")
	}
	if got, err := f("products").Convert("Payment; Affiliate;"); err != nil || len(got.([]any)) != 2 {
		t.Errorf("list: %v %v", got, err)
	}
	if got, err := f("premium").Convert("ja"); err != nil || got != true {
		t.Errorf("boolean: %v %v", got, err)
	}
	if got, err := f("country").Convert("   "); err != nil || got != nil {
		t.Errorf("empty cell: %v %v", got, err)
	}
}

func TestKeysAndMatch(t *testing.T) {
	s := partnerSchema()
	_ = s.Validate(false)
	k1, _, err1 := s.KeyOf(map[string]any{"partner_id": "P-10042"})
	k2, _, err2 := s.KeyOf(map[string]any{"partner_id": "  p 10042 "})
	if err1 != nil || err2 != nil || k1 != k2 || k1 != "p10042" {
		t.Fatalf("keys %q %q %v %v", k1, k2, err1, err2)
	}
	if _, _, err := s.KeyOf(map[string]any{}); err == nil {
		t.Error("missing key accepted")
	}
	if got := stripLeadingZeros("P-00042/000"); got != "P-42/0" {
		t.Errorf("leading zeros: %q", got)
	}
	noKey := Schema{Fields: []Field{{Name: "name", Type: TypeText}, {Name: "country", Type: TypeText}}, Compare: []string{"name", "country"}}
	m1 := noKey.MatchOf(map[string]any{"name": "Muster GmbH", "country": "DE"})
	m2 := noKey.MatchOf(map[string]any{"name": "muster-gmbh ", "country": "de"})
	if m1 == "" || m1 != m2 {
		t.Errorf("match %q %q", m1, m2)
	}
	if noKey.MatchOf(map[string]any{"name": "x"}) != "" {
		t.Error("match without all compare fields")
	}
}

func TestApplyPatchAndGuard(t *testing.T) {
	s := partnerSchema()
	_ = s.Validate(false)
	data, extra := map[string]any{}, map[string]ExtraValue{}
	refused, _ := s.applyPatch(data, extra, map[string]any{"partner_id": "P1", "company_name": "A", "unknown": "x"}, patchOpts{})
	if len(refused) != 1 || refused[0].Field != "unknown" {
		t.Fatalf("strict unknown field: %v", refused)
	}
	data, extra = map[string]any{}, map[string]ExtraValue{}
	refused, parked := s.applyPatch(data, extra, map[string]any{"partner_id": "P1", "company_name": "A", "unknown": "x", "annual_revenue": "lots"}, patchOpts{lenient: true})
	if len(refused) != 0 || len(parked) != 2 || extra["unknown"].Reason != reasonUnknown || extra["annual_revenue"].Value != "lots" {
		t.Fatalf("lenient: refused %v parked %v extra %v", refused, parked, extra)
	}
	// A valid value later moves the field out of extra.
	s.applyPatch(data, extra, map[string]any{"annual_revenue": "100"}, patchOpts{lenient: true})
	if _, ok := extra["annual_revenue"]; ok || data["annual_revenue"] != Number("100") {
		t.Fatalf("value did not leave extra: %v %v", data, extra)
	}
	if ps := s.complete(data, extra, false); len(ps) != 0 {
		t.Fatalf("complete record refused: %v", ps)
	}
	data["company_name"] = "IBAN DE89 3704 0044 0532 0130 00"
	if ps := s.complete(data, extra, false); len(ps) != 1 || !strings.Contains(ps[0].Message, "IBAN") {
		t.Fatalf("IBAN not refused: %v", ps)
	}
	ib := Schema{Fields: []Field{{Name: "iban", Type: TypeText, AllowIBAN: true}, {Name: "note", Type: TypeText}}}
	_ = ib.Validate(true)
	ok := map[string]any{"iban": "DE89 3704 0044 0532 0130 00"}
	if ps := ib.complete(ok, map[string]ExtraValue{}, true); len(ps) != 0 {
		t.Fatalf("IBAN field refused: %v", ps)
	}
	if ps := ib.complete(ok, map[string]ExtraValue{}, false); len(ps) == 0 {
		t.Fatal("IBAN field accepted with the switch off")
	}
	if ps := ib.complete(map[string]any{"note": "DE89 3704 0044 0532 0130 00"}, map[string]ExtraValue{}, true); len(ps) == 0 {
		t.Fatal("IBAN in another field accepted")
	}
	if ps := ib.complete(map[string]any{"iban": "4111 1111 1111 1111"}, map[string]ExtraValue{}, true); len(ps) == 0 {
		t.Fatal("card number in an IBAN field accepted")
	}
	if ps := s.complete(map[string]any{"partner_id": "P1", "company_name": "x"}, map[string]ExtraValue{"pw": {Value: "password: Sup3rS3cretValue!", Reason: reasonUnknown}}, false); len(ps) == 0 {
		t.Fatal("secret in extra accepted")
	}
}

func TestPlan(t *testing.T) {
	old := partnerSchema()
	_ = old.Validate(false)
	widen := partnerSchema()
	widen.Fields = append(widen.Fields, Field{Name: "notes", Type: TypeText})
	widen.Fields[3].Choices = append(widen.Fields[3].Choices, "blocked")
	if _, pass, err := plan(old, &Change{Schema: widen}, false); err != nil || pass {
		t.Fatalf("widening needs a pass: %v %v", pass, err)
	}
	narrow := partnerSchema()
	narrow.Fields[3].Choices = []string{"active", "inactive"}
	if _, pass, err := plan(old, &Change{Schema: narrow}, false); err != nil || !pass {
		t.Fatalf("narrowing without a pass: %v %v", pass, err)
	}
	if _, _, err := plan(old, &Change{Schema: widen, Renames: map[string]string{"nope": "notes"}}, false); err == nil {
		t.Fatal("rename of an unknown field accepted")
	}
}

func TestColumnNameAndCSV(t *testing.T) {
	if got := ColumnName(" Jahres-Umsatz (€) "); got != "jahres_umsatz" {
		t.Errorf("column name %q", got)
	}
	if got := ColumnName("Größe"); got != "groesse" {
		t.Errorf("column name %q", got)
	}
	cr, err := csvReader(strings.NewReader("\xEF\xBB\xBFa;b;c\n1;\"x;y\";3\n"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := readHeader(cr)
	if err != nil || strings.Join(h, "|") != "a|b|c" {
		t.Fatalf("header %v %v", h, err)
	}
	rec, err := cr.Read()
	if err != nil || rec[1] != "x;y" {
		t.Fatalf("row %v %v", rec, err)
	}
	// Windows-1252 with an umlaut.
	cr, _ = csvReader(strings.NewReader("name,ort\nM\xfcller,K\xf6ln\n"))
	_, _ = readHeader(cr)
	rec, _ = cr.Read()
	if rec[0] != "Müller" || rec[1] != "Köln" {
		t.Fatalf("windows-1252: %q", rec)
	}
}

func TestKeyForReadsValuesLikeAWrite(t *testing.T) {
	sc := Schema{Fields: []Field{
		{Name: "partner_id", Type: TypeText, Required: true, Normalize: []string{NormTrim, NormCase, NormSeparators}},
		{Name: "year", Type: TypeInteger, Required: true},
		{Name: "name", Type: TypeText},
	}, Key: []string{"partner_id", "year"}}
	a, err := sc.KeyFor(map[string]any{"partner_id": " P-10042 ", "year": "2026", "name": "ignored"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := sc.KeyFor(map[string]any{"partner_id": "p10042", "year": 2026})
	if err != nil || a != b {
		t.Fatalf("keys %q and %q differ: %v", a, b, err)
	}
	if _, err := sc.KeyFor(map[string]any{"partner_id": "P-1", "year": "twenty"}); err == nil {
		t.Fatal("a key value of the wrong type was accepted")
	}
	if _, err := sc.KeyFor(map[string]any{"year": 2026}); err == nil {
		t.Fatal("a missing key field was accepted")
	}
	if _, err := (Schema{Fields: sc.Fields}).KeyFor(map[string]any{"partner_id": "P-1"}); err == nil {
		t.Fatal("a collection without a key gave a key")
	}
}
