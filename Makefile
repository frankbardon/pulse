.PHONY: build clean dist image test test-heavy smoke cover fmt fmt-check vet lint staticcheck staticcheck-fast staticcheck-heavy staticcheck-merge bench bench-scale sites tzdata reference reference-optimize reference-stan reference-stan-geo reference-mmm-hill-adstock reference-mcmc reference-statsmodels reference-sweep-de reference-sweep-bo reference-gp docs docs-generate docs-serve docs-clean doc-checks linkcheck-external vulncheck

BINARY_NAME=pulse
BUILD_DIR=bin
DIST_DIR=dist
GO=go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo devel)
LDFLAGS=-s -w -X github.com/frankbardon/pulse/internal/buildinfo.version=$(VERSION)
BUILD_FLAGS=-trimpath -ldflags="$(LDFLAGS)"

# Pulse is pure Go — no CGO dependency in the build graph. Disabling CGO
# globally makes that a contract: any future import that pulls in a C
# toolchain fails the build instead of silently re-introducing the
# dependency. Override on the command line if a downstream consumer
# really needs CGO (e.g. `make build CGO_ENABLED=1`).
export CGO_ENABLED=0

ifneq (,$(wildcard ./.env))
    include .env
    export
endif

build:
	$(GO) build $(BUILD_FLAGS) -o $(BUILD_DIR)/$(BINARY_NAME) ./cmd/pulse

clean:
	rm -rf $(BUILD_DIR) $(DIST_DIR) coverage.out coverage.raw.out

# dist cross-compiles the six release archives (linux/darwin/windows x
# amd64/arm64) plus checksums.txt into $(DIST_DIR) via
# scripts/release-dist.sh — the same script release.yml calls, so the
# tag-push outcome is reproducible locally: `make dist VERSION=v1.2.3`.
# DIST_FLAGS (empty by default) passes options through: release.yml builds
# one platform per job with `DIST_FLAGS="--target linux/amd64
# --no-checksums"`, then writes checksums.txt once over all six.
# `make dist DIST_FLAGS=--sbom-only` (after a build, same VERSION) adds
# one SPDX JSON SBOM per archive with syft (SYFT, default on PATH), as
# release-build.yml does at its pinned syft version.
DIST_FLAGS ?=
dist:
	LDFLAGS="$(LDFLAGS)" GO="$(GO)" ./scripts/release-dist.sh $(DIST_FLAGS) "$(VERSION)" "$(DIST_DIR)"

# image builds the release container image (Dockerfile) for
# IMAGE_PLATFORMS from the linux archives a `make dist` with the same
# VERSION left in dist/ (the Dockerfile reads dist/, whatever DIST_DIR
# says), so it runs the release binary. Needs docker buildx; it never
# pushes. The default output is a multi-platform OCI layout tarball at
# IMAGE_OCI. IMAGE_FLAGS replaces the output: to run the image locally,
# load one platform, e.g.
#   make image IMAGE_PLATFORMS=linux/arm64 IMAGE_FLAGS="--load -t pulse:dev"
# release-snapshot.yml builds the OCI tarball and smoke-runs each
# platform this way; release.yml pushes with IMAGE_FLAGS="--push ...".
IMAGE_PLATFORMS ?= linux/amd64,linux/arm64
IMAGE_OCI ?= $(BUILD_DIR)/pulse_$(VERSION)_image.oci.tar
IMAGE_FLAGS ?= --output type=oci,dest=$(IMAGE_OCI)
image:
	mkdir -p $(dir $(IMAGE_OCI))
	docker buildx build --platform $(IMAGE_PLATFORMS) --build-arg VERSION=$(VERSION) $(IMAGE_FLAGS) .

# Two test tiers. `make test` is the fast tier: every untagged _test.go
# file. Tests that take >= 1 s live in *_heavy_test.go files that start
# with `//go:build heavy`; `make test-heavy` adds them (it runs both
# tiers). Helpers both tiers use stay in untagged files.
#
# `make test` also enforces the 1 s budget: citest filter prints go test's
# usual log, then fails if any top-level test took >= 1 s (move it to a
# *_heavy_test.go file or make it cheaper) and shows the slowest five.
# -parallel 1 keeps a test's time close to its own cost (fanned out with
# t.Parallel(), a 0.2 s test reads > 1 s); packages still run in parallel,
# and `go test ./...` and CI keep t.Parallel(). -recheck reruns each
# offender alone and clears it if it is then under 1 s (contention, not
# cost). pipefail and the filter's own failure tracking both keep a test
# failure fatal. `make test-heavy` applies no budget and passes
# `-timeout 30m` (go test's 10 min default is below the slowest heavy
# package, internal/regmmm); CI passes the same.
test:
	set -o pipefail; $(GO) test -count=1 -json -parallel 1 $(TESTFLAGS) ./... | $(GO) run ./internal/tools/citest filter -budget 1s -recheck

