// Package didyoumean picks the registered operator type an unknown
// type most plausibly meant, for the "unknown <family> type" refusals.
//
// Predict (internal/descriptor) and the engine (internal/service,
// internal/processing) both call it with the same candidate list — the
// types the instance registers for the slot's family, extensions
// included and feature-profile-hidden names excluded — so the two sides
// suggest the same name. The match is deterministic and conservative:
// it suggests only on a confident match and otherwise nothing.
package didyoumean

import (
	"slices"
	"strings"

	"github.com/frankbardon/pulse/internal/strictjson"
)

// Operator families: the keys an operator registry's Registered /
// Candidates methods take — predict's view (internal/descriptor) and
// the engine's (processing.ExtensionRegistry) alike.
const (
	FamilyAggregation = "aggregation"
	FamilyGroup       = "group"
	FamilyFilter      = "filter"
	FamilyAttribute   = "attribute"
	FamilyFeature     = "feature"
	FamilyWindow      = "window"
	// FamilyRowTest and FamilyPostTest (the tests / post_tests slots)
	// both register, and answer as candidates, every test type.
	FamilyRowTest    = "row_test"
	FamilyPostTest   = "post_test"
	FamilyRegression = "regression"
	FamilyMatrix     = "matrix"
	FamilyOverlay    = "overlay"
)

// aliases maps a well-known synonym spelling of an operator type (upper
// case) to the registered type it means. An alias suggests only when
// its target is among the candidates, so a hidden or other-family
// target is never named. Keep it short: each entry is a spelling an
// agent was seen to guess or a standard statistical synonym that no
// prefix or edit-distance rule reaches (AGG_MEAN is two edits from
// AGG_MEDIAN, so the alias must win first).
var aliases = map[string]string{
	"AGG_AVG":                 "AGG_AVERAGE",
	"AGG_COUNT_DISTINCT":      "AGG_DISTINCT_COUNT",
	"AGG_MEAN":                "AGG_AVERAGE",
	"AGG_SD":                  "AGG_STDDEV",
	"AGG_STD":                 "AGG_STDDEV",
	"AGG_VAR":                 "AGG_VARIANCE",
	"GAUSSIAN":                "NORMAL", // synth distributions
	"POWER_LAW":               "PARETO",
	"MAT_CORR":                "MAT_CORRELATION",
	"MAT_COV":                 "MAT_COVARIANCE",
	"REG_LINEAR":              "REG_OLS",
	"REG_LOGISTIC":            "REG_GLM",
	"TEST_ANOVA":              "TEST_ANOVA_F",
	"TEST_CHI2":               "TEST_CHISQ",
	"TEST_CHI_SQUARE":         "TEST_CHISQ",
	"TEST_KOLMOGOROV_SMIRNOV": "TEST_KS",
	"TEST_TTEST":              "TEST_T",
	"WIN_CUMSUM":              "WIN_RUNNING_SUM",
	"WIN_MOVING_AVERAGE":      "WIN_MOVING_AVG",
	"WIN_ROLLING_MEAN":        "WIN_MOVING_AVG",
	"WIN_RUNNING_AVERAGE":     "WIN_RUNNING_AVG",
}

// maxDistance is the largest edit distance the last rule accepts; a
// match must also be under a third of the guess's length, so a short
// guess needs a closer match.
const maxDistance = 2

// Closest returns the candidate guess most plausibly meant, or "" when
// no candidate is a confident match. Comparison is case-insensitive and
// the result is the candidate's own spelling. The rules, first match
// wins (a guess that is itself a candidate suggests nothing):
//
//  1. a candidate equal to guess but for case;
//  2. for a guess in the alias table, its target when that is a
//     candidate, otherwise nothing (rules 3 and 4 are not tried);
//  3. the one candidate that extends guess, or that guess extends, at
//     an "_" boundary (TEST_PEARSON → TEST_PEARSON_R); two or more such
//     candidates suggest nothing, and rule 4 is not tried;
//  4. the one candidate nearest by edit distance, within maxDistance
//     and under a third of guess's length; a tie suggests nothing.
//
// The candidates' order does not matter.
func Closest(guess string, candidates []string) string {
	g := strings.ToUpper(strings.TrimSpace(guess))
	if g == "" || slices.Contains(candidates, guess) {
		// A guess spelled exactly as a candidate is refused for another
		// reason than its spelling: nothing to suggest.
		return ""
	}
	upper := make([]string, len(candidates))
	for i, c := range candidates {
		upper[i] = strings.ToUpper(c)
	}
	unique := func(match func(c string) bool) string {
		found := ""
		for i, c := range upper {
			if !match(c) {
				continue
			}
			if found != "" && !strings.EqualFold(found, candidates[i]) {
				return ""
			}
			found = candidates[i]
		}
		return found
	}
	if s := unique(func(c string) bool { return c == g }); s != "" {
		return s
	}
	if to, ok := aliases[g]; ok {
		// The guess's meaning is known: its target or nothing, never a
		// look-alike of a target the instance does not offer.
		return unique(func(c string) bool { return c == to })
	}
	prefixed := func(c string) bool {
		return strings.HasPrefix(c, g+"_") || strings.HasPrefix(g, c+"_")
	}
	if slices.ContainsFunc(upper, prefixed) {
		// One such candidate is the match; several are ambiguous, and
		// an ambiguous prefix never falls through to edit distance.
		return unique(prefixed)
	}
	best, bestDist, tie := "", maxDistance+1, false
	for i, c := range upper {
		d := strictjson.Levenshtein(g, c)
		switch {
		case d < bestDist:
			best, bestDist, tie = candidates[i], d, false
		case d == bestDist && !strings.EqualFold(best, candidates[i]):
			tie = true
		}
	}
	if best == "" || tie || 3*bestDist >= len(g) {
		return ""
	}
	return best
}

// Annotate folds the suggestion for guess into an unknown-type refusal:
// when Closest names a candidate, msg gains " (did you mean X?)" and
// details (allocated when nil) gains "did_you_mean": X. With no
// suggestion both come back unchanged.
func Annotate(msg string, details map[string]any, guess string, candidates []string) (string, map[string]any) {
	s := Closest(guess, candidates)
	if s == "" {
		return msg, details
	}
	if details == nil {
		details = map[string]any{}
	}
	details["did_you_mean"] = s
	return msg + " (did you mean " + s + "?)", details
}

// Names is the sorted, de-duplicated candidate list of one operator
// family: the built-in names plus every extension name, less each name
// hidden reports (nil hides nothing) and the empty name.
func Names[T ~string](builtins []T, hidden func(string) bool, extensions ...[]string) []string {
	out := make([]string, 0, len(builtins))
	add := func(n string) {
		if n != "" && (hidden == nil || !hidden(n)) {
			out = append(out, n)
		}
	}
	for _, b := range builtins {
		add(string(b))
	}
	for _, ext := range extensions {
		for _, n := range ext {
			add(n)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
