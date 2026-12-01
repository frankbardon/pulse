package spss

// The metadata sidecar's READ path: the half an export stands on.
//
// sidecar.go builds and writes the document; this file loads one back
// and decides whether it may be trusted. The two questions it answers
// are deliberately kept apart, because they carry very different risk:
//
//   - Is there a sidecar at all? ABSENT is benign. A `.pulse` produced
//     by synth, by a CSV import or by a processing run never had one and
//     never will, and an export of such a cohort is an ordinary thing to
//     want. It warns (PULSE_SPSS_SIDECAR_ABSENT) and proceeds on a
//     dictionary synthesised from the `.pulse` schema alone.
//   - Does the sidecar still describe THIS cohort? STALE is an error
//     (PULSE_SPSS_SIDECAR_STALE). A stale sidecar holds a complete,
//     plausible SPSS dictionary — codes, labels, missing-value
//     specifications, response-set definitions — and applying it to a
//     cohort whose columns or dictionaries have moved produces a `.sav`
//     that carries every mark of authority and none of the correctness.
//     Downstream syntax reading `IF q1 EQ 5` then addresses a category
//     that is no longer there, and nothing can detect it. There is no
//     partial application and no quiet fallback to defaults.
//
// That split is a deliberate override of a flatter "a lost sidecar is a
// warning" rule, which conflated the benign case with the dangerous
// one. If a later change appears to want them unified, it is reverting
// the decision this file exists to hold.
//
// # Why the check is size + mtime, escalating to the hash
//
// The one drift rule the point-lookup index also follows
// (internal/service classifyIndexFreshness): the read path compares the
// cheap O(1) pair the document carries — byte size and modification
// time — and
//
//   - a full match is fresh, hash-free (hashing a multi-gigabyte cohort
//     on every read would cost more than an export);
//   - a SIZE mismatch is stale, conclusively and hash-free: the
//     fingerprint covers the whole file, so a different length cannot
//     hash to it;
//   - an MTIME drift with a matching size ESCALATES to the content
//     fingerprint. A modification time is metadata a copy, a restore,
//     an object store (whole-second LastModified) or a `touch` moves
//     without touching a byte; the SHA-256 settles what the stat pair
//     only raised. Unchanged content keeps the sidecar; changed content
//     is stale. The sidecar is not re-stamped (a read never writes), so
//     each read of a drifted cohort hashes it once — one sequential
//     read, the order of the export it precedes.
//
// The residual gap is the one PULSE_INDEX_STALE lives with: an in-place
// edit preserving BOTH size and mtime goes unnoticed. The authoritative
// answer is the full SHA-256 recompute, offered as
// [Document.VerifyDigest] for a verify-style pass.
//
// # Where the caller knob lives, and why here
//
// There is no `pulse export spss` leaf yet — E5-S6 wires one — so
// --ignore-sidecar is defined here as [WriterOptions.IgnoreSidecar] and
// the CLI leaf mounts it later. That direction is not arbitrary. The io
// factory's io.SPSSWriterOptions is a projection of this struct, not a
// second home for the decision, and CLAUDE.md is explicit that the CLI parses
// flags and holds no business logic. Deciding "absent or stale, and
// what follows from that" is business logic. It belongs in the library,
// where a library embedder calling the writer directly gets the same
// enforcement a CLI user does — which a flag parsed in internal/cli
// could not give them.

import (
	"encoding/hex"
	stdjson "encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/frankbardon/pulse/errors"
	encx "github.com/frankbardon/pulse/internal/encoding"
	"github.com/spf13/afero"
)

// ---------------------------------------------------------------------------
// Caller options
// ---------------------------------------------------------------------------

