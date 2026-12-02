package descriptor

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/frankbardon/pulse/descriptor"
	"github.com/frankbardon/pulse/internal/examples"
)

// hasProblem reports whether any problem contains every fragment.
func hasProblem(problems []string, fragments ...string) bool {
	for _, p := range problems {
		all := true
		for _, f := range fragments {
			all = all && strings.Contains(p, f)
		}
		if all {
			return true
		}
	}
	return false
}

// TestGuidanceExemptions_Apply falsifies every ledger rule: an
// unexempted gap remains; an entry with no justification, an owner other
// than ownerPermanent (empty, or a former roadmap unit ID), a duplicate
// key or a covered gap is a problem.
func TestGuidanceExemptions_Apply(t *testing.T) {
	t.Parallel()

	ok := guidanceExemption{Key: "A", Why: "justified", Owner: ownerPermanent}
	cases := []struct {
		name      string
		gaps      []string
		ledger    []guidanceExemption
		remaining []string
		problem   []string // fragments of the one expected problem; nil = none
	}{
		{"exempted gap", []string{"A"}, []guidanceExemption{ok}, nil, nil},
		{"unexempted gap", []string{"A", "B"}, []guidanceExemption{ok}, []string{"B"}, nil},
		{"no justification", []string{"A"}, []guidanceExemption{{Key: "A", Why: " ", Owner: ownerPermanent}}, nil, []string{"A", "no justification"}},
		{"no owner", []string{"A"}, []guidanceExemption{{Key: "A", Why: "w", Owner: ""}}, nil, []string{"A", `owner ""`, "not " + ownerPermanent}},
		{"unit owner", []string{"A"}, []guidanceExemption{{Key: "A", Why: "w", Owner: "U50"}}, nil, []string{"A", `owner "U50"`, "not " + ownerPermanent}},
		{"padded permanent", []string{"A"}, []guidanceExemption{{Key: "A", Why: "w", Owner: " " + ownerPermanent + " "}}, nil, nil},
		{"stale: gap covered", nil, []guidanceExemption{ok}, nil, []string{"A", "stale", "covered"}},
		{"duplicate key", []string{"A"}, []guidanceExemption{ok, ok}, nil, []string{"A", "listed twice"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rem, probs := applyExemptions("fixture", tc.gaps, tc.ledger)
			if !slices.Equal(rem, tc.remaining) {
				t.Errorf("remaining = %v, want %v", rem, tc.remaining)
			}
			switch {
			case tc.problem == nil && len(probs) != 0:
				t.Errorf("want no problems, got %v", probs)
			case tc.problem != nil && (len(probs) != 1 || !hasProblem(probs, tc.problem...)):
				t.Errorf("want one problem naming %v, got %v", tc.problem, probs)
			}
		})
	}
}

// TestGuidanceExemptions_GatesBite: each binding coverage gate, run
// against the REAL ledger, fails on a gap that is neither covered nor
// exempted, and flags the ledger entry of a gap that has been closed.
func TestGuidanceExemptions_GatesBite(t *testing.T) {
	t.Parallel()

	wantRemaining := func(t *testing.T, table string, gaps []string, ledger []guidanceExemption, gap string) {
		t.Helper()
		rem, _ := applyExemptions(table, gaps, ledger)
		if !slices.Contains(rem, gap) {
			t.Errorf("%s gate let unexempted gap %s through (remaining %v)", table, gap, rem)
		}
	}

	t.Run("purpose", func(t *testing.T) {
		reg := maps.Clone(builtinPurposes)
		delete(reg, "AGG_AVERAGE")
		wantRemaining(t, "purpose", purposeCoverageGaps(reg), purposeExemptions, "AGG_AVERAGE")
	})
	t.Run("interpretation", func(t *testing.T) {
		reg := maps.Clone(builtinInterpretations)
		reg["TEST_T"] = slices.DeleteFunc(slices.Clone(reg["TEST_T"]), func(in descriptor.Interpretation) bool {
			return in.Field == "p_value"
		})
		wantRemaining(t, "interpretation", interpretationCoverageGaps(reg), interpretationExemptions, "TEST_T:p_value")
	})
	t.Run("interpretation value path", func(t *testing.T) {
		// An unread needs-reading result is a gap the real ledger does
		// not excuse.
		reg := maps.Clone(builtinInterpretations)
		delete(reg, "AGG_SKEWNESS")
		wantRemaining(t, "interpretation", interpretationCoverageGaps(reg), interpretationExemptions, "AGG_SKEWNESS:value")

		// Reading the result closes the gap, so an entry for it goes stale.
		ledger := append(slices.Clone(interpretationExemptions),
			guidanceExemption{Key: "AGG_SKEWNESS:value", Why: "w", Owner: ownerPermanent})
		if _, probs := applyExemptions("interpretation", interpretationCoverageGaps(builtinInterpretations), ledger); !hasProblem(probs, "AGG_SKEWNESS:value", "stale") {
			t.Errorf("closed AGG_SKEWNESS value gap: want a stale entry, got %v", probs)
		}
	})
	t.Run("intent declarers", func(t *testing.T) {
		reg := map[string]descriptor.Purpose{"X": {Intents: []string{IntentDescribe}}}
		thin, _ := intentCoverageGaps(reg, nil)
		wantRemaining(t, "intent-declarers", thin, intentDeclarerExemptions, IntentDescribe)
	})
	t.Run("intent example", func(t *testing.T) {
		ledger := slices.DeleteFunc(slices.Clone(intentExampleExemptions), func(e guidanceExemption) bool {
			return e.Key == IntentSimulate
		})
		_, untagged := intentCoverageGaps(builtinPurposes, nil)
		wantRemaining(t, "intent-example", untagged, ledger, IntentSimulate)

		// Tagging an example closes the gap, so its entry goes stale.
		_, untagged = intentCoverageGaps(builtinPurposes, map[string][]string{"ex": {IntentSimulate}})
		if _, probs := applyExemptions("intent-example", untagged, intentExampleExemptions); !hasProblem(probs, IntentSimulate, "stale") {
			t.Errorf("closed simulate example gap: want a stale entry, got %v", probs)
		}
	})
	t.Run("glossary orphan", func(t *testing.T) {
		wantRemaining(t, "glossary-orphan", glossaryOrphans(nil), glossaryOrphanExemptions, "p-value")
	})
}

