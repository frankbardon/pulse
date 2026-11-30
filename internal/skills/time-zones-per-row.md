---
name: time-zones-per-row
description: Per-row zones — a categorical field of IANA names read per record (slot tz_field, request time_zone_field, a cohort's stored zone_field), its inheritance, refusals and what a null zone cell does. Topical design; which zone a request uses in time-zones.
type: guide
kind: design
applies_to: process, compose, predict, inspect
covers: [tz_field, time_zone_field, zone_field]
---

# Per-row zones

When each record has its own zone, name a `categorical_*` field of IANA names: slot `tz_field` on `groups` / `filterers` / `attributes` / `features`<!-- feature: capability:crosstab --> (and crosstab axes)<!-- /feature -->, or request-wide `time_zone_field` on `Request`<!-- feature: capability:facet --> / `FacetRequest`<!-- /feature -->. `tz` + `tz_field` on one slot is `PROCESSING_CONFIG`; so is a zone field that is not `categorical_*`, one on a non-capable operator, or an explicit `tz_field` on a `date` field. Predict checks every dictionary entry (`PULSE_TIMEZONE_UNKNOWN`, `details.dictionary_index`), as the run does. Echo: `tz: null`, `source: "field"`.

A cohort can store its own default zone field in its schema (`zone_field`, the `.pulse` ZONE section): it must be a `categorical_*` field whose every dictionary entry is a valid zone, the same rule as `time_zone_field`, checked on write and read (`ENCODING_INVALID` for a missing or non-categorical field, `PULSE_TIMEZONE_UNKNOWN` for a bad entry). Such a cohort is format `0x02` (older builds refuse it). `pulse cohort inspect` / `pulse_inspect` show it as `zone_field`.

It is inherited like `time_zone_field`, below any request zone (echo `source: "cohort"`, `tz_field`, `tz: null`): skipped on a `date` field, refused on a derived field (override: request `time_zone`, e.g. `UTC`). A join takes the LEFT cohort's default, never the right's. A chain stage 1+ takes NO per-row zone, permanently: no datetime survives a stage, so its `time_zone_field` / `tz_field` is `SERVICE_VALIDATION`.

A NULL zone cell (or an out-of-dictionary code) gives the row NO local value, never a UTC fallback: groupers count it in `n_null` (no bucket).
<!-- feature: ATTR_DATE_PART, FEAT_DATE_FEATURES -->
`ATTR_DATE_PART` / `FEAT_DATE_FEATURES` output null for it.
<!-- /feature -->
<!-- feature: FILTER_DATE_RANGES -->
`FILTER_DATE_RANGES` drops it and counts it in `n_null_input`.
<!-- /feature -->
<!-- feature: OVERLAY_YOY -->
`OVERLAY_YOY` follows its host's keys.
<!-- /feature -->
Expressions (`to_day`, `weekday`) stay request-zone only (`time_zone`), never per-row: filter per row through a derived date feature plus a filter.

<!-- feature: GROUP_DATE -->
A per-row-zone bucket has no single offset, so a `GROUP_DATE` bucket under one carries no `period_start_at` (`return.date_instants`, `time-zones`).
<!-- /feature -->

## See

`time-zones`, `grouper-design`, `type-datetime`, `request-envelope`.
