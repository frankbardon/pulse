package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/frankbardon/pulse"
	"github.com/frankbardon/pulse/descriptor"
	"github.com/frankbardon/pulse/errors"
	descx "github.com/frankbardon/pulse/internal/descriptor"
	"github.com/frankbardon/pulse/internal/weighting"
	"github.com/frankbardon/pulse/types"
	"github.com/spf13/afero"
)

// The weight tests reuse zoneCohort: `n` is an unsigned integer (a
// valid weight), `cat` categorical and `d` a calendar date (both
// refused as weights).

func weightPulse(t *testing.T, fs afero.Fs, def *types.WeightSpec) *pulse.Pulse {
	t.Helper()
	p, err := pulse.New(pulse.Options{FS: fs, DefaultWeight: def})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func weightedSum(cohort string, w types.SlotWeight, reqW *types.WeightSpec) *types.Request {
	return &types.Request{
		Cohort:       &types.Cohort{Filename: cohort},
		Weight:       reqW,
		Aggregations: []*types.Aggregation{{Type: types.AGG_SUM, Field: "n", Label: "total", Weight: w}},
	}
}

// TestWeight_NewValidatesDefault: Options.DefaultWeight is shape-checked
// at pulse.New — no field, or an unknown kind, is PROCESSING_CONFIG.
func TestWeight_NewValidatesDefault(t *testing.T) {
	t.Parallel()

	for _, def := range []*types.WeightSpec{{}, {Field: "n", Kind: "replicate"}} {
		_, err := pulse.New(pulse.Options{FS: afero.NewMemMapFs(), DefaultWeight: def})
		ce := requireCode(t, err, errors.PROCESSING_CONFIG)
		if ce.Details["slot"] != "Options.DefaultWeight" {
			t.Fatalf("details = %v", ce.Details)
		}
	}
	for _, def := range []*types.WeightSpec{{Field: "n"}, {Field: "n", Kind: types.WeightKindFrequency}} {
		if _, err := pulse.New(pulse.Options{FS: afero.NewMemMapFs(), DefaultWeight: def}); err != nil {
			t.Fatalf("valid default refused: %v", err)
		}
	}
}

// TestWeight_PredictMatchesRuntime: every weight refusal is raised by
// the runtime and predict with the same code, message and details —
// a mistyped slot or request weight, an unknown kind, an unknown field,
// and a joined (prefixed) field resolved through the joined schema.
func TestWeight_PredictMatchesRuntime(t *testing.T) {
	t.Parallel()

	fs, cohort := zoneCohort(t)
	p := weightPulse(t, fs, nil)
	ctx := context.Background()
	join := func(r *types.Request) *types.Request {
		r.Joins = []*types.JoinSpec{{Right: cohort, On: []types.OnPair{{LeftField: "n", RightField: "n"}}, As: "r_"}}
		return r
	}
	refused := map[string]func() *types.Request{
		"slot categorical": func() *types.Request { return weightedSum(cohort, types.SlotWeightField("cat"), nil) },
		"request date":     func() *types.Request { return weightedSum(cohort, types.SlotWeight{}, &types.WeightSpec{Field: "d"}) },
		"slot bad kind": func() *types.Request {
			return weightedSum(cohort, types.SlotWeightOf(types.WeightSpec{Field: "n", Kind: "x"}), nil)
		},
		"unknown field":      func() *types.Request { return weightedSum(cohort, types.SlotWeightField("nope"), nil) },
		"joined categorical": func() *types.Request { return join(weightedSum(cohort, types.SlotWeightField("r_cat"), nil)) },
	}
	for name, mk := range refused {
		t.Run(name, func(t *testing.T) {
			_, rerr := p.Process(ctx, mk())
			if rerr == nil {
				t.Fatal("runtime accepted a refused weight")
			}
			env := predictEnvelope(t, p, fs, cohort, mk())
			sameEntry(t, env, rerr)
		})
	}

	accepted := map[string]func() *types.Request{
		"slot":    func() *types.Request { return weightedSum(cohort, types.SlotWeightField("n"), nil) },
		"request": func() *types.Request { return weightedSum(cohort, types.SlotWeight{}, &types.WeightSpec{Field: "n"}) },
		"null": func() *types.Request {
			return weightedSum(cohort, types.NullSlotWeight(), &types.WeightSpec{Field: "n"})
		},
		"joined": func() *types.Request { return join(weightedSum(cohort, types.SlotWeightField("r_n"), nil)) },
		"joined rq": func() *types.Request {
			return join(weightedSum(cohort, types.SlotWeight{}, &types.WeightSpec{Field: "r_n"}))
		},
	}
	for name, mk := range accepted {
		t.Run(name, func(t *testing.T) {
			if _, err := p.Process(ctx, mk()); err != nil {
				t.Fatalf("runtime: %v", err)
			}
			env := predictEnvelope(t, p, fs, cohort, mk())
			if len(env.Errors) != 0 {
				t.Fatalf("predict refused what runtime accepts: %+v", env.Errors)
			}
			if w := env.Data.(*descriptor.PredictResult).Weights; len(w) != 1 {
				t.Fatalf("Weights = %+v, want one slot", w)
			}
		})
	}
}

// TestWeight_PendingReasonPredictMatchesRuntime: a weight on a built-in
// with no weighted form in this build (REG_MMM_HILL) is
// PULSE_WEIGHT_UNSUPPORTED with details.reason "no_weighted_form" — the
// token that tells it apart from PULSE_EXTENSION_NOT_WEIGHT_AWARE's
// "not_weight_aware", whose other details coincide — on both predict
// and the runtime.
func TestWeight_PendingReasonPredictMatchesRuntime(t *testing.T) {
	t.Parallel()

	fs, cohort := zoneCohort(t)
	p := weightPulse(t, fs, nil)
	mk := func() *types.Request {
		return &types.Request{
			Cohort:      &types.Cohort{Filename: cohort},
			Weight:      &types.WeightSpec{Field: "n"},
			Regressions: []*types.RegressionSpec{{Type: types.REG_MMM_HILL, Target: "n"}},
		}
	}
	_, rerr := p.Process(context.Background(), mk())
	ce := requireCode(t, rerr, errors.PULSE_WEIGHT_UNSUPPORTED)
	if ce.Details["reason"] != "no_weighted_form" || ce.Details["operator"] != string(types.REG_MMM_HILL) {
		t.Fatalf("details = %v, want reason no_weighted_form on REG_MMM_HILL", ce.Details)
	}
	sameEntry(t, predictEnvelope(t, p, fs, cohort, mk()), rerr)
}

// TestWeight_PermanentReasonTokensPredictMatchRuntime: a permanent
// PULSE_WEIGHT_UNSUPPORTED carries its cause's stable details.reason
// token (weighting.UnsupportedReasons; spelt out here), not prose — the
// prose stays in the message — and predict raises the identical entry:
// a test with no reference weighted form, a post-test reading
// unweighted aggregated rows, a regression bootstrap, a regression
// selection modifier and a frequency-only test under a probability
// weight.
func TestWeight_PermanentReasonTokensPredictMatchRuntime(t *testing.T) {
	t.Parallel()

	fs, cohort := zoneCohort(t)
	p := weightPulse(t, fs, nil)
	coh := func() *types.Cohort { return &types.Cohort{Filename: cohort} }
	cases := map[string]struct {
		mk    func() *types.Request
		token string
		prose string
	}{
		"no reference form": {func() *types.Request {
			return &types.Request{Cohort: coh(), Weight: &types.WeightSpec{Field: "n"},
				Tests: []*types.Test{{Type: types.TEST_SHAPIRO_WILK, Field: "n"}}}
		}, "no_reference_weighted_form", weighting.RefusalReason(string(types.TEST_SHAPIRO_WILK))},
		"post-test": {func() *types.Request {
			return &types.Request{Cohort: coh(), Weight: &types.WeightSpec{Field: "n"},
				Groups:       []*types.Group{{Type: types.GROUP_CATEGORY, Field: "cat"}},
				Aggregations: []*types.Aggregation{{Type: types.AGG_AVERAGE, Field: "n", Label: "m", Weight: types.NullSlotWeight()}},
				PostTests:    []*types.Test{{Type: types.TEST_TREND, Field: "m", SplitBy: "cat", OrderBy: []types.OrderKey{{Field: "m"}}}}}
		}, "unweighted_inputs", descx.PostTestWeightRefusal()},
		"regression bootstrap": {func() *types.Request {
			return &types.Request{Cohort: coh(), Weight: &types.WeightSpec{Field: "n"},
				Regressions: []*types.RegressionSpec{{Type: types.REG_OLS, Name: "r", Target: "n", Predictors: []string{"n"}, Resample: "bootstrap", BootstrapIters: 20}}}
		}, "weighted_bootstrap", "a weighted bootstrap"},
		"regression selection": {func() *types.Request {
			return &types.Request{Cohort: coh(), Weight: &types.WeightSpec{Field: "n"},
				Regressions: []*types.RegressionSpec{{Type: types.REG_OLS, Name: "r", Target: "n", Predictors: []string{"n"}, Selection: "forward", Criterion: "aic"}}}
		}, "weighted_model_selection", "an information criterion"},
		"frequency only": {func() *types.Request {
			return &types.Request{Cohort: coh(), Weight: &types.WeightSpec{Field: "n", Kind: types.WeightKindProbability},
				Tests: []*types.Test{{Type: types.TEST_MANN_WHITNEY_U, Field: "n", SplitBy: "cat"}}}
		}, "frequency_only", `kind "probability"`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, rerr := p.Process(context.Background(), c.mk())
			ce := requireCode(t, rerr, errors.PULSE_WEIGHT_UNSUPPORTED)
			if ce.Details["reason"] != c.token || !weighting.IsUnsupportedReason(c.token) {
				t.Fatalf("details = %v, want reason %q", ce.Details, c.token)
			}
			if !strings.Contains(ce.Message, c.prose) {
				t.Fatalf("message %q lost its prose %q", ce.Message, c.prose)
			}
			sameEntry(t, predictEnvelope(t, p, fs, cohort, c.mk()), rerr)
		})
	}
}

