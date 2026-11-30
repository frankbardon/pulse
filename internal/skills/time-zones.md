---
name: time-zones
description: Time zones end to end — which zone a request uses, how a datetime buckets by local calendar day, import in a source zone with DST policy, native timestamps, local-offset export and the tz database version. Topical design.
type: guide
kind: design
applies_to: process, compose, predict, inspect
covers: [time_zone, tz, tz_field, time_zone_field, datetime, week_start, hour, source_tz, source_tz_field, dst_policy, date_instants, period_start_at]
---

# Time zones

Storage is always UTC. `datetime` = epoch SECONDS, `date` = epoch DAYS (never interchangeable). A zone only changes how an instant is READ (calendar day, wall clock) or RENDERED (export). Names are `UTC` or an exact IANA `Area/Location` from Pulse's own embedded tz database (never the host's); `EST`, `Local`, `+05:00`, `""` fail `PULSE_TIMEZONE_UNKNOWN`. The manifest carries the release as `tzdata_version`; a slot-level `zone` key marks which operators take a zone (`capable`) or follow their host (`following`).

## Which zone applies

Per slot: slot `tz` -> slot `tz_field` -> request `time_zone_field` -> request `time_zone` -> cohort `zone_field` -> `Options.DefaultTimeZone` -> UTC. Predict resolves the same way and echoes `time_zones[]` (`slot`, `tz`, `tz_field`, `source` = slot|field|request|cohort|options|default). `tz` on a `date` field, or on an operator that is not zone-capable, is `PROCESSING_CONFIG`. An inherited zone on a `date` field is not applied (`tz: null`). A non-UTC zone on a derived field (absent from the schema) is refused.

UTC, `Etc/UTC` and absent give identical output.

## Per-row zones

When each record has its own zone, name a `categorical_*` field of IANA names: slot `tz_field`, request `time_zone_field`, or the cohort's stored `zone_field`. Refusals, inheritance and null zone cells: `time-zones-per-row`.

## Stored instants

A `datetime` stores whole seconds since the epoch, naive UTC.<!-- feature: capability:synth --> Synthetic ones: `op-synth-uniform-datetime` (local time, fixed or per-row zone, DST per `dst_policy`); `profile create` reads them on `zone_field` (`synth-datetime`).<!-- /feature --> A fraction floors toward the past (native Arrow / Parquet timestamps warn `PULSE_IMPORT_TIMESTAMP_TRUNCATED`); keep microseconds in a `u64`. An offset-bearing literal is normalised to the same instant and the offset discarded (`…T10:11:12+02:00` → `…T08:11:12Z`); export `--tz` renders it back with a local offset. Truncating to a day floors toward the past (`1969-12-31T23:59:59Z` is day −1 in UTC).

## Local-day semantics

A `datetime` is read on its LOCAL calendar day in every mode (process<!-- feature: capability:stream -->, stream<!-- /feature --><!-- feature: capability:compose -->, compose<!-- /feature -->, parallel, shards<!-- feature: capability:crosstab -->, crosstab<!-- /feature --><!-- feature: capability:joins -->, join<!-- /feature --><!-- feature: capability:process_chain -->, chain<!-- /feature --><!-- feature: capability:facet -->, facet<!-- /feature -->); a Berlin request's days are Berlin calendar days, DST changes included. Say so: "days are Berlin calendar days".

<!-- feature: GROUP_DATE -->
- `GROUP_DATE` keys are local labels. `component: hour` keys `YYYY-MM-DDTHH` (`hour_of_day`: `HH`) local wall clock (datetime only; the skipped DST hour has no bucket, the repeated hour is one bucket). `week_start` (week only) defaults to `monday` (ISO `YYYY-Www`); any other day keys by the week's first local date.
<!-- /feature -->
<!-- feature: GROUP_DATE -->
- Bucket instants: `return: {"date_instants": true}` adds `period_start_at` to each `GROUP_DATE` bucket in the grouper components (and crosstab axis key components): RFC 3339 with the slot zone's offset, the period's first instant — local midnight (`2026-10-01T00:00:00+02:00`), an `hour` bucket's start, the EARLIER instant of a repeated fall-back hour. Absent where no single instant exists: per-row zones, a `date` column, `fiscal_offset`, `day_of_week`, `hour_of_day`. Keys and order never change (`response-shaping`).
<!-- /feature -->
<!-- feature: GROUP_DATE_RANGES, FILTER_DATE_RANGES -->
- Range literals are LOCAL calendar days in the slot's zone.
<!-- /feature -->
<!-- feature: GROUP_DATE_RANGES, FILTER_DATE_RANGES, capability:range_tables -->
- `RangeTables` carry no zone: the slot's zone applies.
<!-- /feature -->
<!-- feature: FILTER_DATE_RANGES -->
- Filter-to-file zones `FILTER_DATE_RANGES` like `Process`; the zone keys the output name.
<!-- /feature -->
<!-- feature: ATTR_DATE_PART, FEAT_DATE_FEATURES -->
- `ATTR_DATE_PART` and `FEAT_DATE_FEATURES` accept `datetime` and read the zone's wall clock; part `hour` (and the `<label>_hour` feature column) is datetime-only. `iso_weekday` / `dow` are ISO (Monday = 1), ignoring `week_start`.
<!-- /feature -->
- Formulas and expression filters: `to_day(ts)` reads the inherited zone (request `time_zone` -> `Options.DefaultTimeZone` -> UTC) on every entry point (filter-to-file: `FilterToFileRequest.TimeZone`); they take no slot `tz` (`calendar-formulas`).
<!-- feature: OVERLAY_YOY -->
- `OVERLAY_YOY` has no zone slot; it follows its host grouper, so an hourly host gives hourly prior-year alignment.
<!-- /feature -->

## Import in a source zone

A naive literal (no `Z`, no offset) imports as UTC unless the import names a source zone — per file, per column or per row (`source_tz_field`); a DST gap or overlap is fatal unless `dst_policy` resolves it; zoned Arrow / UTC-adjusted Parquet timestamps never move. Every rule and code: `import-source-zones`.

## Export in a zone

`export` / `convert --tz Zone` render each `datetime` in the zone; the stored instant is unchanged. Default: UTC `Z`.<!-- feature: capability:export --> Per-format forms (offset literals, the SPSS local wall clock), convert, re-import: `time-zones-export`.<!-- /feature -->

## Gotchas

- A DST day has 23 or 25 hours; local-day counts differ from UTC-day counts only for records near midnight.

## See

`import-source-zones`, `time-zones-per-row`, `time-zones-export`, `grouper-design`, `calendar-formulas`, `type-datetime`, `type-date`, `request-envelope`, `session-format-flags`, `overlay-system`.
