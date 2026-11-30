package template_test

import (
	"strings"
	"testing"

	perr "github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/template"
)

// TestValidate_FieldClass is the `class` declaration contract: legal on a
// field variable and a list of field items, a closed enum, refused on any
// other shape as PULSE_TEMPLATE_INVALID naming the variable.
func TestValidate_FieldClass(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		v    *template.Variable
		want string // "" = valid; else a substring of the message
	}{
		{"field numeric", &template.Variable{Name: "m", Type: template.VarField, Class: template.ClassNumeric}, ""},
		{"field categorical", &template.Variable{Name: "m", Type: template.VarField, Class: template.ClassCategorical}, ""},
		{"field datetime", &template.Variable{Name: "m", Type: template.VarField, Class: template.ClassDatetime}, ""},
		{"field set", &template.Variable{Name: "m", Type: template.VarField, Class: template.ClassSet}, ""},
		{"list of fields", &template.Variable{Name: "m", Type: template.VarList, Items: template.VarField, Class: template.ClassNumeric}, ""},
		{"field no class", &template.Variable{Name: "m", Type: template.VarField}, ""},
		{"unknown class", &template.Variable{Name: "m", Type: template.VarField, Class: "measure"}, "unrecognised `class`"},
		{"string with class", &template.Variable{Name: "m", Type: template.VarString, Class: template.ClassNumeric}, "not a field variable"},
		{"list of strings with class", &template.Variable{Name: "m", Type: template.VarList, Items: template.VarString, Class: template.ClassSet}, "not a field variable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := template.Validate(tmpl(only(tc.v)))
			if tc.want == "" {
				if err != nil {
					t.Fatalf("want valid, got %v", err)
				}
				return
			}
			if !perr.HasCode(err, perr.PULSE_TEMPLATE_INVALID) {
				t.Fatalf("want PULSE_TEMPLATE_INVALID, got %v", err)
			}
			ce := codedError(t, err)
			if !strings.Contains(ce.Message, tc.want) {
				t.Errorf("message %q lacks %q", ce.Message, tc.want)
			}
			if ce.Details[perr.DetailVariable] != "m" {
				t.Errorf("details.variable = %v, want m", ce.Details[perr.DetailVariable])
			}
		})
	}
}

// TestParse_FieldClassOnTheWire: `class` decodes from a variable
// declaration (the strict decoder would refuse an undeclared key), and a
// class never changes what Render accepts — render never opens a cohort.
func TestParse_FieldClassOnTheWire(t *testing.T) {
	t.Parallel()

	doc := `{"target":"request","variables":[{"name":"metric","type":"field","class":"numeric","required":true}],` +
		`"body":{"cohort":{"filename":"c.pulse"},"aggregations":[{"type":"AGG_SUM","field":{"$var":"metric"}}]}}`
	tp, err := template.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	v, _ := tp.Variable("metric")
	if v.Class != template.ClassNumeric || !v.BindsFields() {
		t.Fatalf("class = %q, binds = %v", v.Class, v.BindsFields())
	}
	// Any string renders: the class is describe metadata, not a render check.
	if _, err := template.Render(tp, map[string]any{"metric": "region"}); err != nil {
		t.Fatalf("render: %v", err)
	}
}

func TestFieldClass_ClosedSet(t *testing.T) {
	t.Parallel()

	all := template.AllFieldClasses()
	if len(all) != 4 {
		t.Fatalf("AllFieldClasses = %v", all)
	}
	all[0] = "mutated"
	if template.AllFieldClasses()[0] != template.ClassNumeric {
		t.Fatal("AllFieldClasses returned its backing slice")
	}
	if template.FieldClass("").Valid() {
		t.Fatal("empty class is Valid")
	}
}
