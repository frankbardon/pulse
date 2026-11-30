package processing

import (
	"strconv"
	"strings"

	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	encx "github.com/frankbardon/pulse/internal/encoding"
	"github.com/frankbardon/pulse/types"
)

// JoinedSchema synthesises the schema produced by a single hash join
// attached to a Request, shaped by spec's kind: inner keeps the left
// fields unchanged and appends the right fields prefixed with spec.As
// (when set); left does the same with every right field Nullable; anti
// is the left fields alone. The returned schema has no on-wire byte
// layout — like ChainOutputSchema, it exists to satisfy downstream
// operator lookups against an in-memory SliceIterator.
//
// Returns PULSE_JOIN_FIELD_COLLISION when a non-prefixed right
// field shares a name with a left field (never for anti). Callers can
// set spec.As to disambiguate. The rule itself lives in
// internal/encoding.JoinedSchema, which predict calls too.
func JoinedSchema(left, right *encoding.Schema, spec *types.JoinSpec) (*encoding.Schema, error) {
	return encx.JoinedSchema(left, right, spec)
}

// noMatch is the one-entry match list of a left row emitted unmatched
// (a left join's null-filled row, an anti join's row): Record reads a
// nil right record as "no right side".
var noMatch = []*Record{nil}

// HashJoinIterator wraps a left-side iterator and yields joined
// records on each Next() call. The right side is materialised into a
// hashmap keyed by the composite (LeftField → string) tuple. The kind
// (SQL semantics) decides what a left row emits:
//
//   - inner: one record per match; an unmatched or null-key left row is
//     dropped;
//   - left: one record per match, else the left row once with every
//     right field null (a null key never matches);
//   - anti: the left row once when it has no match (a null key never
//     matches), else nothing.
//
// Memory: O(right_rows × per_record_state). The orchestrator picks
// the smaller side as the build side; in v1 this is always the
// caller-provided "right" path. A future iteration adds a
// CountRecords pre-pass to swap sides automatically.
type HashJoinIterator struct {
	left      RecordIterator
	joined    *encoding.Schema
	spec      *types.JoinSpec
	kind      string
	rightHash map[string][]*Record
	matches   []*Record

	// leftSchema / rightSchema are the schemas joined was derived from;
	// a side record built over one of them copies into the joined
	// record by position.
	leftSchema  *encoding.Schema
	rightSchema *encoding.Schema
	// rightNames are the joined schema's right field names (empty for
	// anti): the fields an unmatched left-join row marks null.
	rightNames []string
	cursor     int
	leftRec    *Record
	// maxMatches is the most right rows one join key holds.
	maxMatches int
	// err is the probe-side refusal that ended the stream (a corrupt
	// categorical key code); Next returns false once it is set.
	err error
}

// Err reports the refusal that ended the probe stream early, nil after
// a clean exhaustion. Callers check it once Next returns false.
func (h *HashJoinIterator) Err() error { return h.err }

// MaxMatches is the most joined rows one left row can emit, so the
// joined stream is at most left x MaxMatches rows: the most right
// (build) rows one join key holds for inner, at least 1 for left (an
// unmatched row still emits once) and 1 for anti (a row emits at most
// once). Known once the hash is built, before any left row is probed
// (the build-side memory backstop reads it).
func (h *HashJoinIterator) MaxMatches() int {
	switch h.kind {
	case types.JoinKindAnti:
		return 1
	case types.JoinKindLeft:
		return max(h.maxMatches, 1)
	}
	return h.maxMatches
}

