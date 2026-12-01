# 01 — Release pipeline & versioning

**Decided:**
- No CHANGELOG file; GitHub Releases are the record.
- No upgrade guide file in the repository root. The v1.0.0 release notes carry the upgrade guide, assembled from [03](03-embedder-migration.md) (U33, TODO-665; see "Release notes assembly" below).
- A release builds binaries for common platforms when a new version tag is pushed, and only after CI is green for that commit.
- The version reported by binaries must be the real tag.
- (U01 interview, 2026-10-01) Plain `go build` matrix + `gh`, not GoReleaser. Finalize owns the GitHub Release and its notes; the workflow only uploads assets, creating a Release with generated notes only when none exists. No release-note labels. The first tag is `v1.0.0-alpha.0`. Strategy: [roadmap README](../README.md#branching--release-strategy).

## Problems today

| Problem | Evidence |
|---|---|
| Binaries never carry a real version | `cmd/pulse/main.go` declares `var version = "dev"`; the Makefile's `LDFLAGS=-s -w` never sets it |
| The MCP server always claims to be 1.0.0 | `mcpserve/mcpserve.go`: `const defaultVersion = "1.0.0"`, used whenever `Options.Version` is empty. Every pre-1.0 build has been advertising 1.0.0 to MCP clients |
| No release automation | `.github/workflows/` contains only `ci.yml` and `docs.yml` |

## Version: one source of truth

1. **New leaf package `internal/buildinfo`**, exposed through the facade as `pulse.Version()`:
   - a `var version = ""` that release builds set via `-ldflags "-X …/internal/buildinfo.version=v1.2.3"`;
   - when unset (e.g. a `go install github.com/frankbardon/pulse/cmd/pulse@v1.2.3` build), it falls back to `runtime/debug.ReadBuildInfo()`, which reports the module version for `go install` builds;
   - for a plain local `go build`, it falls back to `"devel"` plus the VCS revision from build info.
2. **Every place that reports a version reads it:**
   - `pulse --version` and `pulse version`;
   - the `mcpserve` default and the `gosdk.Config.Version` default (replacing the hard-coded `"1.0.0"`);
   - the manifest, as a new additive `pulse_version` field (`format_version` stays `"1.1"`; that field versions the *envelope shape*, not the binary).
3. `make build` passes the version from `git describe --tags --always --dirty`, so local builds are identifiable too.
4. **Gate.** A test asserts there is no hard-coded semantic-version literal in `mcpserve`, `mcp/gosdk` or `cmd/pulse`, which prevents the `"1.0.0"` regression from coming back.

## Release workflow

**Trigger:** a pushed tag matching `v*.*.*`.

**CI-must-pass guarantee:**
- The release workflow's first job runs the same `make lint` + `make test` matrix as `ci.yml`, by calling it as a reusable workflow (`workflow_call`). The build job `needs:` it.
- A tag on a commit whose checks fail therefore produces no release.
- Optionally, a repository ruleset can also restrict who may push `v*` tags.

**Build** with a plain `go build` matrix (GoReleaser was considered and rejected):

| OS | Arch |
|---|---|
| linux | amd64, arm64 |
| darwin | amd64, arm64 |
| windows | amd64, arm64 |

- `CGO_ENABLED=0`, as the Makefile already enforces, so cross-compiling is trivial.
- Each archive contains the `pulse` binary plus `LICENSE`, `THIRD_PARTY_NOTICES.md` and `README.md`.
- A `checksums.txt` file (SHA-256) is attached.
- SBOMs and provenance (decided in v1-backlog E3-S4, TODO #681; was an optional follow-up): one SPDX JSON SBOM per archive (`<archive>.spdx.json`, syft at a pinned version, `release-dist.sh --sbom-only`), and GitHub artifact attestations (keyless, OIDC + Sigstore) instead of cosign: build provenance over the archives and `checksums.txt`, plus one SBOM attestation per archive. A separate `attest` job holds the only OIDC scopes; a failed attestation blocks the publish. `release-snapshot.yml` dry-runs the same build path (`release-build.yml`) on a branch without publishing. First live at `v1.0.0-rc.1`.
- Container image (decided in v1-backlog E3-S5, TODO #683): `ghcr.io/frankbardon/pulse`, linux/amd64 + linux/arm64, the release's linux binary repackaged onto a digest-pinned distroless static base (`Dockerfile`, `make image`), pushed by a separate `image` job after the release with `:latest` only for a non-pre-release tag, and attested. Owner step before rc.1: set the GHCR package public.

**Publish:**
- Upload to the GitHub Release that `flow-finalize` created (`gh release upload --clobber`). If none exists, create one with GitHub's generated notes.
- A tag with a pre-release suffix (`v1.0.0-rc.1`) is marked as a pre-release.

**Docs:** `docs.yml` keeps publishing the mdBook site from `main`. Versioned docs are out of scope.

## Deliverables

- [ ] `internal/buildinfo` + `pulse.Version()`; ldflags injection; `ReadBuildInfo` fallback
- [ ] `pulse version` / `--version`; `mcpserve` and `gosdk` default to the real version; manifest `pulse_version`
- [ ] Gate against hard-coded version literals
- [ ] `ci.yml` made callable (`workflow_call`); `release.yml` on `v*` tags, needing the CI job
- [ ] Six-platform binary matrix, archives, checksums, GitHub Release with generated notes

## Release notes assembly

Decided in U33 (pre-v1 E9-S2, TODO-665). There is still no CHANGELOG, and `release.yml` falls back to `--generate-notes` only when no Release exists, which never shows a behaviour break. So a release's notes are written by hand, before the tag, from the migration guide.

**Where the notes live.** The v1.0.0 draft is [05-release-notes.md](05-release-notes.md), the file the release step reads. It holds the GitHub release body (its leading HTML comment does not render), and it carries the upgrade guide. Because it sits under `docs/roadmap/`, `scripts/release-ci-reuse.sh` allowlists it, so editing it after the dispatched CI run does not force CI to rerun on the tag.

**Assembly steps** (before cutting `v1.0.0-rc.N` or `v1.0.0`):

1. Bring [03](03-embedder-migration.md) up to date. Every change since the last tag has a row in its effort's "Changes from …" section, and a contract change with no row gets one now.
2. In the notes, every 03 section has a row in the "Every migration section" index, with its row count. Every row of the newest section(s) since the previous notes becomes one bullet in "Changes in the final pre-release cycle", naming its `TODO-<n>`. Write roadmap ids as `TODO-<n>`, never `#<n>`: GitHub links a `#<n>` in a release body to an issue.
3. Update "Before you upgrade" and the upgrade-guide subsections for any new must-act item. Carry the standing items: the MCP default `standard` return preset (U18), the pre-1970 `datetime` index rebuild (U03), the retired error codes, and the supported Go version.
4. Check representation mechanically: compare the `## ` headings and table-row counts of 03 with the index table, and the `TODO-<n>` ids of the newest section with the bullets. A short script over the two files is enough; no CI test reads them, because that would take them off the reuse allowlist.
5. Publish with `gh release create <tag> --target <sha> --notes-file docs/roadmap/v1.0.0-api-and-release/05-release-notes.md`, adding `--prerelease --latest=false` for an `-rc.N`. Then let the tag's `release.yml` upload the assets. A later edit is `gh release edit <tag> --notes-file …`.
