package template_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	perr "github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/exprslots"
	"github.com/frankbardon/pulse/internal/template"
)

// TestRenderJSON_EachExpands is the `$each` block: in an array-element
// position it expands to one rendered body per list item, in list order,
// with the `as` binding spliced type-preserving by a marker and as text
// by a token; literal siblings keep their places.
func TestRenderJSON_EachExpands(t *testing.T) {
	t.Parallel()

	runRenderRows(t, []renderRow{
		{
			name: "one element per item; marker keeps the item's type, token its text",
			vars: decls(listDecl("metrics", template.VarField), varDecl("prefix", template.VarString)),
			body: `{"aggregations": [
				{"type": "AGG_COUNT", "label": "n"},
				{"$each": "metrics", "as": "m", "body": {"type": "AGG_SUM", "field": {"$var": "m"}, "label": "{{prefix}}_{{m}}"}},
				{"type": "AGG_MEAN", "field": "z", "label": "z"}
			]}`,
			supplied: map[string]any{"metrics": []any{"spend", "reach"}, "prefix": "sum"},
			wantJSON: `{"aggregations": [
				{"type": "AGG_COUNT", "label": "n"},
				{"type": "AGG_SUM", "field": "spend", "label": "sum_spend"},
				{"type": "AGG_SUM", "field": "reach", "label": "sum_reach"},
				{"type": "AGG_MEAN", "field": "z", "label": "z"}
			]}`,
		},
		{
			name:     "a scalar body fills a values array; numbers stay numbers",
			vars:     decls(listDecl("ids", template.VarInteger)),
			body:     `{"filterers": [{"type": "FILTER_INCLUDE", "field": "store", "values": [0, {"$each": "ids", "as": "id", "body": {"$var": "id"}}, 99]}]}`,
			supplied: map[string]any{"ids": []any{json.Number("7"), json.Number("18446744073709551615")}},
			wantJSON: `{"filterers": [{"type": "FILTER_INCLUDE", "field": "store", "values": [0, 7, 18446744073709551615, 99]}]}`,
		},
		{
			name:     "an empty list yields zero elements",
			vars:     decls(listDecl("metrics", template.VarField)),
			body:     `{"aggregations": [{"$each": "metrics", "as": "m", "body": {"type": "AGG_SUM", "field": {"$var": "m"}}}]}`,
			supplied: map[string]any{"metrics": []any{}},
			wantJSON: `{"aggregations": []}`,
		},
		{
			name:     "a default list expands like a supplied one",
			vars:     decls(&template.Variable{Name: "metrics", Type: template.VarList, Items: template.VarField, Default: json.RawMessage(`["a"]`)}),
			body:     `{"aggregations": [{"$each": "metrics", "as": "m", "body": {"type": "AGG_SUM", "field": {"$var": "m"}}}]}`,
			wantJSON: `{"aggregations": [{"type": "AGG_SUM", "field": "a"}]}`,
		},
		{
			name:     "a nested $when in the body drops every element when unresolved",
			vars:     decls(listDecl("metrics", template.VarField), varDecl("opt", template.VarString)),
			body:     `{"aggregations": [{"$each": "metrics", "as": "m", "body": {"$when": "opt", "type": "AGG_SUM", "field": {"$var": "m"}, "label": "{{opt}}"}}]}`,
			supplied: map[string]any{"metrics": []any{"a", "b"}},
			wantJSON: `{"aggregations": []}`,
		},
		{
			name:     "a nested $when in the body keeps every element when resolved, and is stripped",
			vars:     decls(listDecl("metrics", template.VarField), varDecl("opt", template.VarString)),
			body:     `{"aggregations": [{"$each": "metrics", "as": "m", "body": {"$when": "opt", "type": "AGG_SUM", "field": {"$var": "m"}, "label": "{{opt}}"}}]}`,
			supplied: map[string]any{"metrics": []any{"a", "b"}, "opt": "x"},
			wantJSON: `{"aggregations": [{"type": "AGG_SUM", "field": "a", "label": "x"}, {"type": "AGG_SUM", "field": "b", "label": "x"}]}`,
		},
		{
			name:     "a $when guard deeper in the body works per element",
			vars:     decls(listDecl("metrics", template.VarField), varDecl("w", template.VarField)),
			body:     `{"aggregations": [{"$each": "metrics", "as": "m", "body": {"type": "AGG_SUM", "field": {"$var": "m"}, "params": {"$when": "w", "weight": {"$var": "w"}}}}]}`,
			supplied: map[string]any{"metrics": []any{"a"}},
			wantJSON: `{"aggregations": [{"type": "AGG_SUM", "field": "a"}]}`,
		},
		{
			name:     "a $when on the block drops the whole expansion when the list is unresolved",
			vars:     decls(listDecl("metrics", template.VarField)),
			body:     `{"aggregations": [{"type": "AGG_COUNT"}, {"$each": "metrics", "$when": "metrics", "as": "m", "body": {"type": "AGG_SUM", "field": {"$var": "m"}}}]}`,
			wantJSON: `{"aggregations": [{"type": "AGG_COUNT"}]}`,
		},
		{
			name:     "without a $when an unresolved list is UNRESOLVED",
			vars:     decls(listDecl("metrics", template.VarField)),
			body:     `{"aggregations": [{"$each": "metrics", "as": "m", "body": {"type": "AGG_SUM", "field": {"$var": "m"}}}]}`,
			wantCode: perr.PULSE_TEMPLATE_UNRESOLVED,
			wantVar:  "metrics",
		},
		{
			name:     "nested blocks expand as a cross product, outer item outermost",
			vars:     decls(listDecl("rows", template.VarField), listDecl("cols", template.VarField)),
			body:     `{"crosstabs": [{"$each": "rows", "as": "r", "body": {"rows": [{"$var": "r"}], "columns": [{"$each": "cols", "as": "c", "body": "{{r}}_{{c}}"}]}}]}`,
			supplied: map[string]any{"rows": []any{"a", "b"}, "cols": []any{"x", "y"}},
			wantJSON: `{"crosstabs": [{"rows": ["a"], "columns": ["a_x", "a_y"]}, {"rows": ["b"], "columns": ["b_x", "b_y"]}]}`,
		},
		{
			name: "inside a for_each item the axis passes through and the binding substitutes",
			vars: decls(listDecl("metrics", template.VarField)),
			body: `{"windows": [{"type": "WIN_LAG", "field": "x", "label": "lag{{k}}",
				"order_by": [{"$each": "metrics", "as": "m", "body": {"field": {"$var": "m"}}}],
				"params": {"k": {"$var": "k"}},
				"for_each": {"axes": [{"name": "k", "values": [1, 2]}]}}]}`,
			supplied: map[string]any{"metrics": []any{"week"}},
			wantJSON: `{"windows": [{"type": "WIN_LAG", "field": "x", "label": "lag{{k}}",
				"order_by": [{"field": "week"}],
				"params": {"k": {"$var": "k"}},
				"for_each": {"axes": [{"name": "k", "values": [1, 2]}]}}]}`,
		},
		{
			name:     "an item is spliced as data and never re-walked",
			vars:     decls(listDecl("labels", template.VarString)),
			body:     `{"aggregations": [{"$each": "labels", "as": "l", "body": {"type": "AGG_COUNT", "label": "{{l}}"}}]}`,
			supplied: map[string]any{"labels": []any{"{{l}}", "{{other}}"}},
			wantJSON: `{"aggregations": [{"type": "AGG_COUNT", "label": "{{l}}"}, {"type": "AGG_COUNT", "label": "{{other}}"}]}`,
		},
		{
			name:     "a guard naming the binding always passes",
			vars:     decls(listDecl("metrics", template.VarField)),
			body:     `{"aggregations": [{"$each": "metrics", "as": "m", "body": {"$when": "m", "type": "AGG_SUM", "field": {"$var": "m"}}}]}`,
			supplied: map[string]any{"metrics": []any{"a"}},
			wantJSON: `{"aggregations": [{"type": "AGG_SUM", "field": "a"}]}`,
		},
		{
			name:     "booleans and dates interpolate as their text",
			vars:     decls(listDecl("flags", template.VarBoolean), listDecl("days", template.VarDate)),
			body:     `{"aggregations": [{"$each": "flags", "as": "f", "body": "f={{f}}"}, {"$each": "days", "as": "d", "body": "d={{d}}"}]}`,
			supplied: map[string]any{"flags": []any{true, false}, "days": []any{"2024-03-04"}},
			wantJSON: `{"aggregations": ["f=true", "f=false", "d=2024-03-04"]}`,
		},
	})
}

