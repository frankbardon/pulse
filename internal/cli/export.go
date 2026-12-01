package cli

import (
	"context"
	"fmt"
	"strings"

	perrors "github.com/frankbardon/pulse/errors"
	iio "github.com/frankbardon/pulse/internal/io"
	pio "github.com/frankbardon/pulse/io"
	"github.com/frankbardon/pulse/types"
	"github.com/spf13/afero"
	cli "github.com/urfave/cli/v3"
)

// exportFlags returns the common flags for all export format subcommands,
// built fresh per call: a *cli.Flag carries its parsed value, so two
// command trees built in one process (parallel tests) must not share
// one.
func exportFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: "input", Aliases: []string{"i"}, Usage: "Input .pulse cohort file path", Required: true},
		&cli.StringFlag{Name: "output", Aliases: []string{"o"}, Usage: "Path of the exported file to write (host OS path)", Required: true},
		&cli.StringSliceFlag{Name: "include", Usage: "Export only the named source-schema field. Repeatable; omit to export every field. Output order always follows the source schema, not flag order."},
		&cli.StringSliceFlag{Name: "labels", Usage: "Label binding on a categorical or integer-coded u4/u8/u16/u32 field: " + labelBindingGrammar + ". Repeatable. An integer field's table is keyed by its values' decimal spellings (else PULSE_LABEL_KEY_INVALID); any other type is PULSE_LABEL_FIELD_NOT_CATEGORICAL. Requires PULSE_LABEL_TABLES_DIR or programmatic table registration."},
		&cli.StringFlag{Name: "tz", Usage: exportTZFlagUsage},
		&cli.StringFlag{Name: "overlays", Usage: exportOverlaysFlagUsage},
		&cli.BoolFlag{Name: "json", Usage: "Output the result as a JSON envelope"},
	}
}

// predictLabelsFlagUsage is `export predict --labels`: the export leaves'
// binding syntax, checked rather than applied.
var predictLabelsFlagUsage = "Categorical label binding to check, as the export leaves take it: " + labelBindingGrammar + ". Repeatable. Predicts every export's label refusals (a field neither categorical nor integer-coded u4-u32, an integer field's non-decimal table key, an unregistered table) and, with --format spss, the .sav value-label ones too (unknown field, a field bound twice, a binding beside the SPSS metadata sidecar), with the export's own codes. Requires PULSE_LABEL_TABLES_DIR or programmatic table registration."

// exportTZFlagUsage is shared by the export leaves and `export predict`.
const exportTZFlagUsage = "Render datetime columns on this IANA zone's wall clock with its offset (e.g. Asia/Kolkata -> 2026-03-29T08:00:00+05:30) instead of UTC ...Z. Re-imports to the same instants; date columns never move. Omit, or UTC, for byte-identical UTC output. spss writes the naive local wall clock (a .sav DATETIME has no offset): re-import with --source-tz Zone; a fall-back hour warns PULSE_SPSS_WALL_CLOCK_AMBIGUOUS."

// The `.sav` writer's flags, each mapping onto one
// spss.WriterOptions field. The usage strings are constants so the
// wording cannot drift between the export leaf and the convert leaf,
// which is the other place a `.sav` can be the target.
const (
	ignoreSidecarFlagUsage = "Do not read the SPSS metadata sidecar beside the source cohort; synthesise the .sav dictionary from the .pulse schema alone. Suppresses the READ, not merely the staleness verdict — an unreadable sidecar cannot block the export either. Cannot round-trip a cohort whose derived set_* column is still present (see the docs)."

	uncompressedFlagUsage = "Write the .sav data section as flat 8-byte elements instead of SPSS's bytecode compression — the older alias for --compression none, which wins over it when both are given. Both encodings are losslessly equivalent; bytecode is the default because it is what SPSS's own SAVE writes."

	compressionFlagUsage = "Data-section encoding of the written .sav: none, bytecode or zsav (zlib blocks, magic $FL3, what SPSS 21+ writes into a .zsav). Default: zsav when the output path ends in .zsav, else bytecode (--uncompressed means none). An explicit value wins over both. All three carry identical case data."

	writeCharsetFlagUsage = "Character encoding the emitted .sav is written in, and declared as, e.g. windows-1252 or utf-8. Default: the charset the SOURCE declared, or UTF-8 for a cohort with no SPSS provenance. Set it when the cohort now holds text the source's codepage cannot express."

	sanitizeNamesFlagUsage = "Rewrite cohort field names that cannot be SPSS variable names (a space, bracket, hyphen or leading digit) instead of refusing the export. Every rename is reported as a PULSE_SPSS_NAME_SANITIZED warning. Only affects a synthesised dictionary — names from a sidecar came from SPSS and are already legal."

	exportStrictFlagUsage = "Treat a value the .sav cannot store exactly (PULSE_SPSS_INTEGER_INEXACT: a u64 past 2^53, which no SPSS double holds) as an error: the export fails and writes no .sav. The CLI spelling of Options.Strict / ExportJob.Strict; without it the value is written as the nearest double and warned."
)