test-heavy:
	$(GO) test -tags heavy -timeout 30m $(TESTFLAGS) ./...

# smoke builds, vets and tests internal/embeddersmoke: a separate Go
# module (own go.mod, replace => ../..) that embeds Pulse through the
# exported surface only, so an API an embedder needs that slipped under
# internal/ fails here. The root ./... never descends into it (nested
# go.mod). -mod=mod lets a root dependency bump flow through without a
# hand-run `go mod tidy` in the nested module.
smoke:
	cd internal/embeddersmoke && GOFLAGS=-mod=mod $(GO) vet ./... && GOFLAGS=-mod=mod $(GO) test -count=1 ./...

# vulncheck runs govulncheck in default (symbol) mode over the root
# module, once per shipped GOOS family: linux (the unix code paths) and
# windows. A finding is reachable only if the call graph reaches it, so
# each GOOS needs its own pass. ./... never descends into the nested
# internal/embeddersmoke module. GOVULNCHECK_VERSION is the ONE pin: the
# ci.yml `vulncheck` job runs this target, so CI and local agree. Bump it
# deliberately, never to `latest`. Needs network (vuln.go.dev). Stdlib
# findings are judged against the running toolchain: CI's floating
# "1.26" patch, locally whatever `go version` reports.
# The binary is installed for the HOST (into bin/tools/<version>/) and
# only its scan gets GOOS: `GOOS=windows go run` would build a Windows
# executable the host cannot exec.
GOVULNCHECK_VERSION ?= v1.9.0
GOVULNCHECK_BIN=$(CURDIR)/$(BUILD_DIR)/tools/$(GOVULNCHECK_VERSION)

vulncheck:
	GOBIN="$(GOVULNCHECK_BIN)" GOOS= GOARCH= $(GO) install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)
	GOOS=linux "$(GOVULNCHECK_BIN)/govulncheck" ./...
	GOOS=windows "$(GOVULNCHECK_BIN)/govulncheck" ./...

# STATICCHECK_VERSION pins the staticcheck module version; CI resolves
# `latest` once per job and passes it in, so the merged runs share a version.
STATICCHECK_VERSION ?= latest
STATICCHECK=honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION)

# cover is the per-package coverage gate CI's coverage job runs. It
# instruments the floored packages (-coverpkg = `citest cover-pkgs`, the
# .github/coverage-floors.txt dirs as import paths — the same list ci.yml
# and cache-warm.yml use) and attributes their statements to the whole
# test run, so a package counts the tests of every other package
# (encoding is exercised from elsewhere), over BOTH tiers (-tags heavy).
# citest cover-merge dedupes the raw profile (every test binary repeats
# every floored block, ~500 MB) into coverage.out; cover-check then fails
# on any package below its floor in .github/coverage-floors.txt, or absent
# from the profile. `go tool cover -html=coverage.out` browses it.
# A test failure still prints the table, then fails the target.
cover:
	status=0; \
	COVERPKG=$$($(GO) run ./internal/tools/citest cover-pkgs) || exit 1; \
	$(GO) test -count=1 -tags heavy -timeout=30m -coverpkg="$$COVERPKG" -coverprofile=coverage.raw.out $(TESTFLAGS) ./... || status=1; \
	$(GO) run ./internal/tools/citest cover-merge -o coverage.out coverage.raw.out || exit 1; \
	rm -f coverage.raw.out; \
	$(GO) run ./internal/tools/citest cover-check -profile coverage.out || status=1; \
	exit $$status

# gofmt from the selected toolchain (GOTOOLCHAIN), so local `GOTOOLCHAIN=go1.26.1 make lint` matches CI.
GOFMT := $(shell go env GOROOT)/bin/gofmt

fmt:
	$(GOFMT) -w .