// NewHashJoinIterator builds the right-side hash table eagerly from
// the supplied right-iterator, then returns an iterator that walks
// the left side. Each left row's composite key is looked up; matched
// pairs are emitted via Next() in (left, right[0]), (left, right[1])
// order, and an unmatched row as its kind decides.
func NewHashJoinIterator(left RecordIterator, right []*Record, leftSchema, rightSchema *encoding.Schema, spec *types.JoinSpec) (*HashJoinIterator, *encoding.Schema, error) {
	if spec == nil {
		return nil, nil, errors.NewCodedError(errors.PROCESSING_CONFIG, "join iterator requires a JoinSpec")
	}
	// Kind and OnPairs: the one join-key rule predict and the
	// validators call too (internal/encoding.JoinKeysRefusals).
	if err := encx.JoinKeysRefusal(leftSchema, rightSchema, spec); err != nil {
		return nil, nil, err
	}

	joinedSchema, err := JoinedSchema(leftSchema, rightSchema, spec)
	if err != nil {
		return nil, nil, err
	}

	// Build the right-side hash. Composite key is the pipe-joined
	// stringified per-OnPair value. A right row null on any key field
	// never matches, so it is left out of the hash.
	rightHash := make(map[string][]*Record, len(right))
	maxMatches := 0
	for _, r := range right {
		key, ok, err := joinKeyOf(r, rightSchema, spec, true)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			continue
		}
		rightHash[key] = append(rightHash[key], r)
		maxMatches = max(maxMatches, len(rightHash[key]))
	}

	kind := encx.JoinKindOf(spec)
	var rightNames []string
	if encx.JoinKindKeepsRight(kind) {
		for _, f := range joinedSchema.Fields[len(leftSchema.Fields):] {
			rightNames = append(rightNames, f.Name)
		}
	}
	return &HashJoinIterator{
		maxMatches:  maxMatches,
		left:        left,
		joined:      joinedSchema,
		leftSchema:  leftSchema,
		rightSchema: rightSchema,
		rightNames:  rightNames,
		spec:        spec,
		kind:        kind,
		rightHash:   rightHash,
	}, joinedSchema, nil
}

// Next advances to the next joined record. Returns false when the
// left side is exhausted and the per-left-row match buffer is empty.
func (h *HashJoinIterator) Next() bool {
	for {
		if h.cursor < len(h.matches) {
			h.cursor++
			return true
		}
		if h.err != nil || !h.left.Next() {
			return false
		}
		h.leftRec = h.left.Record()
		key, ok, err := joinKeyOf(h.leftRec, h.leftRec.schema, h.spec, false)
		if err != nil {
			h.err = err
			return false
		}
		// A null key (ok false) never matches, not even a null.
		var matches []*Record
		if ok {
			matches = h.rightHash[key]
		}
		switch h.kind {
		case types.JoinKindAnti:
			if len(matches) > 0 {
				continue
			}
			matches = noMatch
		case types.JoinKindLeft:
			if len(matches) == 0 {
				matches = noMatch
			}
		default:
			// inner. (Outer, once implemented, emits like left here and
			// flags each matched right row for its unmatched tail.)
			if len(matches) == 0 {
				continue
			}
		}
		h.matches = matches
		h.cursor = 0
	}
}

// Record returns the current joined record. Combines the left
// iterator's current record with the matched right record indexed by
// cursor-1 (Next() already advanced past it). A nil right record is a
// left row emitted unmatched: a left join marks every right field null
// (the null bitmap's signal, never a zero value); an anti join has no
// right field.
func (h *HashJoinIterator) Record() *Record {
	rightRec := h.matches[h.cursor-1]
	out := newPositionalRecord(h.joined)
	// JoinedSchema lays the left fields down first, then the (renamed)
	// right fields, so a side record built over the schema the join was
	// bound with copies by position; anything else — and every
	// off-schema overflow entry — resolves by name.
	h.leftRec.copyStateInto(out, joinIdentity, 0, h.leftRec.schema == h.leftSchema)
	if rightRec == nil {
		for _, name := range h.rightNames {
			out.markNull(name)
		}
		return out
	}
	h.copyRight(rightRec, out)
	return out
}

func joinIdentity(name string) string { return name }

// copyRight copies a matched right record into the joined record under
// the right-side rename.
func (h *HashJoinIterator) copyRight(rightRec, out *Record) {
	rename := func(name string) string { return joinRenameRight(h.spec, name) }
	rightRec.copyStateInto(out, rename, len(h.leftSchema.Fields), rightRec.schema == h.rightSchema)
}

