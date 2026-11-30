package spss

// THE `.sav` WRITER, mounted on the io/ adapter contract.
//
// E5-S1 through E5-S5 built the encoder: the sidecar read, the dictionary
// emitter, the data section, the charset transcode and the name boundary.
// None of it was reachable from `pulse export` or `pulse convert`, because
// there was no iocore.Writer. This file is that writer.
//
// # The contract mismatch, stated plainly
//
// iocore.Writer is ROW-oriented — WriteHeader, then WriteRow per record, then
// Close — and [DataEncoder] is not. It reads a whole cohort, because a `.sav`
// variable's on-wire value is derived from things a rendered row no longer
// carries:
//
//   - A categorical's value comes from its DICTIONARY ID, which indexes the
//     plan's recorded SPSS code. internal/io/export.go's row loop has already resolved
//     that ID to its label text, and the text cannot be looked up again: two
//     SPSS codes may legitimately share one label.
//   - A `set_*` column's members come from the MASK's bits. The row form is
//     the mask printed as a decimal string, and bit 63 does not survive the
//     float the renderer goes through.
//   - A null arrives as "", which a string categorical can hold as a real
//     value — the E4-S2 `<var>_missing` sibling uses exactly "" for "present".
//     Null and empty are the same cell in a row stream and different cells in
//     a `.sav`.
//
// So this writer takes BOTH paths, and which one it is on decides the
// fidelity it can offer. The choice is not a preference:
//
//  1. The COHORT path. ExportJob.Run hands over the `.pulse` path through
//     iocore.CohortWriter and skips its row loop entirely. The encoder reads raw
//     storage, the metadata sidecar is consulted, and the emitted file is the
//     one E5-S2..S5 tested. This is `pulse export spss`.
//  2. The ROW path. There is no cohort — `pulse convert data.csv out.sav`
//     streams a CSV straight through ConvertJob, which never writes one. The
//     writer buffers the rows, builds an intermediate cohort in memory through
//     the ordinary import path, and then runs the cohort path over that. The
//     schema is INFERRED, because a CSV has no better one to offer, and there
//     is no sidecar, because a CSV never had one.
//
// The row path is not a lesser implementation of the same thing; it is the
// honest answer to a source that carries less. It is also why the writer
// buffers rather than streams: an intermediate cohort cannot be written until
// the last row has been seen. A convert of a very large CSV to `.sav` holds
// the table in memory, which ConvertJob's own KeepPulseAt path already does.
//
// # What it refuses
//
// A projection (ExportJob.Includes) is an output-time transformation of the
// ROW stream, and the cohort path never sees that stream. Silently emitting
// every column in answer to `--include age` would be the quiet wrong answer
// this effort exists to avoid, so it is refused with a coded error naming
// what was asked for. A label binding (ExportJob.Labels) is NOT refused:
// ExportJob resolves it onto the cohort's dictionaries
// (CohortSource.ValueLabels) and it is written as `.sav` value labels — see
// dict_labels.go.

import (
	"bufio"
	"bytes"
	"context"
	stderrors "errors"
	"sort"
	"strconv"
	"strings"

	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	encx "github.com/frankbardon/pulse/internal/encoding"
	iio "github.com/frankbardon/pulse/internal/io"
	"github.com/frankbardon/pulse/internal/iocore"
	"github.com/frankbardon/pulse/internal/temporal"
	"github.com/frankbardon/pulse/types"
	"github.com/spf13/afero"
)

// rowPathCohort is the path the row path's intermediate cohort is written
// to, on a filesystem that exists only for the duration of one Close.
//
// The name is chosen to be readable in a diagnostic, because it does
// surface in one: the row path has no metadata sidecar by construction, so
// the export raises PULSE_SPSS_SIDECAR_ABSENT naming this path. A caller
// converting a CSV should be able to read that message and understand that
// the cohort in question is the one their rows were just turned into,
// rather than a file they have lost.
const rowPathCohort = "converted-rows.pulse"

