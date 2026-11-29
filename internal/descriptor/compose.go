package descriptor

import (
	"sort"
	"strconv"

	"github.com/frankbardon/pulse/descriptor"
	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/banner"
	"github.com/frankbardon/pulse/internal/exprenv"
	"github.com/frankbardon/pulse/internal/formulaident"
	"github.com/frankbardon/pulse/internal/limits"
	"github.com/frankbardon/pulse/internal/mergegate"
	"github.com/frankbardon/pulse/internal/model"
	"github.com/frankbardon/pulse/internal/overlayhost"
	"github.com/frankbardon/pulse/internal/postfit"
	"github.com/frankbardon/pulse/internal/regcompare"
	"github.com/frankbardon/pulse/internal/seriesfield"
	"github.com/frankbardon/pulse/internal/seriespartition"
	"github.com/frankbardon/pulse/internal/sweep"
	"github.com/frankbardon/pulse/internal/totalcall"
	"github.com/frankbardon/pulse/internal/vectors"
	"github.com/frankbardon/pulse/internal/weighting"
	"github.com/frankbardon/pulse/types"
)

// ValidateCompose is the no-execute descriptor mirror of the runtime
// COMPOSE-host overlay gates (strict key-set alignment, structural
// schema match, panel target cap). It walks
// ComposedRequest.Overlays and surfaces every per-spec failure that can
// be detected from header + schema alone — every other Compose overlay
// failure mode (key-set alignment, categorical dict-prefix drift)
// requires record-level visibility the no-execute path does not have.
//
// The validator stays inside descriptor/ — no service / processing
// import. The helpers that mirror internal/processing/-side normalisers
// (kindRequiresMatrix, ResolveComposeSlots's default-label rule, and
// the inferred per-slot shape) are duplicated here under the
// no-execute structural ban; the per-helper sync tests in
// compose_test.go lock the duplicates against the processing
// originals so the two surfaces cannot drift.
//
// Failure modes surfaced (one envelope error per spec failure plus
// one SlotPair entry on ComposeValidationResult.OverlaysSchemaDivergence):
//
//   - PULSE_OVERLAY_KIND_UNKNOWN          — spec.Kind absent from the catalog.
//   - PULSE_OVERLAY_REFERENCE_UNKNOWN     — Reference label does not resolve.
//   - PULSE_OVERLAY_TARGET_UNKNOWN        — Targets[j] does not resolve.
//   - PULSE_OVERLAY_SLOT_SHAPE_DIVERGENT  — ref and target shape disagree.
//   - PULSE_OVERLAY_SLOT_NOT_CROSSTAB     — kind requires MATRIX but slot isn't.
//   - PULSE_OVERLAY_SCHEMA_DIVERGENT      — per-axis grouper-kind tuples disagree.
//   - PULSE_OVERLAY_PANEL_TARGETS_OVER_CAP — multi-ref target count exceeds cap.
//
// composeDefaultPanelCap mirrors the runtime default from
// processing.applyComposeOverlay's OVERLAY_PROP_Z_PANEL /
// OVERLAY_PANEL_INDEX_VS_REF handler (16, per the interview "Multi-
// reference combinatorics" risk paragraph). When OverlaySpec.Options.
// MaxPanelTargets > 0 the per-spec value takes precedence; the
// `OverlayOptions.MaxPanelTargets` doc explicitly notes this is the
// per-request override.
const composeDefaultPanelCap = overlayhost.DefaultComposeTargetCap

// ComposeValidationResult is the structured output of ValidateCompose.
// Mirrors ChainValidationResult / FacetValidationResult: the input
// request echoes back so callers can forward it after inspection, and
// the per-spec divergence slice is populated alongside the envelope
// errors so renderers can read the rejected (reference, target) pairs
// without re-parsing envelope details.
type ComposeValidationResult struct {
	// Valid mirrors envelope.Errors emptiness.
	Valid bool `json:"valid"`

	// Request echoes the input composed request unchanged.
	Request *types.ComposedRequest `json:"request"`

	// OverlaysSchemaDivergence lists every (reference, target)
	// pair the overlay walk rejected per PRD §I-FR-I3. Populated
	// alongside the matching envelope error so MCP planners can
	// budget reshapes without re-parsing envelope details. Empty
	// (but non-nil) when every spec passes; never nil so JSON
	// renderers see an empty array, matching PredictResult's
	// contract.
	OverlaysSchemaDivergence []descriptor.SlotPair `json:"overlays_schema_divergence"`

	// OverlayCost maps each COMPOSE-host overlay-spec Name to a coarse
	// cost score the routing layer can consult before execution. Sibling
	// to PredictResult.OverlayCost / FacetValidationResult.OverlayCost —
	// streamable kinds carry overlayCostStreamable (~5% extra work) and
	// buffered kinds carry overlayCostBuffered (~one extra payload
	// traversal). The two multi-ref kinds (OVERLAY_PROP_Z_PANEL,
	// OVERLAY_PANEL_INDEX_VS_REF) scale the base cost by
	// `min(len(spec.Targets), MaxPanelTargets)` so renderers can budget
	// per-panel fan-out without re-deriving the cap. Single-target kinds
	// ignore the Targets slice and surface the raw kind cost. Per
	// kind-catalog-v1 PRD §I-FR-I3 the value is intentionally coarse —
	// callers budgeting cost across slots sum the map values. Empty (but
	// non-nil) when req.Overlays is empty; never nil in JSON output.
	OverlayCost map[string]float64 `json:"overlay_cost"`

	// PValues counts the inferential p-values the Compose-host overlays
	// emit and how many no multiplicity block corrects. Their extent
	// depends on slot results predict never sees, so each inferential
	// layer counts as one — a fan-out spec emits one layer per target —
	// and the basis is always lower_bound. Omitted
	// when no host overlay is inferential, when the batch multiplicity is
	// refused, and when the instance hides capability:multiplicity.
	PValues *descriptor.PValueCount `json:"p_values,omitempty"`

	// Slots is the per-slot detail, one entry per slot of the effective
	// batch in order: the streamability verdict Process predict gives
	// the slot, its p-value count and the correction families its
	// p-values join under the batch's resolved multiplicity. The count
	// and families are withheld when the batch multiplicity is refused
	// or the instance hides capability:multiplicity. Omitted when the
	// batch is refused before its slots are judged.
	Slots []descriptor.ComposeSlotPredict `json:"slots,omitempty"`

	// Advisories carries the coded, non-blocking PULSE_ADVISORY_* notes:
	// each slot's Request advisories in slot order (details.request = the
	// slot index, every slot path prefixed "requests[i]."), then
	// PULSE_ADVISORY_COMPOSE_FAMILIES_SPLIT over Slots, then
	// PULSE_ADVISORY_MANY_TESTS over PValues, then one
	// PULSE_ADVISORY_OPTIMIZE_GRADIENT_FALLBACK per optimize block that
	// falls back to finite differences. Never a warning; omitted when
	// none fires.
	Advisories []descriptor.Advisory `json:"advisories,omitempty"`

	// Sweep summarises what the request's `sweep` block expands to —
	// axes, resolved mode, expanded slot count and (once expanded) the
	// sweep slots' labels. Set whenever the sweep is structurally
	// valid, also on a refused batch; omitted without a sweep.
	Sweep *descriptor.SweepSummary `json:"sweep,omitempty"`

	// Banner summarises what the request's `banner` block expands to —
	// section and group labels, the Total block, the expanded slot count
	// and (once expanded) the banner slots' labels. Set whenever the
	// banner is structurally valid, also on a refused batch; omitted
	// without a banner.
	Banner *descriptor.BannerSummary `json:"banner,omitempty"`

	// Fits lists the request's `fits` entries in declaration order —
	// name, regression type, target, the predictors as written and the
	// cohort — read statically, never fitted. Set once the fits pass
	// their structural rules (model.CheckFits); omitted without fits.
	Fits []descriptor.FitSummary `json:"fits,omitempty"`

	// Optimize lists the request's `optimize` blocks in declaration
	// order — name, direction, variables, constraint count and the
	// effective starts and seed — validated statically, never solved.
	// Set once every block passes its rules (optblock.Check, the
	// runtime's too); omitted without optimize blocks.
	Optimize []descriptor.OptimizeSummary `json:"optimize,omitempty"`

	// ForEach lists every `for_each` fan-out the batch expands, in
	// expansion order: each optimize block's (`optimize[i]`, as
	// written), then each slot's item fan-outs (`requests[i].windows[0]`,
	// i the effective slot index), then each fit request's
	// (`fits[i].request.aggregations[0]`) — the shape of
	// PredictResult.ForEach. A slot or fit request refused before its
	// expansion lists none. Omitted when nothing fans out.
	ForEach []descriptor.ForEachSummary `json:"for_each,omitempty"`

	// UnresolvedScalars lists every scalar-expression slot predict could
	// not compute — an optimize bound or start, or a slot's or fit
	// request's scalar window param or expression-capable extension
	// param, calling coef(), sweep_axis(), response(), lookup(),
	// range_label() or an embedder function — optimize blocks first, then the slots' (each
	// slot's windows, then its extension params), then the fit
	// requests' (each request indexed on its item-expanded lists): its
	// path, the expression and the request-bound functions it reads.
	// Its value, and the slot's range checks (bounds_crossed,
	// start_out_of_bounds, a window param's range, finiteness), wait for
	// the runtime. Not a warning and not a refusal: a slot over literals and
	// params is resolved and range-checked here, so it never appears.
	// Omitted when every scalar slot resolved.
	UnresolvedScalars []descriptor.UnresolvedScalar `json:"unresolved_scalars,omitempty"`

	// Compare lists the request's `compare` entries (nested-model
	// comparisons) in declaration order — name, fits, the resolved test
	// and distribution and the tested terms — validated statically,
	// never computed. Set once every entry passes its rules
	// (regcompare.CheckSweep, the runtime's too); omitted without
	// comparisons. An entry reading a sweep-bound fit is judged over every
	// sweep slot that could win; what the winner decides is its
	// `unresolved`.
	Compare []descriptor.ComparisonSummary `json:"compare,omitempty"`

	// LimitFindings lists every instance resource limit the batch's
	// predicted figures exceed, graded like PredictResult.LimitFindings:
	// the slot count (MaxComposeSlots — explicit plus sweep-expanded —
	// certain, unlocated), then each slot's Request findings located by
	// details.request, then each fit request's by details.fit. A slot is
	// judged on its cohort's header counts (PredictOptions.
	// CohortCounter), the figures its Process pre-flight reads. A
	// certain finding is also a PULSE_LIMIT_EXCEEDED error. Omitted when
	// none fires.
	LimitFindings []descriptor.LimitFinding `json:"limit_findings,omitempty"`
}

