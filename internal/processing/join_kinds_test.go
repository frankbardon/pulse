package processing

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/types"
)

// joinKindFixture is a left side (id nullable, score) and a right side
// (id, tier categorical, picks set, vec vector, bonus f64), none of the
// right fields nullable:
//
//	left:  id=1 score 10 · id=2 score 20 · id=null score 30 · id=4 score 40
//	right: id=1 (gold, {a}, [1 2], 100) · id=1 (silver, {}, [3 4], 200) ·
//	       id=4 (gold, {b}, [5 6], 400) · id=null (gold, {a}, [7 8], 900)
//
// The empty set mask on the second id=1 row is a SELECTION (present, no
// member), the very value an unmatched row must never read as.
func joinKindFixture() (left, right []*Record, ls, rs *encoding.Schema) {
	tiers, members := encoding.NewDictionary(), encoding.NewDictionary()
	for _, v := range []string{"gold", "silver"} {
		_, _ = tiers.Add(v)
	}
	for _, v := range []string{"a", "b"} {
		_, _ = members.Add(v)
	}
	ls = &encoding.Schema{Fields: []encoding.Field{
		{Name: "id", Type: encoding.FieldTypeU32, Nullable: true},
		{Name: "score", Type: encoding.FieldTypeF64, ByteOffset: 4},
	}}
	rs = &encoding.Schema{Fields: []encoding.Field{
		{Name: "id", Type: encoding.FieldTypeU32},
		{Name: "tier", Type: encoding.FieldTypeCategoricalU8, ByteOffset: 4, Dictionary: tiers},
		{Name: "picks", Type: encoding.FieldTypeSetU8, ByteOffset: 5, Dictionary: members},
		{Name: "vec", Type: encoding.FieldTypeVecF64, ByteOffset: 6},
		{Name: "bonus", Type: encoding.FieldTypeF64, ByteOffset: 22},
	}, Vectors: []encoding.VectorField{{FieldIndex: 3, Dim: 2}}}
	l := func(id *float64, score float64) *Record {
		v := map[string]float64{"score": score}
		var nulls map[string]bool
		if id != nil {
			v["id"] = *id
		} else {
			nulls = map[string]bool{"id": true}
		}
		return NewRecordWithNulls(ls, v, nulls)
	}
	r := func(id *float64, tier, mask uint64, vec []float64, bonus float64) *Record {
		v := map[string]float64{"tier": float64(tier), "picks": float64(mask), "bonus": bonus}
		var nulls map[string]bool
		if id != nil {
			v["id"] = *id
		} else {
			nulls = map[string]bool{"id": true}
		}
		return NewRecordWithWide(rs, v, nulls, map[string]any{"picks": mask, "vec": vec})
	}
	n := func(f float64) *float64 { return &f }
	left = []*Record{l(n(1), 10), l(n(2), 20), l(nil, 30), l(n(4), 40)}
	right = []*Record{
		r(n(1), 0, 1, []float64{1, 2}, 100),
		r(n(1), 1, 0, []float64{3, 4}, 200),
		r(n(4), 0, 2, []float64{5, 6}, 400),
		r(nil, 0, 1, []float64{7, 8}, 900),
	}
	return left, right, ls, rs
}

