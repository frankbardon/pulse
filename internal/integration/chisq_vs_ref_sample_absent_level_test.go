package integration_test

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/frankbardon/pulse"
	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/internal/io/csv"
	pio "github.com/frankbardon/pulse/io"
	"github.com/frankbardon/pulse/types"
	"github.com/spf13/afero"
)

// TestChiSqVsRefSample_AbsentLevelEndToEnd (#818): OVERLAY_CHISQ_VS_REF
// under reference_kind "sample" reads a row or column LEVEL one slot
// lacks entirely as zero counts, through the real crosstab and Compose
// path, instead of refusing PULSE_OVERLAY_KEY_SET_DIVERGENT. Predict
// never refused it (it depends on the data) and still passes; the
// layer's summary.zero_read_levels names the levels, with no warning.
//
// Data (region x seg counts). Target arm 1, weight 2 on every row:
// A·X 4, A·Y 2, B·X 3, B·Y 1, C·X 2, C·Y 3 (T = 15). Reference arm 0,
// weight 3: A·X 3, A·Y 3, B·X 2, B·Y 4 (R = 12); the "ragged" cohort
// adds B·Z 2 (R = 14), a column level the target lacks while the
// reference lacks row level C, so neither grid's levels contain the
// other's. For a 2 x k table χ² = Σ_j (t_j·R − r_j·T)² / (T·R·col_j):
//
//	row_absent:  C = AX AY BX BY CX CY, T·R = 180 → (9/7 + 441/5 + 36/5 +
//	             2304/5 + 576/2 + 1296/3) / 180 = 1242/175, df 5.
//	ragged:      C gains BZ (0, 2), T·R = 210 → (121/7 + 289/5 + 144/5 +
//	             2116/5 + 784/2 + 1764/3 + 900/2) / 210 = 34249/3675, df 6.
//
// Weighted, ragged: a probability weight constant within a slot scales
// that slot's Σw table back to its counts (Kish c = n_eff/Σw = 1/w), so
// χ² is the unweighted 34249/3675. A frequency weight reads the Σw
// tables 2t and 3r as is: χ² = 36·Σ(t_j R − r_j T)² / (6·T·R·(2t_j +
// 3r_j)) = (121/17 + 289/13 + 144/12 + 2116/14 + 784/4 + 1764/6 +
// 900/6) / 35, df 6.
func TestChiSqVsRefSample_AbsentLevelEndToEnd(t *testing.T) {
	t.Parallel()

	ragged := 121.0/17 + 289.0/13 + 144.0/12 + 2116.0/14 + 784.0/4 + 1764.0/6 + 900.0/6
	cases := []struct {
		name   string
		ragged bool
		weight *types.WeightSpec
		chisq  float64
		df     float64
		levels *types.OverlayZeroReadLevels
	}{
		{"row_absent", false, nil, 1242.0 / 175, 5,
			&types.OverlayZeroReadLevels{TargetOnlyRows: []string{"C"}}},
		{"ragged", true, nil, 34249.0 / 3675, 6,
			&types.OverlayZeroReadLevels{RefOnlyColumns: []string{"Z"}, TargetOnlyRows: []string{"C"}}},
		{"ragged_probability", true, &types.WeightSpec{Field: "w", Kind: types.WeightKindProbability}, 34249.0 / 3675, 6,
			&types.OverlayZeroReadLevels{RefOnlyColumns: []string{"Z"}, TargetOnlyRows: []string{"C"}}},
		{"ragged_frequency", true, &types.WeightSpec{Field: "w", Kind: types.WeightKindFrequency}, ragged / 35, 6,
			&types.OverlayZeroReadLevels{RefOnlyColumns: []string{"Z"}, TargetOnlyRows: []string{"C"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := absentLevelCohort(t, tc.ragged)
			ctx := context.Background()
			req := absentLevelCompose(tc.weight, "sample")
			env, err := p.PredictCompose(ctx, req)
			if pe := firstPredictError(t, env, err); pe != nil {
				t.Fatalf("predict: %+v", pe)
			}
			resp, err := p.Compose(ctx, req)
			if err != nil {
				t.Fatalf("compose: %v", err)
			}
			s := resp.Overlays[0].Summary
			if s == nil || s.Statistic == nil {
				t.Fatalf("summary %+v", s)
			}
			if got := *s.Statistic; math.Abs(got-tc.chisq) > 1e-12*tc.chisq {
				t.Errorf("χ² = %v, want %v", got, tc.chisq)
			}
			if s.Parameters["df"] != tc.df {
				t.Errorf("df = %v, want %v", s.Parameters["df"], tc.df)
			}
			if !reflect.DeepEqual(s.ZeroReadLevels, tc.levels) {
				t.Errorf("zero_read_levels = %+v, want %+v", s.ZeroReadLevels, tc.levels)
			}
			for _, w := range resp.Overlays[0].Warnings {
				if w.Code == "PULSE_OVERLAY_REF_ZERO" || w.Code == "PULSE_OVERLAY_KEY_SET_DIVERGENT" {
					t.Errorf("warning on an absent level: %+v", w)
				}
			}
			raw, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), `"zero_read_levels":{`) {
				t.Errorf("summary JSON lacks zero_read_levels: %s", raw)
			}

			// The fixed mode still refuses the same slots.
			if _, err := p.Compose(ctx, absentLevelCompose(tc.weight, "fixed")); err == nil || !strings.Contains(err.Error(), "key set divergent") {
				t.Errorf("reference_kind fixed: err = %v, want PULSE_OVERLAY_KEY_SET_DIVERGENT", err)
			}
		})
	}
}