// Writer emits a `.sav` file.
//
// It satisfies iocore.Writer, iocore.SchemaAwareWriter, iocore.CohortWriter,
// iocore.CohortValidator and iocore.TargetWarningEmitter. See the file comment for
// why the middle two are there — the row-oriented contract alone cannot
// express what a `.sav` variable's value is derived from, nor whether it
// could be derived at all.
//
// A Writer is single-use: one Writer, one file. Close is where the bytes
// land, matching every other adapter in io/.
type Writer struct {
	fs   afero.Fs
	path string
	opts WriterOptions

	// schema is the source `.pulse` schema, delivered by SetPulseSchema
	// before WriteHeader. It is retained for diagnostics; the cohort path
	// re-reads the schema from the cohort itself, because that is the
	// schema the record stream is actually laid out to.
	schema *encoding.Schema

	// columns and rows are the ROW path's buffer. Empty on the cohort path,
	// where WriteRow is never called.
	columns []string
	rows    [][]string

	// source is what a convert told us about ITS source: the declared
	// schema the rows were rendered from and the source's own metadata
	// sidecar emitter. Zero on the export path and on a convert from a
	// source that declares neither, where the row path infers as before.
	// See SetConvertSource.
	source iocore.ConvertSource

	// out is the emitted file, and done reports that the encode has run.
	// Close writes out; a second Close is a no-op rather than a second
	// encode.
	out  []byte
	done bool

	// overlays are the layers the export pipeline asked to embed. They
	// are recorded and never written — see overlay.go.
	overlays []*types.OverlayLayer

	cases    int
	renames  []NameRename
	warnings []*errors.CodedError

	// strict is CohortSource.Strict / ConvertSource.Strict: a u64 past 2^53
	// fails the encode instead of warning. See DataEncoder.SetStrict.
	strict bool

	// zone is the resolved CohortSource.TimeZone, nil for UTC: a
	// `datetime` is written as its local wall-clock reading. See
	// DataEncoder.SetZone.
	zone *temporal.Zone
}

// Compile-time assertions. The last three are the whole point of this file:
// a Writer that satisfied only iocore.Writer would be handed rendered rows and
// would have to guess at the values that decide SPSS fidelity — and one that
// dropped iocore.CohortValidator would go back to being predicted as though it
// could never refuse anything.
var (
	_ iocore.Writer               = (*Writer)(nil)
	_ iocore.SchemaAwareWriter    = (*Writer)(nil)
	_ iocore.CohortWriter         = (*Writer)(nil)
	_ iocore.CohortValidator      = (*Writer)(nil)
	_ iocore.TargetWarningEmitter = (*Writer)(nil)
	_ iocore.SourceAwareWriter    = (*Writer)(nil)
)

// NewWriter creates a `.sav` writer that lands its bytes at path on fs.
//
// opts is the caller's knob bag — [WriterOptions] — passed by value because
// it is settled before the first byte is written and nothing here mutates it.
// The CLI's four flags map onto it one for one.
func NewWriter(fs afero.Fs, path string, opts WriterOptions) *Writer {
	return &Writer{fs: fs, path: path, opts: opts}
}

// NewWriterToBuffer creates a `.sav` writer with no filesystem target; the
// emitted bytes are read back with [Writer.Bytes]. It is the fs-free unit-test
// path every adapter in io/ offers.
func NewWriterToBuffer(opts WriterOptions) *Writer {
	return &Writer{opts: opts}
}

// SetPulseSchema receives the source cohort's schema. iocore.SchemaAwareWriter.
func (w *Writer) SetPulseSchema(s *encoding.Schema) { w.schema = s }

// SetConvertSource receives the convert source's declared facts.
// iocore.SourceAwareWriter.
//
// It is the ROW path's half of the fidelity story, and the reason a
// `pulse convert survey.sav out.sav` is not strictly worse than
// `pulse import` + `pulse export spss` over the same file. The row path
// rebuilds a cohort from rendered text, and two things it needs are not in
// that text:
//
//   - the DECLARED schema. Without it the rebuilt cohort is inferred from
//     the cells, so a multiple-dichotomy battery's `set_*` column comes
//     back at whatever rung its observed tokens need — a 206-member
//     set_u256 whose respondents ticked eleven distinct options re-infers
//     as a narrow rung, or as a categorical, and every unticked member
//     vanishes from the dictionary. The selections survive and the
//     declaration does not.
//   - the metadata SIDECAR. It is the only home of the code / label /
//     dictionary-ID triple, and its `derived` registry is what tells this
//     writer that a `set_*` column is SYNTHESISED and must be folded back
//     into its constituents rather than expanded into member variables of
//     its own. Without it the writer synthesises a default dictionary,
//     expands the set, and every member name collides with the constituent
//     column already in the cohort: PULSE_SPSS_NAME_COLLISION, which
//     refused every multiple-dichotomy convert outright.
//
// Nothing here changes the COHORT path: a `pulse export spss` already reads
// both from the cohort and its sidecar on disk, and this value stays zero
// there.
func (w *Writer) SetConvertSource(src iocore.ConvertSource) {
	w.source = src
	w.strict = src.Strict
}

