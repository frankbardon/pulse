package pulse

// TestProfileInvisibilityParity: the MCP half of the invisibility
// contract, over every published example feature profile, every
// private fixture and two inline profiles (mcp-hosts, mcp-prompts:
// invisibilityProfiles says why). Two arms:
//
//   - operators: the hidden-name parity harness (runHiddenParityWith)
//     driven through MCP tool calls — pulse_process, pulse_predict,
//     pulse_compose (slot and overlays), pulse_process_chain (stage 0,
//     stage 1, overlays), pulse_facet_schema and pulse_materialize — so a hidden operator
//     reaches a client exactly as a never-registered one does.
//   - surfaces: every rendered MCP surface (tools/list before and after
//     the bind-on-inspect rebind, prompts/list + prompts/get, resources
//     and templates, pulse://schema, the cohort resource, pulse-skill://
//     reads, the skills / examples / manifest / errors tools) names no
//     hidden operator, tool or prompt; and each hidden tool, prompt,
//     skill and example reads byte-identically (after name substitution)
//     to one that was never registered.
//
// The go-sdk client side is installed by feature_parity_mcp_bridge_test.go
// (package pulse_test), because gosdk imports this package.

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/frankbardon/pulse/descriptor"
	descx "github.com/frankbardon/pulse/internal/descriptor"
	"github.com/frankbardon/pulse/internal/testutil/didyoumeantest"
	"github.com/frankbardon/pulse/types"
	"github.com/spf13/afero"
)

// MCPParitySession is one in-memory MCP client session over one
// instance. Every byte slice is the canonical JSON a client receives.
// CallTool returns "ok: <result>", "error: <result>" (an IsError tool
// result) or "protocol error: <text>" — the harness's parityOutcome
// convention. List* return the raw listing plus the sorted names / URIs.
type MCPParitySession struct {
	CallTool              func(name string, args any) []byte
	ListTools             func() ([]byte, []string)
	ListPrompts           func() ([]byte, []string)
	GetPrompt             func(name string) []byte
	ListResources         func() ([]byte, []string)
	ListResourceTemplates func() []byte
	ReadResource          func(uri string) []byte
}

// NewMCPParitySession is installed by the package pulse_test bridge.
var NewMCPParitySession func(t *testing.T, p *Pulse) *MCPParitySession

// mcpSessions caches one session per instance for the harness arm: the
// harness calls run three times per cell (hidden, never, control).
// tools caches each session's tools/list names, listed once when the
// session opens: the arm's tool calls (process, predict, compose,
// process_chain, materialize, facet_schema) never rebind — only
// pulse_inspect and pulse_import do, and a rebind re-registers the
// same names — so the mounted set cannot move under the arm.
type mcpSessions struct {
	t     *testing.T
	by    map[*Pulse]*MCPParitySession
	tools map[*Pulse][]string
}

func (s *mcpSessions) of(p *Pulse) *MCPParitySession {
	if sess, ok := s.by[p]; ok {
		return sess
	}
	sess := NewMCPParitySession(s.t, p)
	s.by[p] = sess
	if s.tools == nil {
		s.tools = map[*Pulse][]string{}
	}
	_, s.tools[p] = sess.ListTools()
	return sess
}

// mounted reports whether p's session mounts tool. A hidden tool is a
// never-registered one — the tool-call cell below pins it — so an
// operator cell through an unmounted tool would compare two "unknown
// tool" errors and prove nothing about the operator.
func (s *mcpSessions) mounted(p *Pulse, tool string) bool {
	s.of(p)
	names := s.tools[p]
	i := sort.SearchStrings(names, tool)
	return i < len(names) && names[i] == tool
}

// mcpArgs is v as the JSON object a client sends.
func mcpArgs(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal args: %v", err)
	}
	return out
}

