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
// JoinKindOf): inner, left, anti and outer. Anything else is unknown,
// refused with PULSE_JOIN_KIND_NOT_IMPLEMENTED.
func JoinKindImplemented(kind string) bool {
	switch kind {
	case types.JoinKindInner, types.JoinKindLeft, types.JoinKindAnti, types.JoinKindOuter:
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
const JoinKindNotImplementedMessage = "join kind is not implemented; the implemented kinds are inner, left, anti and outer (an empty kind is inner)"

// JoinOuterBufferedReason is the streamable reason of an outer join:
// predict's StreamableReasons entry for the verdict the processor's
// streaming gate reaches through JoinBufferedReason.
const JoinOuterBufferedReason = "an outer join emits the right rows no left row matched after the left side is exhausted, so it runs via the buffered path"

// JoinBufferedReason is the ONE rule for a join kind that keeps the
// processor off its streaming arm: JoinOuterBufferedReason for an
// outer join, "" for every other kind (and a nil spec). The processor's
// streaming gate (processing.canStream, which the join host hands the
// spec of its Joins-stripped request) and predict's computeStreamable
// and memory-arm decision all read it, so the verdict and the reason
// agree on both sides.
func JoinBufferedReason(spec *types.JoinSpec) string {
	if spec != nil && JoinKindOf(spec) == types.JoinKindOuter {
		return JoinOuterBufferedReason
	}
	return ""
}