// ValidateCompose runs the no-execute COMPOSE-host overlay walk over
// a *types.ComposedRequest. Returns an envelope whose Data carries a
// *ComposeValidationResult and whose Errors carry one entry per spec
// failure. The validator never reads record data; per-slot schema
// shape inference (MATRIX / SERIES / SCALAR) is derived from each
// slot's *types.Request alone via inferComposeSlotShape.
//
// Under PredictOptions.EchoRequest the envelope's Request is the
// batch's normalized form (composeEcho); without it, nil.
func ValidateCompose(req *types.ComposedRequest) *descriptor.Envelope {
	return ValidateComposeWithOptions(req, nil)
}

// ValidateComposeWithOptions is ValidateCompose with the predict
// options in reach — today that means PredictOptions.Extensions, the
// read-only snapshot through which an embedder-registered grouper's
// fan-out declaration reaches the panel's within-prefix slab gate.
// descriptor/ may not import internal/processing/, so the snapshot is the only
// route; the runtime twin reads the live registry instead and both
// hand their resolver to the same types-side predicate.
//
// Additive rather than a signature change on ValidateCompose: the
// no-options entry point shipped, and a host with no extensions gets
// the identical answer either way (a nil snapshot yields a nil
// resolver, which the gate reads as "no extension groupers").
func ValidateComposeWithOptions(req *types.ComposedRequest, opts *PredictOptions) *descriptor.Envelope {
	env, _ := ValidateComposeExpanded(req, opts)
	return env
}

// ValidateComposeExpanded is ValidateComposeWithOptions also returning
// the effective request it judged — the sweep expanded into slots after
// the explicit ones (sweep.Expand) — so the facade can reach every slot
// cohort (the managed-import TTL) without expanding twice. The
// effective request is the input itself when it carries no sweep, and
// the input too when the sweep was refused before it expanded.
//
// Options.Strict promotes every warning the batch collected (a slot's
// PULSE_VECTOR_METRIC_UNSUITED, located details.request) into an error
// at the batch envelope (finishPredictRoot); Options.EchoRequest echoes
// the normalized batch on env.Request (composeEcho).
func ValidateComposeExpanded(req *types.ComposedRequest, opts *PredictOptions) (*descriptor.Envelope, *types.ComposedRequest) {
	var slots []*types.Request
	env, effective := validateComposeExpanded(req, opts, &slots)
	result := env.Data.(*ComposeValidationResult)
	finishPredictRoot(env, opts, func() { result.Valid = false }, func() any {
		if e := composeEcho(effective, slots); e != nil {
			return e
		}
		return nil
	})
	return env, effective
}

// composeEcho is a Compose predict's normalized request — the form the
// runtime echoes as ComposedResponse.NormalizedRequest: the EFFECTIVE
// batch (a sweep expanded into labelled slots after the explicit ones,
// its overlays appended, no `sweep`), each slot as its Process runs it
// (item for_each expanded, smart defaults resolved against the schema
// it executes over) wherever predict reached that far, else as
// written. Nil when there is no effective request.
func composeEcho(effective *types.ComposedRequest, slots []*types.Request) *types.ComposedRequest {
	if effective == nil {
		return nil
	}
	out := *effective
	out.Requests = make([]*types.Request, len(effective.Requests))
	for i, slot := range effective.Requests {
		out.Requests[i] = slot
		if i < len(slots) && slots[i] != nil {
			out.Requests[i] = slots[i]
		}
	}
	return &out
}

// validateComposeExpanded is ValidateComposeExpanded before the Strict
// and echo pass; slots receives each slot's normalized form
// (validateComposeSlots).
func validateComposeExpanded(req *types.ComposedRequest, opts *PredictOptions, slots *[]*types.Request) (*descriptor.Envelope, *types.ComposedRequest) {
	result := &ComposeValidationResult{
		Valid:                    true,
		Request:                  req,
		OverlaysSchemaDivergence: []descriptor.SlotPair{},
		OverlayCost:              map[string]float64{},
	}
	env := descriptor.NewEnvelope(result)

	if req == nil {
		env.AddError(string(errors.SERVICE_VALIDATION), "compose request is required", nil)
		result.Valid = false
		return env, nil
	}
	// An empty batch — no slot and no sweep to expand into one — is the
	// runtime's first refusal (Service.expandCompose), before anything
	// else is judged: same code, same message.
	if len(req.Requests) == 0 && req.Sweep == nil && req.Banner == nil {
		env.AddError(string(errors.SERVICE_VALIDATION), "composed request must contain at least one request", nil)
		result.Valid = false
		return env, req
	}
	written := req
	// The runtime's entry order (Service.expandCompose): a set sweep on
	// an instance that hides it is an unknown field before its contents
	// are judged; then the sweep expands — the runtime's shared
	// expansion, sweep.Expand — with the MaxComposeSlots preflight over
	// explicit + expanded slots before any sweep slot renders (a
	// sweep-free batch is counted too); then the slot gate over the
	// effective request. Every pass below judges the effective request:
	// explicit slots, then sweep slots, one label namespace.
	// result.Request keeps the request as written.
	if req.Sweep != nil || req.Banner != nil || req.Base != nil || len(req.Params) > 0 || sweep.OptimizeHasForEach(req) {
		if serr := SlotRefusal(req, opts.instance()); serr != nil {
			addCodedError(env, serr)
			result.Valid = false
			return env, written
		}
		if req.Sweep != nil {
			result.Sweep = sweepSummary(req.Sweep)
		}
		result.Banner = bannerSummary(req.Banner)
	}
	exp, xerr := banner.ExpandCompose(req, opts.instance().SweepOptions(), composeSlotsPreflight(opts), composeOptimizePreflight(opts))
	if xerr != nil {
		addCodedError(env, xerr)
		if f, ok := limitRefusalFinding(xerr); ok {
			result.LimitFindings = append(result.LimitFindings, f)
		}
		result.Valid = false
		return env, written
	}
	// Then the top-level params merge into every slot and fit request
	// (each sub-request's own key wins) — the runtime's
	// InheritComposeParams call at the same point; an invalid top-level
	// block is refused here, before any slot is judged.
	inherited, perr := InheritComposeParams(exp.Composed)
	if perr != nil {
		addCodedError(env, perr)
		result.Valid = false
		return env, exp.Composed
	}
	req = inherited
	// The optimize blocks' fan-outs head the batch's for_each summary;
	// each slot's and fit request's join it as they expand
	// (validateComposeRequest), located requests[i]. / fits[i].request.
	result.ForEach = forEachSummariesAt(exp.OptimizeForEach, "")
	if result.Sweep != nil {
		result.Sweep.Labels = exp.SweepLabels
	}
	if result.Banner != nil && exp.Banner != nil {
		for _, sec := range exp.Banner.Sections {
			for _, blk := range sec.Blocks {
				result.Banner.Labels = append(result.Banner.Labels, blk.Slot)
			}
		}
	}
	// A slot the instance hides is an unknown field, refused before
	// anything else past the expansion — the runtime's order. A sweep
	// slot carrying one is located by details.request like an explicit
	// slot.
	if serr := SlotRefusal(req, opts.instance()); serr != nil {
		addCodedError(env, serr)
		result.Valid = false
		return env, req
	}
	// Then the fits' structural rules — the runtime's model.CheckFitsIn
	// over the same sweep scope, run right after its slot gate; nothing
	// past it runs on a refusal. A from_sweep fit then reads its static
	// signature off the first sweep slot (model.ResolveSweepFits), so
	// every pass below sees it as the regression fit the runtime binds.
	sweepFits := SweepFitScope(written, req, exp.Explicit, len(exp.SweepLabels))
	if ferr := model.CheckFitsIn(req.Fits, sweepFits); ferr != nil {
		addCodedError(env, ferr)
		result.Valid = false
		return env, req
	}
	if resolved := model.ResolveSweepFits(req.Fits, sweepFits); len(resolved) > 0 && &resolved[0] != &req.Fits[0] {
		withFits := *req
		withFits.Fits = resolved
		req = &withFits
	}
	// Then the optimize blocks — the runtime's OptimizeRefusal, run
	// right after its CheckFits; nothing past it runs on a refusal.
	checked, oerr := OptimizeCheck(AdaptiveStaticView(req, exp.Explicit, exp.SweepAdaptive), sweepFits.Axes, predictExprFunctionNames(opts), predictDifferentiableNames(opts), ExprTables(extensionsFromOpts(opts), opts.instance()), opts.populations(), opts.loadModelFiles, aggregationKinds(opts.instance(), extensionsFromOpts(opts)))
	if oerr != nil {
		addCodedError(env, oerr)
		result.Valid = false
		return env, req
	}
	result.Optimize = optimizeSummaries(req.Optimize)
	result.UnresolvedScalars = optimizeUnresolved(checked)
	// Then the nested-model comparisons — the runtime's compareRefusal,
	// run right after its optimize rules; nothing past it runs on a
	// refusal.
	cmpPlans, cerr := regcompare.CheckSweep(req.Compare, req.Fits, sweepFits.Slots, opts.defaultWeight(), ComparableRegressions(opts.instance(), extensionsFromOpts(opts)))
	if cerr != nil {
		addCodedError(env, cerr)
		result.Valid = false
		return env, req
	}
	result.Compare = comparisonSummaries(cmpPlans)
	// Then the post-fit entries — the runtime's postFitRefusal (the
	// same postfit.Check over the same declarations), run right after
	// its comparisons' rules; nothing past it runs on a refusal.
	if perr := postfit.Check(req.PostFit, req.Fits, opts.postFitDecls(), DeclaredParamsRefusal); perr != nil {
		addCodedError(env, perr)
		result.Valid = false
		return env, req
	}
	// Then the batch's saves and loads — the runtime's
	// model.CheckComposeBatch and its model-file reads, run before any
	// fit or slot; nothing past it runs on a refusal.
	loaded, berr := loadComposeModels(req, opts)
	if berr != nil {
		addCodedError(env, berr)
		result.Valid = false
		return env, req
	}
	// One label namespace across explicit and sweep slots, checked
	// whether or not the batch declares overlays or a sweep — the
	// runtime (applyComposeLabelDefaults) refuses a collision before any
	// slot runs. With overlays the walk below reports it beside the
	// overlay faults.
	if len(req.Overlays) == 0 {
		if _, collision := composeBuildLabelIndex(req); collision != "" {
			addLabelCollision(env, collision)
			result.Valid = false
			return env, req
		}
	}
	// Multiplicity over the whole batch — the pass Compose runs before
	// any slot starts (ResolveComposeMultiplicity).
	multPlan, merr := ResolveComposeMultiplicity(req, opts.defaultMultiplicity(), opts.instance())
	if merr != nil {
		addCodedError(env, merr)
		result.Valid = false
	}
	// The Compose-level `return` (top-level overlays) — the pass
	// Compose runs right after the batch multiplicity.
	if _, rerr := ResolveComposeReturn(req, opts.instance()); rerr != nil {
		addCodedError(env, rerr)
		result.Valid = false
	}
	// Zone resolution per slot — the pass Compose runs inside each
	// slot's Process — against the slot's cohort (or joined) schema
	// read through opts.SchemaLoader. A refusal carries the slot index
	// under details.request, as the runtime's does.
	// Each fit request, recursively: the slot checks plus the regression
	// rules, located under details.fit (the runtime's fit pre-pass). It
	// runs FIRST — a vector fit's resolved labels feed the slots' catalog
	// (step 12 aligns a slot's params.fit by them, as the runtime's bind
	// does) — but its refusals are reported after the slots', as before.
	fitEnv := descriptor.NewEnvelope(nil)
	var fitFindings []descriptor.LimitFinding
	var fitForEach, slotForEach []descriptor.ForEachSummary
	result.Fits = validateComposeFits(fitEnv, req.Fits, opts, loaded, &fitFindings, &fitForEach)
	var postWindows []*descriptor.PostWindowPlan
	var slotModels []model.Catalog
	*slots, postWindows, slotModels = validateComposeSlots(env, req, opts, loaded, result.Fits, sweepFits.Axes, &result.LimitFindings, &slotForEach)
	result.ForEach = append(append(result.ForEach, slotForEach...), fitForEach...)
	// Every slot's and fit request's scalar window params the static
	// pass left to the runtime, after the optimize blocks'.
	result.UnresolvedScalars = append(result.UnresolvedScalars, composeWindowUnresolved(req, *slots, slotModels, func(i int) model.Catalog {
		return loadedCatalog(opts.populations(), model.RequestRefs(req.Fits[i].Request), loaded.fit(i))
	}, opts)...)
	result.LimitFindings = append(result.LimitFindings, fitFindings...)
	env.Errors = append(env.Errors, fitEnv.Errors...)
	env.Warnings = append(env.Warnings, fitEnv.Warnings...)

	// Fit-for-purpose advisories, per slot then over the Compose-host
	// overlays — computed whether or not the batch is valid, never a
	// warning, and dropped per Options.SuppressAdvisories.
	if merr == nil && opts.instance().Enabled(featMultiplicity) {
		result.PValues = countComposeHostPValues(req, multPlan, opts)
	}
	result.Advisories, result.Slots = composeAdvisories(req, multPlan, merr == nil, len(env.Errors) > 0, result.PValues, opts, slotModels)
	result.Advisories = append(result.Advisories, optimizeGradientAdvisories(checked, opts.instance())...)
	for k := range result.Slots {
		i := result.Slots[k].Request
		if i < len(postWindows) {
			result.Slots[k].PostWindow = postWindows[i]
		}
		// The slot's response size estimates — Process predict's over
		// the normalized slot, its catalog and the batch's multiplicity.
		if i < len(*slots) {
			slotOpts := opts
			if i < len(slotModels) && slotModels[i] != nil {
				slotOpts = opts.withModels(slotModels[i])
			}
			var slotPlan *MultiplicityPlan
			if multPlan != nil && i < len(multPlan.Requests) {
				slotPlan = multPlan.Requests[i]
			}
			result.Slots[k].Sizes = composeSlotSizes((*slots)[i], result.Slots[k].Label, slotPlan, slotOpts)
		}
	}

	if len(req.Overlays) == 0 {
		if len(env.Errors) > 0 {
			result.Valid = false
		}
		// Nothing to validate at the overlay surface; every slot was
		// judged above (validateComposeSlots, the request body included).
		return env, req
	}

	// Build slot label → (slot index, *Request) lookup. Mirrors the
	// runtime composeDefaultLabel rule in
	// internal/processing/compose_overlay_resolve.go: empty Label →
	// "request_<i+1>" (1-based). Collisions are reported the same
	// way the runtime applyComposeLabelDefaults does so the
	// descriptor surface stays parity-true.
	byLabel, labelCollision := composeBuildLabelIndex(req)
	if labelCollision != "" {
		addLabelCollision(env, labelCollision)
		// Continue — label collisions do not block the overlay
		// walk from surfacing other failures the caller would
		// otherwise have to round-trip to discover.
	}

	// Authored slot index per resolved label. The panel's
	// slab-partition diagnostic carries BOTH the panel index and the
	// authored Compose slot index, because panel 0 is the reference
	// and is rarely Compose slot 0 — a diagnostic naming only the
	// panel position sends the caller hunting through their own
	// request.
	byIndex := composeBuildLabelSlotIndex(req)

	for i, spec := range req.Overlays {
		validateComposeOverlaySpec(env, result, &spec, i, byLabel, byIndex, req, opts)
		// Populate the per-spec cost score in matching order — even when
		// the spec fails a downstream gate (the cost map is descriptive,
		// not gated by validity). The cost dispatcher reads the spec's
		// kind + Targets + Options so a rejected spec still surfaces its
		// budget. Mirrors the per-spec cost emission rule on
		// PredictResult.OverlayCost / FacetValidationResult.OverlayCost.
		name := composeOverlayDescriptorName(&spec)
		// Cost keys on the route, so a hidden kind is costed like a
		// kind not in the catalog; the name keeps the authored kind.
		costed := spec
		costed.Kind = opts.overlayRoute(spec.Kind)
		result.OverlayCost[name] = composeOverlayCostForSpec(&costed)
	}

	if len(env.Errors) > 0 {
		result.Valid = false
	}
	return env, req
}

