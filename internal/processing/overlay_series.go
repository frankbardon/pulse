package processing

import (
	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/overlayhost"
	"github.com/frankbardon/pulse/types"
)

// SERIES-host overlay fold engine — runtime side of the grouped Process
// overlay catalog.
//
// Structural chassis for the grouped-Process overlay kinds. The
// buffered crosstab overlay path (overlay.go) folds against a MATRIX
// host (CrosstabHostView); this file
// is its parallel for a SERIES host — a grouped Process result where the
// caller passed `Request.Groupers` and the response carries one record
// per group key. The grouped Process orchestrator (internal/processing/processor.go)
// emits a parallel-slice host view ordered by the caller's group-key
// list; each overlay layer in the response is a SeriesPayload of the
// same arity.
//
// What this file lands:
//
//   - SeriesHostView wraps an ordered slice of types.AxisKey group-key
//     tuples plus a sparse `key → value` resolver for the host's metric
//     surface. SERIES handlers read group i's value via
//     `host.ValueAt(i) (float64, bool)` so absent groups (the host did
//     not produce a record for that group) surface as `(0, false)` —
//     handlers emit `SeriesEntry.Summary` without a Statistic/PValue
//     instead of crashing the fold (mirrors the MATRIX path's
//     absent-host-cell discipline).
//   - seriesOverlayHandler is the per-kind execution signature.
//     Handlers receive the spec, the host, and an integer scratch
//     (placeholder for future kind-specific options) and return a
//     fully-shaped OverlayLayer + warnings + error.
//   - seriesOverlayHandlers is the per-kind dispatch table; each
//     SERIES kind registers itself here.
//   - ApplyOverlaysSeries walks `specs` in matching order, dispatches
//     each via seriesOverlayHandlers, and returns one OverlayLayer per
//     spec in matching order plus a flat warnings slice. Unknown kinds
//     short-circuit with the same PULSE_OVERLAY_KIND_UNKNOWN
//     coded-error shape the MATRIX path emits — handlers register through
//     seriesOverlayHandlers, so a SERIES spec naming a MATRIX-only kind
//     falls through this branch and the caller gets a coded failure.
//
// Streamability discipline (story note): SERIES handlers may be
// streamable or buffered per kind. The dispatch entry
// MUST NOT commit to a memory model at fold-entry — that decision rides
// on the per-kind handler. ApplyOverlaysSeries is purely structural; it
// does not inspect `types.OverlayStreamability`.
//
// Structural invariants:
//
//   - This file MUST NOT import internal/service/ or descriptor/. Runtime overlay
//     execution stays inside internal/processing/ alongside overlay.go.
//   - No fmt.Sprintf in any JSON-bearing path. Warning messages are built
//     with string concatenation so envelope output stays grep-clean
//     against the structural defense ban (CLAUDE.md "Output Format
//     Contract").