// joinedRow renders one joined record: each field's value, or "null"
// when the record reads it null through EVERY typed accessor (IsNull,
// NumericValue, StringValue, SetMaskValue, VectorValue).
func joinedRow(t *testing.T, rec *Record) string {
	t.Helper()
	var parts []string
	for _, f := range rec.Schema().Fields {
		name := f.Name
		if rec.IsNull(name) {
			_, numOK := rec.NumericValue(name)
			_, strOK := rec.StringValue(name)
			_, setOK := rec.SetMaskValue(name)
			_, vecOK := rec.VectorValue(name)
			if numOK || (f.Type.IsCategorical() && strOK) || (f.Type.IsSet() && setOK) || (f.Type.IsVector() && vecOK) {
				t.Fatalf("%s: IsNull but a typed accessor reads a value", name)
			}
			parts = append(parts, name+"=null")
			continue
		}
		switch {
		case f.Type.IsCategorical():
			s, _ := rec.StringValue(name)
			parts = append(parts, name+"="+s)
		case f.Type.IsSet():
			m, ok := rec.SetMaskValue(name)
			lo, _ := m.Uint64()
			parts = append(parts, fmt.Sprintf("%s=set:%v:%d", name, ok, lo))
		case f.Type.IsVector():
			v, _ := rec.VectorValue(name)
			parts = append(parts, fmt.Sprintf("%s=%v", name, v))
		default:
			v, _ := rec.NumericValue(name)
			parts = append(parts, fmt.Sprintf("%s=%v", name, v))
		}
	}
	return fmt.Sprint(parts)
}

func drainJoin(t *testing.T, it *HashJoinIterator) []string {
	t.Helper()
	var out []string
	for it.Next() {
		out = append(out, joinedRow(t, it.Record()))
	}
	if it.Err() != nil {
		t.Fatal(it.Err())
	}
	return out
}

// TestHashJoin_KindsSQLSemantics pins inner, left and anti row by row:
// left keeps every left row, an unmatched one (id 2, and the null-key
// row, which never matches the right side's null key) with every right
// field null through every typed accessor — the categorical, the set
// (null, not the empty mask a matched row can carry) and the vector
// included; anti keeps exactly those rows over the left schema. Keys are
// never coalesced: the right id stays null on an unmatched row. A Reset
// replays the same rows.
func TestHashJoin_KindsSQLSemantics(t *testing.T) {
	t.Parallel()

	matched := []string{
		"[id=1 score=10 r_id=1 r_tier=gold r_picks=set:true:1 r_vec=[1 2] r_bonus=100]",
		"[id=1 score=10 r_id=1 r_tier=silver r_picks=set:true:0 r_vec=[3 4] r_bonus=200]",
	}
	matched4 := "[id=4 score=40 r_id=4 r_tier=gold r_picks=set:true:2 r_vec=[5 6] r_bonus=400]"
	unmatched := func(id string, score int) string {
		return fmt.Sprintf("[id=%s score=%d r_id=null r_tier=null r_picks=null r_vec=null r_bonus=null]", id, score)
	}
	cases := []struct {
		kind       string
		want       []string
		maxMatches int
	}{
		{types.JoinKindInner, append(slices.Clone(matched), matched4), 2},
		{types.JoinKindLeft, append(slices.Clone(matched), unmatched("2", 20), unmatched("null", 30), matched4), 2},
		{types.JoinKindAnti, []string{"[id=2 score=20]", "[id=null score=30]"}, 1},
	}
	for _, c := range cases {
		t.Run(c.kind, func(t *testing.T) {
			t.Parallel()
			left, right, ls, rs := joinKindFixture()
			spec := &types.JoinSpec{Kind: c.kind, As: "r_", On: []types.OnPair{{LeftField: "id", RightField: "id"}}}
			it, joined, err := NewHashJoinIterator(NewSliceIterator(left), right, ls, rs, spec)
			if err != nil {
				t.Fatal(err)
			}
			if got := drainJoin(t, it); !slices.Equal(got, c.want) {
				t.Errorf("rows =\n  %v\nwant\n  %v", got, c.want)
			}
			if it.MaxMatches() != c.maxMatches {
				t.Errorf("MaxMatches = %d, want %d", it.MaxMatches(), c.maxMatches)
			}
			it.Reset()
			if got := drainJoin(t, it); !slices.Equal(got, c.want) {
				t.Errorf("after Reset rows = %v, want %v", got, c.want)
			}
			if c.kind == types.JoinKindLeft {
				for _, f := range joined.Fields[len(ls.Fields):] {
					if !f.Nullable {
						t.Errorf("left join right field %s is not nullable", f.Name)
					}
				}
			}
		})
	}
}

