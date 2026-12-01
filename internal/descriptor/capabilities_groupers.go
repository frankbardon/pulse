package descriptor

import (
	"github.com/frankbardon/pulse/types"

	"github.com/frankbardon/pulse/descriptor"
	"github.com/frankbardon/pulse/internal/fieldaccept"
)

// universalGrouperFloorKeys is the {total_n, n_null} pair every grouper's
// component schema declares. The orchestrator's universal-floor pass
// emits these keys unconditionally so embedders can rely on them being
// present even when MetaGrouper returns an empty extra map. Declared
// centrally so the floor stays byte-equal across every entry.
//
// Note these names differ from the aggregator floor ({n, n_null}) by
// design — groupers partition all post-filter records (`total_n`), not
// just non-null inputs, and the null-bucket count (`n_null`) is the
// records that landed in the null/skip path during partition.
func universalGrouperFloorKeys() []descriptor.ComponentKey {
	return []descriptor.ComponentKey{
		{Name: "total_n", Type: "int", Description: "Total records partitioned across all buckets (post-filter)."},
		{Name: "n_null", Type: "int", Description: "Records that landed in the null/skip path (no bucket assignment)."},
	}
}

// groupSchema composes a ComponentSchema by prepending the universal
// grouper floor to the operator-specific keys (in emission order) and
// tagging the result with the operator's mergeability classification.
// Keep the extra slice nil for floor-only operators so the call site
// stays clean.
func groupSchema(merge descriptor.ComponentsMergeability, extra ...descriptor.ComponentKey) descriptor.ComponentSchema {
	floor := universalGrouperFloorKeys()
	keys := make([]descriptor.ComponentKey, 0, len(floor)+len(extra))
	keys = append(keys, floor...)
	keys = append(keys, extra...)
	return descriptor.ComponentSchema{Keys: keys, Mergeability: merge}
}

