package integration_test

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"maps"
	"strings"
	"testing"

	"github.com/frankbardon/pulse"
	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/types"
	"github.com/spf13/afero"
)

// didYouMeanCohort is windowParityCohort's series.pulse (t, g, x, y)
// under opts (its FS replaced by a fresh in-memory one).
func didYouMeanCohort(t *testing.T, opts pulse.Options) (*pulse.Pulse, afero.Fs) {
	t.Helper()
	fsys := afero.NewMemMapFs()
	opts.FS = fsys
	p, err := pulse.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	schema := encoding.Schema{Fields: []encoding.Field{
		{Name: "t", Type: encoding.FieldTypeU16, Description: "Period index that orders the series"},
		{Name: "g", Type: encoding.FieldTypeU8, Description: "Series the period belongs to"},
		{Name: "x", Type: encoding.FieldTypeF64, Description: "Measured value of the series in the period"},
		{Name: "y", Type: encoding.FieldTypeF64, Description: "Comparison value of the series in the period"},
	}}
	full, err := pulse.New(pulse.Options{FS: fsys})
	if err != nil {
		t.Fatal(err)
	}
	b, err := full.NewCohortBuilder(context.Background(), "series.pulse", schema, pulse.CohortBuilderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 12 {
		if err := b.Append(pulse.CohortRow{uint64(i), uint64(i % 2), float64(i*7%5 + 1), float64(i%3 + 1)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Close(); err != nil {
		t.Fatal(err)
	}
	return p, fsys
}

// assertDidYouMeanParity: predict refuses body with an error of code
// whose details.did_you_mean is want (absent when want is "") and whose
// message ends " (did you mean <want>?)" (no such suffix when ""); and
// Process, ProcessStream and Compose each refuse the same request with
// that code, that message and byte-identical details, as a
// *errors.CodedError.
func assertDidYouMeanParity(t *testing.T, p *pulse.Pulse, fsys afero.Fs, body string, code errors.Code, want string) {
	t.Helper()
	ctx := context.Background()
	req := func() *types.Request {
		var r types.Request
		if err := json.Unmarshal([]byte(body), &r); err != nil {
			t.Fatal(err)
		}
		r.Cohort = &types.Cohort{Filename: "series.pulse"}
		return &r
	}
	env := predictEnvelope(t, p, fsys, "series.pulse", req())
	idx := -1
	for i, e := range env.Errors {
		if e.Code == string(code) {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatalf("predict did not refuse %s with %s: %+v", body, code, env.Errors)
	}
	pe := env.Errors[idx]
	got, suggested := pe.Details["did_you_mean"]
	switch {
	case want == "" && (suggested || strings.Contains(pe.Message, "did you mean")):
		t.Errorf("predict suggested %v for %s, want none: %q", got, body, pe.Message)
	case want != "" && (got != want || !strings.HasSuffix(pe.Message, " (did you mean "+want+"?)")):
		t.Errorf("predict suggested %v (%q) for %s, want %s", got, pe.Message, body, want)
	}
	wantDetails, err := json.Marshal(pe.Details)
	if err != nil {
		t.Fatal(err)
	}
	_, perr := p.Process(ctx, req())
	_, serr := p.ProcessStream(ctx, req())
	_, cerr := p.Compose(ctx, &types.ComposedRequest{Requests: []*types.Request{req()}})
	for _, s := range []struct {
		name string
		err  error
	}{{"Process", perr}, {"ProcessStream", serr}, {"Compose", cerr}} {
		var ce *errors.CodedError
		if !stderrors.As(s.err, &ce) {
			t.Errorf("%s accepted %s: err = %v", s.name, body, s.err)
			continue
		}
		if ce.Code != code || ce.Message != pe.Message {
			t.Errorf("%s refused %s as %s %q, want predict's %s %q", s.name, body, ce.Code, ce.Message, code, pe.Message)
		}
		details := maps.Clone(ce.Details)
		if s.name == "Compose" {
			delete(details, "request") // Compose stamps the failing request's index
		}
		if gotDetails, err := json.Marshal(details); err != nil || string(gotDetails) != string(wantDetails) {
			t.Errorf("%s refused %s with details %s, want predict's %s", s.name, body, gotDetails, wantDetails)
		}
	}
}

// TestUnknownOperatorType_DidYouMean_PredictRuntimeParity: an unknown
// operator type at every tier is refused by predict and the runtime
// with one code, one sentence and one details map — the closest
// registered type suggested as details.did_you_mean and in the
// sentence, or nothing when no candidate is a confident match.
func TestUnknownOperatorType_DidYouMean_PredictRuntimeParity(t *testing.T) {
	t.Parallel()

	p, fsys := didYouMeanCohort(t, pulse.Options{})
	const (
		count   = `{"type": "AGG_COUNT", "field": "x", "label": "n"}`
		byGroup = `"groups": [{"type": "GROUP_CATEGORY", "field": "g"}], "aggregations": [` + count + `]`
		axes    = `"rows": [{"type": "GROUP_CATEGORY", "field": "g"}], "columns": [{"type": "GROUP_CATEGORY", "field": "g"}]`
	)
	for _, c := range []struct {
		name, body string
		code       errors.Code
		want       string
	}{
		{"aggregation alias mean", `{"aggregations": [{"type": "AGG_MEAN", "field": "x"}]}`, errors.PROCESSING_CONFIG, "AGG_AVERAGE"},
		{"aggregation alias avg", `{"aggregations": [{"type": "AGG_AVG", "field": "x"}]}`, errors.PROCESSING_CONFIG, "AGG_AVERAGE"},
		{"aggregation typo", `{"aggregations": [{"type": "AGG_SUMM", "field": "x"}]}`, errors.PROCESSING_CONFIG, "AGG_SUM"},
		{"aggregation tie", `{"aggregations": [{"type": "AGG_MAM", "field": "x"}]}`, errors.PROCESSING_CONFIG, ""},
		{"aggregation nonsense", `{"aggregations": [{"type": "AGG_NEVER_REGISTERED", "field": "x"}]}`, errors.PROCESSING_CONFIG, ""},
		{"crosstab cell", `{"crosstab": {` + axes + `, "cell": {"type": "AGG_AVG", "field": "x"}}}`, errors.PROCESSING_CONFIG, "AGG_AVERAGE"},
		{"crosstab margin", `{"crosstab": {` + axes + `, "cell": {"type": "AGG_COUNT", "field": "x"}, "margin_aggregations": [{"type": "AGG_MEAN", "field": "x", "label": "m"}]}}`, errors.PROCESSING_CONFIG, "AGG_AVERAGE"},
		{"group", `{"groups": [{"type": "GROUP_CATAGORY", "field": "g"}], "aggregations": [` + count + `]}`, errors.PROCESSING_CONFIG, "GROUP_CATEGORY"},
		{"filterer", `{"filterers": [{"type": "FILTER_INCLUDES", "field": "g", "values": ["1"]}], "aggregations": [` + count + `]}`, errors.PROCESSING_CONFIG, "FILTER_INCLUDE"},
		{"attribute", `{"attributes": [{"type": "ATTR_Z_SCORE", "field": "x", "label": "z"}], "aggregations": [` + count + `]}`, errors.PROCESSING_CONFIG, "ATTR_ZSCORE"},
		{"feature", `{"features": [{"type": "FEAT_LOG2", "field": "x"}], "aggregations": [` + count + `]}`, errors.PROCESSING_CONFIG, "FEAT_LOG"},
		{"window", `{"windows": [{"type": "WIN_MOVING_AVERAGE", "field": "x", "order_by": [{"field": "t"}]}]}`, errors.PULSE_WINDOW_INVALID, "WIN_MOVING_AVG"},
		{"test prefix", `{"tests": [{"type": "TEST_PEARSON", "field": "x", "field2": "y"}]}`, errors.PULSE_TEST_UNKNOWN_TYPE, "TEST_PEARSON_R"},
		{"post test alias", `{` + byGroup + `, "post_tests": [{"type": "TEST_TTEST", "field": "n"}]}`, errors.PULSE_TEST_UNKNOWN_TYPE, "TEST_T"},
		{"regression alias", `{"regressions": [{"type": "REG_LINEAR", "name": "m", "target": "y", "predictors": ["x"]}]}`, errors.PULSE_REGRESSION_INVALID, "REG_OLS"},
		{"matrix alias", `{"matrices": [{"type": "MAT_CORR", "name": "c", "fields": ["x", "y"]}]}`, errors.SERVICE_VALIDATION, "MAT_CORRELATION"},
		{"overlay typo", `{` + byGroup + `, "overlays": [{"kind": "OVERLAY_SHARE_OF_COLS"}]}`, errors.PULSE_OVERLAY_KIND_UNKNOWN, "OVERLAY_SHARE_OF_COL"},
	} {
		t.Run(c.name, func(t *testing.T) {
			assertDidYouMeanParity(t, p, fsys, c.body, c.code, c.want)
		})
	}
}

// TestUnknownOperatorType_DidYouMean_InstanceCandidates: the candidates
// are the types THIS instance registers — a feature-profile-hidden
// type is never suggested (even as an alias's target), and an embedder
// extension type is, on predict and the runtime alike.
func TestUnknownOperatorType_DidYouMean_InstanceCandidates(t *testing.T) {
	t.Parallel()

	t.Run("hidden", func(t *testing.T) {
		p, fsys := didYouMeanCohort(t, pulse.Options{FeatureProfile: &pulse.FeatureProfile{
			Features: []string{"capability:process", "AGG_COUNT", "AGG_SUM", "TEST_T"}}})
		// AGG_AVERAGE is hidden: AGG_MEAN suggests nothing, never a
		// look-alike; AGG_SUMM still finds the offered AGG_SUM.
		assertDidYouMeanParity(t, p, fsys, `{"aggregations": [{"type": "AGG_MEAN", "field": "x"}]}`, errors.PROCESSING_CONFIG, "")
		assertDidYouMeanParity(t, p, fsys, `{"aggregations": [{"type": "AGG_AVERAGE", "field": "x"}]}`, errors.PROCESSING_CONFIG, "")
		assertDidYouMeanParity(t, p, fsys, `{"aggregations": [{"type": "AGG_SUMM", "field": "x"}]}`, errors.PROCESSING_CONFIG, "AGG_SUM")
		assertDidYouMeanParity(t, p, fsys, `{"tests": [{"type": "TEST_PEARSON", "field": "x", "field2": "y"}]}`, errors.PULSE_TEST_UNKNOWN_TYPE, "")
	})
	t.Run("extension", func(t *testing.T) {
		p, fsys := didYouMeanCohort(t, pulse.Options{Extensions: pulse.Extensions{Aggregators: []pulse.AggregatorRegistration{{
			Name:        "AGG_ACME_GINI",
			Description: "ACME Gini coefficient of a column.",
			Factory:     stubAggregatorFactory,
			Streamable:  true,
		}}}})
		assertDidYouMeanParity(t, p, fsys, `{"aggregations": [{"type": "AGG_ACME_GINNI", "field": "x"}]}`, errors.PROCESSING_CONFIG, "AGG_ACME_GINI")
	})
}
