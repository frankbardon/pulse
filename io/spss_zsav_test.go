package io_test

import (
	"context"
	stderrors "errors"
	"strings"
	"testing"
	"time"

	perrors "github.com/frankbardon/pulse/errors"
	pio "github.com/frankbardon/pulse/io"
	"github.com/spf13/afero"
)

// exportSPSSZoneWith is exportSPSSZone under explicit SPSS writer options.
func exportSPSSZoneWith(t *testing.T, fs afero.Fs, tz string, so pio.SPSSWriterOptions) ([]byte, *pio.ExportReport) {
	t.Helper()
	w, err := pio.NewWriterToBuffer(pio.FormatSPSS, pio.WriterOptions{SPSS: so})
	if err != nil {
		t.Fatal(err)
	}
	job := pio.NewExportJob("zone.pulse", w)
	job.FS = fs
	job.TimeZone = tz
	rep, err := job.Run(context.Background())
	if err != nil {
		t.Fatalf("export spss tz=%q %+v: %v", tz, so, err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return w.Bytes(), rep
}

func ambiguityCount(rep *pio.ExportReport) (int, any) {
	n, count := 0, any(nil)
	for _, w := range rep.TargetWarnings {
		if w.Code == perrors.PULSE_SPSS_WALL_CLOCK_AMBIGUOUS {
			n++
			count = w.Details[perrors.DetailSPSSCount]
		}
	}
	return n, count
}

// TestExport_SPSSZSAVWritesLocalWallClock: ZSAV composes with the zoned
// export (#751). A `--tz Europe/Berlin --compression zsav` export writes a
// `$FL3` file whose `datetime` cells read the Berlin wall clock, equal to
// the bytecode export's cell for cell, with the same one ambiguity warning.
func TestExport_SPSSZSAVWritesLocalWallClock(t *testing.T) {
	t.Parallel()

	fs, instants := zoneExportCohort(t)
	zsav, zrep := exportSPSSZoneWith(t, fs, "Europe/Berlin", pio.SPSSWriterOptions{Compression: pio.SPSSCompressionZSAV})
	twin, trep := exportSPSSZoneWith(t, fs, "Europe/Berlin", pio.SPSSWriterOptions{})

	if got := string(zsav[:4]); got != "$FL3" {
		t.Fatalf("magic = %q, want $FL3", got)
	}
	ts := columnOf(t, pio.FormatSPSS, zsav, "ts")
	for i, cell := range ts {
		if want := time.Unix(instants[i], 0).In(loc(t, "Europe/Berlin")).Format("2006-01-02T15:04:05"); cell != want {
			t.Fatalf("row %d: the ZSAV reads %s, want the Berlin wall clock %s", i, cell, want)
		}
	}
	if strings.Join(ts, ",") != strings.Join(columnOf(t, pio.FormatSPSS, twin, "ts"), ",") {
		t.Fatal("the ZSAV ts column differs from the bytecode export's")
	}
	zn, zc := ambiguityCount(zrep)
	tn, tc := ambiguityCount(trep)
	if zn != 1 || zn != tn || zc != tc {
		t.Fatalf("ZSAV ambiguity warnings %d (count %v), bytecode %d (count %v); want one each, equal", zn, zc, tn, tc)
	}
}

// TestNewWriter_SPSSCompression pins the public option: every
// SPSSCompressions value builds a writer, an unknown spelling is
// PULSE_SPSS_COMPRESSION_INVALID from both constructors before anything is
// written, and with no option a `.zsav` NewWriter path writes `$FL3` while
// a `.sav` path writes `$FL2`.
func TestNewWriter_SPSSCompression(t *testing.T) {
	t.Parallel()

	for _, c := range append(pio.SPSSCompressions(), "") {
		if _, err := pio.NewWriterToBuffer(pio.FormatSPSS, pio.WriterOptions{SPSS: pio.SPSSWriterOptions{Compression: c}}); err != nil {
			t.Errorf("Compression %q refused: %v", c, err)
		}
	}
	bad := pio.WriterOptions{SPSS: pio.SPSSWriterOptions{Compression: "gzip"}}
	_, err1 := pio.NewWriterToBuffer(pio.FormatSPSS, bad)
	_, err2 := pio.NewWriter(pio.FormatSPSS, afero.NewMemMapFs(), "out.sav", bad)
	for _, err := range []error{err1, err2} {
		var ce *perrors.CodedError
		if !stderrors.As(err, &ce) || ce.Code != perrors.PULSE_SPSS_COMPRESSION_INVALID {
			t.Errorf("an unknown compression: %v, want PULSE_SPSS_COMPRESSION_INVALID", err)
		}
	}

	fs, _ := zoneExportCohort(t)
	for path, magic := range map[string]string{"out.zsav": "$FL3", "out.sav": "$FL2"} {
		w, err := pio.NewWriter(pio.FormatSPSS, fs, path, pio.WriterOptions{})
		if err != nil {
			t.Fatal(err)
		}
		job := pio.NewExportJob("zone.pulse", w)
		job.FS = fs
		if _, err := job.Run(context.Background()); err != nil {
			t.Fatalf("export -> %s: %v", path, err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		out, err := afero.ReadFile(fs, path)
		if err != nil {
			t.Fatal(err)
		}
		if got := string(out[:4]); got != magic {
			t.Errorf("%s: magic %q, want %q", path, got, magic)
		}
	}
}