// WriterOptions is the knob bag for the SPSS WRITE side.
//
// It exists ahead of the writer itself because the sidecar read is the
// writer's first act and already needs a caller knob. Later write-side
// stories add their own fields here rather than growing a parallel
// struct, and E5-S6's CLI leaf maps flags onto it one-for-one — the
// struct is the contract, the flags are a projection of it.
type WriterOptions struct {
	// IgnoreSidecar suppresses the metadata sidecar entirely: the file
	// is not read even if it is present and healthy, and the export
	// proceeds on a dictionary synthesised from the `.pulse` schema
	// alone, exactly as it would for a cohort that never had one.
	//
	// It suppresses the READ rather than only the staleness verdict, and
	// that is the deliberate reading of the flag's name. Two
	// consequences follow, both wanted. Output no longer depends on the
	// state of a file the caller has explicitly opted out of — a flag
	// whose effect flipped with an mtime would be a trap. And an
	// UNREADABLE sidecar cannot block the export either, so the flag is
	// a genuine escape hatch rather than one that works only for the
	// failure mode it was named after.
	//
	// It never causes a stale dictionary to be applied. There is no
	// option that does; the choice is between the recorded metadata and
	// the synthesised default, never between fresh and stale.
	IgnoreSidecar bool

	// Uncompressed writes the data section as flat 8-byte elements
	// instead of SPSS's bytecode compression.
	//
	// The DEFAULT is compressed, because that is what SPSS's own SAVE
	// writes: almost every `.sav` in the world is bytecode-compressed,
	// so it is the path every tool that opens one exercises daily. The
	// two encodings are losslessly equivalent — identical case data,
	// re-importing to identical cohorts — so this knob trades size for
	// a data section a human can read in a hex dump, and nothing else.
	//
	// It is the older spelling of Compression: CompressionModeNone, kept
	// as an alias. An explicit Compression wins over it; see
	// [WriterOptions.HeaderCompression] for the whole precedence.
	Uncompressed bool

	// Compression selects the data-section encoding explicitly:
	// CompressionModeNone, CompressionModeBytecode or CompressionModeZSAV.
	// The zero value chooses nothing, and the precedence decides — see
	// [WriterOptions.HeaderCompression]. A spelling outside the three is
	// PULSE_SPSS_COMPRESSION_INVALID ([ParseCompression]).
	Compression CompressionMode

	// Charset overrides the character encoding the emitted file's strings
	// are written in, and the record 7/20 declaration that names it.
	//
	// The DEFAULT — an empty string — writes the file in the charset its
	// SOURCE declared, in the source's own spelling, which is the whole
	// point of the write-side transcode: emitting UTF-8 into a file whose
	// header says windows-1252 corrupts every non-ASCII label. A cohort
	// with no SPSS provenance, or one whose source declared no encoding,
	// gets UTF-8.
	//
	// Setting it is the answer to two situations the default cannot serve.
	// A cohort has been edited since it was imported and now holds text the
	// source's legacy codepage cannot express, which is otherwise a hard
	// PULSE_SPSS_CHARSET_UNENCODABLE — writing UTF-8 keeps the text, and
	// modern SPSS, PSPP, haven and pyreadstat all read a UTF-8 `.sav`. Or
	// the source MISLABELLED itself and was read through
	// spss.WithCharset: that override changes decoding only and is
	// deliberately not consulted here, because it says nothing about what
	// the new file should declare, so a caller who wants it honoured on
	// the way out states it again here.
	//
	// The spelling is quoted verbatim into record 7/20, so "cp1252" is
	// declared as "cp1252". A name this package cannot write in is
	// PULSE_SPSS_CHARSET_UNSUPPORTED, never a silent fall back to UTF-8.
	Charset string

	// SanitizeNames rewrites cohort field names that cannot be SPSS
	// variable names, instead of refusing the export.
	//
	// The DEFAULT is the refusal, and that is not timidity. A `.pulse`
	// field name is any UTF-8 string; an SPSS variable name is a
	// constrained identifier, and the three ways an illegal one fails
	// (see dict_names.go) all produce a well-formed file that says
	// something other than what the cohort said. Renaming a caller's
	// columns behind their back to avoid that is the same class of quiet
	// substitution, one step further downstream.
	//
	// But the refusal is a usability cliff on the SYNTHESISED path, where
	// the names came from a CSV header rather than from SPSS: a space, a
	// bracket, a hyphen or a leading digit is ordinary there, and
	// `pulse convert data.csv out.sav` on a column called
	// "household income (gross)" would otherwise have no way through at
	// all. This flag is that way through, and it pays for itself by being
	// LOUD: every rename is reported as a PULSE_SPSS_NAME_SANITIZED
	// warning carrying the full field -> name list, so nothing about the
	// emitted file is a surprise. Renames are deterministic — the same
	// cohort always yields the same names — and collision-safe against
	// both other renames and the names that were already legal.
	//
	// It has no effect on the SIDECAR-driven path. Those names came from
	// a `.sav` and are legal by construction, so there is nothing to
	// rewrite, and rewriting a source's own names would be the fidelity
	// loss the whole write side exists to avoid.
	SanitizeNames bool

	// ValueLabels binds value labels onto categorical fields, one entry
	// per field. A bound categorical goes out as a NUMERIC variable with
	// value labels instead of a STRING variable holding the dictionary
	// text — see [ValueLabels] for the code and label rules. An
	// integer-coded field (u4 / u8 / u16 / u32) binds too: its stored
	// integers are the codes and Labels' keys their decimal spellings.
	//
	// Synthesised path only: a cohort whose metadata sidecar is honoured
	// already carries the source's own codes and labels, so a binding
	// beside one is refused with PULSE_SPSS_EXPORT_UNSUPPORTED rather
	// than silently overriding them (--ignore-sidecar labels from the
	// binding instead). A binding naming no field is
	// PULSE_LABEL_FIELD_UNKNOWN, one naming a field neither categorical
	// nor integer-coded PULSE_LABEL_FIELD_NOT_CATEGORICAL, an
	// integer-coded one with a key that is not a value the type stores
	// PULSE_LABEL_KEY_INVALID or with nil Labels
	// PULSE_LABEL_TABLE_NOT_ENUMERABLE, and two naming one field
	// PULSE_LABEL_DUPLICATE_BINDING — every one raised by the dictionary
	// build, so `pulse export predict` refuses on the same terms.
	ValueLabels []ValueLabels
}

