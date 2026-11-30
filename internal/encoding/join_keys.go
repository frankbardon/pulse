package encoding

import (
	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/types"
)

// JoinKeySetRejection is the one explanation for refusing a set_*
// column as a join key, whichever side asks.
//
// A set mask has no single unambiguous equality value — the empty
// selection, a single-member mask and a multi-member mask are all
// distinct legal states — and the equality the hash join would use is
// worse than ambiguous: its key stringifies the LOSSY float64 echo of
// the mask (the low 64 bits for set_u128 / set_u256, a value already
// past float64's mantissa above 2^53 for set_u64), so two different
// selections collapse onto one key and rows join that share no answer.
const JoinKeySetRejection = "a set_* column cannot be a join key: a multi-select bitmask has no single unambiguous equality value (empty selection, single-member and multi-member masks are all distinct legal states), and its numeric echo is lossy — use a FILTER_SET_* membership predicate instead"

// JoinKeyVectorRejection is the one explanation for refusing a native
// vector column (vec_f32 / vec_f64) as a join key, whichever side asks:
// a vector has dim values per row and no single equality value, and
// the hash join's key reads a row's ONE numeric value, which a vector
// does not have — every row would key as missing and join nothing.
const JoinKeyVectorRejection = "a vec_f32 / vec_f64 column cannot be a join key: a vector has dim values per row and no single equality value — join on a scalar key column; a vector column is carried THROUGH a join unchanged"

// JoinKeyU64FloatRejection is the one explanation for refusing a u64
// key paired with an f32 / f64 key, whichever side asks. A u64 key
// compares on its EXACT stored word (an id above 2^53 is never folded
// onto its float64 echo), and a float holds no exact integer above
// 2^53, so the pairing could only ever match through the lossy echo
// the exact key exists to retire. Exact or nothing.
const JoinKeyU64FloatRejection = "a u64 join key cannot pair with an f32 / f64 key: a u64 key compares on its exact stored word, and a float has no exact integer above 2^53, so the pair could only match through a lossy float echo — key both sides as an integer type (u64, or u4 / u8 / u16 / u32 when the values fit)"

// JoinKeysRefusals is the ONE join-key rule. It judges a JoinSpec's
// kind and OnPairs against the left and right cohort schemas and
// returns every refusal, in the order the runtime meets them:
//
//   - no OnPair at all — PULSE_JOIN_KEYS_EMPTY (no details);
//   - a kind other than inner, left or anti (empty is inner; outer is
//     known but not implemented yet) — PULSE_JOIN_KIND_NOT_IMPLEMENTED
//     {kind} with JoinKindNotImplementedMessage;
//   - per OnPair i, in order: a blank side — PULSE_JOIN_KEYS_EMPTY
//     {index}; a LeftField the left schema lacks, then a RightField the
//     right schema lacks — PULSE_JOIN_FIELD_UNKNOWN {field, index}; key
//     types that cannot be compared — PULSE_JOIN_TYPE_MISMATCH
//     {left_field, left_type, right_field, right_type, index}, plus
//     reason "set_key" with JoinKeySetRejection for a set_* key, reason
//     "vector_key" with JoinKeyVectorRejection for a vec_f32 / vec_f64
//     key, reason "u64_float_key" with JoinKeyU64FloatRejection for a
//     u64 key paired with an f32 / f64 key.
//
// The runtime (processing.NewHashJoinIterator, and the service before it
// materialises the right side) refuses with the first entry; predict,
// ValidateJoin and the Compose / chain validators report them — so a
// caller sees the same code, message and details from either side.
// A nil spec or schema yields nil: there is nothing to judge.
func JoinKeysRefusals(left, right *encoding.Schema, spec *types.JoinSpec) []*errors.CodedError {
	if spec == nil || left == nil || right == nil {
		return nil
	}
	var out []*errors.CodedError
	if len(spec.On) == 0 {
		out = append(out, errors.NewCodedError(errors.PULSE_JOIN_KEYS_EMPTY,
			"a join's on is empty; at least one {left_field, right_field} pair is required"))
	}
	if kind := JoinKindOf(spec); !JoinKindImplemented(kind) {
		out = append(out, errors.NewCodedErrorWithDetails(errors.PULSE_JOIN_KIND_NOT_IMPLEMENTED,
			JoinKindNotImplementedMessage,
			map[string]any{"kind": kind}))
	}
	for i, pair := range spec.On {
		if pair.LeftField == "" || pair.RightField == "" {
			out = append(out, errors.NewCodedErrorWithDetails(errors.PULSE_JOIN_KEYS_EMPTY,
				"a join's on pair requires both left_field and right_field",
				map[string]any{"index": i}))
			continue
		}
		lf := left.Field(pair.LeftField)
		if lf == nil {
			out = append(out, errors.NewCodedErrorWithDetails(errors.PULSE_JOIN_FIELD_UNKNOWN,
				"a join's on left_field is not a field of the left cohort",
				map[string]any{"field": pair.LeftField, "index": i}))
			continue
		}
		rf := right.Field(pair.RightField)
		if rf == nil {
			out = append(out, errors.NewCodedErrorWithDetails(errors.PULSE_JOIN_FIELD_UNKNOWN,
				"a join's on right_field is not a field of the right cohort",
				map[string]any{"field": pair.RightField, "index": i}))
			continue
		}
		if !JoinKeyTypesCompatible(lf.Type, rf.Type) {
			details := map[string]any{
				"left_field":  pair.LeftField,
				"left_type":   lf.Type.String(),
				"right_field": pair.RightField,
				"right_type":  rf.Type.String(),
				"index":       i,
			}
			msg := "join key types are not compatible"
			switch {
			case lf.Type.IsSet() || rf.Type.IsSet():
				// Same rung on both sides still lands here, so say why
				// rather than leave "not compatible" reading as a typo.
				msg = JoinKeySetRejection
				details["reason"] = "set_key"
			case lf.Type.IsVector() || rf.Type.IsVector():
				msg = JoinKeyVectorRejection
				details["reason"] = "vector_key"
			case joinU64Float(lf.Type, rf.Type):
				msg = JoinKeyU64FloatRejection
				details["reason"] = "u64_float_key"
			}
			out = append(out, errors.NewCodedErrorWithDetails(errors.PULSE_JOIN_TYPE_MISMATCH, msg, details))
		}
	}
	return out
}

