package pulse

import (
	"context"
	"testing"

	perr "github.com/frankbardon/pulse/errors"
	"github.com/spf13/afero"
)

// TestTemplateEach_AcceptancePath is `$each` end to end through the
// facade: a template repeating a FILTER_INCLUDE value per wave (as
// text, since the slot holds strings) and an aggregation per label
// renders to a typed request whose slots Process executes — the expanded filter keeps exactly the listed waves, and
// each expanded aggregation reports under its own label.
func TestTemplateEach_AcceptancePath(t *testing.T) {
	t.Parallel()

	memFs := afero.NewMemMapFs()
	buildWaveCohort(t, memFs, "panel.pulse")
	dir := "/templates"
	writeTmplOn(t, memFs, dir, "panel/waves.json", `{"target": "request",
  "variables": [
    {"name": "waves", "type": "list", "items": "integer", "required": true},
    {"name": "labels", "type": "list", "items": "string", "default": ["a", "b"]}
  ],
  "body": {"cohort": {"filename": "panel.pulse"},
    "filterers": [{"type": "FILTER_INCLUDE", "field": "wave",
      "values": [{"$each": "waves", "as": "w", "body": "{{w}}"}]}],
    "aggregations": [{"$each": "labels", "as": "l",
      "body": {"type": "AGG_SUM", "field": "amount", "label": "total_{{l}}"}}]}}`)
	p, err := New(Options{FS: memFs, TemplateDirs: []string{dir}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req, err := p.RenderTemplateRequest("panel/waves", map[string]any{"waves": []any{3, 7, 120}})
	if err != nil {
		t.Fatalf("RenderTemplateRequest = %v", err)
	}
	if got := len(req.Aggregations); got != 2 {
		t.Fatalf("len(Aggregations) = %d, want one per default label", got)
	}
	resp, err := p.Process(context.Background(), req)
	if err != nil {
		t.Fatalf("Process = %v", err)
	}
	if len(resp.Data) != 1 {
		t.Fatalf("Data = %v, want one ungrouped row", resp.Data)
	}
	for _, key := range []string{"total_a", "total_b"} {
		if v, _ := numericCell(resp.Data[0][key]); v != 6 {
			t.Errorf("%s = %v, want 6 (three kept waves of amount 2)", key, resp.Data[0][key])
		}
	}
}

// TestTemplateEach_RefusedAtNew: a `$each` author fault is a declaration
// error, so the store refuses the file at pulse.New with its code.
func TestTemplateEach_RefusedAtNew(t *testing.T) {
	t.Parallel()

	dir := tmplDir(t)
	writeTmpl(t, dir, "panel/misplaced.json", `{"target": "request",
  "variables": [{"name": "waves", "type": "list", "items": "integer"}],
  "body": {"cohort": {"filename": "panel.pulse"},
    "params": {"$each": "waves", "as": "w", "body": {"$var": "w"}}}}`)
	_, err := New(Options{FS: tmplFS, TemplateDirs: []string{dir}})
	ce := codedErr(t, err, perr.PULSE_TEMPLATE_INVALID)
	if ce.Details["path"] != "body.params" {
		t.Errorf("details %+v, want the block's body path", ce.Details)
	}
}
