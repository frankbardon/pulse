package integration_test

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/frankbardon/pulse"
	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/internal/io/csv"
	pio "github.com/frankbardon/pulse/io"
	"github.com/frankbardon/pulse/types"
	"github.com/spf13/afero"
)

// TestChiSqVsRefSample_OneSidedCellsEndToEnd: OVERLAY_CHISQ_VS_REF
// under reference_kind "sample" through the real crosstab path. The
// target arm (arm 1) observes region A x segment X, which the reference
// arm (arm 0) lacks; the reference observes B x X, which the target
// lacks; neither observes B x Z. The crosstab leaves a one-sided
// combination not Present on the other slot, and the cell set C is the
// union of both grids (E4-S4 decision): the two one-sided cells count
// (read as 0 on the empty side), B x Z drops. Both grids hold the same
// levels here, so summary.zero_read_levels stays absent. (A row or
// column LEVEL one slot lacks entirely reads 0 the same way since #818
// — TestChiSqVsRefSample_AbsentLevelEndToEnd.)
//
// Hand computation (2 x k: χ² = Σ_j (t_j·R − r_j·T)² / (T·R·col_j)):
// C = A·X (4,0), A·Y (2,3), A·Z (2,1), B·X (0,2), B·Y (3,4); T = 11,
// R = 10 → (1600/4 + 169/5 + 81/3 + 484/2 + 196/7) / 110 = 1827/275 =
// 6.643636…, df 4. Reading only the cells Present on both sides gives
// three cells and df 2.
func TestChiSqVsRefSample_OneSidedCellsEndToEnd(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	p, err := pulse.New(pulse.Options{FS: fs})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("arm,region,seg\n")
	add := func(arm, region, seg string, n int) {
		for range n {
			b.WriteString(arm + "," + region + "," + seg + "\n")
		}
	}
	add("1", "A", "X", 4)
	add("1", "A", "Y", 2)
	add("1", "A", "Z", 2)
	add("1", "B", "Y", 3)
	add("0", "A", "Y", 3)
	add("0", "A", "Z", 1)
	add("0", "B", "X", 2)
	add("0", "B", "Y", 4)
	if err := afero.WriteFile(fs, "arms.csv", []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	schema := &encoding.Schema{Fields: []encoding.Field{
		{Name: "arm", Type: encoding.FieldTypeU8, CsvColumnIdx: 0, ByteOffset: 0},
		{Name: "region", Type: encoding.FieldTypeCategoricalU8, CsvColumnIdx: 1, ByteOffset: 1, Dictionary: encoding.NewDictionary()},
		{Name: "seg", Type: encoding.FieldTypeCategoricalU8, CsvColumnIdx: 2, ByteOffset: 2, Dictionary: encoding.NewDictionary()},
	}}
	ctx := context.Background()
	if _, err := p.Import(ctx, &pio.ImportJob{Source: csv.NewReader(fs, "arms.csv"), Target: "arms.pulse", Schema: schema, FS: fs}); err != nil {
		t.Fatalf("import: %v", err)
	}
	slot := func(label, filter string) *types.Request {
		return &types.Request{
			Label:     label,
			Cohort:    &types.Cohort{Filename: "arms.pulse"},
			Filterers: []*types.Filterer{{Type: types.FILTER_EXPRESSION, Expression: filter}},
			Crosstab: &types.CrosstabSpec{
				Rows:    []*types.Group{{Type: types.GROUP_CATEGORY, Field: "region"}},
				Columns: []*types.Group{{Type: types.GROUP_CATEGORY, Field: "seg"}},
				Cell:    &types.Aggregation{Type: types.AGG_COUNT, Field: "arm", Label: "n"},
			},
		}
	}
	req := &types.ComposedRequest{
		Requests: []*types.Request{slot("variant", "arm == 1"), slot("control", "arm == 0")},
		Overlays: []types.ComposeOverlaySpec{{Name: "o", Kind: types.OverlayKindChiSqVsRef, Scope: types.OverlayScopeMatrix,
			Reference: "control", Targets: []string{"variant"}, Params: map[string]any{"reference_kind": "sample"}}},
	}
	env, err := p.PredictCompose(ctx, req)
	if pe := firstPredictError(t, env, err); pe != nil {
		t.Fatalf("predict: %+v", pe)
	}
	resp, err := p.Compose(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	s := resp.Overlays[0].Summary
	if s == nil || s.Statistic == nil {
		t.Fatalf("summary %+v", s)
	}
	if got, want := *s.Statistic, 1827.0/275; math.Abs(got-want) > 1e-12*want {
		t.Errorf("χ² = %v, want %v (1827/275)", got, want)
	}
	if s.Parameters["df"] != 4 {
		t.Errorf("df = %v, want 4", s.Parameters["df"])
	}
	if s.ZeroReadLevels != nil {
		t.Errorf("zero_read_levels = %+v, want nil (no level one slot lacks)", s.ZeroReadLevels)
	}
	for _, w := range resp.Warnings {
		if w.Code == "PULSE_OVERLAY_REF_ZERO" {
			t.Errorf("PULSE_OVERLAY_REF_ZERO on a one-sided cell: %+v", w)
		}
	}
}
