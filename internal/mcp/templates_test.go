package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"strings"
	"testing"

	"github.com/frankbardon/pulse"
	"github.com/frankbardon/pulse/encoding"
	perr "github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/mcp/toolmeta"
	"github.com/frankbardon/pulse/internal/pathq"
	"github.com/spf13/afero"
)

// templateHostRoots are the host template directories the MCP fixtures
// configure; no tool output may name them.
var templateHostRoots = []string{"/host/team", "/host/base"}

const revenueTemplate = `{"description":"Revenue by bucket","target":"request",
"variables":[{"name":"metric","type":"field","required":true},
 {"name":"bucket","type":"integer","default":10},
 {"name":"segs","type":"list","items":"string"}],
"body":{"cohort":{"filename":"sales.pulse"},
 "aggregations":[{"type":"AGG_SUM","field":{"$var":"metric"}}],
 "groups":[{"type":"GROUP_NUMERIC_BIN","field":{"$var":"metric"},"interval":{"$var":"bucket"}},
  {"$each":"segs","$when":"segs","as":"s","body":{"type":"GROUP_CATEGORY","field":"{{s}}"}}]}}`

// templatesFixture builds an instance over two template roots: the
// first root's finance/revenue shadows the second's, ops/daily is
// healthy at startup. It returns the instance and its filesystem so a
// test can break files after startup.
func templatesFixture(t *testing.T) (*pulse.Pulse, afero.Fs) {
	t.Helper()
	fsys := afero.NewMemMapFs()
	write := func(path, body string) {
		if err := afero.WriteFile(fsys, path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("/host/team/finance/revenue.json", revenueTemplate)
	write("/host/base/finance/revenue.json", `{"target":"request","body":{"cohort":{"filename":"base.pulse"}}}`)
	write("/host/team/ops/daily.json", `{"description":"Daily rows","target":"sample","body":{"cohort":{"filename":"ops.pulse"}}}`)
	p, err := pulse.New(pulse.Options{FS: fsys, TemplateDirs: templateHostRoots})
	if err != nil {
		t.Fatalf("pulse.New: %v", err)
	}
	return p, fsys
}

// slashed rewrites every backslash spelling in text (a Windows path,
// bare or JSON-escaped) to forward slashes, so a host path is found
// whichever separator the library joined it with.
func slashed(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, `\\`, "/"), `\`, "/")
}

// assertNoHostPath fails when text names a configured template root, in
// either separator spelling.
func assertNoHostPath(t *testing.T, what, text string) {
	t.Helper()
	for _, root := range templateHostRoots {
		if strings.Contains(slashed(text), root) {
			t.Errorf("%s names host path %s:\n%s", what, root, text)
		}
	}
}

// TestPulseTemplates_ListStripsHostPaths: the listing carries no host
// path — the library's Path is dropped, Shadows becomes shadow_count, a
// broken file's fault names it directory-relative — while the library
// listing it projects still carries all three.
func TestPulseTemplates_ListStripsHostPaths(t *testing.T) {
	t.Parallel()

	p, fsys := templatesFixture(t)
	// Break ops/daily after startup (served from its last good parse)
	// and add new/bad, which never parses.
	if err := afero.WriteFile(fsys, "/host/team/ops/daily.json", []byte(`{"target":`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := afero.WriteFile(fsys, "/host/team/new/bad.json", []byte(`{"target":"request","body":{},"bogus":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.ReloadTemplates(); err != nil {
		t.Fatalf("ReloadTemplates: %v", err)
	}
	raw, _ := json.Marshal(p.ListTemplates())
	if lib := slashed(string(raw)); !strings.Contains(lib, "/host/team/finance/revenue.json") || !strings.Contains(lib, "/host/base/finance/revenue.json") {
		t.Fatalf("library listing lost its paths (the fixture proves nothing): %s", raw)
	}

	raw = invokeTool(t, p, Config{}, toolmeta.ToolTemplates, `{}`)
	assertNoHostPath(t, "pulse_templates list", string(raw))
	var out struct {
		Templates []TemplateEntry `json:"templates"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	byName := map[string]TemplateEntry{}
	for _, e := range out.Templates {
		byName[e.Name] = e
	}
	if len(out.Templates) != 3 {
		t.Fatalf("templates = %+v", out.Templates)
	}
	if e := byName["finance/revenue"]; e.ShadowCount != 1 || e.Target != "request" || strings.Join(e.Variables, ",") != "metric,bucket,segs" || e.Broken {
		t.Errorf("finance/revenue = %+v", e)
	}
	if e := byName["ops/daily"]; !e.Broken || e.Target != "sample" || !strings.Contains(e.Error, "ops/daily.json") {
		t.Errorf("ops/daily = %+v (want broken, last good target, error naming ops/daily.json)", e)
	}
	if e := byName["new/bad"]; !e.Broken || e.Target != "" || !strings.Contains(e.Error, "new/bad.json") {
		t.Errorf("new/bad = %+v (want broken, no target, error naming new/bad.json)", e)
	}

	// A name that never parsed is PULSE_TEMPLATE_INVALID on get and on
	// render, its file directory-relative in message and details.
	for _, tc := range []struct{ tool, args string }{
		{toolmeta.ToolTemplates, `{"name":"new/bad"}`},
		{toolmeta.ToolTemplateRender, `{"name":"new/bad"}`},
	} {
		_, err := invokeToolErr(t, p, tc.tool, tc.args)
		var ce *perr.CodedError
		if !stderrors.As(err, &ce) || ce.Code != perr.PULSE_TEMPLATE_INVALID {
			t.Fatalf("%s %s: err = %v, want PULSE_TEMPLATE_INVALID", tc.tool, tc.args, err)
		}
		body, _ := json.Marshal(map[string]any{"message": ce.Message, "details": ce.Details})
		assertNoHostPath(t, tc.tool+" error", string(body))
		if ce.Details["file"] != "new/bad.json" || ce.Details["template"] != "new/bad" || !strings.Contains(ce.Message, "new/bad.json") {
			t.Errorf("%s error = %s", tc.tool, body)
		}
	}
}

// TestPulseTemplates_GetDeclarations: get returns each variable's full
// declaration and the target, with no body and no path; an empty
// catalog lists [] (never null); an unknown name keeps its code.
func TestPulseTemplates_GetDeclarations(t *testing.T) {
	t.Parallel()

	p, _ := templatesFixture(t)
	raw := invokeTool(t, p, Config{}, toolmeta.ToolTemplates, `{"name":"finance/revenue"}`)
	assertNoHostPath(t, "pulse_templates get", string(raw))
	var out struct {
		Template map[string]json.RawMessage `json:"template"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	if _, ok := out.Template["body"]; ok {
		t.Errorf("get carries the body: %s", raw)
	}
	if string(out.Template["target"]) != `"request"` || !strings.Contains(string(out.Template["variables"]), `{"name":"bucket","type":"integer","default":10}`) {
		t.Errorf("get = %s", raw)
	}

	empty, err := pulse.New(pulse.Options{FS: afero.NewMemMapFs()})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(invokeTool(t, empty, Config{}, toolmeta.ToolTemplates, `{}`)); got != `{"templates":[]}` {
		t.Errorf("empty catalog lists %s, want {\"templates\":[]}", got)
	}
	_, err = invokeToolErr(t, p, toolmeta.ToolTemplates, `{"name":"nope"}`)
	if !perr.HasCode(err, perr.PULSE_TEMPLATE_NOT_FOUND) {
		t.Errorf("unknown name: %v", err)
	}
	if _, err := invokeToolErr(t, p, toolmeta.ToolTemplates, `{"nmae":"x"}`); err == nil {
		t.Error("a misspelled argument was accepted")
	}
}

// TestPulseTemplateRender_EchoesRenderedJSON: render returns the
// library's Rendered.JSON byte for byte — an integer past float64's
// exact range keeps every digit, a $each block expands — and refusals
// keep their PULSE_TEMPLATE_* codes.
func TestPulseTemplateRender_EchoesRenderedJSON(t *testing.T) {
	t.Parallel()

	p, _ := templatesFixture(t)
	args := `{"name":"finance/revenue","vars":{"metric":"rev","bucket":12345678901234567,"segs":["north","south"]}}`
	res, err := invokeToolErr(t, p, toolmeta.ToolTemplateRender, args)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	out := res.(TemplateRenderOut)
	want, err := p.RenderTemplate("finance/revenue", map[string]any{
		"metric": "rev", "bucket": json.Number("12345678901234567"), "segs": []any{"north", "south"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.Name != "finance/revenue" || out.Target != "request" || string(out.Rendered) != string(want.JSON) {
		t.Fatalf("render = %+v\nwant rendered %s", out, want.JSON)
	}
	if !strings.Contains(string(out.Rendered), `"interval":12345678901234567`) || strings.Count(string(out.Rendered), "GROUP_CATEGORY") != 2 {
		t.Errorf("rendered = %s", out.Rendered)
	}

	for _, tc := range []struct {
		args string
		code perr.Code
	}{
		{`{"name":"finance/revenue"}`, perr.PULSE_TEMPLATE_VAR_MISSING},
		{`{"name":"finance/revenue","vars":{"metric":"x","nope":1}}`, perr.PULSE_TEMPLATE_VAR_UNKNOWN},
		{`{"name":"finance/revenue","vars":{"metric":"x","bucket":1.5}}`, perr.PULSE_TEMPLATE_VAR_TYPE},
		{`{"name":"nope"}`, perr.PULSE_TEMPLATE_NOT_FOUND},
		{`{}`, perr.SERVICE_VALIDATION},
	} {
		if _, err := invokeToolErr(t, p, toolmeta.ToolTemplateRender, tc.args); !perr.HasCode(err, tc.code) {
			t.Errorf("%s: err = %v, want %s", tc.args, err, tc.code)
		}
	}
}

// TestWithoutTemplatePath: a filesystem fault (DATA_FILE, the file under
// details.path, quoted in the message) and a document fault (details.file,
// a body details.path kept) both lose the host path; a fault naming no
// file is returned as is.
func TestWithoutTemplatePath(t *testing.T) {
	t.Parallel()

	ioFault := perr.NewCodedErrorWithDetails(perr.DATA_FILE,
		`reading template file "/host/team/ops/daily.json": open /host/team/ops/daily.json: permission denied`,
		map[string]any{"path": "/host/team/ops/daily.json"})
	got := withoutTemplatePath("ops/daily", ioFault)
	var ce *perr.CodedError
	if !stderrors.As(got, &ce) || ce.Code != perr.DATA_FILE || ce.Details["path"] != "ops/daily.json" ||
		ce.Message != `reading template file "ops/daily.json": open ops/daily.json: permission denied` {
		t.Errorf("DATA_FILE rewritten to %#v", got)
	}

	docFault := perr.NewCodedErrorWithDetails(perr.PULSE_TEMPLATE_EXPR_SPLICE,
		"template file /host/team/ops/daily.json: splice",
		map[string]any{"file": "/host/team/ops/daily.json", "path": "body.filter.expression", "template": "ops/daily"})
	got = withoutTemplatePath("ops/daily", docFault)
	if !stderrors.As(got, &ce) || ce.Details["file"] != "ops/daily.json" || ce.Details["path"] != "body.filter.expression" ||
		ce.Message != "template file ops/daily.json: splice" {
		t.Errorf("document fault rewritten to %#v", got)
	}
	if docFault.Details["file"] != "/host/team/ops/daily.json" {
		t.Error("the library's error was mutated")
	}

	// A path whose quoted spelling escapes a rune (pathq.Quote, as a
	// filesystem fault writes it) is rewritten in that spelling too.
	quotedFile := `/host/te"am/ops/daily.json`
	quotedFault := perr.NewCodedErrorWithDetails(perr.PULSE_TEMPLATE_INVALID,
		"reading "+pathq.Quote(quotedFile)+"; template file "+quotedFile+": bad",
		map[string]any{"file": quotedFile})
	got = withoutTemplatePath("ops/daily", quotedFault)
	if !stderrors.As(got, &ce) || ce.Message != `reading "ops/daily.json"; template file ops/daily.json: bad` {
		t.Errorf("quoted path rewritten to %#v", got)
	}

	plain := perr.NewCodedErrorWithDetails(perr.PULSE_TEMPLATE_VAR_TYPE, "x", map[string]any{"path": "body.x"})
	if got := withoutTemplatePath("ops/daily", plain); got != error(plain) {
		t.Errorf("a fault naming no file was rewritten: %#v", got)
	}
}

// TestPulseTemplates_GetBoundToCohort: get with a cohort returns the
// library's DescribeTemplate verbatim — the field variable lists the
// cohort's fields of its class, a categorical one its dictionary — and
// echoes the cohort; without a cohort no field list appears; a cohort
// without a name is refused; an unopenable cohort keeps its code.
func TestPulseTemplates_GetBoundToCohort(t *testing.T) {
	t.Parallel()

	fsys := afero.NewMemMapFs()
	var buf bytes.Buffer
	if err := encoding.WriteHeader(&buf); err != nil {
		t.Fatal(err)
	}
	region := encoding.NewDictionary()
	for _, v := range []string{"north", "south"} {
		if _, err := region.Add(v); err != nil {
			t.Fatal(err)
		}
	}
	schema := &encoding.Schema{Fields: []encoding.Field{
		{Name: "age", Type: encoding.FieldTypeU8},
		{Name: "region", Type: encoding.FieldTypeCategoricalU8, ByteOffset: 1, Dictionary: region},
	}}
	if err := encoding.WriteSchema(&buf, schema); err != nil {
		t.Fatal(err)
	}
	buf.Write(make([]byte, 4*schema.RecordByteSize()))
	for path, body := range map[string]string{
		"sales.pulse": buf.String(),
		"/host/team/by.json": `{"target":"request","variables":[{"name":"dim","type":"field","class":"categorical"},{"name":"n","type":"integer"}],` +
			`"body":{"cohort":{"filename":"sales.pulse"},"groups":[{"type":"GROUP_CATEGORY","field":{"$var":"dim"}}]}}`,
	} {
		if err := afero.WriteFile(fsys, path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := pulse.New(pulse.Options{FS: fsys, TemplateDirs: []string{"/host/team"}})
	if err != nil {
		t.Fatal(err)
	}

	raw := invokeTool(t, p, Config{}, toolmeta.ToolTemplates, `{"name":"by","cohort":"sales.pulse"}`)
	assertNoHostPath(t, "pulse_templates get bound", string(raw))
	want, err := p.DescribeTemplate(context.Background(), "by", "sales.pulse")
	if err != nil {
		t.Fatal(err)
	}
	wantVars, _ := json.Marshal(want.Variables)
	var out struct {
		Template struct {
			Cohort    string          `json:"cohort"`
			Variables json.RawMessage `json:"variables"`
		} `json:"template"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	if out.Template.Cohort != "sales.pulse" || string(out.Template.Variables) != string(wantVars) {
		t.Fatalf("bound get = %s\nwant variables %s", raw, wantVars)
	}
	if !strings.Contains(string(raw), `"fields":[{"name":"region","type":"categorical_u8","class":"categorical","dictionary":{"total_entries":2,"truncated":false,"values":["north","south"]}}]`) {
		t.Errorf("bound get lacks the region binding: %s", raw)
	}

	unbound := string(invokeTool(t, p, Config{}, toolmeta.ToolTemplates, `{"name":"by"}`))
	if strings.Contains(unbound, `"fields"`) || strings.Contains(unbound, `"cohort"`) {
		t.Errorf("unbound get binds a cohort: %s", unbound)
	}
	if _, err := invokeToolErr(t, p, toolmeta.ToolTemplates, `{"cohort":"sales.pulse"}`); !perr.HasCode(err, perr.SERVICE_VALIDATION) {
		t.Errorf("cohort without name: %v", err)
	}
	if _, err := invokeToolErr(t, p, toolmeta.ToolTemplates, `{"name":"by","cohort":"missing.pulse"}`); !perr.HasCode(err, perr.SERVICE_RESOURCE) {
		t.Errorf("missing cohort: %v", err)
	}
}