// WriteHeader records the emitted column names.
//
// On the cohort path the names are informational — the dictionary is built
// from the cohort's schema and, where there is one, its metadata sidecar. On
// the row path they are the header the intermediate import infers against.
func (w *Writer) WriteHeader(columns []string) error {
	w.columns = append([]string(nil), columns...)
	return nil
}

// WriteRow buffers one rendered row for the ROW path.
//
// It is never called on the cohort path: ExportJob.Run runs no row loop for
// a iocore.CohortWriter. Values are stringified through the same canonical
// rendering every text adapter uses.
func (w *Writer) WriteRow(values []any) error {
	row := make([]string, len(values))
	for i, v := range values {
		row[i] = formatCell(v)
	}
	w.rows = append(w.rows, row)
	return nil
}

// WriteCohort encodes the cohort described by src. iocore.CohortWriter.
//
// It is the fidelity path: raw storage in, the metadata sidecar consulted,
// nothing re-derived from rendered text.
func (w *Writer) WriteCohort(ctx context.Context, src iocore.CohortSource) (int, error) {
	if len(src.Includes) > 0 {
		return 0, w.cannotProject("--include", strings.Join(src.Includes, ", "))
	}
	zone, err := renderZone(src.TimeZone)
	if err != nil {
		return 0, err
	}
	opts, err := w.optionsFor(src)
	if err != nil {
		return 0, err
	}
	w.strict = src.Strict
	w.zone = zone
	if err := w.encodeCohort(ctx, src.FS, src.Path, opts); err != nil {
		return 0, err
	}
	return w.cases, nil
}

// ValidateCohort reports whether this cohort could be written as a `.sav`,
// without writing one. iocore.CohortValidator.
//
// It runs the writer's NON-DATA pass — the sidecar resolution, the dictionary
// build, the name policy, the charset transcode, the derived fold and the
// encoder's own column checks — and throws the result away. That is the same
// code [Writer.WriteCohort] runs, called through the same helper rather than
// re-implemented, so a refusal predicted here is by construction the refusal
// the export returns: same check, same message, same code.
//
// What it CANNOT see is anything that needs a record. A value too wide for a
// declared string, a character the target charset cannot encode, a
// categorical ID the plan records no SPSS code for — every one of those is
// found by the data pass, which is never entered. Predict is a sound but
// incomplete filter, and that asymmetry is deliberate: refusing on a guess
// would block exports that would have succeeded.
//
// It leaves the Writer untouched — no bytes, no recorded warnings, no
// renames, and `done` unset — so validating is not a half-performed encode
// and a Writer stays usable afterwards.
func (w *Writer) ValidateCohort(ctx context.Context, src iocore.CohortSource) ([]*errors.CodedError, error) {
	if len(src.Includes) > 0 {
		return nil, w.cannotProject("--include", strings.Join(src.Includes, ", "))
	}
	// A zone is never a refusal: the export writes local wall-clock
	// readings. Whether one falls in a repeated fall-back hour is a fact
	// about the data, which predict never reads — so an unknown name is
	// the only verdict here, and it is the export's own.
	if _, err := renderZone(src.TimeZone); err != nil {
		return nil, err
	}
	opts, err := w.optionsFor(src)
	if err != nil {
		return nil, err
	}
	pass, err := w.planCohort(ctx, src.FS, src.Path, opts)
	if err != nil {
		return nil, err
	}
	defer pass.close()
	// A u64 variable is a RISK, not a refusal: only a record can say whether
	// a value is past 2^53, and predict never refuses what the export would
	// accept. The real export names the count and the first row.
	return append(pass.warnings, pass.enc.U64Risks()...), nil
}

// Warnings returns the encode's non-fatal diagnostics.
// iocore.TargetWarningEmitter.
//
// It is a pure accessor: it triggers nothing and is safe to call twice. The
// set is complete once the encode has run — which is inside WriteCohort on
// the cohort path and inside Close on the row path, so a caller that wants
// the row path's warnings must ask after Close.
func (w *Writer) Warnings() []*errors.CodedError { return w.warnings }