// composeSlotsPreflight is the MaxComposeSlots check sweep.Expand runs
// on explicit + expanded slots before rendering a sweep slot — the
// runtime's limits.CheckComposeSlots over the instance's limits
// (InstanceSnapshot.Limits, the resolved Options.Limits pulse.New
// installs; the built-in defaults without an instance), so predict and
// the runtime refuse the identical batch with the identical
// PULSE_LIMIT_EXCEEDED.
func composeSlotsPreflight(opts *PredictOptions) func(slots int) error {
	l := opts.instance().Limits()
	return func(slots int) error {
		if ce := limits.CheckComposeSlots(l, slots); ce != nil {
			return ce
		}
		return nil
	}
}

// composeOptimizePreflight is the MaxExpandedItems check
// banner.ExpandCompose runs on the blocks the optimize for_each
// fan-outs add, before any renders — the runtime's
// Service.composeOptimizePreflight (limits.CheckExpandedItems) over the
// instance's limits, so predict and the runtime refuse the identical
// batch with the identical PULSE_LIMIT_EXCEEDED.
func composeOptimizePreflight(opts *PredictOptions) func(expanded int) error {
	l := opts.instance().Limits()
	return func(expanded int) error {
		if ce := limits.CheckExpandedItems(l, expanded); ce != nil {
			return ce
		}
		return nil
	}
}

// sweepSummary is ComposeValidationResult.Sweep for a sweep that passes
// the structural check (sweep.Validate), else nil. Labels are filled in
// once the expansion succeeds.
func sweepSummary(spec *types.SweepSpec) *descriptor.SweepSummary {
	if sweep.Validate(spec) != nil {
		return nil
	}
	mode := spec.Mode
	if mode == "" {
		mode = types.SweepModeGrid
	}
	adaptive := sweep.IsAdaptive(mode)
	axes := make([]descriptor.SweepAxisSummary, len(spec.Axes))
	for i, ax := range spec.Axes {
		axes[i] = descriptor.SweepAxisSummary{Name: ax.Name, Count: len(ax.Values), Target: ax.Target}
		switch {
		case mode.Sampled():
			axes[i] = descriptor.SweepAxisSummary{Name: ax.Name, Count: spec.Samples, Range: ax.Range, Target: ax.Target}
		case adaptive && ax.Range != nil:
			axes[i] = descriptor.SweepAxisSummary{Name: ax.Name, Count: spec.Budget, Range: ax.Range, Target: ax.Target}
		}
	}
	out := &descriptor.SweepSummary{Axes: axes, Mode: mode, ExpandedCount: sweep.Count(spec), Adaptive: adaptive}
	if mode.Sampled() || adaptive {
		// The runtime's seed: one function of the spec (sweep.EffectiveSeed).
		seed := sweep.EffectiveSeed(spec)
		out.RNGSeed = &seed
	}
	return out
}

// bannerSummary is ComposeValidationResult.Banner for a banner that
// passes the structural check (banner.Validate), else nil. Labels are
// filled in once the expansion succeeds.
func bannerSummary(spec *types.BannerSpec) *descriptor.BannerSummary {
	if spec == nil || banner.Validate(spec) != nil {
		return nil
	}
	out := &descriptor.BannerSummary{Sections: []string{}, Groups: []string{}, Total: spec.Total, ExpandedCount: banner.Count(spec)}
	for _, sec := range spec.Sections {
		out.Sections = append(out.Sections, sec.Label)
	}
	for _, g := range spec.Groups {
		out.Groups = append(out.Groups, g.Label)
	}
	return out
}

// addLabelCollision reports PULSE_COMPOSE_LABEL_COLLISION for label.
func addLabelCollision(env *descriptor.Envelope, label string) {
	env.AddError(string(errors.PULSE_COMPOSE_LABEL_COLLISION),
		"compose request has two slots resolving to the same label: "+label,
		map[string]any{"label": label})
}

// composeOverlayDescriptorName resolves the renderer-facing label for one
// ComposeOverlaySpec — spec.Name when set, otherwise the on-wire Kind
// string. Mirrors `processing.composeOverlayLayerName` (the runtime
// equivalent) under the no-execute structural ban so the descriptor
// surface and the runtime surface use byte-identical Name resolution
// for the OverlayCost / OverlayAppliedDescriptor key alignment.
func composeOverlayDescriptorName(spec *types.ComposeOverlaySpec) string {
	if spec == nil {
		return ""
	}
	if spec.Name != "" {
		return spec.Name
	}
	return string(spec.Kind)
}

// composeOverlayCostForSpec returns the per-spec cost score for one
// ComposeOverlaySpec. Single-target kinds delegate to the streamability-
// derived dispatch (overlayCostForKind) — streamable kinds report ~0.05x
// and buffered kinds report ~1.0x. Multi-reference kinds
// (OVERLAY_PROP_Z_PANEL, OVERLAY_PANEL_INDEX_VS_REF) and the fan-out
// kinds (overlayhost.ComposeFanOutKind: one layer per target, U66 #443)
// scale the base cost by `min(len(spec.Targets), cap)` where cap = spec.Options.MaxPanelTargets
// when > 0, else composeDefaultPanelCap (16). The cap clamp is the same
// rule descriptor.validateComposeOverlaySpec uses to reject
// PULSE_OVERLAY_PANEL_TARGETS_OVER_CAP — a spec that would be rejected
// at validate time gets a cost score reflecting the cap (not the
// over-cap actual), so renderers budgeting cost across slots see the
// stable post-cap fan-out.
//
// Zero / empty Targets on a multi-ref kind yields a multiplier of 1
// (single-target fallback) so the renderer sees a sensible baseline
// when the caller has not yet populated the panel — the per-spec
// validator surfaces PULSE_OVERLAY_TARGET_UNKNOWN separately for the
// missing target arm.
func composeOverlayCostForSpec(spec *types.ComposeOverlaySpec) float64 {
	if spec == nil {
		return 0
	}
	base := overlayCostForKind(spec.Kind)
	if !composeKindIsPanel(spec.Kind) && !overlayhost.ComposeFanOutKind(spec.Kind) {
		return base
	}
	targets := len(spec.Targets)
	if targets <= 0 {
		// No-target arm — the per-spec validator surfaces
		// PULSE_OVERLAY_TARGET_UNKNOWN; the cost map stays sensible by
		// reporting the single-target equivalent so renderers do not
		// see a zero-cost panel.
		return base
	}
	cap := composeDefaultPanelCap
	if spec.Options != nil && spec.Options.MaxPanelTargets > 0 {
		cap = spec.Options.MaxPanelTargets
	}
	if targets > cap {
		targets = cap
	}
	return base * float64(targets)
}

