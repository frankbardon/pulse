# Observability

Embedder-facing contract for how a host watches a Pulse instance: structured logs, hooks, metrics, the two adapter packages and `pulse mcp`'s OTLP export. Observability is **behaviour, not a feature**: no `features.go` row, absent from `feature_set_digest`, `format_version` stays `"1.1"`, no runtime skill beyond one `pulse mcp` `OTEL_*` line in `skills/session-bootstrap.md`, no `PULSE_*` env var. Guide for embedders: `docs/src/library/observability.md`.

## Shape

Three independent `pulse.Options` fields, each nil by default:

- `Logger *slog.Logger` — stdlib `log/slog` only. Never `slog.Default()`; a nil Logger is silent.
- `Hooks *observe.Hooks` — `OnOperationStart` / `OnPhase` / `OnOperationEnd`, each independently optional.
- `Metrics observe.Metrics` — an instrument factory (`Counter` / `Histogram` / `UpDownCounter`).

Observability is ON iff any of the three is set (`p.observing()`); then each operation pays one request-hash and one clock read. **Off adds no allocation** (`TestObservabilityOffNoAllocs`). No per-row clock read ever. The vocabulary lives in the leaf public package `observe` (stdlib only, `TestObserveImportBoundary`); the facade instruments through the private `p.observe` / `observed` helper (`observability.go`), never `Service.BoundRequest` (it nests per slot).

## Operation kinds, phases, arms, scopes

Generated from `observe.AllOperationKinds()` / `AllPhases()` / `AllArms()` / `AllScopes()`. `TestObservabilityDocCoversEnums` fails if a value is missing here.

- **OperationKind** (several methods share a kind: `Inspect` / `InspectEnvelope` / `InspectBytes` are `inspect`; `Manifest` / `ManifestForIntent` are `manifest`; `Predict` / `PredictEnvelope` / `PredictBytes` / `PredictCompose` / `PredictFacet` / `PredictChain` / `PredictMaterialize` / `PredictExport` / `PredictConvert` are `predict`; `Import*` are `import`; `FilterToFile` / `FilterToFileBySetAndExpr` / `FilterToFileWithOptions` / `FilterToFileWithRequest` are `filter_to_file`; `VerifyShardArchive` / `RepairShardArchive` are `shard_verify`; `AddShard` / `AddShardWithOptions` are `shard_add`; `SetCohortZoneField` / `ClearCohortZoneField` are `cohort_zone`): `open`, `process`, `process_stream`, `compose`, `compose_parallel`, `process_chain`, `facet`, `facet_schema`, `lookup`, `count_records`, `inspect`, `predict`, `manifest`, `payload_schema`, `import`, `export`, `convert`, `imports_sweep`, `drop`, `sample`, `filter_to_file`, `synth`, `synth_stream`, `profile`, `dedup`, `materialize`, `rake`, `widen`, `index_build`, `index_verify`, `index_list`, `index_drop`, `shard_create`, `shard_add`, `shard_remove`, `shard_list`, `shard_extract`, `shard_compact`, `shard_verify`, `template_render`, `template_reload`, `cohort_zone`.
- **Phase** (execution order; reported only when it ran): `plan`, `open`, `decode`, `scan`, `reduce`, `post`, `overlay`, `shape`.
- **Arm** (`""` = no request engine ran): `buffered`, `streaming`, `fused_crosstab`, `parallel_decode`, `shard_parallel`, `join`.
- **Scope**: `top` (host call), `child` (a Compose slot or ProcessChain stage Pulse fired).
- **Code** (`OperationResult.Code`): `ok`, `uncoded` (plain Go error), else a registered error code. Never a message.