// SeriesHostView is the read-only window a SERIES overlay handler uses
// to fold a derived projection over a grouped-Process result. Exposing
// group keys + a value resolver through a view (rather than re-scanning
// records) is the analogue of the buffered CrosstabHostView contract for
// the SERIES family: handlers consume the orchestrator's
// already-computed per-group metric and never re-scan the source cohort.
//
// Construction: NewSeriesHostView(keys, resolver). The view holds the
// caller's slice pointer to the ordered group-key list and a callable
// resolver that turns an index into (value, present). The caller retains
// ownership of both; the view does not mutate.
//
// SERIES alignment contract (FR-A2): handler-emitted SeriesPayload
// entries align with the host's GroupKeys list element-for-element. The
// dispatch never reorders, never drops, and never expands the key list;
// loose alignment (overlay payload as a subset of host keys) is the
// per-handler responsibility — the dispatch passes the full host key
// list down so handlers can decide whether each entry surfaces a real
// value or carries a zero-value/no-Statistic Summary.
//
// Per-group nullity policy: a host that did not produce a record for
// group i (the orchestrator's group iterator skipped the group, the
// filter elided every row in the bucket, etc.) surfaces `(0, false)`
// from `ValueAt(i)`. Handlers emit a SeriesEntry whose Summary has no
// Statistic / PValue populated — the renderer-facing zero-value Summary
// is the documented "present but empty" shape (mirrors the MATRIX path's
// absent-cell handling: the entry slot stays in the parallel slice so
// downstream consumers can index by group ordinal).
type SeriesHostView struct {
	// groupKeys is the ordered list of group-key tuples the host
	// produced. Each AxisKey is a composite tuple matching the
	// orchestrator's grouper list (e.g. ["US"], ["US", "CA"]). Order is
	// the caller's responsibility and the view does not sort.
	groupKeys []types.AxisKey

	// resolver returns the host's metric value for the group at index
	// i. The (value, present) signature mirrors CrosstabHostView.CellAt
	// so handlers can branch on absent observations without
	// distinguishing "0 because the host omitted the group" from "0
	// because the metric is genuinely zero".
	resolver func(i int) (float64, bool)

	// groupFields names the grouper Fields the host's AxisKey tuples
	// align to element-for-element. When populated, the sibling
	// resolver maps a `Ref.Sibling.Field` to the matching axis-key
	// element index via this slot — index `i` of every AxisKey
	// corresponds to groupFields[i]. When empty, the sibling resolver
	// falls back to scanning every axis-key element. The slot is
	// optional so legacy handlers (which do not consume the field
	// list) keep working against the legacy constructor.
	groupFields []string

	// grouperKinds names the grouper Types (`GROUP_CATEGORY` /
	// `GROUP_DATE` / `GROUP_RANGE` / `GROUP_ROUNDED` / `GROUP_QUANTILE` /
	// `GROUP_SET_VALUE`) the host's AxisKey tuples are produced from,
	// element-for-element with `groupFields`. The slot is consulted by
	// host-shape-introspecting overlay handlers — the `OVERLAY_YOY`
	// handler reads `grouperKinds[0]` to enforce its "host grouper
	// must be GROUP_DATE" requirement at runtime (the runtime mirror
	// of the predict gate). When empty (the default constructor path,
	// before the orchestrator threads the slot), the YoY handler
	// treats the host as unknown and defers to the predict gate's
	// earlier rejection; nil/empty means "host grouper kind not
	// introspected". The slot is optional so handlers that never
	// consult grouper kind keep working against the legacy
	// constructor.
	grouperKinds []types.GroupType

	// legs is the prior-period kinds' leg source (overlay_vs_prior.go):
	// the scored aggregation's components for host ordinal i, nil when
	// the host carries none. Attached by withPriorLegs only for a spec
	// of those kinds, so no other host pays for it.
	legs *seriesLegSource

	// valueLabel names the scored column the resolver reads ("" when
	// the host was built from a bare resolver). Set by
	// buildSeriesHostFromGroupedResponse; an extension handler reads it
	// (extend.SeriesOverlayHost.ValueLabel).
	valueLabel string
}

// ValueLabel returns the scored column's label, "" when the view was
// built from a bare resolver. Nil-receiver-safe.
func (h *SeriesHostView) ValueLabel() string {
	if h == nil {
		return ""
	}
	return h.valueLabel
}

// NewSeriesHostView wraps an ordered list of group keys plus a value
// resolver as a SERIES host view. groupKeys may be empty (handlers
// receive an empty SeriesPayload); resolver may be nil for hosts that
// expose only the structural shape (e.g. a future axis-only host whose
// overlay handlers read a Ref-driven side channel). When resolver is
// nil ValueAt always returns (0, false).
//
// The view holds the caller's groupKeys slice header by value; mutating
// the slice's backing array after construction yields undefined fold
// behavior. The dispatch contract documents that callers (the grouped
// Process orchestrator) treat the slice as read-only between
// the host build and ApplyOverlaysSeries return.
func NewSeriesHostView(groupKeys []types.AxisKey, resolver func(i int) (float64, bool)) *SeriesHostView {
	return &SeriesHostView{groupKeys: groupKeys, resolver: resolver}
}

