# 02 — Stability policy (published as `STABILITY.md`)

**Decided and published.** The policy is [`STABILITY.md`](../../../STABILITY.md) at the repository root, published in pre-v1 E9-S1 (U33, #168). The root file is the one source; this page no longer carries a copy of it, so the two cannot drift. It keeps the review notes behind the policy's choices.

What changed from the U02 draft when it was published:

- **Package list rebuilt from the public-API golden (#661).** The Go API row lists the eighteen packages `internal/apigolden/testdata/public_api.txt` renders: the draft's ten plus `linalg`, `linalg/detmath`, `linalg/metric`, `optimize`, `mcmc`, `observe`, `observe/otel` and `observe/prom`. `TestStabilityPackageListMatchesGolden` (`internal/apigolden/`) holds the row to the golden in both directions.
- **No experimental tier** (owner decision 2026-11-02). MCMC, MMM, SEM and `optimize` are core and frozen like every other listed package.
- **No manifest `deprecated` promise (#662).** The draft's Deprecation section promised a manifest `deprecated: true` field that was never built. The promise is cut: deprecation is marked in GoDoc (`// Deprecated:` with the replacement) and in the release notes. The draft's "Deprecated operators keep working until v2" line went with it; the Deprecation section's "keeps working for the rest of v1" covers operators too.
- **Supported Go versions row (#664).** The policy is the Go version `go.mod` names on its `go` line (`go 1.26.1` at v1.0.0); a minor release may raise it, with a release note. `TestStabilityGoVersionMatchesGoMod` holds the row to `go.mod`. README and `docs/src/contributing/setup.md` already defer to `go.mod`.
- **Contracts embedders rely on.** A new section carries the behaviours a type signature does not show: the `ComposeOptions.CollectErrors` all-or-nothing contract (#224, #772), `mcpserve.ServeInfo` not `==`-comparable with its shape frozen (#233), tolerating an unknown `observe.OperationKind`, and the absent root alias for `types.ReturnedMarker` (#220). The draft kept the last three as review notes or a "Not covered" bullet.
- **Log attribute keys are covered.** The draft left "log messages and log fields" uncovered, which contradicted the observability contract (`docs/src/library/observability.md`: attribute keys are stable, message text is not). The policy now covers the keys and leaves message text and the set of logged operations uncovered.
- **`-alpha.N` tags** join the uncovered pre-release tags.

## Notes for review

- **The package list is the public-API golden's.** It covers [00](00-public-surface.md)'s public, public-narrowed and new classes plus the numeric and observability packages added after U02. For a narrowed package only its kept subset is exported, so "exported identifiers" is the whole promise. Embedder-facing differences from today's layout are listed in [03](03-embedder-migration.md).

- **Root aliases are not added for completeness (v1 decision, #220).** There is no `pulse.ReturnedMarker`; `types.ReturnedMarker` is the only spelling. Root aliases are sparse by design — `types.Return`, which `Options.DefaultReturn` takes, has none either — and an embedder that shapes or reads a `return` block already imports `types`, so an alias for the one marker type would freeze a second spelling for no capability. A root alias may still be added later; that is additive. `STABILITY.md` states the same (Contracts embedders rely on).

- **`mcpserve.ServeInfo` is not comparable with `==` (v1 decision, #233).** Its `Limits` is a `[]descriptor.LimitMeta`, the manifest's `limits` vocabulary. Compare it field by field. The shape is frozen as shipped (`STABILITY.md`, Contracts embedders rely on).

- **The numerical-results row is a deliberate promise.** Pulse's goldens and determinism conventions (eigenvector sign, merge order, seeded k-means) already make it achievable, and harness and LLM consumers rely on it.
- **"Default resource-limit values may be raised"** pairs with the embedder-operations decision: high defaults that can be tuned. Lowering a default would be breaking, so the policy only allows raising one.
- **The feature-profiles row** restates the allowlist decision as a compatibility promise.
