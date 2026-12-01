# Deployment

**Audience:** operators running Pulse as a CLI, as an MCP process under
an AI client, or as a library inside a larger binary.

Pulse is one Go binary with no installer, config file or daemon. Every
deployment is some shape of "put the binary somewhere, set
`PULSE_DATA_DIR`, run it" ([Installation](../getting-started/installation.md)),
or a container image that already carries both ([Mode 4](#mode-4-container-image)).

> **LLM agents using MCP:** the `session-bootstrap` skill (via
> `pulse_skills_get`) covers the session. This page covers the operator
> side.

## Mode 1: Standalone CLI

```bash
go install github.com/frankbardon/pulse/cmd/pulse@latest
export PULSE_DATA_DIR=/var/data/pulse
pulse --version
```

The CLI tree is mapped in the [CLI Tour](../getting-started/cli-tour.md).

## Mode 2: MCP stdio server

`pulse mcp` serves MCP over stdio: the AI client launches it, speaks
JSON-RPC over its standard streams and stops it when the session ends.
Client configuration (Claude Desktop, Claude Code, other stdio hosts) is
on [MCP Integration](../mcp/index.md#wiring-into-a-host); every flag is
on [`pulse mcp`](../cli/mcp.md). The ones an operator sets most:

| Flag | Purpose |
|---|---|
| `--data-dir` | The cohort base directory (default `PULSE_DATA_DIR`) |
| `--feature-profile` | Mount only the operators, tools and capabilities a [feature profile](../library/feature-profiles.md) lists |
| `--limit name=value`, `--memory-limit` | Resource ceilings ([Tuning Limits](../library/tuning-limits.md)) |
| `--return` | Response preset for a tool call without its own `return` block |
| `--metrics-addr` | Prometheus `/metrics` endpoint ([Observability](../library/observability.md)) |
| `--bind-on-open=false` | Turn off schema binding after `pulse_inspect` / `pulse_import` |

## Mode 3: Embedded Go library

```go
import "github.com/frankbardon/pulse"

p, err := pulse.New(pulse.Options{
    DataDir: "/var/data/pulse",
})
```

`pulse.Options` always overrides the environment: set `DataDir` or a
custom `afero.Fs` and `PULSE_DATA_DIR` is not read. Start at the
[Embedder Walkthrough](../library/embedder-walkthrough.md); serving MCP
from your own binary is [Serving MCP](../library/mcp-serving.md).

## Mode 4: Container image

Each release from `v1.0.0-rc.1` on publishes a multi-arch image
(linux/amd64, linux/arm64) to GHCR:

```bash
docker pull ghcr.io/frankbardon/pulse:v1.0.0
```

`:<tag>` names one release; `:latest` follows the newest tag without
`-`, so a pre-release never moves it. The image carries the same binary
as the release archive `pulse_<version>_linux_<arch>.tar.gz`, on a
digest-pinned `gcr.io/distroless/static` base (no shell; CA
certificates and the zone database included). It runs as the non-root
user `65532`, its entrypoint is `pulse`, and `PULSE_DATA_DIR=/data` is a
volume and the working directory. Every argument after the image name
is a `pulse` command:

```bash
docker volume create pulse-data
docker run --rm -v pulse-data:/data -v "$PWD":/in:ro \
  ghcr.io/frankbardon/pulse:v1.0.0 import csv -i /in/sales.csv -o sales.pulse
docker run --rm -v pulse-data:/data ghcr.io/frankbardon/pulse:v1.0.0 cohort inspect sales.pulse
```

**MCP.** `pulse mcp` speaks over stdio, so the host launches the
container with `-i` (keep stdin open) and no `-t` (a TTY corrupts the
JSON-RPC stream):

```json
{
  "mcpServers": {
    "pulse": {
      "command": "docker",
      "args": ["run", "-i", "--rm", "-v", "pulse-data:/data",
               "ghcr.io/frankbardon/pulse:v1.0.0", "mcp"]
    }
  }
}
```

**The data volume.** A named volume starts as the image's `/data`,
which the image's user owns, so imports and materialized outputs can be
written. A bind mount keeps the host directory's ownership: make it
writable by uid `65532`, or run as your own user
(`--user "$(id -u):$(id -g)"`). Add `--read-only` to the container
when the volume is the only place Pulse should write. `pulse_import`
reads source files only inside its jail, the working directory (`/data`
here), so mount sources under the volume rather than beside it when
agents import over MCP.

**Verify the image** before you deploy it. The release workflow attests
the pushed digest:

```bash
gh attestation verify oci://ghcr.io/frankbardon/pulse:v1.0.0 --repo frankbardon/pulse
```

Pin the digest it verified (`ghcr.io/frankbardon/pulse@sha256:…`)
rather than the tag where the deployment allows. `make image` builds the
same image locally from `make dist` output, without pushing ([Release
snapshot](../contributing/local-ci.md#release-snapshot)).

## Production hardening

- **Filesystem.** `pulse mcp` reads every cohort under the data
  directory and writes there too: managed imports (`imports/`) and the
  outputs of `pulse_materialize`, `pulse_rake` and `pulse_dedup`. Run it
  as a user that can touch only what it should serve, and hide the
  writing tools with a feature profile where agents must not write.
  `pulse_import` reads absolute source paths only inside its jail
  (the server's working directory by default).
- **Stdio plumbing.** Stdout is pure JSON-RPC. Pulse writes one startup
  line (`pulse mcp: serving over stdio ...`) to stderr; `--log-level`
  records also go to stderr and never carry request, response or row
  data.
- **Metrics port.** `--metrics-addr host:port` is the only way
  `pulse mcp` opens a port. `/metrics` is unauthenticated, so bind
  loopback or a private interface.
- **Resource limits.** Streaming requests stay memory-bounded; buffered
  shapes (windows, medians and percentiles, rank statistics) hold rows in
  memory. `pulse api predict` reports streamability and the memory
  estimate before a run, and `--limit` / `--memory-limit` cap what one
  request may use ([Performance Notes](performance.md),
  [Tuning Limits](../library/tuning-limits.md)).
- **Reads never write a cohort.** `process`, `compose`, `predict`,
  `sample` and `facet` never change a cohort; a read of a managed import
  only slides its TTL sidecar. Cohorts change only through commands that
  say so (`import`, `cohort filter` / `zone`, `api materialize`, `rake`,
  `dedup`, `widen`, `shard`, `index`, `synth`), and every rewrite is
  atomic.

## Supply chain

Install from a [GitHub Release](../getting-started/installation.md#download-a-release)
and check the download before it reaches a host. `checksums.txt`
proves it arrived intact; `gh attestation verify <archive> --repo
frankbardon/pulse` proves the release workflow built it from the
tagged commit ([Verify a download's provenance](../getting-started/installation.md#verify-a-downloads-provenance)).
A deployment pipeline can run that command as a gate. Each archive's
SPDX JSON SBOM (`<archive>.spdx.json`) lists the Go modules compiled
into the binary, for a vulnerability scanner or a license audit. SBOMs
and attestations start with `v1.0.0-rc.1`. The container image carries
its own attestation ([Mode 4](#mode-4-container-image)). A `go install` build has
neither: it is built on your machine from the module proxy, which
checks module content against the Go checksum database instead.

## Upgrades

Drop in the new binary and restart the MCP process (or the client that
launches it). Every `.pulse` file carries a format version byte (`0x01`,
or `0x02` when the schema needs it). Old files stay readable; a file in
a version the binary does not know is refused at header parse, never
misread, so a binary must be at least as new as the release that wrote
the cohorts it reads. See [Header Layout](../format/header.md).
