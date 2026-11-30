package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frankbardon/pulse/encoding"
)

// templatesCLIFixture writes one request template under a temp
// PULSE_TEMPLATES_DIR and returns the directory.
func templatesCLIFixture(t *testing.T) string {
	t.Helper()
	withTempDataDir(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "finance"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"description":"Revenue by bucket","target":"request",
"variables":[{"name":"metric","type":"field","required":true},
 {"name":"bucket","type":"integer","default":10},
 {"name":"segs","type":"list","items":"string"}],
"body":{"cohort":{"filename":"sales.pulse"},
 "aggregations":[{"type":"AGG_SUM","field":{"$var":"metric"}}],
 "groups":[{"type":"GROUP_NUMERIC_BIN","field":{"$var":"metric"},"interval":{"$var":"bucket"}},
  {"$each":"segs","$when":"segs","as":"s","body":{"type":"GROUP_CATEGORY","field":"{{s}}"}}]}}`
	if err := os.WriteFile(filepath.Join(root, "finance", "revenue.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PULSE_TEMPLATES_DIR", root)
	return root
}

func runTemplatesCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	root := TemplatesCommand()
	root.Writer = &buf
	err := root.Run(context.Background(), append([]string{"templates"}, args...))
	return buf.String(), err
}

// TestTemplatesCLI_ListGetRender drives the three leaves over a
// PULSE_TEMPLATES_DIR template: list keeps the host path (the CLI is the
// operator's view), get prints the declaration, render prints the
// rendered JSON verbatim — an integer past float64's exact range keeps
// every digit, and a $each block expands — and --json wraps
// {name, target, rendered}.
func TestTemplatesCLI_ListGetRender(t *testing.T) {
	// serial: t.Setenv mutates the process environment
	root := templatesCLIFixture(t)
	file := filepath.Join(root, "finance", "revenue.json")

	out, err := runTemplatesCLI(t, "list", "--json")
	if err != nil {
		t.Fatalf("list: %v\n%s", err, out)
	}
	var list struct {
		Data []struct {
			Name, Target, Path string
			Variables          []string
		}
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("decode list: %v\n%s", err, out)
	}
	if len(list.Data) != 1 || list.Data[0].Name != "finance/revenue" || list.Data[0].Target != "request" ||
		list.Data[0].Path != file || strings.Join(list.Data[0].Variables, ",") != "metric,bucket,segs" {
		t.Fatalf("list data = %+v", list.Data)
	}

	out, err = runTemplatesCLI(t, "get", "finance/revenue")
	if err != nil || !strings.Contains(out, `"type": "integer"`) || !strings.Contains(out, `"body"`) {
		t.Fatalf("get: %v\n%s", err, out)
	}

	out, err = runTemplatesCLI(t, "render", "finance/revenue", "--vars", `{"metric":"rev","bucket":12345678901234567,"segs":["a","b"]}`)
	if err != nil {
		t.Fatalf("render: %v\n%s", err, out)
	}
	if !strings.Contains(out, `"interval": 12345678901234567`) || strings.Count(out, "GROUP_CATEGORY") != 2 {
		t.Fatalf("render output:\n%s", out)
	}

	varsFile := filepath.Join(t.TempDir(), "vars.json")
	if err := os.WriteFile(varsFile, []byte(`{"metric":"rev"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = runTemplatesCLI(t, "render", "finance/revenue", "--json", "--vars", "@"+varsFile)
	if err != nil {
		t.Fatalf("render --json: %v\n%s", err, out)
	}
	var env struct {
		Data struct {
			Name, Target string
			Rendered     map[string]any
		}
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("decode render: %v\n%s", err, out)
	}
	if env.Data.Name != "finance/revenue" || env.Data.Target != "request" || env.Data.Rendered["cohort"] == nil {
		t.Fatalf("render data = %+v", env.Data)
	}
}

// TestTemplatesCLI_Refusals: a render fault keeps its PULSE_TEMPLATE_*
// code in the --json envelope, an unknown name is
// PULSE_TEMPLATE_NOT_FOUND, and a --vars value that is not one JSON
// object is CLI_INPUT before any library call.
func TestTemplatesCLI_Refusals(t *testing.T) {
	// serial: t.Setenv mutates the process environment
	templatesCLIFixture(t)
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"render", "finance/revenue", "--json"}, "PULSE_TEMPLATE_VAR_MISSING"},
		{[]string{"render", "finance/revenue", "--json", "--vars", `{"metric":"x","nope":1}`}, "PULSE_TEMPLATE_VAR_UNKNOWN"},
		{[]string{"render", "nope", "--json"}, "PULSE_TEMPLATE_NOT_FOUND"},
		{[]string{"get", "nope", "--json"}, "PULSE_TEMPLATE_NOT_FOUND"},
		{[]string{"render", "finance/revenue", "--json", "--vars", `[1]`}, "CLI_INPUT"},
		{[]string{"render", "finance/revenue", "--json", "--vars", `{"a":1} {}`}, "CLI_INPUT"},
		{[]string{"render", "finance/revenue", "--json", "--vars", "@/no/such/vars.json"}, "CLI_INPUT"},
		{[]string{"render", "--json"}, "CLI_INPUT"},
	} {
		out, _ := runTemplatesCLI(t, tc.args...)
		var env struct {
			Errors []struct{ Code string }
		}
		if err := json.Unmarshal([]byte(out), &env); err != nil || len(env.Errors) != 1 || env.Errors[0].Code != tc.code {
			t.Errorf("%v: want %s, got %s", tc.args, tc.code, out)
		}
	}
}

