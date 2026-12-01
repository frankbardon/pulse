package descriptor

import (
	"sort"
	"strconv"
	"strings"
)

// ---- the guidance coverage exemption ledger --------------------------
//
// The coverage half of every guided-analysis gate is BINDING: a built-in
// without its Purpose, an inferential output without its Interpretation,
// an intent without three declaring operators or a tagged example, and a
// glossary term no Purpose links all fail — unless the gap is listed
// here. This file is the ONE place those exemptions live; a backfill
// closes a gap by declaring the guidance AND deleting its entry here (an
// entry whose gap is closed is stale and fails, so the two land together).
//
// Every entry carries a mandatory Why and an Owner, and the Owner is
// always ownerPermanent: an exemption marks a gap closed by design, never
// one waiting on later work (the `lookup` intent, which routes to tooling,
// never an operator; the glossary terms read off a capability no Purpose
// describes). A gap that is merely not done yet is not exempted — the
// change that opens it declares its guidance in the same PR.

// ownerPermanent is the one valid Owner: the gap stays by design.
const ownerPermanent = "permanent"

// guidanceExemption exempts one coverage gap, keyed per table.
type guidanceExemption struct {
	Key, Why, Owner string
}

// purposeExemptions — built-ins without a Purpose (TestSkillsCoverAllPurposes).
// Key: the operator name / TEST_* family / REG_* / OVERLAY_* kind / synth
// distribution kind, exactly as PurposeSurfaces lists it.
// Empty since the U09 backfill: every built-in declares its Purpose.
var purposeExemptions = []guidanceExemption{}

// interpretationExemptions — expected Interpretation outputs not yet
// declared (TestInterpretationCoversOutputs). Key: "<operator>:<field>",
// e.g. "TEST_T:p_value". Empty since the U09 backfill: every
// inferential output and every needs-reading descriptive operator's
// primary result (interpretation_reading.go) is read.
var interpretationExemptions = []guidanceExemption{}

// intentDeclarerExemptions — intents fewer than three built-in Purposes
// declare (TestPurposeQuestionsResolve). Key: the intent ID.
var intentDeclarerExemptions = []guidanceExemption{
	{Key: IntentLookup, Owner: ownerPermanent, Why: "Non-analytic intent that routes to the point-lookup tooling (pulse_lookup), never to an operator."},
}

// intentExampleExemptions — intents no example's _meta.intents tags
// (TestPurposeQuestionsResolve). Key: the intent ID.
var intentExampleExemptions = []guidanceExemption{
	{Key: IntentLookup, Owner: ownerPermanent, Why: "Non-analytic intent served by pulse_lookup; the example library holds request payloads, and a lookup is not one."},
	{Key: IntentSimulate, Owner: ownerPermanent, Why: "Synth specs are a separate surface (pulse synth); the raw internal/examples/synth/*.synth.json specs sit outside the embedded library and carry no _meta, so no library example can carry simulate."},
}

// exampleIntentExemptions — example directories holding at least one
// example with no _meta.intents (TestExamples_EveryExampleHasIntent).
// Key: the example category directory. Delete a directory's entry in the
// same change that tags its last untagged example.
var exampleIntentExemptions = []guidanceExemption{}

// glossaryOrphanExemptions — glossary terms no built-in Purpose links
// (TestGlossary_OrphanReport). Key: the term ID.
var glossaryOrphanExemptions = []guidanceExemption{
	{Key: "marginal-return", Owner: ownerPermanent, Why: "Read off the Compose optimize block's variables[].marginal (skills/compose-optimize.md); the block is a capability, not an operator, so no Purpose can link it."},
	{Key: "shadow-price", Owner: ownerPermanent, Why: "Read off the Compose optimize block's constraints[].multiplier (skills/compose-optimize.md); the block is a capability, not an operator, so no Purpose can link it."},
}

// exemptionTables is every ledger table above, keyed by its gate's
// table name. TestGuidanceExemptions_TablesComplete fails when a new
// `var ...Exemptions = []guidanceExemption` lands without a row here.
func exemptionTables() map[string][]guidanceExemption {
	return map[string][]guidanceExemption{
		"purpose":          purposeExemptions,
		"interpretation":   interpretationExemptions,
		"intent-declarers": intentDeclarerExemptions,
		"intent-example":   intentExampleExemptions,
		"example-intent":   exampleIntentExemptions,
		"glossary-orphan":  glossaryOrphanExemptions,
	}
}

// ---- applying a table ------------------------------------------------

// applyExemptions drops exempted gaps from gaps and reports every ledger
// problem: an entry with no Why, an Owner other than ownerPermanent, a key
// listed twice, and a STALE entry — one matching no current gap (the gap
// is covered; delete the entry with the change that closes it).
func applyExemptions(table string, gaps []string, ledger []guidanceExemption) (remaining, problems []string) {
	entry := func(e guidanceExemption) string { return table + " exemption " + e.Key }
	byKey := map[string]bool{}
	for _, e := range ledger {
		if byKey[e.Key] {
			problems = append(problems, entry(e)+" is listed twice")
		}
		byKey[e.Key] = true
		if strings.TrimSpace(e.Why) == "" {
			problems = append(problems, entry(e)+" has no justification")
		}
		if owner := strings.TrimSpace(e.Owner); owner != ownerPermanent {
			problems = append(problems, entry(e)+" owner "+strconv.Quote(owner)+" is not "+ownerPermanent+": only a gap closed by design is exempted; close any other gap in the change that opens it")
		}
	}
	open := map[string]bool{}
	for _, g := range gaps {
		open[g] = true
		if !byKey[g] {
			remaining = append(remaining, g)
		}
	}
	for _, e := range ledger {
		if !open[e.Key] {
			problems = append(problems, entry(e)+" is stale: the gap is covered, delete the entry")
		}
	}
	sort.Strings(remaining)
	return remaining, problems
}
