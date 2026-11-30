package pulse

import (
	stderrors "errors"
	"math"
	"runtime"
	"testing"

	perrors "github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/memlimit"
)

// TestParseMemoryLimit_MatchesTheCLIGrammar (GH #453): the exported
// parser is the --memory-limit grammar — byte sizes in every unit, and
// the N% form resolved against MemoryCeiling — and refuses exactly what
// the CLI refuses, CLI_INPUT {flag: memory-limit, value}. The full
// grammar table lives in internal/memlimit; this pins the facade's
// wiring (the % form must read the host ceiling, not a stand-in).
//
// Falsified by resolving the % form against a fixed RAM size in
// ParseMemoryLimit.
func TestParseMemoryLimit_MatchesTheCLIGrammar(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		in   string
		want int64
	}{
		{"14GiB", 14 << 30},
		{"14000MiB", 14000 << 20},
		{"512KiB", 512 << 10},
		{"2TiB", 2 << 40},
		{"4096B", 4096},
		{" 4096 ", 4096},
	} {
		got, err := ParseMemoryLimit(c.in)
		if err != nil || got != c.want {
			t.Errorf("ParseMemoryLimit(%q) = %d, %v; want %d", c.in, got, err, c.want)
		}
	}

	for _, in := range []string{"", "0", "-1", "14GB", "14gib", "1.5GiB", "0%", "101%", "9999999TiB"} {
		_, err := ParseMemoryLimit(in)
		var ce *perrors.CodedError
		if !stderrors.As(err, &ce) || ce.Code != perrors.CLI_INPUT ||
			ce.Details["flag"] != "memory-limit" || ce.Details["value"] != in {
			t.Errorf("ParseMemoryLimit(%q): err = %#v, want CLI_INPUT {flag: memory-limit, value: %q}", in, err, in)
		}
	}

	ceiling, cerr := MemoryCeiling()
	switch runtime.GOOS {
	case "darwin", "linux":
		if cerr != nil || ceiling < 64<<20 {
			t.Fatalf("MemoryCeiling() = %d, %v; want the host ceiling", ceiling, cerr)
		}
		got, err := ParseMemoryLimit("50%")
		if err != nil || got != int64(float64(ceiling)*50/100) {
			t.Fatalf(`ParseMemoryLimit("50%%") = %d, %v; want half of MemoryCeiling %d`, got, err, ceiling)
		}
		if got, err := ParseMemoryLimit("100%"); err != nil || got != ceiling {
			t.Fatalf(`ParseMemoryLimit("100%%") = %d, %v; want MemoryCeiling %d`, got, err, ceiling)
		}
	default:
		if cerr == nil {
			t.Fatalf("MemoryCeiling() on %s = %d, want an unsupported error", runtime.GOOS, ceiling)
		}
		var ce *perrors.CodedError
		if _, err := ParseMemoryLimit("50%"); !stderrors.As(err, &ce) || ce.Code != perrors.CLI_INPUT {
			t.Fatalf(`ParseMemoryLimit("50%%") on %s: err = %v, want CLI_INPUT`, runtime.GOOS, err)
		}
	}
}

// TestMemoryCeiling_IsTheInternalCeiling: the exported ceiling is the
// one the grammar's % form reads, clamped into int64.
func TestMemoryCeiling_IsTheInternalCeiling(t *testing.T) {
	t.Parallel()

	got, err := MemoryCeiling()
	want, werr := memlimit.Ceiling()
	if (err == nil) != (werr == nil) {
		t.Fatalf("MemoryCeiling err %v, internal err %v", err, werr)
	}
	if werr == nil && want <= math.MaxInt64 && got != int64(want) {
		t.Fatalf("MemoryCeiling() = %d, want %d", got, want)
	}
}