// Reset rewinds the left iterator and clears per-row state. Right-
// hash retention is intentional: build-once + scan-many.
func (h *HashJoinIterator) Reset() {
	h.left.Reset()
	h.matches = nil
	h.cursor = 0
	h.leftRec = nil
}

// joinKeyOf produces the composite hash key for one record. Returns
// ok=false when any key field is null — such a row never matches (inner
// drops it; left and anti emit it unmatched).
// The build flag is informational; semantics are identical for both
// sides. Categorical fields resolve to dict strings; decimal128
// fields stringify their EXACT 128-bit mantissa bytes; a u64 at or
// above 2^53 stringifies its EXACT stored word (FormatUint of
// Record.Uint64Value, #458); other numeric fields — and a u64 below
// 2^53, whose float echo is exact — stringify via canonical float
// formatting.
//
// u64 switches to FormatUint only at 2^53 so every join keyed on
// smaller values keeps its byte-identical key text (FormatFloat 'g'
// writes 1e+15 where FormatUint writes 1000000000000000, and a u32 /
// date partner key keeps the float form). No partner type can reach
// 2^53 except u64 itself — an f32 / f64 partner is refused by the
// join-key rule (internal/encoding.JoinKeyU64FloatRejection) — so the
// exact text only ever meets exact text.
//
// decimal128 gets the exact-bytes treatment for the same reason
// KeyFieldOnWireBytes gives it one (internal/processing/index_key.go): the
// value in Record.values is only the Float64(scale) echo, so two
// decimals whose difference falls below float64's mantissa spacing
// would share a key and join as equal. Nothing is lost by
// special-casing it — internal/encoding.JoinKeyTypesCompatible admits
// decimal128 only against decimal128, so a decimal
// key is never normalised against another family's float formatting.
//
// Set columns never reach here: the join-key rule
// (internal/encoding.JoinKeysRefusals) rejects them at
// NewHashJoinIterator. See internal/encoding.JoinKeySetRejection.
func joinKeyOf(rec *Record, schema *encoding.Schema, spec *types.JoinSpec, build bool) (string, bool, error) {
	var parts []string
	for _, pair := range spec.On {
		field := pair.LeftField
		if build {
			field = pair.RightField
		}
		f := schema.Field(field)
		if f == nil {
			return "", false, nil
		}
		if rec.nullMarked(field) {
			return "", false, nil
		}
		if f.Type.IsCategorical() && f.Dictionary != nil {
			v, ok := rec.rawValue(field)
			if !ok {
				return "", false, nil
			}
			// A code outside the dictionary is corrupt record data:
			// refused, never keyed as "" (U51 E5-S8).
			if err := encx.CategoricalIndexFault(f, v); err != nil {
				return "", false, err
			}
			parts = append(parts, f.Dictionary.Resolve(uint32(v)))
			continue
		}
		if f.Type == encoding.FieldTypeDecimal128 {
			wv, ok := rec.WideValue(field)
			if !ok {
				return "", false, nil
			}
			d, ok := wv.(encoding.Decimal128)
			if !ok {
				return "", false, nil
			}
			enc := encoding.EncodeDecimal128(d)
			parts = append(parts, string(enc[:]))
			continue
		}
		if f.Type == encoding.FieldTypeU64 {
			u, ok := rec.Uint64Value(field)
			if !ok {
				return "", false, nil
			}
			if u >= joinExactU64Floor {
				parts = append(parts, strconv.FormatUint(u, 10))
				continue
			}
		}
		v, ok := rec.rawValue(field)
		if !ok {
			return "", false, nil
		}
		parts = append(parts, strconv.FormatFloat(v, 'g', -1, 64))
	}
	return strings.Join(parts, "|"), true, nil
}

// joinExactU64Floor is 2^53: the first u64 whose float64 echo can be
// shared with a neighbour, so the first one joinKeyOf keys exactly.
const joinExactU64Floor = uint64(1) << 53

func joinRenameRight(spec *types.JoinSpec, name string) string {
	if spec.As == "" {
		return name
	}
	return spec.As + name
}