// NewSeriesHostViewWithFields wraps an ordered list of group keys, a
// resolver, and the grouper-field list the AxisKey tuples align to.
// The grouper-field list is the source-of-truth for the sibling
// resolver — `groupFields[i]` names the field index `i` of
// every AxisKey corresponds to. Length of groupFields SHOULD match the
// width of every AxisKey tuple (the orchestrator's grouper list); a
// shorter list is tolerated and the resolver simply cannot resolve
// fields outside the declared range. Empty groupFields keeps the
// resolver in its scan-every-element fallback. The helper exists
// alongside NewSeriesHostView so legacy handlers (which never consult
// the field list) keep compiling against the simpler two-argument
// constructor.
func NewSeriesHostViewWithFields(groupKeys []types.AxisKey, resolver func(i int) (float64, bool), groupFields []string) *SeriesHostView {
	return &SeriesHostView{groupKeys: groupKeys, resolver: resolver, groupFields: groupFields}
}

// NewSeriesHostViewWithGrouper wraps an ordered list of group keys, a
// resolver, the grouper-field list, and the grouper-kind list the
// AxisKey tuples are produced from. The grouper-kind list is the
// source-of-truth for host-shape-introspecting overlay handlers — the
// `OVERLAY_YOY` handler reads `grouperKinds[0]` to enforce its
// "host grouper must be GROUP_DATE" requirement at runtime.
//
// Length of `grouperKinds` SHOULD match `groupFields` (the orchestrator's
// grouper list); a shorter list is tolerated and host-shape-introspecting
// handlers simply cannot resolve kinds outside the declared range. Empty
// `grouperKinds` keeps host-shape introspection in its deferred
// fallback (the handler defers to the predict gate's earlier
// rejection). The helper exists alongside `NewSeriesHostView` and
// `NewSeriesHostViewWithFields` so legacy handlers (which never
// consult the grouper-kind list) keep compiling against the simpler
// constructors.
func NewSeriesHostViewWithGrouper(groupKeys []types.AxisKey, resolver func(i int) (float64, bool), groupFields []string, grouperKinds []types.GroupType) *SeriesHostView {
	return &SeriesHostView{
		groupKeys:    groupKeys,
		resolver:     resolver,
		groupFields:  groupFields,
		grouperKinds: grouperKinds,
	}
}

// GroupCount returns the number of group tuples on the host. Zero when
// the view is nil or the underlying slice is empty.
func (h *SeriesHostView) GroupCount() int {
	if h == nil {
		return 0
	}
	return len(h.groupKeys)
}

// GroupKey returns the composite group-key tuple at index i. Returns
// (nil, false) when i is out of range. Callers consume the returned
// AxisKey read-only — the slice header points at the host's backing
// array and mutating it would corrupt the dispatch's parallel-slice
// alignment with downstream handler emissions.
func (h *SeriesHostView) GroupKey(i int) (types.AxisKey, bool) {
	if h == nil || i < 0 || i >= len(h.groupKeys) {
		return nil, false
	}
	return h.groupKeys[i], true
}

// GroupKeys returns the full ordered group-key slice. Callers consume
// the slice read-only — the slice header points at the host's backing
// array. The helper exists so a handler that needs the full key list
// (e.g. to copy keys into the SeriesPayload for FR-A2 alignment) can
// avoid the per-index GroupKey loop. Returns nil when the view is nil.
func (h *SeriesHostView) GroupKeys() []types.AxisKey {
	if h == nil {
		return nil
	}
	return h.groupKeys
}

// GroupFields returns the grouper Fields the host's AxisKey tuples
// align to element-for-element. Returns nil when the view is nil OR
// when the view was built via NewSeriesHostView (the
// field list is optional). The sibling resolver consults this slot to
// map a `Ref.Sibling.Field` to the matching axis-key element index;
// when the slot is empty the resolver falls back to scanning every
// axis-key element for a value match. Callers consume the returned
// slice read-only — the slice header points at the host's backing
// array.
func (h *SeriesHostView) GroupFields() []string {
	if h == nil {
		return nil
	}
	return h.groupFields
}

// GrouperKinds returns the grouper Types the host's AxisKey tuples are
// produced from, element-for-element with `GroupFields()`. Returns nil
// when the view is nil OR when the view was built via
// `NewSeriesHostView` / `NewSeriesHostViewWithFields` (the slot is
// optional). The `OVERLAY_YOY` handler consults `GrouperKinds[0]` to
// enforce its
// "host grouper must be GROUP_DATE" requirement at runtime. When the
// slot is empty the YoY handler defers to the predict gate's earlier
// rejection (predict already surfaces
// `PULSE_OVERLAY_REF_INCOMPATIBLE_WITH_SHAPE` for non-DATE hosts via
// `descriptor.validateOverlayYoY`). Callers consume the returned
// slice read-only — the slice header points at the host's backing
// array.
func (h *SeriesHostView) GrouperKinds() []types.GroupType {
	if h == nil {
		return nil
	}
	return h.grouperKinds
}

