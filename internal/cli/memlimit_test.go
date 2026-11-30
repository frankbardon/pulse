package cli

import (
	"math"
	"runtime/debug"
	"testing"
)

// restoreMemoryLimit snapshots the process soft memory limit and puts it
// back when the test ends; SetMemoryLimit(-1) reads without changing.
func restoreMemoryLimit(t *testing.T) {
	t.Helper()
	orig := debug.SetMemoryLimit(-1)
	t.Cleanup(func() { debug.SetMemoryLimit(orig) })
}

// TestMemoryLimitFlag_SetsTheRuntimeLimit: --memory-limit sets the Go
// soft memory limit in GlobalBefore, after every other global flag
// validated; it overrides a limit GOMEMLIMIT set at start-up (the same
// runtime knob, simulated here by a prior SetMemoryLimit).
//
// Falsified by deleting the setMemoryLimit call in memoryLimitBefore.
//
// serial: changes the process-global soft memory limit.
func TestMemoryLimitFlag_SetsTheRuntimeLimit(t *testing.T) {
	restoreMemoryLimit(t)

	debug.SetMemoryLimit(3 << 30) // as GOMEMLIMIT=3GiB would
	if _, err := runWorkersBefore(t, "--memory-limit", "1GiB"); err != nil {
		t.Fatal(err)
	}
	if got := debug.SetMemoryLimit(-1); got != 1<<30 {
		t.Fatalf("after --memory-limit 1GiB the soft limit is %d, want %d", got, int64(1<<30))
	}
}

// TestMemoryLimitFlag_UnsetLeavesTheRuntimeAlone: without the flag the
// runtime limit is untouched — no default, no RAM-derived value — and a
// bad value (or another global flag's refusal) never sets it.
//
// Falsified by applying a default when the flag is unset.
//
// serial: reads and changes the process-global soft memory limit.
func TestMemoryLimitFlag_UnsetLeavesTheRuntimeAlone(t *testing.T) {
	restoreMemoryLimit(t)

	const sentinel = 5<<30 + 7
	debug.SetMemoryLimit(sentinel)
	if _, err := runWorkersBefore(t); err != nil {
		t.Fatal(err)
	}
	if got := debug.SetMemoryLimit(-1); got != sentinel {
		t.Fatalf("unset flag: soft limit %d, want the untouched %d", got, int64(sentinel))
	}
	debug.SetMemoryLimit(math.MaxInt64)
	if got := debug.SetMemoryLimit(-1); got != math.MaxInt64 {
		t.Fatalf("reset: %d", got)
	}
	for _, args := range [][]string{
		{"--memory-limit", "101%"},
		{"--memory-limit", "1GiB", "--shard-workers", "-1"},
	} {
		_, err := runWorkersBefore(t, args...)
		if status, _ := ExitStatus(err); status != ExitUsage {
			t.Fatalf("%v: exit status %d (err %v), want %d", args, status, err, ExitUsage)
		}
		if got := debug.SetMemoryLimit(-1); got != math.MaxInt64 {
			t.Errorf("%v: a refused run set the soft limit to %d", args, got)
		}
	}
}