// grouperCapabilities returns the metadata for every registered
// GrouperFactory.
//
// Group.Include ordering note: for the groupers that honour
// Group.Include (GROUP_CATEGORY on the label string, GROUP_SET_VALUE on
// the pipe-joined composite key, GROUP_SET_PER_ELEMENT on each individual
// fan-out label, GROUP_DATE on its calendar key, GROUP_DATE_RANGES on the
// range label) a non-empty Include is order-significant — output buckets
// emit in the order values are listed in Include, across both the plain
// grouped payload (Response.Data + Response.Components buckets) and each
// crosstab axis independently (an axis without Include keeps the
// grouper's own key order). An empty or absent Include preserves that
// order — the keyOrderer rank (GROUP_DATE day_of_week Monday first, a
// range grouper's supplied order), else alphabetical (dict-index for
// GROUP_SET_PER_ELEMENT; chronological for the other GROUP_DATE keys). Include values that match
// zero records are still dropped, never emitted as empty buckets. This is
// a runtime emission-ordering property only — no ComponentSchema key,
// capability shape, or manifest field changes, so the descriptor surface
// (and its goldens) is unaffected.
func grouperCapabilities() []descriptor.Operator {
	return []descriptor.Operator{
		{
			Name:          string(types.GROUP_CATEGORY),
			Category:      "grouper",
			Description:   "Partition records by exact field value; ideal for categorical fields. Set columns are not partitionable by value here — use GROUP_SET_VALUE or GROUP_SET_PER_ELEMENT.",
			AcceptsTypes:  tableAcceptsTypes(types.GROUP_CATEGORY),
			EmitsTypeNote: "string group key per row",
			Streamable:    true,
			ComponentSchema: groupSchema(descriptor.Mergeable,
				descriptor.ComponentKey{Name: "dict_size", Type: "int", Description: "Number of distinct values observed across all buckets (cardinality of the partition key)."},
				descriptor.ComponentKey{Name: "buckets", Type: "[]bucket", Description: "Per-bucket records, ordered by emission; each entry carries {key, label, count}."},
			),
		},
		{
			Name:        string(types.GROUP_DATE),
			Category:    "grouper",
			Description: "Partition date-typed records by a calendar component (year, quarter, month, week, day, hour, hour_of_day, day_of_week). A datetime field is read on the local wall clock of its resolved zone (UTC by default): its calendar day, or for component=hour / hour_of_day its wall-clock hour (datetime only). Keys emit chronologically; day_of_week Monday to Sunday, hour_of_day 00 to 23. The slot's include restricts the keys and sets their order. Optional week_start picks the day a week begins; optional fiscal_offset shifts year/quarter bucketing onto a fiscal calendar with end-year labels (FY-prefixed keys).",
			Params: []descriptor.Param{
				{
					Name:        "component",
					Type:        "enum",
					Required:    false,
					Default:     "month",
					Description: "Calendar component to bucket by.",
					EnumValues:  []string{"day", "day_of_week", "hour", "hour_of_day", "month", "quarter", "week", "year"},
				},
				{
					Name:        "week_start",
					Type:        "enum",
					Required:    false,
					Default:     "monday",
					Description: "Day a week bucket begins on; valid only with component=week. monday (default) keeps ISO-8601 week keys (2026-W09); any other day keys a week by the date of its first day (2026-03-01), and period_start / period_end follow it.",
					EnumValues:  []string{"friday", "monday", "saturday", "sunday", "thursday", "tuesday", "wednesday"},
				},
				{
					Name:        "fiscal_offset",
					Type:        "int",
					Required:    false,
					Default:     0,
					Description: "Months after January when the fiscal year starts; valid only with component=year or component=quarter. Range [-11, 11]; offsets normalise mod 12 (offset=-3 == offset=9 => October start). 0 (default) = calendar year. Non-zero offsets prefix keys with FY using the end-year convention (Apr 2024-Mar 2025 with offset=3 => FY2025).",
				},
				{
					Name:        "frequency",
					Type:        "enum",
					Required:    false,
					Description: "Not a bucketing knob: the OVERLAY_YOY frequency an overlay on this date grouper inherits when its own params carry none (the grouper's buckets are set by component alone).",
					EnumValues:  []string{"annual", "daily", "hourly", "monthly", "quarterly", "weekly"},
				},
			},
			AcceptsTypes:   []string{"date", "datetime"},
			EmitsTypeNote:  "string group key per row (e.g. 2024-Q1, 2024-01, FY2025-Q1, 2026-W09, 2026-03-29T03, Monday, 09)",
			Streamable:     false,
			StreamableHint: "Use GROUP_CATEGORY on an ATTR_DATE_PART output column for a streaming-friendly substitute.",
			ComponentSchema: groupSchema(descriptor.Mergeable,
				descriptor.ComponentKey{Name: "granularity", Type: "string", Description: "Calendar component used to bucket (hour, hour_of_day, day, day_of_week, week, month, quarter, year)."},
				descriptor.ComponentKey{Name: "range_start", Type: "string", Description: "ISO date string of the earliest period observed (YYYY-MM-DDTHH for component=hour)."},
				descriptor.ComponentKey{Name: "range_end", Type: "string", Description: "ISO date string of the latest period observed (YYYY-MM-DDTHH for component=hour)."},
				descriptor.ComponentKey{Name: "n_buckets", Type: "int", Description: "Number of distinct calendar buckets observed."},
				descriptor.ComponentKey{Name: "buckets", Type: "[]bucket", Description: "Per-bucket records, ordered by emission; each entry carries {key, period_start, period_end, count}. Under return.date_instants a bucket also carries period_start_at: the RFC 3339 instant, with its UTC offset, at which its period begins in the slot's zone (local midnight; an hour's start, the earlier instant of a fall-back hour). Absent where the bucket has no single instant: a per-row zone field, a date column, fiscal_offset, day_of_week and hour_of_day."},
			),
		},
		{
			Name:        string(types.GROUP_DATE_RANGES),
			Category:    "grouper",
			Description: "Partition date-typed records by a set of inline labeled date ranges ({label, start, end}); the bucket key is the matching range's label. A datetime field is read as the local calendar day of its resolved zone (UTC by default) before matching. Out-of-range rows land in a configurable unmatched bucket (default label \"unmatched\"). Buckets emit in supplied range order, the unmatched bucket last; The slot's include restricts the labels and sets their order.",
			Params: []descriptor.Param{
				{
					Name:        "ranges",
					Type:        "array",
					Required:    true,
					Description: "Ordered list of {label, start, end} labeled date ranges. start/end are ISO date literals; an omitted/empty bound is open. Bounds are inclusive; ranges must be non-overlapping with distinct labels.",
				},
				{
					Name:        "unmatched_label",
					Type:        "string",
					Required:    false,
					Default:     "unmatched",
					Description: "Bucket label for rows outside every configured range. Must not collide with a range label.",
				},
				{
					Name:        "table",
					Type:        "string",
					Required:    false,
					Description: "Name of a registered DATE range table (Extensions.RangeTables / PULSE_RANGE_TABLES_DIR, bounds ISO date strings) to bucket by instead of inline ranges; give exactly one of ranges and table. A numeric table is refused (PULSE_RANGE_TABLE_KIND_MISMATCH).",
				},
			},
			AcceptsTypes:  tableAcceptsTypes(types.GROUP_DATE_RANGES),
			EmitsTypeNote: "labeled range key per row (the matching range's label, or the unmatched label)",
			Streamable:    true,
			ComponentSchema: groupSchema(descriptor.Mergeable,
				descriptor.ComponentKey{Name: "n_ranges", Type: "int", Description: "Number of configured labeled date ranges."},
				descriptor.ComponentKey{Name: "unmatched_label", Type: "string", Description: "Bucket label used for rows outside every configured range."},
				descriptor.ComponentKey{Name: "buckets", Type: "[]bucket", Description: "Per-bucket records in supplied range order (unmatched last when observed); each entry carries {key, label, count}."},
			),
		},
		{
			Name:        string(types.GROUP_NUMERIC_RANGES),
			Category:    "grouper",
			Description: "Partition numeric records by a set of labeled half-open ranges ({label, start, end} covers [start, end)); the bucket key is the matching range's label. Ranges come inline or from a numeric range table. Out-of-range rows land in a configurable unmatched bucket (default label \"unmatched\"). Buckets emit in supplied range order, the unmatched bucket last.",
			Params: []descriptor.Param{
				{
					Name:        "ranges",
					Type:        "array",
					Required:    true,
					Description: "Ordered list of {label, start, end} labeled numeric ranges. start/end are JSON numbers; an omitted/null bound is open. Bounds are half-open [start, end) — [0, 91) and [91, 104) are adjacent, not overlapping, and an integer 91 lands in the second; ranges must be non-overlapping with distinct labels.",
				},
				{
					Name:        "unmatched_label",
					Type:        "string",
					Required:    false,
					Default:     "unmatched",
					Description: "Bucket label for rows outside every configured range. Must not collide with a range label.",
				},
				{
					Name:        "table",
					Type:        "string",
					Required:    false,
					Description: "Name of a registered NUMERIC range table (Extensions.RangeTables / PULSE_RANGE_TABLES_DIR, bounds JSON numbers) to bucket by instead of inline ranges; give exactly one of ranges and table. A date table is refused (PULSE_RANGE_TABLE_KIND_MISMATCH).",
				},
			},
			AcceptsTypes:  tableAcceptsTypes(types.GROUP_NUMERIC_RANGES),
			EmitsTypeNote: "labeled range key per row (the matching range's label, or the unmatched label)",
			Streamable:    true,
			ComponentSchema: groupSchema(descriptor.Mergeable,
				descriptor.ComponentKey{Name: "n_ranges", Type: "int", Description: "Number of configured labeled numeric ranges."},
				descriptor.ComponentKey{Name: "unmatched_label", Type: "string", Description: "Bucket label used for rows outside every configured range."},
				descriptor.ComponentKey{Name: "buckets", Type: "[]bucket", Description: "Per-bucket records in supplied range order (unmatched last when observed); each entry carries {key, label, count}."},
			),
		},
		{
			Name:        string(types.GROUP_KMEANS),
			Category:    "grouper",
			Description: "Segment records into k clusters by seeded, deterministic k-means (Euclidean, k-means++ starts then Lloyd) over the p members of vector / fields (exactly one; no field). Keys cluster_1..cluster_k, numbered and emitted by descending size; the key column is GROUP_KMEANS_<vector or first fields entry>. A row with a null member is skipped (n_null). Labels depend only on the member tuples, never on row order, shard order or worker count.",
			Params: []descriptor.Param{
				{Name: "k", Type: "int", Required: true, Description: "Cluster count, at least 2; refused at run time above the number of distinct member tuples."},
				{Name: "seed", Type: "int", Default: 0, Description: "PRNG seed (int64) for the k-means++ starts; 0 means a fixed default, never time-derived."},
				{Name: "max_iter", Type: "int", Default: 100, Description: "Lloyd iteration cap per start; a best start that hits it warns PULSE_MATRIX_NOT_CONVERGED."},
				{Name: "n_init", Type: "int", Default: 10, Description: "Number of seeded starts; the lowest within-cluster sum of squares wins, ties to the earliest."},
				{Name: "standardize", Type: "bool", Default: true, Description: "z-score each member (weighted mean, ddof = 1 sd over the clustered rows) before clustering."},
				{Name: "missing", Type: "enum", Default: "listwise", EnumValues: []string{"listwise"}, Description: "Missing-data mode; only listwise (a row with any null member joins no cluster)."},
				groupFitParam,
			},
			AcceptsTypes:   vectorMemberFieldTypes,
			EmitsTypeNote:  "cluster label per row (cluster_1 .. cluster_k, by descending size)",
			Streamable:     false,
			StreamableHint: "k-means fits over every row before any label exists; the request runs buffered and serially under DecodeWorkers / ShardWorkers, and a crosstab falls back to the buffered arm.",
			ComponentSchema: groupSchema(descriptor.None,
				descriptor.ComponentKey{Name: "k", Type: "int", Description: "Cluster count (params.k)."},
				descriptor.ComponentKey{Name: "seed", Type: "int", Description: "The resolved PRNG seed (params.seed 0 resolves to the fixed default)."},
				descriptor.ComponentKey{Name: "n_init", Type: "int", Description: "Seeded starts run (params.n_init)."},
				descriptor.ComponentKey{Name: "max_iter", Type: "int", Description: "Lloyd iteration cap per start (params.max_iter)."},
				descriptor.ComponentKey{Name: "standardize", Type: "bool", Description: "Whether members were z-scored before clustering."},
				descriptor.ComponentKey{Name: "members", Type: "[]string", Description: "The resolved member columns, axis order."},
				descriptor.ComponentKey{Name: "center", Type: "[]float64", Description: "Per-member standardization mean (0 when standardize is false)."},
				descriptor.ComponentKey{Name: "scale", Type: "[]float64", Description: "Per-member standardization sd (1 when standardize is false or a member has no spread)."},
				descriptor.ComponentKey{Name: "distinct_points", Type: "int", Description: "Distinct member tuples among the clustered rows."},
				descriptor.ComponentKey{Name: "buckets", Type: "[]bucket", Description: "Per-cluster records in emission (size) order; each carries {key, count, size, within_ss, centroid, centroid_standardized}: count is rows, size the (frequency-weighted) mass, centroid in original units."},
				descriptor.ComponentKey{Name: "total_ss", Type: "float64", Description: "Total sum of squares about the grand centroid, in the clustering space."},
				descriptor.ComponentKey{Name: "within_ss", Type: "float64", Description: "Total within-cluster sum of squares."},
				descriptor.ComponentKey{Name: "between_ss", Type: "float64", Description: "total_ss − within_ss."},
				descriptor.ComponentKey{Name: "between_ss_ratio", Type: "float64", Description: "between_ss / total_ss (null when total_ss is 0)."},
				descriptor.ComponentKey{Name: "iterations", Type: "int", Description: "Lloyd iterations the winning start ran."},
				descriptor.ComponentKey{Name: "converged", Type: "bool", Description: "Whether the winning start reached a fixed point before max_iter."},
				descriptor.ComponentKey{Name: "best_init", Type: "int", Description: "The winning start, 1-based."},
			),
		},
		{
			Name:        string(types.GROUP_QUANTILE),
			Category:    "grouper",
			Description: "Partition records into N equal-population quantile buckets (Q1..Q4 / D1..D10 / P1..P100).",
			Params: []descriptor.Param{
				{
					Name:        "interval",
					Type:        "int",
					Required:    false,
					Default:     4,
					Description: "Number of buckets. Conventional values 4 (quartiles), 10 (deciles), 100 (percentiles); set as the group slot's top-level interval, not in params. Default 4 (0 is the unset slot); a negative interval is refused PROCESSING_CONFIG, as is NaN, an infinite or fractional one, or one above 2147483647.",
					Slot:        true,
				},
				groupFitParam,
			},
			AcceptsTypes:   fieldaccept.TypeNames(string(types.GROUP_QUANTILE), fieldaccept.SlotField),
			EmitsTypeNote:  "bucket label per row (Qk / Dk / Pk)",
			Streamable:     false,
			StreamableHint: "Quantile cutoffs need the sorted value set; use GROUP_RANGE or GROUP_ROUNDED with known bounds for streaming.",
			ComponentSchema: groupSchema(descriptor.None,
				descriptor.ComponentKey{Name: "n_quantiles", Type: "int", Description: "Number of equal-population quantile buckets requested (the slot's interval)."},
				descriptor.ComponentKey{Name: "method", Type: "string", Description: "Quantile interpolation method (e.g. \"linear\")."},
				descriptor.ComponentKey{Name: "edges", Type: "[]float64", Description: "Sorted cutpoints separating adjacent quantile buckets."},
				descriptor.ComponentKey{Name: "buckets", Type: "[]bucket", Description: "Per-bucket records, ordered by emission; each entry carries {key, low, high, count}."},
			),
		},
		{
			Name:        string(types.GROUP_RANGE),
			Category:    "grouper",
			Description: "Partition numeric records into half-open ranges [a, b); the slot's interval sets the bucket width.",
			Params: []descriptor.Param{
				{
					Name:        "interval",
					Type:        "float",
					Required:    false,
					Default:     1,
					Description: "Bucket width on the value axis; set as the group slot's top-level interval, not in params. Default 1 (0 is the unset slot); a negative interval is refused PROCESSING_CONFIG, as is NaN or an infinite one. A slot that names a numeric field without a type gets GROUP_RANGE with interval 10 (smart default).",
					Slot:        true,
				},
			},
			AcceptsTypes:  fieldaccept.TypeNames(string(types.GROUP_RANGE), fieldaccept.SlotField),
			EmitsTypeNote: "string bucket label per row, \"low-high\" (e.g. \"10-20\" holds [10, 20))",
			Streamable:    true,
			ComponentSchema: groupSchema(descriptor.Mergeable,
				descriptor.ComponentKey{Name: "interval", Type: "float64", Description: "Bucket width on the value axis (the slot's interval)."},
				descriptor.ComponentKey{Name: "range_min", Type: "float64", Description: "Smallest non-null value observed across all buckets."},
				descriptor.ComponentKey{Name: "range_max", Type: "float64", Description: "Largest non-null value observed across all buckets."},
				descriptor.ComponentKey{Name: "n_buckets", Type: "int", Description: "Number of half-open range buckets emitted."},
				descriptor.ComponentKey{Name: "edges", Type: "[]float64", Description: "Sorted cutpoints separating adjacent range buckets."},
				descriptor.ComponentKey{Name: "buckets", Type: "[]bucket", Description: "Per-bucket records, ordered by emission; each entry carries {key, low, high, count}."},
				descriptor.ComponentKey{Name: "underflow_count", Type: "int", Description: "Records below the lowest configured bucket edge."},
				descriptor.ComponentKey{Name: "overflow_count", Type: "int", Description: "Records at or above the highest configured bucket edge."},
			),
		},
		{
			Name:        string(types.GROUP_ROUNDED),
			Category:    "grouper",
			Description: "Round each numeric value DOWN to a multiple of the slot's interval (floor, not nearest) and group by that scalar.",
			Params: []descriptor.Param{
				{
					Name:        "interval",
					Type:        "float",
					Required:    false,
					Default:     1,
					Description: "Rounding increment; set as the group slot's top-level interval, not in params. Default 1 (0 is the unset slot); a negative interval is refused PROCESSING_CONFIG, as is NaN or an infinite one.",
					Slot:        true,
				},
			},
			AcceptsTypes:  fieldaccept.TypeNames(string(types.GROUP_ROUNDED), fieldaccept.SlotField),
			EmitsTypeNote: "rounded numeric key per row",
			Streamable:    true,
			ComponentSchema: groupSchema(descriptor.Mergeable,
				descriptor.ComponentKey{Name: "precision", Type: "float64", Description: "Rounding increment used as the bucket scalar (the slot's interval)."},
				descriptor.ComponentKey{Name: "edges", Type: "[]float64", Description: "Sorted rounded scalars separating adjacent buckets."},
				descriptor.ComponentKey{Name: "buckets", Type: "[]bucket", Description: "Per-bucket records, ordered by emission; each entry carries {key, low, high, count}."},
			),
		},
		{
			Name:          string(types.GROUP_SET_VALUE),
			Category:      "grouper",
			Description:   "Partition rows by the exact set mask (one bucket per unique combination). Bucket key = sorted label list joined with \"|\".",
			AcceptsTypes:  tableAcceptsTypes(types.GROUP_SET_VALUE),
			EmitsTypeNote: "string bucket key per row (e.g. \"AMEX|VISA\")",
			Streamable:    true,
			ComponentSchema: groupSchema(descriptor.Mergeable,
				descriptor.ComponentKey{Name: "n_empty_mask", Type: "int", Description: "Records whose set mask was the empty selection (zero-bit mask is a valid distinct bucket from null)."},
				descriptor.ComponentKey{Name: "buckets", Type: "[]bucket", Description: "Per-bucket records, ordered by emission; each entry carries {key, count, labels} plus exactly one of mask (uint64, when the selection fits 64 bits) or mask_words ([]uint64, little-endian low word first, when a set_u128/set_u256 selection reaches bit 64 or above). The two are mutually exclusive: a uint64 mask carrying only the low word of a wide selection would be a plausible wrong number."},
			),
		},
		{
			Name:          string(types.GROUP_SET_PER_ELEMENT),
			Category:      "grouper",
			Description:   "Fan each row into one bucket per selected label (multi-key). Cardinality multiplies with set popcount. Streams.",
			AcceptsTypes:  tableAcceptsTypes(types.GROUP_SET_PER_ELEMENT),
			EmitsTypeNote: "string bucket key per selected label per row",
			Streamable:    true,
			ComponentSchema: groupSchema(descriptor.Mergeable,
				descriptor.ComponentKey{Name: "total_label_observations", Type: "int", Description: "Sum of buckets[].count across the partition; may exceed total_n because each row fans into one bucket per selected label."},
				descriptor.ComponentKey{Name: "buckets", Type: "[]bucket", Description: "Per-label records, ordered by emission; each entry carries {key, label, count, dict_index}."},
			),
		},
	}
}

// groupFitParam is params.fit on the data-dependent groupers
// (internal/groupfit; GROUP_QUANTILE, GROUP_KMEANS).
var groupFitParam = descriptor.Param{
	Name:       "fit",
	Type:       "enum",
	Default:    "global",
	EnumValues: []string{"global", "within"},
	Description: "Where the grouper is fitted. global: once over the whole filtered set, whatever its position (plain groups, crosstab and Compose alike). " +
		"within: refitted inside each bucket of the groupers before it (crosstab: rows, then columns), so [region, quartile] gives per-region quartiles. " +
		"On the outermost position (groups[0], crosstab rows[0]) within is a no-op. Any other value is refused PROCESSING_CONFIG on predict and at run time. " +
		"Under within the slot's components stay the whole-set fit's and add buckets, one per refit (predict refit_buckets); a refit refused on its bucket's data fails that bucket alone (PULSE_SLOT_FAILED).",
}
