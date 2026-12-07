# Agent working practices

**Load before any delegated or agent work.** Every `.claude/agents/pulse-*.md` persona points here first. A persona adds only role-specific rules and repeats the few that matter most for it. If the two disagree, this file wins; report the conflict.

Each rule's reason comes from a failure this repo already shipped.

## Context loading

- Read `CLAUDE.md` first, then the reference INDEX for your change (its "Reference Docs" table), then only the slices your change triggers. A file with a same-named subdirectory is an index; its "How to load" note names the slices. *Why: the corpus is several hundred KB; bulk-loading it uses up the context the change needs.*
- Never load a whole `.claude/reference/` directory or every slice; find a rule's slice with `grep -l '<identifier>' .claude/reference/<index>/*.md`.
- Load a `history.md` slice only for a past decision's rationale. *Why: its superseded wording reintroduces fixed bugs.*
- If you were handed an effort brief or a dispatch contract, read it before re-exploring the repo.

## Sites first

- Before grepping, run the `sites` tool for what you are changing: `make sites ARGS="<mode> …"`, mode `op`, `new-op`, `slot`, `fixture`, `field-type`, `error-code`, `mcp-tool`, `io` or `categories` (`go run ./internal/tools/sites --help` lists the arguments). Recipe: `docs/src/internals/finding-change-sites.md`. *Why: it derives the checklist, gates and goldens from code; a hand grep misses sites that do not name the identifier.*
- Use grep only to fill gaps: the tool still misses whole-repo runners and floors (an every-example runner, a call-site floor) and parity suites that never name the operator, so grep the operator / kind name across the root parity tests even when it is clean. Report missed sites in your hand-back.
- The tool finds sites; the slices it lists under "Read before editing" say what each must contain.

## TDD and falsification

- Tests go in the same commit as the implementation, with no exceptions. *Why: an untested change gets merged and never gets its test.*
- Prove each key new test can fail: revert one production line, confirm the test fails, restore it. *Why: about half of past work packages had a test that passed whether or not the code was right.*
- Never use `t.Skip` and never disable a gate to get green. Report the failing gate with its name and an error excerpt.

## Goldens and generated files

- Never hand-edit a golden or a generated file. Regenerate with `-update` (`go test ./descriptor/ -run 'Test.*Golden' -update`, and the apigolden equivalent) or with the generator (`make docs` regenerates `docs/src/guide`; `make reference`). Then re-run without `-update`. *Why: `TestGoldensNotHandEdited` and `TestDocsGeneratedCurrent` catch hand edits, and a hand edit hides a real diff.*
- Always pass `go test -count=1`. *Why: a cached pass once hid a stale API golden.*

## Cross-architecture numerics

- Values from gonum decompositions (SymEigen, SVD, QR) and everything seeded by them (PCA, `MAT_FACTOR` rotations, `TEST_MANOVA`) can differ by a few ulps between amd64 (CI) and arm64 (local); `.claude/reference/matrix-and-vectors.md` permits this; residuals: `docs/src/library/linalg.md` (Not covered).
- Never store the exact bits of such a value in a golden or an oracle fixture. Compare stored fixtures within the documented tolerance. *Why: a fixture that matched bit for bit on arm64 failed in amd64 CI.*
- Keep bit-exact checks only in two cases: (a) both sides are computed live in the same process, for example across `DecodeWorkers` or `ShardWorkers` counts; (b) the path is declared FMA-free (`CoMoment`, the SPD reference kernels, the metric registry).
- In an FMA-free kernel, write the barrier as an explicit `float64(x*y)`.
- Test-input generators too: arm64 fuses `a*b + c`, amd64 does not. Write `float64(rng.NormFloat64()*k) + c` wherever the output feeds a bit-exact fixture. *Why: a frozen-word test passed on arm64, failed in amd64 CI.*
- Never call `math.Signbit`, or compare raw bits, on a value that can be NaN. Guard NaN explicitly first. A runtime 0/0 is `0x7ff8…` (sign clear) on arm64 and `0xfff8…` (sign set) on x86 SSE. *Why: a sign check on a possibly-NaN statistic passed locally and failed in amd64 CI.*
- Cross-arch proof = the committed fingerprint golden (`internal/fingerprint`) plus CI's linux/amd64 run, never a container. Detail: `matrix-and-vectors/linalg.md` (Cross-architecture detail).

