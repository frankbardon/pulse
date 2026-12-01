package overlayhost

import (
	"reflect"
	"testing"

	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/types"
)

// TestFacetHostArmRefusal_Rules: CHISQ_VS_POP refuses a numeric host,
// KS_VS_POP a discrete one (naming the label binding when the field is a
// labelled integer-coded one), INDEX_VS_POP / ZSCORE_VS_POP read either.
func TestFacetHostArmRefusal_Rules(t *testing.T) {
	t.Parallel()
	cases := []struct {
		kind            types.OverlayKind
		discrete, coded bool
		refused         bool
	}{
		{types.OverlayKindChiSqVsPop, false, false, true},
		{types.OverlayKindChiSqVsPop, true, false, false},
		{types.OverlayKindChiSqVsPop, true, true, false},
		{types.OverlayKindKSVsPop, false, false, false},
		{types.OverlayKindKSVsPop, true, false, true},
		{types.OverlayKindKSVsPop, true, true, true},
		{types.OverlayKindIndexVsPop, true, true, false},
		{types.OverlayKindIndexVsPop, false, false, false},
		{types.OverlayKindZScoreVsPop, true, true, false},
		{types.OverlayKindZScoreVsPop, false, false, false},
	}
	for _, tc := range cases {
		ce := FacetHostArmRefusal(tc.kind, "f", "u8", tc.discrete, tc.coded, 2)
		if (ce != nil) != tc.refused {
			t.Errorf("%s discrete=%v coded=%v: refusal %v, want refused=%v", tc.kind, tc.discrete, tc.coded, ce, tc.refused)
			continue
		}
		if ce == nil {
			continue
		}
		want := map[string]any{"index": 2, "kind": string(tc.kind), "field": "f", "type": "u8"}
		if tc.coded {
			want["label_coded"] = true
		}
		if ce.Code != errors.PULSE_OVERLAY_REF_INCOMPATIBLE_WITH_SHAPE || !reflect.DeepEqual(ce.Details, want) {
			t.Errorf("%s: %s %v, want %v", tc.kind, ce.Code, ce.Details, want)
		}
	}
}

// TestFacetHostSetRefusal_Rules (v1-backlog E1-S3): every built-in
// FACET-host kind refuses a set host, PULSE_OVERLAY_REF_INCOMPATIBLE_WITH_SHAPE
// {index, kind, field, type}; a non-set host and an extension kind pass.
func TestFacetHostSetRefusal_Rules(t *testing.T) {
	t.Parallel()
	for _, kind := range []types.OverlayKind{types.OverlayKindChiSqVsPop, types.OverlayKindIndexVsPop, types.OverlayKindKSVsPop, types.OverlayKindZScoreVsPop} {
		if ce := FacetHostSetRefusal(kind, "f", "u8", false, 1); ce != nil {
			t.Errorf("%s non-set host: %v, want nil", kind, ce)
		}
		ce := FacetHostSetRefusal(kind, "f", "set_u8", true, 1)
		want := map[string]any{"index": 1, "kind": string(kind), "field": "f", "type": "set_u8"}
		if ce == nil || ce.Code != errors.PULSE_OVERLAY_REF_INCOMPATIBLE_WITH_SHAPE || !reflect.DeepEqual(ce.Details, want) {
			t.Errorf("%s set host: %v, want %v", kind, ce, want)
		}
	}
	if ce := FacetHostSetRefusal("OVERLAY_ACME_CUSTOM", "f", "set_u8", true, 0); ce != nil {
		t.Errorf("extension kind on a set host: %v, want nil", ce)
	}
}