// validateComposeOverlaySpec walks a single ComposeOverlaySpec against
// the resolved byLabel lookup and emits per-failure envelope errors +
// SlotPair entries. The helper is split out of ValidateCompose so the
// per-spec coverage can grow kind-by-kind without expanding the
// outer-loop signature.
func validateComposeOverlaySpec(env *descriptor.Envelope, result *ComposeValidationResult, spec *types.ComposeOverlaySpec, specIdx int, byLabel map[string]*types.Request, byIndex map[string]int, req *types.ComposedRequest, opts *PredictOptions) {
	// Gate 0 for an extension kind: its declaration (a Compose handler,
	// Scope, Level / Within, then its ValidateCompose hook) — the rule
	// the runtime dispatcher raises right after the wrong-slot refusal
	// (overlayhost.ExtensionComposeRefusal). Every gate below then holds
	// it like any Compose kind.
	if d := opts.extensionOverlay(spec.Kind); d != nil {
		if cerr := overlayhost.ExtensionComposeRefusal(d, spec, specIdx); cerr != nil {
			addCodedError(env, cerr)
			appendComposeSlotPair(result, spec.Reference, "", "host-incompatible")
			return
		}
	} else if cerr := overlayhost.ComposeKindUnknownRefusal(spec.Kind, opts.overlayRoute(spec.Kind), false, specIdx, opts.overlayCandidates); cerr != nil {
		// Gate 0: unknown kind — a never-registered or hidden one. The
		// catalog lookup runs against types.AllOverlayKinds() so a new
		// kind shows up here automatically once it's appended to the
		// catalog; the runtime dispatcher raises the same refusal first.
		addCodedError(env, cerr)
		appendComposeSlotPair(result, spec.Reference, "", "kind-unknown")
		return
	}
	// Gate 0a: a catalog kind that does not run on
	// ComposedRequest.Overlays (a Process, whole-chain or FACET kind) —
	// the shared overlayhost refusal the runtime dispatcher
	// (processing.ApplyComposeOverlaysWithRequests) raises first, same
	// code and Details. Before, the runtime answered an empty stub layer.
	if cerr := overlayhost.Refusal(overlayhost.Compose, spec.Kind, opts.overlayRoute(spec.Kind), specIdx); cerr != nil {
		addCodedError(env, cerr)
		appendComposeSlotPair(result, spec.Reference, "", "host-incompatible")
		return
	}

	// Gate 0b: a Compose-host OVERLAY_FORMULA may not call total() —
	// the cohort-total term is ATTR_FORMULA's alone. The runtime twin
	// (processing.ApplyComposeOverlaysWithRequests) refuses at the same
	// point, before reference resolution, under the same code.
	if cerr := composeFormulaTotalRefusal(spec, specIdx, opts.overlayRoute(spec.Kind)); cerr != nil {
		addCodedError(env, cerr)
		return
	}
	// Gate 0c: a Compose-host OVERLAY_FORMULA may not call a vector
	// built-in (exprenv.OverlayRefused) — the request-host gate's
	// callee rule. The runtime compile refuses the same formula under
	// the same code.
	if cerr := composeFormulaBuiltinRefusal(spec, specIdx, opts.overlayRoute(spec.Kind)); cerr != nil {
		addCodedError(env, cerr)
		return
	}
	// Gate 0d: OVERLAY_CHISQ_VS_REF's params.reference_kind is "fixed"
	// or "sample" (#791) — the shared overlayhost rule the runtime
	// dispatcher raises at the same point, same code and details.
	if opts.overlayRoute(spec.Kind) == types.OverlayKindChiSqVsRef {
		if _, cerr := overlayhost.ChiSqVsRefReferenceKind(spec, specIdx); cerr != nil {
			addCodedError(env, cerr)
			return
		}
	}

	// Gates 1 + 2: reference, then target, label resolution — the
	// shared rule (overlayhost.ComposeSlotRefusals) the runtime
	// dispatcher raises the first refusal of, same code, message and
	// details. A spec with no Targets is refused too (the runtime always
	// refused it; predict used to accept it). Every unknown target is
	// reported in one envelope.
	known := func(label string) bool { _, ok := byLabel[label]; return ok }
	labelRefusals := overlayhost.ComposeSlotRefusals(spec, specIdx, known)
	if len(labelRefusals) > 0 && labelRefusals[0].Code == errors.PULSE_OVERLAY_REFERENCE_UNKNOWN {
		addCodedError(env, labelRefusals[0])
		appendComposeSlotPair(result, spec.Reference, "", "reference-unknown")
		return
	}
	refReq := byLabel[spec.Reference]
	for _, cerr := range labelRefusals {
		addCodedError(env, cerr)
		if j, ok := cerr.Details["target_index"].(int); ok {
			appendComposeSlotPair(result, spec.Reference, spec.Targets[j], "target-unknown")
		}
	}

	// We collect resolved requests so we can fan the per-target shape /
	// schema checks out without re-walking the map.
	type resolvedTarget struct {
		label string
		req   *types.Request
	}
	resolved := make([]resolvedTarget, 0, len(spec.Targets))
	for _, label := range spec.Targets {
		if tReq, ok := byLabel[label]; ok {
			resolved = append(resolved, resolvedTarget{label: label, req: tReq})
		}
	}

	// Gate 2b: an Inferential kind reading a slot weighted by a
	// request or instance default weight has no weighted form yet
	// (PULSE_WEIGHT_UNSUPPORTED) — the runtime's check in
	// Service.applyComposeOverlays, over the same raw slots.
	labels := make([]string, len(req.Requests))
	for j, r := range req.Requests {
		if r != nil {
			labels[j] = r.Label
			if labels[j] == "" {
				labels[j] = composeDescriptorDefaultLabel(j)
			}
		}
	}
	// Gate 2a: a slot the overlay reads is a multi-measure crosstab
	// (crosstab.cells) — the runtime's first check in
	// Service.applyComposeOverlays, over the same raw slots.
	if merr := composeOverlayMeasureSlotRefusal(specIdx, spec, req.Requests, labels, opts.instance()); merr != nil {
		addCodedError(env, merr)
		return
	}
	var defaultWeight *types.WeightSpec
	if opts != nil {
		defaultWeight = opts.DefaultWeight
	}
	if werr := composeOverlayWeightRefusal(specIdx, spec, req.Requests, labels, defaultWeight, opts.instance()); werr != nil {
		addCodedError(env, werr)
	}
	// Gate 2c: a kind that scales a probability-weighted slot's Σw by
	// the n_eff on its floor, over a slot built with components
	// disabled (PROCESSING_CONFIG) — the runtime's check in
	// Service.applyComposeOverlays.
	if ferr := composeOverlayHiddenFloorRefusal(specIdx, spec, req.Requests, labels, defaultWeight, opts.instance(), opts.componentsDisabled); ferr != nil {
		addCodedError(env, ferr)
	}
	// Gate 2d: a slot the overlay reads scores an array-valued (vector),
	// non-scalar or categorical-code aggregation, or is a crosstab whose
	// code cell the kind reads as a value (PROCESSING_CONFIG, reason
	// array_valued / non_scalar / categorical_code) — the runtime's
	// check in Service.applyComposeOverlays.
	if aerr := composeOverlayArrayValuedRefusal(specIdx, spec, req.Requests, labels, opts.instance(), composeSlotInputSchema(req.Requests, opts), opts.componentsDisabled); aerr != nil {
		addCodedError(env, aerr)
	}
	// Gate 2e: a two-sample kind (OVERLAY_T_VS_REF / _Z_VS_REF /
	// _T_CELL / _Z_CELL) on a route that yields no mean, variance or n
	// for a side — AGG_WELFORD moments with components disabled
	// (PULSE_OVERLAY_COMPONENTS_REQUIRED), a scalar mean without the
	// side's variance / sample-size params (PULSE_OVERLAY_PARAM_MISSING),
	// a vs-ref kind over a crosstab slot
	// (PULSE_OVERLAY_REF_INCOMPATIBLE_WITH_SHAPE) — the runtime's check
	// in Service.applyComposeOverlays.
	// The slots are judged as executed (composeSlotTypedAsExecuted): an
	// untyped aggregation's smart default is the measure the runtime
	// scores (an f64 field's AGG_SUM is not a mean — U66 #444).
	executed := make([]*types.Request, len(req.Requests))
	for j, r := range req.Requests {
		if r != nil {
			executed[j] = composeSlotTypedAsExecuted(r, opts)
		}
	}
	if werr := composeOverlayTwoSampleInputsRefusal(specIdx, spec, executed, labels, opts.instance(), opts.componentsDisabled); werr != nil {
		addCodedError(env, werr)
	}

	// Gate 3: multi-reference panel target cap. Fires before the
	// per-target shape walk so a wildly over-cap spec does not also
	// emit N shape-divergence pairs. The cap honours
	// spec.Options.MaxPanelTargets when > 0, otherwise falls back to
	// composeDefaultPanelCap (16). Only the two multi-reference
	// kinds enforce the cap today — other kinds ignore the slot per
	// OverlayOptions.MaxPanelTargets doc.
	// A fan-out kind (one layer per target, U66 #443) is capped by the
	// rule the runtime dispatcher raises right after target resolution
	// (overlayhost.ComposeFanOutCapRefusal) — same code, message and
	// Details.
	if cerr := overlayhost.ComposeFanOutCapRefusal(spec, opts.overlayRoute(spec.Kind), specIdx); cerr != nil {
		addCodedError(env, cerr)
		appendComposeSlotPair(result, spec.Reference, "", "panel-targets-over-cap")
		return
	}
	if composeKindIsPanel(spec.Kind) {
		cap := composeDefaultPanelCap
		if spec.Options != nil && spec.Options.MaxPanelTargets > 0 {
			cap = spec.Options.MaxPanelTargets
		}
		if len(spec.Targets) > cap {
			env.AddError(string(errors.PULSE_OVERLAY_PANEL_TARGETS_OVER_CAP),
				"compose overlay panel target count exceeds the cap",
				map[string]any{
					"index":         specIdx,
					"kind":          string(spec.Kind),
					"targets_count": len(spec.Targets),
					"max_targets":   cap,
				})
			appendComposeSlotPair(result, spec.Reference, "", "panel-targets-over-cap")
			// Stop processing this spec — the cap is a structural
			// gate, the per-target schema walk below would just
			// surface noise.
			return
		}
	}

	// Gate 3b: per-kind params. OVERLAY_PROP_Z_PANEL decodes its
	// Params slot into types.PanelOverlayParams; a blob that cannot
	// decode — or that names an n_source mode this binary does not
	// know — fires PULSE_OVERLAY_PARAM_MISSING rather than being
	// dropped on the floor.
	//
	// Runs AFTER the cap gate on purpose. MaxPanelTargets rides
	// Options, not Params, and an over-cap panel is refused before any
	// params work — so a spec that is both over-cap and malformed
	// reports the cap, which is the structural failure the caller must
	// fix first. Runs BEFORE the per-target shape / schema walk so the
	// spec's own configuration is judged before its slots are.
	//
	// Non-fatal: the walk continues so one envelope still carries every
	// offending slot alongside the params complaint.
	if types.IsPanelOverlayParamsKind(spec.Kind) {
		params, err := types.DecodePanelParamsMap(spec.Params)
		// The per-slot ROW AXES the within-prefix slab gate needs.
		// Built in PANEL order — panel[0] is the reference, panel[i]
		// is Targets[i-1] — so the offender the gate names is the
		// offender the runtime twin would name. A target label that
		// did not resolve has already been reported by Gate 2 and
		// simply contributes no axis: it cannot be judged, and
		// judging the rest is still strictly more useful than
		// saying nothing.
		slots := make([]types.PanelSlabPartitionSlot, 0, 1+len(resolved))
		slots = append(slots, types.PanelSlabPartitionSlot{
			Rows:       composeSlotRowAxis(refReq),
			PanelIndex: 0,
			SlotIndex:  byIndex[spec.Reference],
			Label:      spec.Reference,
		})
		for j, label := range spec.Targets {
			tReq, ok := byLabel[label]
			if !ok {
				continue
			}
			slots = append(slots, types.PanelSlabPartitionSlot{
				Rows:       composeSlotRowAxis(tReq),
				PanelIndex: j + 1,
				SlotIndex:  byIndex[label],
				Label:      label,
			})
		}
		validateOverlayPanel(env, spec.Kind, params, err, specIdx, slots,
			snapshotGroupFanOut(extensionsFromOpts(opts)))
		// Weighted-slot n_source rule (weighting-inferential E3-S2):
		// an unweighted-count mode on a panel with a weighted slot (its
		// crosstab cell resolves an applied weight) is PROCESSING_CONFIG
		// with the runtime's message (processing.applyPropZPanel).
		if err == nil && types.PanelNSourceReadsComponents(params.NSource) {
			basis := crosstabCellWeightBasis(refReq, opts)
			for _, label := range spec.Targets {
				if tReq, ok := byLabel[label]; ok && !basis.Weighted() {
					basis = crosstabCellWeightBasis(tReq, opts)
				}
			}
			if reason := weighting.NSourceRefusal(params.NSource, basis); reason != "" {
				env.AddError(string(errors.PROCESSING_CONFIG),
					"overlay "+string(spec.Kind)+" n_source "+params.NSource+": "+reason,
					map[string]any{"index": specIdx, "kind": string(spec.Kind), "param": "n_source",
						"n_source": params.NSource})
			}
		}
	}

	// Gate 4: per-target shape + schema match. The reference shape
	// is the per-slot Request shape, NOT the overlay's scope; the
	// scope discriminates within the host result, the shape is the
	// host itself. The kindRequiresMatrix table mirrors the runtime
	// processing.kindRequiresMatrix (see compose_test.go for the
	// lock-step sync test).
	//
	// Gate 4a, the SERIES value rule (U46): a non-crosstab slot is
	// scored on the aggregation params.field names (else
	// Aggregations[0]) and keyed on its GROUP columns alone — the
	// runtime's processing.projectComposeSeriesSlots. An unknown label
	// is PULSE_OVERLAY_FIELD_UNKNOWN on the first slot naming none
	// (reference first, then targets — one error, as the runtime). The
	// key rule (differently named group columns) runs per target after
	// the schema match below, the runtime's gate order.
	if seriesfield.AppliesComposeWith(opts.overlayRoute(spec.Kind), fieldHonours(opts.instance(), overlayhost.Compose)) {
		slots := append([]resolvedTarget{{label: spec.Reference, req: refReq}}, resolved...)
		for _, s := range slots {
			if s.req == nil || s.req.Crosstab != nil {
				continue
			}
			// An aggregation authored without a Type takes its smart
			// default (and so its TYPE_field label) from the slot's
			// schema — the joined one for a joined slot — read header
			// only (composeSlotAsExecuted). Only a slot whose schema
			// does not load, or whose defaults are off, stays unknown
			// here; the runtime refuses its untyped aggregation first.
			sreq := composeSlotAsExecuted(s.req, opts)
			if requestLabelsDeferred(sreq) {
				continue
			}
			// An expanded element column "<label>[<element label>]"
			// resolves against the slot's members over its schema (the
			// runtime's slot schema, read header only and only for a
			// bracketed name).
			cols := vectors.AggregationColumns(sreq, composeSlotSchemaFunc(composeSlotInputSchema([]*types.Request{s.req}, opts), 0),
				aggregationKinds(opts.instance(), nil))
			if _, ferr := seriesfield.ResolveComposeSlot(sreq.Aggregations, spec, specIdx, s.label, cols); ferr != nil {
				// One error, the first slot the runtime resolves
				// (reference, then targets) — it stops there (#436).
				addCodedError(env, ferr)
				appendComposeSlotPair(result, spec.Reference, s.label, "field-unknown")
				break
			}
		}
	}
	// Gate 4a', the SERIES partition rule (U66 #438): a per-partition
	// kind (OVERLAY_FORMULA) splits its host slot — the first target —
	// by params.partition_by, else every key but the last. Not a
	// leading prefix of the host's group key columns is
	// PULSE_OVERLAY_PARTITION_INVALID, the shared
	// seriespartition.ComposeHostDepth the runtime raises right after
	// its field rule.
	if seriespartition.AppliesCompose(opts.overlayRoute(spec.Kind)) && len(spec.Targets) > 0 {
		if hReq, ok := byLabel[spec.Targets[0]]; ok && hReq != nil {
			if _, perr := seriespartition.ComposeHostDepth(composeSlotAsExecuted(hReq, opts), spec, specIdx); perr != nil {
				addCodedError(env, perr)
				appendComposeSlotPair(result, spec.Reference, spec.Targets[0], "partition-invalid")
			}
		}
	}
	refShape := inferComposeSlotShape(refReq)
	if kindRequiresMatrixCompose(spec.Kind) && refShape != types.OverlayShapeMatrix {
		env.AddError(string(errors.PULSE_OVERLAY_SLOT_NOT_CROSSTAB),
			"compose overlay kind requires a MATRIX-shape host but the reference slot is not a crosstab",
			map[string]any{
				"index":          specIdx,
				"kind":           string(spec.Kind),
				"required_shape": "MATRIX",
				"target_label":   "reference",
				"observed_shape": string(refShape),
			})
		appendComposeSlotPair(result, spec.Reference, "", "slot-not-crosstab")
		// Continue checking per-target failures so the caller sees
		// every offending slot in one envelope.
	}

	for _, target := range resolved {
		tShape := inferComposeSlotShape(target.req)
		// Per-target shape divergence (ref vs target).
		if refShape != tShape {
			env.AddError(string(errors.PULSE_OVERLAY_SLOT_SHAPE_DIVERGENT),
				"compose overlay reference and target slots produce different host result shapes",
				map[string]any{
					"index":           specIdx,
					"kind":            string(spec.Kind),
					"reference":       spec.Reference,
					"target_label":    target.label,
					"reference_shape": string(refShape),
					"target_shape":    string(tShape),
				})
			appendComposeSlotPair(result, spec.Reference, target.label, "slot-shape-divergent")
			continue
		}
		// Per-target matrix-required gate (kind requires MATRIX but
		// the target is non-MATRIX; the reference arm above already
		// flagged the symmetric case).
		if kindRequiresMatrixCompose(spec.Kind) && tShape != types.OverlayShapeMatrix {
			env.AddError(string(errors.PULSE_OVERLAY_SLOT_NOT_CROSSTAB),
				"compose overlay kind requires a MATRIX-shape host but a target slot is not a crosstab",
				map[string]any{
					"index":          specIdx,
					"kind":           string(spec.Kind),
					"required_shape": "MATRIX",
					"target_label":   target.label,
					"observed_shape": string(tShape),
				})
			appendComposeSlotPair(result, spec.Reference, target.label, "slot-not-crosstab")
			continue
		}
		// Per-target structural schema match. Compares the row /
		// column axis grouper-kind tuples drawn from each slot's
		// *types.Request directly — descriptor.ValidateCompose runs
		// before any execution so the post-execution
		// extractSchemaShape (internal/processing/) would have no Response
		// to read; the per-Request inference reads the same per-
		// grouper Kind tuples the matrix RowHeader / ColumnHeader
		// types would have echoed.
		refAxes := overlayhost.RequestAxisSchema(refReq)
		if cerr := overlayhost.SchemaDivergentRefusal(specIdx, spec.Kind, spec.Reference, target.label,
			refAxes, overlayhost.RequestAxisSchema(target.req)); cerr != nil {
			env.AddError(string(cerr.Code), cerr.Message, cerr.Details)
			appendComposeSlotPair(result, spec.Reference, target.label, "schema-divergent")
			continue
		}
		// The cell-shape arm of the same refusal: two MATRIX slots whose
		// cell aggregations write structurally different payloads (one
		// number vs a label list or a count map) — the
		// runtime's per-cell probe (CellShapeDivergentRefusal), read here
		// off each cell aggregation's type (overlayhost.RequestCellShape;
		// a type that does not decide it never refuses). The runtime
		// excuses a slot with no present cell, which the request alone
		// cannot see.
		if refShape == types.OverlayShapeMatrix {
			refCell, tCell := composeSlotCellShape(refReq, opts), composeSlotCellShape(target.req, opts)
			if refCell != "" && tCell != "" && refCell != tCell {
				addCodedError(env, overlayhost.CellShapeDivergentRefusal(specIdx, spec.Kind, spec.Reference, target.label, refAxes, refCell, tCell))
				appendComposeSlotPair(result, spec.Reference, target.label, "schema-divergent")
				continue
			}
		}
		// Two SERIES slots whose group key columns differ by name can
		// never align: PULSE_OVERLAY_KEY_SET_DIVERGENT, the code the
		// runtime key-set gate raises after the schema match — so a pair
		// whose grouper kinds differ too is SCHEMA_DIVERGENT on both
		// sides.
		if refShape == types.OverlayShapeSeries {
			refKeys, tKeys := composeSeriesKeyFields(refReq), composeSeriesKeyFields(target.req)
			if !composeStringTuplesEqual(refKeys, tKeys) {
				env.AddError(string(errors.PULSE_OVERLAY_KEY_SET_DIVERGENT),
					"compose overlay key set divergent: reference and target SERIES slots key on differently named group columns",
					map[string]any{
						"index":            specIdx,
						"reference":        spec.Reference,
						"target":           target.label,
						"reference_fields": refKeys,
						"target_fields":    tKeys,
					})
				appendComposeSlotPair(result, spec.Reference, target.label, "key-set-divergent")
			}
		}
	}

	// Gate 5: a Compose OVERLAY_FORMULA reads only its namespace — the
	// reference slot's shape variables, its ref variable and the
	// `slot.<label>.<field>` paths of the slots it names. The runtime
	// dispatcher (processing.applyComposeFormula) raises the same
	// formulaident.ComposeRefusal before it compiles the formula.
	if opts.overlayRoute(spec.Kind) == types.OverlayKindFormula {
		slots := make([]formulaident.Slot, 0, 1+len(resolved))
		slots = append(slots, formulaident.Slot{Label: spec.Reference, Shape: refShape})
		for _, target := range resolved {
			slots = append(slots, formulaident.Slot{Label: target.label, Shape: inferComposeSlotShape(target.req)})
		}
		// The batch's top-level params (validated by
		// InheritComposeParams before any slot) are what the formula's
		// params.<name> reads read.
		composeParams, _ := exprenv.NormalizeParams(req.Params)
		if cerr := formulaident.ComposeRefusalWithTables(spec.Kind, spec.Params, specIdx, refShape, slots, buildFormulaAllowedFuncs(opts), composeParams, ExprTables(extensionsFromOpts(opts), opts.instance())); cerr != nil {
			addCodedError(env, cerr)
		}
	}
}

