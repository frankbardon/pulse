package descriptor

import (
	"bytes"
	"fmt"
	"io"
	"math"

	"github.com/frankbardon/pulse/descriptor"
	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	encx "github.com/frankbardon/pulse/internal/encoding"
	"github.com/frankbardon/pulse/internal/labelcodes"
	"github.com/frankbardon/pulse/internal/limits"
	"github.com/frankbardon/pulse/internal/model"
	"github.com/frankbardon/pulse/types"
)

// FacetValidationResult is the structured ValidateFacet output.
// Mirrors the predict surface: the resolved request is echoed back
// verbatim (callers may want to forward it to FacetSchema after
// inspection) and Warnings carry advisory issues that do not block
// execution.
type FacetValidationResult struct {
	// Valid mirrors envelope.Errors emptiness.
	Valid bool `json:"valid"`

	// Request echoes the input request unchanged.
	Request *types.FacetRequest `json:"request"`

	// SchemaInfo summarises the cohort schema used for validation.
	SchemaInfo *descriptor.PredictSchemaInfo `json:"schema_info,omitempty"`

	// OverlaysApplied lists every FACET-host overlay spec the validator
	// accepted, in req.Overlays order. Each entry echoes the catalog
	// identity (Name, Kind, Scope) plus the streamability flag harvested
	// from types.OverlayStreamable(kind) so the caller can reason about
	// the buffered/streaming routing decision without re-parsing the
	// spec. Empty when req.Overlays is empty; never nil in JSON output.
	//
	// Per kind-catalog-v1 PRD §I-FR-I3 the FACET-host predict surface
	// mirrors the Request-host predict surface so LLM callers see the
	// same per-spec descriptor shape regardless of host. The four
	// FACET-host kinds (OVERLAY_INDEX_VS_POP / OVERLAY_ZSCORE_VS_POP /
	// OVERLAY_CHISQ_VS_POP / OVERLAY_KS_VS_POP) route onto this
	// surface; sibling to PredictResult.OverlaysApplied.
	OverlaysApplied []descriptor.OverlayAppliedDescriptor `json:"overlays_applied"`

	// OverlayCost maps each FACET-host overlay-spec Name to a coarse
	// cost score the routing layer can consult before execution. Sibling
	// to PredictResult.OverlayCost — streamable kinds carry
	// overlayCostStreamable (~5% extra work) and buffered kinds carry
	// overlayCostBuffered (~one extra payload traversal). Per kind-
	// catalog-v1 PRD §I-FR-I3 the value is intentionally coarse — callers
	// budgeting cost across slots sum the map values. Empty when
	// req.Overlays is empty; never nil in JSON output.
	OverlayCost map[string]float64 `json:"overlay_cost"`

	// PValues counts the inferential p-values the facet overlays emit
	// (one per OVERLAY_CHISQ_VS_POP / OVERLAY_KS_VS_POP spec) and how
	// many no multiplicity block corrects — PredictResult.PValues for the
	// FACET host. Omitted when no p-value is emitted, when the overlays'
	// multiplicity is refused, and when the instance hides
	// capability:multiplicity.
	PValues *descriptor.PValueCount `json:"p_values,omitempty"`

	// Advisories carries the coded, non-blocking PULSE_ADVISORY_* notes
	// predict raises on the facet request — PredictResult.Advisories for
	// the FACET host; never a warning. A FacetRequest has no test,
	// aggregator or weight slot, so only PULSE_ADVISORY_MANY_TESTS can
	// fire. Omitted when none does.
	Advisories []descriptor.Advisory `json:"advisories,omitempty"`

	// LimitFindings lists every instance resource limit the facet's
	// predicted figures exceed — PredictResult.LimitFindings for the
	// FACET host (FacetLimitFindings: a possible MaxGroups bound from the
	// faceted fields' dictionary sizes, the certain MaxEstimatedMemory
	// estimate the pre-flight refuses with). A certain finding is also a
	// PULSE_LIMIT_EXCEEDED error. Omitted when none fires.
	LimitFindings []descriptor.LimitFinding `json:"limit_findings,omitempty"`

	// UnresolvedScalars lists every expression-capable number param of
	// the facet's extension filterers (pulse.ParamMeta.Expression) whose
	// expression calls a request-bound function — coef(), sweep_axis(),
	// response(), lookup(), range_label() or an embedder function — so
	// predict checks it but cannot compute it, in filterer order, each
	// at filterers[i].params.<key>: PredictResult.UnresolvedScalars for
	// the FACET host. Its value waits for the runtime. Not a warning and
	// not a refusal. Omitted when every such param resolved.
	UnresolvedScalars []descriptor.UnresolvedScalar `json:"unresolved_scalars,omitempty"`
}