// eachFault is one declaration-time `$each` refusal: Validate reports
// code at path, naming variable when set.
type eachFault struct {
	name     string
	vars     []*template.Variable
	body     string
	supplied map[string]any // a render input that walks the faulty node
	code     perr.Code
	path     string
	variable string
}

// eachFaults are the `$each` refusals Validate and the render walk share
// (each.go). Every row's supplied map resolves the list it repeats over,
// so the render walk reaches the faulty node.
var eachFaults = []eachFault{
	{name: "a block as an object value", vars: decls(listDecl("l", template.VarField)),
		body: `{"group": {"$each": "l", "as": "x", "body": "{{x}}"}}`, supplied: map[string]any{"l": []any{"a"}},
		code: perr.PULSE_TEMPLATE_INVALID, path: "body.group"},
	{name: "a block as a block's body", vars: decls(listDecl("l", template.VarField)),
		body:     `{"aggregations": [{"$each": "l", "as": "x", "body": {"$each": "l", "as": "y", "body": "{{y}}"}}]}`,
		supplied: map[string]any{"l": []any{"a"}}, code: perr.PULSE_TEMPLATE_INVALID, path: "body.aggregations[0].body"},
	{name: "an unrecognised key", vars: decls(listDecl("l", template.VarField)),
		body: `{"aggregations": [{"$each": "l", "as": "x", "body": "{{x}}", "label": "q"}]}`, supplied: map[string]any{"l": []any{"a"}},
		code: perr.PULSE_TEMPLATE_INVALID, path: "body.aggregations[0].label"},
	{name: "a non-string list name", vars: decls(listDecl("l", template.VarField)),
		body: `{"aggregations": [{"$each": 3, "as": "x", "body": "{{x}}"}]}`, supplied: map[string]any{"l": []any{"a"}},
		code: perr.PULSE_TEMPLATE_INVALID, path: "body.aggregations[0]"},
	{name: "an undeclared list", vars: decls(listDecl("l", template.VarField)),
		body: `{"aggregations": [{"$each": "nope", "as": "x", "body": "{{x}}"}]}`, supplied: map[string]any{"l": []any{"a"}},
		code: perr.PULSE_TEMPLATE_INVALID, path: "body.aggregations[0]", variable: "nope"},
	{name: "a non-list variable", vars: decls(varDecl("s", template.VarString)),
		body: `{"aggregations": [{"$each": "s", "as": "x", "body": "{{x}}"}]}`, supplied: map[string]any{"s": "a"},
		code: perr.PULSE_TEMPLATE_INVALID, path: "body.aggregations[0]", variable: "s"},
	{name: "an absent binding name", vars: decls(listDecl("l", template.VarField)),
		body: `{"aggregations": [{"$each": "l", "body": "a"}]}`, supplied: map[string]any{"l": []any{"a"}},
		code: perr.PULSE_TEMPLATE_INVALID, path: "body.aggregations[0].as"},
	{name: "a templated binding name", vars: decls(listDecl("l", template.VarField), varDecl("n", template.VarString)),
		body: `{"aggregations": [{"$each": "l", "as": "{{n}}", "body": "a"}]}`, supplied: map[string]any{"l": []any{"a"}},
		code: perr.PULSE_TEMPLATE_INVALID, path: "body.aggregations[0].as"},
	{name: "an absent body", vars: decls(listDecl("l", template.VarField)),
		body: `{"aggregations": [{"$each": "l", "as": "x"}]}`, supplied: map[string]any{"l": []any{"a"}},
		code: perr.PULSE_TEMPLATE_INVALID, path: "body.aggregations[0].body"},
	{name: "a null body", vars: decls(listDecl("l", template.VarField)),
		body: `{"aggregations": [{"$each": "l", "as": "x", "body": null}]}`, supplied: map[string]any{"l": []any{"a"}},
		code: perr.PULSE_TEMPLATE_INVALID, path: "body.aggregations[0].body"},
	{name: "the binding referenced outside its body", vars: decls(listDecl("l", template.VarField)),
		body:     `{"aggregations": [{"$each": "l", "as": "x", "body": "a"}, {"type": "AGG_SUM", "field": {"$var": "x"}}]}`,
		supplied: map[string]any{"l": []any{"a"}}, code: perr.PULSE_TEMPLATE_INVALID, path: "body.aggregations[1].field", variable: "x"},
	{name: "a binding named like a declared variable", vars: decls(listDecl("l", template.VarField), varDecl("x", template.VarString)),
		body: `{"aggregations": [{"$each": "l", "as": "x", "body": "a"}]}`, supplied: map[string]any{"l": []any{"a"}, "x": "q"},
		code: perr.PULSE_TEMPLATE_AXIS_COLLISION, path: "body.aggregations[0].as", variable: "x"},
	{name: "a binding named like an enclosing binding", vars: decls(listDecl("l", template.VarField)),
		body:     `{"crosstabs": [{"$each": "l", "as": "x", "body": {"rows": [{"$each": "l", "as": "x", "body": "{{x}}"}]}}]}`,
		supplied: map[string]any{"l": []any{"a"}}, code: perr.PULSE_TEMPLATE_AXIS_COLLISION, path: "body.crosstabs[0].body.rows[0].as", variable: "x"},
	{name: "a binding named like an enclosing for_each axis", vars: decls(listDecl("l", template.VarField)),
		body: `{"windows": [{"type": "WIN_LAG", "field": "x", "order_by": [{"$each": "l", "as": "k", "body": {"field": "{{k}}"}}],
			"for_each": {"axes": [{"name": "k", "values": [1]}]}}]}`,
		supplied: map[string]any{"l": []any{"a"}}, code: perr.PULSE_TEMPLATE_AXIS_COLLISION, path: "body.windows[0].order_by[0].as", variable: "k"},
	{name: "a for_each axis in the body named like the binding", vars: decls(listDecl("l", template.VarField)),
		body: `{"windows": [{"$each": "l", "as": "k", "body": {"type": "WIN_LAG", "field": "{{k}}",
			"for_each": {"axes": [{"name": "k", "values": [1]}]}}}]}`,
		supplied: map[string]any{"l": []any{"a"}}, code: perr.PULSE_TEMPLATE_AXIS_COLLISION, path: "body.windows[0].body.for_each.axes[0].name", variable: "k"},
}

