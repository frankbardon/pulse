package integration_test

import (
	"strings"
	"testing"

	"github.com/frankbardon/pulse"
	"github.com/frankbardon/pulse/internal/overlayhost"
	"github.com/frankbardon/pulse/types"
)

// Compose layer spec metadata (#447): every ComposedResponse.Overlays
// layer names the spec that emitted it (spec_index, spec_name) and,
// when it was built for one target slot, that target — so a client
// pairs a fanned `<name>__<target>` layer with its spec and target
// without splitting the name, which is ambiguous once either part
// holds "__".

// stripComposeStamp checks that each Compose layer carries its spec
// stamp (SpecIndex set, SpecName non-empty) and returns copies with the
// stamp cleared: the layer as it was before the additive fields, for
// comparison against a pre-#447 pinned layer.
func stripComposeStamp(t *testing.T, layers []types.OverlayLayer) []types.OverlayLayer {
	t.Helper()
	out := make([]types.OverlayLayer, len(layers))
	for i, l := range layers {
		if l.SpecIndex == nil || l.SpecName == "" {
			t.Errorf("layer %d (%s): no spec stamp (spec_index %v, spec_name %q)", i, l.Name, l.SpecIndex, l.SpecName)
		}
		l.SpecIndex, l.SpecName, l.Target = nil, "", ""
		out[i] = l
	}
	return out
}

// TestComposeLayerSpec_PairsByFieldsNotName: a fanned spec whose name
// holds "__" over target labels holding "__" emits layers whose names
// cannot be split back into (spec, target) — "a__b__c__d" is either
// spec "a__b" × target "c__d" or spec "a" × target "b__c__d" — yet each
// layer states its spec index, spec name and target. A FORMULA spec
// reading two targets omits target; a FORMULA over one target states
// it. The positions agree with overlayhost.ComposeLayerSpecs, the map
// predict's p-value count and the multiplicity fold read.
func TestComposeLayerSpec_PairsByFieldsNotName(t *testing.T) {
	t.Parallel()

	f := newMGFixture(t, pulse.Options{})
	req := &types.ComposedRequest{
		Requests: []*types.Request{foSlot(f, "F", "F"), foSlot(f, "c__d", "M"), foSlot(f, "b__c__d", "")},
		Overlays: []types.ComposeOverlaySpec{
			{Name: "solo", Kind: types.OverlayKindFormula, Scope: types.OverlayScopeGroup, Reference: "F",
				Targets: []string{"c__d"}, Params: map[string]any{"formula": "value"}},
			{Name: "a__b", Kind: types.OverlayKindIndexVsRef, Scope: types.OverlayScopeGroup, Reference: "F",
				Targets: []string{"c__d", "b__c__d"}},
			{Kind: types.OverlayKindFormula, Scope: types.OverlayScopeGroup, Reference: "F",
				Targets: []string{"c__d", "b__c__d"}, Params: map[string]any{"formula": "value"}},
		},
	}
	resp := foRun(t, f, req)

	type stamp struct {
		name, specName, target string
		specIndex              int
	}
	want := []stamp{
		{"solo", "solo", "c__d", 0},
		{"a__b__c__d", "a__b", "c__d", 1},
		{"a__b__b__c__d", "a__b", "b__c__d", 1},
		{string(types.OverlayKindFormula), string(types.OverlayKindFormula), "", 2},
	}
	if len(resp.Overlays) != len(want) {
		t.Fatalf("layers = %d, want %d: %s", len(resp.Overlays), len(want), foJSON(t, resp.Overlays))
	}
	specOf, targetOf := overlayhost.ComposeLayerSpecs(req.Overlays, nil)
	for i, w := range want {
		l := resp.Overlays[i]
		if l.SpecIndex == nil {
			t.Fatalf("layer %d (%s): spec_index absent", i, l.Name)
		}
		got := stamp{l.Name, l.SpecName, l.Target, *l.SpecIndex}
		if got != w {
			t.Errorf("layer %d = %+v, want %+v", i, got, w)
		}
		if *l.SpecIndex != specOf[i] {
			t.Errorf("layer %d spec_index %d, ComposeLayerSpecs says %d", i, *l.SpecIndex, specOf[i])
		}
		spec := &req.Overlays[specOf[i]]
		if wt := overlayhost.ComposeLayerTarget(spec, spec.Kind, targetOf[i]); l.Target != wt {
			t.Errorf("layer %d target %q, ComposeLayerSpecs offset %d says %q", i, l.Target, targetOf[i], wt)
		}
	}
	// spec_index 0 is emitted, not dropped by omitempty.
	if js := foJSON(t, resp.Overlays[0]); !containsAll(js, `"spec_index":0`, `"spec_name":"solo"`, `"target":"c__d"`) {
		t.Errorf("layer 0 wire = %s, want spec_index 0, spec_name and target keys", js)
	}
	if js := foJSON(t, resp.Overlays[3]); containsAll(js, `"target"`) {
		t.Errorf("multi-target FORMULA layer wire = %s, want no target key", js)
	}
}

// TestComposeLayerSpec_RequestLayersUnstamped: a single Request's
// layers stay index-aligned with Request.Overlays and carry no Compose
// stamp, so a Request overlay response is byte-identical to before.
func TestComposeLayerSpec_RequestLayersUnstamped(t *testing.T) {
	t.Parallel()

	f := newMGFixture(t, pulse.Options{})
	req := &types.ComposedRequest{
		Requests: []*types.Request{foSlot(f, "F", "F"), foSlot(f, "M", "M")},
		Overlays: []types.ComposeOverlaySpec{foSpec(types.OverlayKindIndexVsRef, "M")},
	}
	req.Requests[1].Overlays = []types.OverlaySpec{{Kind: types.OverlayKindShareOfTotal, Scope: types.OverlayScopeGroup}}
	resp := foRun(t, f, req)
	if len(resp.Overlays) != 1 || resp.Overlays[0].SpecIndex == nil || resp.Overlays[0].Target != "M" {
		t.Fatalf("compose layers = %s, want one stamped layer targeting M", foJSON(t, resp.Overlays))
	}
	slot := resp.Responses[1]
	if len(slot.Overlays) != 1 {
		t.Fatalf("slot layers = %d, want 1", len(slot.Overlays))
	}
	if l := slot.Overlays[0]; l.SpecIndex != nil || l.SpecName != "" || l.Target != "" {
		t.Errorf("request layer stamped: %s", foJSON(t, l))
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}
