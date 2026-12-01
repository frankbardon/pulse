package cli

import (
	"context"
	"fmt"

	"github.com/frankbardon/pulse"
	perrors "github.com/frankbardon/pulse/errors"
	iio "github.com/frankbardon/pulse/internal/io"
	"github.com/frankbardon/pulse/internal/pathq"
	pio "github.com/frankbardon/pulse/io"
	"github.com/spf13/afero"
	cli "github.com/urfave/cli/v3"
)

// ConvertCommand returns the convert command.
func ConvertCommand() *cli.Command {
	return &cli.Command{
		Name:      "convert",
		Usage:     "Convert between tabular formats (auto-detects from extensions)",
		ArgsUsage: "INPUT OUTPUT",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "from", Usage: "Source format override (" + commaList(pio.Formats()) + ")"},
			&cli.StringFlag{Name: "to", Usage: "Target format override (" + commaList(pio.Formats()) + ")"},
			&cli.StringFlag{Name: "schema", Usage: "Schema JSON file path"},
			&cli.BoolFlag{Name: "ignore-extra", Usage: ignoreExtraFlagUsage},
			&cli.StringFlag{Name: "float", Value: "f64", Usage: floatFlagUsage},
			&cli.StringFlag{Name: "charset", Usage: charsetFlagUsage},
			&cli.StringFlag{Name: "spss-missing", Value: "auto", Usage: spssMissingFlagUsage},
			&cli.BoolFlag{Name: "ignore-sidecar", Usage: ignoreSidecarFlagUsage},
			&cli.BoolFlag{Name: "uncompressed", Usage: uncompressedFlagUsage},
			&cli.StringFlag{Name: "compression", Usage: compressionFlagUsage},
			&cli.BoolFlag{Name: "sanitize-names", Usage: sanitizeNamesFlagUsage},
			&cli.StringFlag{Name: "keep-pulse", Usage: "Also write intermediate .pulse file at this path"},
			&cli.BoolFlag{Name: "strict", Usage: "Treat dropped rows (PULSE_IMPORT_ROWS_DROPPED: rows the target refused, or rows the --keep-pulse import skipped), and a value the target cannot store exactly (PULSE_SPSS_INTEGER_INEXACT), as an error: the convert fails and writes no target or intermediate"},
			&cli.IntFlag{Name: "sample-rows", Value: 500, Usage: "Rows to sample for schema inference (min 50)"},
			&cli.BoolFlag{Name: "json", Usage: "Output the result as a JSON envelope"},
			&cli.StringSliceFlag{Name: "source-tz", Usage: sourceTZFlagUsage + ". A zoned naive value is written to the target as its UTC instant (…Z), or on the --tz zone's clock"},
			&cli.StringFlag{Name: "tz", Usage: exportTZFlagUsage},
			&cli.StringFlag{Name: "source-tz-field", Usage: sourceTZFieldFlagUsage},
			&cli.StringFlag{Name: "dst-policy", Value: "error", Usage: dstPolicyFlagUsage},
			&cli.StringFlag{Name: "zone-field", Usage: "Declare the --keep-pulse cohort's default per-row zone field (as 'import <format> --zone-field'); requires --keep-pulse — the target file carries no schema"},
			&cli.StringSliceFlag{Name: "labels", Usage: convertLabelsFlagUsage},
		},
		// A --source-tz col=Zone value is one flag even when the column
		// name carries a ','.
		DisableSliceFlagSeparator: true,
		Commands: []*cli.Command{
			convertPredictCmd(),
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			args := cmd.Args()
			if args.Len() < 2 {
				return fmt.Errorf("usage: pulse convert INPUT OUTPUT")
			}
			input := args.Get(0)
			output := args.Get(1)
			fromFmt := cmd.String("from")
			toFmt := cmd.String("to")
			schemaPath := cmd.String("schema")
			keepPulse := cmd.String("keep-pulse")
			sampleRows := int(cmd.Int("sample-rows"))
			jsonOut := cmd.Bool("json")

			if fromFmt == "" {
				fromFmt = pio.FormatFromPath(input).String()
			}
			if toFmt == "" {
				toFmt = pio.FormatFromPath(output).String()
			}
			if fromFmt == "" {
				msg := fmt.Sprintf("cannot detect source format from %s; use --from", pathq.Quote(input))
				if jsonOut {
					return writeErrorEnvelope(cmd.Writer, "CLI_ERROR", msg)
				}
				return fmt.Errorf("%s", msg)
			}
			if toFmt == "" {
				msg := fmt.Sprintf("cannot detect target format from %s; use --to", pathq.Quote(output))
				if jsonOut {
					return writeErrorEnvelope(cmd.Writer, "CLI_ERROR", msg)
				}
				return fmt.Errorf("%s", msg)
			}

			fs := afero.NewOsFs()

			reader, err := pio.NewReader(pio.Format(fromFmt), fs, input, pio.ReaderOptions{SPSS: pio.SPSSReaderOptions{Charset: cmd.String("charset"), MissingMode: pio.SPSSMissingMode(cmd.String("spss-missing"))}})
			if err != nil {
				if jsonOut {
					return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", err)
				}
				return err
			}

			writer, err := pio.NewWriter(pio.Format(toFmt), fs, output, writerOptionsFrom(cmd))
			if err != nil {
				if jsonOut {
					return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", err)
				}
				return err
			}

			// Same split as runExport: no Close on an error return
			// (that would emit a zero-row target), but a writer
			// holding an OS temp file still needs releasing. See
			// pio.DiscardableWriter.
			emitted := false
			defer func() {
				if !emitted {
					_ = iio.DiscardWriter(writer)
				}
			}()

			job := iio.NewConvertJob(reader, writer)
			job.FS = fs
			job.SampleRows = sampleRows
			job.KeepPulseAt = keepPulse
			job.IgnoreExtra = cmd.Bool("ignore-extra")
			job.FloatWidth = cmd.String("float")
			job.StrictRows = cmd.Bool("strict")
			if zerr := applyConvertZoneFlags(cmd, job); zerr != nil {
				if jsonOut {
					return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", zerr)
				}
				return zerr
			}

			if schemaPath != "" {
				schema, loadErr := iio.LoadSchemaFile(fs, schemaPath)
				if loadErr != nil {
					if jsonOut {
						return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", loadErr)
					}
					return loadErr
				}
				job.Schema = schema
			}

			var report *pio.ConvertReport
			if labelArgs := cmd.StringSlice("labels"); len(labelArgs) > 0 {
				// As the export leaves: bindings resolve against the
				// instance's label tables (PULSE_LABEL_TABLES_DIR loads at
				// newPulse), so the convert runs through the facade.
				p, perr := convertLabelsPulse(ctx, job, labelArgs)
				if perr != nil {
					if jsonOut {
						return writeCodedErrorEnvelope(cmd.Writer, "CLI_INPUT", perr)
					}
					return perr
				}
				report, err = p.Convert(ctx, job)
			} else {
				report, err = job.Run(ctx)
			}
			if err != nil {
				err = cliSourceZoneError(err)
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

			// The target's diagnostics are read AFTER Close, because a
			// writer that buffers and encodes at Close — which the `.sav`
			// writer does on this path — has raised none of them by the
			// time ConvertJob builds its report. See finishExport.
			warnings := append([]*perrors.CodedError(nil), report.SourceWarnings...)
			if twe, ok := writer.(pio.TargetWarningEmitter); ok {
				warnings = append(warnings, twe.Warnings()...)
			} else {
				warnings = append(warnings, report.TargetWarnings...)
			}
			// Width promotions of an inferred schema (import_widen.go)
			// are the import half's diagnostics; they ride the same list.
			warnings = append(warnings, report.WidthWarnings...)
			warnings = append(warnings, report.ZoneWarnings...)
			warnings = append(warnings, report.DroppedWarnings...)

			if jsonOut {
				return writeEnvelopeWithWarnings(cmd.Writer, report, warnings)
			}

			writeText(cmd.Writer, "Converted %d rows: %s -> %s\n", report.RowsConverted, input, output)
			writeSourceWarnings(cmd.Writer, warnings)
			return nil
		},
	}
}

