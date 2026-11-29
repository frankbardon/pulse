// Package didyoumeantest normalises the "did you mean" suggestion out
// of a refusal for the hidden-operator parity suites.
//
// Those suites pin that a type the feature profile hides is refused
// exactly as a never-registered one, by substituting one name for the
// other in the serialized outcome. The suggestion an unknown-type
// refusal carries (internal/didyoumean) is chosen from the spelling,
// so two different unknown names may suggest different types (or one
// none) while being refused alike; Strip removes it from both sides
// before they compare. The candidate list never holds a hidden name,
// so the suggestion itself cannot reveal one (TestClosest_HiddenNeverSuggested).
package didyoumeantest

import "regexp"

var (
	suffix = regexp.MustCompile(` \(did you mean [^()?]+\?\)`)
	// The details key as JSON, plain or escaped inside a JSON string,
	// with the comma that joins it to a neighbour.
	keyed = []*regexp.Regexp{
		regexp.MustCompile(`"did_you_mean":"[^"]*",`),
		regexp.MustCompile(`,"did_you_mean":"[^"]*"`),
		regexp.MustCompile(`"did_you_mean":"[^"]*"`),
		regexp.MustCompile(`\\"did_you_mean\\":\\"[^\\]*\\",`),
		regexp.MustCompile(`,\\"did_you_mean\\":\\"[^\\]*\\"`),
		regexp.MustCompile(`did_you_mean:[A-Za-z0-9_]+ ?`),
	}
)

// Strip returns s without any " (did you mean X?)" message suffix or
// did_you_mean details entry.
func Strip(s string) string {
	s = suffix.ReplaceAllString(s, "")
	for _, re := range keyed {
		s = re.ReplaceAllString(s, "")
	}
	return s
}
