package service

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"

	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	descx "github.com/frankbardon/pulse/internal/descriptor"
	encx "github.com/frankbardon/pulse/internal/encoding"
	"github.com/frankbardon/pulse/internal/labelcodes"
	"github.com/frankbardon/pulse/internal/limits"
	"github.com/frankbardon/pulse/internal/model"
	"github.com/frankbardon/pulse/internal/processing"
	"github.com/frankbardon/pulse/internal/temporal"
	"github.com/frankbardon/pulse/types"
)

// defaultHistogramBins is applied when IncludeHistogram is true and
// HistogramBins is zero.
const defaultHistogramBins = 20

// maxHistogramBins caps caller-supplied bin counts. A value above this
// cap is rejected with SERVICE_VALIDATION; the cap exists so a runaway
// request cannot allocate an unbounded counter slice per numeric field.
const maxHistogramBins = 256

// FacetSchema is the rich multi-field facet implementation. The
// pulse.FacetSchema facade is a thin wrapper around this method.
//
// Algorithm: one streaming pass over the cohort applies the base
// filterers, then for each requested field updates the appropriate
// accumulator (discrete dictionary count, online numeric stats, online
// histogram bin). Numeric percentiles force a buffered second-stage
// sort over the per-field non-null value slices. Additive contribution
// counts run a parallel discrete accumulator with the additive field's
// own filter clauses stripped from the base filter.
func (s *Service) FacetSchema(ctx context.Context, req *types.FacetRequest) (*types.FacetResult, error) {
	ctx, release := s.BoundRequest(ctx)
	defer release()
	resp, err := s.facetSchema(ctx, req)
	return resp, s.scopeRefusal(MapRequestTimeout(ctx, err))
}

