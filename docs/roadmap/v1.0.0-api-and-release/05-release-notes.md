<!--
Draft GitHub release notes for v1.0.0 (and the body of each v1.0.0-rc.N).
Assembled per 01-release-pipeline.md "Release notes assembly"; the release
step passes this file to `gh release create --notes-file`. This comment does
not render on GitHub. Links are absolute because a release body has no
relative base.
-->

# Pulse v1.0.0

Pulse v1.0.0 is the first stable release of the self-describing tabular
data processing engine: the Go library `github.com/frankbardon/pulse`, the
`pulse` CLI and its MCP server. From this release Pulse follows Semantic
Versioning, and [STABILITY.md](https://github.com/frankbardon/pulse/blob/main/STABILITY.md)
says exactly what the promise covers.

The last stable release was v0.39.x. Every `v1.0.0-alpha.N` tag was a
pre-release. These notes compare v1.0.0 with v0.39, so they include every
change the alphas made. The full row-by-row upgrade guide is the
[embedder migration guide](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md)
(old spelling, new spelling, kind, how to adapt). The
[index](#every-migration-section) at the end of these notes lists each of
its sections.

## The stability promise

- **Covered packages.** The root package `pulse`, plus `descriptor`, `encoding`,
  `errors`, `extend`, `io`, `linalg`, `linalg/detmath`, `linalg/metric`,
  `mcmc`, `mcp/gosdk`, `mcpserve`, `observe`, `observe/otel`,
  `observe/prom`, `optimize`, `synth` and `types`. There is no
  experimental tier: MCMC, media-mix models, SEM and `optimize` are
  frozen like everything else. Everything else is under `internal/`.
- **Wire and file contracts.** The `--json` envelope stays at
  `format_version` `"1.1"`, and every v1 change to it is additive. The
  `.pulse` format versions `0x01` and `0x02` are readable forever.
  Operator names, error-code strings, CLI leaves and flags, and MCP tool,
  resource and prompt names are stable.
- **Supported Go versions.** The version `go.mod` names: Go 1.26.1 or
  later for v1.0.0.
- **Deprecation** is marked in GoDoc (`// Deprecated:`) and in release
  notes. The manifest carries no deprecation marker.

## Before you upgrade

Most embedders need these actions. Each one links to its rows in the
migration guide.

1. **Engine packages moved under `internal/`.** `service`, `processing`,
   `fs`, `imports`, `template`, `examples`, the `io/<fmt>` subpackages and
   the MCP core are no longer importable. Use the root aliases
   (`pulse.ImportSpec`, `pulse.Template`, `pulse.Example`, …), the facade
   methods that replaced `(*Pulse).Service()`, the `io` factory, and
   `extend` for custom operators. Sections:
   [Root `pulse`](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#root-pulse),
   [Engine packages → internal](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#engine-packages--internal),
   [`io`](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#io),
   [Other packages](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#other-packages).
2. **The `contrib` modules are gone.** `contrib/otelpulse` and
   `contrib/prompulse` are now `observe/otel` and `observe/prom` in the
   root module; the package names and symbols are unchanged.
   `contrib/mmmpulse` was removed with no shim: `REG_MMM_HILL` and
   `REG_MMM_BAYES` are built-ins on every instance. Delete the
   `mmmpulse.Extensions()` registration and the `require` lines.
3. **MCP tools answer with the `standard` return preset by default.**
   Before, MCP returned the full response unless a request carried
   `return`. A client that reads `components`, or another part outside
   `standard`, sends `return: {"preset": "full"}`. A host that wants the
   old output sets `gosdk.Config.DefaultReturn`,
   `mcpserve.Options.DefaultReturn` or `pulse mcp --return full`. The
   library default stays `full`.
4. **Rebuild any sidecar index on a pre-1970 `datetime` key.** The
   encoding of such a key changed, so an index built before the fix keys
   on a rounded float echo. Run `pulse index build` (or
   `(*Pulse).BuildIndex`) on it. Indexes on `date` keys are unaffected.
5. **Use Go 1.26.1 or later** to build against Pulse (`go.mod`'s `go`
   line).
6. **Fifteen error codes that nothing ever raised are retired.** They are
   `PROCESSING_STATE`, `PROCESSING_REGRESSION_SINGULAR_GRAM`,
   `SERVICE_REGISTRY`, `DATA_PARSE`, `DATA_CONFIG`, `DATA_CALCULATION`,
   `DATA_INTERNAL`, `CLI_COMMAND`, `CLI_INTERNAL`,
   `PULSE_PROFILE_FIELD_UNSUPPORTED`, `PULSE_TEST_TUKEY_REQUIRES_K_GE_3`,
   `PULSE_TEST_SHAPIRO_N_BOUND`, `PULSE_TEST_FISHER_R_OR_C_GT_2`,
   `PULSE_CROSSTAB_EMPTY_COLUMNS` and `PULSE_INDEX_UNSUPPORTED_SHARDED`.
   Each case still reports the same live code as before. Drop any `case`
   on the retired constants. `PROCESSING_REGRESSION_NOT_IMPLEMENTED` was
   removed earlier (test-hygiene).
7. **Renamed operators and spellings.** The modal count `AGG_FREQUENCY`
   is now `AGG_MODE_COUNT`, and `AGG_FREQUENCY` names a new operator
   (U09): replace the spelling wherever the modal count is meant.
   `WIN_ADSTOCK` is now `WIN_DISTRIBUTED_LAG` (U60). Neither keeps an
   alias. The
   `REG_MMM_BAYES` `params.time` alias is gone; use `order.field`. A
   `WIN_FORMULA` reads Welford figures by their wire names (`w.mean`,
   `w.variance`, `w.n`); the Go casing `w.Mean` is refused.
8. **`ComposeOptions.FailFast` is now `CollectErrors`, and its zero
   value fails fast.** See the next section.

## Upgrade guide

The steps below are grouped by surface. Each names the migration
sections that hold the exact rows.

### Go API

- **Imports and constructors.** See "Before you upgrade" step 1. The
  embedder smoke module (`internal/embeddersmoke`, `make smoke`) compiles
  every U02 row against the public spellings, so it is a working example
  of each one.
- **Extension operators** port to `extend` (U02b). A registration is now
  validated at `pulse.New`: streamability, component schemas, params,
  `ExactlyOneOf`, reserved names (U34, U53, U67). `extend.Record` gained
  accessors (vector, exact `u64`). Methods may be added to
  `extend.Record` and `extend.Rows`; do not implement them outside tests.
- **Result types.** `ComposedResponse.Fits` holds fit objects (U30).
  `types.FacetResult.Warnings` holds coded warnings (U44).
  `RegressionSpec.PriorPrecision` takes a matrix (U53). A `u64` cell in a
  lookup, sample or record row is a `uint64` (U51). `DedupResult.Warnings`
  is a field; the aggregate method is `AllWarnings()` (pre-v1).
  `FilterToFileResult` gained `Warnings` (pre-v1).
- **Options.** `Options.ProjectBufferedFields` is removed; projection is
  on unless `DisableProjection` is set. `Options.FS` now also roots the
  label-, range-, lookup-table and populations directories (pre-v1).
  `Options.Limits` sets instance ceilings (U19), and `Logger`, `Hooks` and
  `Metrics` instrument an instance (U20).
- **Compose.** Replace `ComposeOptions{FailFast: true}` with the zero
  value. Replace `FailFast: false`, or a zero `ComposeOptions` that relied
  on collecting, with `CollectErrors: true`. With `CollectErrors` a failed
  call still returns `(nil, SERVICE_INTERNAL)`, with `failed_indices` and
  `first_error` in its details and no partial slots. To keep the slots
  that succeeded, call `Process` per request.

### Request payloads

- **Strict input (U44).** A request is decoded strictly at every depth.
  An unknown key anywhere, a `params` key an operator does not declare,
  or an unknown synth distribution param is refused
  `PULSE_REQUEST_UNKNOWN_FIELD`, with the path. Fix the spelling the
  error names.
- **Predict now refuses what the run refuses** (U35, U67, pre-v1). A
  draft that predict accepted but the run refused is now refused at
  predict, with the run's code, message and details. A request that runs
  is unaffected.
- **New refusals in place of silent defaults.** These requests are now
  refused instead of quietly running on a default:
  - a negative `interval` on `GROUP_RANGE` or `GROUP_ROUNDED`, and a
    fractional or out-of-range `GROUP_QUANTILE` interval;
  - a crosstab cell with no `field`;
  - a pairwise `n_within_depth` set under an `n_source` that does not
    read it, and an unknown proportion `n_source`;
  - an `AGG_PERCENTILE` with no `percentile` (U66);
  - a repeated (subject, condition) cell in `TEST_ANOVA_RM` (U69).

  Each case is a row in its section.
- **Every `groups` entry runs** (U54). A request with two or more
  groupers ran only `Groups[0]` before; it now groups by all of them.
- **Feature profiles (U04, U05, U06, U10).** On a profiled instance, a
  hidden operator, slot, tool, skill or example is unknown everywhere.
  Nothing is hidden on an instance without a profile.

### Wire output (`format_version` stays `"1.1"`)

- **Wire keys everywhere.** Paths now use wire keys, never Go field
  names. This covers fixup paths (`errors.Fixup.Path`), predict's
  `defaults_applied[].path` and `suggestions[].path`, Explain's prefixes,
  and the manifest's `tests[].requires` and `overlays[].ref_kinds`
  values (pre-v1). Address the request's JSON with the path as given.
- **Undefined figures** are JSON `null` with the key kept, and read back
  as NaN (U11, U30). A bucket with no value answers `null`, not `0`.
- **Value spellings and order.**
  - Facet values render as `Sample` and `Lookup` render them: dates as
    calendar literals, decimals at their scale, exact `u64` values.
  - `FacetSchema` spells `packed_bool` values `"1"` and `"0"`.
  - `GROUP_CATEGORY` keys over numeric or date-part fields sort by value
    (pre-v1). `GROUP_QUANTILE`, `GROUP_RANGE` and `GROUP_ROUNDED` sort
    by value too (U49), and `GROUP_DATE` weekdays run Monday to Sunday
    (U50).
  - `±Inf` keys and keys of magnitude 2^63 or more render the same on
    every architecture.
- **Manifest declarations corrected.** `emits_type` is the column type
  `Materialize` writes, `f64` for every feature output and for the set,
  code and rank attributes and windows (pre-v1). `accepts_types` lists
  were corrected in U35 and U38.
- **Response shaping (U17, U18).** `return` presets, include and exclude
  lists, and `precision` are available. The `standard` preset keeps
  every scalar regression key except `credible_intervals` and
  `selection` (pre-v1).

### Error codes

- Code strings are stable from v1.0.0. Codes changed during the alphas:
  - new codes, listed in each section;
  - `PULSE_TEMPLATE_TARGET_MISMATCH` split off from
    `PULSE_TEMPLATE_TARGET_UNKNOWN` (pre-v1);
  - several refusals moved from `PROCESSING_CONFIG` to a specific code
    (U35, U60);
  - every uncoded error became coded (U77, U32b);
  - the fifteen retired codes listed above.
- A slot that fails on its data keeps its identity and `error`, drops its
  figures and warns `PULSE_SLOT_FAILED`. A configuration fault stays
  fatal (U49). A `REG_MMM_BAYES` panel without `params.geo` now fails
  its slot (`PROCESSING_REGRESSION_ORDER`) instead of the whole request
  (pre-v1).
- Message text may change at any time; match on the code and read
  `details`. Paths in messages read with single backslashes on Windows
  (pre-v1), and `details.path` keeps the raw path.

### CLI

- Every leaf exits 1 when its `--json` envelope carries a fatal error,
  and 2 on a usage error (U44).
- `--limit name=value` works on every leaf (U63). `--shard-workers` and
  `--decode-workers` set the worker counts (U51). `pulse export <fmt>
  --overlays FILE` embeds a saved run's overlay layers (pre-v1). `pulse
  completion` generates shell completion (U37).
- `--no-fail-fast` maps to `ComposeOptions.CollectErrors`; its behaviour
  is unchanged.

### MCP

- The default return preset is `standard` (see "Before you upgrade").
- Bound tool schemas narrow each slot to the cohort's columns of the
  right type. Set operators offer only set fields (pre-v1). Input is
  checked strictly at every depth (U44).
- The server advertises the real Pulse version, not `1.0.0` (U01).

### Files and sidecars

- **Indexes.** Rebuild a pre-1970 `datetime` key index (see "Before you
  upgrade"). An archive index keeps one Bloom set per index
  (`<archive>.<keyhash>.blooms`) instead of one file per shard; build
  and `shard add` migrate the old files (U73).
- **SPSS sidecars.** A sidecar survives a copy that loses the cohort's
  modification time: an mtime drift over unchanged content keeps it,
  checked by content hash (pre-v1).
- **Imports.** An inferred `set_*` column promotes its width instead of
  dropping the rows that overflow it, and warns
  `PULSE_IMPORT_WIDTH_PROMOTED` (pre-v1). Explicit schemas map by column
  name (U41). Arrow and Parquet columns are inferred from their native
  types (U32b).
- **Shard archives** are streamed, not read whole. Writing an archive of
  more than 65,535 shards is refused `PULSE_SHARD_COUNT_LIMIT` (U51).

### Numerical results

Several figures moved during the alphas to fix bugs. Each move is a row
with its old and new values:

- Statistical tests were aligned with R reference oracles (U36, U64 and
  U65).
- Cross-architecture determinism moved some last-bit values (U61, U58).
- Weighted inference figures changed (U11, U12).
- Float sums are now compensated (U51).

Results are now bit-identical across worker counts and architectures for
the declared FMA-free paths.

### Resource estimates

The memory estimate (`estimated_bytes`, the `MaxEstimatedMemory`
pre-flight) was re-measured several times (U51, U74, pre-v1). For
example, an `AGG_DISTINCT_COUNT` group is now charged 176 B instead of
320 B. A ceiling tuned against an old figure may admit slightly
different requests. The estimate-to-peak range on the
[tuning page](https://frankbardon.github.io/pulse/library/tuning-limits.html)
is now stated against the live heap (pre-v1).

### Documented contracts with no behaviour change

These are recorded in the GoDoc, in STABILITY.md and on the book pages:

- `ProcessStream`'s `RequestTimeout` bounds the run, and the drain runs
  under the ctx passed to `Next` (TODO-228).
- `mcpserve.ServeInfo` is not `==`-comparable (TODO-233).
- Some methods stay uninstrumented, and a host must tolerate an
  unknown `observe.OperationKind` (TODO-234).
- There is no `pulse.ReturnedMarker` root alias (TODO-220).
- grpc is an accepted transitive dependency, through Parquet (TODO-748).
- A pairwise overlay's distinct-key `n_source` admits an extension cell
  aggregator only by its exact component key set (`{cardinality}` or
  `{sum, distinct_count}`); an extra key is refused, by design (TODO-741).
- `AGG_AUC`'s deviations from R's pROC are listed in its skill, and an
  manifest operator's `ForbidsField` stays a boolean (TODO-745).
- The SPSS high-cardinality threshold stays internal; the
  `PULSE_SPSS_CARDINALITY_HIGH` fixup no longer suggests a knob (TODO-798).
- `CohortZoneResult` keeps its `SidecarWarnings` field: it already has a
  separate `Warnings` field, for cohesion warnings, so the
  `DedupResult` rename does not apply to it.

## Changes in the final pre-release cycle (pre-v1)

These changes landed after the last alpha. Each bullet is one row of
[Changes from pre-v1 (U33)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-pre-v1-u33).
TODO numbers are roadmap items, not GitHub issues.

### Go API

- **`ComposeOptions.FailFast` → `CollectErrors`** (TODO-224, TODO-772).
  The zero value fails fast, as serial `Compose` and the CLI do.
  `CollectErrors` is all or nothing: a failure returns
  `(nil, SERVICE_INTERNAL)` and no partial slots.
- **`FilterToFileResult.Warnings`** (TODO-497). This field reports a
  failure to list the sidecars that a replaced output invalidated. When
  it is set, treat every sidecar beside the output as stale.
- **`DedupResult.SidecarWarnings` → `DedupResult.Warnings`** (TODO-497).
  The aggregate method is now `AllWarnings()`, and `pulse dedup --json`
  reads `warnings`.
- **`WatchOptions.AllFiles`** (TODO-773) makes a directory watch report
  every file.
- **`Options.ProjectBufferedFields` removed** (TODO-663). Set
  `DisableProjection` to opt out of projection.
- **synth pair `Bernoulli` removed** (TODO-663). A spec that still
  carries the key is refused `PULSE_REQUEST_UNKNOWN_FIELD`. Declare the
  target's distribution `bernoulli` instead.
- **`descriptor.Recommendation.Steps` and `RecommendStep` removed**
  (TODO-663). They were always nil, and the wire is unchanged.
- **`REG_MMM_BAYES` `params.time` removed** (TODO-663). Move it to
  `order.field`. A panel without `params.geo` now fails its slot
  (`PROCESSING_REGRESSION_ORDER`) instead of the request. Draws at
  `rng_seed: 0` are unchanged.
- **`PULSE_TEMPLATE_TARGET_MISMATCH`** (TODO-739) is the new code for a
  template with a valid non-`request` target.
- **A template load fault names its file in `details.file`** (TODO-526).
  `details.path` keeps the location inside the document.
- **The template walk skips Pulse's own sidecars** (TODO-776), so a
  template root can also be a data directory.
- **`Options.FS` roots the table and population directories** (TODO-756).
  The label-, range- and lookup-table directories and `PopulationsDir`
  are read from `Options.FS` when it is set. An embedder whose `FS` does
  not hold the host paths writes its tables onto that filesystem, or
  leaves `FS` nil.
- **`pulse.ParseRangeTableFile`** (TODO-660) is the range-table loader's
  parser, exported for tools. It only parses; the structure is still
  validated at `pulse.New`.
- **Extension filterer `FieldInputs`** (TODO-778) receives the slot's
  params on both sides, including `params.fit_on`.
- **`pulse.ParseMemoryLimit` and `pulse.MemoryCeiling`** (GH #453)
  export the CLI's `--memory-limit` grammar, which the flag now calls:
  a byte size or `N%` of the memory ceiling (RAM lowered to the cgroup
  v2 `memory.max`). A refusal is `CLI_INPUT`. The host still applies
  the result with `debug.SetMemoryLimit`.
- **`extend.KeyRanker`** (TODO-816) lets an extension grouper declare
  its key order, as the built-in numeric groupers do: implement
  `KeyRank(key string) (float64, bool)` and its buckets emit by rank on
  every arm instead of as strings (`"2"` before `"10"`). The rank must
  depend only on the key and the grouper's configuration.

### Wire and manifest

- **Compose overlay layers name their spec and target** (GH #447). Every
  `ComposedResponse.overlays` layer carries `spec_index` and
  `spec_name`, and `target` when it was built for one target slot; the
  manifest's `overlays[].multi_layer` marks the kinds that emit one
  layer per target. Layer `name`s are unchanged.
- **`details.reason` on three refusals** (GH #448). The missing-host
  overlay refusal carries `matrix_host_required`,
  `series_host_required` or `series_or_crosstab_host_required`;
  `PULSE_EXTENSION_NOT_WEIGHT_AWARE` carries `not_weight_aware` and a
  pending `PULSE_WEIGHT_UNSUPPORTED` carries `no_weighted_form`;
  `PULSE_FORMULA_COMPILE_ERROR` carries `parse` or `compile`. Codes and
  messages are unchanged.
- **`OVERLAY_CHISQ_VS_REF` sample mode reads an absent level as zero**
  (TODO-818). Under `params.reference_kind: "sample"` a row or column
  level one Compose slot lacks no longer refuses
  `PULSE_OVERLAY_KEY_SET_DIVERGENT`: it counts as zero on that side,
  and the layer's new `summary.zero_read_levels` lists those levels
  (absent when the slots hold the same levels). Slots sharing no row or
  no column level, the `fixed` mode and every other Compose kind still
  refuse.
- **`pulse_facet_schema` summarises set and datetime fields** (TODO-817).
  A `set_*` field is `kind: "set"`: `set.members` counts the records
  holding each member (once per member a record holds), `empty_count`
  counts empty selections apart from nulls, and `discrete_top_k` cuts
  the member list. A `datetime` field is `kind: "numeric"` over epoch
  seconds, with `min_iso` / `max_iso` in the request's time zone. Both
  were refused; `vec_*` still is. The population overlays refuse a set
  field. `FacetField.kind` may gain values, so give it a default arm.
- **`pulse export spss --tz` writes the local wall clock** (TODO-751).
  A non-UTC zone was refused `PULSE_SPSS_EXPORT_UNSUPPORTED`; a `.sav`
  DATETIME has no offset slot, so the export now writes each
  `datetime`'s naive local reading (`date` never moves) and the
  manifest labels spss `export.formats[].time_zone` `local_wall_clock`,
  a new value beside `local_offset`. Re-import with
  `pulse import spss --source-tz <zone>`. A value in a fall-back hour,
  which the clock shows twice, warns the new
  `PULSE_SPSS_WALL_CLOCK_AMBIGUOUS` (field and count) and re-imports
  only under `--dst-policy earlier|later`. No zone, or UTC, is
  byte-identical.
- **`pulse convert --tz`** (TODO-750) renders the converted
  `datetime` cells on a zone's clock with its offset, as `export --tz`
  does (`ConvertJob.TimeZone`, also on `convert predict`). A naive cell
  is read as UTC unless `--source-tz` names its zone, an unparseable
  cell passes through unchanged, and a `--keep-pulse` cohort stays UTC.
  A `.sav` target writes the local wall clock. No zone, or UTC, is
  byte-identical.
- **`return.date_instants` places `GROUP_DATE` buckets on a timeline**
  (TODO-752). `GROUP_DATE` keys stay calendar labels; with
  `"return": {"date_instants": true}` each bucket in the grouper
  components (and a crosstab's axis key components) also carries
  `period_start_at`, the RFC 3339 instant with the zone's offset at
  which its period starts (local midnight, or the hour's start; the
  earlier instant of a fall-back hour). It is absent for per-row zones,
  `date` columns, fiscal keys, `day_of_week` and `hour_of_day`. Keys,
  order and the `return` digest are unchanged; predict echoes the
  switch, a Compose-level `return` refuses it, and without it the
  response is byte-identical.
- **`$each` repeats an array element in a request template**
  (TODO-754). `{"$each": "segs", "as": "s", "body": ...}` standing
  as an array element renders to one copy of `body` per item of the
  list variable `segs`, with `s` bound to the item (`{"$var": "s"}`,
  `{{s}}`); an empty list gives none. It works in any array slot and
  the engine never sees it. A misplaced or malformed block is refused
  `PULSE_TEMPLATE_INVALID` at load, a binding named like a variable or
  axis `PULSE_TEMPLATE_AXIS_COLLISION`, and a render past 10,000
  expanded elements the new `PULSE_TEMPLATE_EACH_LIMIT`. Templates
  without `$each` render byte-identically.
- **Request templates from the CLI and over MCP** (TODO-753).
  `pulse templates list`, `pulse templates get NAME` and
  `pulse templates render NAME --vars JSON|@FILE` list, print and
  render the templates in `PULSE_TEMPLATES_DIR`; render prints the
  request JSON and never runs it. Two MCP tools do the same for an
  agent: `pulse_templates` lists the templates, or with `name` returns
  one template's variable declarations, and `pulse_template_render`
  returns `{name, target, rendered}`. The MCP output names no host
  path: a file is `<name>.json` and shadowed copies are a
  `shadow_count`. Both tools need `capability:templates`, so a
  deployment whose feature profile already lists it (as the
  `read-only-analyst` example does) gains them on upgrade. An error
  fixup whose request example names a hidden operator is now stripped
  like one whose text does.
- **`DescribeTemplate` binds a template's field variables to a
  cohort** (TODO-755). `Pulse.DescribeTemplate(ctx, name, cohort)`
  returns a template's variable declarations and, for each `field`
  variable (or `list` of `field` items), the cohort fields it may name,
  narrowed by an optional new `class` on the declaration (`numeric`,
  `categorical`, `datetime` or `set`); a categorical or set field lists
  its dictionary values, capped at 100 with a `truncated` flag. It
  reads the cohort header only, never a record, and drops what the
  feature profile hides from the template's prose and enum values.
  `pulse templates get NAME --cohort PATH` and `pulse_templates` with
  `name` + `cohort` serve it. Render still never opens a cohort, and
  predict stays the authority.
- **`pulse export spss` writes ZSAV** (TODO-680). A `.zsav` output
  path now writes a ZSAV (magic `$FL3`: the bytecode stream in level-6
  zlib blocks behind a block index), where it used to write a bytecode
  `$FL2` file under that name. The new `--compression none|bytecode|zsav`
  (on `export spss`, `export predict`, `convert` and `convert predict`;
  `io.SPSSWriterOptions.Compression`) chooses explicitly and wins over
  the extension and over `--uncompressed`, which stays as the alias for
  `none`. Any other value is `PULSE_SPSS_COMPRESSION_INVALID`. All three
  encodings carry the same case data, a `--tz` export writes the same
  local wall clock under each, and a `.sav` path without the flag is
  byte-identical.
- **Left and anti joins** (TODO-679). `JoinSpec.Kind` now takes
  `"left"` and `"anti"` beside `"inner"`, with SQL semantics. A left
  join keeps every left row; one with no match (a null key never
  matches) reads every right field as null on every type, never 0 or an
  empty set, and predict treats the right fields as nullable. An anti
  join keeps only the left rows with no match, over the left fields
  alone, so `as` and the collision rule do not apply. Both run through
  plain requests, crosstabs, chain stage 0 and Compose slots, on a
  single file or a shard archive. `PULSE_JOIN_KIND_NOT_IMPLEMENTED`'s
  message now lists the implemented kinds (outer joins: next bullet).
  New constants `types.JoinKindInner`,
  `JoinKindLeft`, `JoinKindAnti` and `JoinKindOuter`.
- **Outer joins** (TODO-679). `JoinSpec.Kind` `"outer"` now runs, with
  SQL semantics: every left row as a left join keeps it, then every
  right row no left row matched (a null key never matches, on either
  side), once, with every left field null. Every field of the joined
  schema is nullable, so predict's null advisories cover the left
  fields too. An outer join runs the buffered path, and predict names
  the reason in `streamable_reasons`; its memory estimate counts the
  unmatched right rows. It works in plain requests, crosstabs, chain
  stage 0 and Compose slots, on a single file or a shard archive. The
  manifest join `kinds` lists all four kinds;
  `PULSE_JOIN_KIND_NOT_IMPLEMENTED` now refuses only unknown kinds.
- **`PULSE_WEIGHT_UNSUPPORTED` `details.reason` is always a token.**
  A permanent refusal's `reason` was its prose sentence; every arm now
  carries a token naming its cause: `unweighted_inputs`,
  `no_reference_weighted_form`, `weighted_bootstrap`,
  `weighted_model_selection`, `frequency_only` (the frequency-only arm,
  which had no `reason` or a prose one), `decimal_value_field` or
  `no_weighted_form`. The explanation stays in the message.
- **`details.path` on cohort open failures and `code` on predict
  suggestions** (GH #448). A `SERVICE_RESOURCE` from opening a cohort,
  a shard archive or a shard source names the file under
  `details.path`; every predict suggestion carries a stable snake_case
  `code` (`field_typo`, `missing_order_by`, `streamable_substitute`,
  …; the `descriptor.SuggestionCode*` constants).
- **Manifest `tests[].requires` and `post_tests[].requires`** list wire
  keys (`field`, `split_by`, …), not Go names (TODO-783).
- **Manifest `overlays[].ref_kinds`** lists the `ref` arms' wire keys
  (TODO-794).
- **Payload schema enums** (TODO-507). `LookupRequest.multiplicity` and
  `LabelBinding.mode` are now closed enums.
- **Predict `defaults_applied[].path` and `suggestions[].path`** use wire
  keys, as do Explain's prefixes (TODO-795).
- **`errors.Fixup.Path`** uses wire keys only (TODO-797). A fix that
  lives on a Go-only surface has no path; read its hint.
- **Fifteen unemitted error codes retired** (TODO-796). They are listed
  in "Before you upgrade".
- **`emits_type` corrected to `f64`** for `FEAT_BUCKETIZE`,
  `FEAT_FREQUENCY_ENCODE`, `FEAT_TARGET_ENCODE` and
  `FEAT_TRAIN_TEST_SPLIT` (TODO-784).
- **`emits_type` corrected to `f64`** for `ATTR_SET_POPCOUNT`,
  `ATTR_SET_HAS`, `ATTR_CODE_IN`, `WIN_ROW_NUMBER`, `WIN_RANK` and
  `WIN_DENSE_RANK` (TODO-810). The new `emits_type_note` gives each
  value's domain.
- **The `standard` return preset** keeps every regression key except
  `credible_intervals` and `selection` (TODO-777).
- **Bound MCP schemas** offer only set fields to `AGG_SET_*`,
  `FILTER_SET_*` and `GROUP_SET_*` items (TODO-749).

### Refusals (predict matches the run)

- **Operator config faults** are refused at predict with the run's code
  (TODO-781). These are `AGG_DISTINCT_SUM` without `distinct_by`, a bad
  `AGG_CI_*` method or confidence, an `ATTR_SET_HAS` label, the
  `FILTER_*` value modes and bounds, and `FILTER_SET_*` labels. A wrong
  field type is reported before the params.
- **A negative or non-finite `GROUP_RANGE` or `GROUP_ROUNDED`
  `interval`** is refused `PROCESSING_CONFIG` (TODO-506). `0` still
  takes the default.
- **A crosstab cell, `cells` entry or margin aggregation with no
  `field`** is refused `SERVICE_VALIDATION` (TODO-793).
- **A wrong argument count on a reserved built-in** is reported once
  (`PULSE_FORMULA_COMPILE_ERROR`), as the run reports it (TODO-780).
- **`AGG_RATIO`'s `field` is optional** (TODO-779), and its
  `numerator_field` and `denominator_field` declare `numeric`.
- **A hidden or unknown `params.fit_on` filterer** is refused at predict
  (TODO-745).
- **`n_within_depth`** set under an `n_source` that does not read it,
  or negative, is refused `PULSE_OVERLAY_PARAM_MISSING` (TODO-743).
- **An unknown proportion `n_source`** on `OVERLAY_PAIRWISE_PROP_Z` or
  `_PROBIT_T` is refused at runtime as well as at predict (TODO-805).
- **A `GROUP_QUANTILE` `interval`** must be a whole number from 1 to
  2147483647 (TODO-805). `0` still takes the default of 4.
- **`w.Mean`, `w.Variance` and `w.N` are refused** in a `WIN_FORMULA`
  (TODO-782). Write `w.mean`, `w.variance` and `w.n`.
- **An unknown operator type names the closest registered one.** The
  refusal keeps its code and adds `details.did_you_mean` and a
  ` (did you mean X?)` message suffix on a confident match (`AGG_MEAN` →
  `AGG_AVERAGE`, `TEST_PEARSON` → `TEST_PEARSON_R`). Only types the
  instance registers are suggested. Predict and the run return the same
  refusal, located by `details.slot`.

### Values, order and figures

- **Windows read decimal cells** (TODO-790): `WIN_SHARE`, `WIN_LIFT` and
  the numeric windows return figures where they returned nulls.
- **Facet values render by type** (TODO-785): dates as calendar
  literals, decimals at their scale, exact `u64` values.
- **A facet population `ref.population.cohort`** resolves under the host
  cohort's `data_dir` (TODO-789).
- **`GROUP_CATEGORY` keys over numeric or date-part fields sort by
  value** (TODO-788). Dictionary categoricals are unchanged.
- **Overlays, post-tests, crosstab normalize, the chain hand-off and
  `MatrixCell.Scalar` read decimal cells** (TODO-806).
- **Facets over set and vector fields** (TODO-807). `Facet` over a
  `set_*` field lists its dictionary; over a `vec_*` field it is refused
  `SERVICE_VALIDATION`, and `PredictFacet` raises `FacetSchema`'s
  refusal.
- **`FacetSchema` spells `packed_bool` values `"1"` and `"0"`**
  (TODO-808).
- **`±Inf` and keys of magnitude 2^63 or more** render the same on every
  architecture: `"+Inf"`, `"-Inf"` and the exact digits (TODO-809).
- **`OVERLAY_CHISQ_VS_REF` `reference_kind: sample`** is a homogeneity
  test between two sample slots (TODO-791). The default, `fixed`, is
  unchanged.
- **`REG_MMM_BAYES` diagnostics name the fit** in a named Compose fit and
  count channel ROIs apart from parameters (TODO-787).
- **`REG_MMM_BAYES` runtime refusals name the fit** in a named Compose fit
  (TODO-811).
- **`PULSE_DECIMAL_PRECISION_LOSS` is now raised** when a decimal
  average, variance or standard deviation falls back to `f64`
  (TODO-804).
- **`PULSE_SLOT_FAILED` messages** name an unnamed slot once (TODO-812).

### Imports, sidecars and estimates

- **Inferred `set_*` columns** promote their width instead of dropping
  the rows that overflow it (TODO-786). `pulse convert --keep-pulse`
  splits on the inferred delimiter.
- **SPSS sidecar drift is checked by content hash** (TODO-740). An mtime
  drift over unchanged bytes keeps the sidecar.
- **The `AGG_DISTINCT_COUNT` memory estimate is 176 B a group**, down
  from 320 B (TODO-723).
- **Windows paths in messages** read with single backslashes (TODO-684).

### Limits, CLI and search

- **A `RequestTimeout` deadline tie** keeps the outer budget (TODO-746).
  A nested slot on Windows' coarse clock no longer surfaces
  `SERVICE_INTERNAL` instead of `PULSE_LIMIT_EXCEEDED`, and a caller
  deadline that ties is the caller's own.
- **`pulse export <fmt> --overlays FILE`** embeds a saved run's overlay
  layers (TODO-792).
- **Example search** widens plain words through a synonym tier
  (TODO-803).

### Release assets

- **SBOMs and build-provenance attestations** (TODO-681). Each release
  archive now has an SPDX JSON SBOM beside it
  (`pulse_<version>_<os>_<arch>.tar.gz.spdx.json`, `.zip.spdx.json` on
  Windows) listing the Go modules in the binary. The release workflow
  signs a GitHub build-provenance attestation over every archive and
  `checksums.txt`, and an SBOM attestation per archive; check a
  download with `gh attestation verify <file> --repo frankbardon/pulse`.
  A failed attestation blocks the release. `checksums.txt` still
  covers the archives only.
- **A container image on GHCR** (TODO-683).
  `ghcr.io/frankbardon/pulse:<version>` (linux/amd64, linux/arm64) holds
  the release's linux binary on a distroless base, runs as a non-root
  user with `PULSE_DATA_DIR=/data` as a volume, and takes a `pulse`
  command as its arguments (`docker run -i --rm -v pulse-data:/data
  ghcr.io/frankbardon/pulse:<version> mcp` for an MCP host). `:latest`
  follows the newest release that is not a pre-release. The image is
  attested; check it with `gh attestation verify
  oci://ghcr.io/frankbardon/pulse:<version> --repo frankbardon/pulse`.

## Every migration section

This table lists every section of the
[migration guide](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md),
in its order, with the number of rows in each and what the section
covers. A section marked *additive* only adds API, and an existing
caller needs no action.

| Section | Rows | What it covers |
|---|---|---|
| [Root `pulse`](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#root-pulse) | 14 | `(*Pulse).Service()` removed; `*FromBytes` descriptors become instance methods; internal types reachable through root aliases; reserved `ExprFunction` names |
| [Engine packages → internal](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#engine-packages--internal) | 11 | `processing`, `service` and `fs` move under `internal/`; extension interfaces move to `extend`; `CrosstabFusable` from predict; declared `Streamable` is followed |
| [`encoding`](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#encoding) | 7 | Raw-byte primitives kept for `0x01`; preamble, shard-archive and cohesion internals removed; `RecordLocator` narrowed |
| [`io`](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#io) | 11 | Format subpackages and constructors move behind the `io` factory; `NewConvertJob` and the inference helpers removed |
| [`descriptor`](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#descriptor) | 2 | Predict, inspect and manifest builders move to instance methods |
| [Other packages](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#other-packages) | 11 | `synth` and `mcp/gosdk` narrowed; `imports`, `template`, `examples` and the MCP core internal; MCP versions report the real build |
| [Additions from the v0.39.1 weighted-variance line](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#additions-from-the-v0391-weighted-variance-line) | 5 | Weighted variance and Kish `n_eff` components; `OVERLAY_PAIRWISE_WEIGHTED_TWO_MEANS_Z`; `n_basis` |
| [Changes from the v0.39.2 / v0.39.3 pairwise-n line](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-the-v0392--v0393-pairwise-n-line) | 1 | Weighted pairwise `n_source` no longer truncates the weight sum |
| [Additions from U04 (feature profiles)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#additions-from-u04-feature-profiles) | 10 | Feature profiles, `mcpserve.NewPulse` / `Describe`, `DependsOn`; `pulse.Version()` reports Pulse's own version |
| [Additions from U05 (feature-profile enforcement)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#additions-from-u05-feature-profile-enforcement) | 24 | A profile hides operators, slots, codes and schema everywhere; manifest blocks become pointers; MCP unknown-field details |
| [Additions from U06 (feature-profile MCP scope and tooling)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#additions-from-u06-feature-profile-mcp-scope-and-tooling) | 10 | Profiled MCP servers register and describe only what the profile enables |
| [Additions from U10 (skill ontology)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#additions-from-u10-skill-ontology) | 5 | Atomic skills; the pack serves only visible skills |
| [Changes from U09 (guidance backfill, descriptive)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u09-guidance-backfill-descriptive) | 3 | `AGG_FREQUENCY` renamed; `AGG_MODE` allowed in a chain stage |
| [Changes from U11 (weighted descriptive figures)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u11-weighted-descriptive-figures) | 19 | Weighted aggregates; non-finite floats become `null`; extension weight awareness |
| [Changes from U12 (weighted inference)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u12-weighted-inference) | 26 | Tests, overlays, regressions and attributes run under weights; Kish floors; refusals where weights cannot apply |
| [Changes from U13 (multiple-comparison correction)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u13-multiple-comparison-correction) | 7 | `multiplicity` blocks, adjusted p-values, predict p-value counts (mostly additive) |
| [Changes from U14 (zone-aware operators)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u14-zone-aware-operators) | 12 | Time zones on `datetime` operators; zone diagnostics on imports; native Arrow / Parquet timestamps |
| [Changes from U15 (linear-algebra core)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u15-linear-algebra-core) | 4 | *Additive*: public `linalg`, `CoMoment`, matrix error codes |
| [Changes from U16 (matrix result)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u16-matrix-result) | 5 | `Request.Matrices` / `Response.Matrices`; last-ulp `CoMoment.Corr` |
| [Changes from U17 (response shaping core)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u17-response-shaping-core) | 7 | *Additive*: `return` blocks, `Returned` marker, `DefaultReturn`, return codes |
| [Changes from U18 (response shaping execution)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u18-response-shaping-execution) | 4 | MCP default preset `standard`; excluded slots no longer run |
| [Changes from U19 (resource limits)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u19-resource-limits) | 12 | `pulse.Limits`; ctx honoured in record loops; `ComposeParallel` error reporting; estimate fixes |
| [Changes from U20 (observability)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u20-observability) | 7 | `observe` hooks, metrics and log attributes; `ServeInfo` no longer `==`-comparable |
| [Changes from U24 (matrix operators)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u24-matrix-operators) | 11 | `MAT_*` operators; per-spec streamability; `PULSE_MATRIX_NOT_PSD` scope |
| [Changes from U41 (derived cohort)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u41-derived-cohort) | 20 | `Materialize`; explicit schemas map by name; `f32` inference tightened; coded CLI schema errors |
| [Changes from U42 (fit scoring)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u42-fit-scoring) | 1 | A null predictor scores `null`, not `0` |
| [Changes from U27 (vector metrics and aggregates)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u27-vector-metrics-and-aggregates) | 16 | Metric registry and vector aggregates; `sqeuclidean` renamed; NaN-aware distances |
| [Changes from U54 (multi-grouper)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u54-multi-grouper) | 6 | Every `groups` entry runs; key-column collisions refused |
| [Changes from U46 (grouped analysis)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u46-grouped-analysis) | 34 | Tests and post-tests run per group; overlay host-shape refusals; Compose series overlays |
| [Changes from U28 (matrix overlays)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u28-matrix-overlays) | 14 | Residual, perceptual-map and raking overlays; exact Kendall p; matrix inference floor |
| [Changes from U29 (vector field types)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u29-vector-field-types) | 13 | `vec_*` field types; `extend.Record` vector accessor; vectors refused in scalar slots |
| [Changes from U30 (matrix extensions and hardening)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u30-matrix-extensions-and-hardening) | 23 | `ComposedResponse.Fits` type; undefined figures become `null`; NaN handling; rotations; overlay refusals |
| [Changes from U35 (predict / runtime parity)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u35-predict--runtime-parity) | 48 | Predict refuses what the run refuses; field-type refusal codes; estimate and export fixes |
| [Changes from U44 (strict input)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u44-strict-input) | 43 | Strict decoding at every depth; CLI exit status; coded facet warnings; JSON shapes for schemas and shards |
| [Changes from U45 (binary and decimal)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u45-binary-and-decimal) | 12 | Decimal and `packed_bool` in expressions, counts and tests; formula compile errors |
| [Changes from U47 (survey tables)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u47-survey-tables) | 19 | Weighted crosstab margins; pairwise cell bases; labelled `.sav` export; banners |
| [Changes from U48 (experiment readout)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u48-experiment-readout) | 19 | Sorted test labels; `TEST_PROP_Z` checks; test-only requests stream; covariates |
| [Changes from U49 (model workbench)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u49-model-workbench) | 34 | `PULSE_SLOT_FAILED` partial results; GLM separation; numeric bucket order; numeric range tables; jackknife |
| [Changes from U50 (local time)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u50-local-time) | 16 | Weekday order and numbering; null date parts; null-aware attributes; export label checks |
| [Changes from U55 (previous state)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u55-previous-state) | 5 | `ATTR_PREVIOUS_STATE` and its ambiguous-tie warning; bound attribute schema widening |
| [Changes from U34 (extension validation)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u34-extension-validation) | 14 | Extension components probe-validated; nil factories refused; synth extension distributions changed |
| [Changes from U56 (operation panic recovery)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u56-operation-panic-recovery) | 3 | A panic inside an operation becomes a coded error |
| [Changes from U36 (reference oracles)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u36-reference-oracles) | 20 | Test figures aligned with R (tau-b, Shapiro-Wilk, Fisher, KS, gamma dispersion, penalized SEs) |
| [Changes from U53 (custom regressions)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u53-custom-regressions) | 19 | Registered `REG_*` models score and save; matrix `PriorPrecision`; params checked at request time |
| [Changes from U51 (archive scale)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u51-archive-scale) | 37 | Streamed archives; exact `u64` keys and cells (`uint64` Go type); compensated sums; estimate re-measures |
| [Changes from U31 (guidance guides)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u31-guidance-guides) | 12 | Example outputs and metadata; example search flags |
| [Changes from U38 (skill sync)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u38-skill-sync) | 14 | `GROUP_DATE` refuses non-temporal fields; manifest declaration corrections; skill budgets |
| [Changes from U37 (shell completion)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u37-shell-completion) | 5 | *Additive*: `pulse completion`; generated flag help |
| [Changes from U57 (transformed predictors)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u57-transformed-predictors) | 5 | Regressions and attributes read window outputs; non-finite inputs refused |
| [Changes from U58 (expression maths, lags and params)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u58-expression-maths-lags-and-params) | 14 | Trig built-ins; `params.<name>` in expressions; FMA-free synth maths (last-bit figures) |
| [Changes from U59 (SEM extensions)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u59-sem-extensions) | 29 | Ordinal SEM, polychorics, groups and bootstrap; SEM fits become matrix fits and save |
| [Changes from U60 (MMM estimation)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u60-mmm-estimation) | 26 | `WIN_ADSTOCK` renamed; unknown window and regression codes; the Compose `optimize` block solves |
| [Changes from U62](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u62) | 8 | Public `mcmc`; regression warnings and context; return digests move |
| [Changes from U63 (mmm-followups)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u63-mmm-followups) | 19 | `contrib/mmmpulse` removed (MMM models built in); `--limit` on every leaf; reserved `sweep_axis` |
| [Changes from expression-wires](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-expression-wires) | 4 | *Additive*: `RequestReads` and column-naming params; facet `params` |
| [Changes from cohort-reshape](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-cohort-reshape) | 12 | Reshaped cohorts carry the SPSS sidecar; exports from archives and anchors |
| [Changes from observability-adapters](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-observability-adapters) | 5 | `contrib/otelpulse` and `contrib/prompulse` become `observe/otel` and `observe/prom` |
| [Changes from vibe-2026-10-31](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-vibe-2026-10-31) | 5 | Stable percentile ties; population overlays count empty categories |
| [Changes from U52 (synth realism)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u52-synth-realism) | 16 | `datetime` profiles; `u4` draws refused, not masked; fitted models; disclosure report |
| [Changes from U61 (cross-arch determinism)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u61-cross-arch-determinism) | 17 | FMA-free statistical kernels: last-bit figure changes on amd64 and arm64 |
| [Changes from U64 / U65 (reference validation, regression depth)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-u64--u65-reference-validation-regression-depth) | 19 | QR-solved OLS; negative binomial; margins |
| [Changes from lookup-tables-loader](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-lookup-tables-loader) | 13 | Lookup tables and `range_label()`; reserved names; feature rows |
| [Changes from ci-platform (U77)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-ci-platform-u77) | 25 | Windows fixes; every uncoded error coded; hardened Arrow, Parquet, Excel and NDJSON readers |
| [Changes from test-hygiene](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-test-hygiene) | 4 | `PROCESSING_REGRESSION_NOT_IMPLEMENTED` removed; decimal `Sqrt` and SEM kernels fixed |
| [Changes from library-gaps (U79)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-library-gaps-u79) | 45 | Optimize bounds; model files name their sections in a `features` list; reserved `response` / `result`; template and axis splicing |
| [Changes from predict-extension-parity-2 (U67)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-predict-extension-parity-2-u67) | 27 | Extension overlays on every host and as features; declared flags enforced; predict parity |
| [Changes from overlay-measure-correctness (U66)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-overlay-measure-correctness-u66) | 21 | Compose overlays score the named measure; multi-measure crosstabs; `AGG_PERCENTILE` requires `percentile` |
| [Changes from archive-storage (U73)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-archive-storage-u73) | 9 | In-place `AddShard` with crash repair; archive-level index sidecars |
| [Changes from memory-bounds (U74)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-memory-bounds-u74) | 5 | Lower peaks on the parallel reducers; `total()` formulas run in parallel and in chains |
| [Changes from mmm-bayes-depth (U70)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-mmm-bayes-depth-u70) | 13 | Bayesian MMM adstock kernels, saturations, geo panels and scorer; predictor names restricted |
| [Changes from mmm-optimize-depth (U71)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-mmm-optimize-depth-u71) | 11 | Optimize gradients; adstock carried into holdout scores; categorical lags |
| [Changes from compose-sweep-2 (U72)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-compose-sweep-2-u72) | 10 | Adaptive sweeps; integer axes; `for_each` inside sweeps |
| [Changes from regression-ordinal-multinomial (U68)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-regression-ordinal-multinomial-u68) | 16 | Ordinal and multinomial fits score, bind, resample and compare |
| [Changes from zones-labels-2 (U75)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-zones-labels-2-u75) | 12 | Default zone fields; integer-coded label bindings; zero-spread warning |
| [Changes from synth-fidelity-2 (U76)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-synth-fidelity-2-u76) | 19 | Cohort `union`; trend-aware date profiles; `HourTVD` optional; fixture CSVs regenerated |
| [Changes from sweep-trace](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-sweep-trace) | 3 | *Additive*: adaptive sweep round trace |
| [Changes from regression-depth-2 (U69)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-regression-depth-2-u69) | 16 | Refusals lifted for penalized and resampled fits; bootstrap seed moved; `TEST_ANOVA_RM` duplicate cells refused |
| [Changes from docs-content (U32b)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-docs-content-u32b) | 9 | Native Arrow / Parquet inference; registered CLI codes; messages and fixups name wire keys |
| [Changes from docs-validation (U32c)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-docs-validation-u32c) | 5 | Facet population code; served example `data_dir` |
| [Changes from pre-v1 (U33)](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#changes-from-pre-v1-u33) | 54 | Listed one row per bullet in "Changes in the final pre-release cycle" above |
| [Third-party dependency](https://github.com/frankbardon/pulse/blob/main/docs/roadmap/v1.0.0-api-and-release/03-embedder-migration.md#third-party-dependency) | — | `afero.Fs` stays in the frozen API |

## Reporting a problem

If an upgrade breaks something STABILITY.md covers, please open an issue
with the two versions and a reproducing request.
