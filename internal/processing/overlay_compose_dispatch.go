package processing

import (
	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/overlayhost"
	"github.com/frankbardon/pulse/internal/paramread"
	"github.com/frankbardon/pulse/internal/seriesfield"
	"github.com/frankbardon/pulse/internal/seriespartition"
	"github.com/frankbardon/pulse/internal/totalcall"
	"github.com/frankbardon/pulse/types"
)

// COMPOSE-host overlay fold engine — runtime side of the Compose-only
// overlay catalog.
//
// Structural chassis for the Compose-only overlay kinds. The
// MATRIX-host overlay path
// (`overlay.go`) folds against a crosstab; the SERIES-host overlay
// path (`overlay_series.go`) folds against a grouped Process result;
// the FACET-host overlay path (`overlay_facet_dispatch.go`) folds
// against a finalised `*types.FacetResult`; the CHAIN-host overlay
// path (`overlay_chain_dispatch.go`) folds against a chain of stage
// responses. This file is its parallel for a COMPOSE host — an
// already-finalised list of per-slot `*types.Response` objects from a
// ComposedRequest, with an optional `Label → Index` lookup for
// resolving `ComposeOverlaySpec.Reference` and per-target labels.
//
// What this file lands:
//
//   - composeOverlayHandler is the per-kind execution signature for
//     the COMPOSE host path. Handlers receive the spec, the reference
//     slot's response (resolved via spec.Reference), the per-target
//     slot responses (resolved via spec.Targets), and the parallel
//     index pair so warnings can reference the originating slot by
//     index.
//
//   - composeOverlayHandlers is the per-kind dispatch table for the
//     Compose-only kinds. Adding a kind here wires it into the runtime
//     fold.
//
//   - ApplyComposeOverlays walks the spec list in matching order,
//     resolves each spec's Reference + Targets via the Label resolver,
//     dispatches each via composeOverlayHandlers (falling back to the
//     stub for genuinely unknown kinds), and returns the OverlayLayers
//     in spec order (one per spec; one per target for a panel or
//     fan-out kind, overlayhost.ComposeLayerCount) plus a flat
//     warnings slice.
//
// Service-side wiring: post-slot-barrier overlay fold (all slots succeeded).
// The `internal/service.Compose` /
// `internal/service.ComposeParallel` orchestrators call `ApplyComposeOverlays`
// at the post-slot-barrier — once every slot has produced a finalised
// `*Response` the cross-slot fold runs over the already-materialised
// responses. The fold operates EXCLUSIVELY on `*Response` objects; no
// record re-traversal. Per-slot `Responses[i].Overlays` (populated
// via the per-Request `Request.Overlays` slot) is left UNTOUCHED by
// this barrier.
//
// Failure handling: when any slot fails the orchestrator SKIPS the
// overlay fold entirely — no `ApplyComposeOverlays` call, no partial
// emission — under fail-fast and under `ComposeOptions.CollectErrors`
// alike (both return `(nil, error)`). A nil entry in the responses
// slice is therefore a defensive guard, not a production state.
//
// Structural invariants:
//
//   - This file MUST NOT import internal/service/ or descriptor/. Runtime
//     overlay execution stays inside internal/processing/ alongside overlay.go
//     and overlay_series.go.
//   - No fmt.Sprintf in any JSON-bearing path. Warning messages are
//     built with string concatenation so envelope output stays grep-
//     clean against the structural defense ban (CLAUDE.md "Output
//     Format Contract").

// composeOverlayHandler is the per-kind execution signature for the
// COMPOSE host path. Handlers receive the request spec, the reference
// slot's *Response (resolved via spec.Reference), the per-target slot
// *Response slice (resolved via spec.Targets — single-target kinds
// consume targets[0], multi-target kinds walk the full slice), and the
// parallel resolved-index slice so warnings can reference the
// originating slot by index. They return a fully-shaped OverlayLayer
// (Name + Kind + Scope + Payload + optional Summary) plus a slice of
// warnings for any per-slot degeneracies (zero reference value, shape
// divergence, missing target slot).
//
// Signature parity with the MATRIX (overlayHandler) / SERIES
// (seriesOverlayHandler) / FACET (facetOverlayHandler) / CHAIN
// (chainOverlayHandler) paths is intentional — the host parameters
// change but the `(OverlayLayer, []types.OverlayWarning, error)` return
// shape stays uniform so the orchestrator-side promotion logic looks
// the same on every host.
type composeOverlayHandler func(spec *types.ComposeOverlaySpec, reference *types.Response, targets []*types.Response, refIdx int, targetIdxs []int) (types.OverlayLayer, []types.OverlayWarning, error)