// Renames returns the variable renames [WriterOptions.SanitizeNames]
// performed, in emission order. Nil when the flag was unset or nothing
// needed rewriting. The same set rides Warnings as a single
// PULSE_SPSS_NAME_SANITIZED; this is the typed form.
func (w *Writer) Renames() []NameRename { return w.renames }

// Close runs the ROW path's encode if it has not already run, then writes the
// emitted bytes.
//
// A second Close does not re-encode and does not re-write.
func (w *Writer) Close() error {
	if !w.done {
		if err := w.encodeRows(context.Background()); err != nil {
			return err
		}
	}
	if w.fs == nil || w.path == "" {
		return nil
	}
	return afero.WriteFile(w.fs, w.path, w.out, 0644)
}

// Bytes returns the emitted file. Empty until the encode has run.
func (w *Writer) Bytes() []byte { return w.out }

// ---------------------------------------------------------------------------
// The cohort path
// ---------------------------------------------------------------------------

// cohortPass is everything the writer knows about a cohort BEFORE it has read
// a single record: the schema, the emitted dictionary, an encoder bound to
// both, and the open record stream positioned at the first case.
//
// It is a type rather than five return values because it has two consumers
// that must not drift apart — encodeCohort, which goes on to run the data
// pass, and ValidateCohort, which closes it and reports. Splitting the pass
// in two is what lets `pulse export predict` answer with the export's own
// checks instead of a second implementation of them.
type cohortPass struct {
	schema *encoding.Schema
	plan   *DictionaryPlan
	enc    *DataEncoder
	// r is positioned at the first record. Nil is not a valid pass.
	r *bufio.Reader
	// closeFn releases the cohort file. Always non-nil; call it exactly
	// once, through close.
	closeFn func() error
	// renames and warnings are the plan's, lifted out so a consumer can
	// decide whether to record them on the Writer. ValidateCohort does not.
	renames  []NameRename
	warnings []*errors.CodedError
}

func (p *cohortPass) close() {
	if p != nil && p.closeFn != nil {
		_ = p.closeFn()
	}
}

// planCohort runs everything the encode does up to, but not including, the
// first record: the sidecar resolution, the schema read, the dictionary build
// and the encoder's own column checks.
//
// Every refusal reachable from schema and sidecar facts alone lives here —
// a stale or unreadable sidecar, an illegal or colliding SPSS name, a name or
// label the target charset cannot encode, a cohort column the derived
// registry cannot account for, an unwritable compression mode. That is
// precisely the set `pulse export predict` can answer, which is why this is a
// seam rather than an inline prefix of encodeCohort.
//
// The schema comes from the COHORT rather than from SetPulseSchema even
// though both are available, and deliberately: the record stream about to be
// walked is laid out to the schema in the file, so reading it from there
// makes the two agree by construction instead of by two callers staying in
// step.
//
// It mutates nothing on the Writer. A successful call hands back an OPEN
// file; the caller owns closing it through [cohortPass.close].
func (w *Writer) planCohort(ctx context.Context, fs afero.Fs, path string, opts WriterOptions) (*cohortPass, error) {
	if fs == nil {
		return nil, errors.NewCodedErrorWithDetails(errors.DATA_FILE,
			"spss: the .sav writer was given no filesystem to read the cohort from",
			map[string]any{errors.DetailSPSSCohort: path})
	}

	// The encoding is resolved from the options and the TARGET path (a
	// `.zsav` extension selects ZSAV), before anything is opened: an
	// unknown --compression spelling is a refusal predict must see too.
	compression, err := opts.HeaderCompression(w.path)
	if err != nil {
		return nil, err
	}

	// The sidecar read is the writer's first refusable act on the cohort:
	// a STALE sidecar stops the export outright. See LoadSidecar.
	// An anchored source reads the ARCHIVE's sidecar (sidecarCohortPath).
	res, err := LoadSidecar(fs, sidecarCohortPath(path), opts)
	if err != nil {
		return nil, err
	}

	// A shard archive reads as its canonical (widened) schema over every
	// shard's records in archive order — the export job's own dispatch
	// (iio.OpenCohortRecords) — so it encodes exactly as its flattened
	// twin. The sidecar above sits beside the archive and is
	// fingerprinted over the archive's bytes.
	src, err := iio.OpenCohortRecords(fs, path)
	if err != nil {
		var ce *errors.CodedError
		if stderrors.As(err, &ce) {
			return nil, err
		}
		return nil, errors.NewCodedErrorWithDetails(errors.DATA_FILE,
			"spss: cannot open the cohort to export: "+err.Error(),
			map[string]any{errors.DetailSPSSCohort: path})
	}
	// Every failure below has to close the file it was handed; only the
	// success path transfers ownership to the returned pass.
	fail := func(err error) (*cohortPass, error) {
		_ = src.Close()
		return nil, err
	}

	r := bufio.NewReader(src.Reader)
	schema := src.Schema
	if err := w.checkAnnouncedSchema(schema, path); err != nil {
		return fail(err)
	}

	// Cases: -1 is the format's "unknown", which is legal and every reader
	// handles. Finish patches the header count once the last case is
	// written, so the emitted file states the real number either way.
	plan, err := BuildDictionary(DictionaryRequest{
		Schema:      schema,
		Sidecar:     res,
		Cases:       -1,
		Compression: compression,
		Options:     opts,
	})
	if err != nil {
		return fail(err)
	}

	enc, err := NewDataEncoder(plan, schema)
	if err != nil {
		return fail(err)
	}
	select {
	case <-ctx.Done():
		return fail(ctx.Err())
	default:
	}

	return &cohortPass{
		schema:   schema,
		plan:     plan,
		enc:      enc,
		r:        r,
		closeFn:  src.Close,
		renames:  plan.Renames,
		warnings: plan.Warnings,
	}, nil
}

