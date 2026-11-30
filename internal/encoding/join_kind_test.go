package encoding

import (
	"slices"
	"testing"

	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/types"
)

// TestJoinKeysRefusals_Kinds: inner (and the empty kind), left and anti
// run; outer (known, not implemented yet) and an unknown kind are
// PULSE_JOIN_KIND_NOT_IMPLEMENTED {kind}, the empty kind never reported
// as "".
func TestJoinKeysRefusals_Kinds(t *testing.T) {
	t.Parallel()

	s := &encoding.Schema{Fields: []encoding.Field{{Name: "id", Type: encoding.FieldTypeU32}}}
	on := []types.OnPair{{LeftField: "id", RightField: "id"}}
	for _, c := range []struct {
		kind    string
		refused bool
	}{
		{"", false}, {types.JoinKindInner, false}, {types.JoinKindLeft, false}, {types.JoinKindAnti, false},
		{types.JoinKindOuter, true}, {"cross", true}, {"LEFT", true},
	} {
		got := JoinKeysRefusals(s, s, &types.JoinSpec{Kind: c.kind, On: on})
		if !c.refused {
			if len(got) != 0 {
				t.Errorf("kind %q refused: %v", c.kind, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Code != errors.PULSE_JOIN_KIND_NOT_IMPLEMENTED ||
			got[0].Message != JoinKindNotImplementedMessage || got[0].Details["kind"] != c.kind {
			t.Errorf("kind %q = %v, want one PULSE_JOIN_KIND_NOT_IMPLEMENTED {kind}", c.kind, got)
		}
	}
}

// joinedKindSchemas is a left / right pair, neither side nullable, the
// right one carrying a categorical, a set and a vector.
func joinedKindSchemas() (*encoding.Schema, *encoding.Schema) {
	left := &encoding.Schema{Fields: []encoding.Field{
		{Name: "id", Type: encoding.FieldTypeU32},
		{Name: "score", Type: encoding.FieldTypeF64},
		{Name: "emb", Type: encoding.FieldTypeVecF64},
	}, Vectors: []encoding.VectorField{{FieldIndex: 2, Dim: 2}}, ZoneField: "zone"}
	right := &encoding.Schema{Fields: []encoding.Field{
		{Name: "id", Type: encoding.FieldTypeU32},
		{Name: "tier", Type: encoding.FieldTypeCategoricalU8, Dictionary: encoding.NewDictionary()},
		{Name: "picks", Type: encoding.FieldTypeSetU8, Dictionary: encoding.NewDictionary()},
		{Name: "vec", Type: encoding.FieldTypeVecF32},
	}, Vectors: []encoding.VectorField{{FieldIndex: 3, Dim: 3}}}
	return left, right
}

// TestJoinedSchema_KindShapes pins the one join-schema rule per kind:
// inner keeps the right side's nullability, left makes every right
// field nullable (and leaves the left side alone), anti is the left
// schema alone — no `as`, no collision — and the input schemas are
// never mutated.
func TestJoinedSchema_KindShapes(t *testing.T) {
	t.Parallel()

	names := func(s *encoding.Schema) []string {
		var out []string
		for _, f := range s.Fields {
			out = append(out, f.Name)
		}
		return out
	}
	nullable := func(s *encoding.Schema) []string {
		var out []string
		for _, f := range s.Fields {
			if f.Nullable {
				out = append(out, f.Name)
			}
		}
		return out
	}
	left, right := joinedKindSchemas()
	for _, c := range []struct {
		kind, as      string
		names, nulls  []string
		vectorIndexes []int
	}{
		{"", "r_", []string{"id", "score", "emb", "r_id", "r_tier", "r_picks", "r_vec"}, nil, []int{2, 6}},
		{types.JoinKindInner, "r_", []string{"id", "score", "emb", "r_id", "r_tier", "r_picks", "r_vec"}, nil, []int{2, 6}},
		{types.JoinKindLeft, "r_", []string{"id", "score", "emb", "r_id", "r_tier", "r_picks", "r_vec"},
			[]string{"r_id", "r_tier", "r_picks", "r_vec"}, []int{2, 6}},
		// No `as`: the right "id" would collide, but anti carries no
		// right field.
		{types.JoinKindAnti, "", []string{"id", "score", "emb"}, nil, []int{2}},
		{types.JoinKindAnti, "r_", []string{"id", "score", "emb"}, nil, []int{2}},
	} {
		j, err := JoinedSchema(left, right, &types.JoinSpec{Kind: c.kind, As: c.as})
		if err != nil {
			t.Fatalf("kind %q: %v", c.kind, err)
		}
		if got := names(j); !slices.Equal(got, c.names) {
			t.Errorf("kind %q fields = %v, want %v", c.kind, got, c.names)
		}
		if got := nullable(j); !slices.Equal(got, c.nulls) {
			t.Errorf("kind %q nullable = %v, want %v", c.kind, got, c.nulls)
		}
		var vi []int
		for _, v := range j.Vectors {
			vi = append(vi, v.FieldIndex)
		}
		if !slices.Equal(vi, c.vectorIndexes) {
			t.Errorf("kind %q vector indexes = %v, want %v", c.kind, vi, c.vectorIndexes)
		}
		if j.ZoneField != "zone" {
			t.Errorf("kind %q zone field = %q, want the left's", c.kind, j.ZoneField)
		}
	}
	for _, f := range right.Fields {
		if f.Nullable {
			t.Fatalf("a left join mutated the right schema: %s nullable", f.Name)
		}
	}
	// Inner and left still refuse a collision.
	for _, kind := range []string{types.JoinKindInner, types.JoinKindLeft} {
		if _, err := JoinedSchema(left, right, &types.JoinSpec{Kind: kind}); !errors.HasCode(err, errors.PULSE_JOIN_FIELD_COLLISION) {
			t.Errorf("kind %q without as: err = %v, want PULSE_JOIN_FIELD_COLLISION", kind, err)
		}
	}
}