func (s *Service) facetSchema(ctx context.Context, req *types.FacetRequest) (*types.FacetResult, error) {
	if req == nil {
		return nil, errors.NewCodedError(errors.SERVICE_VALIDATION, "facet schema requires a request")
	}
	if req.Cohort == nil && len(req.Union) == 0 {
		return nil, errors.NewCodedError(errors.SERVICE_VALIDATION, "facet schema requires a cohort")
	}
	if len(req.Fields) == 0 {
		return nil, errors.NewCodedError(errors.SERVICE_VALIDATION, "facet schema requires a non-empty fields list")
	}
	// A hidden FacetRequest.Overlays / Models / Params slot is an
	// unknown field.
	if err := s.slotRefusal(req); err != nil {
		return nil, err
	}
	// The facet's params fold into every filterer it compiles; the walk
	// (checkFacetFieldRefs) refuses an invalid block or an undeclared
	// read before any build.
	s = s.forFacet(req)
	// The request's `models` (for its filterers' coef()), loaded before
	// any record is read — predict loads them at the same point.
	ctx, err := s.bindRequestModels(ctx, model.Refs{Models: req.Models, Params: req.Params})
	if err != nil {
		return nil, err
	}
	// The extension filterers' expression-capable params
	// (internal/extscalar), resolved against the facet's params and
	// models before any filterer is built — predict judges them at the
	// same point.
	if fs, rerr := processing.ResolveExtensionScalarFilterers("filterers", req.Filterers, s.extensions, model.SetFrom(ctx)); rerr != nil {
		return nil, rerr
	} else if len(fs) > 0 && &fs[0] != &req.Filterers[0] {
		cp := *req
		cp.Filterers = fs
		req = &cp
	}
	mult, err := descx.ResolveFacetMultiplicity(req, s.defaultMultiplicity, s.instance)
	if err != nil {
		return nil, err
	}

	// The facet's cohort — or its union, merged into one archive-shaped
	// cohort every read below takes unchanged (path ""); the union shape
	// rules first, where predict judges them (its cohort head).
	cohort, path, err := s.openRootCohort(ctx, req.Cohort, req.Union, req.UnionSourceField, "facet schema")
	if err != nil {
		return nil, err
	}
	schema := cohort.Schema()

	if err := validateFacetSchemaRequest(req, schema, s.InstanceSnapshot()); err != nil {
		return nil, err
	}
	zones, err := s.resolveFacetZones(req, schema)
	if err != nil {
		return nil, err
	}
	if err := s.checkFacetFieldRefs(ctx, req, schema); err != nil {
		return nil, err
	}
	// Instance resource limits: a set MaxEstimatedMemory refuses before
	// the scan (the facet's only pre-scan limit).
	lin, err := s.limitInputs(ctx, cohort, path)
	if err != nil {
		return nil, err
	}
	if lerr := descx.FacetLimitRefusal(req, schema, s.Limits(), lin); lerr != nil {
		return nil, markLocated(lerr)
	}
	// Inject configured default label bindings (schema-filtered) for the
	// fields being faceted so registered tables render in facet output
	// without per-call bindings.
	// A *_VS_POP population facet skips it: the host's resolver labels
	// that result (relabelPopulationField).
	if len(s.autoLabels) > 0 && !isPopulationFacet(ctx) {
		faceted := make(map[string]bool, len(req.Fields))
		for _, f := range req.Fields {
			faceted[f] = true
		}
		s.applyAutoLabels(&req.Labels, schema, nil, faceted, nil)
	}
	if err := s.validateFacetLabels(req, schema); err != nil {
		return nil, err
	}
	// The zone a datetime field's min_iso / max_iso are spelled in.
	isoZone, err := s.facetISOZone(req, schema)
	if err != nil {
		return nil, err
	}
	// The filterers below are built from the zoned request (a copy when
	// an inherited non-UTC zone is written; req itself otherwise).
	req = descx.ZonedFacetRequest(descx.ZonedFacetExpressions(req, s.defaultZone, s.ZoneLoader()), zones, s.ZoneLoader())

	bins, err := resolveHistogramBins(req)
	if err != nil {
		return nil, err
	}

	// A labelled integer-coded field is tallied as discrete codes
	// (descx.FacetCodedField); a population facet inherits the host's
	// choice for its one field (withPopulationFacet).
	popCoded := populationCodedField(ctx)
	coded := func(f *encoding.Field) bool {
		if descx.FacetCodedField(req, f) {
			return true
		}
		_, ok := labelcodes.CodeMax(f.Type)
		return ok && popCoded != "" && f.Name == popCoded
	}

	// Build accumulators per requested field.
	fields, err := buildFieldAccumulators(req.Fields, schema, req, bins, s.Limits(), coded, isoZone)
	if err != nil {
		return nil, err
	}

	// Build additive accumulators with the field's own clauses stripped.
	models := model.SetFrom(ctx)
	additive, additiveFilters, err := buildAdditiveAccumulators(req, schema, s.extensions, models, s.Limits(), coded, isoZone)
	if err != nil {
		return nil, err
	}

	baseFilterFns, err := processing.BuildFiltersWithModels(req.Filterers, schema, s.extensions, models)
	if err != nil {
		return nil, err
	}

	// Route through newScanIter so the same accumulator loop runs over
	// the union of shards for archive cohorts (sharding design contract
	// §5.4). Welford / count / null tallies / histogram accumulators are
	// online-mergeable — feeding every shard's rows through one
	// accumulator yields the same result as a concatenated single-file
	// equivalent. NumericPercentiles force buffered materialization
	// across the union via the per-field values slice in
	// numericAccumulator; that is mathematically required for global
	// percentile semantics.
	iter := s.newScanIter(cohort, path)
	defer iter.Close()

	var totalRows, filteredRows int64
	poll := processing.NewCtxPoller(ctx)
	for iter.Next() {
		if err := poll.Poll(); err != nil {
			return nil, err
		}
		totalRows++
		r := iter.Record()

		basePass, err := allPass(baseFilterFns, r)
		if err != nil {
			return nil, err
		}
		if basePass {
			filteredRows++
			for _, fa := range fields {
				if err := fa.update(r); err != nil {
					return nil, err
				}
			}
		}

		for _, ae := range additive {
			scopePass, err := allPass(additiveFilters[ae.field], r)
			if err != nil {
				return nil, err
			}
			if !scopePass {
				continue
			}
			if err := ae.acc.update(r); err != nil {
				return nil, err
			}
		}
	}
	if err := iter.Err(); err != nil {
		return nil, err
	}

	result := &types.FacetResult{
		Fields:          make(map[string]*types.FacetField, len(fields)),
		TotalRecords:    totalRows,
		FilteredRecords: filteredRows,
	}
	// A union's merge divergences lead, as predict warns them right
	// after it reads the merged head.
	if cohort.union != nil {
		for _, w := range cohort.union.warnings {
			result.Warnings = append(result.Warnings, &types.ResponseWarning{Code: string(w.Code), Message: w.Message, Details: w.Details})
		}
	}
	// numeric_percentiles / include_histogram on a non-numeric field
	// compute nothing for it: the warning predict raises, same count
	// and wording (descx.FacetNotMeaningfulWarnings).
	for _, name := range req.Fields {
		for _, w := range descx.FacetNotMeaningfulWarnings(req, schema.Field(name)) {
			result.Warnings = append(result.Warnings, &types.ResponseWarning{Code: w.Code, Message: w.Message, Details: w.Details})
		}
	}

	for _, fa := range fields {
		ff, warning, err := fa.finalize(req)
		if err != nil {
			return nil, err
		}
		result.Fields[fa.name] = ff
		if warning != nil {
			result.Warnings = append(result.Warnings, warning)
		}
	}

	if len(additive) > 0 {
		result.Additive = make(map[string]*types.FacetField, len(additive))
		for _, ae := range additive {
			ff, warning, err := ae.acc.finalize(req)
			if err != nil {
				return nil, err
			}
			result.Additive[ae.field] = ff
			if warning != nil {
				// The additive tally of the same field: details say so.
				warning.Details["additive"] = true
				result.Warnings = append(result.Warnings, warning)
			}
		}
	}

	resolver, err := s.applyFacetLabels(req, result)
	if err != nil {
		return nil, err
	}

	// FACET-host overlays. When req.Overlays is non-empty, run
	// the per-kind handlers against the finalised result and attach the
	// resulting layers in spec order. The hook is a no-op when
	// req.Overlays is empty so the overlay-free shape stays byte-
	// identical (additive byte-identity contract).
	if err := s.applyFacetOverlays(ctx, req, schema, result, resolver, mult); err != nil {
		return nil, err
	}

	return result, nil
}