// TestParseTemplateVars: empty is no variables; numbers stay
// json.Number literals.
func TestParseTemplateVars(t *testing.T) {
	t.Parallel()
	if v, err := parseTemplateVars("  "); err != nil || v != nil {
		t.Fatalf("empty: %v %v", v, err)
	}
	v, err := parseTemplateVars(`{"n":18446744073709551615}`)
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := v["n"].(json.Number); !ok || n.String() != "18446744073709551615" {
		t.Fatalf("n = %#v", v["n"])
	}
	for _, bad := range []string{"null", "1", `"x"`, `{"a":1}x`, "{"} {
		if _, err := parseTemplateVars(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

// TestTemplatesCLI_GetBoundToCohort: `templates get NAME --cohort PATH`
// prints DescribeTemplate — the field variable lists the cohort's
// fields, no body — under --json as the envelope's data; an unopenable
// cohort keeps SERVICE_RESOURCE.
func TestTemplatesCLI_GetBoundToCohort(t *testing.T) {
	// serial: t.Setenv mutates the process environment
	templatesCLIFixture(t)
	var buf bytes.Buffer
	if err := encoding.WriteHeader(&buf); err != nil {
		t.Fatal(err)
	}
	schema := &encoding.Schema{Fields: []encoding.Field{{Name: "rev", Type: encoding.FieldTypeF64}}}
	if err := encoding.WriteSchema(&buf, schema); err != nil {
		t.Fatal(err)
	}
	buf.Write(make([]byte, 3*schema.RecordByteSize()))
	cohort := filepath.Join(t.TempDir(), "sales.pulse")
	if err := os.WriteFile(cohort, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runTemplatesCLI(t, "get", "finance/revenue", "--cohort", cohort, "--json")
	if err != nil {
		t.Fatalf("get --cohort: %v\n%s", err, out)
	}
	var env struct {
		Data struct {
			Cohort    string
			Body      json.RawMessage
			Variables []struct {
				Name   string
				Fields []struct{ Name, Type string }
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	d := env.Data
	if d.Cohort != cohort || d.Body != nil || len(d.Variables) != 3 ||
		len(d.Variables[0].Fields) != 1 || d.Variables[0].Fields[0].Name != "rev" || d.Variables[1].Fields != nil {
		t.Fatalf("get --cohort data = %+v\n%s", d, out)
	}
	if text, err := runTemplatesCLI(t, "get", "finance/revenue", "--cohort", cohort); err != nil || !strings.Contains(text, `"fields"`) {
		t.Fatalf("text get --cohort: %v\n%s", err, text)
	}
	out, _ = runTemplatesCLI(t, "get", "finance/revenue", "--cohort", filepath.Join(t.TempDir(), "missing.pulse"), "--json")
	if !strings.Contains(out, `"code":"SERVICE_RESOURCE"`) && !strings.Contains(out, `"code": "SERVICE_RESOURCE"`) {
		t.Fatalf("missing cohort: %s", out)
	}
}