// TestHashJoin_LeftEmptyRight: a left join against an empty right side
// emits every left row once, its right side null; MaxMatches is 1 (a
// left row always emits), never the empty hash's 0.
func TestHashJoin_LeftEmptyRight(t *testing.T) {
	t.Parallel()

	left, _, ls, rs := joinKindFixture()
	spec := &types.JoinSpec{Kind: types.JoinKindLeft, As: "r_", On: []types.OnPair{{LeftField: "id", RightField: "id"}}}
	it, _, err := NewHashJoinIterator(NewSliceIterator(left), nil, ls, rs, spec)
	if err != nil {
		t.Fatal(err)
	}
	if got := drainJoin(t, it); len(got) != len(left) {
		t.Fatalf("rows = %v, want every left row", got)
	}
	if it.MaxMatches() != 1 {
		t.Errorf("MaxMatches = %d, want 1", it.MaxMatches())
	}
}

// TestHashJoin_OuterSQLSemantics pins the outer join row by row on the
// kind fixture: every left row as left emits it (the unmatched id 2 and
// the null-key row with every right field null), then — once the left
// side is exhausted — every right row no left row matched, in build
// order, with every left field null: here the null-key right row, which
// never matches (not even the left side's null key). Its set reads null,
// never the empty mask, its categorical and vector null too; keys are
// never coalesced (the left id stays null beside the right id). Both
// sides of the joined schema are nullable. MaxMatches is the key
// multiplicity (a left row emits at most 2), and a Reset clears the
// matched flags: the replay emits the same tail, not an empty one and
// not every right row.
func TestHashJoin_OuterSQLSemantics(t *testing.T) {
	t.Parallel()

	left, right, ls, rs := joinKindFixture()
	spec := &types.JoinSpec{Kind: types.JoinKindOuter, As: "r_", On: []types.OnPair{{LeftField: "id", RightField: "id"}}}
	it, joined, err := NewHashJoinIterator(NewSliceIterator(left), right, ls, rs, spec)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"[id=1 score=10 r_id=1 r_tier=gold r_picks=set:true:1 r_vec=[1 2] r_bonus=100]",
		"[id=1 score=10 r_id=1 r_tier=silver r_picks=set:true:0 r_vec=[3 4] r_bonus=200]",
		"[id=2 score=20 r_id=null r_tier=null r_picks=null r_vec=null r_bonus=null]",
		"[id=null score=30 r_id=null r_tier=null r_picks=null r_vec=null r_bonus=null]",
		"[id=4 score=40 r_id=4 r_tier=gold r_picks=set:true:2 r_vec=[5 6] r_bonus=400]",
		"[id=null score=null r_id=null r_tier=gold r_picks=set:true:1 r_vec=[7 8] r_bonus=900]",
	}
	if got := drainJoin(t, it); !slices.Equal(got, want) {
		t.Errorf("rows =\n  %v\nwant\n  %v", got, want)
	}
	if it.MaxMatches() != 2 {
		t.Errorf("MaxMatches = %d, want 2", it.MaxMatches())
	}
	if !slices.Equal(it.matched, []bool{true, true, true, false}) {
		t.Errorf("matched flags = %v, want the three keyed rows", it.matched)
	}
	it.Reset()
	if slices.Contains(it.matched, true) || it.tail || it.tailPos != 0 {
		t.Errorf("Reset kept outer state: matched %v, tail %v at %d", it.matched, it.tail, it.tailPos)
	}
	if got := drainJoin(t, it); !slices.Equal(got, want) {
		t.Errorf("after Reset rows =\n  %v\nwant\n  %v", got, want)
	}
	for _, f := range joined.Fields {
		if !f.Nullable {
			t.Errorf("outer join field %s is not nullable", f.Name)
		}
	}
}