// composeSlotCellShape is the cell-shape token a Compose slot's
// crosstab cell writes (overlayhost.RequestCellShape): its cell type
// routed through the instance (a hidden type is unknown), built-in iff
// a catalog type, weighted iff the cell resolves an applied weight.
func composeSlotCellShape(req *types.Request, opts *PredictOptions) string {
	route := func(t types.AggregationType) (types.AggregationType, bool) {
		r := opRoute(opts.instance(), t)
		return r, r != "" && isBuiltinAggregationType(r)
	}
	return overlayhost.RequestCellShape(req, route, crosstabCellWeightBasis(req, opts).Weighted())
}

// composeSlotRowAxis returns one Compose slot's crosstab ROW axis, or
// nil when the slot declares no crosstab. Nil is the right answer for
// the panel's slab gate: a non-MATRIX slot is refused by the shape
// walk, and an empty axis has no dim to fan out at.
func composeSlotRowAxis(req *types.Request) []*types.Group {
	if req == nil || req.Crosstab == nil {
		return nil
	}
	return req.Crosstab.Rows
}

// composeBuildLabelSlotIndex maps each slot's resolved label to its
// authored ComposedRequest.Requests position. Same label rule
// composeBuildLabelIndex uses; on a collision the FIRST slot wins,
// matching that helper's map-fill order.
func composeBuildLabelSlotIndex(req *types.ComposedRequest) map[string]int {
	out := make(map[string]int, len(req.Requests))
	for i, src := range req.Requests {
		if src == nil {
			continue
		}
		label := src.Label
		if label == "" {
			label = composeDescriptorDefaultLabel(i)
		}
		if _, dup := out[label]; dup {
			continue
		}
		out[label] = i
	}
	return out
}