// composeOverlayMultiLayerHandler is the per-kind execution signature
// for COMPOSE-only kinds that emit MULTIPLE OverlayLayer entries per
// ComposeOverlaySpec. Parallel surface to composeOverlayHandler — same
// resolution / gates / dispatch contract, but the return slot widens
// to `[]types.OverlayLayer` so a single spec can produce N layers in
// the parent ComposedResponse.Overlays slice.
//
// First consumer: OVERLAY_PANEL_INDEX_VS_REF — the
// multi-reference descriptive twin of OVERLAY_PROP_Z_PANEL. The
// PANEL_INDEX_VS_REF authoring shape names N target slots against one
// shared reference slot and the chassis emits one OverlayLayer per
// target. Renderers consume the returned slice as a panel: every
// emitted layer shares the reference slot's coord space (matrix host)
// or group key set (series host) so the panel lays on one canvas.
//
// Dispatch precedence: the chassis checks the multi-layer table FIRST,
// then the single-layer table, then the stub fallback. Adding a kind
// to the multi-layer table opts that kind out of the single-layer
// path; the two tables are mutually exclusive per kind.
//
// Signature parity with composeOverlayHandler is intentional — every
// COMPOSE-only kind sees the same (spec, refResp, targetResps,
// refIdx, targetIdxs) input shape regardless of how many layers it
// emits. The chassis is the only place that branches on the table.
//
// The third result is each warning's layer offset inside the returned
// layers (parallel to the warnings), so the dispatcher routes a warning
// to its own target's layer.
type composeOverlayMultiLayerHandler func(spec *types.ComposeOverlaySpec, reference *types.Response, targets []*types.Response, refIdx int, targetIdxs []int) ([]types.OverlayLayer, []types.OverlayWarning, []int, error)

// composeOverlayHandlers is the per-kind dispatch table for the
// COMPOSE host path. Unregistered kinds fall through to
// `applyComposeStub` (a defensive no-arithmetic layer used as a
// genuine-unknown safety net).
//
// Tests register synthetic handlers by writing into this map and using
// `t.Cleanup` to restore the prior state — the test stub pattern
// documented alongside internal/processing/overlay_series.go's analogous table.
// The dispatch is intentionally not hidden behind a registration
// function: keeping the table as a plain package-level map lets the
// test infra swap entries without touching production-only code paths.
//
// Adding a new COMPOSE OverlayKind: declare the constant + streamability
// row (types/overlay.go + types/overlay_streamability.go), add the
// runtime handler in this package, and add the dispatch entry here.
var composeOverlayHandlers = map[types.OverlayKind]composeOverlayHandler{
	types.OverlayKindPropZPanel: applyPropZPanel,
	types.OverlayKindFormula:    applyComposeFormula,
}

// composeCellTypedHandlers overrides the multi-layer fan-out entries of
// the moment cell kinds when the dispatcher holds the authored slot
// requests: each target's layer also receives the reference slot's and
// THAT target slot's crosstab cell type (composeCellTypes), so an
// AGG_VARIANCE / AGG_STDDEV cell's population variance is read as the
// sample variance (E4-S4) on every target, not only the first. The
// composeOverlayMultiLayerHandlers entries (zero cell types) serve the
// bare handler-signature path.
var composeCellTypedHandlers = map[types.OverlayKind]func(spec *types.ComposeOverlaySpec, reference *types.Response, targets []*types.Response, refIdx int, targetIdxs []int, cellTypes composeSlotCellTypes) (types.OverlayLayer, []types.OverlayWarning, error){
	types.OverlayKindTCell: applyTCellWith,
	types.OverlayKindZCell: applyZCellWith,
}

// composeOverlayMultiLayerHandlers is the per-kind dispatch table for
// COMPOSE-only kinds that emit MULTIPLE OverlayLayer entries per spec.
// Mutually exclusive with composeOverlayHandlers — a kind appears in
// exactly one table. The chassis checks this table FIRST in the
// per-spec dispatch loop; on a hit it appends every emitted layer to
// the parent layers slice in spec order then target order.
//
// First entry: OVERLAY_PANEL_INDEX_VS_REF. The handler emits
// `len(spec.Targets)` layers, each one mathematically equivalent to
// the single-target OVERLAY_INDEX_VS_REF output for that
// (reference, target[i]) pair. Layer naming convention:
// `<spec.Name>__<target_label>` per the kind's catalog entry.
//
// The fan-out kinds (overlayhost.ComposeFanOutKind, U66 #443) follow:
// one layer per target, each the single-target handler's output for
// its pair, named the spec's Name for one target (byte-identical to the
// single-target layer) and `<name>__<target_label>` for two or more
// (composeFanOut). TestComposeFanOutKinds_MatchMultiLayerTable pins the
// table to overlayhost.ComposeMultiLayerKind.
var composeOverlayMultiLayerHandlers = map[types.OverlayKind]composeOverlayMultiLayerHandler{
	types.OverlayKindPanelIndexVsRef: applyPanelIndexVsRefLayers,
	types.OverlayKindIndexVsRef:      composeFanOut(applyIndexVsRef),
	types.OverlayKindDeltaVsRef:      composeFanOut(applyDeltaVsRef),
	types.OverlayKindTVsRef:          composeFanOut(applyTVsRef),
	types.OverlayKindZVsRef:          composeFanOut(applyZVsRef),
	types.OverlayKindTCell:           composeFanOut(applyTCell),
	types.OverlayKindZCell:           composeFanOut(applyZCell),
	types.OverlayKindPropZCell:       composeFanOut(applyPropZCell),
	types.OverlayKindChiSqVsRef:      composeFanOut(applyChiSqVsRef),
	types.OverlayKindRank:            composeFanOut(applyRank),
}

