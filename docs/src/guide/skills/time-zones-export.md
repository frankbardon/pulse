```yaml
name: time-zones-export
description: Rendering datetimes in a zone on the way out — export and convert --tz offset literals per format, the SPSS local wall clock and its fall-back-hour warning, and how a zoned file re-imports. Topical design; which zone a request reads in time-zones.
type: guide
kind: design
applies_to: process, predict
covers: [--tz, ExportJob.TimeZone, ConvertJob.TimeZone, export.formats.time_zone, local_offset, local_wall_clock, PULSE_SPSS_WALL_CLOCK_AMBIGUOUS]
requires: [capability:export]
```

# Export in a zone

Storage stays UTC; a zone on the way out changes only how a `datetime` is WRITTEN. `date` columns are calendar days and never move. Names are `UTC` or an IANA `Area/Location` (no `±HH:MM`, abbreviation or `Local`: `PULSE_TIMEZONE_UNKNOWN`, from predict too). Absent, `UTC` or a UTC-equivalent zone (`Etc/UTC`) is byte-identical to a zone-free export.

## Offset literals (text, Arrow, Parquet)

`export --tz Zone` (`io.ExportJob.TimeZone`) renders each `datetime` with its local offset (`2024-03-10T08:00:00+05:30`); the stored instant is unchanged, and re-importing the literal recovers it exactly, a fall-back hour's two readings told apart by offset. An instant whose historical offset is not a whole minute keeps the `…Z` form. Manifest `export.formats[].time_zone`: `local_offset`.

## Convert

`convert --tz Zone` (`io.ConvertJob.TimeZone`, `convert predict` too) renders the export half the same way. Convert is a TEXT pass, so each present `datetime` cell is read back to an instant: naive = UTC unless `--source-tz` names its zone (`--source-tz` fixes the instant, `--tz` picks the rendering), `Z` / offset = its own instant, a cell no layout accepts passes through unchanged. `--keep-pulse` stays canonical UTC. One zone only (per-row zone columns are not a `--tz` concern). A `.sav` target takes the zone through `ConvertSource.TimeZone`: the wall clock below.

## SPSS: the local wall clock

A `.sav` DATETIME is a naive second count with no offset slot, so `export spss --tz Zone` writes each instant's LOCAL wall-clock reading (`2026-07-01T17:30:00` under `Asia/Kolkata` for `12:00Z`); manifest label `local_wall_clock`, distinct from the lossless `local_offset`. The zone is recorded nowhere (not the file, not the sidecar): re-import names it, `import spss --source-tz Zone`.

A fall-back hour reads the same for its two instants, so a value in it warns `PULSE_SPSS_WALL_CLOCK_AMBIGUOUS` once per variable (`cohort_field`, `count`, `first_row`, `tz`) and is written anyway: never a refusal, not even under `--strict`, and predict (which reads no record) does not raise it. Re-importing that hour needs `--dst-policy earlier|later` (the default `error` refuses `PULSE_IMPORT_DST_AMBIGUOUS`), which reads every value in it as ONE of the two instants. To keep every instant exact, export a text format.

## See

[`time-zones`](time-zones.md), [`import-source-zones`](import-source-zones.md), [`session-format-flags`](session-format-flags.md), [`spss-export`](spss-export.md), [`type-datetime`](type-datetime.md).