// ValueAt returns the host's metric value for the group at index i plus
// a present flag mirroring CrosstabHostView.CellAt. Returns (0, false)
// when the index is out of range, the view is nil, the resolver is nil,
// or the resolver itself reports the group as absent. A handler should
// treat (0, false) as "no observation" — emit a SeriesEntry whose
// Summary leaves Statistic / PValue unset rather than computing against
// a sentinel value.
func (h *SeriesHostView) ValueAt(i int) (float64, bool) {
	if h == nil || h.resolver == nil {
		return 0, false
	}
	if i < 0 || i >= len(h.groupKeys) {
		return 0, false
	}
	return h.resolver(i)
}

// seriesOverlayHandler is the per-kind execution signature for the
// SERIES host path. Handlers receive the request spec plus the host
// view and return a fully-shaped OverlayLayer (Name + Kind + Scope +
// Ref + Payload + optional Summary) plus a slice of warnings for groups
// the handler could not resolve (zero denominator, missing host value).
// A handler error short-circuits ApplyOverlaysSeries — used by the
// dispatch for the unknown-kind defense-in-depth branch; per-kind
// contract failures (axis mismatch, scope unsupported) are caught at
// predict time and should not reach here.
//
// Signature parity with overlayHandler (MATRIX path) is intentional —
// the only difference is the host parameter type. Future stories may
// unify the two through a shared interface; v1 keeps them separate so
// each path's host-shape contract stays explicit at the type level.
type seriesOverlayHandler func(spec *types.OverlaySpec, host *SeriesHostView) (types.OverlayLayer, []types.OverlayWarning, error)