// TestValidate_EachFaults: every `$each` refusal is an author error
// raised at declaration (Validate — so a store refuses the file at
// pulse.New), with the stated code, body path and variable.
func TestValidate_EachFaults(t *testing.T) {
	t.Parallel()

	for _, tt := range eachFaults {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := template.Validate(renderTmpl(tt.vars, tt.body))
			assertEachFault(t, "Validate", err, tt)
		})
	}
}

// TestEach_ValidateRenderParity is "validation and render share one rule
// set": the render walk, run with no declaration validation before it,
// refuses every eachFaults body itself, with Validate's code, path and
// variable.
func TestEach_ValidateRenderParity(t *testing.T) {
	t.Parallel()

	for _, tt := range eachFaults {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out, err := template.RenderUnvalidated(renderTmpl(tt.vars, tt.body), tt.supplied)
			if err == nil {
				t.Fatalf("render walk = %v, want the refusal Validate raises", out)
			}
			assertEachFault(t, "render walk", err, tt)
		})
	}
}

func assertEachFault(t *testing.T, who string, err error, tt eachFault) {
	t.Helper()
	if !perr.HasCode(err, tt.code) {
		t.Fatalf("%s = %v, want %s", who, err, tt.code)
	}
	ce := codedError(t, err)
	if got := ce.Details["path"]; got != tt.path {
		t.Errorf("%s details.path = %v, want %q", who, got, tt.path)
	}
	if tt.variable != "" {
		if got := ce.Details[perr.DetailVariable]; got != tt.variable {
			t.Errorf("%s details.variable = %v, want %q", who, got, tt.variable)
		}
	}
}