// TestWeight_PredictReportsResolution: Pulse.Predict carries the
// instance default through to PredictResult.Weights, and a request with
// no weight anywhere omits the key from its JSON.
func TestWeight_PredictReportsResolution(t *testing.T) {
	t.Parallel()

	fs, cohort := zoneCohort(t)
	ctx := context.Background()

	plain := weightPulse(t, fs, nil)
	pr, err := plain.Predict(ctx, weightedSum(cohort, types.SlotWeight{}, nil))
	if err != nil || !pr.Valid {
		t.Fatalf("predict: %v %+v", err, pr)
	}
	b, _ := json.Marshal(pr)
	if bytes.Contains(b, []byte(`"weights"`)) {
		t.Fatalf("unweighted predict carries weights: %s", b)
	}

	p := weightPulse(t, fs, &types.WeightSpec{Field: "n", Kind: types.WeightKindFrequency})
	req := weightedSum(cohort, types.SlotWeight{}, nil)
	req.Aggregations = append(req.Aggregations, &types.Aggregation{Type: types.AGG_COUNT, Field: "n", Label: "base", Weight: types.NullSlotWeight()})
	pr, err = p.Predict(ctx, req)
	if err != nil || !pr.Valid {
		t.Fatalf("predict: %v %+v", err, pr)
	}
	want := []descriptor.ResolvedWeight{
		{Slot: "aggregations[0]", Operator: "AGG_SUM", Field: "n", Kind: "frequency", Status: pr.Weights[0].Status, Source: "options"},
		{Slot: "aggregations[1]", Operator: "AGG_COUNT", Status: "opted_out", Source: "slot"},
	}
	if !reflect.DeepEqual(pr.Weights, want) {
		t.Fatalf("Weights = %+v\nwant %+v", pr.Weights, want)
	}
	if _, err := p.Process(ctx, req); err != nil {
		t.Fatalf("runtime: %v", err)
	}
}

