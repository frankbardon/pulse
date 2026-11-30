```yaml
name: facet-design
description: Entry point for the FacetSchema endpoint — per-field summaries by kind (discrete, numeric, set), datetime ISO bounds, histograms, additive contribution counts, streamability tradeoffs, and which focused facet skill answers the population-overlay questions.
type: guide
kind: design
applies_to: facet
covers: [FacetRequest, FacetSchema, FacetField, FacetSet, additive_fields]
requires: [capability:facet]
```

# Facet design

Two entry points. `pulse.Facet(ctx, path, field)`: distinct values. `pulse.FacetSchema(ctx, *FacetRequest)` is the rich multi-field endpoint — counts, null tallies, streaming numeric stats, optional percentiles, fixed-width histograms, per-member set counts, additive contribution counts, FACET-host overlays.

```jsonc
{
  "cohort":              {"filename": "cohort.pulse"},
  "fields":              ["region", "age", "is_active"],
  "filterers":           [{"type":"<value filter>","field":"country","values":["US"]}],
  "additive_fields":     ["region"],
  "discrete_top_k":      50,
  "numeric_percentiles": [0.5, 0.95, 0.99],
  "include_histogram":   true,
  "histogram_bins":      20,
  "histogram_range":     [0.0, 100.0]
}
```

`FacetResult.Fields[i]` is one `FacetField` per `fields` entry; `FacetResult.Additive[F]` is one per `AdditiveFields` entry. Each `FacetField` has `Kind ∈ {discrete, numeric, set}`, source field type, description, null count, and one payload: `Discrete` (sorted desc by count, ties asc by value-string), `Numeric` (count/sum/min/max/mean/stddev via Welford; percentiles + histogram only when requested) or `Set` (per-member counts). New `Kind` values may be added — give an unknown one a default arm.

## Which skill answers what

| Question | Skill |
|---|---|
| Field kinds, top-K, percentiles, histograms, additive counts, streamability | this skill |
| Compare a facet with a population cohort (index, z-score, χ², KS); the set-host refusal | [`facet-overlays`](facet-overlays.md) |
| Wire keys of `pulse_facet_schema` / `pulse_facet` | [`tool-facet-schema`](tool-facet-schema.md) / [`tool-facet`](tool-facet.md) |

## Field-kind dispatch

Field type drives dispatch:

- `categorical_*` + `packed_bool` ⇒ discrete (dictionary fast path; bool emits `"1"`/`"0"`).
- All numeric / date / decimal ⇒ numeric, except a `u4`–`u32` field under an augment label binding: per-code counts ([`label-display`](label-display.md)).
- `datetime` ⇒ numeric over epoch SECONDS, plus `min_iso` / `max_iso`: the two bounds in RFC 3339 on the request `time_zone`'s clock, else the instance default zone's, else UTC; under a per-row zone (`time_zone_field`, or the cohort's default zone field) they are spelled in UTC.
- `set_*` ⇒ set: `{members: [{value, count}], empty_count, distinct_count, truncated_at}`. Members are labelled from the dictionary; a record counts once per member it holds, so member counts can sum past the record count. An empty selection counts in `empty_count`, never `null_count` (a null cell). The whole mask is read, so `set_u128` / `set_u256` members past bit 63 count.
- `vec_*` ⇒ refused `SERVICE_VALIDATION` (`facet does not support field type <type>`), faceted or additive, by predict too.

`numeric_percentiles` / `include_histogram` on a non-numeric field compute nothing: one `PULSE_AGG_NOT_MEANINGFUL_FOR_CATEGORICAL` warning each (predict and `FacetResult.Warnings`). Histograms require a numeric field plus caller-supplied `histogram_range` — no two-pass auto-range. A field's distinct values (a set field's distinct members) past `max_groups` refuse `PULSE_LIMIT_EXCEEDED`.

## TopK, percentiles, histograms

`discrete_top_k > 0` keeps top K by count (desc, ties asc), sets `Discrete.TruncatedAt = distinct - K`, warns `PULSE_FACET_VALUES_TRUNCATED`; a set field's members are cut the same way (`Set.TruncatedAt`). `numeric_percentiles` ∈ `(0,1)` force the buffered path per field (sort + linear interp). Keys serialise as `p<int>` or `p%g`. Values match the percentile aggregator. Histograms stream into fixed-width buckets; bin width `(max-min)/bins`; values outside `[min,max]` drop from the histogram (still feed mean/stddev/count). `histogram_bins` default 20, max 256.

## Additive contribution counts

For each `AdditiveFields` entry F, the engine builds a scope filter = base `Filterers` minus every clause targeting F, then runs a parallel discrete accumulator (a set accumulator for a `set_*` F). Result at `FacetResult.Additive[F]`. Answers "if I added V to my filter on F, how many records survive?" per V.

An additive field named inside an expression filter is rejected `SERVICE_VALIDATION` (the stripper cannot see into an expression body); filter it with an include / exclude value filter.

## Streamability

Single-pass when: no `numeric_percentiles`; AND `include_histogram=false` OR `histogram_range` supplied; AND every filterer is row-local. Buffered otherwise. Manifest: `manifest.facet.streamable_conditions`.

A filterer naming an unknown field — or, outside an expression filter, none — is refused by `FacetSchema` and predict alike with `Process`'s rule: `SERVICE_VALIDATION` `filter references unknown field: <f>`. Expression filters read the facet's `params` ([`request-params`](request-params.md)).

## Picking FacetSchema vs Process

- Distinct values of one field, no counts ⇒ `pulse.Facet`.
- Per-value counts or a numeric summary of N fields, each on its own ⇒ `FacetSchema`.
- "How many would survive if I added value V to my filter?" ⇒ `FacetSchema` with `additive_fields`.
- Counts or statistics split by a COMBINATION of keys ⇒ `Process` with `groups` + `aggregations` ([`grouper-design`](grouper-design.md)). FacetSchema is not a grouper — cross-tabs belong in `Process`.

## See

[`facet-overlays`](facet-overlays.md) (FACET-host population overlays) · [`overlay-system`](overlay-system.md) (overlay framework) · [`aggregation-design`](aggregation-design.md) (percentile semantics) · [`statistical-testing`](statistical-testing.md) (row-level χ² / KS) · [`request-envelope`](request-envelope.md) (time zones) · [`label-display`](label-display.md) (labels on `FacetField` values).