// seriesOverlayHandlers is the per-kind dispatch table for the SERIES
// host path. Each kind brings matching kind constants + capability
// rows + skill mentions per the CLAUDE.md Update Demand row for
// overlays.
//
// Tests register synthetic handlers by writing into this map and using
// `t.Cleanup` to restore the prior state — the test stub pattern
// documented in internal/processing/overlay_series_test.go. The dispatch is
// intentionally not hidden behind a registration function: keeping the
// table as a plain package-level map lets the test infra swap entries
// without touching production-only code paths.
//
// Adding a new SERIES OverlayKind: declare the constant + streamability
// row (types/overlay.go + types/overlay_streamability.go), add the
// runtime handler in this package, and add the dispatch entry here.
var seriesOverlayHandlers = map[types.OverlayKind]seriesOverlayHandler{
	// OVERLAY_DELTA_VS_BASELINE: per-point absolute additive delta
	// against a single fixed positional baseline of the ordered host
	// series — the baseline is resolved once via
	// processing.ResolveBaselineIndex and every present point subtracts
	// it. Buffered (baseline resolution requires the materialised host
	// series). Absolute-difference sibling of applyIndexVsBaseline;
	// does NOT emit
	// PULSE_OVERLAY_REF_ZERO because subtraction is total. Handler:
	// applyDeltaVsBaseline in internal/processing/overlay_delta_vs_baseline.go.
	types.OverlayKindDeltaVsBaseline: applyDeltaVsBaseline,
	// OVERLAY_DELTA_VS_SIBLING: per-group additive delta
	// against a sibling group named in Ref.Sibling. Buffered (sibling
	// resolution requires the full materialised SeriesPayload).
	// Handler: applyDeltaVsSibling in
	// internal/processing/overlay_delta_vs_sibling.go.
	types.OverlayKindDeltaVsSibling: applyDeltaVsSibling,
	// OVERLAY_INDEX_VS_BASELINE: per-point ratio index against a
	// single fixed positional baseline of the ordered host series —
	// the baseline is resolved once via
	// processing.ResolveBaselineIndex and every present point divides
	// by it.
	// Buffered (baseline resolution requires the materialised host
	// series). Handler: applyIndexVsBaseline in
	// internal/processing/overlay_index_vs_baseline.go.
	types.OverlayKindIndexVsBaseline: applyIndexVsBaseline,
	// OVERLAY_INDEX_VS_PRIOR: per-point windowed index against the
	// immediately preceding ordered-axis point — single-state lag
	// carrier (one f64 alongside the per-group accumulators in the
	// streaming fold). Streamable. Handler: applyIndexVsPrior in
	// internal/processing/overlay_index_vs_prior.go.
	types.OverlayKindIndexVsPrior: applyIndexVsPrior,
	// OVERLAY_DELTA_VS_PRIOR: the additive twin of the kind above —
	// same single-state lag carrier, subtraction instead of division,
	// and no zero-ref branch (subtraction has no degenerate
	// denominator). Streamable. Handler: applyDeltaVsPrior in
	// internal/processing/overlay_delta_vs_prior.go.
	types.OverlayKindDeltaVsPrior: applyDeltaVsPrior,
	// OVERLAY_INDEX_VS_ROLLING_MEAN: per-point windowed index
	// against the arithmetic mean of the W immediately preceding
	// present points — rolling-window carrier (ring buffer of W f64s
	// plus a Welford (count, mean, M2) trio shared with
	// ZSCORE_VS_ROLLING). Buffered (the ring carrier is larger than the
	// single-state lag accumulator and cannot fold inline with the
	// streaming pass in v1). Handler: applyIndexVsRollingMean in
	// internal/processing/overlay_index_vs_rolling_mean.go.
	types.OverlayKindIndexVsRollingMean: applyIndexVsRollingMean,
	// OVERLAY_INDEX_VS_SIBLING: per-group ratio index against a
	// sibling group named in Ref.Sibling, scaled to ×100. Buffered
	// (sibling resolution requires the full materialised SeriesPayload).
	// Handler: applyIndexVsSibling in
	// internal/processing/overlay_index_vs_sibling.go.
	types.OverlayKindIndexVsSibling: applyIndexVsSibling,
	// OVERLAY_INDEX_VS_TOTAL: per-group index score against the
	// grand total of the host series — streamable SERIES-host
	// handler. Handler: applyIndexVsTotal in
	// internal/processing/overlay_index_vs_total.go.
	types.OverlayKindIndexVsTotal: applyIndexVsTotal,
	// OVERLAY_SHARE_OF_TOTAL: per-group share of the host series'
	// grand total (`group_val / grand_total`, scale 1.0). Sibling handler
	// to INDEX_VS_TOTAL — same grand-total accumulator, different
	// scaling. Handler: applyShareOfTotalSeries in
	// internal/processing/overlay_share_of_total_series.go.
	types.OverlayKindShareOfTotal: applyShareOfTotalSeries,
	// OVERLAY_YOY: per-point year-over-year ratio against the same
	// period one year prior in an ordered SERIES (grouped Process)
	// host whose grouper is GROUP_DATE. Per-frequency prior-period
	// lookup (annual / quarterly / monthly / weekly use
	// ordinal-arithmetic; daily / hourly use exact-key lookup against
	// the host key index). Buffered. Handler: applyYoY in
	// internal/processing/overlay_yoy.go.
	types.OverlayKindYoY: applyYoY,
	// OVERLAY_ZSCORE_VS_ROLLING: per-point windowed standardized
	// z-score against the rolling-window mean + SAMPLE SD (n-1
	// denominator) of the W immediately preceding present points.
	// Sibling windowed-rolling kind to INDEX_VS_ROLLING_MEAN —
	// reuses the same per-group ring buffer + Welford (count, mean, M2)
	// trio carrier (rollingCarrier in
	// internal/processing/overlay_index_vs_rolling_mean.go); this handler reads
	// BOTH mean and M2 (`sqrt(M2 / (count - 1))` sample SD), the
	// sibling reads only mean. Variance choice is SAMPLE (not
	// population) — distinct from ZSCORE_VS_TOTAL which uses
	// POPULATION SD. Buffered. Handler: applyZScoreVsRolling in
	// internal/processing/overlay_zscore_vs_rolling.go.
	types.OverlayKindZScoreVsRolling: applyZScoreVsRolling,
	// OVERLAY_ZSCORE_VS_TOTAL: per-group standardized z-score
	// against the host series' grand-total distribution
	// (`(group_val - mean) / sd`, population variance). Streamable
	// SERIES-host handler.
	// Welford accumulator (count + mean + M2) is sibling to the
	// grand-total accumulator INDEX_VS_TOTAL / SHARE_OF_TOTAL share —
	// see computeSeriesWelfordPopulation in
	// internal/processing/overlay_zscore_vs_total.go.
	types.OverlayKindZScoreVsTotal: applyZScoreVsTotal,

	// OVERLAY_FORMULA: the SERIES namespace (value / total / prior /
	// opt-in baseline) per host row (U35 #432). The Process dispatcher
	// (applyOverlaysSeriesPerSpec) swaps in the registry-aware
	// applyFormulaSeriesWith after the shared identifier gate.
	types.OverlayKindFormula: applyFormulaSeries,

	// The inferential prior-period kinds (overlay_vs_prior.go).
	types.OverlayKindTVsPrior:     priorTestSeriesHandler(types.OverlayKindTVsPrior),
	types.OverlayKindZVsPrior:     priorTestSeriesHandler(types.OverlayKindZVsPrior),
	types.OverlayKindPropZVsPrior: priorTestSeriesHandler(types.OverlayKindPropZVsPrior),
}

