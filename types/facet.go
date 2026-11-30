package types

// FacetRequest specifies a multi-field rich facet computation. It is the
// input shape consumed by pulse.FacetSchema. The simpler single-field
// pulse.Facet entry point accepts only (path, field) and returns
// distinct values; FacetSchema returns per-value counts, null tallies,
// numeric statistics, optional percentiles, optional histograms, and
// optional "additive" contribution counts.
type FacetRequest struct {
	// Cohort selects the .pulse file. Same shape as Request.Cohort.
	Cohort *Cohort `json:"cohort,omitempty"`

	// Union faces several labelled cohorts read as one record stream,
	// in place of Cohort. Same rules as Request.Union.
	Union []UnionMember `json:"union,omitempty"`

	// UnionSourceField names Union's virtual source field. Same rules
	// as Request.UnionSourceField.
	UnionSourceField string `json:"union_source_field,omitempty"`

	// Fields is the explicit list of fields to summarise. Empty is an
	// error.
	Fields []string `json:"fields"`

	// Filterers optionally narrow the record set before accumulation.
	// Same semantics as Request.Filterers.
	Filterers []*Filterer `json:"filterers,omitempty"`

	// AdditiveFields lists fields for which the engine computes
	// "contribution" counts — accumulated independently of the matching
	// base filter, with the named field's own predicates stripped so all
	// values are counted equally. Empty = no additive analysis.
	AdditiveFields []string `json:"additive_fields,omitempty"`

	// DiscreteTopK caps the number of distinct values returned per
	// discrete field. Zero = no cap (return all). Capped fields carry a
	// TruncatedAt count in the response so callers know what was dropped.
	DiscreteTopK int `json:"discrete_top_k,omitempty"`

	// NumericPercentiles lists percentile points (strictly in (0, 1)) to
	// compute for each numeric field. Nil/empty = none. Adding any
	// percentile forces the buffered execution path.
	NumericPercentiles []float64 `json:"numeric_percentiles,omitempty"`

	// IncludeHistogram, when true, computes a fixed-width histogram for
	// each numeric field with HistogramBins buckets. Defaults to 20 bins
	// when bins unset and IncludeHistogram=true. Streaming-compatible
	// only when HistogramRange is supplied.
	IncludeHistogram bool `json:"include_histogram,omitempty"`

	// HistogramBins is the bucket count when IncludeHistogram is true.
	// Defaults to 20 when zero. Capped at 256.
	HistogramBins int `json:"histogram_bins,omitempty"`

	// HistogramRange supplies the [min, max] bounds for fixed-width
	// histogram binning. Required when IncludeHistogram is true. The two
	// values must satisfy min < max.
	HistogramRange [2]float64 `json:"histogram_range,omitempty"`

	// Labels rewrites or augments per-value keys in the response
	// using embedder-registered label tables. Each binding's Field
	// must appear in Fields and reference a categorical column or an
	// integer-coded u4–u32 one (augment only). An augment binding on
	// an integer-coded field makes its entry discrete — per-code
	// counts keyed by the code's decimal spelling, under the
	// categorical order, DiscreteTopK cut and MaxGroups limit — with a
	// "<field>_label" sibling; unbound, the field stays numeric. See
	// types.LabelBinding for semantics.
	Labels []*LabelBinding `json:"labels,omitempty"`

	// Overlays is the list of FACET-host overlay-layer specifications
	// that decorate the primary FacetResult with derived projections —
	// per-value population-comparison indices (OVERLAY_INDEX_VS_POP),
	// z-scores (OVERLAY_ZSCORE_VS_POP), goodness-of-fit χ² statistics
	// (OVERLAY_CHISQ_VS_POP), and Kolmogorov-Smirnov distances
	// (OVERLAY_KS_VS_POP). Each spec produces one OverlayLayer in
	// FacetResult.Overlays in matching order. Per-kind semantics,
	// required Ref fields, and host-field selection live in the
	// overlay catalog (see types/overlay.go) and skills/overlay-system.md.
	// The four FACET-host kinds are registered; the host-field the overlay
	// decorates is read from OverlaySpec.Params["field"] (which MUST
	// reference one of FacetRequest.Fields) — when the FacetRequest
	// declares exactly one Field the slot may be omitted.
	Overlays []OverlaySpec `json:"overlays,omitempty"`

	// TimeZone is the request-level IANA zone (`"UTC"` or an
	// `Area/Location` name) inherited by every zone-capable filterer
	// that sets no `tz` of its own. Empty inherits
	// pulse.Options.DefaultTimeZone, then UTC.
	TimeZone string `json:"time_zone,omitempty"`

	// TimeZoneField is the request-level per-row zone: a categorical
	// cohort field of IANA zone names inherited by every zone-capable
	// filterer that sets neither `tz` nor `tz_field`. It takes
	// precedence over TimeZone for those filterers.
	TimeZoneField string `json:"time_zone_field,omitempty"`

	// Models loads saved model files by name for the filterers' coef()
	// calls — the Request.Models contract. Gated by capability:models.
	Models []ModelRef `json:"models,omitempty"`

	// Params names constants the filterers' expressions read,
	// read-only, as params.<name> — the Request.Params contract: the
	// same value rules (a number, string or bool, or a list of one of
	// those kinds; never null) and the same refusals
	// (PULSE_PARAMS_INVALID, PULSE_PARAMS_UNDECLARED,
	// PULSE_PARAMS_FIELD_COLLISION). A facet often summarises the
	// population a filtered analysis runs over, so the filter the two
	// share reads the same values. Nil declares none. Gated by
	// capability:params.
	Params Params `json:"params,omitempty"`
}

