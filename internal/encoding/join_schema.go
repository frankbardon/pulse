package encoding

import (
	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/types"
)

// JoinedSchema synthesises the schema a single hash join produces. The
// kind (JoinKindOf(spec)) decides the shape:
//
//   - inner (and any kind JoinKeysRefusals refuses, so validation can
//     continue past the refusal): left fields unchanged, then every
//     right field renamed with the spec's `as` prefix (when non-empty);
//   - left: the same fields, every right field Nullable — an unmatched
//     left row reads its right fields as null, so every null-aware
//     consumer (predict's null advisories, the nullable fast paths) must
//     see them nullable;
//   - outer: the same fields, every left AND every right field
//     Nullable — an unmatched right row reads its left fields as null
//     the way an unmatched left row reads its right fields;
//   - anti: the left fields alone. `as` and the collision rule do not
//     apply, since no right field reaches the output.
//
// A right field whose final name collides with an earlier field is
// PULSE_JOIN_FIELD_COLLISION with {field, as} details.
//
// It is the ONE join-schema rule: the runtime (processing.JoinedSchema,
// which the hash-join iterator builds its records over) and predict
// (internal/descriptor, which may not import the engine) both call it,
// so zone resolution, smart defaults, field validation and the
// nullability advisories see the same field set, field types and
// nullability on both sides. The result has no on-wire byte layout; it
// exists for field lookups over in-memory joined records.
func JoinedSchema(left, right *encoding.Schema, spec *types.JoinSpec) (*encoding.Schema, error) {
	if left == nil || right == nil {
		return nil, errors.NewCodedError(errors.PROCESSING_CONFIG,
			"joined schema requires non-nil left and right schemas")
	}
	kind := JoinKindOf(spec)
	as := ""
	if spec != nil {
		as = spec.As
	}
	fields := make([]encoding.Field, 0, len(left.Fields)+len(right.Fields))
	seen := make(map[string]struct{}, len(left.Fields)+len(right.Fields))
	for _, f := range left.Fields {
		// Copied by value; every Field keeps its original Dictionary
		// pointer, so categorical lookups still resolve.
		seen[f.Name] = struct{}{}
		// An outer join fills an unmatched right row's left side with
		// null.
		if kind == types.JoinKindOuter {
			f.Nullable = true
		}
		fields = append(fields, f)
	}
	vectors := CloneVectors(left.Vectors)
	if JoinKindKeepsRight(kind) {
		for _, f := range right.Fields {
			name := f.Name
			if as != "" {
				name = as + f.Name
			}
			if _, dup := seen[name]; dup {
				return nil, errors.NewCodedErrorWithDetails(errors.PULSE_JOIN_FIELD_COLLISION,
					"joined schema field name collides between left and right",
					map[string]any{"field": name, "as": as})
			}
			seen[name] = struct{}{}
			copied := f
			copied.Name = name
			// The kind's nullability: a left or outer join fills an
			// unmatched left row's right side with null.
			if kind == types.JoinKindLeft || kind == types.JoinKindOuter {
				copied.Nullable = true
			}
			fields = append(fields, copied)
		}
		// Vector metadata follows its field: left indices are
		// unchanged, right ones shift past the left fields.
		for _, v := range CloneVectors(right.Vectors) {
			v.FieldIndex += len(left.Fields)
			vectors = append(vectors, v)
		}
	}
	// The cohort default zone field is the LEFT cohort's: its fields keep
	// their names, so the default still names a joined field. The right
	// cohort's default is never inherited (a right field renamed by
	// `as` would be a second, competing default).
	return &encoding.Schema{Fields: fields, Vectors: vectors, ZoneField: left.ZoneField}, nil
}