// composeBuildLabelIndex walks ComposedRequest.Requests and produces a
// final-label → *types.Request lookup. Mirrors the runtime
// composeDefaultLabel rule (`request_<i+1>` for empty Label, 1-based)
// so a Compose request that round-trips through Predict before
// service.applyComposeLabelDefaults sees the same slot labels the
// runtime would.
//
// Returns the second arg as the first colliding label when two slots
// resolve to the same final label; the caller emits
// PULSE_COMPOSE_LABEL_COLLISION and continues so the rest of the
// overlay walk can still surface per-spec failures.
func composeBuildLabelIndex(req *types.ComposedRequest) (map[string]*types.Request, string) {
	out := make(map[string]*types.Request, len(req.Requests))
	for i, src := range req.Requests {
		if src == nil {
			continue
		}
		label := src.Label
		if label == "" {
			label = composeDescriptorDefaultLabel(i)
		}
		if _, dup := out[label]; dup {
			return out, label
		}
		out[label] = src
	}
	return out, ""
}

// composeDescriptorDefaultLabel returns the synthesised default label
// for the slot at index i. Mirrors internal/processing/compose_overlay_resolve.go's
// composeDefaultLabel — both produce "request_<i+1>" (1-based). The two
// implementations are intentionally duplicated under the no-execute
// structural ban; TestComposeDescriptorDefaultLabel_MatchesProcessingHelper
// pins them in lockstep.
func composeDescriptorDefaultLabel(i int) string {
	return "request_" + composeDescriptorItoa(i+1)
}

// composeDescriptorItoa converts a non-negative integer to decimal
// without fmt.Sprintf, mirroring processing.composeItoa. Keeps the
// descriptor's JSON-bearing path grep-clean against the
// no-fmt.Sprintf-in-descriptor ban.
func composeDescriptorItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// composeOverlayKindKnown reports whether kind is in the catalog
// types.AllOverlayKinds() emits. The slot is iterated rather than
// table-lookup'd because the catalog is small (~34 entries) and the
// linear walk avoids a global package-level map allocation.
func composeOverlayKindKnown(kind types.OverlayKind) bool {
	for _, k := range types.AllOverlayKinds() {
		if k == kind {
			return true
		}
	}
	return false
}

// composeKindIsPanel reports whether kind is one of the two multi-
// reference panel kinds that enforce the MaxPanelTargets cap. Mirrors
// the runtime check inside the per-kind handlers — single-target
// kinds ignore the cap per OverlayOptions.MaxPanelTargets doc.
func composeKindIsPanel(kind types.OverlayKind) bool {
	switch kind {
	case types.OverlayKindPropZPanel, types.OverlayKindPanelIndexVsRef:
		return true
	}
	return false
}

// kindRequiresMatrixCompose mirrors processing.kindRequiresMatrix from
// internal/processing/compose_overlay_schemamatch.go. The catalog row is
// duplicated under the no-execute structural ban; the
// TestKindRequiresMatrixCompose_MatchesProcessing sync test in
// compose_test.go pins the two surfaces in lockstep so a new
// matrix-required kind cannot land in internal/processing/ without updating
// this row too.
func kindRequiresMatrixCompose(kind types.OverlayKind) bool {
	switch kind {
	case types.OverlayKindPropZCell,
		types.OverlayKindPropZPanel,
		types.OverlayKindTCell,
		types.OverlayKindZCell,
		types.OverlayKindChiSqVsRef,
		types.OverlayKindRank:
		return true
	}
	return false
}

// inferComposeSlotShape returns the OverlayShape a Compose slot's
// *types.Request slot will produce after execution. Mirrors
// inferChainStageShape and the runtime internal/processing/extractSchemaShape
// heuristic: MATRIX when Crosstab is set, SERIES when grouped, SCALAR
// otherwise (or for nil/empty requests).
//
// The helper is total over every *types.Request value — predicate-
// negative inputs (nil req, no aggregations) fall through to
// OverlayShapeScalar so the per-spec divergence walk does not panic
// on edge fixtures.
func inferComposeSlotShape(req *types.Request) types.OverlayShape {
	if req == nil {
		return types.OverlayShapeScalar
	}
	if req.Crosstab != nil {
		return types.OverlayShapeMatrix
	}
	if len(req.Aggregations) == 0 {
		return types.OverlayShapeScalar
	}
	if len(req.Groups) > 0 {
		return types.OverlayShapeSeries
	}
	return types.OverlayShapeScalar
}

// requestLabelsDeferred reports whether a Compose slot or chain stage
// Request carries an aggregation with neither a Label nor a Type: its
// output label is the smart default's TYPE_field, which only its
// (post-join) schema decides. Callers resolve defaults first
// (composeSlotAsExecuted, the chain's staged stages), so it is true
// only when that schema is unknown or defaults are off.
func requestLabelsDeferred(req *types.Request) bool {
	for _, a := range req.Aggregations {
		if a != nil && a.Label == "" && a.Type == "" {
			return true
		}
	}
	return false
}

// composeSlotInputSchema returns the schema Compose slot j executes
// over — its cohort's, or the joined one for a joined slot
// (joinedDefaultsSchema) — read through opts.SchemaLoader; nil when it
// cannot be read (no judgement). The runtime's twin is
// Service.requestInputSchema.
func composeSlotInputSchema(requests []*types.Request, opts *PredictOptions) func(j int) *encoding.Schema {
	return func(j int) *encoding.Schema {
		if j < 0 || j >= len(requests) || requests[j] == nil || (requests[j].Cohort == nil && len(requests[j].Union) == 0) {
			return nil
		}
		return joinedDefaultsSchema(requests[j], requestSchemaFor(requests[j], opts), opts)
	}
}

// composeSlotTypedAsExecuted is composeSlotAsExecuted for a slot with
// ANY untyped aggregation, labelled or not: its smart defaults resolved
// against the schema it executes over, so a rule keyed on the scored
// TYPE judges what the runtime scores. req itself when every
// aggregation is typed, defaults are off or the schema does not load.
func composeSlotTypedAsExecuted(req *types.Request, opts *PredictOptions) *types.Request {
	if opts == nil || opts.DisableDefaults {
		return req
	}
	untyped := false
	for _, a := range req.Aggregations {
		if a != nil && a.Type == "" {
			untyped = true
			break
		}
	}
	if !untyped {
		return req
	}
	schema := joinedDefaultsSchema(req, requestSchemaFor(req, opts), opts)
	if schema == nil {
		return req
	}
	return defaultedForValidation(req, schema, opts)
}

// composeSlotAsExecuted is a Compose slot as the runtime executes it
// for label resolution: when an aggregation is untyped and unlabelled,
// a clone with smart defaults resolved against the slot's cohort
// schema, or the joined schema for a joined slot (joinedDefaultsSchema
// — processWithJoin's preflight); otherwise the slot itself. Header and
// schema reads only.
func composeSlotAsExecuted(req *types.Request, opts *PredictOptions) *types.Request {
	if !requestLabelsDeferred(req) || opts == nil || opts.DisableDefaults {
		return req
	}
	schema := joinedDefaultsSchema(req, requestSchemaFor(req, opts), opts)
	if schema == nil {
		return req
	}
	return defaultedForValidation(req, schema, opts)
}