// ValidateFacet validates a FacetRequest against a .pulse cohort header
// + schema. It never reads record data — predict's "no execution"
// contract applies here too. Errors land in the envelope as
// SERVICE_VALIDATION; advisory issues (percentiles on a non-numeric
// field, a low DiscreteTopK, IncludeHistogram on a discrete-only
// request) become warnings.
//
// Callers can use this to gate a UI before issuing the (potentially
// expensive) FacetSchema call.
func ValidateFacet(fileData io.ReadSeeker, req *types.FacetRequest) *descriptor.Envelope {
	return ValidateFacetWithExtensions(fileData, req, nil)
}

// ValidateFacetWithExtensions extends ValidateFacet with the
// embedder-registered extension snapshot so label-table references
// can be resolved. Pass nil to opt out (same behavior as ValidateFacet).
func ValidateFacetWithExtensions(fileData io.ReadSeeker, req *types.FacetRequest, snap *ExtensionsSnapshot) *descriptor.Envelope {
	return ValidateFacetWithOptions(fileData, req, &PredictOptions{Extensions: snap})
}

// ValidateFacetWithOptions is ValidateFacet with the predict options in
// reach: opts.Extensions resolves label tables, and
// opts.DefaultTimeZone / ZoneLoader drive the filterer zone resolution
// (ResolveFacetZones — the pass FacetSchema runs). A nil opts is
// ValidateFacet.
//
// opts.Strict promotes every warning the facet collected into an error
// (finishPredictRoot); opts.EchoRequest echoes the request on
// env.Request as passed — the form the runtime facet echoes.
func ValidateFacetWithOptions(fileData io.ReadSeeker, req *types.FacetRequest, opts *PredictOptions) *descriptor.Envelope {
	var head cohortHead
	if req != nil {
		head = readerHead(fileData, req.Cohort, req.Union, req.UnionSourceField, "facet")
	}
	return validateFacetRoot(head, nil, req, opts)
}

// ValidateFacetUnion is ValidateFacetWithOptions for a facet whose
// Union names the members: the facet judged over the members' merged
// schema (unionHead — the shape rules, each member header-only, the
// merge) with the union's summed counts, the merge's divergences
// warned. members must align with req.Union (nil when the shape is
// refused: none is opened).
func ValidateFacetUnion(members []UnionSource, req *types.FacetRequest, opts *PredictOptions) *descriptor.Envelope {
	if req == nil {
		return validateFacetRoot(nil, nil, nil, opts)
	}
	var warns []encx.CohesionWarning
	return validateFacetRoot(unionHead(members, req.Cohort, req.Union, req.UnionSourceField, &warns), &warns, req, opts)
}

// validateFacetRoot is ValidateFacetWithOptions over head; warns
// receives a union head's merge divergences (nil for one cohort).
func validateFacetRoot(head cohortHead, warns *[]encx.CohesionWarning, req *types.FacetRequest, opts *PredictOptions) *descriptor.Envelope {
	if opts == nil {
		opts = &PredictOptions{}
	}
	env := validateFacetWithOptions(head, warns, req, opts)
	result := env.Data.(*FacetValidationResult)
	finishPredictRoot(env, opts, func() { result.Valid = false }, func() any {
		if req == nil {
			return nil
		}
		return req
	})
	return env
}

