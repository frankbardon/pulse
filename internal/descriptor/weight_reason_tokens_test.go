package descriptor

import (
	"encoding/json"
	"regexp"
	"testing"

	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/overlayhost"
	"github.com/frankbardon/pulse/internal/weighting"
	"github.com/frankbardon/pulse/types"
)

// TestWeightUnsupported_ReasonsAreTokens: every arm of
// PULSE_WEIGHT_UNSUPPORTED — the pending gap, each permanent cause, the
// frequency-only kind refusal (the resolver's, the Compose host's, the
// Fisher cell's host-only and OVERLAY_SYMMETRY exact's), the decimal
// value field and a weighted FACET-host overlay — carries a
// details.reason from the closed set weighting.UnsupportedReasons, the
// token each cause owns (spelt out: a renamed or prose reason fails
// here). The set is snake_case and never reuses the
// PULSE_EXTENSION_NOT_WEIGHT_AWARE token.
func TestWeightUnsupported_ReasonsAreTokens(t *testing.T) {
	t.Parallel()

	snake := regexp.MustCompile(`^[a-z]+(_[a-z]+)*$`)
	seen := map[string]bool{}
	for _, r := range weighting.UnsupportedReasons() {
		if !snake.MatchString(r) || seen[r] || r == ReasonNotWeightAware {
			t.Fatalf("reason token %q: not snake_case, repeated or the extension token", r)
		}
		seen[r] = true
	}

	def := &types.WeightSpec{Field: "w"} // kind probability
	resolve := func(req *types.Request) error {
		_, err := ResolveWeights(req, weightSchema(), def, nil)
		return err
	}
	rawSpec := func(s string) json.RawMessage { return json.RawMessage(s) }
	compose := func(kind types.OverlayKind) error {
		host := &types.Request{Weight: def, Aggregations: []*types.Aggregation{{Type: types.AGG_COUNT, Field: "x"}}}
		return ComposeOverlayWeightRefusal([]types.ComposeOverlaySpec{{Kind: kind, Reference: "a"}}, []*types.Request{host}, []string{"a"}, nil, nil)
	}
	host := func() error {
		msg, d := weighting.FrequencyOnlyHostRefusal("overlays[0]", string(types.OverlayKindFisherExactCell))
		return errors.NewCodedErrorWithDetails(errors.PULSE_WEIGHT_UNSUPPORTED, msg, d)
	}
	cases := map[string]struct {
		err  func() error
		want string
	}{
		"pending REG_MMM_HILL": {func() error {
			return resolve(&types.Request{Regressions: []*types.RegressionSpec{{Type: types.REG_MMM_HILL, Target: "x"}}})
		}, "no_weighted_form"},
		"post-test": {func() error {
			return resolve(&types.Request{PostTests: []*types.Test{{Type: types.TEST_T, Field: "x"}}})
		}, "unweighted_inputs"},
		"TEST_SHAPIRO_WILK": {func() error {
			return resolve(&types.Request{Tests: []*types.Test{{Type: types.TEST_SHAPIRO_WILK, Field: "x"}}})
		}, "no_reference_weighted_form"},
		"regression bootstrap": {func() error {
			return resolve(&types.Request{Regressions: []*types.RegressionSpec{{Type: types.REG_OLS, Target: "x", Resample: "bootstrap"}}})
		}, "weighted_bootstrap"},
		"regression selection": {func() error {
			return resolve(&types.Request{Regressions: []*types.RegressionSpec{{Type: types.REG_OLS, Target: "x", Selection: "forward", Criterion: "aic"}}})
		}, "weighted_model_selection"},
		"MAT_SEM bootstrap": {func() error {
			return resolve(&types.Request{Matrices: []types.MatrixSpec{{Type: types.MAT_SEM, Params: rawSpec(`{"resample":"bootstrap"}`)}}})
		}, "weighted_bootstrap"},
		"overlay with a twin": {func() error {
			return resolve(&types.Request{Overlays: []types.OverlaySpec{{Kind: types.OverlayKindPairwiseTwoMeansZ}}})
		}, "unweighted_inputs"},
		"frequency-only test": {func() error {
			return resolve(&types.Request{Tests: []*types.Test{{Type: types.TEST_MANN_WHITNEY_U, Field: "x", SplitBy: "cat"}}})
		}, "frequency_only"},
		"frequency-only with a stated reason": {func() error {
			return resolve(&types.Request{Groups: []*types.Group{{Type: types.GROUP_KMEANS, Fields: []string{"x"}, Params: rawSpec(`{"k":2}`)}}})
		}, "frequency_only"},
		"total() formula": {func() error {
			return resolve(&types.Request{Attributes: []*types.Attribute{{Type: types.ATTR_FORMULA, Label: "s", Expression: "x / total(x)"}}})
		}, "frequency_only"},
		"decimal value field": {func() error {
			return resolve(&types.Request{Aggregations: []*types.Aggregation{{Type: types.AGG_SUM, Field: "dec"}}})
		}, "decimal_value_field"},
		"compose permanent":      {func() error { return compose(types.OverlayKindPairwiseProbitT) }, "no_reference_weighted_form"},
		"compose frequency-only": {func() error { return compose(types.OverlayKindFisherExactCell) }, "frequency_only"},
		"Fisher cell host":       {host, "frequency_only"},
		"symmetry exact": {func() error {
			if e := overlayhost.SymmetryExactWeightRefusal(types.OverlayKindSymmetry, overlayhost.SymmetryParams{Exact: true}, true, 0); e != nil {
				return e
			}
			return nil
		}, "frequency_only"},
		"facet overlay": {func() error {
			spec := types.OverlaySpec{Kind: types.OverlayKindIndexVsPop, Scope: types.OverlayScopeGroup,
				Ref: types.OverlayRef{Population: &types.OverlayPopulationRef{Cohort: "pop"}}, Weight: types.SlotWeightField("w")}
			if e := overlayhost.FacetSpecRefusal(&spec, spec.Kind, 0); e != nil {
				return e
			}
			return nil
		}, "unweighted_inputs"},
	}
	for name, c := range cases {
		ce := codeOf(t, c.err())
		reason, _ := ce.Details["reason"].(string)
		if ce.Code != errors.PULSE_WEIGHT_UNSUPPORTED || !weighting.IsUnsupportedReason(reason) || reason != c.want {
			t.Errorf("%s: %s reason %q (%v), want token %q from the closed set", name, ce.Code, reason, ce.Details, c.want)
		}
	}
	for op := range weightingRefusalOps() {
		if tok := weighting.RefusalToken(op); !weighting.IsUnsupportedReason(tok) || tok == weighting.ReasonNoWeightedForm {
			t.Errorf("%s: permanent token %q not in the closed set", op, tok)
		}
	}
	for k, w := range overlayWeightClasses {
		if w.class == weighting.ClassRefuse && (!weighting.IsUnsupportedReason(w.reason.Token) || w.reason.Token == weighting.ReasonNoWeightedForm) {
			t.Errorf("%s: permanent token %q not in the closed set", k, w.reason.Token)
		}
	}
}

// weightingRefusalOps lists every built-in operator with a permanent
// refusal reason (weighting.RefusalReason non-empty).
func weightingRefusalOps() map[string]bool {
	out := map[string]bool{}
	var all []string
	for _, t := range types.AllTestTypes() {
		all = append(all, string(t))
	}
	for _, r := range types.AllRegressionTypes() {
		all = append(all, string(r))
	}
	for _, a := range types.AllAttributeTypes() {
		all = append(all, string(a))
	}
	for _, m := range types.AllMatrixTypes() {
		all = append(all, string(m))
	}
	for _, op := range all {
		if weighting.RefusalReason(op) != "" {
			out[op] = true
		}
	}
	return out
}