// composeSeriesKeyFields returns the sorted group key columns a SERIES
// slot's Data rows key on (vectors.GroupKeyField of every Groups
// entry) — the column names the runtime row key encodes, in its sorted
// order.
func composeSeriesKeyFields(req *types.Request) []string {
	out := make([]string, 0, len(req.Groups))
	for _, g := range req.Groups {
		if g != nil {
			out = append(out, vectors.GroupKeyField(g.Type, g))
		}
	}
	sort.Strings(out)
	return out
}

// composeStringTuplesEqual reports byte-equality between two string
// slices. Nil and empty slices compare equal — both are the "no axis"
// shape. Order-sensitive, as overlayhost.AxisSchema.Equal.
func composeStringTuplesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// appendComposeSlotPair pushes one SlotPair entry onto the result's
// divergence slice. No-op when result is nil. Centralises the slice
// append so the per-spec validator does not sprinkle the empty
// reference / target normalization across every emission site.
func appendComposeSlotPair(result *ComposeValidationResult, ref, target, reason string) {
	if result == nil {
		return
	}
	result.OverlaysSchemaDivergence = append(result.OverlaysSchemaDivergence, descriptor.SlotPair{
		ReferenceLabel: ref,
		TargetLabel:    target,
		Reason:         reason,
	})
}

// validateComposeSlots runs each slot's runtime-entry checks in the
// runtime's order — the join-count rule (JoinCountRefusal), the
// join-key rule for a join, zones the way the runtime resolves them
// (defaults, then ResolveZones), then the field-reference rule
// (FieldRefRefusals) on the defaulted slot, then weight resolution
// (ResolveWeights) when the references pass, then the Process-predict
// request body (validateRequestBody) — and records each refusal tagged
// with its slot index. Without a SchemaLoader (or for a cohort it
// cannot read) the slot resolves schema-less: the field-independent
// refusals still apply, the field-dependent ones are left to the
// runtime.
//
// It also returns each slot's post-window plan (ComposeSlotPredict.PostWindow,
// index-aligned with req.Requests): the classification its
// field-reference walk made over the batch's fits and the slot's own
// models (schema-free when refused before that walk); nil for a slot
// with no window. The third result is each slot's bound-model catalog
// (index-aligned), the one its walk judged with.
func validateComposeSlots(env *descriptor.Envelope, req *types.ComposedRequest, opts *PredictOptions, loaded *composeLoaded, summaries []descriptor.FitSummary, sweepAxes []string, findings *[]descriptor.LimitFinding, forEach *[]descriptor.ForEachSummary) ([]*types.Request, []*descriptor.PostWindowPlan, []model.Catalog) {
	// The names every slot's ATTR_REG_PREDICT resolves: the runtime's
	// fit pre-pass binds each `fits` entry before any slot runs, over
	// the registered populations, beside the slot's own loaded entries.
	// A sweep-bound fit's sweep_axis() axes are the batch's sweep's.
	// A fit whose regression inherits the instance default weight is
	// weighted (the influence face, model.CheckFitDesign).
	fits := model.WithinCatalog(opts.populations(), composeFitCatalog(req.Fits, summaries).WithSweepAxes(sweepAxes).
		WithDefaultWeight(req.Fits, defaultWeightOf(opts)))
	normalized := make([]*types.Request, len(req.Requests))
	postWindows := make([]*descriptor.PostWindowPlan, len(req.Requests))
	catalogs := make([]model.Catalog, len(req.Requests))
	for i, slot := range req.Requests {
		if slot == nil {
			continue
		}
		catalogs[i] = loadedCatalog(fits, model.RequestRefs(slot), loaded.slot(i))
		validateComposeRequest(env, slot, opts, "request", i, catalogs[i], &normalized[i], &postWindows[i], findings, forEach)
	}
	return normalized, postWindows, catalogs
}

// composeFitCatalog is model.CatalogFromFits with each vector fit's
// member labels filled in from its resolved battery (summaries, the
// validateComposeFits result, index-aligned with fits): the labels the
// runtime's fit captures, so field-reference step 12 aligns a slot's
// params.fit to them (vectors.AlignFit) exactly as the bind does. A
// battery that did not resolve keeps no labels (its fit's own refusal
// is reported, and the slot's alignment is not judged).
func composeFitCatalog(fits []types.FitSpec, summaries []descriptor.FitSummary) model.FitCatalog {
	cat := model.CatalogFromFits(fits)
	for i, f := range fits {
		if i >= len(summaries) {
			continue
		}
		sum, kind := summaries[i].Vector, types.FitKindVector
		if summaries[i].SEM != nil {
			sum, kind = summaries[i].SEM, types.FitKindSEM
		}
		if sum == nil || sum.Labels == nil {
			continue
		}
		if sig, ok := cat[f.Name]; ok && sig.Kind == kind {
			sig.Members = append([]string(nil), sum.Labels...)
			cat[f.Name] = sig
		}
	}
	return cat
}

// composeLoaded is predict's Compose pre-pass result: each fit
// request's and each slot's loaded model and population files,
// index-aligned.
type composeLoaded struct {
	fits  []*model.Loaded
	slots []*model.Loaded
}

func (l *composeLoaded) fit(i int) *model.Loaded {
	if l == nil || i >= len(l.fits) {
		return nil
	}
	return l.fits[i]
}

func (l *composeLoaded) slot(i int) *model.Loaded {
	if l == nil || i >= len(l.slots) {
		return nil
	}
	return l.slots[i]
}

// loadComposeModels is the runtime's Compose pre-pass
// (Service.composeModelsPrepass): model.CheckComposeBatch, then every
// fit request's `models` and `populations` files read, then every
// slot's, each refusal
// located by details.fit / details.request.
func loadComposeModels(req *types.ComposedRequest, opts *PredictOptions) (*composeLoaded, error) {
	if cerr := model.CheckComposeBatch(req.Fits, req.Requests, opts.populations()); cerr != nil {
		return nil, cerr
	}
	out := &composeLoaded{fits: make([]*model.Loaded, len(req.Fits)), slots: make([]*model.Loaded, len(req.Requests))}
	for i, f := range req.Fits {
		if f.Request == nil {
			continue
		}
		files, cerr := opts.loadModelFiles(model.RequestRefs(f.Request))
		if cerr != nil {
			return nil, RefusalAt(cerr, "fit", i)
		}
		out.fits[i] = files
	}
	for k, slot := range req.Requests {
		if slot == nil {
			continue
		}
		files, cerr := opts.loadModelFiles(model.RequestRefs(slot))
		if cerr != nil {
			return nil, RefusalAt(cerr, "request", k)
		}
		out.slots[k] = files
	}
	return out, nil
}

// validateComposeRequest runs one compose-batch request's runtime-entry
// checks (validateComposeSlots' order) and records each refusal located
// under key = idx — details.request for a slot, details.fit for a fit.
// models are the names its ATTR_REG_PREDICT slots resolve (nil: none).
// postWindow (nil: not wanted) receives the request's post-window plan:
// its field-reference walk's, or — refused before the walk, or with no
// schema — classifyPostWindow's over the same models.
// It returns the schema the request executes over (nil when
// unresolvable) and whether every check passed.
func validateComposeRequest(env *descriptor.Envelope, slot *types.Request, opts *PredictOptions, key string, idx int, models model.Catalog, normalized **types.Request, postWindow **descriptor.PostWindowPlan, findings *[]descriptor.LimitFinding, forEach *[]descriptor.ForEachSummary) (*encoding.Schema, bool) {
	// Every windows-first site below reads the slot's catalog (the
	// walk's), as Predict's do.
	if models != nil {
		opts = opts.withModels(models)
	}
	l := opts.instance().Limits()
	// early sets the post-window plan of a request refused before its
	// field-reference walk (classifyPostWindow: the same classifier over
	// what is known — the models, the schema once read).
	early := func(r *types.Request, s *encoding.Schema) {
		if postWindow != nil {
			*postWindow = classifyPostWindow(r, s, opts.instance(), models)
		}
	}
	// The request's Process judges its union first (UnionExecRefusal,
	// right after the slot gate the whole batch already passed), then
	// expands its item for_each.
	if uerr := UnionExecRefusal(slot); uerr != nil {
		early(slot, nil)
		addCodedError(env, RefusalAt(uerr, key, idx))
		return nil, false
	}
	expanded, fan, _, xerr := ExpandRequestItems(slot, l, opts.instance().SweepOptions())
	if xerr != nil {
		early(slot, nil) // not expanded: indexes the slot as written
		located := RefusalAt(xerr, key, idx)
		addCodedError(env, located)
		if f, ok := limitRefusalFinding(located); ok && findings != nil {
			*findings = append(*findings, f)
		}
		return nil, false
	}
	slot = expanded
	if normalized != nil {
		*normalized = slot
	}
	// Its fan-outs join the batch's for_each summary, located at the
	// slot (`requests[i].`) or the fit request (`fits[i].request.`).
	if forEach != nil && len(fan) > 0 {
		prefix := "requests[" + strconv.Itoa(idx) + "]."
		if key == "fit" {
			prefix = "fits[" + strconv.Itoa(idx) + "].request."
		}
		*forEach = append(*forEach, forEachSummariesAt(fan, prefix)...)
	}
	// The request's Process refuses a second JoinSpec before it
	// resolves a zone; Compose locates it like a zone refusal.
	if jerr := JoinCountRefusal(slot); jerr != nil {
		early(slot, nil)
		addCodedError(env, RefusalAt(jerr, key, idx))
		return nil, false
	}
	// Then the matrix-host rule (matrices with joins or a crosstab).
	if merr := mergegate.MatrixRefusal(slot); merr != nil {
		early(slot, nil)
		addCodedError(env, RefusalAt(merr, key, idx))
		return nil, false
	}
	// Then the request's `return` block (ResolveReturn — the pass its
	// Process runs before dispatch).
	if _, rerr := ResolveReturn(slot, opts.instance()); rerr != nil {
		early(slot, nil)
		addCodedError(env, RefusalAt(rerr, key, idx))
		return nil, false
	}
	// A union slot's members merge where its Process opens them (the
	// runtime's openRequestCohort, after the entry passes above):
	// a merge refusal is the slot's, located like any other.
	slotSchema := cohortSchemaFor(slot.Cohort, opts)
	if len(slot.Union) > 0 {
		merged, _, _, uerr := unionRequestSchema(slot, opts)
		if uerr != nil {
			early(slot, nil)
			addCodedError(env, RefusalAt(uerr, key, idx))
			return nil, false
		}
		slotSchema = merged
	}
	schema, keyRefusals := validatorRequestSchema(slot, slotSchema, opts)
	// An explicit metric that fits its vector's kind poorly: a warning
	// located under key = idx (the runtime's Process warns, and under
	// Strict refuses here — before any record is read and before its
	// field references; the root's Strict pass promotes it).
	addMetricUnsuitedAt(env, slot, schema, key, idx)
	// Every FEAT_TARGET_ENCODE: the runtime's Process repeats predict's
	// leakage warning, and under Strict refuses with it (#309).
	addTargetLeakageAt(env, slot, opts.instance(), key, idx)
	if len(keyRefusals) > 0 {
		early(slot, schema)
		for _, ce := range keyRefusals {
			addCodedError(env, RefusalAt(ce, key, idx))
		}
		return schema, false
	}
	if _, err := resolveRequestZones(slot, schema, opts); err != nil {
		early(slot, schema)
		addCodedError(env, RefusalAt(err, key, idx))
		return schema, false
	}
	defaulted := defaultedForValidation(slot, schema, opts)
	if normalized != nil {
		*normalized = defaulted
	}
	refs, pw := fieldRefWalkPlan(defaulted, schema, nil, extensionsFromOpts(opts), opts.instance(), models)
	if schema == nil {
		early(defaulted, nil) // schema-less: the walk judged nothing
	} else if postWindow != nil {
		*postWindow = postWindowDescriptor(defaulted, schema, pw)
	}
	for _, ce := range refs {
		addCodedError(env, RefusalAt(ce, key, idx))
	}
	if len(refs) > 0 {
		return schema, false
	}
	// `return` data columns, right after the field references (the
	// runtime's checkFieldRefs order).
	if cerr := ReturnColumnRefusal(defaulted, schema, opts.instance()); cerr != nil {
		addCodedError(env, RefusalAt(cerr, key, idx))
		return schema, false
	}
	// The request's Process resolves its weights right after its field
	// references pass (ResolveWeights).
	if _, werr := resolveRequestWeights(slot, schema, opts); werr != nil {
		addCodedError(env, RefusalAt(werr, key, idx))
		return schema, false
	}
	// Then the request's limit pre-flight (Service.limitsPreflight,
	// right after its weights): the findings Process predict reports,
	// on the slot cohort's header counts, located under key = idx; a
	// certain one refuses the request there. Schema-less, nothing is
	// judged.
	if schema != nil {
		located, ok := locatedFindingsAt(env, requestFindings(defaulted, schema, opts, requestCounts(slot, opts)), key, idx)
		if findings != nil {
			*findings = append(*findings, located...)
		}
		if !ok {
			return schema, false
		}
	}
	// The attribute constructors run next: ATTR_FORMULA's empty
	// expression (params.expression is not read).
	if ce := formulaExpressionRefusal(slot, opts); ce != nil {
		addCodedError(env, RefusalAt(ce, key, idx))
		return schema, false
	}
	// Then the request body — the operator construction the request's
	// Process runs next: every rule Process predict judges past its entry
	// passes (validateRequestBody), each refusal located under key = idx.
	// Schema-less (no SchemaLoader, or a cohort it cannot read) the body
	// is left to the runtime, as every field-dependent rule above is.
	if schema == nil {
		return schema, true
	}
	return schema, validateRequestBodyAt(env, defaulted, schema, opts, key, idx)
}