// validateFacetSchemaRequest checks structural rules + schema-references
// before the streaming pass. Failure surfaces as SERVICE_VALIDATION.
func validateFacetSchemaRequest(req *types.FacetRequest, schema *encoding.Schema, inst *descx.InstanceSnapshot) error {
	if req.DiscreteTopK < 0 {
		return errors.NewCodedError(errors.SERVICE_VALIDATION, "discrete_top_k must be >= 0")
	}
	for _, p := range req.NumericPercentiles {
		if !(p > 0 && p < 1) || math.IsNaN(p) {
			return errors.NewCodedErrorWithDetails(errors.SERVICE_VALIDATION,
				"numeric_percentiles entries must lie in the open interval (0, 1)",
				map[string]any{"value": p})
		}
	}
	if req.IncludeHistogram {
		if req.HistogramRange[0] >= req.HistogramRange[1] {
			return errors.NewCodedErrorWithDetails(errors.SERVICE_VALIDATION,
				"histogram_range requires min < max",
				map[string]any{"min": req.HistogramRange[0], "max": req.HistogramRange[1]})
		}
		if req.HistogramBins < 0 {
			return errors.NewCodedError(errors.SERVICE_VALIDATION, "histogram_bins must be >= 0")
		}
		if req.HistogramBins > maxHistogramBins {
			return errors.NewCodedErrorWithDetails(errors.SERVICE_VALIDATION,
				fmt.Sprintf("histogram_bins exceeds cap of %d", maxHistogramBins),
				map[string]any{"requested": req.HistogramBins})
		}
	}

	for _, name := range req.Fields {
		f := schema.Field(name)
		if f == nil {
			return errors.NewCodedErrorWithDetails(errors.SERVICE_VALIDATION,
				fmt.Sprintf("facet field %q not found in schema", name),
				map[string]any{"field": name})
		}
		// A vec_* field — predict's rule.
		if ce := descx.FacetFieldTypeRefusal(f); ce != nil {
			return ce
		}
	}
	for _, name := range req.AdditiveFields {
		f := schema.Field(name)
		if f == nil {
			return errors.NewCodedErrorWithDetails(errors.SERVICE_VALIDATION,
				fmt.Sprintf("additive field %q not found in schema", name),
				map[string]any{"field": name})
		}
		if ce := descx.FacetFieldTypeRefusal(f); ce != nil {
			return ce
		}
		// Additive scope-stripping cannot semantically remove a clause
		// hidden inside a FILTER_EXPRESSION body. Reject up front rather
		// than silently leaking the additive field's predicate into the
		// scope filter and producing misleading counts.
		for _, f := range req.Filterers {
			if f == nil {
				continue
			}
			// Keyed by name ahead of the filter build, so a
			// FILTER_EXPRESSION the instance hides is not one: it fails
			// at the build as a never-registered filter type.
			if f.Type == types.FILTER_EXPRESSION && !inst.Hidden(string(f.Type)) && filterExpressionMentions(f, name) {
				return errors.NewCodedErrorWithDetails(errors.SERVICE_VALIDATION,
					fmt.Sprintf("additive field %q referenced inside FILTER_EXPRESSION; express the predicate as discrete filterers instead", name),
					map[string]any{"field": name, "expression": f.Expression})
			}
		}
	}
	return nil
}