// ApplyComposeOverlays executes every spec in specs against the
// already-finalised per-slot responses and returns one OverlayLayer
// per spec in matching order — one per target, in target order, for a
// panel or fan-out kind (overlayhost.ComposeLayerCount) — plus a flat
// warning slice. Returns
// (nil, nil, nil) when specs is empty so the service-side Compose /
// ComposeParallel post-slot-barrier call site can call
// ApplyComposeOverlays unconditionally — mirrors the MATRIX /
// SERIES / FACET / CHAIN short-circuit contract.
//
// `responses` is the ordered list of per-slot *Response objects in the
// same order as the originating `ComposedRequest.Requests` slice; nil
// entries (a defensive guard; production never passes a failed slot)
// are treated as absent.
// `labels` is the parallel ordered list of per-slot `Request.Label`
// values (after applyComposeLabelDefaults has filled empty slots with
// `request_<index+1>`) — the resolver uses it to build the
// `Label → Index` lookup table for `Reference` / `Targets` resolution.
//
// Resolution policy:
//
//   - Reference is REQUIRED on every spec. Empty Reference (or a
//     Reference that does not resolve to any label in `labels`) fires
//     a coded error carrying errors.PULSE_OVERLAY_REFERENCE_UNKNOWN
//     via processing.LookupReference.
//   - Targets is REQUIRED to have at least one entry. Empty Targets
//     fires PULSE_OVERLAY_TARGET_UNKNOWN.
//   - A target label that does not resolve to any label in `labels`
//     OR resolves to a nil slot (the defensive nil guard) fires
//     PULSE_OVERLAY_TARGET_UNKNOWN via processing.LookupTarget.
//
// Defense in depth: the internal/descriptor.ValidateCompose gate
// rejects bad references / unknown kinds at predict time, so a
// missing dispatch entry should rarely reach the
// runtime in practice; nonetheless ApplyComposeOverlays guards
// against missing slot labels and returns a CodedError whose details
// carry the appropriate canonical code so the orchestrator surfaces
// the same failure mode predict would have flagged.
//
// Stub fallback: kinds without a registered handler route through
// `applyComposeStub`, which emits a zero-payload OverlayLayer that
// inherits the reference slot's host shape. The stub emits no
// warnings and no per-coordinate values. Every catalog kind Compose
// runs has a handler (OVERLAY_FORMULA since U46 E4-S15), so only a
// kind outside the catalog — an embedder kind — reaches it.
func ApplyComposeOverlays(specs []types.ComposeOverlaySpec, responses []*types.Response, labels []string) ([]types.OverlayLayer, []types.OverlayWarning, error) {
	return ApplyComposeOverlaysWithRequests(specs, responses, labels, nil, nil)
}

// ApplyComposeOverlaysWithRequests is ApplyComposeOverlays with the
// AUTHORED per-slot requests and the embedder's extension registry in
// reach. `requests` parallels `responses` (ComposedRequest.Requests
// order, nil holes tolerated); both extra arguments may be nil.
//
// It exists because one COMPOSE-host gate cannot be answered from
// responses alone. The panel's within-prefix slab gate turns on the
// declared GROUPER TYPE of each slot's Crosstab.Rows, and a
// materialised MatrixPayload records its row KEYS but never the
// grouper that produced them — so a fan-out row axis is invisible
// downstream of execution. See overlay_compose_partition.go.
//
// Additive rather than a signature change on ApplyComposeOverlays:
// that entry point shipped, and an embedder driving the fold by hand
// keeps working. The cost of the nil-requests call is that the panel
// slab gate cannot run — the same documented bypass
// ApplyOverlaysWithExtensions carries, and for the same reason. The
// service-side fold (service.(*Service).applyComposeOverlays) calls
// THIS entry point, so every request that reaches Pulse through
// pulse.Compose / pulse.ComposeParallel is gated.
func ApplyComposeOverlaysWithRequests(specs []types.ComposeOverlaySpec, responses []*types.Response, labels []string, requests []*types.Request, exts *ExtensionRegistry) ([]types.OverlayLayer, []types.OverlayWarning, error) {
	return ApplyComposeOverlaysWithSchemas(specs, responses, labels, requests, nil, exts)
}