// ValueLabels is one categorical field's value-label binding on a `.sav`
// export.
//
// The variable's numeric CODES come from the field's dictionary: the
// entries' own integers when EVERY entry is the canonical decimal spelling
// of an integer SPSS can hold exactly (|n| <= 2^53) — the SPSS-origin case,
// where the dictionary already holds the source codes. Otherwise, with an
// Order, each entry's code is its position in Order plus one (entries Order
// does not list follow, in byte-wise sorted order); with no Order, each
// entry's rank in byte-wise sorted dictionary order plus one — never the
// dictionary's first-seen order.
// Each code's LABEL is Labels[entry text] when present, else the entry
// text itself, so a positional code never loses the text it stands for; a
// label equal to the code's own decimal spelling (an integer entry with no
// table hit) is omitted, as is an empty one.
type ValueLabels struct {
	// Field is the cohort field name.
	Field string

	// Labels maps a dictionary entry's text to its value label. Nil
	// labels every code with its own dictionary text. On an integer-coded
	// field (no dictionary) the keys are the stored integers' decimal
	// spellings, every key is labelled, and nil is refused
	// (PULSE_LABEL_TABLE_NOT_ENUMERABLE).
	Labels map[string]string

	// Order is the entry order the codes follow — a label table's own
	// entry order. Nil codes by sorted dictionary order. Ignored on an
	// integer-coded field, whose stored integers are the codes.
	Order []string
}

// CompressionMode names a `.sav` data-section encoding on the write side —
// the `--compression` spelling. The zero value chooses nothing.
type CompressionMode string

const (
	// CompressionModeNone writes flat 8-byte elements (header flag 0).
	CompressionModeNone CompressionMode = "none"

	// CompressionModeBytecode writes SPSS bytecode compression (flag 1),
	// what SPSS's own SAVE writes and the default.
	CompressionModeBytecode CompressionMode = "bytecode"

	// CompressionModeZSAV writes the bytecode stream in zlib blocks behind
	// a ZHEADER / ZTRAILER index (flag 2, magic `$FL3`) — what SPSS 21+
	// writes into a `.zsav`.
	CompressionModeZSAV CompressionMode = "zsav"
)

// CompressionModes returns every CompressionMode, in flag order (none,
// bytecode, zsav). The slice is a fresh copy.
func CompressionModes() []CompressionMode {
	return []CompressionMode{CompressionModeNone, CompressionModeBytecode, CompressionModeZSAV}
}

// ParseCompression resolves a `--compression` spelling, case-folded and
// trimmed. An empty string is not an instruction and resolves to the zero
// CompressionMode. Anything outside the three names is
// PULSE_SPSS_COMPRESSION_INVALID rather than a guess at the nearest one: a
// misspelt "zsav" silently writing bytecode is a file the caller did not ask
// for.
func ParseCompression(s string) (CompressionMode, error) {
	m := CompressionMode(strings.ToLower(strings.TrimSpace(s)))
	switch m {
	case "", CompressionModeNone, CompressionModeBytecode, CompressionModeZSAV:
		return m, nil
	}
	return "", errors.NewCodedErrorWithDetails(errors.PULSE_SPSS_COMPRESSION_INVALID,
		"spss: compression "+strconv.Quote(s)+" is not a .sav encoding this writer emits; use none, bytecode or zsav",
		map[string]any{"option": "compression", "value": s})
}

// flag is the header compression flag a resolved mode writes.
func (m CompressionMode) flag() int32 {
	switch m {
	case CompressionModeNone:
		return compressionNone
	case CompressionModeZSAV:
		return compressionZSAV
	default:
		return compressionBytecode
	}
}

