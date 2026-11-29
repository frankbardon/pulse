// Package memlimit is the memory-limit grammar shared by the CLI's
// --memory-limit flag and the public pulse.ParseMemoryLimit /
// pulse.MemoryCeiling: a byte size as GOMEMLIMIT spells it, or N% of the
// memory ceiling (physical RAM, lowered to the cgroup v2 memory.max).
// It only parses and reads the host; applying the limit
// (debug.SetMemoryLimit) is the caller's.
package memlimit

import (
	"bytes"
	"math"
	"os"
	"strconv"
	"strings"

	perrors "github.com/frankbardon/pulse/errors"
)

// Flag is the CLI flag name the grammar's refusals carry in
// details.flag and in their message ("--memory-limit <value>: ...").
const Flag = "memory-limit"

// cgroupMemoryMaxPath is the cgroup v2 hard memory limit of the
// process's own cgroup as a container sees it (the cgroup namespace
// mounts it at the root). Absent off linux, on a cgroup v1 host and
// outside a cgroup v2 mount.
const cgroupMemoryMaxPath = "/sys/fs/cgroup/memory.max"

// cgroupMemoryMax is the cgroup limit reader Ceiling consults; a seam
// for tests.
var cgroupMemoryMax = func() ([]byte, error) { return os.ReadFile(cgroupMemoryMaxPath) }

// Ceiling is the host's memory ceiling, the base the N% form takes its
// share of: physical RAM (darwin hw.memsize, linux sysinfo), lowered to
// the cgroup v2 memory.max when that holds a byte count below it. Off
// darwin and linux the RAM is unreadable and Ceiling is an error.
func Ceiling() (uint64, error) { return ceilingOf(hostPhysicalMemory, cgroupMemoryMax) }

// ceilingOf is the physical RAM ram reports, lowered to the cgroup v2
// memory.max cgroup reads when that file holds a byte count below it.
// "max" (no limit), an unreadable or absent file and anything that is
// not a byte count leave the RAM — inside a 16 GiB container on a
// larger host, 85% is 85% of 16 GiB, not of the host. An unreadable RAM
// size is an error (the cgroup alone never answers).
func ceilingOf(ram func() (uint64, error), cgroup func() ([]byte, error)) (uint64, error) {
	total, err := ram()
	if err != nil {
		return 0, err
	}
	raw, err := cgroup()
	if err != nil {
		return total, nil
	}
	limit, err := strconv.ParseUint(string(bytes.TrimSpace(raw)), 10, 64)
	if err != nil || limit >= total {
		return total, nil
	}
	return limit, nil
}

// memoryUnits is GOMEMLIMIT's suffix set (runtime parseByteCount).
var memoryUnits = []struct {
	suffix string
	shift  uint
}{{"TiB", 40}, {"GiB", 30}, {"MiB", 20}, {"KiB", 10}, {"B", 0}}

// Parse turns a memory-limit value into a byte count: a positive
// integer with an optional GOMEMLIMIT unit suffix, or N% (0 < N <= 100)
// of the memory ceiling ceiling reports (Ceiling in production; only
// the % form calls it). Anything else — zero, a negative, over 100%, an
// unknown unit, an overflow, an unreadable ceiling — is CLI_INPUT
// {flag, value}.
func Parse(s string, ceiling func() (uint64, error)) (int64, error) {
	v := strings.TrimSpace(s)
	if pct, ok := strings.CutSuffix(v, "%"); ok {
		p, err := strconv.ParseFloat(pct, 64)
		if err != nil || math.IsNaN(p) || p <= 0 || p > 100 {
			return 0, limitError(s, "want a percentage above 0 and at most 100 (e.g. 85%)")
		}
		total, err := ceiling()
		if err != nil {
			return 0, limitError(s, "cannot read physical RAM on this host ("+err.Error()+"); give a byte size such as 14GiB")
		}
		b := float64(total) * p / 100
		if b >= math.MaxInt64 {
			return math.MaxInt64, nil
		}
		if b < 1 {
			return 0, limitError(s, "the percentage of the memory ceiling rounds to zero bytes")
		}
		return int64(b), nil
	}
	num, shift := v, uint(0)
	for _, u := range memoryUnits {
		if rest, ok := strings.CutSuffix(v, u.suffix); ok {
			num, shift = rest, u.shift
			break
		}
	}
	n, err := strconv.ParseInt(num, 10, 64)
	if err != nil || n <= 0 || num[0] == '+' {
		return 0, limitError(s, "want a positive byte size with an optional unit B, KiB, MiB, GiB or TiB (e.g. 14GiB), or N% of the memory ceiling")
	}
	if n > math.MaxInt64>>shift {
		return 0, limitError(s, "byte size overflows int64")
	}
	return n << shift, nil
}

func limitError(value, why string) error {
	return perrors.NewCodedErrorWithDetails(perrors.CLI_INPUT,
		"--"+Flag+" "+value+": "+why,
		map[string]any{"flag": Flag, "value": value})
}