// ApplyComposeOverlaysWithSchemas is ApplyComposeOverlaysWithRequests
// with each slot's input schema in reach: slotSchema(j) (nil: none) is
// the schema requests[j] executes over (its cohort's, or the joined
// one), called only when a series kind's params.field names an
// expanded element column "<label>[<element label>]" of an expanding
// array-valued aggregation, so that column resolves against the slot's
// members — the reading predict-compose makes over the same schema
// (vectors.AggregationColumns). Without it such a name resolves when
// the slot carries its element labels inline, else syntactically.
// service.(*Service).applyComposeOverlays calls it through
// ApplyComposeOverlaysRouted.
func ApplyComposeOverlaysWithSchemas(specs []types.ComposeOverlaySpec, responses []*types.Response, labels []string, requests []*types.Request, slotSchema func(j int) *encoding.Schema, exts *ExtensionRegistry) ([]types.OverlayLayer, []types.OverlayWarning, error) {
	layers, warnings, _, err := ApplyComposeOverlaysRouted(specs, responses, labels, requests, slotSchema, exts)
	return layers, warnings, err
}

// ApplyComposeOverlaysRouted is ApplyComposeOverlaysWithSchemas plus,
// parallel to the warnings, the position in the returned layers of the
// layer each warning belongs to. A spec may emit several layers (the
// panel and fan-out kinds: one per target), so a warning's
// Details["overlay_index"] — its SPEC's index — no longer names its
// layer once an earlier spec fanned out, nor which target layer of a
// multi-layer spec raised it. service.(*Service).applyComposeOverlays
// routes each warning by it (distributeComposeWarnings).
func ApplyComposeOverlaysRouted(specs []types.ComposeOverlaySpec, responses []*types.Response, labels []string, requests []*types.Request, slotSchema func(j int) *encoding.Schema, exts *ExtensionRegistry) ([]types.OverlayLayer, []types.OverlayWarning, []int, error) {
	if len(specs) == 0 {
		return nil, nil, nil, nil
	}
	workOverlayLayerRuns.Add(int64(len(specs)))
	// Build the per-slot lookup map ONCE per barrier entry via the
	// canonical resolver. The chassis adapter builds a synthetic
	// *types.ComposedRequest from the parallel labels slice so the
	// resolver's pure surface stays the single source of truth for
	// slot-label → *Response binding.
	byLabel, byIndex, err := resolveComposeSlotsFromLabels(labels, responses)
	if err != nil {
		return nil, nil, nil, err
	}
	layers := make([]types.OverlayLayer, 0, len(specs))
	var (
		warnings []types.OverlayWarning
		at       []int // at[w]: warnings[w]'s position in layers
	)
	for i := range specs {
		spec := &specs[i]
		// Every kind-keyed decision below takes the route: a kind the
		// instance feature set hides routes as never registered.
		route := exts.overlayRoute(spec.Kind)
		// Every layer this spec emits is stamped with its spec index,
		// resolved name and target (overlayhost.StampComposeLayers) on
		// each exit that appends one.
		start := len(layers)
		// A route naming no catalog, Compose-table or extension kind —
		// a never-registered kind, or one the instance feature set
		// hides — is refused first with the unknown-kind refusal
		// predict-compose raises at its Gate 0. It once fell through to
		// the stub and answered an empty layer.
		ext := exts.extensionOverlay(route)
		if cerr := overlayhost.ComposeKindUnknownRefusal(spec.Kind, route, ext != nil || composeTableKind(route), i, exts.overlayCandidates); cerr != nil {
			return nil, nil, nil, cerr
		}
		// A catalog kind that does not run on ComposedRequest.Overlays
		// (a Process, whole-chain or FACET kind) is refused first — the
		// shared wrong-slot refusal predict-compose raises right after
		// its unknown-kind gate. It once fell through to the stub and
		// answered an empty layer.
		if cerr := overlayhost.Refusal(overlayhost.Compose, spec.Kind, route, i); cerr != nil {
			return nil, nil, nil, cerr
		}
		// An extension kind is judged by its declaration at the same
		// point — the rule predict-compose raises
		// (overlayhost.ExtensionComposeRefusal): a Compose handler,
		// Scope, Level / Within, then its ValidateCompose hook. Every
		// slot gate below then holds it like any Compose kind.
		if ext != nil {
			if cerr := overlayhost.ExtensionComposeRefusal(&ext.Decl, spec, i); cerr != nil {
				return nil, nil, nil, cerr
			}
		}
		// total() is ATTR_FORMULA's alone: a Compose-host
		// OVERLAY_FORMULA calling it is PULSE_FORMULA_TOTAL_SITE, refused
		// before reference resolution — the order predict-compose
		// (descriptor.composeFormulaTotalRefusal) refuses it in.
		if route == types.OverlayKindFormula {
			fv, _ := paramread.Get(paramread.Overlay, string(spec.Kind), spec.Params, "formula")
			formula, _ := fv.(string)
			if cerr := totalcall.Refusal(formula, string(types.OverlayKindFormula)); cerr != nil {
				details := map[string]any{"index": i, "kind": string(spec.Kind)}
				for k, v := range cerr.Details {
					details[k] = v
				}
				return nil, nil, nil, errors.NewCodedErrorWithDetails(cerr.Code, cerr.Message, details)
			}
			// A vector built-in is refused here too, at the point
			// predict-compose (descriptor.composeFormulaBuiltinRefusal)
			// refuses it: a host whose shape never compiles the formula
			// would otherwise answer an empty layer.
			if cerr := composeOverlayBuiltinRefusal(spec, formula, i); cerr != nil {
				return nil, nil, nil, cerr
			}
		}
		// OVERLAY_CHISQ_VS_REF's params.reference_kind is "fixed" or
		// "sample" (#791), refused before reference resolution — the
		// point predict-compose (validateComposeOverlaySpec, gate 0d)
		// refuses it at, same code and details.
		if route == types.OverlayKindChiSqVsRef {
			if _, cerr := overlayhost.ChiSqVsRefReferenceKind(spec, i); cerr != nil {
				return nil, nil, nil, cerr
			}
		}
		// Reference, then targets, must name a slot — the shared label
		// rule predict-compose raises (overlayhost.ComposeSlotRefusals),
		// same code, message and details; a spec with no Targets is
		// refused there. LookupReference / LookupTarget then own only
		// the failed-slot (nil response) hole.
		if rs := overlayhost.ComposeSlotRefusals(spec, i, func(label string) bool { _, ok := byLabel[label]; return ok }); len(rs) > 0 {
			return nil, nil, nil, rs[0]
		}
		refResp, err := LookupReference(byLabel, spec.Reference, i)
		if err != nil {
			return nil, nil, nil, err
		}
		refIdx := byIndex[spec.Reference]
		targetIdxs := make([]int, 0, len(spec.Targets))
		targetResps := make([]*types.Response, 0, len(spec.Targets))
		for tIdx, label := range spec.Targets {
			tResp, err := LookupTarget(byLabel, label, i, tIdx)
			if err != nil {
				return nil, nil, nil, err
			}
			targetIdxs = append(targetIdxs, byIndex[label])
			targetResps = append(targetResps, tResp)
		}
		// A fan-out kind emits one layer per target, capped by
		// MaxPanelTargets — the shared rule predict-compose raises at
		// its Gate 3 (overlayhost.ComposeFanOutCapRefusal), judged
		// before any slot gate reads a row.
		if cerr := overlayhost.ComposeFanOutCapRefusal(spec, route, i); cerr != nil {
			return nil, nil, nil, cerr
		}
		// Panel within-prefix slab partition gate — the RUNTIME twin
		// of descriptor.validateOverlayPanel's arm, under the same
		// code and the same words. It runs here, at the dispatcher,
		// because the offending fact is the authored row-axis GROUPER
		// TYPE, which neither the handler signature nor any
		// materialised *Response carries.
		//
		// Ordered to mirror the predict arm: after reference / target
		// label resolution (Gate 1 + 2) and BEFORE the shape and
		// schema walk (Gate 4), which is where predict's params gate
		// sits. The gate declines whenever an earlier refusal is due
		// — over-cap, undecodable params, unknown n_source — so the
		// handler keeps ownership of those diagnostics and the cap
		// keeps firing first.
		if err := checkPanelSlabPartition(spec, i, refIdx, targetIdxs, requests, exts); err != nil {
			return nil, nil, nil, err
		}
		// SERIES slots narrow to their group columns plus the scored
		// aggregation (params.field, else Aggregations[0]) BEFORE any
		// gate reads a Data row, so a multi-aggregation slot keys on its
		// groups alone. The field refusal sits where predict-compose
		// raises it: after label resolution, before the key-set gate.
		fieldExt := exts.fieldHonours(overlayhost.Compose)
		refResp, targetResps, err = projectComposeSeriesSlots(spec, route, i, refResp, refIdx, targetResps, targetIdxs, requests, slotSchema, exts.AggregationKinds(), fieldExt)
		if err != nil {
			return nil, nil, nil, err
		}
		// A per-partition SERIES kind (OVERLAY_FORMULA) reads its host
		// slot's params.partition_by right after the field rule — the
		// shared seriespartition.ComposeHostDepth predict-compose raises
		// at the same point (U66 #438).
		var part composeSeriesPartition
		if seriespartition.AppliesCompose(route) && len(targetIdxs) > 0 {
			host := requestAt(requests, targetIdxs[0])
			depth, perr := seriespartition.ComposeHostDepth(host, spec, i)
			if perr != nil {
				return nil, nil, nil, perr
			}
			if depth > 0 {
				part = composeSeriesPartition{cols: seriespartition.KeyColumns(host.Groups), depth: depth}
			}
		}
		// Both this gate and the key-set alignment below judge each
		// slot's host SHAPE by its authored Request (authoredSlotShapes)
		// — the shape predict-compose reads — so an ungrouped slot,
		// whose one aggregate row still sits in Data, is SCALAR and a
		// grouped slot paired with it is
		// PULSE_OVERLAY_SLOT_SHAPE_DIVERGENT, not a key-set divergence.
		shapes := authoredSlotShapes(refResp, targetResps, refIdx, targetIdxs, requests)
		// Strict structural schema match across slots. Runs AFTER label
		// resolution and BEFORE the key-set alignment and the per-kind
		// handler — the order predict-compose's Gate 4 judges in. Three
		// orthogonal gates fire from the same entry point:
		// PULSE_OVERLAY_SLOT_SHAPE_DIVERGENT (reference vs target host
		// shape disagrees), PULSE_OVERLAY_SLOT_NOT_CROSSTAB (spec.Kind
		// requires MATRIX but a slot is non-MATRIX — gated by
		// `kindRequiresMatrix`), and PULSE_OVERLAY_SCHEMA_DIVERGENT
		// (per-axis grouper-kind tuples, or cell shapes, disagree across
		// slots).
		if err := checkSlotShapeAndSchemaShaped(refResp, targetResps, shapes, *spec, route, i); err != nil {
			return nil, nil, nil, err
		}
		// A two-sample vs-ref kind's measure rule (U66 #444): after the
		// shape gates, before the key-set gate — where predict-compose's
		// gate 2e judges it (it stands aside on a mixed-shape spec). A
		// moment-carrying slot's rows then carry its components' legs.
		refResp, targetResps, err = applyComposeVsRefMeasure(spec, route, i, refResp, refIdx, targetResps, targetIdxs, requests, slotSchema, exts.AggregationKinds())
		if err != nil {
			return nil, nil, nil, err
		}
		// Strict cross-Request key-set alignment. Runs AFTER the
		// structural schema match (two slots whose grouper kinds differ
		// are PULSE_OVERLAY_SCHEMA_DIVERGENT, the refusal predict-compose
		// raises from the requests alone, even when their keys differ
		// too) and BEFORE the per-kind handler dispatches. Dict-drift
		// fires AFTER this one.
		if err := checkKeySetAlignmentShaped(refResp, targetResps, shapes, *spec, i); err != nil {
			return nil, nil, nil, err
		}
		// Categorical dictionary-prefix drift probe. Runs ONLY when
		// the caller opted into the byte-equal fast path via
		// ComposeOverlaySpec.Options.DictPrefixFast = true. Default
		// behaviour (Options == nil OR DictPrefixFast == false) is the
		// SAFE by-label join — every cell / group key compares via its
		// decoded label string regardless of underlying categorical
		// index assignment, so dictionary reordering is tolerated. The
		// fast path opts into direct-index comparison; we fail loud
		// with PULSE_OVERLAY_DICT_PREFIX_DRIFT when any slot
		// dictionary diverges. See internal/processing/compose_overlay_dictprobe.go
		// for the probe scope.
		if spec.Options != nil && spec.Options.DictPrefixFast {
			if err := checkDictPrefixEquality(refResp, targetResps, *spec, i); err != nil {
				return nil, nil, nil, err
			}
		}
		// An extension kind's handler reads the resolved slots through
		// read-only views of each one's judged shape; its warnings route
		// to its own OverlayLayer.Warnings like a built-in's.
		if ext != nil {
			// A kind declaring HonoursField scores each SERIES slot on the
			// aggregation params.field names — resolved above, so no
			// refusal remains; any other kind on Aggregations[0] (U66 #713).
			scoredAt := func(label string, idx int) seriesfield.Scored {
				if !seriesfield.AppliesComposeWith(route, fieldExt) {
					return seriesfield.Scored{}
				}
				sc, _ := composeSeriesScored(spec, route, i, label, idx, requests, composeSlotColumns(requests, slotSchema, exts.AggregationKinds()), fieldExt)
				return sc
			}
			host := &ExtensionComposeHost{
				Reference: extensionComposeSlot(spec.Reference, refIdx, shapes.ref, refResp, requestAt(requests, refIdx), scoredAt(spec.Reference, refIdx)),
				Targets:   make([]*ExtensionComposeSlot, len(targetResps)),
			}
			for t := range targetResps {
				host.Targets[t] = extensionComposeSlot(spec.Targets[t], targetIdxs[t], shapes.targets[t], targetResps[t], requestAt(requests, targetIdxs[t]), scoredAt(spec.Targets[t], targetIdxs[t]))
			}
			layer, ws, err := applyExtensionOverlayCompose(ext, spec, host, i)
			if err != nil {
				return nil, nil, nil, err
			}
			for range ws {
				at = append(at, len(layers))
			}
			layers = append(layers, layer)
			overlayhost.StampComposeLayers(layers[start:], spec, route, i)
			warnings = append(warnings, stampOverlayIndex(ws, i)...)
			continue
		}
		// OVERLAY_FORMULA reads each slot's AUTHORED shape and the
		// instance's ExprFunctions, which the handler signature carries
		// neither of: dispatch it here (its table entry serves the bare
		// handler-signature path). Its identifier gate is the one
		// predict-compose raises (formulaident.ComposeRefusal).
		if route == types.OverlayKindFormula {
			layer, _, err := applyComposeFormulaWith(spec, i, shapes, refResp, targetResps, exts, part)
			if err != nil {
				return nil, nil, nil, err
			}
			layers = append(layers, layer)
			overlayhost.StampComposeLayers(layers[start:], spec, route, i)
			continue
		}
		// Multi-layer dispatch runs FIRST — kinds in this table
		// emit N layers per spec (one per target). The single-layer
		// dispatch below is the historical default; the two tables are
		// mutually exclusive per kind.
		if mhandler, ok := composeOverlayMultiLayerHandlers[route]; ok {
			// The moment cell kinds read each slot's authored cell type,
			// which no *Response carries: each target's layer gets the
			// reference's and its OWN target's (composeCellTypes).
			if cellHandler, typed := composeCellTypedHandlers[route]; typed {
				mhandler = composeFanOut(func(spec *types.ComposeOverlaySpec, reference *types.Response, targets []*types.Response, refIdx int, targetIdxs []int) (types.OverlayLayer, []types.OverlayWarning, error) {
					return cellHandler(spec, reference, targets, refIdx, targetIdxs, composeCellTypes(requests, refIdx, composeTargetIdx(targetIdxs, 0)))
				})
			}
			multi, ws, offsets, err := mhandler(spec, refResp, targetResps, refIdx, targetIdxs)
			if err != nil {
				return nil, nil, nil, err
			}
			for w := range ws {
				at = append(at, len(layers)+offsets[w])
			}
			layers = append(layers, multi...)
			overlayhost.StampComposeLayers(layers[start:], spec, route, i)
			if len(ws) > 0 {
				// Stamp the originating overlay spec index on every warning
				// so the service-layer barrier hook (internal/service.Compose's
				// warning distribution) can route each warning to the
				// matching `OverlayLayer.Warnings` slot deterministically.
				// Mirrors the chain-dispatch convention in
				// processing.ApplyChainOverlays — the dispatcher is the
				// natural owner of the spec index (per-kind handlers
				// receive (refIdx, targetIdxs) but not their own spec
				// position), so stamping here keeps the per-handler
				// signature stable while making the flat warning slice
				// routable downstream.
				for j := range ws {
					if ws[j].Details == nil {
						ws[j].Details = map[string]any{}
					}
					ws[j].Details["overlay_index"] = i
				}
				warnings = append(warnings, ws...)
			}
			continue
		}
		handler, ok := composeOverlayHandlers[route]
		if !ok {
			// Chassis fallback: only a test stub kind
			// (composeStubKinds) reaches here — every unknown kind was
			// refused above.
			handler = applyComposeStub
		}
		layer, ws, err := handler(spec, refResp, targetResps, refIdx, targetIdxs)
		if err != nil {
			return nil, nil, nil, err
		}
		for range ws {
			at = append(at, len(layers))
		}
		layers = append(layers, layer)
		overlayhost.StampComposeLayers(layers[start:], spec, route, i)
		if len(ws) > 0 {
			// Stamp the originating overlay spec index on every warning
			// so the service-layer barrier hook in `internal/service.Compose`
			// can route each warning to the matching
			// `OverlayLayer.Warnings` slot deterministically. Mirrors
			// the chain-dispatch convention in
			// `processing.ApplyChainOverlays`.
			for j := range ws {
				if ws[j].Details == nil {
					ws[j].Details = map[string]any{}
				}
				ws[j].Details["overlay_index"] = i
			}
			warnings = append(warnings, ws...)
		}
	}
	return layers, warnings, at, nil
}