// TestWeight_ValidatorsMatchRuntime: Compose slots and chain stages
// each resolve their own weights; the validators refuse what the
// runtime refuses, located by details.request / details.stage.
func TestWeight_ValidatorsMatchRuntime(t *testing.T) {
	t.Parallel()

	fs, cohort := zoneCohort(t)
	p := weightPulse(t, fs, nil)
	ctx := context.Background()
	opts := &descx.PredictOptions{SchemaLoader: schemaLoaderFor(fs)}
	data, err := afero.ReadFile(fs, cohort)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("compose", func(t *testing.T) {
		mk := func() *types.ComposedRequest {
			return &types.ComposedRequest{Requests: []*types.Request{
				weightedSum(cohort, types.SlotWeightField("n"), nil),
				weightedSum(cohort, types.SlotWeightField("cat"), nil),
			}}
		}
		_, rerr := p.Compose(ctx, mk())
		ce := requireCode(t, rerr, errors.PROCESSING_CONFIG)
		if !reflect.DeepEqual(ce.Details["request"], 1) {
			t.Fatalf("details = %v", ce.Details)
		}
		sameEntry(t, descx.ValidateComposeWithOptions(mk(), opts), rerr)
	})
	t.Run("chain stage 1", func(t *testing.T) {
		mk := func() *types.ChainRequest {
			return &types.ChainRequest{
				Cohort: &types.Cohort{Filename: cohort},
				Stages: []*types.ChainStage{
					{Request: &types.Request{
						Aggregations: []*types.Aggregation{{Type: types.AGG_SUM, Field: "n", Label: "total"}},
						Groups:       []*types.Group{{Type: types.GROUP_CATEGORY, Field: "cat"}},
					}},
					{Request: &types.Request{
						Weight:       &types.WeightSpec{Field: "total", Kind: "bogus"},
						Aggregations: []*types.Aggregation{{Type: types.AGG_SUM, Field: "total", Label: "grand"}},
					}},
				},
			}
		}
		_, rerr := p.ProcessChain(ctx, mk())
		ce := requireCode(t, rerr, errors.PROCESSING_CONFIG)
		if !reflect.DeepEqual(ce.Details["stage"], 1) {
			t.Fatalf("details = %v", ce.Details)
		}
		sameEntry(t, descx.ValidateChainWithOptions(bytes.NewReader(data), mk(), opts), rerr)
	})
}