// ExportCommand returns the export command group.
func ExportCommand() *cli.Command {
	return &cli.Command{
		Name:  "export",
		Usage: "Export .pulse file to tabular format",
		Commands: []*cli.Command{
			exportFormatCmd("csv"),
			exportFormatCmd("tsv"),
			exportFormatCmd("ndjson"),
			exportFormatCmd("jsonarray"),
			exportFormatCmd("parquet"),
			exportFormatCmd("arrow"),
			exportFormatCmd("excel"),
			exportSPSSCmd(),
			exportTransferCmd(),
			exportPredictCmd(),
		},
	}
}

func exportFormatCmd(format string) *cli.Command {
	return &cli.Command{
		Name:  format,
		Usage: fmt.Sprintf("Export .pulse to %s format", format),
		Flags: exportFlags(),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return runExport(ctx, cmd, format)
		},
	}
}

// withExportFlags returns the common export flags plus the format-specific
// extras, as a fresh slice.
func withExportFlags(extra ...cli.Flag) []cli.Flag {
	base := exportFlags()
	flags := make([]cli.Flag, 0, len(base)+len(extra))
	flags = append(flags, base...)
	return append(flags, extra...)
}

// exportSPSSCmd is `pulse export spss`. It carries the write-side
// knobs for the same reason `pulse import spss` carries --charset: the
// format asks questions the cohort cannot always answer for itself.
func exportSPSSCmd() *cli.Command {
	return &cli.Command{
		Name:  "spss",
		Usage: "Export .pulse to SPSS .sav format",
		Flags: withExportFlags(
			&cli.BoolFlag{Name: "ignore-sidecar", Usage: ignoreSidecarFlagUsage},
			&cli.BoolFlag{Name: "uncompressed", Usage: uncompressedFlagUsage},
			&cli.StringFlag{Name: "compression", Usage: compressionFlagUsage},
			&cli.StringFlag{Name: "charset", Usage: writeCharsetFlagUsage},
			&cli.BoolFlag{Name: "sanitize-names", Usage: sanitizeNamesFlagUsage},
			&cli.BoolFlag{Name: "strict", Usage: exportStrictFlagUsage},
		),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return runExport(ctx, cmd, "spss")
		},
	}
}

// writerOptionsFrom lifts the per-format writer knobs off whichever leaf
// is running. A leaf that does not declare a flag reads it as the zero
// value, which is the same as not setting the option, so one helper
// serves every leaf — mirroring readerOptionsFrom on the import side.
func writerOptionsFrom(cmd *cli.Command) pio.WriterOptions {
	return pio.WriterOptions{
		SPSS: pio.SPSSWriterOptions{
			IgnoreSidecar: cmd.Bool("ignore-sidecar"),
			Uncompressed:  cmd.Bool("uncompressed"),
			Compression:   pio.SPSSCompression(cmd.String("compression")),
			Charset:       cmd.String("charset"),
			SanitizeNames: cmd.Bool("sanitize-names"),
		},
	}
}