// FacetResult is the response shape returned by pulse.FacetSchema.
type FacetResult struct {
	// Fields maps each requested field name to its summary.
	Fields map[string]*FacetField `json:"fields"`

	// Additive maps each AdditiveFields entry to its independent
	// contribution counts. Same FacetField shape; values reflect counts
	// with the field's own filter predicates stripped.
	Additive map[string]*FacetField `json:"additive,omitempty"`

	// TotalRecords is the cohort's header record count (unfiltered).
	TotalRecords int64 `json:"total_records"`

	// FilteredRecords is the count of records passing Filterers.
	FilteredRecords int64 `json:"filtered_records"`

	// Warnings carry the run's coded diagnostics, {code, message,
	// details} entries in the shape Response.Warnings uses:
	// PULSE_FACET_VALUES_TRUNCATED (discrete_top_k cut a field's values),
	// PULSE_AGG_NOT_MEANINGFUL_FOR_CATEGORICAL (predict's warning and
	// details), the label resolver's PULSE_LABEL_* and every FACET-host
	// overlay warning.
	Warnings []*ResponseWarning `json:"warnings,omitempty"`

	// Overlays carries the executed FACET-host overlay layers, one
	// entry per FacetRequest.Overlays spec in matching order. Each
	// layer holds its derived payload (scalar / series) plus optional
	// renderer-friendly summary metadata. Omitted entirely when the
	// originating FacetRequest had no overlays — the no-overlay shape
	// is byte-identical to the overlay-free FacetResult JSON output.
	Overlays []OverlayLayer `json:"overlays,omitempty"`
}

