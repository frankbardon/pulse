package cli

import (
	"context"
	"runtime/debug"

	"github.com/frankbardon/pulse"
	"github.com/frankbardon/pulse/internal/memlimit"
	cli "github.com/urfave/cli/v3"
)

// flagMemoryLimit is the root persistent --memory-limit flag: the Go
// runtime's soft memory limit (debug.SetMemoryLimit) for the whole
// process. It is CLI-only — the limit is process-global, so no
// pulse.Options field carries it and the library never sets it — and
// it has no PULSE_* form: GOMEMLIMIT already is the environment
// variable, and the flag wins over it because it is applied after the
// runtime read GOMEMLIMIT at start-up. Unset leaves the runtime alone.
const flagMemoryLimit = memlimit.Flag

// MemoryLimitFlags returns the root persistent --memory-limit flag.
func MemoryLimitFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{
			Name: flagMemoryLimit,
			Usage: "Go soft memory limit for the process (debug.SetMemoryLimit): a byte size as GOMEMLIMIT spells it " +
				"(14GiB, 14000MiB; units B, KiB, MiB, GiB, TiB) or N% of the memory ceiling (85%): physical RAM, " +
				"or the cgroup v2 memory.max when that is smaller (a container's limit). " +
				"Wins over GOMEMLIMIT; unset leaves the runtime untouched; a bad value is a usage error (CLI_INPUT).",
		},
	}
}

// setMemoryLimit is the runtime seam memoryLimitBefore applies the
// parsed limit through.
var setMemoryLimit = debug.SetMemoryLimit

// memoryLimitBefore applies --memory-limit, parsed by the public
// pulse.ParseMemoryLimit so the flag and the embedder helper share one
// grammar. GlobalBefore runs it last, so a refused run (this flag or
// any other global flag) never moves the process limit. A bad value is a usage error (exit 2) carrying
// CLI_INPUT {flag, value}.
func memoryLimitBefore(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	raw := cmd.String(flagMemoryLimit)
	if raw == "" && !cmd.IsSet(flagMemoryLimit) {
		return ctx, nil
	}
	n, err := pulse.ParseMemoryLimit(raw)
	if err != nil {
		return ctx, usageExit(err)
	}
	setMemoryLimit(n)
	return ctx, nil
}