func absentLevelCompose(weight *types.WeightSpec, referenceKind string) *types.ComposedRequest {
	slot := func(label, filter string) *types.Request {
		return &types.Request{
			Label:     label,
			Cohort:    &types.Cohort{Filename: "arms.pulse"},
			Weight:    weight,
			Filterers: []*types.Filterer{{Type: types.FILTER_EXPRESSION, Expression: filter}},
			Crosstab: &types.CrosstabSpec{
				Rows:    []*types.Group{{Type: types.GROUP_CATEGORY, Field: "region"}},
				Columns: []*types.Group{{Type: types.GROUP_CATEGORY, Field: "seg"}},
				Cell:    &types.Aggregation{Type: types.AGG_COUNT, Field: "arm", Label: "n"},
			},
		}
	}
	return &types.ComposedRequest{
		Requests: []*types.Request{slot("variant", "arm == 1"), slot("control", "arm == 0")},
		Overlays: []types.ComposeOverlaySpec{{Name: "o", Kind: types.OverlayKindChiSqVsRef, Scope: types.OverlayScopeMatrix,
			Reference: "control", Targets: []string{"variant"}, Params: map[string]any{"reference_kind": referenceKind}}},
	}
}

// absentLevelCohort imports the arms cohort the test's comment tables:
// the target (arm 1, weight 2) has row level C, the reference (arm 0,
// weight 3) lacks it; ragged adds the reference-only column level Z.
func absentLevelCohort(t *testing.T, ragged bool) *pulse.Pulse {
	t.Helper()
	fs := afero.NewMemMapFs()
	p, err := pulse.New(pulse.Options{FS: fs})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("arm,region,seg,w\n")
	add := func(arm int, region, seg string, n int) {
		for range n {
			b.WriteString(strconv.Itoa(arm) + "," + region + "," + seg + "," + strconv.Itoa(2+(1-arm)) + "\n")
		}
	}
	add(1, "A", "X", 4)
	add(1, "A", "Y", 2)
	add(1, "B", "X", 3)
	add(1, "B", "Y", 1)
	add(1, "C", "X", 2)
	add(1, "C", "Y", 3)
	add(0, "A", "X", 3)
	add(0, "A", "Y", 3)
	add(0, "B", "X", 2)
	add(0, "B", "Y", 4)
	if ragged {
		add(0, "B", "Z", 2)
	}
	if err := afero.WriteFile(fs, "arms.csv", []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	schema := &encoding.Schema{Fields: []encoding.Field{
		{Name: "arm", Type: encoding.FieldTypeU8, CsvColumnIdx: 0, ByteOffset: 0},
		{Name: "region", Type: encoding.FieldTypeCategoricalU8, CsvColumnIdx: 1, ByteOffset: 1, Dictionary: encoding.NewDictionary()},
		{Name: "seg", Type: encoding.FieldTypeCategoricalU8, CsvColumnIdx: 2, ByteOffset: 2, Dictionary: encoding.NewDictionary()},
		{Name: "w", Type: encoding.FieldTypeU8, CsvColumnIdx: 3, ByteOffset: 3},
	}}
	if _, err := p.Import(context.Background(), &pio.ImportJob{Source: csv.NewReader(fs, "arms.csv"), Target: "arms.pulse", Schema: schema, FS: fs}); err != nil {
		t.Fatalf("import: %v", err)
	}
	return p
}
