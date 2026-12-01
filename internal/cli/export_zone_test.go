package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	perrors "github.com/frankbardon/pulse/errors"
)

func runExportCLI(args ...string) error {
	root := ExportCommand()
	root.Writer = &bytes.Buffer{}
	return root.Run(context.Background(), append([]string{"export"}, args...))
}

// TestExport_TZFlag: --tz renders datetimes as local offset literals on
// a text export, leaves the default UTC output alone, writes the local
// wall clock into a .sav (accepted by export predict --format spss too),
// and an unknown zone is PULSE_TIMEZONE_UNKNOWN on both leaves.
func TestExport_TZFlag(t *testing.T) {
	t.Parallel()

	cohort, _, err := zoneImport(t)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(cohort)
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	plain, local := filepath.Join(dir, "plain.csv"), filepath.Join(dir, "local.csv")
	if err := runExportCLI("csv", "-i", cohort, "-o", plain); err != nil {
		t.Fatal(err)
	}
	if err := runExportCLI("csv", "-i", cohort, "-o", local, "--tz", "Asia/Kolkata"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(plain), "2026-07-01T12:00:00Z") {
		t.Fatalf("default export lost the UTC literal:\n%s", read(plain))
	}
	if !strings.Contains(read(local), "2026-07-01T17:30:00+05:30") || strings.Contains(read(local), "12:00:00Z") {
		t.Fatalf("--tz Asia/Kolkata did not render local offsets:\n%s", read(local))
	}
	if !strings.Contains(read(local), "2026-07-01,") {
		t.Fatalf("--tz moved a date column:\n%s", read(local))
	}

	berlin, utc := filepath.Join(dir, "x.sav"), filepath.Join(dir, "utc.sav")
	if err := runExportCLI("spss", "-i", cohort, "-o", berlin, "--tz", "Europe/Berlin"); err != nil {
		t.Fatalf("--tz Europe/Berlin on spss: %v", err)
	}
	if err := runExportCLI("predict", "-i", cohort, "--format", "spss", "--tz", "Europe/Berlin"); err != nil {
		t.Fatalf("export predict --format spss --tz Europe/Berlin: %v", err)
	}
	if err := runExportCLI("spss", "-i", cohort, "-o", utc, "--tz", "UTC"); err != nil {
		t.Fatalf("--tz UTC on spss: %v", err)
	}
	if read(berlin) == read(utc) {
		t.Fatal("--tz Europe/Berlin on spss wrote the UTC file; the local wall clock was not applied")
	}

	err = runExportCLI("csv", "-i", cohort, "-o", filepath.Join(dir, "bad.csv"), "--tz", "+05:30")
	wantCode(t, err, perrors.PULSE_TIMEZONE_UNKNOWN)
	err = runExportCLI("predict", "-i", cohort, "--tz", "Mars/Olympus_Mons")
	wantCode(t, err, perrors.PULSE_TIMEZONE_UNKNOWN)
}

func runConvertZoneCLI(args ...string) error {
	_, err := runConvertCLI(args...)
	return err
}

// TestConvert_TZFlag: convert --tz renders naive (UTC) and Z cells on the
// zone's clock with its offset, --source-tz fixes a naive cell's instant
// first, the date column never moves, and convert predict refuses an
// unknown zone with PULSE_TIMEZONE_UNKNOWN as the run does.
func TestConvert_TZFlag(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	in := filepath.Join(dir, "in.csv")
	if err := os.WriteFile(in, []byte(zoneCSV), 0o644); err != nil {
		t.Fatal(err)
	}
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	plain, local, zoned := filepath.Join(dir, "plain.csv"), filepath.Join(dir, "local.csv"), filepath.Join(dir, "zoned.csv")
	if err := runConvertZoneCLI(in, plain); err != nil {
		t.Fatal(err)
	}
	if read(plain) != zoneCSV {
		t.Fatalf("convert without --tz changed the text:\n%s", read(plain))
	}
	if err := runConvertZoneCLI("--tz", "Asia/Kolkata", in, local); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(local), "2026-07-01,2026-07-01T17:30:00+05:30,2026-07-01T17:30:00+05:30\n") {
		t.Fatalf("--tz Asia/Kolkata did not render local offsets:\n%s", read(local))
	}
	if err := runConvertZoneCLI("--tz", "Asia/Kolkata", "--source-tz", "America/New_York", "--dst-policy", "later", in, zoned); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(zoned), "2026-07-01,2026-07-01T21:30:00+05:30,2026-07-01T17:30:00+05:30\n") {
		t.Fatalf("--source-tz did not fix the instant before --tz rendered it:\n%s", read(zoned))
	}

	err := runConvertZoneCLI("--tz", "+05:30", in, filepath.Join(dir, "bad.csv"))
	wantCode(t, err, perrors.PULSE_TIMEZONE_UNKNOWN)
	err = runConvertZoneCLI("predict", "--tz", "Mars/Olympus_Mons", in, filepath.Join(dir, "bad.csv"))
	wantCode(t, err, perrors.PULSE_TIMEZONE_UNKNOWN)
	if err := runConvertZoneCLI("predict", "--tz", "Asia/Kolkata", in, filepath.Join(dir, "ok.csv")); err != nil {
		t.Fatalf("convert predict --tz Asia/Kolkata: %v", err)
	}
}
