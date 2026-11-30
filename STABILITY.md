# Pulse Stability Policy

Pulse follows Semantic Versioning from v1.0.0. This file says exactly what
that promise covers, so you know what you can rely on across upgrades.

## What "stable" means

Within a major version (v1.x.y):

- **Patch** releases (v1.2.3 → v1.2.4) fix bugs only.
- **Minor** releases (v1.2 → v1.3) add features. Nothing covered below
  breaks.
- Anything covered below changes incompatibly only in a new **major**
  version (v2), which for Go means a new import path.

There is no experimental tier. Every package listed below is covered in
full, including the numeric packages (`linalg`, `optimize`, `mcmc`) and
the model families built on them (MCMC, media-mix models, structural
equation models).

## Covered

| Surface | Promise |
|---|---|
| Go API | Exported identifiers in these packages: `github.com/frankbardon/pulse` (root), `descriptor`, `encoding`, `errors`, `extend`, `io`, `linalg`, `linalg/detmath`, `linalg/metric`, `mcmc`, `mcp/gosdk`, `mcpserve`, `observe`, `observe/otel`, `observe/prom`, `optimize`, `synth`, `types`. Root aliases of internal types are covered like any other root identifier, including the fields and methods behind the alias. Additions only. The list is the public-API golden's (`internal/apigolden/testdata/public_api.txt`), and a test holds this row to it. |
| Supported Go versions | The Go version `go.mod` names on its `go` line (`go 1.26.1` for v1.0.0) and later. A minor release may raise it; the release notes say so. CI builds and tests on that Go release line. |
| `extend` consumer-only interfaces | `extend.Record` and `extend.Rows` are implemented by Pulse and only CALLED by embedders. Methods may be added to either in a minor release, so an embedder-side implementation (outside tests) is not covered. The operator-authoring interfaces an embedder implements (`extend.Aggregator`, `extend.Grouper`, …) follow the additions-only rule: their method sets do not grow; new capabilities arrive as optional sibling interfaces. |
| Raw-byte primitives | The `encoding` read/write primitives (header, schema, geometry, field values, null bitmap) are covered for **ungrouped (`0x01`) cohorts only**. Grouped (`0x02`) cohorts are written through `CohortBuilder`; reading both versions is covered by the file-format row below. |
| Third-party types | `afero.Fs` appears in the v1 API (`Options.FS`, the `io` factory) and is frozen with it. Pulse does not replace it within v1. |
| `.pulse` file format | Every cohort written by any v1 release stays readable by every later v1 release. Format versions `0x01` and `0x02` are readable forever. A newer format version is only written when a cohort uses a feature that needs it, and older binaries refuse it with a coded error rather than misreading it. |
| Shard archives | Same promise as `.pulse` files. |
| `--json` envelope | `{format_version, data, request, errors, warnings}`. New fields may appear; existing fields are not renamed, removed or retyped without a `format_version` bump, and a bump only happens in a major release. The manifest payload's own `data.format_version` (`"1.0"`) versions the manifest document and follows the same rule independently. |
| Request / response payloads | The JSON Schema served by `pulse schema` evolves additively within v1. |
| Operator names | `AGG_*`, `TEST_*`, `OVERLAY_*` etc. are not renamed or removed within v1. |
| Error codes | Code strings are stable. Message text and fixup prose may improve at any time. |
| CLI | Leaf names and documented flags are stable. Human-readable (non-`--json`) output is **not** covered. |
| MCP | Tool names, tool input fields, resource URI schemes and prompt names are stable; additions only. Protocol revisions are those the pinned go-sdk supports (`go.mod`); Pulse adds no restriction. A go-sdk bump may add a revision; none is dropped within v1 without a documented deprecation (a release note and a deprecated row on `docs/src/mcp/protocol.md`) at least one minor release earlier. `TestSupportedProtocolVersionsPinned` makes any change to the set a deliberate diff. stdio is the CLI transport; streamable HTTP is embedder-supplied through `mcp/gosdk`. |
| Feature profiles | A profile file valid for v1.x stays valid for every later v1 release. New features never appear in an existing profile. |
| Log attribute keys | The structured attribute keys of Pulse's log records (`op`, `cohort`, `request_hash`, `duration_ms`, `rows_scanned`, `code`, and the Debug plan record's keys) keep their names and meaning. |
| Numerical results | For the same input and request, results are deterministic. A minor release may change a result only to fix a documented bug, and the release notes say so. |

## Contracts embedders rely on

These behaviours are part of the covered Go API. They are written here
because the type signatures alone do not show them.

- **`ComposeOptions.CollectErrors` is all or nothing.** The zero value
  fails fast: the first request error cancels in-flight siblings and is
  returned at its slot, as serial `Compose` and the CLI do. With
  `CollectErrors` set, every slot runs to completion and any failure
  returns `(nil, SERVICE_INTERNAL)`, whose details carry
  `failed_indices` and `first_error`. Neither mode returns partial
  slots: the slots that succeeded are discarded. A slot that fails on its
  data (rather than its configuration) keeps its identity as
  `PULSE_SLOT_FAILED` inside a successful response instead.
- **`mcpserve.ServeInfo` is not comparable with `==`.** Its `Limits` field
  is a `[]descriptor.LimitMeta` (the manifest's `limits` vocabulary).
  Compare it field by field. The struct's shape is frozen as shipped.
- **Closed enums a host reads but never writes may gain values** in a
  minor release (an additive change). A host must tolerate an
  `observe.OperationKind` it does not know, rather than treat it as an
  error. The same holds for `types.FacetField.Kind` (`"discrete"`,
  `"numeric"`, `"set"` today): a client that switches on it gives an
  unknown value a default arm.
- **`pulse.ParseMemoryLimit` is the CLI's `--memory-limit` grammar.**
  The flag calls it, so the two never diverge: a byte size as
  `GOMEMLIMIT` spells it (`B`, `KiB`, `MiB`, `GiB`, `TiB`) or `N%` of
  `pulse.MemoryCeiling()` (physical RAM, lowered to the cgroup v2
  `memory.max`; refused off darwin and linux). A refusal is `CLI_INPUT`
  with `details {flag: "memory-limit", value}`. The grammar may only
  accept more within v1. It never applies the limit; the host calls
  `debug.SetMemoryLimit`.
- **Root aliases are sparse by design.** There is no `pulse.ReturnedMarker`;
  `types.ReturnedMarker` is the only spelling, as `types.Return` (which
  `Options.DefaultReturn` takes) has no root alias either. A root alias
  may be added later; that is additive.

## Not covered

- Anything under `internal/`.
- Skill-pack prose, examples, docs wording and guided-analysis text
  (Explain sentences, glossary wording). These improve continuously.
  Their *structure* (frontmatter keys, required sections) is covered by
  the MCP promise.
- Log message text, and which operations log a record.
- Performance characteristics and memory use.
- Default resource-limit values may be RAISED in any release; raising a
  default is compatible, lowering one is breaking (it can refuse a request
  that ran before) and happens only in a major release.
- Golden test files.
- Pre-release tags (`-rc.N`, `-beta.N`, `-alpha.N`).

## Deprecation

Something deprecated in v1.x:

- is marked in GoDoc (`// Deprecated:`) with its replacement, and in the
  release notes;
- keeps working for the rest of v1;
- is removed no earlier than v2.

The manifest carries no deprecation marker; read the GoDoc and the
release notes.

## Reporting a break

If an upgrade within v1 breaks something covered above, that is a bug.
Please open an issue with the two versions and a reproducing request.
