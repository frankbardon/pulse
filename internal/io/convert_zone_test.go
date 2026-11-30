package io

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/temporal"
	"github.com/spf13/afero"
)

// TestConvertSourceTZ_TargetAndKeptCohortCarryInstants: under a source
// zone convert writes each naive literal as the UTC instant it names,
// passes Z / offset literals and the date column through verbatim, and
// imports the KeepPulseAt intermediate in the same zone — so the kept
// cohort stores the New York instant, not the naive-UTC reading.
func TestConvertSourceTZ_TargetAndKeptCohortCarryInstants(t *testing.T) {
	t.Parallel()

	rows := repeatRows(zoneTuples, 60)
	rep, target, _ := runConvert(t, newMockReader(zoneColumns, rows), true, func(j *ConvertJob) {
		j.SourceTZ = "America/New_York"
		j.DSTPolicy = DSTPolicyLater
	})
	wantLocal := []string{"2026-07-01T16:00:00Z", "2026-01-15T13:00:00Z", "2026-11-01T06:30:00Z"}
	for i, r := range target.rows {
		k := i % 3
		if r[1] != wantLocal[k] || r[3] != wantLocal[k] {
			t.Fatalf("row %d naive cells = %v / %v, want %s", i+1, r[1], r[3], wantLocal[k])
		}
		if r[0] != zoneTuples[k][0] || r[2] != zoneTuples[k][2] {
			t.Fatalf("row %d date / stamped cells moved: %v / %v", i+1, r[0], r[2])
		}
	}
	if len(rep.ZoneWarnings) != 1 || rep.ZoneWarnings[0].Code != errors.PULSE_IMPORT_DST_RESOLVED || rep.ZoneWarnings[0].Details["ambiguous_n"] != 40 {
		t.Fatalf("ZoneWarnings = %v", rep.ZoneWarnings)
	}

	// The kept cohort: re-run on a fresh fs to read it back.
	fs := afero.NewMemMapFs()
	job := NewConvertJob(newMockReader(zoneColumns, rows), &collectWriter{})
	job.FS, job.KeepPulseAt = fs, "kept.pulse"
	job.SourceTZ, job.DSTPolicy = "America/New_York", DSTPolicyLater
	if _, err := job.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	kept := exportColumn(t, fs, "kept.pulse", 1)
	for i, want := range wantLocal {
		if kept[i] != want {
			t.Fatalf("kept cohort row %d = %v, want %s (stored in the source zone)", i+1, kept[i], want)
		}
	}
}

// TestConvertSourceTZ_DefaultPolicyRefuses: the overlap row stops the
// convert under the default policy, and no intermediate is written.
func TestConvertSourceTZ_DefaultPolicyRefuses(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	job := NewConvertJob(newMockReader(zoneColumns, repeatRows(zoneTuples, minSampleRows)), &collectWriter{})
	job.FS, job.KeepPulseAt, job.SourceTZ = fs, "kept.pulse", "America/New_York"
	_, err := job.Run(context.Background())
	if ce := codedErr(t, err); ce.Code != errors.PULSE_IMPORT_DST_AMBIGUOUS || ce.Details["row"] != 3 {
		t.Fatalf("err = %s %v", ce.Code, ce.Details)
	}
	if ok, _ := afero.Exists(fs, "kept.pulse"); ok {
		t.Fatal("a refused convert must not write the intermediate")
	}
}

// TestConvertSourceTZ_OptionRefusals: convert judges the options exactly
// as an import does, before the target sees a header.
func TestConvertSourceTZ_OptionRefusals(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		set  func(*ConvertJob)
		code errors.Code
	}{
		{"unknown zone", func(j *ConvertJob) { j.SourceTZ = "Mars/Olympus" }, errors.PULSE_TIMEZONE_UNKNOWN},
		{"date column", func(j *ConvertJob) { j.ColumnSourceTZ = map[string]string{"day": "UTC"} }, errors.SERVICE_VALIDATION},
		{"bad policy", func(j *ConvertJob) { j.DSTPolicy = "sideways" }, errors.SERVICE_VALIDATION},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			w := &collectWriter{}
			job := NewConvertJob(newMockReader(zoneColumns, repeatRows(zoneTuples[:2], minSampleRows)), w)
			job.FS = afero.NewMemMapFs()
			tc.set(job)
			_, err := job.Run(context.Background())
			if ce := codedErr(t, err); ce.Code != tc.code {
				t.Fatalf("code = %s, want %s", ce.Code, tc.code)
			}
			if w.header != nil {
				t.Fatal("refusal reached the target")
			}
		})
	}
}