func runExport(ctx context.Context, cmd *cli.Command, format string) error {
	input := cmd.String("input")
	output := cmd.String("output")
	labelArgs := cmd.StringSlice("labels")
	includes := cmd.StringSlice("include")
	jsonOut := cmd.Bool("json")

	fs := afero.NewOsFs()

	// --overlays: executed layers from a saved result, read before the
	// target opens so a bad file writes nothing.
	var overlays []*types.OverlayLayer
	if path := cmd.String("overlays"); path != "" {
		layers, err := loadOverlayLayers(fs, path)
		if err != nil {
			if jsonOut {
				return writeCodedErrorEnvelope(cmd.Writer, "CLI_INPUT", err)
			}
			return err
		}
		overlays = layers
	}

	writer, err := pio.NewWriter(pio.Format(format), fs, output, writerOptionsFrom(cmd))
	if err != nil {
		if jsonOut {
			return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", err)
		}
		return err
	}

	// The leaves do NOT Close the writer on an error return — every
	// adapter emits its file exactly once inside Close, so skipping it
	// writes nothing, while a close-on-error would put a zero-row target
	// next to a hard error. That is a DATA decision and it stands
	// (TestExportTargets_EmitNothingBeforeClose).
	//
	// Resources are the separate question. A writer holding an OS temp
	// file (internal/io/excel's excelize StreamWriter spills past 16 MiB) still
	// needs releasing on that path, so every error return below runs
	// iio.DiscardWriter — release, never emit. emitted is flipped
	// immediately before the Close that owns the output.
	emitted := false
	defer func() {
		if !emitted {
			_ = iio.DiscardWriter(writer)
		}
	}()

	job := pio.NewExportJob(input, writer)
	job.FS = fs
	job.Includes = includes
	job.TimeZone = cmd.String("tz")
	job.Overlays = overlays
	// Only the spss leaf declares --strict; every other leaf reads false.
	job.Strict = cmd.Bool("strict")

	if len(labelArgs) > 0 {
		bindings, perr := parseLabelBindings(labelArgs)
		if perr != nil {
			if jsonOut {
				return writeCodedErrorEnvelope(cmd.Writer, "CLI_INPUT", perr)
			}
			return perr
		}
		job.Labels = bindings
		// Route through the pulse facade so the resolver is built
		// from the Service's registered LabelTables (the env-var
		// loader runs at newPulse).
		p, perr := newPulse(ctx)
		if perr != nil {
			if jsonOut {
				return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", perr)
			}
			return perr
		}
		report, perr := p.Export(ctx, job)
		if perr != nil {
			if jsonOut {
				return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", perr)
			}
			return perr
		}
		emitted = true
		if err := writer.Close(); err != nil {
			if jsonOut {
				return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", err)
			}
			return err
		}
		return finishExport(cmd, writer, report, output, jsonOut)
	}

	report, err := job.Run(ctx)
	if err != nil {
		if jsonOut {
			return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", err)
		}
		return err
	}

	emitted = true
	if err := writer.Close(); err != nil {
		if jsonOut {
			return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", err)
		}
		return err
	}

	return finishExport(cmd, writer, report, output, jsonOut)
}

// finishExport emits the export result, lifting the target adapter's
// coded diagnostics onto the envelope's `warnings` array (or onto the
// text output) the way the import leaves already lift a source
// adapter's.
//
// It re-reads the warnings AFTER Close rather than trusting
// report.TargetWarnings, and that is load-bearing: a writer that
// buffers and encodes at Close — which the `.sav` writer does on the
// convert-style row path — has raised none of its diagnostics by the
// time the job builds its report. Reading again after Close is the only
// point at which the set is complete. pio.TargetWarningEmitter is a
// pure accessor, so asking twice cannot double the set.
func finishExport(cmd *cli.Command, writer pio.Writer, report *pio.ExportReport, output string, jsonOut bool) error {
	warnings := report.TargetWarnings
	if twe, ok := writer.(pio.TargetWarningEmitter); ok {
		warnings = twe.Warnings()
	}
	warnings = append(append([]*perrors.CodedError(nil), warnings...), report.OverlayWarnings...)

	if jsonOut {
		return writeEnvelopeWithWarnings(cmd.Writer, report, warnings)
	}
	writeText(cmd.Writer, "Exported %d rows to %s\n", report.RowsExported, output)
	if len(report.RowErrors) > 0 {
		writeText(cmd.Writer, "Warnings: %d row errors\n", len(report.RowErrors))
	}
	writeSourceWarnings(cmd.Writer, warnings)
	return nil
}

// predictTargetPath is the path the throwaway predict writer is pointed at.
//
// It is never created. The writer is built on a MemMapFs that lives inside
// the action and is never Closed, so no adapter's bytes reach any filesystem
// — which is the whole point: `predict` must not leave an output file behind,
// and the leaf declares no --output for it to leave one at.
const predictTargetPath = "predict.out"