// computeSeriesGrandTotal folds a running grand-total accumulator over
// every present host value in the SERIES host. Returns the accumulator
// plus the parallel presentMask + values slices the per-group emission
// pass consumes (so callers walk the host once at this entry point and
// keep the per-group accumulators they already need without a second
// resolver dispatch).
//
// Shared between OVERLAY_INDEX_VS_TOTAL and OVERLAY_SHARE_OF_TOTAL —
// both kinds fold the same grand-total accumulator over a SERIES host
// and only differ in the scaling step at per-group emission. Keeping
// the accumulator in one helper avoids duplicating the running-sum
// carrier, and matches the
// streaming-Process orchestrator's shape: the streaming pass keeps ONE
// f64 grand-total accumulator alongside the per-group accumulators
// regardless of how many SHARE / INDEX / etc. overlays the request
// carries.
//
// Absent groups (the resolver reports `(0, false)`) are skipped — they
// do NOT contribute to the grand total. AGG_SUM semantics over post-
// filter rows, matching the SeriesHostView resolver contract documented
// alongside `ValueAt`.
//
// Returns (0, empty mask, empty values) when host is nil. The
// per-handler caller treats `grandTotal == 0 || math.IsNaN(grandTotal)`
// as the zero-denominator path (one PULSE_OVERLAY_REF_ZERO warning + NaN
// statistics on every present entry).
func computeSeriesGrandTotal(host *SeriesHostView) (grandTotal float64, presentMask []bool, values []float64) {
	if host == nil {
		return 0, nil, nil
	}
	groupCount := host.GroupCount()
	presentMask = make([]bool, groupCount)
	values = make([]float64, groupCount)
	for i := 0; i < groupCount; i++ {
		v, ok := host.ValueAt(i)
		if !ok {
			continue
		}
		presentMask[i] = true
		values[i] = v
		grandTotal += v
	}
	return grandTotal, presentMask, values
}