# fmt-check fails on any Go file gofmt would rewrite (the nested smoke
# module included). It is part of `make lint`; CI's `lint` job
# gates on it, so local lint == CI lint; `make fmt` fixes what it lists.
fmt-check:
	@out=$$($(GOFMT) -l .); if [ -n "$$out" ]; then echo "gofmt needed (run make fmt):"; echo "$$out"; exit 1; fi

# vet and staticcheck check both test tiers: the fast tier alone (a fast
# file must not lean on a heavy-only helper) and with -tags heavy.
# staticcheck -merge combines the two runs, so a helper only heavy tests
# use is not reported unused (U1000) by the fast-tier run.
vet:
	$(GO) vet ./...
	$(GO) vet -tags heavy ./...

lint: fmt-check vet staticcheck

# staticcheck = staticcheck-fast + staticcheck-heavy + staticcheck-merge
# over a temp dir. CI runs the three as separate jobs (the two tiers in
# parallel, the merge in the `lint` job), so each writes to or reads
# from $(STATICCHECK_OUT). `-f binary` exits 0 whatever it finds; only
# the merge reports. Each step's command is defined once, below.
staticcheck_fast = $(GO) run $(STATICCHECK) -f binary ./... > "$(1)/fast.bin"
staticcheck_heavy = $(GO) run $(STATICCHECK) -f binary -tags heavy ./... > "$(1)/heavy.bin"
staticcheck_merge = $(GO) run $(STATICCHECK) -merge "$(1)/fast.bin" "$(1)/heavy.bin"
staticcheck_out_check = @test -n "$(STATICCHECK_OUT)" || { echo "STATICCHECK_OUT must name a directory"; exit 1; }

staticcheck:
	@set -e; tmp=$$(mktemp -d); trap 'rm -rf "$$tmp"' EXIT; \
		$(call staticcheck_fast,$$tmp); \
		$(call staticcheck_heavy,$$tmp); \
		$(call staticcheck_merge,$$tmp)

staticcheck-fast:
	$(staticcheck_out_check)
	$(call staticcheck_fast,$(STATICCHECK_OUT))

staticcheck-heavy:
	$(staticcheck_out_check)
	$(call staticcheck_heavy,$(STATICCHECK_OUT))

staticcheck-merge:
	$(staticcheck_out_check)
	$(call staticcheck_merge,$(STATICCHECK_OUT))

# bench runs the in-tree benchmark suite. Manual target — not wired into
# `make test`. Covers the service-layer crosstab + scan benches, the
# matrix scale benches at their default tier (1M rows x p50 —
# matrix_scale_bench_test.go; the cohort is generated once into
# $PULSE_BENCH_DIR, default <tmp>/pulse-bench), the linalg CoMoment
# benches (p 8 / 50 / 256), the encoding-layer codec benches, the
# black-box facade benches in ./internal/integration (compose banner,
# adapted aggregators), and the root-package point-lookup
# sidecar-presence benchmark (BenchmarkProcess_SidecarIndexPresence —
# compares Process with/without a sidecar index present; see
# no_sidecar_touch_bench_test.go); new bench packages should be added
# here. Reference numbers for the crosstab-perf epic come from
# BenchmarkBufferedProcessWideCohort in ./internal/service. Pipe output through
# `benchstat` against a saved baseline to catch wall-clock regressions
# — this target intentionally does not assert a threshold itself (see
# no_sidecar_touch_perf_test.go's `-tags=perf` opt-in gate for the one
# in-repo wall-clock assertion, kept out of CI on purpose).
bench:
	$(GO) test -bench=. -benchmem -run='^$$' -count=1 . ./internal/integration/ ./internal/service/... ./encoding/... ./internal/processing/... ./linalg/...

# bench-scale adds the opt-in matrix scale tiers — 1M x p256, 10M x p50
# and 10M x p256 — to the default 1M x p50 one (-matrix-scale). Manual
# and never in CI: the cohorts are stream-generated once into
# $PULSE_BENCH_DIR (default <tmp>/pulse-bench) and need ~55 GB there with
# their 8-shard archives; the pairwise 10M x p256 cases run for tens of
# minutes. Baseline: docs/internals/BENCHMARKS_BASELINE.md.
bench-scale:
	$(GO) test -bench=MatrixScale -benchmem -benchtime=1x -run='^$$' -count=1 -timeout=0 ./internal/service/ -args -matrix-scale