// HeaderCompression is the header compression flag these options select for
// a file written at path. It is what a caller passes as
// [DictionaryRequest.Compression], so the flag the header declares and the
// encoding the data section is written in are decided in one place.
//
// The precedence, first match wins:
//
//  1. an explicit Compression;
//  2. Uncompressed (the older alias for CompressionModeNone);
//  3. a `.zsav` extension on path (case-folded) — ZSAV;
//  4. otherwise SPSS bytecode, what SPSS's own SAVE writes.
//
// path may be empty (an in-memory writer), which skips rule 3. An explicit
// Compression beats the extension both ways: `--compression bytecode` into a
// `.zsav` writes a `$FL2` file, and a reader opens it by its magic, not its
// name. An invalid Compression spelling is PULSE_SPSS_COMPRESSION_INVALID.
func (o WriterOptions) HeaderCompression(path string) (int32, error) {
	m, err := ParseCompression(string(o.Compression))
	if err != nil {
		return 0, err
	}
	switch {
	case m != "":
		return m.flag(), nil
	case o.Uncompressed:
		return compressionNone, nil
	case strings.EqualFold(filepath.Ext(path), ".zsav"):
		return compressionZSAV, nil
	}
	return compressionBytecode, nil
}

// ---------------------------------------------------------------------------
// Resolution
// ---------------------------------------------------------------------------

// SidecarStatus is which of the four terminal states a sidecar
// resolution reached. It is a typed value rather than a bool pair so a
// consumer switching on it gets a compiler-visible arm per state.
type SidecarStatus int

const (
	// SidecarStatusUnknown is the zero value and is never a resolution
	// this package returns. It exists so a zero-valued struct cannot be
	// mistaken for a decided one.
	SidecarStatusUnknown SidecarStatus = iota

	// SidecarStatusPresent: a sidecar was found, read, validated and
	// confirmed to describe this cohort's current bytes. Document is
	// non-nil and is the authoritative source metadata.
	SidecarStatusPresent

	// SidecarStatusAbsent: no file exists at the sidecar's path. The
	// normal state for a cohort that was never SPSS-derived. Document is
	// nil and the caller synthesises a default dictionary.
	SidecarStatusAbsent

	// SidecarStatusIgnored: a sidecar exists and was not read, because
	// the caller set [WriterOptions.IgnoreSidecar]. Document is nil and
	// the caller synthesises a default dictionary, exactly as for
	// SidecarStatusAbsent — the two differ in what is TRUE, not in what
	// happens next.
	SidecarStatusIgnored
)

// String renders the status for diagnostics.
func (s SidecarStatus) String() string {
	switch s {
	case SidecarStatusPresent:
		return "present"
	case SidecarStatusAbsent:
		return "absent"
	case SidecarStatusIgnored:
		return "ignored"
	case SidecarStatusUnknown:
		return "unknown"
	default:
		return "SidecarStatus(" + strconv.Itoa(int(s)) + ")"
	}
}

// SidecarResolution is what [LoadSidecar] decided, and the whole of
// what a write path needs in order to know which dictionary to build.
//
// It is returned only when the export may proceed. A refusal — a stale
// or invalid sidecar with [WriterOptions.IgnoreSidecar] unset — is an
// ERROR return and no resolution at all, so there is no shape in which
// a caller can hold a resolution that says "do not export" and act on
// it by accident.
type SidecarResolution struct {
	// Cohort is the `.pulse` path the resolution is about.
	Cohort string

	// Path is the sidecar path that was consulted, derived by
	// [SidecarPath]. Reported for every status, including
	// SidecarStatusAbsent, where it is the path that was looked for.
	Path string

	// Status is the terminal state.
	Status SidecarStatus

	// Document is the validated, normalised sidecar. Non-nil if and
	// only if Status is SidecarStatusPresent — see [SidecarResolution.Synthesise].
	Document *Document

	// Warning is the coded diagnostic this resolution raised, nil for
	// SidecarStatusPresent. It is a *errors.CodedError so it can be
	// appended straight onto the warning slice the io/ reports carry
	// (ImportReport.SourceWarnings and its siblings), which is the
	// established channel for a non-fatal PULSE_SPSS_* diagnostic.
	Warning *errors.CodedError
}

// Synthesise reports whether the caller must build a default SPSS
// dictionary from the `.pulse` schema, because no trusted source
// metadata is available.
//
// It is the single question a write path asks, and it is a method
// rather than a `Document == nil` check at each call site so the
// "absent or ignored, same next step" rule is stated once. A nil
// receiver answers true: no resolution is not a licence to invent one.
func (r *SidecarResolution) Synthesise() bool { return r == nil || r.Document == nil }