func convertPredictCmd() *cli.Command {
	return &cli.Command{
		Name:      "predict",
		Usage:     "Validate a conversion without writing output",
		ArgsUsage: "INPUT OUTPUT",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "from", Usage: "Source format override (" + commaList(pio.Formats()) + ")"},
			&cli.StringFlag{Name: "to", Usage: "Target format override (" + commaList(pio.Formats()) + ")"},
			&cli.StringFlag{Name: "charset", Usage: charsetFlagUsage},
			&cli.StringFlag{Name: "spss-missing", Value: "auto", Usage: spssMissingFlagUsage},
			&cli.BoolFlag{Name: "ignore-sidecar", Usage: ignoreSidecarFlagUsage},
			&cli.BoolFlag{Name: "uncompressed", Usage: uncompressedFlagUsage},
			&cli.StringFlag{Name: "compression", Usage: compressionFlagUsage},
			&cli.BoolFlag{Name: "sanitize-names", Usage: sanitizeNamesFlagUsage},
			&cli.BoolFlag{Name: "json", Usage: "Output the result as a JSON envelope"},
			&cli.IntFlag{Name: "sample-rows", Value: 500, Usage: "Rows to sample for schema inference (min 50)"},
			&cli.StringSliceFlag{Name: "source-tz", Usage: sourceTZFlagUsage},
			&cli.StringFlag{Name: "source-tz-field", Usage: sourceTZFieldFlagUsage},
			&cli.StringFlag{Name: "dst-policy", Value: "error", Usage: dstPolicyFlagUsage},
			&cli.StringFlag{Name: "tz", Usage: exportTZFlagUsage},
			&cli.StringSliceFlag{Name: "labels", Usage: convertPredictLabelsFlagUsage},
		},
		DisableSliceFlagSeparator: true,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			args := cmd.Args()
			if args.Len() < 2 {
				return fmt.Errorf("usage: pulse convert predict INPUT OUTPUT")
			}
			input := args.Get(0)
			output := args.Get(1)
			fromFmt := cmd.String("from")
			toFmt := cmd.String("to")
			jsonOut := cmd.Bool("json")
			sampleRows := int(cmd.Int("sample-rows"))

			if fromFmt == "" {
				fromFmt = pio.FormatFromPath(input).String()
			}
			if toFmt == "" {
				toFmt = pio.FormatFromPath(output).String()
			}
			if fromFmt == "" {
				return fmt.Errorf("cannot detect source format from %s; use --from", pathq.Quote(input))
			}
			if toFmt == "" {
				return fmt.Errorf("cannot detect target format from %s; use --to", pathq.Quote(output))
			}

			fs := afero.NewOsFs()

			reader, err := pio.NewReader(pio.Format(fromFmt), fs, input, pio.ReaderOptions{SPSS: pio.SPSSReaderOptions{Charset: cmd.String("charset"), MissingMode: pio.SPSSMissingMode(cmd.String("spss-missing"))}})
			if err != nil {
				if jsonOut {
					return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", err)
				}
				return err
			}

			writer, err := pio.NewWriter(pio.Format(toFmt), fs, output, writerOptionsFrom(cmd))
			if err != nil {
				if jsonOut {
					return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", err)
				}
				return err
			}

			job := iio.NewConvertJob(reader, writer)
			job.FS = fs
			job.SampleRows = sampleRows
			if zerr := applyConvertZoneFlags(cmd, job); zerr != nil {
				if jsonOut {
					return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", zerr)
				}
				return zerr
			}

			var report *pio.PredictReport
			if labelArgs := cmd.StringSlice("labels"); len(labelArgs) > 0 {
				p, perr := convertLabelsPulse(ctx, job, labelArgs)
				if perr != nil {
					if jsonOut {
						return writeCodedErrorEnvelope(cmd.Writer, "CLI_INPUT", perr)
					}
					return perr
				}
				report, err = p.PredictConvert(ctx, job)
			} else {
				report, err = job.Predict(ctx)
			}
			if err != nil {
				err = cliSourceZoneError(err)
				if jsonOut {
					return writeCodedErrorEnvelope(cmd.Writer, "CLI_ERROR", err)
				}
				return err
			}

			if jsonOut {
				return writeEnvelopeWithWarnings(cmd.Writer, report, append(append([]*perrors.CodedError(nil), report.SourceWarnings...), report.ZoneWarnings...))
			}

			writeText(cmd.Writer, "Schema: %d fields\n", len(report.Schema.Fields))
			writeText(cmd.Writer, "Estimated rows: %d\n", report.EstimatedRows)
			writeSourceWarnings(cmd.Writer, report.SourceWarnings)
			writeSourceWarnings(cmd.Writer, report.ZoneWarnings)
			return nil
		},
	}
}