// ApplyOverlaysSeries executes every spec in specs against the SERIES
// host view and returns one OverlayLayer per spec in matching order
// (FR-A2: stable spec-order layer emission), plus a flat warning slice.
// Returns (nil, nil, nil) when specs is empty so the grouped Process
// orchestrator can call ApplyOverlaysSeries unconditionally — mirrors
// the MATRIX applyOverlays short-circuit contract.
//
// Host policy:
//
//   - When specs is empty, host may be nil. The dispatch short-circuits
//     before touching the host.
//   - When specs is non-empty, host may still be nil OR carry an empty
//     group-key list — the dispatch passes the view straight through to
//     the handler. Handlers see the empty group-key case the same way
//     they see "every group has no value" and emit an empty Entries
//     slice. The fold never panics on an empty host.
//   - Loose alignment (FR-A2): when a handler's payload covers a strict
//     subset of host group keys, the dispatch does NOT re-order or drop
//     host keys. The handler is responsible for emitting one SeriesEntry
//     per host group ordinal — entries for groups outside the handler's
//     covered subset carry a zero-value Summary.
//
// Defense in depth: the internal/descriptor.ValidateOverlays gate rejects bad
// kinds at predict time, so a missing dispatch entry should never reach
// the runtime in practice; nonetheless ApplyOverlaysSeries guards
// against an unknown kind and returns a CodedError whose details carry
// errors.PULSE_OVERLAY_KIND_UNKNOWN so the orchestrator surfaces the
// same failure mode predict would have flagged. The Level / Within
// belt-and-suspenders runtime gate the MATRIX path runs at
// validateOverlayLevelWithinRuntime does NOT fire here — SERIES kinds
// do not engage prefix-bucket denominators, and the per-kind handlers
// add their own gates when their math requires it.
func ApplyOverlaysSeries(specs []types.OverlaySpec, host *SeriesHostView) ([]types.OverlayLayer, []types.OverlayWarning, error) {
	return applyOverlaysSeriesWith(specs, host, nil, nil)
}

// ApplyOverlaysSeriesWithExtensions is ApplyOverlaysSeries over the
// instance registry exts: every spec first meets the spec-alone SERIES
// rule (SeriesSpecRefusal), then the fold dispatches on each kind's
// route, so an extension kind runs its Series handler and a kind the
// instance feature set hides misses every table like a never-registered
// one. Pulse.ApplySeriesOverlays calls it.
func ApplyOverlaysSeriesWithExtensions(specs []types.OverlaySpec, host *SeriesHostView, exts *ExtensionRegistry) ([]types.OverlayLayer, []types.OverlayWarning, error) {
	for i := range specs {
		if cerr := exts.SeriesSpecRefusal(&specs[i], i); cerr != nil {
			return nil, nil, cerr
		}
	}
	return applyOverlaysSeriesWith(specs, host, exts, nil)
}

// SeriesSpecRefusal is the rule a spec meets on a SERIES host from the
// spec alone (no Request): an extension kind its declaration's rule
// judged series (overlayhost.ExtensionRequestRefusal — host shape, Ref,
// Scope, Level / Within, then its Validate hook), a built-in the shared
// SERIES Ref / Scope rule (overlayhost.SeriesSpecRefusal), each keyed on
// the route so a hidden kind takes neither. Nil-receiver-safe.
func (r *ExtensionRegistry) SeriesSpecRefusal(spec *types.OverlaySpec, index int) *errors.CodedError {
	route := r.overlayRoute(spec.Kind)
	if x := r.extensionOverlay(route); x != nil {
		return overlayhost.ExtensionRequestRefusal(&x.Decl, types.OverlayShapeSeries, false, spec, index)
	}
	return overlayhost.SeriesSpecRefusal(spec, route, index)
}

// applyOverlaysSeriesWith is ApplyOverlaysSeries dispatching on the
// route exts gives each kind: a kind the instance feature set hides
// misses the table exactly like a never-registered kind.
//
// keep (nil: every spec) is the ComputePlan's overlay mask: a skipped
// spec runs no handler and raises nothing, and its position holds a
// zero layer so the result stays index-aligned with specs.
func applyOverlaysSeriesWith(specs []types.OverlaySpec, host *SeriesHostView, exts *ExtensionRegistry, keep func(int) bool) ([]types.OverlayLayer, []types.OverlayWarning, error) {
	return applyOverlaysSeriesPerSpec(specs, func(int, *types.OverlaySpec, types.OverlayKind) (*SeriesHostView, seriesPartitionPlan, error) {
		return host, noPartition, nil
	}, exts, keep)
}