// validateFacetWithOptions is ValidateFacetWithOptions before the
// Strict and echo pass.
func validateFacetWithOptions(head cohortHead, warns *[]encx.CohesionWarning, req *types.FacetRequest, opts *PredictOptions) *descriptor.Envelope {
	snap := opts.Extensions
	result := &FacetValidationResult{
		Valid:           true,
		Request:         req,
		OverlaysApplied: []descriptor.OverlayAppliedDescriptor{},
		OverlayCost:     map[string]float64{},
	}
	env := descriptor.NewEnvelope(result)

	if req == nil {
		env.AddError(string(errors.SERVICE_VALIDATION), "facet request is required", nil)
		result.Valid = false
		return env
	}
	// A slot the instance hides is an unknown field, refused before
	// anything else — the runtime's order.
	if serr := SlotRefusal(req, opts.instance()); serr != nil {
		addCodedError(env, serr)
		result.Valid = false
		return env
	}
	// The request's `models` — the runtime loads them right after the
	// slot gate; a refusal stops it there.
	models, _, lerr := predictModels(model.Refs{Models: req.Models, Params: req.Params}, opts.populations(), opts)
	if lerr != nil {
		addCodedError(env, lerr)
		result.Valid = false
		return env
	}
	// The extension filterers' expression-capable params, judged over
	// the facet's params and models — the runtime resolves them right
	// after it binds the models.
	result.UnresolvedScalars = validateFacetExtensionScalars(env, req, models, opts)
	// Multiplicity on the overlays — the pass FacetSchema runs right
	// after the slot gate (ResolveFacetMultiplicity).
	facetPlan, merr := ResolveFacetMultiplicity(req, opts.DefaultMultiplicity, opts.instance())
	if merr != nil {
		addCodedError(env, merr)
		result.Valid = false
	}

	// The cohort's schema and header counts — a single file's
	// length-derived record count, or a shard archive's canonical schema
	// and per-shard header counts: the figures the pre-flight reads off
	// the cohort Open returns (Service.cohortCounts). Never a record.
	schema, counts, fault := head(false)
	if fault != nil {
		env.AddError(string(fault.code), fault.message, fault.details)
		result.Valid = false
		return env
	}
	if warns != nil {
		addUnionWarnings(env, *warns)
	}

	result.SchemaInfo = &descriptor.PredictSchemaInfo{FieldCount: len(schema.Fields)}
	for _, f := range schema.Fields {
		result.SchemaInfo.Fields = append(result.SchemaInfo.Fields, f.Name)
	}

	if len(req.Fields) == 0 {
		env.AddError(string(errors.SERVICE_VALIDATION), "facet request requires at least one field", nil)
	}
	if req.DiscreteTopK < 0 {
		env.AddError(string(errors.SERVICE_VALIDATION), "discrete_top_k must be >= 0", nil)
	}
	if req.DiscreteTopK > 0 && req.DiscreteTopK < 5 {
		// The runtime's code for a cut value list: predict reads no
		// record, so it cautions on the cap alone (details carry only
		// discrete_top_k); the run reports each field it actually cut.
		env.AddWarning(string(errors.PULSE_FACET_VALUES_TRUNCATED),
			fmt.Sprintf("discrete_top_k=%d is unusually small; truncation will hide most distinct values", req.DiscreteTopK),
			map[string]any{"discrete_top_k": req.DiscreteTopK})
	}

	for _, p := range req.NumericPercentiles {
		if math.IsNaN(p) || !(p > 0 && p < 1) {
			env.AddError(string(errors.SERVICE_VALIDATION),
				fmt.Sprintf("numeric_percentiles entry %g must lie in (0, 1)", p),
				map[string]any{"percentile": p})
		}
	}

	if req.IncludeHistogram {
		if req.HistogramRange[0] >= req.HistogramRange[1] {
			env.AddError(string(errors.SERVICE_VALIDATION),
				"histogram_range requires min < max",
				map[string]any{"min": req.HistogramRange[0], "max": req.HistogramRange[1]})
		}
		if req.HistogramBins < 0 {
			env.AddError(string(errors.SERVICE_VALIDATION), "histogram_bins must be >= 0", nil)
		}
		if req.HistogramBins > 256 {
			env.AddError(string(errors.SERVICE_VALIDATION),
				"histogram_bins exceeds cap of 256",
				map[string]any{"requested": req.HistogramBins})
		}
	}

	for _, name := range req.Fields {
		f := schema.Field(name)
		if f == nil {
			env.AddError(string(errors.SERVICE_VALIDATION),
				fmt.Sprintf("facet field %q not found in schema", name),
				map[string]any{"field": name})
			continue
		}
		// A vec_* field is refused, as the run refuses it before any
		// record is read.
		if ce := FacetFieldTypeRefusal(f); ce != nil {
			addCodedError(env, ce)
			continue
		}
		for _, w := range FacetNotMeaningfulWarnings(req, f) {
			env.AddWarning(w.Code, w.Message, w.Details)
		}
	}

	for _, name := range req.AdditiveFields {
		f := schema.Field(name)
		if f == nil {
			env.AddError(string(errors.SERVICE_VALIDATION),
				fmt.Sprintf("additive field %q not found in schema", name),
				map[string]any{"field": name})
			continue
		}
		if ce := FacetFieldTypeRefusal(f); ce != nil {
			addCodedError(env, ce)
		}
		for _, fil := range req.Filterers {
			if fil == nil {
				continue
			}
			if opRoute(opts.instance(), fil.Type) == types.FILTER_EXPRESSION && filterExpressionMentionsField(fil.Expression, name) {
				env.AddError(string(errors.SERVICE_VALIDATION),
					fmt.Sprintf("additive field %q referenced inside FILTER_EXPRESSION; express the predicate as discrete filterers instead", name),
					map[string]any{"field": name, "expression": fil.Expression})
			}
		}
	}

	// Zones, then the shared filterer field-reference rule — the order
	// FacetSchema applies them in.
	if _, zerr := ResolveFacetZones(req, schema, opts.DefaultTimeZone, opts.ZoneLoader, opts.instance()); zerr != nil {
		addCodedError(env, zerr)
	}
	for _, ce := range fieldRefRefusalsWithModels(&types.Request{Filterers: req.Filterers, TimeZoneField: req.TimeZoneField, Params: req.Params}, schema, snap, opts.instance(), models) {
		addCodedError(env, ce)
	}
	// The accepted-types table's filterer type refusals, as FacetSchema's
	// filterer construction raises them.
	validateFieldAcceptance(env, &types.Request{Filterers: req.Filterers}, schema, opts.instance(), nil)
	validateFilterValues(env, req.Filterers, schema, opts.instance())
	validateFilterConfig(env, req.Filterers, schema, opts.instance())

	// Instance resource limits — the rule FacetSchema's pre-flight
	// refuses with (FacetLimitRefusal), right after its field
	// references, on the same header count (an archive's directory and
	// largest shard, as the run reads them).
	fs := FacetLimitFindings(req, schema, opts.instance().Limits(), LimitInputs{
		Records:        counts.Records,
		ShardRecords:   counts.ShardRecords,
		DirectoryBytes: counts.DirectoryBytes,
		JoinRightRows:  -1,
	})
	result.LimitFindings = limitFindingsDescriptor(fs)
	for _, f := range fs {
		if f.Grade == limits.Certain {
			addCodedError(env, f.Err())
		}
	}

	// Validate label bindings against the resolved schema. Facet has no
	// projected output columns beyond the requested fields, so the extra
	// set is empty — augment-mode collision detection only checks the
	// schema namespace.
	ValidateLabels(env, req.Labels, schema, snap, opts.instance(), nil)

	// Validate FACET-host overlay specs. Per-kind contracts live in
	// internal/descriptor/overlay_facet.go; the validator is no-op when
	// req.Overlays is empty so the no-overlay envelope shape stays
	// byte-identical to the legacy Facet path.
	ValidateFacetOverlaysWithOptions(env, req, schema, opts)

	// The extension filterers' own spec-only Validate hooks — only on a
	// request every rule above accepted, as on the Request root
	// (validateExtensionSpecs): FacetSchema builds its filterers past
	// its own rules.
	if len(env.Errors) == 0 {
		validateFacetExtensionSpecs(env, req, models, opts)
	}

	// Populate the FACET-host predict surface (OverlaysApplied + OverlayCost)
	// per kind-catalog-v1 PRD §I-FR-I3. The four FACET-host kinds route
	// onto the FacetValidationResult — sibling to the Request-host
	// PredictResult emission. The populator walks every spec regardless of
	// whether ValidateFacetOverlays surfaced errors so LLM callers see the
	// catalog identity of the spec the engine would attempt to dispatch.
	populateFacetOverlayDescriptors(result, req, opts)

	// Multiple-comparison trigger data and the fit-for-purpose
	// advisories — computed whether or not the request is valid, never a
	// warning, and dropped per Options.SuppressAdvisories.
	if merr == nil && opts.instance().Enabled(featMultiplicity) {
		result.PValues = countFacetPValues(req, facetPlan, opts)
	}
	result.Advisories = facetAdvisories(facetPlan, result.PValues, opts)

	if len(env.Errors) > 0 {
		result.Valid = false
	}
	return env
}