// sidecarCohortPath names the cohort whose SPSS sidecar an export of path
// consults. An anchored source (`archive.pulse#entry.pulse`) is read under
// the archive's CANONICAL schema, which is what the archive's own sidecar
// (`archive.pulse.spss.json`, fingerprinted over the archive's bytes)
// describes — so that sidecar is the one, fresh, stale or absent exactly
// as for a whole-archive export. A per-shard sidecar is never looked for.
// Any other path is its own cohort.
func sidecarCohortPath(path string) string {
	if archive, _, ok := encx.SplitAnchorPath(path); ok {
		return archive
	}
	return path
}

// encodeCohort is E5-S1..S5 assembled: run the non-data pass, encode every
// case, concatenate.
func (w *Writer) encodeCohort(ctx context.Context, fs afero.Fs, path string, opts WriterOptions) error {
	pass, err := w.planCohort(ctx, fs, path, opts)
	if err != nil {
		return err
	}
	defer pass.close()

	w.renames = pass.renames
	w.warnings = append(w.warnings, pass.warnings...)

	pass.enc.SetStrict(w.strict)
	pass.enc.SetZone(w.zone)
	if err := pass.enc.WriteCohort(pass.r); err != nil {
		return err
	}
	data, err := pass.enc.Finish()
	if err != nil {
		return err
	}
	w.warnings = append(w.warnings, pass.enc.Warnings()...)

	out := make([]byte, 0, len(pass.plan.Bytes)+len(data))
	out = append(out, pass.plan.Bytes...)
	out = append(out, data...)
	w.out = out
	w.cases = int(pass.enc.Cases())
	w.done = true
	return nil
}

// checkAnnouncedSchema cross-checks the schema SetPulseSchema announced
// against the one the cohort actually carries.
//
// ExportJob.Run reads both from the same file, so the two agree there by
// construction and this never fires. It exists for the direct caller who
// wires the writer by hand and announces one cohort's schema while pointing
// WriteCohort at another: the encoder indexes a case by FIELD INDEX, so a
// mismatch would not fail — it would write the wrong column's value into
// every variable, which is the silent wrong answer with no downstream check.
func (w *Writer) checkAnnouncedSchema(actual *encoding.Schema, path string) error {
	if w.schema == nil || actual == nil {
		return nil
	}
	mismatch := len(w.schema.Fields) != len(actual.Fields)
	if !mismatch {
		for i := range actual.Fields {
			if w.schema.Fields[i].Name != actual.Fields[i].Name ||
				w.schema.Fields[i].Type != actual.Fields[i].Type {
				mismatch = true
				break
			}
		}
	}
	if !mismatch {
		return nil
	}
	return errors.NewCodedErrorWithDetails(errors.DATA_FILE,
		"spss: the schema handed to the .sav writer through SetPulseSchema does not describe the cohort it was "+
			"asked to export; the encoder resolves a case by field index, so writing anyway would put every "+
			"variable's value in the wrong column",
		map[string]any{errors.DetailSPSSCohort: path})
}