// applyOverlaysSeriesPerSpec is applyOverlaysSeriesWith with the host
// chosen per spec: hostFor receives the spec's index, the spec and its
// routed kind, and returns the view that spec folds over (the grouped
// Process hook hands each spec the host scoring its params.field) plus
// the plan the spec partitions it by (noPartition: one walk over the
// whole host; runSeriesHandlerPartitioned). An error from
// hostFor aborts the fold like a handler error.
func applyOverlaysSeriesPerSpec(specs []types.OverlaySpec, hostFor func(int, *types.OverlaySpec, types.OverlayKind) (*SeriesHostView, seriesPartitionPlan, error), exts *ExtensionRegistry, keep func(int) bool) ([]types.OverlayLayer, []types.OverlayWarning, error) {
	if len(specs) == 0 {
		return nil, nil, nil
	}
	layers := make([]types.OverlayLayer, 0, len(specs))
	var warnings []types.OverlayWarning
	for i := range specs {
		if keep != nil && !keep(i) {
			layers = append(layers, types.OverlayLayer{})
			continue
		}
		workOverlayLayerRuns.Add(1)
		spec := &specs[i]
		route := exts.overlayRoute(spec.Kind)
		if cerr := overlayhost.Refusal(overlayhost.Request, spec.Kind, route, i); cerr != nil {
			return nil, nil, cerr
		}
		// An extension kind: its declaration's rule (the Process hook,
		// refuseWrongHostOverlays, already ran it with the Validate hook),
		// then its SERIES handler over the host scoring the request's
		// first aggregation — or params.field's under HonoursField — its
		// output held to the declaration; under HonoursPartitionBy once
		// per partition of the plan hostFor read (U66 #713).
		if x := exts.extensionOverlay(route); x != nil {
			if cerr := overlayhost.ExtensionDeclRefusal(&x.Decl, types.OverlayShapeSeries, false, spec, i); cerr != nil {
				return nil, nil, cerr
			}
			host, plan, err := hostFor(i, spec, route)
			if err != nil {
				return nil, nil, err
			}
			var layer types.OverlayLayer
			var ws []types.OverlayWarning
			if overlayhost.ExtensionHonoursPartitionBy(&x.Decl) {
				layer, ws, err = applyExtensionOverlaySeriesPartitioned(x, spec, host, plan, i)
			} else {
				layer, ws, err = applyExtensionOverlaySeries(x, spec, host, i)
			}
			if err != nil {
				return nil, nil, err
			}
			layers = append(layers, layer)
			warnings = append(warnings, ws...)
			continue
		}
		// A MATRIX-only kind handed to this SERIES loop: the shared
		// wrong-shape refusal, not PULSE_OVERLAY_KIND_UNKNOWN.
		if cerr := overlayhost.ShapeRefusal(types.OverlayShapeSeries, spec.Kind, route, i); cerr != nil {
			return nil, nil, cerr
		}
		handler, ok := seriesOverlayHandlers[route]
		if !ok {
			// predict's catalog-probe refusal (validateOverlaySpec).
			return nil, nil, overlayhost.KindUnknownRefusal(spec.Kind, i, "series", exts.overlayCandidates)
		}
		if route == types.OverlayKindFormula {
			// The shared Request-host gate predict raises first, before
			// the params.field / partition_by reads (U35 #432).
			if cerr := requestFormulaIdentRefusal(spec, exts, i, types.OverlayShapeSeries); cerr != nil {
				return nil, nil, cerr
			}
			handler = nil // runSeriesHandlerPartitioned runs applyFormulaSeriesWith
		}
		host, plan, err := hostFor(i, spec, route)
		if err != nil {
			return nil, nil, err
		}
		layer, ws, err := runSeriesHandlerPartitioned(handler, exts, spec, host, plan)
		if err != nil {
			if route == types.OverlayKindFormula || route == types.OverlayKindIndexVsBaseline || route == types.OverlayKindDeltaVsBaseline {
				// A baseline_position / baseline-index position past a
				// partition carries the spec index, as predict's bound
				// does (formulaident.BaselineOutOfRange,
				// overlayhost.BaselineIndexOutOfRange).
				err = codeAt(err, errors.PULSE_OVERLAY_REF_UNKNOWN, i)
			}
			if overlayhost.PriorTestKind(route) {
				// The prior-period handler has no spec index: stamp the
				// one predict reports.
				err = codeAt(codeAt(err, errors.PULSE_OVERLAY_REF_INCOMPATIBLE_WITH_SHAPE, i), errors.PULSE_OVERLAY_COMPONENTS_REQUIRED, i)
			}
			return nil, nil, err
		}
		layers = append(layers, layer)
		if len(ws) > 0 {
			warnings = append(warnings, ws...)
		}
	}
	return layers, warnings, nil
}