## Test tiers and parallelism

- Every top-level test starts with `t.Parallel()`, or says why not with `// serial: <reason>` above or inside it (`TestTestsParallelByDefault`).
- A test of 1 s or more goes in a `*_heavy_test.go` file (`//go:build heavy`), or is made cheaper. `make test` = fast tier, `-parallel 1`, 1 s budget (subtests charge their parent); `make test-heavy` = both tiers. Worker-invariance: `internal/testutil/invariance`.

## Local gate set

This set covers everything CI runs:

1. `GOTOOLCHAIN=go1.26.1 make lint` (`fmt-check` + vet + staticcheck). An unformatted file fails it, in CI too; `make fmt` fixes it. *Why: with a newer local toolchain, staticcheck breaks on export data.*
2. `go test -tags heavy -count=1 ./...`
3. `make smoke`. The embedder module is nested, so `./...` never reaches it.

A story or companion agent runs only its touched packages' tests, any whole-repo gate it added or changed, and lint, unless told otherwise. The checkpoint or the PR owner runs the full set. After a push, check CI itself (`gh pr checks`). *Why: local arm64 misses amd64 divergence.*

## Agent evaluation runs

- Give each eval agent a fresh session; run the import task last and alone. The orchestrator never assembles a submission the agent did not write (`docs/src/contributing/agent-eval.md`). *Why: carried-over context broke run r4; a parallel import polluted r1.*
- On macOS replace a running binary by `rm` then `cp`, never `cp` over it. *Why: an in-place copy got the server SIGKILLed (exit 137).*

## Shared-checkout safety

Other agents may share the checkout and git index.

- Never run `git add -A`, `git commit -a`, `reset`, `stash`, `--amend`, `checkout` / `switch`, or a rebase of commits you did not write.
- Stage and commit explicit paths with `git commit -F <msgfile> -- <paths>`. Check `git status` for surprise files first.
- Never commit `.planning/`.
- Never put a CI-skip directive in any commit message. *Why: a skipped milestone commit once left the final commits without CI and blocked the PR.*
- Commit, but do not push, unless your dispatch says otherwise.

## Known limits and decisions

- Do not defer silently. If a known limit is contained, fix it in the same story or PR. *Why: deferred doc and skill updates never happened.*
- If a limit is not contained, hand it back with a size estimate (the sites involved, roughly how much work) so the owner can add a fix story or file it as a GitHub issue labelled `deferred` (milestone `v1.x` or `v2`). Do not leave it as a release-note caveat.
- A contract-level choice (wire shape, a default, a refusal versus a coercion, a `format_version` question) belongs to the owner. Return it as needs-decision with the question. Do not guess.

## Predict/runtime parity

- Every new refusal, execution arm, dispatch decision or streamability verdict needs a test that predict and runtime agree on the same request. *Why: `internal/descriptor/predict.go` cannot import the engine, so the two sides drift unless a parity test pins them. Several shipped predict/runtime mismatches came from exactly this.*

## CLAUDE.md budget

- CLAUDE.md is not an Update Demand companion. Contract detail goes in the per-area reference slice, the skill or the book; edit CLAUDE.md only when a rule every session needs changes. It stays under `TestClaudeMdSizeBudget`'s ceiling, which is never raised. *Why: CLAUDE.md is loaded on every turn of every session.*
- Reference files have ceilings too (an unsplit file carries the slice one): a file past one is split (again) and the new slice named in its index. Every `.claude/reference/...` pointer must resolve (`TestReferenceDocPointersResolve`; rules in `.claude/reference/update-demand/gates.md`).