// JoinKeysRefusal is the first of JoinKeysRefusals, or nil — the
// refusal the runtime returns.
func JoinKeysRefusal(left, right *encoding.Schema, spec *types.JoinSpec) error {
	if all := JoinKeysRefusals(left, right, spec); len(all) > 0 {
		return all[0]
	}
	return nil
}

// JoinKeyTypesCompatible reports whether two schema types can be
// compared as equi-join keys after normalisation. The conservative v1
// rule: a set_* column never (not even against an identical rung — see
// JoinKeySetRejection), nor a vector column (JoinKeyVectorRejection);
// identical types match; categorical types of
// any width match each other (dict strings normalise to text); the
// unsigned-int / float / date family matches within itself, except that
// u64 never pairs with f32 / f64 (JoinKeyU64FloatRejection — a u64 key
// is exact, a float key above 2^53 cannot be). decimal128 matches only
// decimal128 (precision differences matter).
func JoinKeyTypesCompatible(a, b encoding.FieldType) bool {
	if a.IsSet() || b.IsSet() || a.IsVector() || b.IsVector() {
		return false
	}
	if joinU64Float(a, b) {
		return false
	}
	if a == b {
		return true
	}
	if a.IsCategorical() && b.IsCategorical() {
		return true
	}
	return joinNumericFamily(a) && joinNumericFamily(b)
}

func joinNumericFamily(t encoding.FieldType) bool {
	switch t {
	case encoding.FieldTypeU4,
		encoding.FieldTypeU8, encoding.FieldTypeU16, encoding.FieldTypeU32, encoding.FieldTypeU64,
		encoding.FieldTypeF32, encoding.FieldTypeF64,
		encoding.FieldTypeDate:
		return true
	}
	return false
}

// joinU64Float reports a u64 key paired with an f32 / f64 key, in
// either order.
func joinU64Float(a, b encoding.FieldType) bool {
	isFloat := func(t encoding.FieldType) bool {
		return t == encoding.FieldTypeF32 || t == encoding.FieldTypeF64
	}
	return (a == encoding.FieldTypeU64 && isFloat(b)) || (b == encoding.FieldTypeU64 && isFloat(a))
}