// TestValidate_EachRootRefused: the root body is an object position, so
// a block there is refused like anywhere outside an array.
func TestValidate_EachRootRefused(t *testing.T) {
	t.Parallel()

	tm := renderTmpl(decls(listDecl("l", template.VarField)), `{"$each": "l", "as": "x", "body": {"label": "{{x}}"}}`)
	err := template.Validate(tm)
	if !perr.HasCode(err, perr.PULSE_TEMPLATE_INVALID) || codedError(t, err).Details["path"] != "body" {
		t.Fatalf("Validate = %v, want PULSE_TEMPLATE_INVALID at body", err)
	}
}

// TestTemplateExprSplice_EachBindingRefused: a `{{binding}}` token inside
// an expression slot in a block's body is refused like a variable's,
// naming the binding; a whole-value marker supplying the expression is
// allowed. The body is matched under the block's array key path.
func TestTemplateExprSplice_EachBindingRefused(t *testing.T) {
	t.Parallel()

	tm := renderTmpl(decls(listDecl("waves", template.VarInteger)),
		`{"filterers": [{"$each": "waves", "as": "w", "body": {"type": "FILTER_EXPRESSION", "expression": "wave != {{w}}"}}]}`)
	err := template.Validate(tm)
	if !perr.HasCode(err, perr.PULSE_TEMPLATE_EXPR_SPLICE) {
		t.Fatalf("Validate = %v, want PULSE_TEMPLATE_EXPR_SPLICE", err)
	}
	ce := codedError(t, err)
	if ce.Details[perr.DetailVariable] != "w" || ce.Details["path"] != "body.filterers[0].body.expression" ||
		ce.Details["slot"] != exprslots.SlotExpression {
		t.Errorf("details = %v, want variable w, the body path and the expression slot", ce.Details)
	}
	if !strings.Contains(ce.Message, `"$each" binding`) {
		t.Errorf("message = %q, want it to name a $each binding", ce.Message)
	}

	ok := renderTmpl(decls(listDecl("exprs", template.VarString)),
		`{"filterers": [{"$each": "exprs", "as": "e", "body": {"type": "FILTER_EXPRESSION", "expression": {"$var": "e"}}}]}`)
	if err := template.Validate(ok); err != nil {
		t.Fatalf("Validate (whole-value marker) = %v, want nil", err)
	}
}