// ValidateFacetFromBytes is a convenience wrapper that creates a reader
// from bytes.
func ValidateFacetFromBytes(data []byte, req *types.FacetRequest) *descriptor.Envelope {
	return ValidateFacet(bytes.NewReader(data), req)
}

// FacetNotMeaningfulWarnings are the PULSE_AGG_NOT_MEANINGFUL_FOR_CATEGORICAL
// warnings for one faceted field: numeric_percentiles and
// include_histogram compute nothing for a non-numeric field (the
// discrete arm has no numeric summary), so each one set says so — in
// that order. Predict adds them to the envelope; the runtime
// (service.facetSchema) appends them to FacetResult.Warnings as coded
// entries, so the two sides carry the same count, wording and details.
//
// A labelled integer-coded field (FacetCodedField) is tallied as
// discrete codes, so it is non-numeric here.
func FacetNotMeaningfulWarnings(req *types.FacetRequest, f *encoding.Field) []descriptor.EnvelopeEntry {
	if req == nil || f == nil || (FacetIsNumeric(f.Type) && !FacetCodedField(req, f)) {
		return nil
	}
	var out []descriptor.EnvelopeEntry
	add := func(slot string) {
		out = append(out, descriptor.EnvelopeEntry{
			Code:    string(errors.PULSE_AGG_NOT_MEANINGFUL_FOR_CATEGORICAL),
			Message: fmt.Sprintf("%s ignored for non-numeric field %q (type %s)", slot, f.Name, f.Type.String()),
			Details: map[string]any{"field": f.Name, "type": f.Type.String()},
		})
	}
	if len(req.NumericPercentiles) > 0 {
		add("numeric_percentiles")
	}
	if req.IncludeHistogram {
		add("include_histogram")
	}
	return out
}