// ---------------------------------------------------------------------------
// The row path
// ---------------------------------------------------------------------------

// encodeRows turns the buffered rows into a cohort and then encodes that.
//
// The intermediate cohort is written to a MemMapFs that lives and dies inside
// this call: nothing lands on the caller's filesystem, and the ordinary
// import path — inference, dictionary building, the null bitmap — is the one
// that builds it, so a converted `.sav` carries the same types a
// `pulse import csv` of the same file would.
//
// A row path with no rows at all is a refusal rather than an empty file. A
// zero-row CSV gives inference nothing to work with, so the schema would be
// invented outright, and a `.sav` full of invented variables is worse than
// no `.sav`.
func (w *Writer) encodeRows(ctx context.Context) error {
	if w.done {
		return nil
	}
	if len(w.rows) == 0 {
		return errors.NewCodedError(errors.PULSE_SPSS_EXPORT_UNSUPPORTED,
			"spss: the .sav writer was given no cohort and no rows. It encodes from a cohort's raw storage — "+
				"dictionary IDs, set masks, the null bitmap — so it needs either a .pulse cohort "+
				"(`pulse export spss -i cohort.pulse -o out.sav`) or at least one row to build one from")
	}

	// A convert's render zone (ConvertSource.TimeZone): the rebuilt
	// cohort's `datetime` values are written on its wall clock, exactly as
	// the cohort path writes them under CohortSource.TimeZone.
	zone, err := renderZone(w.source.TimeZone)
	if err != nil {
		return err
	}
	w.zone = zone

	mem := afero.NewMemMapFs()
	job := iio.NewImportJob(&rowReader{columns: w.columns, rows: w.rows}, rowPathCohort)
	job.FS = mem
	// A DECLARED schema replaces inference outright. iocore.ConvertSource
	// guarantees field i is emitted cell i, which is the binding
	// ImportJob.Schema needs, and a declared schema is not
	// inference-originated so no out-of-sample null promotion applies —
	// the same posture ImportJob takes for a iocore.SchemaAwareReader source.
	if w.source.Schema != nil {
		job.Schema = w.source.Schema
	}
	if _, err := job.Run(ctx); err != nil {
		return err
	}
	// The sidecar is written AFTER the cohort and against THAT cohort, for
	// the reason iocore.SidecarEmitter states: the document is fingerprinted
	// over the bytes it describes, so those bytes have to exist first. That
	// is also what makes the copy fresh rather than stale — the source's
	// own sidecar is fingerprinted over the SOURCE cohort, which this
	// intermediate is not, and LoadSidecar would refuse it.
	//
	// A failure here fails the convert. The sidecar is the only record of
	// the derived-column registry and the value codes; continuing without
	// it would emit a `.sav` that looks authoritative and has silently lost
	// the fold — the exact condition this channel exists to remove.
	if w.source.Sidecar != nil {
		if err := w.source.Sidecar.WriteSidecar(mem, rowPathCohort); err != nil {
			return err
		}
	}
	return w.encodeCohort(ctx, mem, rowPathCohort, w.opts)
}

// optionsFor is the writer's options for one cohort source: the caller's
// WriterOptions with the export job's label binding (CohortSource.ValueLabels)
// merged into ValueLabels, a job binding replacing an option binding on the
// same field. The binding becomes value labels on the emitted variables —
// see [ValueLabels] — rather than a rewrite of the row stream this path never
// renders.
//
// A source that reports a label binding without resolving it
// (Labelled with no ValueLabels — a hand-built CohortSource) is refused as
// before: there is nothing to write the labels from.
func (w *Writer) optionsFor(src iocore.CohortSource) (WriterOptions, error) {
	opts := w.opts
	if !src.Labelled {
		return opts, nil
	}
	if src.ValueLabels == nil {
		return opts, w.cannotProject("--labels",
			"the label binding reached the writer unresolved, so there are no value labels to write")
	}
	names := make([]string, 0, len(src.ValueLabels))
	for name := range src.ValueLabels {
		names = append(names, name)
	}
	sort.Strings(names)
	merged := make([]ValueLabels, 0, len(opts.ValueLabels)+len(names))
	for _, b := range opts.ValueLabels {
		if _, replaced := src.ValueLabels[b.Field]; !replaced {
			merged = append(merged, b)
		}
	}
	for _, name := range names {
		// A nil entry is a bound field with no dictionary whose table could
		// not be listed (or a field the schema lacks); it stays nil, and the
		// dictionary build refuses it on its own terms — an integer-coded
		// field PULSE_LABEL_TABLE_NOT_ENUMERABLE, any other type as not
		// categorical. A bound categorical always arrives non-nil.
		merged = append(merged, ValueLabels{Field: name, Labels: src.ValueLabels[name], Order: src.ValueLabelOrder[name]})
	}
	opts.ValueLabels = merged
	return opts, nil
}