// mcpParityEntryPoints are the MCP twins of the facade entry points.
func mcpParityEntryPoints(sessions *mcpSessions) []parityEntryPoint {
	call := func(t *testing.T, h *parityHost, tool string, args any) ([]byte, bool) {
		if !sessions.mounted(h.p, tool) {
			return nil, false
		}
		return sessions.of(h.p).CallTool(tool, mcpArgs(t, args)), true
	}
	return []parityEntryPoint{
		{name: "MCP/pulse_process", run: func(t *testing.T, h *parityHost, c parityCategory, op string) ([]byte, bool) {
			req, ok := h.request(c, op)
			if !ok {
				return nil, false
			}
			return call(t, h, "pulse_process", req)
		}},
		{name: "MCP/pulse_predict", neverOK: predictNoErrorChannel, vacuousOK: predictCrosstabVacuous, run: func(t *testing.T, h *parityHost, c parityCategory, op string) ([]byte, bool) {
			req, ok := h.request(c, op)
			if !ok {
				return nil, false
			}
			return call(t, h, "pulse_predict", req)
		}},
		{name: "MCP/pulse_compose", run: func(t *testing.T, h *parityHost, c parityCategory, op string) ([]byte, bool) {
			req, ok := h.request(c, op)
			if !ok {
				return nil, false
			}
			return call(t, h, "pulse_compose", &ComposedRequest{Requests: []*Request{req}})
		}},
		{name: "MCP/pulse_compose/overlays", run: func(t *testing.T, h *parityHost, c parityCategory, op string) ([]byte, bool) {
			req, ok := composeOverlayRequest(h, c, op)
			if !ok {
				return nil, false
			}
			return call(t, h, "pulse_compose", req)
		}},
		{name: "MCP/pulse_process_chain/stage0", vacuousOK: chainVacuous, run: func(t *testing.T, h *parityHost, c parityCategory, op string) ([]byte, bool) {
			req, ok := h.request(c, op)
			if !ok {
				return nil, false
			}
			return call(t, h, "pulse_process_chain", &ChainRequest{
				Cohort: &types.Cohort{Filename: h.cohort},
				Stages: []*types.ChainStage{{Name: "probe", Request: req}},
			})
		}},
		{name: "MCP/pulse_process_chain/stage1", vacuousOK: chainVacuous, run: func(t *testing.T, h *parityHost, c parityCategory, op string) ([]byte, bool) {
			if c.request == nil || h.chainBase == nil || !h.p.svc.InstanceSnapshot().Enabled(string(types.AGG_SUM)) {
				return nil, false
			}
			stage1 := &types.Request{Aggregations: []*types.Aggregation{{Type: types.AGG_SUM, Field: h.chainFields.num, Label: "total"}}}
			c.request(stage1, op, h.chainFields)
			return call(t, h, "pulse_process_chain", &ChainRequest{
				Cohort: &types.Cohort{Filename: h.cohort},
				Stages: []*types.ChainStage{{Name: "base", Request: h.chainBase()}, {Name: "probe", Request: stage1}},
			})
		}},
		{name: "MCP/pulse_process_chain/overlays", run: func(t *testing.T, h *parityHost, c parityCategory, op string) ([]byte, bool) {
			if c.chain == nil || h.chainBase == nil {
				return nil, false
			}
			req := &ChainRequest{
				Cohort: &types.Cohort{Filename: h.cohort},
				Stages: []*types.ChainStage{{Name: "base", Request: h.chainBase()}},
			}
			c.chain(req, op, h.fields)
			return call(t, h, "pulse_process_chain", req)
		}},
		{name: "MCP/pulse_materialize", run: func(t *testing.T, h *parityHost, c parityCategory, op string) ([]byte, bool) {
			req, ok := h.materializeRequest(c, op)
			if !ok {
				return nil, false
			}
			return call(t, h, "pulse_materialize", map[string]any{"request": req, "out": parityMaterializeOut, "overwrite": true})
		}},
		{name: "MCP/pulse_facet_schema", run: func(t *testing.T, h *parityHost, c parityCategory, op string) ([]byte, bool) {
			if c.facet == nil {
				return nil, false
			}
			req := &types.FacetRequest{Cohort: &types.Cohort{Filename: h.cohort}, Fields: []string{h.fields.num}}
			c.facet(req, op, h.fields)
			return call(t, h, "pulse_facet_schema", req)
		}},
	}
}