// ---------------------------------------------------------------------------
// Load
// ---------------------------------------------------------------------------

// LoadSidecar resolves the metadata sidecar for cohortPath.
//
// It is the entry point for the SPSS write side and the only supported
// way to obtain a [Document] from disk. The order of its checks is the
// contract:
//
//  1. IgnoreSidecar set and a sidecar present -> SidecarStatusIgnored,
//     warning, no read. Checked before the read so an unreadable file
//     cannot block a caller who has opted out.
//  2. No file at the sidecar path -> SidecarStatusAbsent, warning.
//  3. Unreadable, not JSON, foreign `kind`, unknown `format_version`,
//     malformed fingerprint, or a broken parallel-array contract ->
//     PULSE_SPSS_SIDECAR_INVALID.
//  4. Cohort size moved since the sidecar was written, or its mtime
//     moved and its SHA-256 no longer matches -> PULSE_SPSS_SIDECAR_STALE.
//     An mtime drift over unchanged content passes (see the file
//     comment).
//  5. Otherwise SidecarStatusPresent, with the document normalised (see
//     [Document.Normalise]).
//
// Steps 3 and 4 are errors, not warnings, and there is no path on which
// a stale or unreadable document is applied anyway. IgnoreSidecar
// downgrades both to a SidecarStatusIgnored warning — but it reaches
// that decision at step 1, by NOT reading the file, so the downgrade is
// a property of the flag rather than of the failure, and the warning
// cannot say which refusal (if any) it silenced.
//
// The cohort itself must exist: staleness is a comparison and there is
// nothing to compare a sidecar against otherwise. A missing cohort is a
// DATA_FILE error, not a sidecar diagnostic.
func LoadSidecar(fsys afero.Fs, cohortPath string, opts WriterOptions) (*SidecarResolution, error) {
	if fsys == nil {
		return nil, errors.NewCodedErrorWithDetails(errors.DATA_FILE,
			"spss.LoadSidecar: no filesystem",
			map[string]any{errors.DetailSPSSCohort: cohortPath})
	}
	path := SidecarPath(cohortPath)

	exists, err := sidecarExists(fsys, path, cohortPath)
	if err != nil {
		return nil, err
	}

	// Step 1. The opt-out is honoured BEFORE the read, so that a
	// corrupt sidecar is as ignorable as a healthy one. See
	// WriterOptions.IgnoreSidecar.
	if opts.IgnoreSidecar && exists {
		return &SidecarResolution{
			Cohort:  cohortPath,
			Path:    path,
			Status:  SidecarStatusIgnored,
			Warning: sidecarWarning(errors.PULSE_SPSS_SIDECAR_IGNORED, cohortPath, path),
		}, nil
	}

	// Step 2. Absent is benign — and stays benign under IgnoreSidecar,
	// which has nothing to suppress. Reporting "ignored" for a file that
	// is not there would be as false as reporting "absent" for one that
	// is.
	if !exists {
		return &SidecarResolution{
			Cohort:  cohortPath,
			Path:    path,
			Status:  SidecarStatusAbsent,
			Warning: sidecarWarning(errors.PULSE_SPSS_SIDECAR_ABSENT, cohortPath, path),
		}, nil
	}

	// Step 3.
	doc, err := readSidecarDocument(fsys, cohortPath, path)
	if err != nil {
		return nil, err
	}

	// Step 4. The cheap O(1) pair; a hash only on an mtime drift. See
	// the file comment.
	if err := doc.checkFresh(fsys, cohortPath, path); err != nil {
		return nil, err
	}

	// Step 5.
	if why, ok := doc.normalise(); !ok {
		return nil, sidecarInvalid(cohortPath, path, why)
	}
	return &SidecarResolution{
		Cohort:   cohortPath,
		Path:     path,
		Status:   SidecarStatusPresent,
		Document: doc,
	}, nil
}

// sidecarExists reports whether a file sits at the sidecar path.
//
// A stat error that is NOT "does not exist" is surfaced rather than
// folded into `false`: an unreadable directory or a permissions fault
// is not the same fact as an absent sidecar, and treating it as one
// would let a machine-level problem quietly downgrade an export's
// fidelity.
func sidecarExists(fsys afero.Fs, path, cohortPath string) (bool, error) {
	_, err := fsys.Stat(path)
	switch {
	case err == nil:
		return true, nil
	case os.IsNotExist(err):
		return false, nil
	default:
		return false, errors.NewCodedErrorWithDetails(errors.DATA_FILE,
			"spss.LoadSidecar: stat "+path+": "+err.Error(),
			map[string]any{
				errors.DetailSPSSCohort:  cohortPath,
				errors.DetailSPSSSidecar: path,
			})
	}
}