// rowReader replays a buffered header + rows as a iocore.ResetReader, so the
// row path can reach the ordinary import machinery without inventing a
// second one. It holds the caller's slices rather than copying them: the
// buffer is the Writer's and outlives this reader.
type rowReader struct {
	columns []string
	rows    [][]string
	at      int
}

func (r *rowReader) ReadHeader() ([]string, error) { return r.columns, nil }

func (r *rowReader) ReadRows(ctx context.Context, fn func(row []string) error) error {
	for ; r.at < len(r.rows); r.at++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if err := fn(r.rows[r.at]); err != nil {
			return err
		}
	}
	return nil
}

func (r *rowReader) Reset() error { r.at = 0; return nil }
func (r *rowReader) Close() error { return nil }

var (
	_ iocore.Reader      = (*rowReader)(nil)
	_ iocore.ResetReader = (*rowReader)(nil)
)

// ---------------------------------------------------------------------------
// Rendering and refusals
// ---------------------------------------------------------------------------

// formatCell renders one exported cell to the canonical text the import path
// parses back, matching internal/io/csv's own helper. It exists so the row path's
// buffer is text rather than `any`, which is what the intermediate import
// consumes.
func formatCell(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case []byte:
		return string(t)
	case bool:
		return strconv.FormatBool(t)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case uint64:
		return strconv.FormatUint(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'g', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(t), 'g', -1, 32)
	case encoding.Decimal128:
		// Scale is the field's, not the value's, and the writer does not
		// have it here; String(0) is the unscaled mantissa, which is what
		// a decimal128 cell round-trips as through the import path.
		return t.String(0)
	default:
		var b bytes.Buffer
		b.WriteString(strings.TrimSpace(stringify(t)))
		return b.String()
	}
}

// stringify is the last-resort rendering for a cell type this writer does not
// know. It is deliberately narrow: an unknown type reaching here means the
// export dispatch grew a value shape the `.sav` writer has not been taught,
// and a plausible-looking rendering would hide that.
func stringify(v any) string {
	if s, ok := v.(interface{ String() string }); ok {
		return s.String()
	}
	return ""
}

// renderZone resolves CohortSource.TimeZone for the encoder: nil for an
// empty or UTC-equivalent name (the byte-identical UTC path), else the zone
// whose wall clock every `datetime` is written on. A `.sav` DATETIME is a
// naive second count with no offset slot, so a zoned export writes LOCAL
// readings — re-import names the zone with `--source-tz`. The one lossy case,
// a fall-back hour's two instants reading the same, is warned per variable
// (PULSE_SPSS_WALL_CLOCK_AMBIGUOUS), never refused.
func renderZone(name string) (*temporal.Zone, error) {
	if name == "" {
		return nil, nil
	}
	z, err := temporal.LoadZone(name)
	if err != nil {
		return nil, err
	}
	if z.IsUTC() {
		return nil, nil
	}
	return z, nil
}

// cannotProject refuses an output-time row transformation the cohort path
// cannot honour.
//
// It names the flag rather than describing the mechanism, because the caller
// asked for the flag. See the file comment for why silently ignoring it is
// not on the table.
func (w *Writer) cannotProject(flag, what string) error {
	return errors.NewCodedErrorWithDetails(errors.PULSE_SPSS_EXPORT_UNSUPPORTED,
		"spss: "+flag+" is not available on a .sav export ("+what+"). The .sav writer encodes from the "+
			"cohort's raw storage rather than from the rendered row stream those options transform, so honouring "+
			"them would mean silently emitting something other than what was asked for. Project or relabel first — "+
			"`pulse api process` writing a narrowed cohort — then export that.",
		map[string]any{"option": flag})
}
