# Installation

**Audience:** new users who want a working `pulse` binary on their PATH.

Pulse is one static binary: no installer, no daemon, no config file. The
library needs only `go get github.com/frankbardon/pulse`; embedders start
at the [Embedder Walkthrough](../library/embedder-walkthrough.md).

> **LLM agents using MCP:** the `session-bootstrap` skill (via
> `pulse_skills_get`) covers the session, not the install.

## Download a release

Each [GitHub Release](https://github.com/frankbardon/pulse/releases)
carries one archive per platform, an SPDX JSON software bill of
materials (SBOM) beside each archive, and `checksums.txt` (SHA-256 of
every archive). `<version>` is the tag, `v` included (`v1.0.0`):

| Platform | Archive | SBOM |
|---|---|---|
| Linux x86-64 | `pulse_<version>_linux_amd64.tar.gz` | `pulse_<version>_linux_amd64.tar.gz.spdx.json` |
| Linux ARM64 | `pulse_<version>_linux_arm64.tar.gz` | `pulse_<version>_linux_arm64.tar.gz.spdx.json` |
| macOS Intel | `pulse_<version>_darwin_amd64.tar.gz` | `pulse_<version>_darwin_amd64.tar.gz.spdx.json` |
| macOS Apple silicon | `pulse_<version>_darwin_arm64.tar.gz` | `pulse_<version>_darwin_arm64.tar.gz.spdx.json` |
| Windows x86-64 | `pulse_<version>_windows_amd64.zip` | `pulse_<version>_windows_amd64.zip.spdx.json` |
| Windows ARM64 | `pulse_<version>_windows_arm64.zip` | `pulse_<version>_windows_arm64.zip.spdx.json` |

An archive holds the binary (`pulse`, or `pulse.exe` on Windows) at its
root, with `LICENSE`, `THIRD_PARTY_NOTICES.md`, `README.md` and shell
completion scripts under `completions/` (bash, zsh, fish). On Linux or
macOS:

```bash
VERSION=v1.0.0 OS=linux ARCH=amd64
BASE=https://github.com/frankbardon/pulse/releases/download/$VERSION
curl -fLO "$BASE/pulse_${VERSION}_${OS}_${ARCH}.tar.gz"
curl -fLO "$BASE/checksums.txt"
grep "_${OS}_${ARCH}.tar.gz" checksums.txt | shasum -a 256 -c -
tar -xzf "pulse_${VERSION}_${OS}_${ARCH}.tar.gz" pulse
sudo mv pulse /usr/local/bin/
```

Pre-release tags (`v1.0.0-alpha.N`) are marked pre-release on GitHub and
carry the same assets.

### Verify a download's provenance

The checksum proves the file arrived intact; an attestation proves where
it came from. The release workflow signs a GitHub build-provenance
attestation over every archive and `checksums.txt`, and an SBOM
attestation binding each archive to its `.spdx.json`. With the GitHub
CLI (`gh` 2.49 or later):

```bash
gh attestation verify "pulse_${VERSION}_${OS}_${ARCH}.tar.gz" --repo frankbardon/pulse
gh attestation verify checksums.txt --repo frankbardon/pulse
gh attestation verify "pulse_${VERSION}_${OS}_${ARCH}.tar.gz" --repo frankbardon/pulse \
  --predicate-type https://spdx.dev/Document/v2.3
```

The first two check build provenance: the file was built by this
repository's `release.yml` from the tagged commit. The third checks the
archive's SBOM attestation. A file that was altered, or built anywhere
else, fails. The SBOM lists the Go modules compiled into the binary,
read from its embedded build info; feed it to a vulnerability scanner
or a license audit. SBOMs and attestations start with `v1.0.0-rc.1`;
earlier tags carry archives and checksums only.

## Run the container image

Releases from `v1.0.0-rc.1` on also publish a multi-arch image
(linux/amd64, linux/arm64) holding the same binary:

```bash
docker run --rm ghcr.io/frankbardon/pulse:v1.0.0 --version
```

`:latest` follows the newest release that is not a pre-release. The
image runs as a non-root user with `PULSE_DATA_DIR=/data`; volumes, MCP
under `docker run -i` and image verification are on
[Deployment](../ops/deployment.md#mode-4-container-image).

## Install with `go install`

With a Go toolchain at the version `go.mod` names (1.26.1 today):

```bash
go install github.com/frankbardon/pulse/cmd/pulse@latest
```

The binary lands in `$(go env GOBIN)` (default `~/go/bin`); put it on
your `PATH`. Replace `@latest` with a tag (`@v1.0.0`) to pin a release.

## Build from source

```bash
git clone https://github.com/frankbardon/pulse.git
cd pulse
make build      # binary at ./bin/pulse
```

[Development Setup](../contributing/setup.md) covers the other targets.

## Set the data directory

`PULSE_DATA_DIR` is the one required environment variable: `pulse mcp`
refuses to start without it (or `--data-dir`) and serves the cohorts under it. The other
CLI commands resolve paths against the working directory, not
`PULSE_DATA_DIR`. The next pages run inside the data directory, so the
cohort you build on the command line is the one `pulse mcp` serves later:

```bash
export PULSE_DATA_DIR="$HOME/pulse-data"
mkdir -p "$PULSE_DATA_DIR" && cd "$PULSE_DATA_DIR"
```

Every other `PULSE_*` variable is optional; the table is in
[pulse.New & Options](../library/options.md#environment-variables).

## Verify

```bash
pulse --version
pulse version --json
```

`pulse --version` prints one line: the release tag for a release
binary (first line below). A source build adds the commits since that
tag and the commit hash, plus `-dirty` with uncommitted changes (second
line):

```text
pulse version vX.Y.Z
pulse version vX.Y.Z-alpha.N-12-gc11271a6b
```

`pulse version --json` prints the build in the standard envelope
(`"format_version": "1.1"`). Shell completion:
[`pulse completion`](../cli/completion.md).

## Next

[Your First Cohort](first-cohort.md): a CSV to a `.pulse` file in four
commands.