// TestGuidanceExemptions_Ledger: the lookup intent's exemptions,
// simulate's example exemption and the optimize block's two glossary
// terms (read off a capability, never an operator's Purpose) are
// permanent and justified, and nothing else is — a new permanent
// exemption is a deliberate edit of this test.
func TestGuidanceExemptions_Ledger(t *testing.T) {
	t.Parallel()

	tables := exemptionTables()
	permanent := map[string]bool{}
	for table, ledger := range tables {
		for _, e := range ledger {
			if e.Owner == ownerPermanent {
				permanent[table+"/"+e.Key] = true
				if strings.TrimSpace(e.Why) == "" {
					t.Errorf("%s permanent exemption %s has no justification", table, e.Key)
				}
			}
		}
	}
	want := map[string]bool{
		"intent-declarers/" + IntentLookup: true, "intent-example/" + IntentLookup: true, "intent-example/" + IntentSimulate: true,
		"glossary-orphan/marginal-return": true, "glossary-orphan/shadow-price": true,
	}
	if !maps.Equal(permanent, want) {
		t.Errorf("permanent exemptions = %v, want exactly %v", slices.Sorted(maps.Keys(permanent)), slices.Sorted(maps.Keys(want)))
	}
}

// TestExampleIntentExemptions_StaleWhenTagged: a directory whose
// examples are all tagged has no gap, so its ledger entry is stale.
func TestExampleIntentExemptions_StaleWhenTagged(t *testing.T) {
	t.Parallel()

	fx := []examples.ExampleSummary{{Name: "t1", Category: "tests"}}
	gaps := untaggedExampleCategories(fx, map[string][]string{"t1": {IntentDescribe}})
	ledger := []guidanceExemption{{Key: "tests", Owner: ownerPermanent, Why: "fixture entry for a directory that is now fully tagged"}}
	_, probs := applyExemptions("example-intent", gaps, ledger)
	if !hasProblem(probs, "tests", "stale") {
		t.Errorf("tagged tests directory: want a stale entry, got %v", probs)
	}
}

// TestGuidanceExemptions_TablesComplete: every ledger table declared in
// guidance_exemptions_test.go is listed in exemptionTables, so the
// ledger-wide assertion (the permanent set) sees all of them.
func TestGuidanceExemptions_TablesComplete(t *testing.T) {
	t.Parallel()

	src, err := os.ReadFile("guidance_exemptions_test.go")
	if err != nil {
		t.Fatal(err)
	}
	declared, listed := ledgerTableNames(string(src))
	if len(declared) == 0 {
		t.Fatal("found no ledger table declarations; the scan pattern is stale")
	}
	if !slices.Equal(declared, listed) {
		t.Errorf("declared ledger tables %v, exemptionTables() lists %v", declared, listed)
	}
	if len(exemptionTables()) != len(listed) {
		t.Errorf("exemptionTables() has %d tables, its body names %v", len(exemptionTables()), listed)
	}
}

var (
	ledgerDeclRe = regexp.MustCompile(`(?m)^var (\w+Exemptions) = \[\]guidanceExemption\{`)
	ledgerUseRe  = regexp.MustCompile(`:\s+(\w+Exemptions),`)
)

// ledgerTableNames returns the sorted ledger variables src declares and
// the sorted ones the exemptionTables body names.
func ledgerTableNames(src string) (declared, listed []string) {
	for _, m := range ledgerDeclRe.FindAllStringSubmatch(src, -1) {
		declared = append(declared, m[1])
	}
	if _, body, ok := strings.Cut(src, "func exemptionTables()"); ok {
		body, _, _ = strings.Cut(body, "\n}\n")
		for _, m := range ledgerUseRe.FindAllStringSubmatch(body, -1) {
			listed = append(listed, m[1])
		}
	}
	slices.Sort(declared)
	slices.Sort(listed)
	return declared, listed
}
