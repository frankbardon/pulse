package pulse

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/extend"
	"github.com/frankbardon/pulse/internal/processing"
	"github.com/frankbardon/pulse/types"
	"github.com/spf13/afero"
)

// extension_key_rank_test.go pins extend.KeyRanker (#816): an extension
// grouper that implements it emits its buckets in rank order on every
// arm — buffered, streamed, sharded (fresh per-partition instances
// merged under ShardWorkers), a crosstab axis on the buffered and the
// fused arm, and a Request.Sort on the key column — while an explicit
// crosstab Include and an explicit Request.Sort still win and a grouper
// without the interface keeps string order, byte-identically. The
// fixture is bucket_order_test.go's (x = -15…24 over one file and a
// 4-shard archive).

const (
	keyRankRanked   = types.GroupType("GROUP_ACME_FIVES_RANKED")
	keyRankUnranked = types.GroupType("GROUP_ACME_FIVES_PLAIN")
)

// keyRankFives keys x by its five-wide floor ("-15", "-10", …, "15");
// x >= 20 lands in a straggler: "over" (20, 21, 22) or "high" (23, 24).
type keyRankFives struct{}

func (keyRankFives) key(rec extend.Record, field string) (string, bool) {
	x, ok := rec.NumericValue(field)
	if !ok {
		return "", false
	}
	switch {
	case x >= 23:
		return "high", true
	case x >= 20:
		return "over", true
	}
	return strconv.Itoa(int(math.Floor(x/5) * 5)), true
}

func (g keyRankFives) Group(rows extend.Rows, field string) (map[string][]int, error) {
	out := map[string][]int{}
	for i := 0; i < rows.Len(); i++ {
		if k, ok := g.key(rows.At(i), field); ok {
			out[k] = append(out[k], i)
		}
	}
	return out, nil
}

func (g keyRankFives) KeyForRow(rec extend.Record, field string) (string, bool, error) {
	k, ok := g.key(rec, field)
	return k, ok, nil
}

// keyRankFivesRanked adds the rank: a numeric key ranks by its value;
// "over" / "high" are stragglers (false), so they sort after every
// ranked key, alphabetically among themselves.
type keyRankFivesRanked struct{ keyRankFives }

func (keyRankFivesRanked) KeyRank(key string) (float64, bool) {
	v, err := strconv.ParseFloat(key, 64)
	return v, err == nil
}

var _ extend.KeyRanker = keyRankFivesRanked{}

// keyRankWant is the ranked emission order; keyRankStringOrder the
// string order the unranked twin keeps.
var (
	keyRankWant        = []string{"-15", "-10", "-5", "0", "5", "10", "15", "high", "over"}
	keyRankStringOrder = []string{"-10", "-15", "-5", "0", "10", "15", "5", "high", "over"}
)

// keyRankEngine registers both groupers (Streamable and Mergeable, so
// they reach the streamed, sharded-parallel and fused arms) over the
// bucket-order fixture; built counts the ranked factory's instances.
func keyRankEngine(t *testing.T, opts Options, built *atomic.Int64) *Pulse {
	t.Helper()
	reg := func(name types.GroupType, ranked bool) GrouperRegistration {
		return GrouperRegistration{
			Name:        name,
			Description: "test five-wide grouper",
			Factory: func(*types.Group, *encoding.Schema) (extend.Grouper, error) {
				if ranked {
					if built != nil {
						built.Add(1)
					}
					return keyRankFivesRanked{}, nil
				}
				return keyRankFives{}, nil
			},
			// The grouper reads only its own Group.Field, so it
			// declares no extra inputs (which admits the fused arm).
			FieldInputs: func(json.RawMessage) []string { return nil },
			Streamable:  true,
			Mergeable:   true,
		}
	}
	opts.Extensions = Extensions{Groupers: []GrouperRegistration{reg(keyRankRanked, true), reg(keyRankUnranked, false)}}
	opts.FS = afero.NewMemMapFs()
	p, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	buildCohort(t, p, "flat.pulse", bucketOrderSchema(), CohortBuilderOptions{}, bucketOrderRows())
	buildCohort(t, p, "arch.pulse", bucketOrderSchema(), CohortBuilderOptions{Shards: &ShardSplit{MaxRecords: 13}}, bucketOrderRows())
	return p
}

func keyRankGroup(name types.GroupType) *types.Group {
	return &types.Group{Type: name, Field: "x"}
}

