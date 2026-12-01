package types

// Join kinds: the values JoinSpec.Kind takes. An empty Kind is
// JoinKindInner. Each kind follows SQL semantics.
const (
	// JoinKindInner emits one joined record per matched (left, right)
	// pair. A left row with no match, or null on any key field, is
	// dropped.
	JoinKindInner = "inner"
	// JoinKindLeft emits every left row: one joined record per match,
	// and a left row with no match (a null key never matches) once, its
	// right fields null — never 0, an empty set mask or a zero vector.
	// Every right field of the joined schema is nullable.
	JoinKindLeft = "left"
	// JoinKindAnti emits each left row that has no match, a null-key
	// row included, unchanged. The joined schema is the left schema
	// alone: As and the field-collision rule do not apply.
	JoinKindAnti = "anti"
	// JoinKindOuter emits every left row as JoinKindLeft does, then
	// every right row no left row matched (a null-key right row never
	// matches), once, its left fields null. Every left and right field
	// of the joined schema is nullable. An outer join runs the buffered
	// processor arm: its unmatched right rows follow the exhausted left
	// side.
	JoinKindOuter = "outer"
)

// JoinSpec describes a single hash-join leg attached to a Request.
// Each spec joins the request's primary cohort against a named right-
// side cohort path. Kind is JoinKindInner (the default), JoinKindLeft,
// JoinKindAnti or JoinKindOuter; any other kind is refused with
// PULSE_JOIN_KIND_NOT_IMPLEMENTED.
//
// Cardinality: at most one JoinSpec per Request
// (PULSE_JOIN_TOO_MANY).
type JoinSpec struct {
	// Right is the cohort path for the right side. Single-file `.pulse`,
	// shard archive, or `archive#shard.pulse` anchor — same dispatch
	// rules as the primary cohort path.
	Right string `json:"right"`

	// Kind selects the join semantic (the JoinKind* constants): "inner"
	// (empty == "inner"), "left", "anti" or "outer". Any other kind is
	// refused.
	Kind string `json:"kind,omitempty"`

	// On lists the equi-join key pairs. At least one entry is required.
	// Multiple entries are AND-ed (composite-key join). Field types
	// must match between left and right; mismatches surface
	// PULSE_JOIN_TYPE_MISMATCH.
	On []OnPair `json:"on"`

	// As is an optional prefix prepended to every right-side field's
	// name in the joined schema. Lets callers disambiguate columns
	// when both sides carry the same field name. Empty == no prefix.
	// An anti join carries no right field, so As has no effect there.
	As string `json:"as,omitempty"`
}

// OnPair describes one equi-join key relationship: left.LeftField
// equals right.RightField.
type OnPair struct {
	LeftField  string `json:"left_field"`
	RightField string `json:"right_field"`
}
