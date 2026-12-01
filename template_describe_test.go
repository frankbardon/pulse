package pulse

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/frankbardon/pulse/encoding"
	perr "github.com/frankbardon/pulse/errors"
	"github.com/spf13/afero"
)

// describeCohort writes a cohort with one or more fields of every type
// class (code's dictionary is past TemplateDictionaryLimit) plus rows
// zeroed records, and returns the byte length of its header + schema.
func describeCohort(t *testing.T, fsys afero.Fs, path string, rows int) int64 {
	t.Helper()
	dict := func(vals ...string) *encoding.Dictionary {
		d := encoding.NewDictionary()
		for _, v := range vals {
			if _, err := d.Add(v); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	codes := make([]string, TemplateDictionaryLimit+50)
	for i := range codes {
		codes[i] = "c" + strconv.Itoa(i)
	}
	s := &encoding.Schema{Fields: []encoding.Field{
		{Name: "amount", Type: encoding.FieldTypeF64, ByteOffset: 0},
		{Name: "qty", Type: encoding.FieldTypeU16, ByteOffset: 8},
		{Name: "region", Type: encoding.FieldTypeCategoricalU8, ByteOffset: 10, Dictionary: dict("north", "south", "west")},
		{Name: "code", Type: encoding.FieldTypeCategoricalU16, ByteOffset: 11, Dictionary: dict(codes...)},
		{Name: "day", Type: encoding.FieldTypeDate, ByteOffset: 13},
		{Name: "ts", Type: encoding.FieldTypeDateTime, ByteOffset: 17},
		{Name: "tags", Type: encoding.FieldTypeSetU8, ByteOffset: 25, Dictionary: dict("a", "b")},
	}}
	var buf bytes.Buffer
	if err := encoding.WriteHeader(&buf); err != nil {
		t.Fatal(err)
	}
	if err := encoding.WriteSchema(&buf, s); err != nil {
		t.Fatal(err)
	}
	head := int64(buf.Len())
	buf.Write(make([]byte, rows*s.RecordByteSize()))
	if err := afero.WriteFile(fsys, path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return head
}

// describeDoc declares one variable of every binding shape: an unclassed
// field, one field per class, a list of categorical fields, and non-field
// variables (an enum of operator names, an integer).
const describeDoc = `{
  "description": "Totals with AGG_SUM. Medians with AGG_MEDIAN.",
  "target": "request",
  "variables": [
    {"name": "any", "type": "field"},
    {"name": "num", "type": "field", "class": "numeric", "description": "A measure. Median it with AGG_MEDIAN."},
    {"name": "cat", "type": "field", "class": "categorical"},
    {"name": "when", "type": "field", "class": "datetime"},
    {"name": "multi", "type": "field", "class": "set"},
    {"name": "dims", "type": "list", "items": "field", "class": "categorical"},
    {"name": "agg", "type": "enum", "values": ["AGG_SUM", "AGG_MEDIAN"], "default": "AGG_MEDIAN"},
    {"name": "top", "type": "integer", "default": 5}
  ],
  "body": {"cohort": {"filename": "c.pulse"}, "aggregations": [{"type": {"$var": "agg"}, "field": {"$var": "num"}}]}
}`

// describePulse builds an engine over a read-spying MemMap Fs holding
// describeDoc at /tpl/survey.json and the cohort c.pulse, optionally
// under a feature-profile fixture.
func describePulse(t *testing.T, fixture string) (*Pulse, *readSpyFs, int64) {
	t.Helper()
	spy := &readSpyFs{Fs: afero.NewMemMapFs(), maxRead: map[string]int64{}}
	head := describeCohort(t, spy.Fs, "c.pulse", 400)
	if err := afero.WriteFile(spy.Fs, "/tpl/survey.json", []byte(describeDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := Options{FS: spy, TemplateDirs: []string{"/tpl"}}
	if fixture != "" {
		raw, err := os.ReadFile(featureSetFixtureDir + fixture + ".json")
		if err != nil {
			t.Fatal(err)
		}
		fp, err := ParseFeatureProfile(raw)
		if err != nil {
			t.Fatal(err)
		}
		opts.FeatureProfile = fp
	}
	p, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return p, spy, head
}

func describedVar(t *testing.T, d *TemplateDescription, name string) *TemplateVariableDescription {
	t.Helper()
	for _, v := range d.Variables {
		if v.Name == name {
			return v
		}
	}
	t.Fatalf("no variable %q in %+v", name, d.Variables)
	return nil
}

func optionNames(opts []TemplateFieldOption) []string {
	out := []string{}
	for _, o := range opts {
		out = append(out, o.Name)
	}
	return out
}

// TestDescribeTemplate_HeaderOnlyNoRecordRead: describing against a
// cohort reads its header and schema only — never a byte of the record
// payload — and still binds every field variable.
func TestDescribeTemplate_HeaderOnlyNoRecordRead(t *testing.T) {
	t.Parallel()

	p, spy, head := describePulse(t, "")
	d, err := p.DescribeTemplate(context.Background(), "survey", "c.pulse")
	if err != nil {
		t.Fatal(err)
	}
	if got := spy.maxRead["c.pulse"]; got == 0 || got > head {
		t.Fatalf("DescribeTemplate read up to byte %d; header + schema end at %d", got, head)
	}
	if d.Cohort != "c.pulse" || d.Name != "survey" || d.Target != TemplateTargetRequest {
		t.Fatalf("header = %+v", d)
	}
	if got := optionNames(describedVar(t, d, "any").Fields); len(got) != 7 {
		t.Fatalf("unclassed field lists %v, want every field", got)
	}
}

// TestDescribeTemplate_TypeClassFilter: a declared class narrows the
// fields to its types, in schema order, for a field and a list of
// fields; a non-field variable binds nothing.
func TestDescribeTemplate_TypeClassFilter(t *testing.T) {
	t.Parallel()

	p, _, _ := describePulse(t, "")
	d, err := p.DescribeTemplate(context.Background(), "survey", "c.pulse")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{
		"any":   {"amount", "qty", "region", "code", "day", "ts", "tags"},
		"num":   {"amount", "qty"},
		"cat":   {"region", "code"},
		"when":  {"day", "ts"},
		"multi": {"tags"},
		"dims":  {"region", "code"},
		"agg":   {},
		"top":   {},
	} {
		if got := optionNames(describedVar(t, d, name).Fields); !slices.Equal(got, want) {
			t.Errorf("%s fields = %v, want %v", name, got, want)
		}
	}
	for _, o := range describedVar(t, d, "any").Fields {
		if o.Class == "" {
			t.Errorf("field %s (%s) has no class", o.Name, o.Type)
		}
	}
}

// TestDescribeTemplate_DictionaryCap: a categorical or set field carries
// its dictionary, cut at TemplateDictionaryLimit with the truncation flag
// and the full size; a field without a dictionary carries none.
func TestDescribeTemplate_DictionaryCap(t *testing.T) {
	t.Parallel()

	p, _, _ := describePulse(t, "")
	d, err := p.DescribeTemplate(context.Background(), "survey", "c.pulse")
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]TemplateFieldOption{}
	for _, o := range describedVar(t, d, "any").Fields {
		by[o.Name] = o
	}
	code := by["code"].Dictionary
	if code == nil || !code.Truncated || code.TotalEntries != TemplateDictionaryLimit+50 ||
		len(code.Values) != TemplateDictionaryLimit || code.Values[0] != "c0" {
		t.Fatalf("code dictionary = %+v", code)
	}
	region := by["region"].Dictionary
	if region == nil || region.Truncated || region.TotalEntries != 3 || !slices.Equal(region.Values, []string{"north", "south", "west"}) {
		t.Fatalf("region dictionary = %+v", region)
	}
	if tags := by["tags"].Dictionary; tags == nil || !slices.Equal(tags.Values, []string{"a", "b"}) {
		t.Fatalf("tags dictionary = %+v", tags)
	}
	if by["amount"].Dictionary != nil {
		t.Fatalf("amount carries a dictionary: %+v", by["amount"].Dictionary)
	}
}

// TestDescribeTemplate_ProfileScrub: under a feature profile hiding
// AGG_MEDIAN, the template and variable prose lose the sentences naming
// it and the enum value and default naming it are dropped; the engine's
// own template copy is untouched, the cohort fields are listed as
// unprofiled, and the unprofiled engine keeps everything (non-vacuity).
func TestDescribeTemplate_ProfileScrub(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	full, _, _ := describePulse(t, "")
	scoped, _, _ := describePulse(t, "minimal")

	fd, err := full.DescribeTemplate(ctx, "survey", "c.pulse")
	if err != nil {
		t.Fatal(err)
	}
	sd, err := scoped.DescribeTemplate(ctx, "survey", "c.pulse")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fd.Description, "AGG_MEDIAN") || !slices.Contains(describedVar(t, fd, "agg").Values, "AGG_MEDIAN") {
		t.Fatalf("unprofiled describe lost AGG_MEDIAN: %+v", fd)
	}
	if sd.Description != "Totals with AGG_SUM." {
		t.Errorf("scoped description = %q", sd.Description)
	}
	if got := describedVar(t, sd, "num").Description; got != "A measure." {
		t.Errorf("scoped variable description = %q", got)
	}
	agg := describedVar(t, sd, "agg")
	if !slices.Equal(agg.Values, []string{"AGG_SUM"}) || agg.Default != nil {
		t.Errorf("scoped enum = values %v default %s", agg.Values, agg.Default)
	}
	if got := string(describedVar(t, sd, "top").Default); got != "5" {
		t.Errorf("non-token default scrubbed: %q", got)
	}
	wire, err := json.Marshal(sd)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wire), "AGG_MEDIAN") {
		t.Errorf("scoped describe names AGG_MEDIAN: %s", wire)
	}
	if !slices.Equal(optionNames(describedVar(t, sd, "any").Fields), optionNames(describedVar(t, fd, "any").Fields)) {
		t.Error("the profile changed the cohort's field list")
	}
	tmpl, err := scoped.GetTemplate("survey")
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := tmpl.Variable("agg"); !slices.Contains(v.Values, "AGG_MEDIAN") || !strings.Contains(tmpl.Description, "AGG_MEDIAN") {
		t.Error("describe mutated the engine's template copy")
	}
}

// TestDescribeTemplate_UnboundAndFaults: an empty cohort describes the
// declarations alone (no fields, no file opened); an unknown template is
// PULSE_TEMPLATE_NOT_FOUND before any cohort is opened; an unopenable
// cohort is SERVICE_RESOURCE; render still accepts any field name.
func TestDescribeTemplate_UnboundAndFaults(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	p, spy, _ := describePulse(t, "")
	d, err := p.DescribeTemplate(ctx, "survey", "")
	if err != nil {
		t.Fatal(err)
	}
	if d.Cohort != "" || len(d.Variables) != 8 {
		t.Fatalf("unbound = %+v", d)
	}
	for _, v := range d.Variables {
		if v.Fields != nil {
			t.Errorf("unbound %s carries fields %v", v.Name, v.Fields)
		}
	}
	if describedVar(t, d, "num").Class != TemplateFieldClassNumeric {
		t.Error("unbound describe lost the class")
	}
	if _, err := p.DescribeTemplate(ctx, "nope", "c.pulse"); err == nil {
		t.Fatal("unknown template described")
	} else {
		codedErr(t, err, perr.PULSE_TEMPLATE_NOT_FOUND)
	}
	if spy.maxRead["c.pulse"] != 0 {
		t.Error("a cohort was read for an unbound describe or an unknown template")
	}
	_, err = p.DescribeTemplate(ctx, "survey", "missing.pulse")
	codedErr(t, err, perr.SERVICE_RESOURCE)

	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := p.DescribeTemplate(cctx, "survey", "c.pulse"); err == nil {
		t.Error("cancelled context described")
	}
	// The class is describe metadata only: render never opens the cohort.
	if _, err := p.RenderTemplate("survey", map[string]any{"num": "region", "agg": "AGG_SUM"}); err != nil {
		t.Errorf("render checked the class: %v", err)
	}
}

// TestTemplateVariableDescription_CoversDeclaration: the description
// carries every TemplateVariable slot under the same JSON key, so a new
// declaration slot cannot silently go missing from DescribeTemplate.
func TestTemplateVariableDescription_CoversDeclaration(t *testing.T) {
	t.Parallel()

	tags := func(rt reflect.Type) map[string]reflect.Type {
		out := map[string]reflect.Type{}
		for i := range rt.NumField() {
			f := rt.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			out[name] = f.Type
		}
		return out
	}
	desc := tags(reflect.TypeFor[TemplateVariableDescription]())
	for key, typ := range tags(reflect.TypeFor[TemplateVariable]()) {
		if got, ok := desc[key]; !ok || got != typ {
			t.Errorf("TemplateVariable key %q (%v) missing from TemplateVariableDescription (got %v)", key, typ, got)
		}
	}
}