// composeStubKinds are kinds outside every table the dispatcher still
// folds to the stub layer: nil in production; the chassis tests name
// their synthetic stub kinds here (overlay_compose_dispatch_test.go) so
// the generic gates stay drivable without a real handler.
var composeStubKinds map[types.OverlayKind]bool

// composeTableKind reports whether route has a Compose handler table
// entry (single-layer, multi-layer or cell-typed) or is a test stub
// kind.
func composeTableKind(route types.OverlayKind) bool {
	if _, ok := composeOverlayHandlers[route]; ok {
		return true
	}
	if _, ok := composeOverlayMultiLayerHandlers[route]; ok {
		return true
	}
	if _, ok := composeCellTypedHandlers[route]; ok {
		return true
	}
	return composeStubKinds[route]
}

// requestAt is requests[i], nil out of range.
func requestAt(requests []*types.Request, i int) *types.Request {
	if i < 0 || i >= len(requests) {
		return nil
	}
	return requests[i]
}

// stampOverlayIndex stamps Details["overlay_index"] = index on every
// warning (the service routes each to that layer's Warnings).
func stampOverlayIndex(ws []types.OverlayWarning, index int) []types.OverlayWarning {
	for j := range ws {
		if ws[j].Details == nil {
			ws[j].Details = map[string]any{}
		}
		ws[j].Details["overlay_index"] = index
	}
	return ws
}