// FacetCodedField reports whether a rich facet tallies f as discrete
// per-code counts rather than a numeric summary: f is an integer-coded
// field (u4 / u8 / u16 / u32, labelcodes.CodeMax) and an augment-mode
// label binding of req names it. Each stored integer is then one
// discrete value (its decimal spelling), counted, ordered and capped by
// the categorical rules (discrete_top_k, Options.Limits.MaxGroups), and
// the binding's "<field>_label" sibling FacetField carries the labels.
// Without such a binding the field keeps its numeric summary,
// byte-identically. The one rule predict (FacetNotMeaningfulWarnings,
// FacetGroupBound, the overlay host-arm gate) and the runtime
// accumulator choice (service.facetSchema) share.
func FacetCodedField(req *types.FacetRequest, f *encoding.Field) bool {
	if req == nil || f == nil || len(req.Labels) == 0 {
		return false
	}
	if _, ok := labelcodes.CodeMax(f.Type); !ok {
		return false
	}
	for _, b := range req.Labels {
		if b != nil && b.Field == f.Name && b.LabelModeOrDefault() == types.LabelModeAugment {
			return true
		}
	}
	return false
}

// FacetTypeUnsupported is the refusal of a facet over field f, whose
// type the facet does not list or summarise: SERVICE_VALIDATION
// "facet does not support field type <type>", details {field, type}.
func FacetTypeUnsupported(f *encoding.Field) *errors.CodedError {
	return errors.NewCodedErrorWithDetails(errors.SERVICE_VALIDATION,
		fmt.Sprintf("facet does not support field type %s", f.Type.String()),
		map[string]any{"field": f.Name, "type": f.Type.String()})
}