// TestRenderJSON_EachLimit: a render's `$each` elements are capped at
// MaxEachElements across every block, nested ones counted per outer
// item; exactly the cap renders.
func TestRenderJSON_EachLimit(t *testing.T) {
	t.Parallel()

	items := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = json.Number(strconv.Itoa(i))
		}
		return out
	}
	flat := renderTmpl(decls(listDecl("ids", template.VarInteger)),
		`{"filterers": [{"type": "FILTER_INCLUDE", "field": "s", "values": [{"$each": "ids", "as": "i", "body": {"$var": "i"}}]}]}`)

	if _, err := template.RenderJSON(flat, map[string]any{"ids": items(template.MaxEachElements)}); err != nil {
		t.Fatalf("RenderJSON(at the cap) = %v, want nil", err)
	}
	err := func() error {
		_, err := template.RenderJSON(flat, map[string]any{"ids": items(template.MaxEachElements + 1)})
		return err
	}()
	if !perr.HasCode(err, perr.PULSE_TEMPLATE_EACH_LIMIT) {
		t.Fatalf("RenderJSON(over the cap) = %v, want PULSE_TEMPLATE_EACH_LIMIT", err)
	}
	ce := codedError(t, err)
	if ce.Details[perr.DetailVariable] != "ids" || ce.Details["limit"] != template.MaxEachElements ||
		ce.Details["elements"] != template.MaxEachElements+1 || ce.Details["path"] != "body.filterers[0].values[0]" {
		t.Errorf("details = %v, want variable ids, the cap, the count and the block path", ce.Details)
	}

	// 100 outer items each expanding 100 inner ones is 100 + 100*100 >
	// the cap, though no single list is near it.
	nested := renderTmpl(decls(listDecl("a", template.VarInteger), listDecl("b", template.VarInteger)),
		`{"crosstabs": [{"$each": "a", "as": "x", "body": {"rows": [{"$each": "b", "as": "y", "body": "{{x}}_{{y}}"}]}}]}`)
	if _, err := template.RenderJSON(nested, map[string]any{"a": items(100), "b": items(100)}); !perr.HasCode(err, perr.PULSE_TEMPLATE_EACH_LIMIT) {
		t.Fatalf("RenderJSON(nested cross product) = %v, want PULSE_TEMPLATE_EACH_LIMIT", err)
	}
	if _, err := template.RenderJSON(nested, map[string]any{"a": items(99), "b": items(99)}); err != nil {
		t.Fatalf("RenderJSON(nested under the cap) = %v, want nil", err)
	}
}

// TestRender_EachDecodesToTypedRequest: a rendered expansion strict-decodes
// into the target request — the elements are real operator slots.
func TestRender_EachDecodesToTypedRequest(t *testing.T) {
	t.Parallel()

	tm := renderTmpl(decls(listDecl("metrics", template.VarField)),
		`{"aggregations": [{"$each": "metrics", "as": "m", "body": {"type": "AGG_SUM", "field": {"$var": "m"}, "label": "sum_{{m}}"}}]}`)
	r, err := template.Render(tm, map[string]any{"metrics": []any{"spend", "reach"}})
	if err != nil {
		t.Fatalf("Render = %v", err)
	}
	if got := len(r.Request.Aggregations); got != 2 {
		t.Fatalf("len(Aggregations) = %d, want 2", got)
	}
	if a := r.Request.Aggregations[1]; a.Field != "reach" || a.Label != "sum_reach" {
		t.Errorf("Aggregations[1] = %+v, want field reach, label sum_reach", a)
	}
}