// resolveComposeSlotsFromLabels is the chassis-side adapter that lifts
// the parallel `labels []string` slice the service-layer call site
// hands to ApplyComposeOverlays into the canonical resolver shape. The
// resolver (ResolveComposeSlots) takes a *types.ComposedRequest by
// design — the per-slot Label lives on each *types.Request — so this
// adapter synthesises a minimal ComposedRequest carrying only the
// label slots the resolver needs.
//
// Auto-default policy is applied here exactly as ResolveComposeSlots
// would apply it on a real *ComposedRequest: empty label at slot i →
// `request_<i+1>`. Nil-label slots correspond to nil *Request entries
// in the synthetic ComposedRequest, which the resolver skips entirely.
//
// Returns a coded error from ResolveComposeSlots on collision or
// length mismatch — no additional failure modes are introduced by the
// adapter.
func resolveComposeSlotsFromLabels(labels []string, responses []*types.Response) (map[string]*types.Response, map[string]int, error) {
	if len(labels) == 0 && len(responses) == 0 {
		return map[string]*types.Response{}, map[string]int{}, nil
	}
	// Build a synthetic *ComposedRequest from the labels slice. Empty
	// labels at slot i translate into a non-nil *Request with empty
	// Label, which the resolver fills with `request_<i+1>` per the
	// same auto-default rule the service-side normaliser uses.
	requests := make([]*types.Request, len(labels))
	for i, name := range labels {
		requests[i] = &types.Request{Label: name}
	}
	composed := &types.ComposedRequest{Requests: requests}
	return ResolveComposeSlots(composed, responses)
}