// TestWeight_DecimalPredictMatchesRuntime: a weight-aware slot over a
// decimal128 field is PULSE_WEIGHT_UNSUPPORTED at runtime and predict
// alike, under a request weight and under the instance default (the
// decimal path has no weighted form; computing it unweighted would mix
// an unweighted figure into a weighted table). `weight: null` opts the
// slot out on both sides.
func TestWeight_DecimalPredictMatchesRuntime(t *testing.T) {
	t.Parallel()

	_, fs, cohort := acceptanceCohort(t)
	ctx := context.Background()
	decSum := func(w types.SlotWeight, reqW *types.WeightSpec) *types.Request {
		return &types.Request{
			Cohort:       &types.Cohort{Filename: cohort},
			Weight:       reqW,
			Aggregations: []*types.Aggregation{{Type: types.AGG_SUM, Field: "t_decimal128", Label: "total", Weight: w}},
		}
	}
	plain := weightPulse(t, fs, nil)
	withDefault := weightPulse(t, fs, &types.WeightSpec{Field: "x"})
	refused := map[string]struct {
		p   *pulse.Pulse
		req func() *types.Request
	}{
		"request": {plain, func() *types.Request { return decSum(types.SlotWeight{}, &types.WeightSpec{Field: "x"}) }},
		"slot":    {plain, func() *types.Request { return decSum(types.SlotWeightField("x"), nil) }},
		"default": {withDefault, func() *types.Request { return decSum(types.SlotWeight{}, nil) }},
	}
	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			_, rerr := tc.p.Process(ctx, tc.req())
			ce := requireCode(t, rerr, errors.PULSE_WEIGHT_UNSUPPORTED)
			if ce.Details["value_field"] != "t_decimal128" {
				t.Fatalf("details = %v", ce.Details)
			}
			sameEntry(t, predictEnvelope(t, tc.p, fs, cohort, tc.req()), rerr)
		})
	}
	optOut := func() *types.Request { return decSum(types.NullSlotWeight(), &types.WeightSpec{Field: "x"}) }
	for name, p := range map[string]*pulse.Pulse{"request": plain, "default": withDefault} {
		t.Run("null/"+name, func(t *testing.T) {
			resp, err := p.Process(ctx, optOut())
			if err != nil {
				t.Fatalf("runtime refused the opted-out slot: %v", err)
			}
			if c := resp.Components; c == nil || len(c.Aggregations) != 1 || c.Aggregations[0].SumWeights != nil {
				t.Fatalf("opted-out slot carries weighted floor: %+v", c)
			}
			if env := predictEnvelope(t, p, fs, cohort, optOut()); len(env.Errors) != 0 {
				t.Fatalf("predict refused what runtime accepts: %+v", env.Errors)
			}
		})
	}
}