// convertLabelsFlagUsage is `pulse convert --labels`: the export leaves'
// binding, applied to the converted row stream.
var convertLabelsFlagUsage = "Label binding on a categorical or integer-coded u4/u8/u16/u32 field of the resolved schema: " + labelBindingGrammar + ". Repeatable. Labels the converted rows (every target, .sav included); refused before anything is written with the export's codes. Requires PULSE_LABEL_TABLES_DIR or programmatic table registration."

// convertPredictLabelsFlagUsage is `pulse convert predict --labels`.
var convertPredictLabelsFlagUsage = "Label binding to check, as 'pulse convert --labels' takes it: " + labelBindingGrammar + ". Repeatable. Predicts every label refusal the convert would raise (an unregistered table, an unknown field, a field bound twice, a field neither categorical nor integer-coded u4-u32, an integer field's non-decimal table key) with its own code. Requires PULSE_LABEL_TABLES_DIR or programmatic table registration."

// convertLabelsPulse parses the --labels bindings onto job and returns the
// facade instance whose label tables resolve them. A malformed binding is
// the caller's CLI_INPUT; an instance that cannot start returns its own
// coded error.
func convertLabelsPulse(ctx context.Context, job *iio.ConvertJob, labelArgs []string) (*pulse.Pulse, error) {
	bindings, err := parseLabelBindings(labelArgs)
	if err != nil {
		return nil, err
	}
	job.Labels = bindings
	return newPulse(ctx)
}