# sites prints the change-site checklist for an operator, a
# Request/Response slot, a fixture cohort, a field type, an error code,
# an MCP tool or an I/O format / hook: every file + declaration to edit, the gate
# tests to rerun and the goldens to regenerate, derived from code
# (registries, AST, classified identifier occurrences, go/types for
# slots). Development tool only (internal/tools/sites). Examples:
#   make sites ARGS="op MAT_PCA"
#   make sites ARGS="new-op overlay"
#   make sites ARGS="slot request matrices"
#   make sites ARGS="slot options ComposeOptions.CollectErrors"
#   make sites ARGS="fixture survey"
#   make sites ARGS="field-type decimal128"
#   make sites ARGS="error-code PULSE_SLOT_FAILED"
#   make sites ARGS="mcp-tool inspect"
#   make sites ARGS="io csv"
#   make sites ARGS="--json categories"
# Recipe: docs/src/internals/finding-change-sites.md.
sites:
	$(GO) run ./internal/tools/sites $(ARGS)

# tzdata refreshes Pulse's embedded tz database from the active Go
# toolchain's $GOROOT/lib/time/zoneinfo.zip and prints the IANA release
# (the DATA= line of the toolchain's lib/time/update.bash) and the new
# SHA-256. Record both in internal/temporal/tzdata.go (TZDataVersion,
# tzdataSHA256) — TestTZDataVersion_MatchesEmbeddedZip fails until you
# do. Recipe: docs/src/internals/refreshing-tzdata.md.
tzdata:
	cp "$$($(GO) env GOROOT)/lib/time/zoneinfo.zip" internal/temporal/zoneinfo.zip
	@echo "TZDataVersion = $$(sed -n 's/^DATA=//p' "$$($(GO) env GOROOT)/lib/time/update.bash")"
	@echo "tzdataSHA256  = $$(shasum -a 256 internal/temporal/zoneinfo.zip | cut -d' ' -f1)"