func resolveHistogramBins(req *types.FacetRequest) (int, error) {
	if !req.IncludeHistogram {
		return 0, nil
	}
	bins := req.HistogramBins
	if bins == 0 {
		bins = defaultHistogramBins
	}
	return bins, nil
}

// fieldAcc is the per-field accumulator the streaming loop folds rows
// into. Implementations are kindAccumulator instances chosen by
// schema-type at construction.
type fieldAcc struct {
	name string
	kind kindAccumulator
}

func (f *fieldAcc) update(r *processing.Record) error {
	return f.kind.update(r, f.name)
}

func (f *fieldAcc) finalize(req *types.FacetRequest) (*types.FacetField, *types.ResponseWarning, error) {
	return f.kind.finalize(req)
}

// kindAccumulator dispatches discrete vs numeric per-field accumulation.
type kindAccumulator interface {
	update(r *processing.Record, field string) error
	finalize(req *types.FacetRequest) (*types.FacetField, *types.ResponseWarning, error)
}

type additiveEntry struct {
	field string
	acc   *fieldAcc
}

// buildFieldAccumulators chooses discrete vs numeric per-field based on
// the schema type and instantiates the appropriate accumulator.
func buildFieldAccumulators(fields []string, schema *encoding.Schema, req *types.FacetRequest, bins int, l limits.Limits, coded func(*encoding.Field) bool, isoZone *temporal.Zone) ([]*fieldAcc, error) {
	out := make([]*fieldAcc, 0, len(fields))
	for _, name := range fields {
		f := schema.Field(name)
		acc, err := newKindAccumulator(f, req, bins, l, coded != nil && coded(f), isoZone)
		if err != nil {
			return nil, err
		}
		out = append(out, &fieldAcc{name: name, kind: acc})
	}
	return out, nil
}

// buildAdditiveAccumulators constructs one fieldAcc per AdditiveFields
// entry plus the per-additive-field scope-filter set. Scope filters
// resolve through exts — the same instance registry the base filters
// use — so an extension filterer works and a hidden one is refused
// here exactly as an unregistered one is.
func buildAdditiveAccumulators(req *types.FacetRequest, schema *encoding.Schema, exts *processing.ExtensionRegistry, models *model.Set, l limits.Limits, coded func(*encoding.Field) bool, isoZone *temporal.Zone) ([]*additiveEntry, map[string][]processing.FilterFunc, error) {
	if len(req.AdditiveFields) == 0 {
		return nil, nil, nil
	}
	entries := make([]*additiveEntry, 0, len(req.AdditiveFields))
	scopes := make(map[string][]processing.FilterFunc, len(req.AdditiveFields))
	for _, name := range req.AdditiveFields {
		f := schema.Field(name)
		acc, err := newKindAccumulator(f, req, 0, l, coded != nil && coded(f), isoZone)
		if err != nil {
			return nil, nil, err
		}
		entries = append(entries, &additiveEntry{field: name, acc: &fieldAcc{name: name, kind: acc}})
		scopeFilters := stripFieldFromFilterers(req.Filterers, name)
		fns, err := processing.BuildFiltersWithModels(scopeFilters, schema, exts, models)
		if err != nil {
			return nil, nil, err
		}
		scopes[name] = fns
	}
	return entries, scopes, nil
}

