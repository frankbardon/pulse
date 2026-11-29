package pulse

import (
	"math"

	"github.com/frankbardon/pulse/internal/memlimit"
)

// ParseMemoryLimit parses a Go soft-memory-limit value with the grammar
// of the CLI's --memory-limit flag and returns it in bytes, ready for
// debug.SetMemoryLimit. It is the function the flag itself calls, so a
// host that offers the same option cannot drift from it.
//
// The value is either a positive byte count as GOMEMLIMIT spells it,
// with an optional unit B, KiB, MiB, GiB or TiB ("14GiB", "14000MiB",
// "4096"), or N% of the memory ceiling with 0 < N <= 100 ("85%",
// "12.5%"); see MemoryCeiling. Surrounding spaces are trimmed. Only the
// % form reads the host, and off darwin and linux it is refused (a byte
// size still works). A share past math.MaxInt64 returns math.MaxInt64.
//
// Zero, a negative, more than 100%, an unknown or lower-case unit
// ("14GB", "14gib"), a fraction of a unit ("1.5GiB"), an overflow, an
// unreadable ceiling or a share that rounds to zero bytes is a
// *errors.CodedError with code CLI_INPUT and details {flag:
// "memory-limit", value: s}, exactly the CLI's refusal. Match on the
// code and details; the message names the flag.
//
// ParseMemoryLimit never applies the limit: the soft memory limit is
// process-global, so Pulse leaves it to the host (call
// debug.SetMemoryLimit with the result, once for the process).
func ParseMemoryLimit(s string) (int64, error) {
	return memlimit.Parse(s, memlimit.Ceiling)
}

// MemoryCeiling returns the base ParseMemoryLimit's N% form takes its
// share of, in bytes: the host's physical RAM (sysctl hw.memsize on
// darwin, sysinfo on linux), lowered to the cgroup v2 limit
// /sys/fs/cgroup/memory.max when that file holds a byte count below it
// (a container's limit). "max", an absent or unreadable cgroup file and
// a cgroup v1 host leave the RAM. A host prints it beside the effective
// limit.
//
// Off darwin and linux the RAM is unreadable and MemoryCeiling returns
// an error (a plain error, not a coded one). A ceiling past
// math.MaxInt64 returns math.MaxInt64.
func MemoryCeiling() (int64, error) {
	n, err := memlimit.Ceiling()
	if err != nil {
		return 0, err
	}
	if n > math.MaxInt64 {
		return math.MaxInt64, nil
	}
	return int64(n), nil
}