// readSidecarDocument reads and structurally validates the document.
//
// Everything here is a statement about whether the file IS a sidecar
// this binary can read; nothing here consults the cohort. Freshness is
// a separate question asked afterwards, deliberately, so that an
// unreadable document reports what is wrong with it rather than being
// mislabelled stale.
func readSidecarDocument(fsys afero.Fs, cohortPath, path string) (*Document, error) {
	raw, err := afero.ReadFile(fsys, path)
	if err != nil {
		return nil, sidecarInvalid(cohortPath, path, "reading the file: "+err.Error())
	}
	var doc Document
	if err := stdjson.Unmarshal(raw, &doc); err != nil {
		return nil, sidecarInvalid(cohortPath, path, "the file is not valid sidecar JSON: "+err.Error())
	}
	// Kind first: a document from another producer is not a version
	// question, and "format_version 0 is not 1" would be a misleading
	// thing to say about a file that was never ours.
	if doc.Kind != SidecarKind {
		return nil, sidecarInvalid(cohortPath, path,
			"kind is "+strconv.Quote(doc.Kind)+", want "+strconv.Quote(SidecarKind))
	}
	// An unrecognised version is declined, never read optimistically. A
	// newer Pulse may have moved a slot this binary indexes, and
	// misreading a dictionary is worse than refusing one.
	if doc.FormatVersion != SidecarFormatVersion {
		return nil, sidecarInvalid(cohortPath, path,
			"format_version is "+strconv.Itoa(doc.FormatVersion)+", this binary reads "+strconv.Itoa(SidecarFormatVersion))
	}
	// A fingerprint that will not decode makes the authoritative verify
	// impossible, so the document cannot be trusted even if its cheap
	// pair happens to match.
	if _, ok := doc.Fingerprint.Digest(); !ok {
		return nil, sidecarInvalid(cohortPath, path,
			"the fingerprint sha256 is not a well-formed 32-byte digest")
	}
	return &doc, nil
}

// checkFresh is the staleness verdict: the cheap O(1) stat pair, and
// the content fingerprint when only the mtime moved (the file comment
// has the rule and why).
//
// Both halves of the pair are reported, because which one moved is
// diagnostic: a changed size means the cohort was rewritten; a changed
// mtime over a changed SHA-256 means it was rewritten in place to the
// same length. A changed mtime over the same SHA-256 is no change at
// all — the cohort was touched or copied — and keeps the sidecar.
func (d *Document) checkFresh(fsys afero.Fs, cohortPath, path string) error {
	info, err := fsys.Stat(cohortPath)
	if err != nil {
		// The cohort, not the sidecar. Staleness is a comparison and
		// there is nothing to compare against, so this is a plain file
		// fault rather than a sidecar verdict.
		return errors.NewCodedErrorWithDetails(errors.DATA_FILE,
			"spss.LoadSidecar: stat cohort "+cohortPath+": "+err.Error(),
			map[string]any{
				errors.DetailSPSSCohort:  cohortPath,
				errors.DetailSPSSSidecar: path,
			})
	}
	size := info.Size()
	if size < 0 {
		size = 0
	}
	gotSize, gotMod := uint64(size), info.ModTime().UnixNano()
	if gotSize == d.Fingerprint.SourceSize && gotMod == d.Fingerprint.SourceModTime {
		return nil
	}
	expected := map[string]any{
		"size":     d.Fingerprint.SourceSize,
		"mod_time": d.Fingerprint.SourceModTime,
	}
	actual := map[string]any{
		"size":     gotSize,
		"mod_time": gotMod,
	}
	what := "its byte size has"
	if gotSize != d.Fingerprint.SourceSize && gotMod != d.Fingerprint.SourceModTime {
		what = "its byte size and modification time have both"
	}
	if gotSize == d.Fingerprint.SourceSize {
		// Only the mtime moved: the fingerprint decides.
		want, _ := d.Fingerprint.Digest() // well-formed: readSidecarDocument refused otherwise
		got, err := hashCohort(fsys, cohortPath, path, "spss.LoadSidecar")
		if err != nil {
			return err
		}
		if got == want {
			return nil
		}
		what = "its contents (the modification time moved and the SHA-256 differs) have"
		expected["sha256"] = d.Fingerprint.SHA256
		actual["sha256"] = hex.EncodeToString(got[:])
	}
	return errors.NewCodedErrorWithDetails(errors.PULSE_SPSS_SIDECAR_STALE,
		"spss: the metadata sidecar "+path+" no longer matches the cohort "+cohortPath+
			" — "+what+
			" changed since the sidecar was written, so its SPSS dictionary describes a different"+
			" version of this data; applying it would produce a .sav that looks authoritative and is wrong",
		map[string]any{
			errors.DetailSPSSCohort:   cohortPath,
			errors.DetailSPSSSidecar:  path,
			errors.DetailSPSSExpected: expected,
			errors.DetailSPSSActual:   actual,
		})
}