// newKindAccumulator constructs the right accumulator for the field's
// schema type. Numeric types (u*, f*, decimal*, date, datetime) are
// summarised numerically — a datetime over epoch seconds, its bounds
// also spelled in isoZone (nil = UTC); categorical / boolean types are
// summarised discretely and set_* types per member, each faceted
// field's distinct-value (member) count bounded by l.MaxGroups.
// coded routes an integer-coded field a label binding names
// (descx.FacetCodedField) through the categorical accumulator: one
// discrete value per stored code, the same order, discrete_top_k cut and
// MaxGroups bound a categorical field gets.
func newKindAccumulator(f *encoding.Field, req *types.FacetRequest, bins int, l limits.Limits, coded bool, isoZone *temporal.Zone) (kindAccumulator, error) {
	switch {
	case f.Type.IsSet():
		return newSetAccumulator(f, l), nil
	case f.Type.IsCategorical():
		return newCategoricalAccumulator(f, l), nil
	case coded:
		// No dictionary: each code is its decimal spelling (finalize).
		return newCategoricalAccumulator(f, l), nil
	case f.Type == encoding.FieldTypePackedBool:
		return newBoolAccumulator(f, l), nil
	case descx.FacetIsNumeric(f.Type):
		wantPercentiles := len(req.NumericPercentiles) > 0
		a := newNumericAccumulator(f, wantPercentiles, req.IncludeHistogram, bins, req.HistogramRange)
		if f.Type == encoding.FieldTypeDateTime {
			a.instants, a.isoZone = true, isoZone
		}
		return a, nil
	default:
		// Refused earlier (validateFacetSchemaRequest), by the same rule.
		return nil, descx.FacetTypeUnsupported(f)
	}
}

// facetISOZone is the zone a datetime field's FacetNumeric.MinISO /
// MaxISO are spelled in: the zone a datetime filterer with no `tz` of
// its own inherits (descx.ResolveFacetZones' precedence) when that is
// one zone name — the request's time_zone, else
// Options.DefaultTimeZone. A per-row zone (the request's
// time_zone_field, else the cohort's default zone field, each
// outranking the next name in that order) names no single zone, so the
// bounds are spelled in UTC; so they are when nothing names a zone.
// Nil means UTC (temporal.FormatLocal's `Z` form). Names were checked
// by the zone resolution pass before this runs.
func (s *Service) facetISOZone(req *types.FacetRequest, schema *encoding.Schema) (*temporal.Zone, error) {
	name := ""
	switch {
	case req.TimeZoneField != "":
	case req.TimeZone != "":
		name = req.TimeZone
	case schema != nil && schema.ZoneField != "":
	default:
		name = s.defaultZone
	}
	if name == "" {
		return nil, nil
	}
	return s.ZoneLoader()(name)
}