// validateRequestBodyAt runs validateRequestBody on one request of a
// multi-request root — a Compose slot or fit request, a chain stage —
// and records each of its errors on env located under key = idx
// (details[key], RefusalAt's convention). req is the defaults-resolved
// request (defaultedForValidation), schema the one it executes over.
// Its warnings are not reported (Compose predict carries no per-slot
// warning surface) and Strict is not applied: no warning becomes a
// refusal here. It reports whether the body passed.
func validateRequestBodyAt(env *descriptor.Envelope, req *types.Request, schema *encoding.Schema, opts *PredictOptions, key string, idx int) bool {
	bodyOpts := PredictOptions{}
	if opts != nil {
		bodyOpts = *opts
	}
	bodyOpts.Strict = false
	scratch := descriptor.NewEnvelope(nil)
	validateRequestBody(scratch, req, schema, &bodyOpts, nil)
	for _, e := range scratch.Errors {
		details := make(map[string]any, len(e.Details)+1)
		for k, v := range e.Details {
			details[k] = v
		}
		details[key] = idx
		env.AddError(e.Code, e.Message, details)
	}
	return len(scratch.Errors) == 0
}

// validateComposeFits is the fit half of PredictCompose, run once the
// structural rules (model.CheckFits) passed: each fit request gets the
// slot checks (validateComposeRequest, details.fit) and then, for a
// regression fit, predict's regression rules over the schema it executes
// over, located the same way. It returns the static per-fit summary in
// declaration order (nil without fits): a regression fit's name,
// regression type, target, the predictors as written and the cohort; a
// vector fit's name, cohort and battery (vectorFitSummary).
func validateComposeFits(env *descriptor.Envelope, fits []types.FitSpec, opts *PredictOptions, loaded *composeLoaded, findings *[]descriptor.LimitFinding, forEach *[]descriptor.ForEachSummary) []descriptor.FitSummary {
	if len(fits) == 0 {
		return nil
	}
	out := make([]descriptor.FitSummary, len(fits))
	for i, f := range fits {
		req := model.FitRequest(f)
		kind := model.FitKindOf(req)
		vector := kind == types.FitKindVector || kind == types.FitKindSEM
		out[i] = descriptor.FitSummary{Name: f.Name}
		switch kind {
		case types.FitKindSEM:
			out[i].SEM = &descriptor.VectorFitSummary{Operator: vectorFitOperator(req)}
		case types.FitKindVector:
			out[i].Vector = &descriptor.VectorFitSummary{Operator: vectorFitOperator(req)}
		default:
			reg := req.Regressions[0]
			out[i].Type, out[i].Target = reg.Type, reg.Target
			out[i].Predictors = append([]string{}, reg.Predictors...)
		}
		if req.Cohort != nil {
			out[i].Cohort = cohortPathFor(req.Cohort)
		}
		if f.FromSweep != nil {
			// A sweep-bound fit's request is a sweep slot's rows and
			// regression (model.SweepFitRequest): the sweep slots are
			// judged themselves, so it is not judged twice.
			out[i].FromSweep = &types.FitFromSweep{Regression: f.FromSweep.Regression}
			continue
		}
		// A fit request runs before the batch binds anything: it sees
		// only the registered populations and its own loaded entries.
		fitModels := loadedCatalog(opts.populations(), model.RequestRefs(req), loaded.fit(i))
		schema, ok := validateComposeRequest(env, req, opts, "fit", i, fitModels, nil, nil, findings, forEach)
		if !ok || schema == nil {
			continue
		}
		// The request body (validateComposeRequest's last pass) judged
		// the regression rules too.
		if vector {
			sum := out[i].Vector
			if sum == nil {
				sum = out[i].SEM
			}
			sum.Labels, sum.Members = vectorFitAxis(req, schema, opts, fitModels)
		}
	}
	return out
}

// vectorFitOperator is a vector fit request's battery type: its one
// matrix's, else its one fitted attribute's (model.VectorBatteries).
func vectorFitOperator(req *types.Request) string {
	if len(req.Matrices) == 1 {
		return string(req.Matrices[0].Type)
	}
	for _, a := range req.Attributes {
		if a != nil && model.IsVectorFitAttribute(a.Type) {
			return string(a.Type)
		}
	}
	return ""
}

// vectorFitAxis resolves a vector fit request's battery against schema
// and returns the labels a consuming slot aligns to and the member
// columns, in axis order — what the runtime captures (a matrix's
// FitLabels / Columns; a fitted attribute's FittedLabels / members). Nil
// when the battery does not resolve (the walk already refused it).
// models is the fit request's catalog (the walk's).
func vectorFitAxis(req *types.Request, schema *encoding.Schema, opts *PredictOptions, models model.Catalog) (labels, members []string) {
	if len(req.Matrices) == 1 {
		mats, err := resolveMatricesFor(req, schema, nil, opts.instance(), models)
		if err != nil || len(mats) != 1 {
			return nil, nil
		}
		return mats[0].FitLabels(), append([]string(nil), mats[0].Columns()...)
	}
	inputs, err := vectors.ResolveAttributes(req, schema, opts.classifier(models), func(t types.AttributeType) types.AttributeType {
		return opRoute(opts.instance(), t)
	}, nil)
	if err != nil {
		return nil, nil
	}
	for i, a := range req.Attributes {
		if a == nil || !model.IsVectorFitAttribute(a.Type) || i >= len(inputs) || !inputs[i].Has() {
			continue
		}
		m := inputs[i].Members
		l, lerr := vectors.FittedLabels("", a.Type, a.Params, m)
		if lerr != nil {
			return nil, nil
		}
		return l, append([]string(nil), m.Members...)
	}
	return nil, nil
}

// composeFormulaBuiltinRefusal is PULSE_OVERLAY_FORMULA_INVALID_IDENT
// for a Compose-host OVERLAY_FORMULA whose Params["formula"] calls a
// reserved built-in outside the overlay scalar-maths subset (the first
// such callee, internal/exprident.FirstCallee with
// exprenv.OverlayRefused — the runtime compile's own rule). nil
// for any other kind, a missing / non-string / unparsable formula (the
// parse error surfaces elsewhere) or a formula calling none. route is
// the instance's route of spec.Kind.
func composeFormulaBuiltinRefusal(spec *types.ComposeOverlaySpec, specIdx int, route types.OverlayKind) *errors.CodedError {
	if route != types.OverlayKindFormula {
		return nil
	}
	formula, _ := spec.Params["formula"].(string)
	return formulaident.BuiltinRefusal(spec.Kind, formula, specIdx)
}

// composeFormulaTotalRefusal is PULSE_FORMULA_TOTAL_SITE for a
// Compose-host OVERLAY_FORMULA whose Params["formula"] calls total()
// (internal/totalcall.Refusal at the OVERLAY_FORMULA site), details
// carrying the spec index and authored kind beside the refusal's own.
// nil for any other kind, a missing or non-string formula, or a formula
// without total(). route is the instance's route of spec.Kind.
func composeFormulaTotalRefusal(spec *types.ComposeOverlaySpec, specIdx int, route types.OverlayKind) *errors.CodedError {
	if route != types.OverlayKindFormula {
		return nil
	}
	formula, _ := spec.Params["formula"].(string)
	cerr := totalcall.Refusal(formula, string(types.OverlayKindFormula))
	if cerr == nil {
		return nil
	}
	details := map[string]any{"index": specIdx, "kind": string(spec.Kind)}
	for k, v := range cerr.Details {
		details[k] = v
	}
	return errors.NewCodedErrorWithDetails(cerr.Code, cerr.Message, details)
}

// defaultWeightOf is opts' instance default weight
// (pulse.Options.DefaultWeight), nil for none or no opts.
func defaultWeightOf(opts *PredictOptions) *types.WeightSpec {
	if opts == nil {
		return nil
	}
	return opts.DefaultWeight
}
