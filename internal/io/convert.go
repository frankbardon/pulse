package io

import (
	"context"
	stderrors "errors"
	"fmt"
	"strings"

	"github.com/frankbardon/pulse/encoding"
	perrors "github.com/frankbardon/pulse/errors"
	"github.com/spf13/afero"
)

// Run executes the convert job, streaming from source to target.
// If KeepPulseAt is set, also writes an intermediate .pulse file.
//
// Total failure is an ERROR, not a zero-row report, exactly as on
// ImportJob.Run and ExportJob.Run. If the pass reads at least one row and
// converts none of them, Run returns a nil report and a coded error —
// PULSE_EXPORT_ROW_ERROR, since every RowError convert can record comes
// from Target.WriteRow, or the first row error's own code when it carries
// one — with rows_read, rows_failed, first_row and first_error in details,
// and no KeepPulseAt intermediate is written. Partial conversion is
// unchanged: some rows out, some on ConvertReport.RowErrors, nil error. A
// source with no data rows converts to an empty target and is a success.
// See totalRowFailure.
//
// A categorical dictionary that OVERFLOWS its rung is the other refusal
// — for a DECLARED schema (an explicit ConvertJob.Schema or a
// SchemaAwareReader source's). It is a capacity violation rather than a
// row condition — past the limit every further unseen category is lost
// for the rest of the file — so Run stops at the offending cell with
// PULSE_IMPORT_CATEGORICAL_OVERFLOW (row / column / type / max_entries /
// value in details), before any KeepPulseAt intermediate is written.
// ImportJob fails the same condition under the same code.
//
// An INFERRED schema is promoted instead, by the import's own rule
// (convertOrWiden, import_widen.go): a categorical past its rung, an
// integer past its width and an f32 past its range move to the narrowest
// type that holds the value, ConvertReport.Schema carries the final
// types, ConvertReport.WidthWarnings one PULSE_IMPORT_WIDTH_PROMOTED per
// field, and a KeepPulseAt intermediate is imported at those types — the
// cohort a plain import of the source writes. A set past its rung
// promotes the same way (internSetOrWiden), with the token delimiter
// inference found. Only a categorical past categorical_u32 still
// refuses. Convert passes cell TEXT through, so a
// promotion never changes what the target receives.
func (j *ConvertJob) Run(ctx context.Context) (*ConvertReport, error) {
	// Refused before the source is read, exactly as ImportJob refuses it.
	if _, err := ResolveFloatWidth(j.FloatWidth); err != nil {
		return nil, err
	}
	// The render zone, refused before the source is read as an export
	// refuses it. nil is the canonical text path, byte for byte.
	outZone, err := exportZone(j.TimeZone)
	if err != nil {
		return nil, err
	}
	schema := j.Schema
	var inferWarnings []InferenceWarning
	var setDelims map[string]string

	// A SchemaAwareReader source hands over an authoritative schema — the
	// source's own dictionary, not a guess — and convert adopts it before
	// inference is even considered, exactly as ImportJob.Run does. Without
	// this, `pulse convert survey.sav out.csv` would re-infer every column
	// type from the cell text the reader renders and throw the source
	// dictionary away, which is the precise fidelity loss SchemaAwareReader
	// exists to prevent. An explicit ConvertJob.Schema still wins outright:
	// the caller is the most specific instruction.
	authoritative := false
	if schema == nil {
		src, err := j.sourceSchema()
		if err != nil {
			return nil, err
		}
		if src != nil {
			schema = src
			authoritative = true
		}
	}

	// When convert INFERS the schema, the intermediate .pulse re-import must
	// inherit the same out-of-sample null tolerance (promote-on-null) — the
	// schema handed to importJob is a guess, not a user contract. An
	// authoritative schema is not inference-originated, so it never promotes:
	// a null in a field the source declares non-nullable stays a row error.
	inferredSchema := !authoritative && j.Schema == nil
	// Source-declared widths pin their columns, as on import (import_pins.go).
	var pins map[string]encoding.Field
	if inferredSchema {
		var err error
		if pins, err = declaredPins(j.Source); err != nil {
			return nil, err
		}
	}

	// A caller-authored schema is matched to the source's columns by
	// NAME, on a copy — the resolver ImportJob runs (explicit_schema.go).
	if j.Schema != nil {
		resolved, err := resolveExplicitSchema(j.Source, j.Schema, j.IgnoreExtra)
		if err != nil {
			return nil, err
		}
		schema = resolved
	}

	if err := refuseConvertVectors(schema); err != nil {
		return nil, err
	}

	// Infer schema if not provided.
	if schema == nil {
		rr, ok := j.Source.(ResetReader)
		if !ok {
			return nil, fmt.Errorf("schema inference requires a ResetReader source")
		}
		var err error
		schema, inferWarnings, setDelims, err = j.inferSchema(pins)
		if err != nil {
			return nil, err
		}
		if err := rr.Reset(); err != nil {
			return nil, fmt.Errorf("resetting reader after inference: %w", err)
		}
		if _, err := j.Source.ReadHeader(); err != nil {
			return nil, err
		}
	}
	_ = inferWarnings
	// The token delimiter of each inferred set column, read as the import
	// reads it (ImportJob.setDelimiterFor): the row loop interns with it
	// and the KeepPulseAt intermediate inherits it.
	delimFor := (&ImportJob{SetDelimiters: setDelims}).setDelimiterFor

	// widenable marks the fields the row pass may promote past their
	// sample-inferred width — every field of an inferred schema, none of
	// a declared one. See import_widen.go.
	widenable := widenableFields(schema, inferredSchema, nil, pins)
	var widened []widening

	// Source-zone options are judged against the resolved schema before
	// the target sees a header, exactly as ImportJob.Run judges them.
	zones, err := j.zoneJob().resolveSourceZones(schema)
	if err != nil {
		return nil, err
	}
	// So is the declared default zone field: it needs a cohort to ride
	// (KeepPulseAt) and a categorical field to name.
	if err := j.checkZoneField(schema); err != nil {
		return nil, err
	}

	// Build dictionaries for categorical fields, and for the set fields
	// whose rung the row loop tracks (convertTracksWidth).
	dicts := make(map[int]*encoding.Dictionary)
	for i := range schema.Fields {
		if schema.Fields[i].Type.IsCategorical() || schema.Fields[i].Type.IsSet() && widenable[i] {
			if schema.Fields[i].Dictionary == nil {
				schema.Fields[i].Dictionary = encoding.NewDictionary()
			}
			dicts[i] = schema.Fields[i].Dictionary
		}
	}

	includeMask, err := resolveIncludeMask(schema, j.Includes)
	if err != nil {
		return nil, err
	}

	// A label binding convert could never apply is refused against the
	// resolved schema before the target sees a header, with the row
	// export's rules and codes (Predict makes the same call).
	if err := checkRowLabelBindings("convert", schema, j.Labels, j.LabelResolver, widenable); err != nil {
		return nil, err
	}

	augmentInsertAfter, _, replaceFields := planLabelColumns(schema, j.LabelResolver, includeMask)

	// Hand the SOURCE's declared facts to a target that rebuilds a cohort
	// from the row stream (internal/io/spss's `.sav` writer). Must happen BEFORE
	// WriteHeader, like every other push-shaped optional interface, and
	// only when the rows about to be emitted are faithful to the schema.
	// See ConvertSource for what a recipient is then entitled to assume.
	j.offerConvertSource(schema, !inferredSchema, includeMask, augmentInsertAfter, replaceFields, zoneName(outZone))

	// Hand Response.Overlays to overlay-aware writers so the export
	// half embeds the layers in the format-native sidecar. Same tri-
	// state semantics as ExportJob.Run — *false opts out, nil / *true
	// emits when Overlays carry layers. Must happen BEFORE WriteHeader
	// so the writer's lazily-built schema includes the overlay column.
	if shouldEmitOverlays(j.IncludeOverlays) && len(j.Overlays) > 0 {
		if oaw, ok := j.Target.(OverlayAwareWriter); ok {
			oaw.SetOverlays(j.Overlays)
		}
	}

	// Write header to target. Projection drops excluded fields from
	// the output header; the intermediate .pulse file (when
	// KeepPulseAt is set) still carries the full schema below.
	columns := make([]string, 0, len(schema.Fields))
	for i, f := range schema.Fields {
		if !includeMask[i] {
			continue
		}
		columns = append(columns, f.Name)
		if augmentInsertAfter[i] {
			columns = append(columns, f.Name+"_label")
		}
	}
	if err := j.Target.WriteHeader(columns); err != nil {
		return nil, err
	}

	// Stream rows: read from source, convert, write to target.
	var rowErrors []RowError
	converted := 0
	rowNum := 0

	// If KeepPulseAt is set, also import to a pulse file.
	var importJob *ImportJob
	if j.KeepPulseAt != "" {
		fs := j.FS
		if fs == nil {
			fs = afero.NewMemMapFs()
		}
		// We will write the pulse file after streaming.
		importJob = &ImportJob{
			Source:         nil, // not used directly
			Target:         j.KeepPulseAt,
			Schema:         schema,
			SampleRows:     j.SampleRows,
			SetDelimiters:  setDelims,
			FS:             fs,
			InferredSchema: inferredSchema,
			IgnoreExtra:    j.IgnoreExtra,
			SourceTZ:       j.SourceTZ,
			ColumnSourceTZ: j.ColumnSourceTZ,
			SourceTZField:  j.SourceTZField,
			DSTPolicy:      j.DSTPolicy,
			StrictRows:     j.StrictRows,
			ZoneField:      j.ZoneField,
		}
	}

	// Collect rows for potential pulse output.
	type convertedRow struct {
		values []any
	}
	var allRows []convertedRow

	err = j.Source.ReadRows(ctx, func(row []string) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		rowNum++

		values := make([]any, len(schema.Fields))
		zones.beginRow(row)
		for i, f := range schema.Fields {
			colIdx := f.CsvColumnIdx
			var raw string
			if colIdx < len(row) {
				raw = strings.TrimSpace(row[colIdx])
			}

			values[i] = raw
			if zones.zoned(i) && !isNullToken(raw) {
				// A naive literal leaves as the UTC instant the source
				// zone names; a DST refusal stops the convert, before any
				// KeepPulseAt intermediate, as it stops an import.
				txt, zerr := zones.render(i, raw, f.Name, rowNum, outZone)
				if zerr != nil {
					if isZoneRowError(zerr) {
						// The row's zone cannot be resolved: drop the row
						// before the target (and the intermediate) rather
						// than hand a naive literal through as UTC.
						rowErrors = append(rowErrors, RowError{Row: rowNum, Err: zerr})
						return nil
					}
					return zerr
				}
				values[i] = txt
				continue
			}
			if outZone != nil && f.Type == encoding.FieldTypeDateTime && !isNullToken(raw) {
				values[i] = renderConvertZone(raw, outZone)
				continue
			}
			if !convertTracksWidth(f.Type, widenable[i]) || isNullToken(raw) {
				continue
			}
			// The import half's per-cell decision, shared with
			// ImportJob (convertOrWiden): a categorical is interned in
			// its dictionary, and an inferred field whose value
			// outgrows its sample-inferred width is promoted. The cell
			// TEXT is what the target receives either way.
			var steps []widening
			var cerr error
			if f.Type.IsSet() {
				// The set arm: tokens interned in the import's order, a
				// rung they outgrow promoted. A set past set_u256 passes
				// its text through; the intermediate drops the row, as an
				// import does.
				_, steps, cerr = internSetOrWiden(schema, i, raw, dicts[i], delimFor(f.Name), widenable[i], rowNum)
			} else {
				_, steps, cerr = convertOrWiden(schema, i, raw, dicts[i], DefaultSetDelimiter, widenable[i], rowNum, nil)
			}
			widened = append(widened, steps...)
			if cerr == nil || !f.Type.IsCategorical() {
				// A number that does not convert at all is passed
				// through as text, as it always has been.
				continue
			}
			// A full dictionary no promotion can relieve is a
			// CAPACITY violation, not a per-row data condition: once
			// the rung is at its limit every further unseen category
			// is lost for the REST of the file. Discarding this error
			// made the convert report success while ConvertReport.
			// Schema carried a short dictionary, and — with
			// KeepPulseAt set — the intermediate re-import hit the
			// same wall per row and dropped those rows from the
			// cohort with its report discarded below.
			//
			// Refusing here, inside the read loop, also keeps the
			// KeepPulseAt ordering the total-row-failure check
			// documents: no intermediate cohort is written under a
			// command that errored.
			//
			// The code is AddWithLimit's own
			// PULSE_IMPORT_CATEGORICAL_OVERFLOW, by provenance: the
			// overflow happens on convert's IMPORT half, reading the
			// source, and ImportJob already fails the same condition
			// under the same code.
			ft := schema.Fields[i].Type
			return perrors.NewCodedErrorWithDetails(
				perrors.PULSE_IMPORT_CATEGORICAL_OVERFLOW,
				fmt.Sprintf("row %d, column %q: %v", rowNum, f.Name, cerr),
				map[string]any{
					"row":         rowNum,
					"column":      f.Name,
					"type":        ft.String(),
					"max_entries": ft.MaxCategoricalEntries(),
					"value":       raw,
				},
			)
		}

		out := applyExportLabels(values, schema, j.LabelResolver, augmentInsertAfter, replaceFields, includeMask)
		if err := j.Target.WriteRow(out); err != nil {
			rowErrors = append(rowErrors, RowError{Row: rowNum, Err: err})
		} else {
			converted++
		}

		if importJob != nil {
			// Persist the *pre-label* values so the intermediate .pulse
			// file mirrors source semantics; label translation is an
			// output-time overlay, not an on-disk schema change.
			allRows = append(allRows, convertedRow{values: values})
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	// A pass that read rows and converted none of them is total failure,
	// not an empty convert. Refuse BEFORE the KeepPulseAt intermediate is
	// written: that re-import reads the SOURCE rather than the converted
	// rows, so a target-side total failure would otherwise leave a
	// perfectly good cohort on disk under a command that errored.
	//
	// The fallback code is PULSE_EXPORT_ROW_ERROR, by provenance. Convert's
	// row loop hands raw cell text through and never objects to it; every
	// uncoded RowError it can record comes from Target.WriteRow. Naming the
	// import code here would point the caller at a source that said
	// nothing. (A SourceTZField row whose zone cannot be resolved is the
	// one source-side row error, and it is coded, so it names itself.)
	if failure := totalRowFailure("convert", converted, rowNum, rowErrors, perrors.PULSE_EXPORT_ROW_ERROR); failure != nil {
		return nil, failure
	}
	// Rows the per-row source zone could not read never reached the
	// target; they are a drop of their own (stage source).
	var sourceErrs, targetErrs []RowError
	for _, re := range rowErrors {
		if isZoneRowError(re.Err) {
			sourceErrs = append(sourceErrs, re)
		} else {
			targetErrs = append(targetErrs, re)
		}
	}
	sourceDropped := rowsDropped(converted, sourceErrs, DroppedStageSource)
	if err := strictRowsDropped(j.StrictRows, sourceDropped); err != nil {
		return nil, err
	}
	targetDropped := rowsDropped(converted, targetErrs, DroppedStageTarget)
	if err := strictRowsDropped(j.StrictRows, targetDropped); err != nil {
		return nil, err
	}

	// A promoted width moved every later field's offset. The KeepPulseAt
	// intermediate is imported at the promoted types (the same schema
	// object), so it widens nothing itself and is the cohort a plain
	// import of the source writes.
	if len(widened) > 0 {
		relayoutOffsets(schema)
	}

	// The declared zone field's dictionary — every entry the row loop
	// interned — is judged before the intermediate is written, with the
	// rule the intermediate's write applies (Predict probes the same
	// entries).
	if j.ZoneField != "" {
		if err := zoneFieldRefusal(withZoneField(schema, j.ZoneField).ValidateZoneField()); err != nil {
			return nil, err
		}
	}

	// Write intermediate pulse file if requested. Its rows are the
	// SOURCE's, imported under the convert's schema, so it can skip rows
	// the text pass carried through; that is a drop of its own.
	var keepDropped *perrors.CodedError
	if importJob != nil && j.KeepPulseAt != "" {
		rr, ok := j.Source.(ResetReader)
		if ok {
			if err := rr.Reset(); err == nil {
				importJob.Source = j.Source
				ir, err := importJob.Run(ctx)
				if err != nil {
					// StrictRows refused the intermediate: the refusal
					// is the convert's own, naming its stage.
					var ce *perrors.CodedError
					if stderrors.As(err, &ce) && ce.Code == perrors.PULSE_IMPORT_ROWS_DROPPED {
						ce.Details["stage"] = DroppedStageKeepPulse
						ce.Message = "convert (" + DroppedStageKeepPulse + "): " + ce.Message
						return nil, ce
					}
					return nil, fmt.Errorf("writing intermediate pulse file: %w", err)
				}
				keepDropped = rowsDropped(ir.RowsImported, ir.RowErrors, DroppedStageKeepPulse)
			}
		}
	}

	report := &ConvertReport{
		RowsConverted:  converted,
		Schema:         schema,
		WidthWarnings:  widthWarnings(schema, widened),
		ZoneWarnings:   zones.warnings(),
		RowErrors:      rowErrors,
		SourceWarnings: j.sourceWarnings(),
		TargetWarnings: targetWarnings(j.Target),
	}
	for _, w := range []*perrors.CodedError{sourceDropped, targetDropped, keepDropped} {
		if w != nil {
			report.DroppedWarnings = append(report.DroppedWarnings, w)
		}
	}
	if j.LabelResolver != nil {
		report.LabelWarnings = j.LabelResolver.Warnings()
	}
	// Lift overlay warn-and-skip codes (CSV / TSV) onto the report so
	// callers see the dropped layers without re-querying the writer.
	if owe, ok := j.Target.(OverlayWarningEmitter); ok {
		if warns := owe.OverlayWarnings(); len(warns) > 0 {
			report.OverlayWarnings = warns
		}
	}
	return report, nil
}

// Predict validates the conversion without writing.
func (j *ConvertJob) Predict(ctx context.Context) (*PredictReport, error) {
	// Refused before the source is read, exactly as ImportJob refuses it.
	if _, err := ResolveFloatWidth(j.FloatWidth); err != nil {
		return nil, err
	}
	// Run's render-zone refusal, in Run's order.
	if _, err := exportZone(j.TimeZone); err != nil {
		return nil, err
	}
	schema := j.Schema
	var warnings []InferenceWarning

	// Mirror Run's schema resolution so a predicted convert reports the
	// schema Run would actually use — an explicit schema is matched by
	// name, and an authoritative source schema bypasses inference here too.
	if j.Schema != nil {
		resolved, err := resolveExplicitSchema(j.Source, j.Schema, j.IgnoreExtra)
		if err != nil {
			return nil, err
		}
		schema = resolved
	}
	if schema == nil {
		src, err := j.sourceSchema()
		if err != nil {
			return nil, err
		}
		if src != nil {
			schema = src
		}
	}

	inferredSchema := schema == nil
	var pins map[string]encoding.Field
	if inferredSchema {
		var err error
		if pins, err = declaredPins(j.Source); err != nil {
			return nil, err
		}
	}
	if schema == nil {
		rr, ok := j.Source.(ResetReader)
		if !ok {
			return nil, fmt.Errorf("schema inference requires a ResetReader source")
		}
		var err error
		schema, warnings, _, err = j.inferSchema(pins)
		if err != nil {
			return nil, err
		}
		if err := rr.Reset(); err != nil {
			return nil, fmt.Errorf("resetting reader after inference: %w", err)
		}
		if _, err := j.Source.ReadHeader(); err != nil {
			return nil, err
		}
	}

	if err := refuseConvertVectors(schema); err != nil {
		return nil, err
	}

	zones, err := j.zoneJob().resolveSourceZones(schema)
	if err != nil {
		return nil, err
	}
	if err := j.checkZoneField(schema); err != nil {
		return nil, err
	}
	// Run's projection refusal (PULSE_EXPORT_FIELD_UNKNOWN), in Run's order.
	if _, err := resolveIncludeMask(schema, j.Includes); err != nil {
		return nil, err
	}

	// Run's label-binding refusals, on the same schema and terms.
	if err := checkRowLabelBindings("convert", schema, j.Labels, j.LabelResolver, widenableFields(schema, inferredSchema, nil, pins)); err != nil {
		return nil, err
	}

	// Count rows. A zoned datetime cell is parsed as Run parses it, so a
	// DST refusal Run would raise is predicted and a resolved count is
	// reported; a declared zone field's cells are interned in Run's
	// field order (a row Run drops at an earlier zoned cell interns
	// nothing after it). Without either, no cell is read.
	probe := newZoneFieldProbe(schema, j.ZoneField)
	rowCount := 0
	err = j.Source.ReadRows(ctx, func(row []string) error {
		rowCount++
		if zones == nil && probe == nil {
			return nil
		}
		zones.beginRow(row)
		for i, f := range schema.Fields {
			if f.CsvColumnIdx >= len(row) {
				continue
			}
			raw := strings.TrimSpace(row[f.CsvColumnIdx])
			probe.observe(i, raw)
			if !zones.zoned(i) || isNullToken(raw) {
				continue
			}
			if _, zerr := zones.render(i, raw, f.Name, rowCount, nil); zerr != nil {
				if isZoneRowError(zerr) {
					return nil // a row Run drops; predict reports no row errors
				}
				return zerr
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := probe.verdict(schema, j.ZoneField); err != nil {
		return nil, err
	}

	return &PredictReport{
		Schema:         schema,
		EstimatedRows:  rowCount,
		Warnings:       warnings,
		SourceWarnings: j.sourceWarnings(),
		ZoneWarnings:   zones.warnings(),
	}, nil
}

// refuseConvertVectors refuses a resolved convert schema carrying a vector
// field. A convert is a TEXT pass with no vector declaration, so its row
// loop would hand the target the one source column of that name as raw
// text (a list's pipe-joined rendering) under a schema claiming a vector,
// and a KeepPulseAt intermediate would refuse it anyway. ImportJob refuses
// the same explicit schema without a declaration ("not_declared"): import
// with --vector, then export, instead. Shared by Run and Predict.
func refuseConvertVectors(schema *encoding.Schema) error {
	if schema == nil {
		return nil
	}
	for _, f := range schema.Fields {
		if f.Type.IsVector() {
			return vectorInvalid("not_declared",
				fmt.Sprintf("convert cannot write vector field %q (%s): a convert has no vector declaration; import with --vector, then export the cohort", f.Name, f.Type),
				map[string]any{"field": f.Name, "type": f.Type.String()})
		}
	}
	return nil
}

// zoneJob carries the convert's source-zone options in the ImportJob
// shape resolveSourceZones judges, so the two verbs share one set of
// refusals.
// inferSchema runs the inference pass with the job's sampling and
// float-width knobs and the source's pins — the one call Run and Predict
// share, so a predicted convert infers the schema Run writes.
func (j *ConvertJob) inferSchema(pins map[string]encoding.Field) (*encoding.Schema, []InferenceWarning, map[string]string, error) {
	res, err := InferSchemaWithOptions(j.Source, InferOptions{SampleRows: j.SampleRows, FloatWidth: j.FloatWidth, pins: pins})
	if err != nil {
		return nil, nil, nil, err
	}
	return res.Schema, res.Warnings, res.Delimiters, nil
}

// checkZoneField is the declared zone field's pre-pass verdict, shared
// by Run and Predict: refused without a KeepPulseAt cohort to ride, then
// ImportJob's own check against the resolved schema.
func (j *ConvertJob) checkZoneField(schema *encoding.Schema) error {
	if j.ZoneField == "" {
		return nil
	}
	if j.KeepPulseAt == "" {
		return zoneFieldNoCohort(j.ZoneField)
	}
	return checkZoneField(schema, j.ZoneField)
}

func (j *ConvertJob) zoneJob() *ImportJob {
	return &ImportJob{SourceTZ: j.SourceTZ, ColumnSourceTZ: j.ColumnSourceTZ, SourceTZField: j.SourceTZField, DSTPolicy: j.DSTPolicy}
}

// offerConvertSource hands the source's declared facts to a
// SourceAwareWriter target, when there are any and when the row stream is
// faithful enough for them to describe it.
//
// A target that does not implement the interface is not called at all, so
// its convert output is byte-identical to the pre-interface shape.
//
// # What is carried, and what is not
//
// The SCHEMA is carried only when it is DECLARED — a pio.SchemaAwareReader
// source's own dictionary, or the caller's explicit ConvertJob.Schema.
// When convert inferred the schema itself there is nothing authoritative to
// preserve, and re-inferring on the far side is the same guess made over
// the same values: inference stays the fallback for a genuinely
// schema-less source.
//
// The SIDECAR is carried whenever the source emits one, independently of
// where the schema came from — it is source metadata, not a type decision.
//
// # Why faithfulness gates both
//
// A recipient rebuilds a cohort from the rows. A projection
// (ConvertJob.Includes) drops columns from those rows, and a label binding
// rewrites or inserts cells; in either case field i of the schema is no
// longer cell i of the row, and the sidecar describes variables the
// rebuilt cohort no longer has. Handing over facts that do not describe
// the stream is worse than handing over none: the recipient would rebuild
// a cohort whose columns are mis-bound, which is the silent wrong answer
// rather than a loud one. So an unfaithful stream carries NOTHING and the
// target infers, exactly as it did before this channel existed.
func (j *ConvertJob) offerConvertSource(
	schema *encoding.Schema,
	declared bool,
	includeMask []bool,
	augmentInsertAfter []bool,
	replaceFields map[int]bool,
	timeZone string,
) {
	saw, ok := j.Target.(SourceAwareWriter)
	if !ok {
		return
	}
	// StrictRows and the render zone reach the target even when nothing
	// else may: neither carries a fact about the stream, so neither can
	// mis-bind a column.
	strictOnly := ConvertSource{Strict: j.StrictRows, TimeZone: timeZone}
	if schema == nil || !faithfulRowStream(includeMask, augmentInsertAfter, replaceFields) {
		if strictOnly.Strict || strictOnly.TimeZone != "" {
			saw.SetConvertSource(strictOnly)
		}
		return
	}

	src := ConvertSource{Strict: j.StrictRows, TimeZone: timeZone}
	if se, ok := j.Source.(SidecarEmitter); ok {
		src.Sidecar = se
	}
	if declared {
		// Re-base CsvColumnIdx onto the EMITTED row rather than the
		// source's own column order: the recipient's rows come from
		// convert's loop, which writes one cell per schema field in
		// field order. Copied rather than mutated in place — the same
		// *encoding.Schema is reported on ConvertReport.Schema and, with
		// KeepPulseAt set, drives the intermediate import.
		fields := make([]encoding.Field, len(schema.Fields))
		copy(fields, schema.Fields)
		for i := range fields {
			fields[i].CsvColumnIdx = i
		}
		src.Schema = &encoding.Schema{Fields: fields, Vectors: schema.Vectors}
	}
	if src.Schema == nil && src.Sidecar == nil && !src.Strict && src.TimeZone == "" {
		return
	}
	saw.SetConvertSource(src)
}

// faithfulRowStream reports whether the emitted row is one cell per schema
// field, in field order. See offerConvertSource for why that is the gate.
func faithfulRowStream(includeMask, augmentInsertAfter []bool, replaceFields map[int]bool) bool {
	if len(replaceFields) > 0 {
		return false
	}
	for _, on := range includeMask {
		if !on {
			return false
		}
	}
	for _, on := range augmentInsertAfter {
		if on {
			return false
		}
	}
	return true
}

// convertTracksWidth reports whether convert's row loop must run a cell
// through the import half's conversion: every categorical (its
// dictionary is built here, declared or inferred), and a widenable
// field of a type that can outgrow its sample-inferred width. Any other
// cell is passed through as text without being parsed.
func convertTracksWidth(ft encoding.FieldType, widenable bool) bool {
	if ft.IsCategorical() {
		return true
	}
	if !widenable {
		return false
	}
	switch ft {
	case encoding.FieldTypeU4, encoding.FieldTypeU8, encoding.FieldTypeU16,
		encoding.FieldTypeU32, encoding.FieldTypeF32:
		return true
	}
	return ft.IsSet()
}

// sourceSchema pulls the authoritative schema off a SchemaAwareReader
// source. It delegates to the shared validation an ImportJob performs so
// the two verbs cannot diverge on what counts as a usable authoritative
// schema — a nil return is the deliberate opt-out and falls back to
// inference; a non-nil error fails the convert rather than quietly
// producing a differently-typed output.
func (j *ConvertJob) sourceSchema() (*encoding.Schema, error) {
	return readerSchema(j.Source)
}

// sourceWarnings lifts the source Reader's non-fatal diagnostics off the
// optional SourceWarningEmitter contract. See ImportJob.sourceWarnings.
func (j *ConvertJob) sourceWarnings() []*perrors.CodedError {
	swe, ok := j.Source.(SourceWarningEmitter)
	if !ok {
		return nil
	}
	warns := swe.Warnings()
	if len(warns) == 0 {
		return nil
	}
	return warns
}