// allPass reports whether every filter accepts the record. An empty
// slice trivially passes. A filter's error (a refused row — a corrupt
// categorical code a truthy or label filter reads, an expression fault)
// fails the facet with it, never reads as "rejected": dropping the row
// would silently shrink filtered_records and every tally (U51 E5-S10).
// Filters run in order and stop at the first rejection, as the
// processor's filter stage does.
func allPass(fns []processing.FilterFunc, r *processing.Record) (bool, error) {
	for _, fn := range fns {
		ok, err := fn(r)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

type categoricalAccumulator struct {
	field    *encoding.Field
	limits   limits.Limits
	counts   map[uint32]int64
	nulls    int64
	distinct int64
}

func newCategoricalAccumulator(f *encoding.Field, l limits.Limits) *categoricalAccumulator {
	return &categoricalAccumulator{field: f, limits: l, counts: make(map[uint32]int64)}
}

func (a *categoricalAccumulator) update(r *processing.Record, field string) error {
	v, ok := r.NumericValue(field)
	if !ok {
		a.nulls++
		return nil
	}
	// An index outside the dictionary is corrupt record data: refused,
	// never counted as a numeric-string value (U51 E5-S8). An
	// integer-coded field (codes) is not categorical: no fault.
	if err := encx.CategoricalIndexFault(a.field, v); err != nil {
		return err
	}
	id := uint32(v)
	if _, seen := a.counts[id]; !seen {
		// MaxGroups per faceted field, once per new value.
		if err := limits.Check(a.limits, limits.MaxGroups, a.distinct+1); err != nil {
			return err
		}
		a.distinct++
	}
	a.counts[id]++
	return nil
}

func (a *categoricalAccumulator) finalize(req *types.FacetRequest) (*types.FacetField, *types.ResponseWarning, error) {
	values := make([]types.FacetValueCount, 0, len(a.counts))
	for id, c := range a.counts {
		val := strconv.FormatUint(uint64(id), 10)
		if a.field.Dictionary != nil {
			if resolved := a.field.Dictionary.Resolve(id); resolved != "" {
				val = resolved
			}
		}
		values = append(values, types.FacetValueCount{Value: val, Count: c})
	}
	values, truncatedAt, warning := sortAndTruncateDiscrete(values, a.field.Name, a.distinct, req.DiscreteTopK)
	return &types.FacetField{
		Kind:        "discrete",
		TypeName:    a.field.Type.String(),
		Description: a.field.Description,
		NullCount:   a.nulls,
		Discrete: &types.FacetDiscrete{
			Values:        values,
			DistinctCount: a.distinct,
			TruncatedAt:   truncatedAt,
		},
	}, warning, nil
}

// boolAccumulator tallies a packed_bool field as two discrete values
// spelled "1" (true) and "0" (false): Sample's spelling, pulse_facet's,
// a GROUP_CATEGORY key's and a FILTER_INCLUDE value's (E4-S8; it said
// "true" / "false").
type boolAccumulator struct {
	field    *encoding.Field
	limits   limits.Limits
	t, fcnt  int64
	nulls    int64
	distinct int64
}

func newBoolAccumulator(f *encoding.Field, l limits.Limits) *boolAccumulator {
	return &boolAccumulator{field: f, limits: l}
}

// mint counts a newly seen value against MaxGroups.
func (a *boolAccumulator) mint() error {
	if err := limits.Check(a.limits, limits.MaxGroups, a.distinct+1); err != nil {
		return err
	}
	a.distinct++
	return nil
}

func (a *boolAccumulator) update(r *processing.Record, field string) error {
	v, ok := r.NumericValue(field)
	if !ok {
		a.nulls++
		return nil
	}
	if v != 0 {
		if a.t == 0 {
			if err := a.mint(); err != nil {
				return err
			}
		}
		a.t++
	} else {
		if a.fcnt == 0 {
			if err := a.mint(); err != nil {
				return err
			}
		}
		a.fcnt++
	}
	return nil
}

func (a *boolAccumulator) finalize(req *types.FacetRequest) (*types.FacetField, *types.ResponseWarning, error) {
	var values []types.FacetValueCount
	if a.t > 0 {
		values = append(values, types.FacetValueCount{Value: "1", Count: a.t})
	}
	if a.fcnt > 0 {
		values = append(values, types.FacetValueCount{Value: "0", Count: a.fcnt})
	}
	values, truncatedAt, warning := sortAndTruncateDiscrete(values, a.field.Name, a.distinct, req.DiscreteTopK)
	return &types.FacetField{
		Kind:        "discrete",
		TypeName:    a.field.Type.String(),
		Description: a.field.Description,
		NullCount:   a.nulls,
		Discrete: &types.FacetDiscrete{
			Values:        values,
			DistinctCount: a.distinct,
			TruncatedAt:   truncatedAt,
		},
	}, warning, nil
}

// setAccumulator tallies a set_* field per member: a record adds one to
// every member its mask selects, an empty mask (a present "none") adds
// one to empty, a null cell one to nulls. The mask is read whole
// (Record.SetMaskValue), so set_u128 / set_u256 members past bit 63
// count like any other. Each member's first sighting counts against
// MaxGroups, as a categorical value's does.
type setAccumulator struct {
	field    *encoding.Field
	limits   limits.Limits
	counts   map[int]int64
	nulls    int64
	empty    int64
	distinct int64
}

func newSetAccumulator(f *encoding.Field, l limits.Limits) *setAccumulator {
	return &setAccumulator{field: f, limits: l, counts: make(map[int]int64)}
}

func (a *setAccumulator) update(r *processing.Record, field string) error {
	m, ok := r.SetMaskValue(field)
	if !ok {
		a.nulls++
		return nil
	}
	if m.IsEmpty() {
		a.empty++
		return nil
	}
	// A bit past the dictionary is corrupt record data: refused, never
	// counted under a numeric spelling.
	if err := encx.SetMemberFault(a.field, m); err != nil {
		return err
	}
	for bit := range m.Bits() {
		if _, seen := a.counts[bit]; !seen {
			if err := limits.Check(a.limits, limits.MaxGroups, a.distinct+1); err != nil {
				return err
			}
			a.distinct++
		}
		a.counts[bit]++
	}
	return nil
}

func (a *setAccumulator) finalize(req *types.FacetRequest) (*types.FacetField, *types.ResponseWarning, error) {
	members := make([]types.FacetValueCount, 0, len(a.counts))
	for bit, c := range a.counts {
		val := strconv.Itoa(bit)
		if a.field.Dictionary != nil {
			if resolved := a.field.Dictionary.Resolve(uint32(bit)); resolved != "" {
				val = resolved
			}
		}
		members = append(members, types.FacetValueCount{Value: val, Count: c})
	}
	members, truncatedAt, warning := sortAndTruncateDiscrete(members, a.field.Name, a.distinct, req.DiscreteTopK)
	return &types.FacetField{
		Kind:        "set",
		TypeName:    a.field.Type.String(),
		Description: a.field.Description,
		NullCount:   a.nulls,
		Set: &types.FacetSet{
			Members:       members,
			EmptyCount:    a.empty,
			DistinctCount: a.distinct,
			TruncatedAt:   truncatedAt,
		},
	}, warning, nil
}

type numericAccumulator struct {
	field          *encoding.Field
	wantPercentile bool
	includeHist    bool
	bins           int
	histRange      [2]float64

	n     int64
	min   float64
	max   float64
	mean  float64
	m2    float64
	sum   float64
	nulls int64

	histCounts []int64

	// values is populated only when wantPercentile is true.
	values []float64

	// instants marks a datetime field: finalize spells Min / Max as
	// RFC 3339 instants in isoZone (nil = UTC).
	instants bool
	isoZone  *temporal.Zone
}

func newNumericAccumulator(f *encoding.Field, wantPercentiles, includeHist bool, bins int, hr [2]float64) *numericAccumulator {
	a := &numericAccumulator{
		field:          f,
		wantPercentile: wantPercentiles,
		includeHist:    includeHist,
		bins:           bins,
		histRange:      hr,
		min:            math.Inf(1),
		max:            math.Inf(-1),
	}
	if includeHist {
		a.histCounts = make([]int64, bins)
	}
	return a
}

func (a *numericAccumulator) update(r *processing.Record, field string) error {
	v, ok := r.NumericValue(field)
	if !ok {
		// decimal128 may live in wide; convert via Float64 when present.
		if wv, ok := r.WideValue(field); ok {
			if d, dok := wv.(encoding.Decimal128); dok {
				v = d.Float64(a.field.Scale)
			} else {
				a.nulls++
				return nil
			}
		} else {
			a.nulls++
			return nil
		}
	}
	a.n++
	a.sum += v
	if v < a.min {
		a.min = v
	}
	if v > a.max {
		a.max = v
	}
	// Welford recurrence for running mean + M2; the float64() barriers
	// here and in linearPercentile / percentileLabel stop the arm64
	// compiler fusing a product into the add (cross-arch bits).
	delta := v - a.mean
	a.mean += delta / float64(a.n)
	delta2 := v - a.mean
	a.m2 += float64(delta * delta2)

	if a.includeHist {
		idx := histogramBin(v, a.histRange[0], a.histRange[1], a.bins)
		if idx >= 0 {
			a.histCounts[idx]++
		}
	}
	if a.wantPercentile {
		a.values = append(a.values, v)
	}
	return nil
}

func (a *numericAccumulator) finalize(req *types.FacetRequest) (*types.FacetField, *types.ResponseWarning, error) {
	num := &types.FacetNumeric{
		Count: a.n,
		Sum:   a.sum,
	}
	if a.n == 0 {
		num.Min = 0
		num.Max = 0
	} else {
		num.Min = a.min
		num.Max = a.max
		if a.instants {
			num.MinISO = temporal.FormatLocal(int64(a.min), a.isoZone)
			num.MaxISO = temporal.FormatLocal(int64(a.max), a.isoZone)
		}
		num.Mean = a.mean
		if a.n > 1 {
			num.StdDev = math.Sqrt(a.m2 / float64(a.n-1))
		}
	}

	if a.includeHist {
		num.Histogram = &types.FacetHistogram{
			Min:  a.histRange[0],
			Max:  a.histRange[1],
			Bins: a.histCounts,
		}
	}

	if a.wantPercentile && a.n > 0 {
		sort.Float64s(a.values)
		num.Percentiles = make(map[string]float64, len(req.NumericPercentiles))
		for _, p := range req.NumericPercentiles {
			num.Percentiles[percentileLabel(p)] = linearPercentile(a.values, p)
		}
	}

	return &types.FacetField{
		Kind:        "numeric",
		TypeName:    a.field.Type.String(),
		Description: a.field.Description,
		NullCount:   a.nulls,
		Numeric:     num,
	}, nil, nil
}

// histogramBin returns the bin index for value v over [lo, hi] with
// nBins equal-width buckets. Values outside [lo, hi] return -1 so the
// histogram does not double-count out-of-range data; values exactly
// equal to hi land in the last bin.
func histogramBin(v, lo, hi float64, nBins int) int {
	if v < lo || v > hi {
		return -1
	}
	if v == hi {
		return nBins - 1
	}
	step := (hi - lo) / float64(nBins)
	idx := int((v - lo) / step)
	if idx >= nBins {
		idx = nBins - 1
	}
	return idx
}

// linearPercentile returns the linearly-interpolated percentile p over
// a pre-sorted ascending slice. Mirrors the AGG_PERCENTILE
// implementation so the two surfaces stay numerically aligned.
func linearPercentile(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return sorted[0]
	}
	rank := float64(p * float64(n-1))
	lo := int(math.Floor(rank))
	hi := int(math.Ceil(rank))
	if lo == hi {
		return sorted[lo]
	}
	frac := rank - float64(lo)
	return sorted[lo] + float64(frac*(sorted[hi]-sorted[lo]))
}

// percentileLabel formats a percentile value as "p<integer>" when the
// fraction maps cleanly to an integer percent (the common case
// p=0.5 → "p50"), and as a fixed-precision form otherwise so requests
// with exotic fractions remain key-stable.
func percentileLabel(p float64) string {
	pct := float64(p * 100)
	if math.Abs(pct-math.Round(pct)) < 1e-9 {
		return fmt.Sprintf("p%d", int(math.Round(pct)))
	}
	return fmt.Sprintf("p%g", pct)
}

// sortAndTruncateDiscrete sorts the value/count slice descending by
// count (ties resolved ascending by value), then truncates to
// DiscreteTopK when set. Returns the trimmed slice, the count of
// values dropped, and the coded PULSE_FACET_VALUES_TRUNCATED warning
// when truncation occurred (details {field, discrete_top_k, distinct,
// dropped}).
func sortAndTruncateDiscrete(values []types.FacetValueCount, fieldName string, distinct int64, topK int) ([]types.FacetValueCount, int, *types.ResponseWarning) {
	sort.SliceStable(values, func(i, j int) bool {
		if values[i].Count != values[j].Count {
			return values[i].Count > values[j].Count
		}
		return values[i].Value < values[j].Value
	})
	if topK > 0 && len(values) > topK {
		dropped := len(values) - topK
		values = values[:topK]
		return values, dropped, &types.ResponseWarning{
			Code:    string(errors.PULSE_FACET_VALUES_TRUNCATED),
			Message: fmt.Sprintf("field %q truncated to top %d of %d distinct values", fieldName, topK, distinct),
			Details: map[string]any{"field": fieldName, "discrete_top_k": topK, "distinct": distinct, "dropped": dropped},
		}
	}
	return values, 0, nil
}

// filterExpressionMentions returns true when the FILTER_EXPRESSION
// body references field as an identifier. We search for the field
// surrounded by non-identifier characters (or string boundaries) so a
// substring match doesn't trigger on an unrelated identifier that
// happens to contain the additive field's name.
func filterExpressionMentions(f *types.Filterer, field string) bool {
	if f == nil || f.Expression == "" || field == "" {
		return false
	}
	expr := f.Expression
	for i := 0; i+len(field) <= len(expr); i++ {
		if expr[i:i+len(field)] != field {
			continue
		}
		left := i == 0 || !isIdentChar(expr[i-1])
		right := i+len(field) == len(expr) || !isIdentChar(expr[i+len(field)])
		if left && right {
			return true
		}
	}
	return false
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// stripFieldFromFilterers returns a copy of filterers with every
// clause that targets field removed. FILTER_EXPRESSION clauses are
// passed through untouched — the validator rejects expressions that
// reference an additive field up front so we never reach this point
// with one to strip.
func stripFieldFromFilterers(in []*types.Filterer, field string) []*types.Filterer {
	if len(in) == 0 {
		return nil
	}
	out := make([]*types.Filterer, 0, len(in))
	for _, f := range in {
		if f == nil {
			continue
		}
		if f.Field == field {
			continue
		}
		out = append(out, f)
	}
	return out
}