**Not operations** (no `OperationKind`, deliberately): the in-memory getters (`Ontology`, `Skills`, `SkillsForIntent`, `Skill`, `ListTemplates`, `GetTemplate`, `Limits`, `LabelTables`, `RangeTables`, `LookupTables`, `ErrorLookup`, `ErrorsByDomain`, `ErrorsSearch`, `ExamplesSearch`, `ExamplesSearchWith`, `ExampleGet`, `FeatureProfile`, `FeatureSetDigest`, `Fs`, `ResolveLabel`, and `Recommend` — unbound it renders in-memory guidance; cohort-bound it reads only a cohort's header, schema and sidecar and validates its drafts with in-process predicts that fire NO `predict` operation, hook or metric; `Explain` likewise — request mode renders in-memory guidance and, over a cohort, reads only its header, schema and sidecar through in-process predicts that fire nothing; `RequestReads` — a parse of a caller-held document against the in-memory manifest; `ClassifyPostWindow` — a cohort-less classification of a caller-held request that reads at most the saved files its `models` / `populations` name and a join's right schema, firing no `predict` operation; `DescribeTemplate` — a template's declarations plus, over a cohort, only its header and schema, no request run) and the filesystem-touching `CohortArtifacts`, `NewCohortBuilder` (its `Add` / `Create` fire `shard_add` / `shard_create` through the public calls), `Imports`, `ResolveImport`, `ResolveCanonicalSchema`, `ApplySeriesOverlays`, `InvalidatedSidecars`, `Watch*`, `ExportReference` (a render of in-memory guidance written to a caller filesystem). Reason: each is either pure memory (nothing to time), a builder/handle whose real work reaches an instrumented call, or a filesystem helper outside the request path; instrumenting them would add label values without information. Kept at the v1 freeze (#234; rationale also on the `observe.OperationKind` GoDoc); a kind added later is additive, and hosts must tolerate an unknown `OperationKind`. `TestObservedMethodsCoverSurface` forces any NEW exported `*Pulse` method into `obsCalls` or `uninstrumentedMethods` (both in root `observability_test.go`, the authoritative lists), so none skips silently.

## Logs

Stable **attribute keys** (the message text is NOT covered by the stability promise): `op`, `cohort` (when the operation addresses one), `request_hash` (when it takes a request), `duration_ms` (float64), `rows_scanned` (only when > 0), `code`; Debug plan record adds `arm`, `workers`, `shards`, `projected_fields` (the decode's retained-field count, `0` = full decode; `OperationResult.Projected` is `> 0`) — the streaming, buffered, crosstab, parallel-decode and shard-parallel arms all project; join stamps `0`; `pulse.New` logs op `new` + `template_dirs`.

| Level | Record | When |
|---|---|---|
| Debug | `pulse: execution plan` | an operation that reached an execution arm (written by the facade from the carrier snapshot; not inspect/predict/lookup/facet/sample) |
| Info | `pulse: operation completed` | `index_build`, `index_drop`, `shard_create/add/remove/compact`, `cohort_zone` — NOT `shard_extract`, NOT `widen`. `imports_sweep` and `template_reload` log from their own packages (they also see sweeps/rescans no facade call triggers); the facade `template_reload` logs only on failure; the MCP cohort scan logs op `mcp_cohort_scan` |
| Info | `pulse: instance ready` | `pulse.New` |
| Warn | `pulse: operation warning` | one per result warning, `code` only |
| Warn | `pulse: limit exceeded` | a `PULSE_LIMIT_EXCEEDED` trip: `limit`, `configured`, `observed` only |
| Error | `pulse: operation failed` | a failed operation, by `code` only (a limit trip logs both) |
| Warn | `pulse: observability hook panicked` | `hook` + `op` only |

**Privacy rule.** Logs carry identifiers, counts, timings, enums and error `code` — never an error message or `details` (beyond the limit triple), an expression, a filter value, a dictionary entry or a record. Warnings are reported by code only, and **string-only warnings (tests, synth) are skipped** because their text can echo values. Warning carriers: `Response` (+ overlay layers), `ComposedResponse`, `ChainResponse`, `FacetResult`, `SampleResult`, `Envelope`, shard results, Import/Export/Convert reports, `DedupResult`, `FilterToFileResult` (`resultWarningCodes`). Enforced by `TestObservabilityNoRowData`. Logs go to **stderr only**: the CLI writes there and MCP stdout is JSON-RPC.

## Hook contract

- `OnOperationStart(ctx, info) ctx` fires before any work; a non-nil returned ctx replaces the operation's context for the work, `OnPhase` and `OnOperationEnd` (the place to start a span).
- `OnPhase` fires **at operation end**, once per phase that ran, in execution order, just BEFORE `OnOperationEnd` — not in real time. Phases are contiguous laps summed per phase (a phase that ran in pieces reports the sum). Per-arm lists (pinned by `TestObservabilityPhases`): streaming `plan,open,scan`; buffered `plan,open,decode,scan,post[,overlay]`; fused crosstab `plan,open,scan`; crosstab buffered / join `plan,open,decode,scan` / `plan,open,scan`; shard-parallel and parallel-decode `plan,open,scan,reduce`; `+shape` when a `return` plan exists on Process/Compose/Chain. **Streams have no `shape` phase** (shaping is per row inside `scan`); a stream's `scan` includes backpressure/consumer time once the 4-chunk buffer fills. Join's `open` includes the right-side hash build; shard-parallel's `open` is the archive read; parallel-decode's `open` is the mmap. Shard-parallel's `scan` includes its partial merges (incremental, in shard order); its `reduce` is the finalize.
- `OperationInfo`: `Kind`, `Scope`, `ID` (never 0), `Parent`, `Index`, `Cohort` (a cohort union: its members' cohort paths in declared order joined by `+` — top-level and Compose child alike, never a member label; `TestObserveUnionCohort`), `RequestHash`. `OperationResult`: `Duration`, `Code`, `RowsScanned/Matched/Out`, `BytesRead`, `Shards`, `Workers`, `Arm`, `Projected`.
- **Children.** Compose / ComposeParallel slots and ProcessChain stages are child operations with `Kind` = the PARENT's kind (a compose child, not `process`), `Scope` child, `Parent` = the parent ID, `Index` = slot/stage. Each has its own exec carrier. **Parent result aggregates**: rows and bytes summed, `Workers` / `Shards` the max, `Projected` any, `Arm` the children's arm if they all agree else `""`. Children log only Debug plan records; failure and warning records come from the parent once. Parent phases: Compose `plan[,overlay][,shape]`; Chain `plan,open[,overlay][,shape]`.
- **Carrier.** The per-op exec carrier is installed whenever ANY of Logger/Hooks/Metrics is set, because the Debug plan record reads it. Rows come from `Response.Metadata`, independent of `Components`; `bytes_read` counts through a counting `afero` wrapper after `Open` plus mmap regions (the Open-time header/schema read is not counted; shard-parallel counts the whole archive). Lookup, facet and sample stamp no arm.
- **Streaming end.** `ProcessStream` wraps its iterator: the operation ends on exhaustion, a `Next` error, `Close`, or ctx cancel — whichever comes first. `ProcessStreamResult` / `SynthStream` end in the producer goroutine just before the terminator is sent. Cancel ⇒ code `uncoded`. **A leaked iterator (never drained, closed or cancelled) never ends** — its in-flight gauge stays up. Think-time between reads counts toward `scan`.
- **Panics.** A hook panic is recovered per call; the operation's outcome is unchanged; logged by hook + op only (never the panic value) and counted in `pulse_hook_panics_total{hook}` (`start`, `end`, `phase`). A panic inside the operation is a separate contract (next section).
- Hooks run synchronously on the operation's goroutine and must be fast and non-blocking.

## Operation panic recovery

A panic raised inside an operation (a faulty extension operator, an engine bug) becomes a coded error instead of crashing the host. Expr-function panics are recovered by expr-lang itself and surface as `PROCESSING_RUNTIME` (unchanged); extension probe-time panics are `PULSE_EXTENSION_FACTORY_PANIC` at `New` (separate).

- **Code and shape.** `PROCESSING_PANIC` (distinct from `PROCESSING_INTERNAL`, an invariant violation). Built in ONE place, `internal/oppanic.Error`: `details.op`, `details.panic_type` (the Go type NAME, never the value), `details.stack` (at most 32 frames, `"function file.go:line"`, base file name, starting at the panicking frame). No `Cause`. **Privacy:** the panic value can carry row data, so message, details and logs never hold it; logs carry `code` only (`TestObservabilityNoRowData`).
- **Sites.** (1) The facade: `observe` / `observed` / `observedStream` recover ABOVE the off-path early return, so the off path (no Logger/Hooks/Metrics) recovers too, allocation-identical (`TestObservabilityOffNoAllocs`); on the on path the recovered error reaches `run.end`, so log, `OnOperationEnd.Code` and `pulse_operations_total{code}` all say `PROCESSING_PANIC`; Compose children are ended before the parent. (2) Worker pools, recovered per goroutine and returned through the worker group / result channel, siblings cancelled: `details.op` is the POOL name (`parallel_decode`, `shard_parallel`, `compose_parallel`, `compose_fits`, `compose_post_fit`), not the operation kind (the kind is on the hooks/log via the facade op). (3) Stream producers (`synth_stream`, `process_stream`): the error arrives as a `StreamErrored` terminator, the channel closes, no goroutine leaks.
- **Compose.** `ComposeParallel` with `CollectErrors`: a panicking slot lands inside the existing `SERVICE_INTERNAL` aggregate (no Cause, so `errors.As` does not find `PROCESSING_PANIC`); fail-fast (the zero value) keeps the chain. Compose fits gives the same error at any worker count.
- **Knob.** `Options.DisablePanicRecovery` (default false, per instance, threaded into the service via `SetDisablePanicRecovery`): every site re-panics with the ORIGINAL value; at the facade the observed operation is still ended with `PROCESSING_PANIC` first. A re-panicking pool worker still runs its outer defers while it unwinds, so pools join ONLY on a normal return (`joinOnReturn` / `workerGroup`, never a deferred `wg.Done` or `errgroup`): the caller stays in `Wait` until the crash and never returns a partial "success" first (`TestPanicRecovery_PoolsNeverDeferJoin`). The CLI and `pulse mcp` always recover (no flag): the coded error flows through `writeCodedErrorEnvelope` / MCP error results, exit 1.
- **Not recovered, by design.** The `watch.go` stat poller, the `internal/obsprom` HTTP server, and the `context.AfterFunc` in `observability_stream.go`.
- **Test policy.** The root and `internal/service` `TestMain` force recovery OFF through the unexported `testForcePanicRecoveryOff` so engine bugs stay loud; other packages that run operations set `DisablePanicRecovery: true` in their fixtures (`internal/synth`, descriptor parity, `internal/embeddersmoke`, `observe/otel`, `observe/prom`); CLI/MCP tests stay recovering. Gate `TestPanicRecoverySuiteIsolated`: only `panic_recovery*_test.go` (any package) and `internal/oppanic` tests may name `PROCESSING_PANIC`.

## Metrics

Eight metrics, names unexported (`observability_metrics.go` `metricNames`), HELP text in `obsprom.Help`. Values are float64. Label values come only from closed enums (kinds, scopes, phases, limit names from `limits.Names()`, hook names, `errors.AllCodes()`), so cardinality is bounded.

| Metric | Type | Labels | Scope |
|---|---|---|---|
| `pulse_operations_total` | counter | `op`, `code`, `scope` | top + child |
| `pulse_operation_duration_seconds` | histogram | `op`, `scope` | top + child |
| `pulse_phase_duration_seconds` | histogram | `op`, `phase` | top-level only |
| `pulse_rows_scanned_total` | counter | `op` | top-level only |
| `pulse_bytes_read_total` | counter | `op` | top-level only |
| `pulse_limit_trips_total` | counter | `limit` | top-level only |
| `pulse_hook_panics_total` | counter | `hook` | — |
| `pulse_operations_in_flight` | up-down | `op` | top-level only |

**Counting scope.** A parent already aggregates its children, so only operations_total and operation_duration_seconds count children (split by `scope`); the rest count top-level only to avoid double counting. A code not in `errors.AllCodes()` counts as `uncoded`; a limit name outside `limits.Names()` is not counted.

**Factory contract (`observe.Metrics`).** Pulse calls the factory **at most once per name+label tuple** and caches the result. Small-label-space instruments and `operations_total{code="ok"}` (~600 calls) resolve while building the instance; `operations_total` for a non-ok code resolves **lazily** on first use, so the factory **may be called after `New`, from any goroutine, and MUST be safe for concurrent use**. Pre-resolving all codes would cost ~22k factory calls per `New`; the lazy split keeps `New` with metrics ≈0.33 ms / 0.40 MB (`TestObservabilityMetricsNewCost`, `TestObservabilityMetricsLazyConcurrent`, `BenchmarkNewWithMetrics`). Bucket boundaries are the adapter's choice.

**`internal/obsprom`** (stdlib Prometheus text 0.0.4; backs `pulse mcp --metrics-addr`): prints HELP + TYPE for every family always, but a **series only after its first write** (Pulse pre-resolves thousands of instruments; printing them at zero would bloat every scrape); histogram buckets allocate on first `Observe`. `DefaultBuckets` = 0.5 ms–60 s, 16 bounds (`0.0005 … 60`), `le` inclusive. A negative counter delta is ignored; an invalid name or a kind clash yields a no-op instrument. `Listen(addr, reg)` binds synchronously (a bad or busy address fails there), serves `GET /metrics` only (404 otherwise). **`/metrics` has NO authentication** — bind loopback or front it; no port opens unless `--metrics-addr` is given.

## CLI and MCP

Root persistent flags `--log-level off|debug|info|warn|error` (default `off`) and `--log-format text|json`, stderr only; an unknown value is `CLI_INPUT`. `pulse mcp --metrics-addr HOST:PORT`. Leaves that never build a `*pulse.Pulse` (`import`, `convert`, `skills`, `errors`, `version`, `features`) accept the log flags but emit nothing. The `pulse mcp` startup line (stderr, after `gosdk.Register`) names the data directory, bind-on-open, cohort-scan, effective `return` preset (`(custom)` for include/exclude-only), log level and the metrics address; `mcpserve.ServeInfo` carries `DefaultReturn` and `Limits []descriptor.LimitMeta` (so it is not `==`-comparable). The test-only helper env `GO_WANT_PULSE_CLI_HELPER` is not a `PULSE_*` var.

## Adapter packages (`observe/otel`, `observe/prom`)

`observe/otel` (package `otelpulse`) and `observe/prom` (package `prompulse`) are public packages of the ROOT module — no nested module, no separate `go get`, no lockstep tags; they ride the root tag and `TestPublicAPIGolden`. The root module requires OpenTelemetry and `client_golang`, but only the adapters and the CLI may import them: `TestObservabilityVendorImportBoundary` (fast, `internal/integration/observability_vendor_boundary_test.go`) keeps root `pulse`, `observe`, `internal/obsprom` and `mcpserve` free of `go.opentelemetry.io/` and `github.com/prometheus/`; `TestObservabilityVendorImportBoundaryModule` (heavy) walks the whole module with the allowlist `observe/otel`, `observe/prom`, `internal/cli`, `cmd/pulse` (test variants included) and fails if an adapter stops showing its vendor dependency. A library embedder that never imports an adapter links no vendor code.

- **otelpulse**: `Hooks(tp trace.TracerProvider)` (spans) and `Metrics(mp metric.MeterProvider)`; symbols `SpanName`, `ScopeName` (`github.com/frankbardon/pulse/observe/otel`), `Attr*` keys, `DefaultBuckets`. Span name `pulse.<kind>`; a child span is `pulse.process` with the parent kind in `pulse.op`, `pulse.scope=child`, `pulse.index`. Attributes: `pulse.op`, `pulse.scope`, `pulse.cohort`, `pulse.request_hash`, `pulse.code` (every span), `pulse.error_code` (+ span status Error on failure), `pulse.arm`, `pulse.rows_scanned/matched/out`, `pulse.bytes_read`, `pulse.shards`, `pulse.workers`, `pulse.projected`; zero counters are omitted. Phases are span events (`pulse.phase`, `pulse.phase.duration_ms`) timestamped operation start + the summed earlier phase durations — APPROXIMATE, since phases are reported at end.
- **prompulse**: `Metrics(reg prometheus.Registerer, ...Option)`, `WithBuckets`, `DefaultBuckets`. Series appear on first write (children created lazily), vectors are reused on a shared registry, a name clash degrades to a no-op instrument. Both adapters' Help text and buckets are pinned equal to obsprom's (`parity_internal_test.go` in each, importing `internal/obsprom`).
- **Dependencies.** OTel / `client_golang` are ordinary root requires: a bump is a plain `go get` + `go mod tidy` and the usual gate set.

## OTLP export from `pulse mcp`

`pulse mcp` (wiring `internal/cli/otel.go`) exports traces and metrics over **OTLP/HTTP only** (no gRPC exporter), driven by the standard `OTEL_*` variables — no `PULSE_*` var, no flag. One-shot leaves never export; `mcpserve` wires no OTel (an embedder passes `otelpulse.Hooks` / `Metrics` through `Options`).

- **Opt-in per signal.** A signal exports only when it has an endpoint: `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` / `_METRICS_ENDPOINT` used as-is, else `OTEL_EXPORTER_OTLP_ENDPOINT` + `/v1/traces` / `/v1/metrics`; only one per-signal variable set → only that signal. Empty = unset. No endpoint → no providers, no goroutines, behaviour identical to a build without export.
- **Refusals** (startup, `CLI_INPUT` with `details {variable, value}`): an endpoint that is not an http(s) URL with a host; an effective protocol (`OTEL_EXPORTER_OTLP_TRACES_PROTOCOL` / `_METRICS_PROTOCOL`, falling back to `OTEL_EXPORTER_OTLP_PROTOCOL`) other than unset or `http/protobuf` — message "pulse mcp exports OTLP over HTTP only". The protocol is checked only for an exporting signal.
- **Resource.** `service.name` defaults to `pulse`; `OTEL_SERVICE_NAME` / `OTEL_RESOURCE_ATTRIBUTES` override (a partly invalid attribute list warns and keeps the valid part). The SDK reads the rest itself: `OTEL_EXPORTER_OTLP_*` headers / timeout / compression / TLS, `OTEL_BSP_*`, `OTEL_METRIC_EXPORT_INTERVAL` / `_TIMEOUT`.
- **Pipeline.** Batch span processor + periodic metric reader; the providers are never installed as OTel globals. With `--metrics-addr` too, metrics go to BOTH (a CLI-local fan-out); the obsprom scrape output is unchanged.
- **Failure and shutdown.** An export error logs slog warn `otlp export failed` and is never fatal; under `--log-level off` those errors still reach stderr through a warn-level text handler (never silent). Shutdown flushes and shuts both providers down, bounded at 5 s.
- **Startup line** gains `, otlp: traces+metrics` (or `traces` / `metrics`) and never names the endpoint; stdout stays pure JSON-RPC.

## Gates

All four iterate `obsCalls()`, which `TestObservedMethodsCoverSurface` keeps complete, so a new operation is covered without editing them. Each records how it was falsified in its doc comment.

- `TestObservabilityDefaultsSilent` — default Options write nothing (stdout, stderr, default slog, std log) and never enter the observed path.
- `TestObservabilityNoRowData` — everything on at Debug: no record value, dictionary entry, filter literal, expression or error message reaches any output (logs, hook payloads, metric labels).
- `TestHookPanicRecovered` — a panic in any hook (start/end/phase) leaves every outcome unchanged and is reported by hook + op only, and counted in `pulse_hook_panics_total`.
- `TestObservabilityOffNoAllocs` — the observe helper allocates 0 off; `process`, `count_records`, `predict` and `inspect` allocs/run are pinned to the uninstrumented baseline (the pins and their re-pin log are in `observability_gates_test.go`). **Under `-race` only the helper's zero-alloc check applies** (the race runtime adds allocations; the pins run in plain builds, i.e. CI's `make test`). A moved pin: re-measure on the merge-base first; if only your change moves it, put the work behind `p.observing()` rather than re-pinning.

Beside them: `TestObservedMethodsCoverSurface`, `TestObserveFiresStartEndOncePerOperation`, `TestObserveChildOperations`, `TestObservabilityPhases`, `TestObserveImportBoundary`, `TestObspromImportBoundary`, `TestObservabilityVendorImportBoundary`, `TestObservabilityVendorImportBoundaryModule` (heavy), `TestObservabilityDocCoversEnums` (this file lists every enum value and metric name).

## Update rules

A new `OperationKind` / `Phase` / `Arm`, metric, log attribute key or hook field updates: `observe/observe.go` (+ the `All*` list), this file, `docs/src/library/observability.md`, `observe/otel` and `observe/prom` (and their parity tests), `internal/obsprom` HELP/buckets, and `obsCalls()` for a new instrumented method. A new `OperationKind` also widens `pulse_operations_total` cardinality — bounded, but state it.