// TestExtensionKeyRank_GroupedRowsEveryArm: the ranked grouper's Data
// rows follow its rank buffered and streamed, over a file and a shard
// archive, serial and under ShardWorkers (one fresh instance per shard,
// merged); the unranked twin keeps string order on the same arms.
func TestExtensionKeyRank_GroupedRowsEveryArm(t *testing.T) {
	t.Parallel()

	for _, workers := range []int{0, 4} {
		var built atomic.Int64
		p := keyRankEngine(t, Options{ShardWorkers: workers, DecodeWorkers: workers}, &built)
		for _, tc := range []struct {
			name types.GroupType
			want []string
		}{
			{keyRankRanked, keyRankWant},
			{keyRankUnranked, keyRankStringOrder},
		} {
			for _, cohort := range []string{"flat.pulse", "arch.pulse"} {
				label := fmt.Sprintf("workers=%d/%s/%s", workers, tc.name, cohort)
				resp, err := p.Process(context.Background(), bucketOrderGroupReq(cohort, keyRankGroup(tc.name)))
				if err != nil {
					t.Fatalf("%s: %v", label, err)
				}
				if got := columnOf(resp.Data, "x"); !reflect.DeepEqual(got, tc.want) {
					t.Errorf("%s buffered rows = %v\nwant %v", label, got, tc.want)
				}
				if got := columnOf(streamRows(t, p, bucketOrderGroupReq(cohort, keyRankGroup(tc.name))), "x"); !reflect.DeepEqual(got, tc.want) {
					t.Errorf("%s streamed rows = %v\nwant %v", label, got, tc.want)
				}
			}
		}
		// The sharded runs built a fresh ranked instance per partition
		// (4 shards), each ranking identically.
		if workers > 0 && built.Load() < 4 {
			t.Errorf("workers=%d: ranked factory built %d instances, want >= 4 (one per shard)", workers, built.Load())
		}
	}
}