// TestConvertSourceTZ_PredictAgrees: convert predict raises the refusal
// Run raises and reports the resolved count Run reports.
func TestConvertSourceTZ_PredictAgrees(t *testing.T) {
	t.Parallel()

	rows := repeatRows(zoneTuples, 60)
	job := NewConvertJob(newMockReader(zoneColumns, rows), &collectWriter{})
	job.SourceTZ = "America/New_York"
	if _, err := job.Predict(context.Background()); codedErr(t, err).Code != errors.PULSE_IMPORT_DST_AMBIGUOUS {
		t.Fatalf("predict err = %v", err)
	}
	job = NewConvertJob(newMockReader(zoneColumns, rows), &collectWriter{})
	job.SourceTZ, job.DSTPolicy = "America/New_York", DSTPolicyEarlier
	rep, err := job.Predict(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.ZoneWarnings) != 1 || rep.ZoneWarnings[0].Details["ambiguous_n"] != 40 {
		t.Fatalf("predict ZoneWarnings = %v", rep.ZoneWarnings)
	}
}

// TestConvertSourceTZ_NoZoneUnchanged: without a zone (or with UTC) the
// target text and the kept cohort are byte-identical to today's.
func TestConvertSourceTZ_NoZoneUnchanged(t *testing.T) {
	t.Parallel()

	rows := repeatRows(zoneTuples, minSampleRows)
	_, base, baseKept := runConvert(t, newMockReader(zoneColumns, rows), true)
	targetRowsAreSource(t, base, rows)
	_, utc, utcKept := runConvert(t, newMockReader(zoneColumns, rows), true, func(j *ConvertJob) { j.SourceTZ = "UTC" })
	targetRowsAreSource(t, utc, rows)
	if !bytes.Equal(baseKept, utcKept) {
		t.Fatal("a UTC source zone changed the kept cohort")
	}
}

// inZone renders a UTC RFC 3339 literal on zone's wall clock with its
// offset, the oracle for ConvertJob.TimeZone (time.In, not temporal).
func inZone(t *testing.T, utc, zone string) string {
	t.Helper()
	at, err := time.Parse(time.RFC3339, utc)
	if err != nil {
		t.Fatal(err)
	}
	z, err := temporal.LoadZone(zone)
	if err != nil {
		t.Fatal(err)
	}
	return at.In(z.Location()).Format(time.RFC3339)
}

// TestConvertTimeZone_NaiveAndOffsetCells: under TimeZone with no source
// zone a naive cell is the UTC instant it names and an offset cell its own
// instant, both rendered on the zone's clock with its offset; the date
// column never moves and the KeepPulseAt cohort stays canonical UTC
// (byte-identical to a zone-free convert's).
func TestConvertTimeZone_NaiveAndOffsetCells(t *testing.T) {
	t.Parallel()

	rows := repeatRows(zoneTuples, minSampleRows)
	_, _, baseKept := runConvert(t, newMockReader(zoneColumns, rows), true)
	_, target, kept := runConvert(t, newMockReader(zoneColumns, rows), true, func(j *ConvertJob) { j.TimeZone = "Asia/Kolkata" })
	utc := [][3]string{
		{"2026-07-01T12:00:00Z", "2026-07-01T12:00:00Z", "2026-07-01T12:00:00Z"},
		{"2026-01-15T08:00:00Z", "2026-01-15T07:00:00Z", "2026-01-15T08:00:00Z"},
		{"2026-11-01T01:30:00Z", "2026-11-01T01:30:00Z", "2026-11-01T01:30:00Z"},
	}
	for i, r := range target.rows {
		k := i % 3
		if r[0] != zoneTuples[k][0] {
			t.Fatalf("row %d: date cell moved to %v", i+1, r[0])
		}
		for c := 1; c <= 3; c++ {
			if want := inZone(t, utc[k][c-1], "Asia/Kolkata"); r[c] != want {
				t.Fatalf("row %d col %s = %v, want %s", i+1, zoneColumns[c], r[c], want)
			}
		}
	}
	if !bytes.Equal(kept, baseKept) {
		t.Fatal("TimeZone changed the KeepPulseAt cohort; it must stay canonical UTC storage")
	}
}

