package memlimit

import (
	stderrors "errors"
	"os"
	"runtime"
	"strconv"
	"testing"

	perrors "github.com/frankbardon/pulse/errors"
)

const testRAM = 16 << 30 // 16 GiB

func fixedRAM() (uint64, error) { return testRAM, nil }

// TestParseMemoryLimit: the --memory-limit grammar is GOMEMLIMIT's
// (a byte count with an optional B / KiB / MiB / GiB / TiB suffix) plus
// N% of physical RAM, read through the injected reader.
func TestParseMemoryLimit(t *testing.T) {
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
		{"4096", 4096},
		{" 1GiB ", 1 << 30},
		{"85%", 14602888806}, // floor(16 GiB × 0.85)
		{"100%", testRAM},
		{"12.5%", 2 << 30},
	} {
		got, err := Parse(c.in, fixedRAM)
		if err != nil || got != c.want {
			t.Errorf("Parse(%q) = %d, %v; want %d", c.in, got, err, c.want)
		}
	}
}

// TestParseMemoryLimit_Refusals: zero, negative, over 100%, a bad unit
// or an overflow is CLI_INPUT carrying {flag, value}; so is a % form
// when physical RAM cannot be read.
func TestParseMemoryLimit_Refusals(t *testing.T) {
	t.Parallel()

	for _, in := range []string{
		"", "0", "0GiB", "-1", "-5GiB", "0%", "-3%", "101%", "100.5%", "NaN%", "Inf%",
		"14GB", "14gib", "14 GiB", "GiB", "lots", "1.5GiB", "%", "9999999TiB",
		"9223372036854775808",
	} {
		_, err := Parse(in, fixedRAM)
		var ce *perrors.CodedError
		if !stderrors.As(err, &ce) || ce.Code != perrors.CLI_INPUT ||
			ce.Details["flag"] != Flag || ce.Details["value"] != in {
			t.Errorf("Parse(%q): err = %#v, want CLI_INPUT {flag: %s, value: %q}", in, err, Flag, in)
		}
	}
	noRAM := func() (uint64, error) { return 0, stderrors.New("unsupported") }
	if _, err := Parse("50%", noRAM); err == nil {
		t.Error("50% with an unreadable physical RAM: no error")
	}
	if n, err := Parse("1GiB", noRAM); err != nil || n != 1<<30 {
		t.Errorf("a byte size must not read physical RAM: %d, %v", n, err)
	}
}

// TestCeiling_ReadsTheHost: the % form's RAM reader works on the
// shipped unix hosts (darwin, linux) and refuses elsewhere.
func TestCeiling_ReadsTheHost(t *testing.T) {
	t.Parallel()

	n, err := Ceiling()
	switch runtime.GOOS {
	case "darwin", "linux":
		if err != nil || n < 64<<20 {
			t.Fatalf("Ceiling() = %d, %v; want the host RAM", n, err)
		}
	default:
		if err == nil {
			t.Fatalf("Ceiling() on %s = %d, want an unsupported error", runtime.GOOS, n)
		}
	}
}

// TestMemoryCeiling (memory-bounds E2-S2): the N% base is physical RAM,
// lowered to a numeric cgroup v2 memory.max below it; "max", a missing
// or unreadable file, junk, or a cgroup limit at or above the RAM leave
// the RAM; an unreadable RAM size is an error even with a cgroup limit.
func TestMemoryCeiling(t *testing.T) {
	t.Parallel()

	const host = 23<<30 + 440<<20 // a 23.4 GiB VM
	ram := func() (uint64, error) { return host, nil }
	file := func(s string) func() ([]byte, error) {
		return func() ([]byte, error) { return []byte(s), nil }
	}
	missing := func() ([]byte, error) { return nil, os.ErrNotExist }
	for _, c := range []struct {
		name   string
		cgroup func() ([]byte, error)
		want   uint64
	}{
		{"16 GiB container", file("17179869184\n"), 16 << 30},
		{"no limit", file("max\n"), host},
		{"no cgroup v2 file", missing, host},
		{"junk", file("lots\n"), host},
		{"empty", file(""), host},
		{"limit above RAM", file("99999999999999\n"), host},
		{"limit equal to RAM", file(strconv.FormatUint(host, 10)), host},
	} {
		got, err := ceilingOf(ram, c.cgroup)
		if err != nil || got != c.want {
			t.Errorf("%s: ceilingOf = %d, %v; want %d", c.name, got, err, uint64(c.want))
		}
	}
	noRAM := func() (uint64, error) { return 0, stderrors.New("unsupported") }
	if _, err := ceilingOf(noRAM, file("17179869184\n")); err == nil {
		t.Error("an unreadable RAM size with a cgroup limit: no error")
	}
}

// TestMemoryLimitPercent_ReadsTheCgroupLimit (memory-bounds E2-S2): the
// N% form the flag parses is a share of the cgroup v2 memory.max when it
// is below the host RAM — 50% inside a 1 GiB cgroup is 512 MiB, not half
// the host. Darwin and linux only (elsewhere the RAM is unreadable and
// the % form refused).
//
// Falsified by wiring Ceiling back to hostPhysicalMemory.
//
// serial: swaps the package-level cgroupMemoryMax seam.
func TestMemoryLimitPercent_ReadsTheCgroupLimit(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return
	}
	orig := cgroupMemoryMax
	t.Cleanup(func() { cgroupMemoryMax = orig })
	cgroupMemoryMax = func() ([]byte, error) { return []byte("1073741824\n"), nil }
	got, err := Parse("50%", Ceiling)
	if err != nil || got != 512<<20 {
		t.Fatalf(`Parse("50%%") in a 1 GiB cgroup = %d, %v; want %d`, got, err, int64(512<<20))
	}
}