// applyComposeStub is the compile-time stub handler used by the
// chassis when an unknown Compose-only kind reaches the dispatcher.
// Each invocation emits a single OverlayLayer carrying:
//
//   - Name  — the spec's Name when set, else "OVERLAY_{KIND}" so the
//     renderer-facing label is always populated.
//   - Kind  — the spec's Kind, echoed verbatim.
//   - Scope — the spec's Scope, echoed verbatim (validator enforces
//     scope policy at predict / runtime entry; the stub trusts
//     the caller).
//   - Payload — a zero-value payload whose Shape inherits from the
//     reference slot's host shape: matrix when the reference
//     carries a Crosstab matrix; series when it carries
//     grouped Process Data; scalar otherwise. The stub does
//     NOT populate the payload's per-coordinate value slots —
//     the real arithmetic ships with each per-kind handler.
//   - Summary — nil (descriptive summary slots are kind-specific and
//     land with the real handlers).
//
// The stub emits no warnings and no error. The chassis test exercises
// the round-trip: spec count == layer count, layer.Kind matches
// spec.Kind, per-slot Responses[i].Overlays untouched. Real arithmetic
// (per-coordinate reference / target folding, zero-denominator
// handling, shape-divergence detection) ships with the per-kind
// per-kind handlers.
func applyComposeStub(spec *types.ComposeOverlaySpec, reference *types.Response, targets []*types.Response, refIdx int, targetIdxs []int) (types.OverlayLayer, []types.OverlayWarning, error) {
	name := spec.Name
	if name == "" {
		name = string(spec.Kind)
	}
	// Inherit the reference slot's host shape so the layer Shape
	// echoes the visualisation surface the renderer expects. The
	// CHAIN dispatcher's `inferChainStubShape` uses the same
	// precedence rule against the target stage; the COMPOSE chassis
	// uses the REFERENCE slot because the Compose-only kinds compare
	// targets AGAINST the reference (the reference's shape is the
	// canonical anchor — mirroring the SHARE_OF_* family contract).
	shape := inferComposeStubShape(reference)
	return types.OverlayLayer{
		Name:  name,
		Kind:  spec.Kind,
		Scope: spec.Scope,
		// Ref slot on the response side is the OverlayRef union, NOT
		// the ComposeOverlaySpec's Reference/Targets pair (the spec's
		// slot labels live on a different struct). The stub leaves
		// Ref empty — the per-kind validator + real handler in
		// per-kind validator + real handler surfaces the resolved
		// slot labels through a kind-specific summary slot.
		Payload: types.OverlayPayload{
			Shape: shape,
		},
	}, nil, nil
}

// inferComposeStubShape picks an OverlayShape for the stub layer
// based on the reference slot's host result shape. Reads only the
// top-level Crosstab / Data slots so it never touches per-record
// state.
//
// Precedence:
//
//   - Reference carries a non-nil Crosstab matrix ⇒ OverlayShapeMatrix.
//   - Reference carries non-empty Data ⇒ OverlayShapeSeries (the
//     canonical grouped Process shape).
//   - Otherwise (scalar facet result OR empty Data) ⇒ OverlayShapeScalar.
//
// The real handlers inherit the same precedence rule; codifying it
// here keeps the chassis byte-identical to the shipping shape
// selection logic.
func inferComposeStubShape(reference *types.Response) types.OverlayShape {
	if reference == nil {
		return types.OverlayShapeScalar
	}
	if reference.Crosstab != nil && reference.Crosstab.Matrix != nil {
		return types.OverlayShapeMatrix
	}
	if len(reference.Data) > 0 {
		return types.OverlayShapeSeries
	}
	return types.OverlayShapeScalar
}