// hashCohort computes the cohort's content fingerprint (the full-file
// SHA-256 the document records). op names the caller in a file fault.
func hashCohort(fsys afero.Fs, cohortPath, path, op string) (encx.Fingerprint, error) {
	f, err := fsys.Open(cohortPath)
	if err != nil {
		return encx.Fingerprint{}, errors.NewCodedErrorWithDetails(errors.DATA_FILE,
			op+": opening cohort "+cohortPath+": "+err.Error(),
			map[string]any{errors.DetailSPSSCohort: cohortPath, errors.DetailSPSSSidecar: path})
	}
	defer func() { _ = f.Close() }()
	return encx.ComputeFingerprint(f)
}

// ---------------------------------------------------------------------------
// Authoritative verification
// ---------------------------------------------------------------------------

// VerifyDigest recomputes the cohort's full SHA-256 and compares it
// against the one this document recorded.
//
// It is the authoritative freshness answer, and the mirror of what
// `pulse index verify` does for the sidecar point-lookup index: the
// read path trusts a full size+mtime match hash-free (hashing only on
// an mtime drift), and this is available for a verify-style pass that
// can afford to read the whole cohort. It closes the one gap the read
// path has — an in-place edit that preserves both size and mtime — at
// the cost of a full read on every call.
//
// A mismatch is PULSE_SPSS_SIDECAR_STALE, the same verdict the cheap
// check returns, because it is the same fact discovered more expensively.
func (d *Document) VerifyDigest(fsys afero.Fs, cohortPath string) error {
	if d == nil {
		return errors.NewCodedErrorWithDetails(errors.DATA_FILE,
			"spss.Document.VerifyDigest: no document",
			map[string]any{errors.DetailSPSSCohort: cohortPath})
	}
	path := SidecarPath(cohortPath)
	want, ok := d.Fingerprint.Digest()
	if !ok {
		return sidecarInvalid(cohortPath, path,
			"the fingerprint sha256 is not a well-formed 32-byte digest")
	}
	if fsys == nil {
		return errors.NewCodedErrorWithDetails(errors.DATA_FILE,
			"spss.Document.VerifyDigest: no filesystem",
			map[string]any{errors.DetailSPSSCohort: cohortPath})
	}
	got, ferr := hashCohort(fsys, cohortPath, path, "spss.Document.VerifyDigest")
	if ferr != nil {
		return ferr
	}
	if got == want {
		return nil
	}
	return errors.NewCodedErrorWithDetails(errors.PULSE_SPSS_SIDECAR_STALE,
		"spss: the metadata sidecar "+path+" records a different SHA-256 than the cohort "+
			cohortPath+" now hashes to — the cohort's contents changed after the sidecar was"+
			" written, so its SPSS dictionary describes a different version of this data",
		map[string]any{
			errors.DetailSPSSCohort:   cohortPath,
			errors.DetailSPSSSidecar:  path,
			errors.DetailSPSSExpected: map[string]any{"sha256": d.Fingerprint.SHA256},
			errors.DetailSPSSActual:   map[string]any{"sha256": hex.EncodeToString(got[:])},
		})
}

// ---------------------------------------------------------------------------
// Normalisation
// ---------------------------------------------------------------------------

// Normalise fills in what an OLDER document left implicit, so every
// consumer sees one shape regardless of which Pulse wrote the file.
//
// Today that is exactly one slot. MRSet.Fields — the short-name ->
// Pulse-field-name projection of a response set's member list — was
// added additively AFTER the document shape shipped, under
// `omitempty`, and SidecarFormatVersion did not move for it because
// nothing was renamed or removed. So the version cannot tell an older
// document from a newer one, and an ABSENT `fields` key means "this
// document predates the slot", never "this set has no members".
// Treating it as an error would reject every sidecar written before the
// slot existed; the correct reading is to resolve the short names here,
// exactly as the writer would have.
//
// A `fields` array that is PRESENT but not the same length as
// `variables` is a different matter and IS rejected. The two are a
// parallel array whose entire contract is that they are index-for-index
// — an MC set may legitimately name one variable twice, so a consumer
// cannot re-derive the pairing by matching — and silently repairing a
// broken one would hand the caller a member list bound to the wrong
// columns. That is precisely the silent misread the slot was added to
// prevent.
//
// Normalise is idempotent: a document that needs nothing is untouched,
// and running it twice changes nothing the first run did not.
func (d *Document) Normalise() error {
	if why, ok := d.normalise(); !ok {
		return errors.NewCodedError(errors.PULSE_SPSS_SIDECAR_INVALID,
			"spss: this metadata sidecar cannot be read — "+why)
	}
	return nil
}