// TestConvertTimeZone_SourceZoneFixesTheInstant: --source-tz reads the
// naive cells' instant (New York), TimeZone renders it (Berlin); the
// offset-bearing column is its own instant, rendered in Berlin too.
func TestConvertTimeZone_SourceZoneFixesTheInstant(t *testing.T) {
	t.Parallel()

	rows := repeatRows(zoneTuples, 60)
	_, target, _ := runConvert(t, newMockReader(zoneColumns, rows), false, func(j *ConvertJob) {
		j.SourceTZ, j.DSTPolicy, j.TimeZone = "America/New_York", DSTPolicyLater, "Europe/Berlin"
	})
	ny := []string{"2026-07-01T16:00:00Z", "2026-01-15T13:00:00Z", "2026-11-01T06:30:00Z"}
	stamped := []string{"2026-07-01T12:00:00Z", "2026-01-15T07:00:00Z", "2026-11-01T01:30:00Z"}
	for i, r := range target.rows {
		k := i % 3
		want := inZone(t, ny[k], "Europe/Berlin")
		if r[1] != want || r[3] != want {
			t.Fatalf("row %d naive cells = %v / %v, want %s", i+1, r[1], r[3], want)
		}
		if want := inZone(t, stamped[k], "Europe/Berlin"); r[2] != want {
			t.Fatalf("row %d stamped cell = %v, want %s", i+1, r[2], want)
		}
	}
}

// TestConvertTimeZone_UnparseableCellPassesThrough: a datetime column's
// cell no layout accepts (out of the inference sample) reaches the target
// unchanged, while its row's other datetime cells are rendered.
func TestConvertTimeZone_UnparseableCellPassesThrough(t *testing.T) {
	t.Parallel()

	rows := append(repeatRows(zoneTuples, minSampleRows), []string{"2026-07-01", "next tuesday", "2026-07-01T12:00:00Z", "2026-07-01 12:00"})
	_, target, _ := runConvert(t, newMockReader(zoneColumns, rows), false, func(j *ConvertJob) {
		j.SampleRows, j.TimeZone = minSampleRows, "Asia/Kolkata"
	})
	last := target.rows[len(target.rows)-1]
	want := inZone(t, "2026-07-01T12:00:00Z", "Asia/Kolkata")
	if last[1] != "next tuesday" || last[2] != want || last[3] != want {
		t.Fatalf("last row = %v, want the unparseable cell verbatim and %s beside it", last, want)
	}
}

// TestConvertTimeZone_UTCIsIdentity: "UTC" and "Etc/UTC" leave the target
// text and the kept cohort byte-identical to a zone-free convert, with
// and without a source zone.
func TestConvertTimeZone_UTCIsIdentity(t *testing.T) {
	t.Parallel()

	rows := repeatRows(zoneTuples, 60)
	for _, src := range []string{"", "America/New_York"} {
		set := func(tz string) func(*ConvertJob) {
			return func(j *ConvertJob) { j.SourceTZ, j.DSTPolicy, j.TimeZone = src, DSTPolicyLater, tz }
		}
		_, base, baseKept := runConvert(t, newMockReader(zoneColumns, rows), true, set(""))
		if src == "" {
			targetRowsAreSource(t, base, rows)
		}
		for _, tz := range []string{"UTC", "Etc/UTC"} {
			_, got, kept := runConvert(t, newMockReader(zoneColumns, rows), true, set(tz))
			if fmt.Sprint(got.rows) != fmt.Sprint(base.rows) {
				t.Fatalf("source %q tz %s: target rows differ from the zone-free convert", src, tz)
			}
			if !bytes.Equal(kept, baseKept) {
				t.Fatalf("source %q tz %s: kept cohort differs", src, tz)
			}
		}
	}
}

// TestConvertTimeZone_UnknownZoneRefused: Run and Predict both refuse an
// unknown or non-IANA render zone with PULSE_TIMEZONE_UNKNOWN, before the
// target sees a header.
func TestConvertTimeZone_UnknownZoneRefused(t *testing.T) {
	t.Parallel()

	for _, tz := range []string{"Mars/Olympus_Mons", "+05:30", "EST"} {
		w := &collectWriter{}
		job := NewConvertJob(newMockReader(zoneColumns, repeatRows(zoneTuples, minSampleRows)), w)
		job.FS, job.TimeZone = afero.NewMemMapFs(), tz
		_, runErr := job.Run(context.Background())
		pjob := NewConvertJob(newMockReader(zoneColumns, repeatRows(zoneTuples, minSampleRows)), &collectWriter{})
		pjob.TimeZone = tz
		_, predErr := pjob.Predict(context.Background())
		for verb, err := range map[string]error{"Run": runErr, "Predict": predErr} {
			if ce := codedErr(t, err); ce.Code != errors.PULSE_TIMEZONE_UNKNOWN {
				t.Fatalf("tz %q %s: code = %s", tz, verb, ce.Code)
			}
		}
		if w.header != nil {
			t.Fatalf("tz %q: refusal reached the target", tz)
		}
	}
	pjob := NewConvertJob(newMockReader(zoneColumns, repeatRows(zoneTuples, minSampleRows)), &collectWriter{})
	pjob.TimeZone = "Asia/Kolkata"
	if _, err := pjob.Predict(context.Background()); err != nil {
		t.Fatalf("Predict refused a zone Run accepts: %v", err)
	}
}