// FacetFieldTypeRefusal is the rich facet's (FacetSchema's) field-type
// rule for a faceted or additive field f: a categorical or packed_bool
// field is tallied as discrete values, a set_* field per member (Kind
// "set"), a FacetIsNumeric field — a datetime included, over epoch
// seconds — summarised numerically (or, coded, as discrete codes); a
// vec_* field is refused FacetTypeUnsupported, as is any type no arm
// names. The one rule predict (validateFacetWithOptions) and the
// runtime (service's validateFacetSchemaRequest, before any record is
// read) share.
func FacetFieldTypeRefusal(f *encoding.Field) *errors.CodedError {
	if f == nil || f.Type.IsCategorical() || f.Type.IsSet() || f.Type == encoding.FieldTypePackedBool || FacetIsNumeric(f.Type) {
		return nil
	}
	return FacetTypeUnsupported(f)
}

// FacetIsNumeric is the facet-side numeric predicate: the field types
// a rich facet summarises numerically (FacetNumeric) — u4–u64, f32,
// f64, decimal128, date (epoch days) and datetime (epoch seconds). The
// one predicate predict (FacetNotMeaningfulWarnings, the overlay
// host-arm gate) and the runtime accumulator choice
// (service.newKindAccumulator) share. It intentionally excludes the
// bit-packed bool encoding (packed_bool): a histogram or percentile
// profile over a binary indicator is degenerate, so it is tallied as
// discrete "1" / "0" instead. Canonical broader predicate:
// encoding.FieldType.IsNumericForAnalytics.
func FacetIsNumeric(t encoding.FieldType) bool {
	switch t {
	case encoding.FieldTypeU4,
		encoding.FieldTypeU8, encoding.FieldTypeU16, encoding.FieldTypeU32, encoding.FieldTypeU64,
		encoding.FieldTypeF32, encoding.FieldTypeF64,
		encoding.FieldTypeDate, encoding.FieldTypeDateTime,
		encoding.FieldTypeDecimal128:
		return true
	}
	return false
}

// filterExpressionMentionsField returns true when expr references field
// as a standalone identifier. Mirrors the runtime helper inside service
// so descriptor stays free of service / processing imports.
func filterExpressionMentionsField(expr, field string) bool {
	if expr == "" || field == "" {
		return false
	}
	for i := 0; i+len(field) <= len(expr); i++ {
		if expr[i:i+len(field)] != field {
			continue
		}
		left := i == 0 || !facetIdentChar(expr[i-1])
		right := i+len(field) == len(expr) || !facetIdentChar(expr[i+len(field)])
		if left && right {
			return true
		}
	}
	return false
}

func facetIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}
