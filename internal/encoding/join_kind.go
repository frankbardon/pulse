package encoding

import "github.com/frankbardon/pulse/types"

// JoinKindOf is spec's kind with the empty kind read as
// types.JoinKindInner. A nil spec is inner. Unknown kinds come back
// verbatim; JoinKeysRefusals refuses them.
func JoinKindOf(spec *types.JoinSpec) string {
	if spec == nil || spec.Kind == "" {
		return types.JoinKindInner
	}
	return spec.Kind
}

// JoinKindImplemented reports whether a join runs kind (normalised by
// JoinKindOf): inner, left and anti. Outer is a known kind that is not
// implemented yet; anything else is unknown. Both are refused with
// PULSE_JOIN_KIND_NOT_IMPLEMENTED.
func JoinKindImplemented(kind string) bool {
	switch kind {
	case types.JoinKindInner, types.JoinKindLeft, types.JoinKindAnti:
		return true
	}
	return false
}

// JoinKindKeepsRight reports whether kind's joined schema carries the
// right side's fields. Only anti does not: it emits left rows alone.
func JoinKindKeepsRight(kind string) bool {
	return kind != types.JoinKindAnti
}

// JoinKindNotImplementedMessage is the message of the
// PULSE_JOIN_KIND_NOT_IMPLEMENTED refusal, one for every side.
const JoinKindNotImplementedMessage = "join kind is not implemented; the implemented kinds are inner, left and anti (an empty kind is inner)"