// invisibilityProfiles is every profile the gate runs: the published
// examples (keyed "example-<name>", inline) and the private fixtures
// (by file name). Returns the harness profile map and the sorted keys.
func invisibilityProfiles(t *testing.T) (map[string][]string, []string) {
	t.Helper()
	inline := map[string][]string{}
	names := append([]string(nil), featureSetFixtures...)
	examples := ExampleFeatureProfiles()
	if len(examples) == 0 {
		t.Fatal("no published example feature profile: the gate would skip them")
	}
	for _, name := range examples {
		fp, err := ExampleFeatureProfile(name)
		if err != nil {
			t.Fatalf("ExampleFeatureProfile(%s): %v", name, err)
		}
		inline["example-"+name] = fp.Features
		names = append(names, "example-"+name)
	}
	// No published profile both hides an operator and mounts every
	// request-carrying tool, so the pulse_compose / pulse_process_chain /
	// pulse_facet_schema / pulse_materialize cells would never run: one inline host profile
	// adds those capabilities (and one overlay kind per host it reaches)
	// to the minimal example's operators — and the template tools, so
	// their surface cells run beside a hidden operator.
	minimal, err := ExampleFeatureProfile("minimal")
	if err != nil {
		t.Fatalf("ExampleFeatureProfile(minimal): %v", err)
	}
	inline["mcp-hosts"] = append(append([]string(nil), minimal.Features...),
		"capability:compose", "capability:process_chain", "capability:facet", "capability:crosstab", "capability:materialize",
		"capability:templates",
		"OVERLAY_SHARE_OF_ROW", "OVERLAY_DELTA_VS_SIBLING", "OVERLAY_DELTA_VS_STAGE")
	// No published profile both mounts a prompt and hides a tool its
	// body names, so the prompt-body scrub would go unchecked: a
	// prompt-only profile (no request host) hides pulse_process, which
	// both prompt bodies name.
	inline["mcp-prompts"] = []string{"mcp_extra:prompt_bootstrap", "mcp_extra:prompt_author_request", "capability:facet"}
	// Every intent prompt enabled over the minimal operators: some
	// intents survive the ontology prune (their prompts mount, bodies
	// scrubbed), the rest lose every serving operator and their
	// prompts unmount although the feature is on.
	intentPrompts := append(append([]string(nil), minimal.Features...), "capability:recommend", "capability:explain")
	for _, ip := range descx.MCPIntentPrompts() {
		intentPrompts = append(intentPrompts, ip.Feature)
	}
	inline["mcp-intent-prompts"] = intentPrompts
	names = append(names, "mcp-hosts", "mcp-prompts", "mcp-intent-prompts")
	sort.Strings(names)
	return inline, names
}

// parityTemplateRoot is the template directory the surfaces arm
// configures; parityTemplateNames are the templates it holds, the
// second shadowed by a lower-precedence root so the listing carries a
// shadow count.
const parityTemplateRoot = "/parity-templates"

var parityTemplateNames = []string{"rows/peek", "rows/region"}

