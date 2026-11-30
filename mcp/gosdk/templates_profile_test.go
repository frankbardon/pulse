package gosdk_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/frankbardon/pulse"
	"github.com/frankbardon/pulse/mcp/gosdk"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/afero"
)

// TestRegister_TemplatesToolsFollowCapability pins pulse_templates and
// pulse_template_render to capability:templates: an instance hiding the
// capability mounts neither, one enabling it mounts both, and a client
// lists the template (no host path on the wire) and renders it — while
// gosdk.RegisteredTools stays the GLOBAL list either way.
func TestRegister_TemplatesToolsFollowCapability(t *testing.T) {
	t.Parallel()

	tools := []string{"pulse_templates", "pulse_template_render"}
	for _, tool := range tools {
		if !slices.Contains(gosdk.RegisteredTools(), tool) {
			t.Fatalf("gosdk.RegisteredTools() lacks %s", tool)
		}
	}
	for _, tc := range []struct {
		name    string
		profile []string
		mounted bool
	}{
		{name: "hidden", profile: []string{"capability:process"}, mounted: false},
		{name: "enabled", profile: []string{"capability:process", "capability:templates"}, mounted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fsys := afero.NewMemMapFs()
			if err := afero.WriteFile(fsys, "/srv/templates/daily.json", []byte(
				`{"description":"Daily rows","target":"sample","variables":[{"name":"n","type":"integer","default":5}],`+
					`"body":{"cohort":{"filename":"ops.pulse"},"n":{"$var":"n"}}}`), 0o644); err != nil {
				t.Fatal(err)
			}
			p, err := pulse.New(pulse.Options{
				FS:             fsys,
				TemplateDirs:   []string{"/srv/templates"},
				FeatureProfile: &pulse.FeatureProfile{Features: tc.profile},
			})
			if err != nil {
				t.Fatalf("pulse.New: %v", err)
			}
			srv := newServer()
			if err := gosdk.Register(srv, p, gosdk.Config{Version: "9.9.9", DisableCohortScan: true}); err != nil {
				t.Fatalf("Register: %v", err)
			}
			c, cancel := connect(t, srv)
			defer cancel()
			listed := toolNames(t, c)
			for _, tool := range tools {
				if got := slices.Contains(listed, tool); got != tc.mounted {
					t.Fatalf("%s mounted = %v, want %v", tool, got, tc.mounted)
				}
			}
			if !tc.mounted {
				return
			}
			call := func(tool string, args map[string]any) string {
				res, err := c.CallTool(context.Background(), &mcpsdk.CallToolParams{Name: tool, Arguments: args})
				if err != nil || res.IsError {
					t.Fatalf("CallTool %s: err=%v result=%s", tool, err, res.Content[0].(*mcpsdk.TextContent).Text)
				}
				return res.Content[0].(*mcpsdk.TextContent).Text
			}
			list := call("pulse_templates", map[string]any{})
			if strings.Contains(list, "/srv/templates") || !strings.Contains(list, `"name":"daily"`) {
				t.Errorf("pulse_templates list = %s", list)
			}
			var out struct {
				Target   string          `json:"target"`
				Rendered json.RawMessage `json:"rendered"`
			}
			if err := json.Unmarshal([]byte(call("pulse_template_render", map[string]any{"name": "daily", "vars": map[string]any{"n": 7}})), &out); err != nil {
				t.Fatal(err)
			}
			if out.Target != "sample" || string(out.Rendered) != `{"cohort":{"filename":"ops.pulse"},"n":7}` {
				t.Errorf("render = %+v (rendered %s)", out, out.Rendered)
			}
		})
	}
}