// normalise is the shared implementation, reporting a reason rather
// than an error so LoadSidecar can attach the cohort and sidecar paths
// its caller needs without re-wrapping and double-prefixing a message.
func (d *Document) normalise() (string, bool) {
	if d == nil {
		return "", true
	}
	return d.Payload.resolveMRSetFields()
}

// resolveMRSetFields backfills the short-name -> field-name projection.
//
// The lookup mirrors setFieldResolver in sidecar_build.go exactly:
// case-insensitive, because SPSS variable names are, and FIRST
// declaration wins, because that is the rule the import applied when it
// assigned columns. A member naming a variable the document has no
// entry for resolves to "" — the same "" the writer emits for one — so
// an old document and a new one agree entry for entry.
func (p *Payload) resolveMRSetFields() (string, bool) {
	if len(p.MultipleResponseSets) == 0 {
		return "", true
	}
	var byShortName map[string]string
	for i := range p.MultipleResponseSets {
		set := &p.MultipleResponseSets[i]
		if len(set.Fields) == len(set.Variables) {
			// Already resolved (or both empty). Nothing to do, and
			// nothing to second-guess: the writer's own resolution wins
			// over any re-derivation here.
			continue
		}
		if len(set.Fields) != 0 {
			return "multiple_response_sets[" + strconv.Itoa(i) + "] " + strconv.Quote(set.Name) +
				": fields has " + strconv.Itoa(len(set.Fields)) + " entries and variables has " +
				strconv.Itoa(len(set.Variables)) +
				"; they are a parallel array and must be index-for-index", false
		}
		if byShortName == nil {
			byShortName = make(map[string]string, len(p.Variables))
			for _, v := range p.Variables {
				key := strings.ToUpper(v.ShortName)
				if key == "" {
					continue
				}
				if _, dup := byShortName[key]; dup {
					continue
				}
				byShortName[key] = v.Name
			}
		}
		set.Fields = make([]string, len(set.Variables))
		for j, short := range set.Variables {
			set.Fields[j] = byShortName[strings.ToUpper(short)]
		}
	}
	return "", true
}

// ---------------------------------------------------------------------------
// Diagnostic constructors
// ---------------------------------------------------------------------------

// sidecarWarning builds one of the two non-fatal sidecar diagnostics.
//
// Both name the cohort and the sidecar path and nothing else. In
// particular an IGNORED warning does NOT say whether it suppressed a
// refusal or a healthy document, because LoadSidecar genuinely does not
// know — the flag skips the read, which is what makes it a total escape
// hatch — and a detail that could only ever be guessed at is worse than
// an absent one.
func sidecarWarning(code errors.Code, cohortPath, path string) *errors.CodedError {
	details := map[string]any{
		errors.DetailSPSSCohort:  cohortPath,
		errors.DetailSPSSSidecar: path,
	}
	var msg string
	switch code {
	case errors.PULSE_SPSS_SIDECAR_ABSENT:
		msg = "spss: no metadata sidecar found at " + path + "; the export will synthesise a" +
			" default SPSS dictionary from the .pulse schema alone, so value labels, measure" +
			" levels, print formats and missing-value specifications will not be restated." +
			" This is the normal state for a cohort that was never SPSS-derived"
	default:
		msg = "spss: the metadata sidecar " + path + " was not read because --ignore-sidecar was" +
			" set; the export will synthesise a default SPSS dictionary from the .pulse schema alone"
	}
	return errors.NewCodedErrorWithDetails(code, msg, details)
}

// sidecarInvalid builds the PULSE_SPSS_SIDECAR_INVALID refusal.
func sidecarInvalid(cohortPath, path, why string) error {
	return errors.NewCodedErrorWithDetails(errors.PULSE_SPSS_SIDECAR_INVALID,
		"spss: "+path+" is not a metadata sidecar this binary can read — "+why,
		map[string]any{
			errors.DetailSPSSCohort:  cohortPath,
			errors.DetailSPSSSidecar: path,
		})
}