// writeParityTemplates writes the surfaces arm's templates (sample and
// request targets naming no operator, so the leak sweep measures the
// tools rather than the author's body) and returns the Options mutation
// that loads them.
func writeParityTemplates(t *testing.T, fsys afero.Fs) func(*Options) {
	t.Helper()
	files := map[string]string{
		parityTemplateRoot + "/rows/peek.json": `{"description":"Peek at rows","target":"sample",` +
			`"body":{"cohort":{"filename":"` + parityCohort + `"}}}`,
		parityTemplateRoot + "/rows/region.json": `{"description":"Rows by region","target":"request",` +
			`"variables":[{"name":"field","type":"field","default":"region"}],` +
			`"body":{"cohort":{"filename":"` + parityCohort + `"},"groups":[{"field":{"$var":"field"}}]}}`,
		parityTemplateRoot + "-base/rows/region.json": `{"target":"request","body":{"cohort":{"filename":"` + parityCohort + `"}}}`,
	}
	for path, body := range files {
		if err := afero.WriteFile(fsys, path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return func(o *Options) { o.TemplateDirs = []string{parityTemplateRoot, parityTemplateRoot + "-base"} }
}

// mcpHiddenNames is what a profiled instance must never name, derived
// from the feature table independently of the scrub: every bare
// (operator) feature it hides, every MCP tool whose owning feature it
// hides, and every prompt whose feature it hides.
type mcpHiddenNames struct {
	tokens  map[string]bool // operators + tools: whole [A-Za-z0-9_] runs
	prompts []string        // prompt names carry '-': matched as substrings
	tools   []string
	// unmounted are intent prompts whose feature is enabled but whose
	// intent the ontology prune removed: absent from prompts/list and
	// read like a never-registered prompt, yet not a hidden NAME.
	unmounted []string
}

func hiddenMCPNames(t *testing.T, p *Pulse) mcpHiddenNames {
	t.Helper()
	inst := p.svc.InstanceSnapshot()
	out := mcpHiddenNames{tokens: map[string]bool{}}
	for _, n := range descx.FeatureNames() {
		if !strings.Contains(n, ":") && inst.Hidden(n) {
			out.tokens[n] = true
		}
	}
	for _, b := range descx.MCPToolBindings() {
		if b.Feature != "" && inst.Hidden(b.Feature) {
			out.tokens[b.Tool] = true
			out.tools = append(out.tools, b.Tool)
		}
	}
	for prompt, feature := range descx.MCPPromptFeatures() {
		if inst.Hidden(feature) {
			out.prompts = append(out.prompts, prompt)
		}
	}
	g := inst.Ontology()
	for _, ip := range descx.MCPIntentPrompts() {
		if inst.Hidden(ip.Feature) {
			continue
		}
		if _, ok := g.Node(descx.OntologyID(descriptor.OntologyNodeIntent, ip.Intent)); !ok {
			out.unmounted = append(out.unmounted, ip.Prompt)
		}
	}
	sort.Strings(out.tools)
	sort.Strings(out.prompts)
	sort.Strings(out.unmounted)
	if len(out.tokens) == 0 {
		t.Fatal("profile hides nothing: the sweep would be vacuous")
	}
	return out
}

// leaks returns the hidden names text carries.
func (h mcpHiddenNames) leaks(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, tok := range strings.FieldsFunc(text, func(r rune) bool {
		return r != '_' && (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z')
	}) {
		if h.tokens[tok] && !seen[tok] {
			seen[tok] = true
			out = append(out, tok)
		}
	}
	for _, pr := range h.prompts {
		if strings.Contains(text, pr) {
			out = append(out, pr)
		}
	}
	return out
}

// toolPayload decodes the text content of a successful tool result.
func toolPayload(t *testing.T, outcome []byte, into any) {
	t.Helper()
	raw, ok := strings.CutPrefix(string(outcome), "ok: ")
	if !ok {
		t.Fatalf("tool call failed: %s", outcome)
	}
	var res struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil || len(res.Content) == 0 {
		t.Fatalf("decode tool result: %v %s", err, raw)
	}
	if err := json.Unmarshal([]byte(res.Content[0].Text), into); err != nil {
		t.Fatalf("decode tool payload: %v", err)
	}
}

func listedSkills(t *testing.T, sess *MCPParitySession) []string {
	t.Helper()
	var out struct {
		Skills []struct {
			Name string `json:"name"`
		} `json:"skills"`
	}
	toolPayload(t, sess.CallTool("pulse_skills_list", map[string]any{}), &out)
	names := make([]string, len(out.Skills))
	for i, s := range out.Skills {
		names[i] = s.Name
	}
	return names
}

func listedExamples(t *testing.T, sess *MCPParitySession) []string {
	t.Helper()
	var out struct {
		Results []struct {
			Name string `json:"name"`
		} `json:"results"`
	}
	toolPayload(t, sess.CallTool("pulse_examples_search", map[string]any{}), &out)
	names := make([]string, len(out.Results))
	for i, r := range out.Results {
		names[i] = r.Name
	}
	return names
}

// minus returns the entries of all absent from kept.
func minus(all, kept []string) []string {
	in := map[string]bool{}
	for _, k := range kept {
		in[k] = true
	}
	var out []string
	for _, a := range all {
		if !in[a] {
			out = append(out, a)
		}
	}
	return out
}

// substParity requires hidden's outcome to equal never's after
// substituting the names.
func substParity(t *testing.T, surface, hidden, never string, got, want []byte) {
	t.Helper()
	if subst := didyoumeantest.Strip(strings.ReplaceAll(string(got), hidden, never)); subst != didyoumeantest.Strip(string(want)) {
		t.Errorf("%s: hidden %s diverges from never-registered %s\nhidden: %s\nnever:  %s", surface, hidden, never, got, want)
	}
}

func checkMCPSurfaces(t *testing.T, h *parityHost, sess, full *MCPParitySession) {
	hidden := hiddenMCPNames(t, h.p)
	rendered := map[string][]byte{}

	// Listings, before any rebind.
	raw, tools := sess.ListTools()
	rendered["tools/list"] = raw
	raw, prompts := sess.ListPrompts()
	rendered["prompts/list"] = raw
	for _, pr := range prompts {
		rendered["prompts/get "+pr] = sess.GetPrompt(pr)
	}
	raw, uris := sess.ListResources()
	rendered["resources/list"] = raw
	rendered["resources/templates/list"] = sess.ListResourceTemplates()
	rendered["read pulse://schema"] = sess.ReadResource("pulse://schema")
	rendered["read pulse://"+h.cohort] = sess.ReadResource("pulse://" + h.cohort)
	for _, uri := range uris {
		rendered["read "+uri] = sess.ReadResource(uri)
	}

	// Core discovery tools.
	skillNames := listedSkills(t, sess)
	exampleNames := listedExamples(t, sess)
	rendered["pulse_skills_list"] = sess.CallTool("pulse_skills_list", map[string]any{})
	for _, s := range skillNames {
		rendered["pulse_skills_get "+s] = sess.CallTool("pulse_skills_get", map[string]any{"name": s})
	}
	rendered["pulse_examples_search"] = sess.CallTool("pulse_examples_search", map[string]any{})
	for _, e := range exampleNames {
		rendered["pulse_examples_get "+e] = sess.CallTool("pulse_examples_get", map[string]any{"name": e})
	}
	rendered["pulse_manifest"] = sess.CallTool("pulse_manifest", map[string]any{})
	for _, domain := range []string{"CLI", "DATA", "ENCODING", "PROCESSING", "PULSE", "SERVICE"} {
		rendered["pulse_errors_lookup "+domain] = sess.CallTool("pulse_errors_lookup", map[string]any{"domain": domain})
	}

	// pulse_recommend, when mounted: every intent, unbound and bound to
	// the host cohort, names no hidden operator, tool or capability.
	if slices.Contains(tools, "pulse_recommend") {
		for _, in := range Intents() {
			rendered["pulse_recommend "+in.ID] = sess.CallTool("pulse_recommend", map[string]any{"intent": in.ID, "limit": 1000})
			rendered["pulse_recommend "+in.ID+" bound"] = sess.CallTool("pulse_recommend", map[string]any{"intent": in.ID, "cohort": h.cohort, "limit": 1000})
		}
	}

	// pulse_explain, when mounted: a request over the host cohort
	// (defaults inferred, predict-checked) and a response carrying every
	// result family, both in full detail, name no hidden operator, tool
	// or capability — not even the ones the response itself names.
	if slices.Contains(tools, "pulse_explain") {
		rendered["pulse_explain request"] = sess.CallTool("pulse_explain", map[string]any{"detail": "full", "request": map[string]any{
			"cohort":       map[string]any{"filename": h.cohort},
			"groups":       []any{map[string]any{"field": h.fields.cat}},
			"aggregations": []any{map[string]any{"field": h.fields.num}},
		}})
		rendered["pulse_explain response"] = sess.CallTool("pulse_explain", map[string]any{"detail": "full", "response": map[string]any{
			"tests": []any{
				map[string]any{"type": "TEST_T", "statistic": 2.1, "df": 40, "p_value": 0.01, "alpha": 0.05, "reject_null": true},
				map[string]any{"type": "TEST_CHISQ", "statistic": 1.2, "df": 2, "p_value": 0.4, "alpha": 0.05},
			},
			"regressions": []any{map[string]any{"type": "REG_OLS", "target": h.fields.num, "n_obs": 50, "r2": 0.2,
				"coefficients": map[string]any{"x": 0.8}, "p_values": map[string]any{"x": 0.01}}},
			"overlays": []any{map[string]any{"name": "cells", "kind": "OVERLAY_T_CELL", "payload": map[string]any{"shape": "matrix",
				"matrix": map[string]any{"cells": []any{[]any{map[string]any{"value": 0.01, "present": true}}}}}}},
			"matrices": []any{map[string]any{"name": "corr", "type": "MAT_CORRELATION", "primary": map[string]any{
				"row_keys": []any{"a", "b"}, "column_keys": []any{"a", "b"}, "values": []any{[]any{1, 0.4}, []any{0.4, 1}}}}},
		}})
		// Operator mode: every recorded operator the instance offers
		// (asking for a hidden one would echo the name the caller sent).
		for _, op := range descx.ValidationOperators() {
			if len(hidden.leaks(op)) == 0 {
				rendered["pulse_explain operator "+op] = sess.CallTool("pulse_explain", map[string]any{"detail": "full", "operator": op})
			}
		}
	}

	// pulse_templates / pulse_template_render, when mounted: the
	// listing, each get and each render name no hidden operator, tool
	// or capability — and no host path (the template root).
	if slices.Contains(tools, "pulse_templates") {
		rendered["pulse_templates"] = sess.CallTool("pulse_templates", map[string]any{})
		for _, name := range parityTemplateNames {
			rendered["pulse_templates "+name] = sess.CallTool("pulse_templates", map[string]any{"name": name})
			if slices.Contains(tools, "pulse_template_render") {
				rendered["pulse_template_render "+name] = sess.CallTool("pulse_template_render", map[string]any{"name": name})
			}
		}
		for _, k := range []string{"pulse_templates", "pulse_templates " + parityTemplateNames[0]} {
			if !strings.HasPrefix(string(rendered[k]), "ok: ") {
				t.Errorf("%s failed: %s", k, rendered[k])
			}
		}
		for k, v := range rendered {
			if strings.HasPrefix(k, "pulse_template") && strings.Contains(string(v), parityTemplateRoot) {
				t.Errorf("%s names the host template root %s: %s", k, parityTemplateRoot, v)
			}
		}
	}

	// The bind-on-inspect rebind re-adds tools by name: re-render.
	rendered["pulse_inspect"] = sess.CallTool("pulse_inspect", map[string]any{"path": h.cohort})
	raw, rebound := sess.ListTools()
	rendered["tools/list (rebound)"] = raw

	keys := make([]string, 0, len(rendered))
	for k := range rendered {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if leaked := hidden.leaks(string(rendered[k])); len(leaked) > 0 {
			t.Errorf("%s names hidden %v", k, leaked)
		}
	}

	// Hidden ≡ never registered, per hidden tool, prompt, skill, example.
	_, fullTools := full.ListTools()
	if got := minus(fullTools, tools); strings.Join(got, ",") != strings.Join(hidden.tools, ",") {
		t.Errorf("tools/list hides %v, the feature table hides %v", got, hidden.tools)
	}
	if got := minus(fullTools, rebound); strings.Join(got, ",") != strings.Join(hidden.tools, ",") {
		t.Errorf("rebound tools/list hides %v, the feature table hides %v", got, hidden.tools)
	}
	for _, tool := range hidden.tools {
		const never = "pulse_never_registered"
		substParity(t, "tools/call", tool, never, sess.CallTool(tool, map[string]any{}), sess.CallTool(never, map[string]any{}))
	}
	for _, pr := range append(append([]string(nil), hidden.prompts...), hidden.unmounted...) {
		const never = "pulse-never-registered"
		substParity(t, "prompts/get", pr, never, sess.GetPrompt(pr), sess.GetPrompt(never))
	}
	_, fullPrompts := full.ListPrompts()
	wantHidden := append(append([]string(nil), hidden.prompts...), hidden.unmounted...)
	sort.Strings(wantHidden)
	if got := minus(fullPrompts, prompts); strings.Join(got, ",") != strings.Join(wantHidden, ",") {
		t.Errorf("prompts/list hides %v, the feature table and ontology prune hide %v", got, wantHidden)
	}

	prunedSkills := minus(listedSkills(t, full), skillNames)
	if len(prunedSkills) == 0 {
		t.Error("no skill pruned: the skill cells would be vacuous")
	}
	for _, s := range prunedSkills {
		const never = "op-never-registered"
		substParity(t, "pulse_skills_get", s, never,
			sess.CallTool("pulse_skills_get", map[string]any{"name": s}),
			sess.CallTool("pulse_skills_get", map[string]any{"name": never}))
		substParity(t, "read pulse-skill://", s, never,
			sess.ReadResource("pulse-skill://"+s), sess.ReadResource("pulse-skill://"+never))
	}
	for _, e := range minus(listedExamples(t, full), exampleNames) {
		const never = "example-never-registered"
		substParity(t, "pulse_examples_get", e, never,
			sess.CallTool("pulse_examples_get", map[string]any{"name": e}),
			sess.CallTool("pulse_examples_get", map[string]any{"name": never}))
		// Search is a substring match, so a visible example may still
		// hit the query; the pruned one must not be among the results.
		if hits := sess.CallTool("pulse_examples_search", map[string]any{"query": e}); strings.Contains(string(hits), `\"name\":\"`+e+`\"`) {
			t.Errorf("pulse_examples_search by name returns pruned example %s", e)
		}
	}
}