// FacetField wraps a discrete, numeric or set summary.
type FacetField struct {
	// Kind is "discrete" | "numeric" | "set". An integer-coded field is
	// "numeric" unless an augment label binding names it; a datetime
	// field is "numeric" over epoch seconds; a set_* field is "set".
	// New Kind values may be added in a minor release: a client that
	// switches on Kind must give an unknown value a default arm.
	Kind string `json:"kind"`

	// TypeName is the field's Pulse type as a string ("u8", "f64",
	// "categorical_u16", ...).
	TypeName string `json:"type_name"`

	// Description is the field's schema description.
	Description string `json:"description,omitempty"`

	// NullCount is the number of filtered records where this field was
	// null.
	NullCount int64 `json:"null_count"`

	// Discrete is non-nil when Kind == "discrete".
	Discrete *FacetDiscrete `json:"discrete,omitempty"`

	// Numeric is non-nil when Kind == "numeric".
	Numeric *FacetNumeric `json:"numeric,omitempty"`

	// Set is non-nil when Kind == "set".
	Set *FacetSet `json:"set,omitempty"`
}

// FacetSet summarises a set_* (multi-response) field: how many
// filtered records hold each member. A record counts once for every
// member its mask selects, so the member counts may sum past the
// record count. A record whose mask selects nothing (an empty
// selection) counts in EmptyCount, never in FacetField.NullCount — a
// null cell is the field's absence, an empty mask a present "none".
type FacetSet struct {
	// Members is the per-member count list, each Value the member's
	// dictionary label, sorted descending by count (ties ascending by
	// value) — the FacetDiscrete.Values order. Only members some record
	// holds are listed.
	Members []FacetValueCount `json:"members"`

	// EmptyCount is the number of filtered records whose mask selects
	// no member.
	EmptyCount int64 `json:"empty_count"`

	// DistinctCount is the number of distinct members held by at least
	// one record. May exceed len(Members) when DiscreteTopK was set.
	DistinctCount int64 `json:"distinct_count"`

	// TruncatedAt is the count of members dropped by DiscreteTopK
	// truncation. Zero means no cap was applied.
	TruncatedAt int `json:"truncated_at,omitempty"`
}

// FacetDiscrete summarises a categorical/boolean field.
type FacetDiscrete struct {
	// Values is the per-value count list, sorted descending by count
	// (ties broken ascending by value-string for determinism).
	Values []FacetValueCount `json:"values"`

	// DistinctCount is the total distinct non-null values seen. May
	// exceed len(Values) when DiscreteTopK was set.
	DistinctCount int64 `json:"distinct_count"`

	// TruncatedAt is the count of values dropped by DiscreteTopK
	// truncation. Zero means no cap was applied.
	TruncatedAt int `json:"truncated_at,omitempty"`
}

// FacetValueCount is one value/count tuple inside FacetDiscrete.Values.
type FacetValueCount struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
}

// FacetNumeric summarises a numeric field. Min, Max, Mean, StdDev, Sum,
// and Count are always populated; Percentiles and Histogram are
// populated when the request asked for them. Over a datetime field
// every figure is in epoch seconds and MinISO / MaxISO spell the two
// bounds as RFC 3339 instants.
type FacetNumeric struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
	// MinISO and MaxISO are set only for a datetime field holding at
	// least one non-null value: Min and Max as RFC 3339 literals on the
	// wall clock of the facet's zone with its numeric offset
	// (2026-03-29T03:30:00+02:00), or the UTC `Z` form when that zone is
	// UTC, UTC-equivalent or read per row. Each re-parses to its bound.
	MinISO      string             `json:"min_iso,omitempty"`
	MaxISO      string             `json:"max_iso,omitempty"`
	Mean        float64            `json:"mean"`
	StdDev      float64            `json:"stddev"`
	Count       int64              `json:"count"`
	Sum         float64            `json:"sum"`
	Percentiles map[string]float64 `json:"percentiles,omitempty"`
	Histogram   *FacetHistogram    `json:"histogram,omitempty"`
}

// FacetHistogram is a fixed-width binning of a numeric field. Bins is a
// slice of length HistogramBins; bin i covers [Min + i*step, Min +
// (i+1)*step) where step = (Max-Min)/HistogramBins. Values that fall on
// Max land in the last bin.
type FacetHistogram struct {
	Min  float64 `json:"min"`
	Max  float64 `json:"max"`
	Bins []int64 `json:"bins"`
}