// TestExtensionKeyRank_SortAndComposite: a Request.Sort on the key column
// follows the rank (desc reverses it); a Sort on another column wins
// over it; a composite orders the ranked position by rank.
func TestExtensionKeyRank_SortAndComposite(t *testing.T) {
	t.Parallel()

	p := keyRankEngine(t, Options{}, nil)
	ctx := context.Background()
	for _, desc := range []bool{false, true} {
		req := bucketOrderGroupReq("flat.pulse", keyRankGroup(keyRankRanked))
		req.Sort = []types.OrderKey{{Field: "x", Desc: desc}}
		resp, err := p.Process(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		want := slices.Clone(keyRankWant)
		if desc {
			slices.Reverse(want)
		}
		if got := columnOf(resp.Data, "x"); !reflect.DeepEqual(got, want) {
			t.Errorf("key-column sort (desc=%v) = %v, want %v", desc, got, want)
		}
	}

	// A sort on the aggregate wins: sum ascending puts the most negative
	// bucket first, then by sum.
	req := bucketOrderGroupReq("flat.pulse", keyRankGroup(keyRankRanked))
	req.Sort = []types.OrderKey{{Field: "sum", Desc: true}}
	resp, err := p.Process(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	sums := make([]float64, len(resp.Data))
	for i, r := range resp.Data {
		sums[i], _ = r["sum"].(float64)
	}
	if !slices.IsSortedFunc(sums, func(a, b float64) int { return -1 * cmpFloat(a, b) }) {
		t.Errorf("sum-desc rows not sorted by sum: %v (keys %v)", sums, columnOf(resp.Data, "x"))
	}
	if got := columnOf(resp.Data, "x"); reflect.DeepEqual(got, keyRankWant) {
		t.Errorf("sum-desc sort left the rank order %v — the explicit sort did not win", got)
	}

	region := &types.Group{Type: types.GROUP_CATEGORY, Field: "region"}
	resp, err = p.Process(ctx, bucketOrderGroupReq("flat.pulse", keyRankGroup(keyRankRanked), region))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, k := range keyRankWant {
		want = append(want, k+"|north", k+"|south")
	}
	got := make([]string, len(resp.Data))
	for i, r := range resp.Data {
		got[i] = fmt.Sprint(r["x"]) + "|" + fmt.Sprint(r["region"])
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ranked × region = %v\nwant %v", got, want)
	}
}

func cmpFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// TestExtensionKeyRank_CrosstabAxesBothArms: a crosstab row axis over the
// ranked grouper follows the rank on the buffered and the fused arm
// (predict says fusable), over a file and an archive; an explicit axis
// Include still leads; the unranked twin keeps string order.
func TestExtensionKeyRank_CrosstabAxesBothArms(t *testing.T) {
	t.Parallel()

	region := &types.Group{Type: types.GROUP_CATEGORY, Field: "region"}
	xt := func(cohort string, rows *types.Group) *Request {
		return &Request{
			Cohort: &types.Cohort{Filename: cohort},
			Crosstab: &types.CrosstabSpec{
				Rows:    []*types.Group{rows},
				Columns: []*types.Group{region},
				Cell:    &types.Aggregation{Type: types.AGG_COUNT, Field: "s", Label: "n"},
			},
		}
	}
	for _, disable := range []bool{false, true} {
		p := keyRankEngine(t, Options{DisableCrosstabFusion: disable}, nil)
		for _, cohort := range []string{"flat.pulse", "arch.pulse"} {
			name := fmt.Sprintf("fusion_disabled=%v/%s", disable, cohort)
			if !disable {
				pr, err := p.Predict(context.Background(), xt(cohort, keyRankGroup(keyRankRanked)))
				if err != nil {
					t.Fatal(err)
				}
				if pr.CrosstabFusable == nil || !*pr.CrosstabFusable {
					t.Fatalf("%s: ranked × region not fusable (%v) — the fused arm is untested", name, pr.CrosstabFusionReasons)
				}
			}
			for _, tc := range []struct {
				name types.GroupType
				want []string
			}{
				{keyRankRanked, keyRankWant},
				{keyRankUnranked, keyRankStringOrder},
			} {
				resp, err := p.Process(context.Background(), xt(cohort, keyRankGroup(tc.name)))
				if err != nil {
					t.Fatal(err)
				}
				if got := axisStrings(resp.Crosstab.Matrix.RowKeys, 0); !reflect.DeepEqual(got, tc.want) {
					t.Errorf("%s %s rows = %v\nwant %v", name, tc.name, got, tc.want)
				}
			}

			// An explicit Include leads: its listed keys in listed order,
			// then (an extension grouper keys every bucket itself) the
			// unlisted keys as include stragglers, alphabetically — the
			// include path's rule, not the rank.
			g := keyRankGroup(keyRankRanked)
			g.Include = []string{"10", "-15", "over"}
			resp, err := p.Process(context.Background(), xt(cohort, g))
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"10", "-15", "over", "-10", "-5", "0", "15", "5", "high"}
			if got := axisStrings(resp.Crosstab.Matrix.RowKeys, 0); !reflect.DeepEqual(got, want) {
				t.Errorf("%s include rows = %v, want %v", name, got, want)
			}
		}
	}
}

// TestAdaptGrouper_ForwardsKeyRank: every adapted wrapper (each
// capability combination embeds grpCore) exposes the embedder's KeyRank
// through processing.KeyRankSource; a value without extend.KeyRanker
// answers nil, the string-order path.
func TestAdaptGrouper_ForwardsKeyRank(t *testing.T) {
	t.Parallel()

	emit := func(extend.Grouper) (map[string]any, error) { return nil, nil }
	for _, tc := range []struct {
		name      string
		emit      GrouperComponentsFunc
		mergeable bool
	}{
		{"plain", nil, false},
		{"meta", emit, false},
		{"merge", nil, true},
		{"meta+merge", emit, true},
	} {
		ranked := adaptGrouper(keyRankRanked, "x", keyRankFivesRanked{}, tc.emit, tc.mergeable)
		src, ok := ranked.(processing.KeyRankSource)
		if !ok {
			t.Fatalf("%s: adapted %T is not a processing.KeyRankSource", tc.name, ranked)
		}
		rank := src.KeyRankFunc()
		if rank == nil {
			t.Fatalf("%s: ranked grouper's KeyRankFunc is nil", tc.name)
		}
		if r, ok := rank("-10"); !ok || r != -10 {
			t.Errorf("%s: rank(-10) = %v, %v; want -10, true", tc.name, r, ok)
		}
		if _, ok := rank("over"); ok {
			t.Errorf("%s: rank(over) ranked; want a straggler", tc.name)
		}
		plain := adaptGrouper(keyRankUnranked, "x", keyRankFives{}, tc.emit, tc.mergeable)
		if f := plain.(processing.KeyRankSource).KeyRankFunc(); f != nil {
			t.Errorf("%s: unranked grouper's KeyRankFunc is non-nil", tc.name)
		}
	}
}
