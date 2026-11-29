package didyoumean

import (
	"strings"
	"testing"

	"github.com/frankbardon/pulse/types"
)

func TestClosest_PerTier(t *testing.T) {
	t.Parallel()

	aggs := Names(types.AllAggregationTypes(), nil)
	tests := Names(types.AllTestTypes(), nil)
	wins := Names(types.AllWindowTypes(), nil)
	regs := Names(types.AllRegressionTypes(), nil)
	mats := Names(types.AllMatrixTypes(), nil)
	groups := Names(types.AllGroupTypes(), nil)
	filters := Names(types.AllFiltererTypes(), nil)
	attrs := Names(types.AllAttributeTypes(), nil)
	feats := Names(types.AllFeatureTypes(), nil)
	overlays := Names(types.AllOverlayKinds(), nil)
	for _, c := range []struct {
		tier, guess, want string
		candidates        []string
	}{
		// The alias table.
		{"aggregation", "AGG_MEAN", "AGG_AVERAGE", aggs},
		{"aggregation", "AGG_AVG", "AGG_AVERAGE", aggs},
		{"aggregation", "agg_mean", "AGG_AVERAGE", aggs},
		{"aggregation", "AGG_STD", "AGG_STDDEV", aggs},
		{"aggregation", "AGG_SD", "AGG_STDDEV", aggs},
		{"test", "TEST_ANOVA", "TEST_ANOVA_F", tests},
		{"regression", "REG_LINEAR", "REG_OLS", regs},
		{"matrix", "MAT_CORR", "MAT_CORRELATION", mats},
		{"window", "WIN_MOVING_AVERAGE", "WIN_MOVING_AVG", wins},
		// An alias of another family suggests nothing here.
		{"group", "AGG_MEAN", "", groups},
		// Case alone.
		{"aggregation", "agg_sum", "AGG_SUM", aggs},
		// The "_"-boundary prefix rule, both directions.
		{"test", "TEST_PEARSON", "TEST_PEARSON_R", tests},
		{"test", "TEST_MANN_WHITNEY", "TEST_MANN_WHITNEY_U", tests},
		{"test", "TEST_T_ONE_SAMPLE", "TEST_T", tests},
		// Edit distance.
		{"aggregation", "AGG_SUMM", "AGG_SUM", aggs},
		{"aggregation", "AGG_STDEV", "AGG_STDDEV", aggs},
		{"group", "GROUP_CATAGORY", "GROUP_CATEGORY", groups},
		{"filterer", "FILTER_INCLUDES", "FILTER_INCLUDE", filters},
		{"attribute", "ATTR_Z_SCORE", "ATTR_ZSCORE", attrs},
		{"feature", "FEAT_LOG2", "FEAT_LOG", feats},
		{"overlay", "OVERLAY_SHARE_OF_COLS", "OVERLAY_SHARE_OF_COL", overlays},
		// Nonsense: nothing close.
		{"aggregation", "AGG_NEVER_REGISTERED", "", aggs},
		{"aggregation", "XYZZY", "", aggs},
		{"aggregation", "", "", aggs},
		// A tie (AGG_MAX and AGG_MAE are one edit each) suggests nothing.
		{"aggregation", "AGG_MAM", "", aggs},
		// An ambiguous prefix (GROUP_SET_PER_ELEMENT / GROUP_SET_VALUE;
		// every AGG_SET_*) suggests nothing — never the edit-distance
		// neighbour (GROUP_DATE, AGG_SUM).
		{"group", "GROUP_SET", "", groups},
		{"aggregation", "AGG_SET", "", aggs},
		// A guess that is itself a candidate suggests nothing.
		{"aggregation", "AGG_SUM", "", aggs},
		// A short guess needs a closer match than a long one.
		{"window", "WIN_X", "", wins},
	} {
		if got := Closest(c.guess, c.candidates); got != c.want {
			t.Errorf("%s: Closest(%q) = %q, want %q", c.tier, c.guess, got, c.want)
		}
	}
}

// TestClosest_HiddenNeverSuggested: a name the hidden predicate drops
// is never a candidate — the alias, prefix and edit-distance rules
// alike — while an extension name is one.
func TestClosest_HiddenNeverSuggested(t *testing.T) {
	t.Parallel()

	hidden := func(n string) bool { return n == "AGG_AVERAGE" || n == "AGG_SUM" || n == "TEST_PEARSON_R" }
	aggs := Names(types.AllAggregationTypes(), hidden)
	tests := Names(types.AllTestTypes(), hidden)
	for _, g := range []string{"AGG_MEAN", "AGG_AVG", "AGG_SUMM"} {
		if got := Closest(g, aggs); got != "" {
			t.Errorf("Closest(%q) with the target hidden = %q, want none", g, got)
		}
	}
	if got := Closest("TEST_PEARSON", tests); got != "" {
		t.Errorf("Closest(TEST_PEARSON) with TEST_PEARSON_R hidden = %q, want none", got)
	}
	ext := Names(types.AllAggregationTypes(), hidden, []string{"AGG_ACME_GINI", "AGG_ACME_GINI", "AGG_SUM"})
	if got := Closest("AGG_ACME_GINNI", ext); got != "AGG_ACME_GINI" {
		t.Errorf("Closest(AGG_ACME_GINNI) = %q, want the extension AGG_ACME_GINI", got)
	}
	if got := Closest("AGG_SUMM", ext); got != "" {
		t.Errorf("a hidden built-in re-listed as an extension name was suggested: %q", got)
	}
}

func TestNames_SortedDeduplicated(t *testing.T) {
	t.Parallel()

	got := Names([]string{"B", "A", ""}, nil, []string{"C", "A"})
	if strings.Join(got, ",") != "A,B,C" {
		t.Errorf("Names = %v, want [A B C]", got)
	}
}

func TestAnnotate(t *testing.T) {
	t.Parallel()

	msg, d := Annotate("unknown aggregation type: AGG_MEAN", map[string]any{"type": "AGG_MEAN"}, "AGG_MEAN", []string{"AGG_AVERAGE", "AGG_MEDIAN"})
	if msg != "unknown aggregation type: AGG_MEAN (did you mean AGG_AVERAGE?)" || d["did_you_mean"] != "AGG_AVERAGE" || d["type"] != "AGG_MEAN" {
		t.Errorf("Annotate = %q %v", msg, d)
	}
	msg, d = Annotate("m", nil, "ZZZ", []string{"AGG_AVERAGE"})
	if msg != "m" || d != nil {
		t.Errorf("Annotate with no match = %q %v, want unchanged", msg, d)
	}
	_, d = Annotate("m", nil, "AGG_AVG", []string{"AGG_AVERAGE"})
	if d["did_you_mean"] != "AGG_AVERAGE" {
		t.Errorf("Annotate on nil details = %v", d)
	}
}