// TestHashJoin_OuterUnmatchedBothSides: with no key in common every
// left row emits null-filled, then every right row does, in build
// order; an empty left side emits the whole right side, an empty right
// side the whole left side, and MaxMatches is at least 1 throughout.
func TestHashJoin_OuterUnmatchedBothSides(t *testing.T) {
	t.Parallel()

	left, right, ls, rs := joinKindFixture()
	spec := &types.JoinSpec{Kind: types.JoinKindOuter, As: "r_", On: []types.OnPair{{LeftField: "score", RightField: "bonus"}}}
	for _, c := range []struct {
		name        string
		left, right []*Record
		leftOnly    int
		rightOnly   int
	}{
		{"disjoint", left, right, len(left), len(right)},
		{"empty left", nil, right, 0, len(right)},
		{"empty right", left, nil, len(left), 0},
	} {
		it, _, err := NewHashJoinIterator(NewSliceIterator(c.left), c.right, ls, rs, spec)
		if err != nil {
			t.Fatal(err)
		}
		rows := drainJoin(t, it)
		var leftOnly, rightOnly int
		for _, r := range rows {
			switch {
			case strings.Contains(r, "r_bonus=null") && !strings.Contains(r, "score=null"):
				leftOnly++
			case strings.Contains(r, "score=null") && !strings.Contains(r, "r_bonus=null"):
				rightOnly++
			default:
				t.Errorf("%s: row %s is neither left-only nor right-only", c.name, r)
			}
		}
		if leftOnly != c.leftOnly || rightOnly != c.rightOnly {
			t.Errorf("%s: left-only %d, right-only %d; want %d, %d (%v)", c.name, leftOnly, rightOnly, c.leftOnly, c.rightOnly, rows)
		}
		if it.MaxMatches() != 1 {
			t.Errorf("%s: MaxMatches = %d, want 1", c.name, it.MaxMatches())
		}
	}
}

// TestProcessor_OuterJoinRunsBuffered: an outer join keeps the processor
// off its streaming arm both ways the gate learns the join — the
// request's own Joins (the CanStreamRequest parity hook) and the spec
// the join host records with SetJoin on its Joins-stripped request —
// while inner, left and anti stream; and the outer run's figures equal
// the streamed left join's plus its unmatched tail.
func TestProcessor_OuterJoinRunsBuffered(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	for _, kind := range []string{types.JoinKindInner, types.JoinKindLeft, types.JoinKindAnti, types.JoinKindOuter} {
		left, right, ls, rs := joinKindFixture()
		spec := &types.JoinSpec{Kind: kind, As: "r_", On: []types.OnPair{{LeftField: "id", RightField: "id"}}}
		it, joined, err := NewHashJoinIterator(NewSliceIterator(left), right, ls, rs, spec)
		if err != nil {
			t.Fatal(err)
		}
		req := &types.Request{Aggregations: []*types.Aggregation{
			{Type: types.AGG_COUNT, Field: "score", Label: "rows"},
			{Type: types.AGG_NULL_COUNT, Field: "score", Label: "null_score"},
		}}
		streams := kind != types.JoinKindOuter
		joinedReq := *req
		joinedReq.Joins = []*types.JoinSpec{spec}
		if got := CanStreamRequest(&joinedReq, joined); got != streams {
			t.Errorf("%s: CanStreamRequest = %v, want %v", kind, got, streams)
		}
		p := NewProcessor(joined)
		p.SetJoin(spec)
		resp, err := p.Process(ctx, req, it)
		if err != nil {
			t.Fatal(err)
		}
		if want := map[bool]ProcessPath{true: PathStreaming, false: PathBuffered}[streams]; p.LastPath() != want {
			t.Errorf("%s: path = %v, want %v", kind, p.LastPath(), want)
		}
		if kind == types.JoinKindOuter {
			// 5 left-side rows (id 1 twice), then the null-key right row.
			if got := resp.Data[0]; got["rows"] != float64(5) || got["null_score"] != float64(1) {
				t.Errorf("outer figures = %v, want rows 5, null_score 1", got)
			}
		}
	}
}