# reference regenerates the R oracle goldens for the shared statistical
# primitives (Student t, chi-square, noncentral chi-square, F, normal,
# Kolmogorov, studentized range) and the multivariate matrix and test outputs (mv_*.json, written
# by scripts/reference/gen_multivariate.R and the gen_multivariate_tests.R,
# gen_rotation.R and gen_factor.R it sources) into $(REFERENCE_DIR), writes
# the fixture CSVs under $(REFERENCE_DIR)/fixtures and their .pulse
# twins (internal/tools/refcohorts), then appends the `// golden-hash:`
# footer TestGoldensNotHandEdited checks. Needs Rscript + jsonlite and
# the pinned psych / car / ppcor / perturb / corpcor / Matrix / Hotelling /
# GPArotation / sandwich / lmtest / biotools / pROC (the full list with versions,
# install lines and the Homebrew Fortran workaround:
# docs/src/internals/regenerating-goldens.md, The R toolchain). Manual target: CI
# never runs R, the goldens are committed. Consumed by
# internal/processing/reference_oracle_test.go,
# internal/statdist/reference_oracle_test.go and the matrix-operator
# tests; internal/tools/refcohorts tests pin the fixtures.
REFERENCE_DIR=internal/processing/testdata/reference
reference:
	Rscript scripts/reference/gen_reference.R $(REFERENCE_DIR)
	go run ./internal/tools/refcohorts -dir $(REFERENCE_DIR)/fixtures
	@for f in $(REFERENCE_DIR)/*.json; do \
		h=$$(shasum -a 256 "$$f" | cut -d' ' -f1); \
		printf '\n// golden-hash: %s\n' "$$h" >> "$$f"; \
	done

# reference-optimize regenerates the optimize package's R oracles
# (optimize/testdata/least_squares.json vs minpack.lm::nlsLM,
# minimize.json vs nloptr NLOPT_LD_SLSQP) with
# optimize/testdata/gen_optimize.R, then appends the `// golden-hash:`
# footer TestOptimize_OracleGoldensHashed checks. Needs Rscript +
# jsonlite, minpack.lm 1.2-4 (install with the Homebrew Fortran
# workaround in docs/src/internals/regenerating-goldens.md) and nloptr
# 2.2.1. Manual target: CI never runs R.
OPTIMIZE_REFERENCE_DIR=optimize/testdata
reference-optimize:
	Rscript $(OPTIMIZE_REFERENCE_DIR)/gen_optimize.R $(OPTIMIZE_REFERENCE_DIR)
	@for f in $(OPTIMIZE_REFERENCE_DIR)/*.json; do \
		h=$$(shasum -a 256 "$$f" | cut -d' ' -f1); \
		printf '\n// golden-hash: %s\n' "$$h" >> "$$f"; \
	done

# reference-stan regenerates REG_MMM_BAYES's Stan oracle
# (internal/regmmm/testdata/mmm_bayes_stan.json: posterior means per
# adstock kernel x saturation curve cell and per lift-test case,
# sampled by CmdStan from
# scripts/reference/mmm_bayes.stan)
# with scripts/reference/gen_mmm_bayes_stan.R, then appends the
# `// golden-hash:` footer TestMMMBayes_PosteriorMatchesStan checks.
# Needs R 4.6.1 + cmdstanr 0.9.0 + CmdStan 2.40.0 + posterior 1.7.1
# (install lines: docs/src/internals/regenerating-goldens.md, The Stan
# toolchain). Manual target: CI never runs R or Stan; about 15 minutes.
STAN_REFERENCE_DIR=internal/regmmm/testdata
reference-stan:
	Rscript scripts/reference/gen_mmm_bayes_stan.R $(STAN_REFERENCE_DIR)
	@f=$(STAN_REFERENCE_DIR)/mmm_bayes_stan.json; \
		h=$$(shasum -a 256 "$$f" | cut -d' ' -f1); \
		printf '\n// golden-hash: %s\n' "$$h" >> "$$f"

# reference-stan-geo regenerates REG_MMM_BAYES's geo-hierarchical Stan
# oracle (internal/regmmm/testdata/mmm_bayes_geo_stan.json: posterior
# means on a three-geo x two-channel panel, curves shared and per geo,
# sampled by CmdStan from scripts/reference/mmm_bayes_geo.stan) with
# scripts/reference/gen_mmm_bayes_geo_stan.R, then appends the
# `// golden-hash:` footer TestMMMBayes_GeoPosteriorMatchesStan checks.
# Same toolchain as reference-stan; separate so neither golden moves
# when the other is regenerated. Manual target: CI never runs R or Stan;
# about thirty minutes.
reference-stan-geo:
	Rscript scripts/reference/gen_mmm_bayes_geo_stan.R $(STAN_REFERENCE_DIR)
	@f=$(STAN_REFERENCE_DIR)/mmm_bayes_geo_stan.json; \
		h=$$(shasum -a 256 "$$f" | cut -d' ' -f1); \
		printf '\n// golden-hash: %s\n' "$$h" >> "$$f"

# reference-mmm-hill-adstock regenerates REG_MMM_HILL's in-model adstock
# oracle (internal/regmmm/testdata/mmm_hill_adstock.json: one case per
# kernel — geometric, delayed, weibull_cdf, weibull_pdf — vs
# minpack.lm::nlsLM on the same objective, start and bounds) with
# scripts/reference/gen_mmm_hill_adstock.R, then appends the
# `// golden-hash:` footer TestReferenceOracle_MMMHillAdstock checks.
# Standalone (not sourced by gen_reference.R), so it moves no other
# golden. Needs R 4.6.1 + minpack.lm 1.2-4 + jsonlite 2.0.0. Manual
# target: CI never runs R; under a second.
reference-mmm-hill-adstock:
	Rscript scripts/reference/gen_mmm_hill_adstock.R $(STAN_REFERENCE_DIR)
	@f=$(STAN_REFERENCE_DIR)/mmm_hill_adstock.json; \
		h=$$(shasum -a 256 "$$f" | cut -d' ' -f1); \
		printf '\n// golden-hash: %s\n' "$$h" >> "$$f"

# reference-statsmodels regenerates the statsmodels oracles under
# testdata/statsmodels/ (U65: GLM residual kinds, ...) with the PEP 723
# scripts in scripts/reference/statsmodels/, run by `uv run` against
# their pinned dependencies (numpy 2.3.3, pandas 2.3.3, scipy 1.16.2,
# statsmodels 0.14.5 on Python 3.12). Each script writes its own
# `// golden-hash:` footer. Manual target: CI never runs Python.
UV ?= uv
reference-statsmodels:
	$(UV) run --no-project scripts/reference/statsmodels/gen_glm_residuals.py testdata/statsmodels/glm_residuals.json
	$(UV) run --no-project scripts/reference/statsmodels/gen_ols_influence.py testdata/statsmodels/ols_influence.json

# reference-sweep-de regenerates the compose sweep's mode de oracle
# (internal/sweep/testdata/de_oracle.json: scipy differential_evolution
# rand1bin, constant F, CR, Latin-hypercube init, deferred updating, no
# polish, on 2-D Rosenbrock over 20 seeds) with the PEP 723 script
# scripts/reference/scipy/gen_sweep_de.py, run by `uv run` against its
# pinned numpy 2.3.3 / scipy 1.16.2 on Python 3.12. The script writes its
# own `// golden-hash:` footer; TestDE_MatchesScipyOracle (heavy) checks
# it. Manual target: CI never runs Python; a few seconds.
reference-sweep-de:
	$(UV) run --no-project scripts/reference/scipy/gen_sweep_de.py internal/sweep/testdata/de_oracle.json

# reference-sweep-bo regenerates the compose sweep's mode bo oracle
# (internal/sweep/testdata/bo_oracle.json: scikit-optimize gp_minimize,
# a Latin-hypercube initial design, EI with xi 0 over 1000 candidates
# and 5 polishes, one point a round, on Branin over 20 seeds) with the
# PEP 723 script scripts/reference/scipy/gen_sweep_bo.py, run by `uv run`
# against its pinned numpy 2.3.3 / scipy 1.16.2 / scikit-learn 1.7.2 /
# scikit-optimize 0.10.2 on Python 3.12. The script writes its own
# `// golden-hash:` footer; TestBO_MatchesSkoptOracle (heavy) checks it.
# Manual target: CI never runs Python; under a minute.
reference-sweep-bo:
	$(UV) run --no-project scripts/reference/scipy/gen_sweep_bo.py internal/sweep/testdata/bo_oracle.json

# reference-gp regenerates the Gaussian-process surrogate's oracle
# (internal/gp/testdata/gp_oracle.json: scikit-learn
# GaussianProcessRegressor, normalize_y, alpha 1e-10, ConstantKernel *
# Matern(nu=2.5, ARD) + WhiteKernel — the LML, its gradient and the
# posterior at fixed hyperparameters, and sklearn's own ML-II fit) with
# the PEP 723 script scripts/reference/scipy/gen_gp.py under `uv run`
# (pinned numpy 2.3.3 / scipy 1.16.2 / scikit-learn 1.7.2, Python 3.12).
# The script writes its own `// golden-hash:` footer;
# TestGP_MatchesSklearnAtFixedHyper / TestGP_FitMatchesSklearn check it.
# Manual target: CI never runs Python; a few seconds.
reference-gp:
	$(UV) run --no-project scripts/reference/scipy/gen_gp.py internal/gp/testdata/gp_oracle.json

# reference-mcmc regenerates the mcmc package's ArviZ oracles
# (mcmc/testdata/diagnostics.json: RHat / ESSBulk / ESSTail vs
# arviz_stats rhat(method="rank") / ess(method="bulk" | "tail")) with
# mcmc/testdata/gen_diagnostics.py, then appends the `// golden-hash:`
# footer TestMCMC_OracleGoldensHashed checks. Needs a Python with the
# pinned arviz-stats 1.3.3, numpy 2.5.4 and scipy 1.18.1 (set PYTHON to a
# venv's interpreter; the script's header has the install line). Manual
# target: CI never runs Python.
PYTHON ?= python3
MCMC_REFERENCE_DIR=mcmc/testdata
reference-mcmc:
	$(PYTHON) -I $(MCMC_REFERENCE_DIR)/gen_diagnostics.py $(MCMC_REFERENCE_DIR)
	@for f in $(MCMC_REFERENCE_DIR)/*.json; do \
		h=$$(shasum -a 256 "$$f" | cut -d' ' -f1); \
		printf '\n// golden-hash: %s\n' "$$h" >> "$$f"; \
	done

# docs regenerates the committed Analysis Guide (docs/src/guide/**, the
# instance-wide reference rendered from the guidance registries), splices
# its SUMMARY.md entries into docs/src/SUMMARY.md between the
# docgen:summary lines, then builds the book. The export runs with the
# table/template directory env vars cleared so a developer's .env cannot
# perturb the committed tree; TestDocsGeneratedCurrent fails CI when the
# tree is stale. It then regenerates the CLI command and flag reference
# (docs/src/cli/reference.md, rendered from the command tree; internal/cli's
# TestCLIReferenceCurrent with -update-cli-reference) and the documentation
# coverage matrix
# (docs/src/contract/coverage.md, internal/doccoverage; internal/cli's
# TestDocsCoverageCurrent with -update-coverage, since only internal/cli may
# walk the CLI tree) after the guide, so
# the matrix sees the fresh guide; TestDocsCoverageCurrent fails when it is
# stale. Recipe: docs/src/internals/regenerating-goldens.md.
DOCS_GUIDE_ENV=env -u PULSE_LABEL_TABLES_DIR -u PULSE_RANGE_TABLES_DIR -u PULSE_LOOKUP_TABLES_DIR -u PULSE_POPULATIONS_DIR -u PULSE_TEMPLATES_DIR -u PULSE_FEATURE_PROFILE

docs: docs-generate
	mdbook build docs

docs-generate:
	$(DOCS_GUIDE_ENV) $(GO) run ./cmd/pulse docs export --out docs/src/guide
	$(GO) run ./internal/tools/docsummary -book docs/src/SUMMARY.md -fragment docs/src/guide/SUMMARY.md -prefix guide/
	$(DOCS_GUIDE_ENV) $(GO) test ./internal/cli -run '^TestCLIReferenceCurrent$$' -count=1 -args -update-cli-reference
	$(DOCS_GUIDE_ENV) $(GO) test ./internal/cli -run '^TestDocsCoverageCurrent$$' -count=1 -args -update-coverage

docs-serve:
	mdbook serve docs --open

docs-clean:
	rm -rf docs/book

# doc-checks runs the fast-tier documentation checks on their own (they
# also run in `make test`); CI's `docs` job runs it after the mdBook
# build. The heavy ones (TestDocsSnippetsCompile, the served-text sweep)
# stay in `make test-heavy`. A new fast doc check is added to DOC_CHECKS.
# docs/src/contributing/doc-checks.md lists what each one holds. Before
# running, `go test -list` must find every DOC_CHECKS name in
# DOC_CHECK_PKGS, so a renamed or moved check fails here instead of
# silently matching nothing.
DOC_CHECKS=TestDocsBaselinesEmpty|TestDocsGeneratedCurrent|TestDocsLinksResolve|TestDocsSnippetsRun|TestCliHelpMatchesFlagsDoc|TestCLIReferenceCurrent|TestNoRemovedNamesInDocs|TestDocsCoverageCurrent|TestDocsCoverageNoGaps|TestFacadeExamplesPresent|TestSkillExampleTagPointersResolve|TestInstallDocAssetNamesMatchRelease|TestDocsExampleTagTableMatchesCanonicalTags
DOC_CHECK_PKGS=. ./cmd/pulse ./internal/integration ./internal/cli ./internal/descriptor

doc-checks:
	@listed=$$($(GO) test -list '^($(DOC_CHECKS))$$' $(DOC_CHECK_PKGS)) || { echo "$$listed"; exit 1; }; \
	missing=; for n in $$(echo '$(DOC_CHECKS)' | tr '|' ' '); do \
		echo "$$listed" | grep -qx "$$n" || missing="$$missing $$n"; \
	done; \
	if [ -n "$$missing" ]; then \
		echo "doc-checks: DOC_CHECKS names no fast-tier test in DOC_CHECK_PKGS:$$missing (renamed, moved or heavy? fix the Makefile)"; exit 1; \
	fi
	$(DOCS_GUIDE_ENV) $(GO) test -count=1 -run '^($(DOC_CHECKS))$$' $(DOC_CHECK_PKGS)
	$(GO) test -count=1 ./internal/doccheck

# linkcheck-external HEAD-checks every http(s) link in docs/src/** and the
# repo-root *.md files (GET when a server refuses HEAD) and lists each
# broken URL with where it appears. It needs the network, so it is manual
# only and never runs in CI; internal links are TestDocsLinksResolve's job.
linkcheck-external:
	$(GO) run ./internal/tools/linkcheck

.DEFAULT_GOAL := build