// exportPredictCmd is `pulse export predict`.
//
// It reads --format so the prediction can be made against the TARGET the
// export will actually use. Before E6-S1 the flag was declared and never
// read: the leaf built an ExportJob with no Target at all and answered from
// the source schema alone. That was harmless while every writer was
// infallible at the target boundary — the text adapters stringify anything —
// but the `.sav` writer can refuse, so predict was saying yes to exports that
// then failed.
//
// Without --format the behaviour is unchanged and deliberately so: with no
// target there is nothing to validate against, and the text output says as
// much rather than implying a check that did not happen.
//
// The `.sav` write knobs are mounted here for the same reason
// `pulse convert predict` carries them — the answer depends on them.
// --sanitize-names in particular turns a PULSE_SPSS_NAME_INVALID refusal into
// a warning, so a predict that could not be told about it would refuse an
// export that would have succeeded.
func exportPredictCmd() *cli.Command {
	return &cli.Command{
		Name:  "predict",
		Usage: "Validate an export without writing output",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "input", Aliases: []string{"i"}, Usage: "Input .pulse cohort file path", Required: true},
			&cli.StringFlag{Name: "format", Aliases: []string{"f"}, Usage: "Output format to validate against (" + commaList(pio.Formats()) + "). Omit to validate the source cohort only, with no target-format check."},
			&cli.BoolFlag{Name: "ignore-sidecar", Usage: ignoreSidecarFlagUsage},
			&cli.BoolFlag{Name: "uncompressed", Usage: uncompressedFlagUsage},
			&cli.StringFlag{Name: "compression", Usage: compressionFlagUsage},
			&cli.StringFlag{Name: "charset", Usage: writeCharsetFlagUsage},
			&cli.BoolFlag{Name: "sanitize-names", Usage: sanitizeNamesFlagUsage},
			&cli.StringFlag{Name: "tz", Usage: exportTZFlagUsage},
			&cli.StringSliceFlag{Name: "labels", Usage: predictLabelsFlagUsage},
			&cli.BoolFlag{Name: "json", Usage: "Output the result as a JSON envelope"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			input := cmd.String("input")
			format := cmd.String("format")
			jsonOut := cmd.Bool("json")
			labelArgs := cmd.StringSlice("labels")

			fs := afero.NewOsFs()

			job := &pio.ExportJob{
				Source:   input,
				FS:       fs,
				TimeZone: cmd.String("tz"),
			}

			// The target writer exists only to be asked a question. It is
			// built against a filesystem that dies with this call and is
			// never Closed, so nothing it might emit can land anywhere.
			if format != "" {
				writer, err := pio.NewWriter(pio.Format(format), afero.NewMemMapFs(), predictTargetPath, writerOptionsFrom(cmd))
				if err != nil {
					if jsonOut {
						return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", err)
					}
					return err
				}
				job.Target = writer
			}

			var report *pio.PredictReport
			var err error
			if len(labelArgs) > 0 {
				// As the export leaf: the bindings resolve against the
				// instance's label tables, through the facade, so predict
				// raises every label refusal the export would.
				bindings, perr := parseLabelBindings(labelArgs)
				if perr != nil {
					if jsonOut {
						return writeCodedErrorEnvelope(cmd.Writer, "CLI_INPUT", perr)
					}
					return perr
				}
				job.Labels = bindings
				p, perr := newPulse(ctx)
				if perr != nil {
					if jsonOut {
						return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", perr)
					}
					return perr
				}
				report, err = p.PredictExport(ctx, job)
			} else {
				report, err = job.Predict(ctx)
			}
			if err != nil {
				if jsonOut {
					return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", err)
				}
				return err
			}

			if jsonOut {
				return writeEnvelopeWithWarnings(cmd.Writer, report, report.TargetWarnings)
			}

			writeText(cmd.Writer, "Schema: %d fields\n", len(report.Schema.Fields))
			writeText(cmd.Writer, "Estimated rows: %d\n", report.EstimatedRows)
			if format == "" {
				writeText(cmd.Writer, "Target: not checked (pass --format to validate against the format you will export to)\n")
			} else {
				writeText(cmd.Writer, "Target format: %s\n", format)
			}
			if len(report.Columns) > 0 {
				// A vector field is one column for a native-list target
				// and dim expanded columns for every other row writer.
				writeText(cmd.Writer, "Columns: %d (%s)\n", len(report.Columns), strings.Join(report.Columns, ", "))
			}
			writeSourceWarnings(cmd.Writer, report.TargetWarnings)
			return nil
		},
	}
}
