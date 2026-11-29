package service

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"time"

	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	descx "github.com/frankbardon/pulse/internal/descriptor"
	encx "github.com/frankbardon/pulse/internal/encoding"
	"github.com/frankbardon/pulse/internal/fs"
	"github.com/frankbardon/pulse/internal/limits"
	"github.com/frankbardon/pulse/internal/mergegate"
	"github.com/frankbardon/pulse/internal/model"
	"github.com/frankbardon/pulse/internal/processing"
	"github.com/frankbardon/pulse/internal/slotfail"
	"github.com/frankbardon/pulse/internal/sweep"
	"github.com/frankbardon/pulse/internal/temporal"
	"github.com/frankbardon/pulse/observe"
	"github.com/frankbardon/pulse/types"
	"github.com/spf13/afero"
)

// Service is the orchestration layer connecting filesystem, encoding, and processing.
type Service struct {
	fs                *fs.Config
	disableDefaults   bool
	disableComponents bool
	projectBuffered   bool
	// extensions is the runtime registry every engine path resolves
	// operators through: baseExtensions scoped by the instance feature
	// set (see rescopeExtensions). Never assign it directly.
	extensions     *processing.ExtensionRegistry
	baseExtensions *processing.ExtensionRegistry
	instance       *descx.InstanceSnapshot

	// shardWorkers caps the per-shard parallel worker pool the Process
	// path spawns when a request is mergeable per
	// processing.CanMergeRequestWithExtensions. Zero is interpreted as
	// runtime.NumCPU() at dispatch time; 1 forces strictly serial
	// execution. The reducer caps spawn count at the shard count
	// regardless of this knob.
	shardWorkers int

	// distinctLimit / distinctDisabled steer the per-shard distinct
	// counts every archive writer records (shard_distinct.go): the
	// per-field key cap (0 = encx.DefaultDistinctLimit) and the opt-out.
	distinctLimit    int
	distinctDisabled bool

	// limits is the instance's effective resource limits, installed by
	// pulse.New through SetLimits. Nil: the built-in defaults.
	limits *limits.Limits

	// entryHook, when set (tests only), runs inside BoundRequest with
	// the ctx every RequestTimeout entry hands its run — bounded or not
	// — so a test can wait out a tiny deadline deterministically.
	entryHook func(ctx context.Context)

	// clock, when set (tests only), is the RequestTimeout start time
	// BoundRequest reads instead of time.Now — a frozen clock gives every
	// nested entry the outer entry's deadline exactly, as a coarse
	// platform clock does.
	clock func() time.Time

	// appendSeam, when set (tests only), observes the in-place tail
	// append of AddShard (shard_append.go) so a crash test can snapshot
	// the files at every phase.
	appendSeam *appendSeam

	// decodeWorkers caps the per-cohort parallel decode worker pool
	// the buffered Process path spawns when the cohort exceeds
	// parallelDecodeRecordThreshold and the request is mergeable.
	// Zero is interpreted as runtime.NumCPU() at dispatch time; 1
	// forces strictly serial execution. Cohorts below the threshold
	// stay serial regardless of this knob. Matches
	// pulse.Options.DecodeWorkers.
	decodeWorkers int

	// strict promotes runtime request-validation warnings into hard
	// errors. Currently governs the categorical-aggregation check in
	// Process; matches pulse.Options.Strict.
	strict bool

	// autoLabels are default LabelBindings injected into every read
	// request before validation. Each is applied only when its field is
	// present + categorical in the target cohort's schema and the caller
	// has not already bound that field — so a default that does not fit a
	// given cohort is silently skipped rather than failing the request.
	// Matches pulse.Options.AutoLabels.
	autoLabels []*types.LabelBinding

	// echoRequest causes ProcessChain to capture per-stage normalized
	// requests into ChainResponse.NormalizedRequest, and Compose the
	// effective (sweep-expanded) request into
	// ComposedResponse.NormalizedRequest, so the CLI / MCP boundary can
	// publish them on the envelope. Other execution paths
	// (Process, Compose, Facet, Sample) keep the in-place defaults
	// mutation behavior — the boundary clones for echo purposes itself.
	// Matches pulse.Options.EchoRequest.
	echoRequest bool

	// disableCrosstabFusion forces processCrosstab to skip the fused
	// streaming dispatch and always take the buffered RunCrosstab
	// path. Default false (fusion engages when the gate accepts).
	// Used by the equivalence test below to compare fused vs buffered
	// output byte-for-byte; embedders set it through
	// pulse.Options.DisableCrosstabFusion at pulse.New time.
	disableCrosstabFusion bool

	// fingerprints memoises each cohort file's content digest against
	// the (size, mtime) pair it was computed under, so the read-path
	// freshness fall-through (classifyIndexFreshness) pays a whole-file
	// hash once per distinct stat rather than once per point lookup.
	// Zero value is usable — the map is lazily created under the mutex.
	fingerprints *cohortFingerprintCache

	// defaultZone is pulse.Options.DefaultTimeZone ("" = UTC) and zones
	// the per-instance zone cache; both feed resolveZones.
	defaultZone string
	zones       *temporal.Cache

	// defaultWeight is pulse.Options.DefaultWeight (nil = none); it
	// feeds resolveWeights and the projected field set.
	defaultWeight *types.WeightSpec

	// defaultMultiplicity is pulse.Options.DefaultMultiplicity (nil =
	// none); it feeds resolveMultiplicity.
	defaultMultiplicity *types.Multiplicity

	// populations are the instance's registered populations
	// (pulse.Options.Extensions.Populations + the populations
	// directory), bound as vector fits beneath every request's own
	// bindings; nil binds nothing. Frozen at pulse.New.
	populations *model.Set

	// disablePanicRecovery is pulse.Options.DisablePanicRecovery for
	// this instance: when true a panic on an engine worker goroutine
	// (parallel decode, parallel shards, ComposeParallel slots, compose
	// fits) re-panics with the original value instead of returning
	// PROCESSING_PANIC (recoverInto). Installed by
	// SetDisablePanicRecovery; New seeds it from
	// testForcePanicRecoveryOff.
	disablePanicRecovery bool
}

// SetDisableCrosstabFusion toggles the fused-crosstab dispatch in
// processCrosstab. When true, every crosstab request takes the
// buffered RunCrosstab path even when CanFuseCrosstab would accept
// it. Exposed so the equivalence test in internal/service/crosstab_fused_test.go
// can drive the same request through both paths and assert
// byte-equal output without relying on internals.
func (s *Service) SetDisableCrosstabFusion(disabled bool) {
	s.disableCrosstabFusion = disabled
}

// CrosstabFusionDisabled reports whether the fused-crosstab dispatch is
// switched off (SetDisableCrosstabFusion / pulse.Options.DisableCrosstabFusion).
func (s *Service) CrosstabFusionDisabled() bool { return s.disableCrosstabFusion }

// New creates a new Service with the given filesystem configuration.
// Smart-defaults resolution runs by default; call DisableDefaults to opt
// out per instance (or pass pulse.Options{DisableDefaults: true} via the
// facade).
func New(fsConfig *fs.Config) *Service {
	return &Service{fs: fsConfig, disablePanicRecovery: testForcePanicRecoveryOff, fingerprints: &cohortFingerprintCache{}}
}

// testForcePanicRecoveryOff is a test-only override, never set in
// production: this package's TestMain sets it so every Service its
// tests build through New re-panics a worker panic (an engine bug
// crashes the test that hit it). The panic suite
// (panic_recovery*_test.go) re-enables recovery per instance with
// SetDisablePanicRecovery(false).
var testForcePanicRecoveryOff bool

// SetDisablePanicRecovery installs pulse.Options.DisablePanicRecovery
// for this instance. False (the production default) recovers a panic
// on an engine worker goroutine into PROCESSING_PANIC returned through
// the pool's error path, siblings cancelled; true re-panics it with the
// original value. Per instance — never a package global.
func (s *Service) SetDisablePanicRecovery(disabled bool) {
	s.disablePanicRecovery = disabled
}

// PanicRecoveryDisabled reports SetDisablePanicRecovery.
func (s *Service) PanicRecoveryDisabled() bool { return s.disablePanicRecovery }

// SetDisableDefaults toggles the smart-defaults pass. Predict still
// computes and reports DefaultsApplied independently; this flag governs
// only what the runtime mutates before Process / Compose execution.
func (s *Service) SetDisableDefaults(disabled bool) {
	s.disableDefaults = disabled
}

// DefaultsDisabled reports SetDisableDefaults, so the facade's predict
// validates the request the runtime will execute.
func (s *Service) DefaultsDisabled() bool { return s.disableDefaults }

// SetDisableComponents toggles the engine-level default for
// Response.Components emission. When true, every Process /
// Compose / ProcessChain / Facet response on this service skips the
// Components block unless the per-request Request.DisableComponents
// pointer forces the opposite decision. See pulse.Options.DisableComponents
// for the full contract.
func (s *Service) SetDisableComponents(disabled bool) {
	s.disableComponents = disabled
}

// DisableComponents reports the engine-level setting.
func (s *Service) DisableComponents() bool {
	return s.disableComponents
}

// SetProjectBufferedFields enables buffered-decode field projection.
// When enabled the streaming iterator computes the set of fields a
// request actually reads (NeededFields) and skips map writes for
// fields outside that set. Per-record memory drops proportional to
// the projection ratio; decode CPU is unchanged. Default is false at
// the engine; pulse.New turns it on unless Options.DisableProjection.
//
// Extension operators without a registered FieldInputs hook widen
// the projection to "every field" automatically — projection is
// always a strict superset of the fields actually consumed, so it
// can never produce a wrong answer.
func (s *Service) SetProjectBufferedFields(enabled bool) {
	s.projectBuffered = enabled
}

// ProjectBufferedFields reports the current setting. Read by callers
// that need to know whether to compute NeededFields ahead of time.
func (s *Service) ProjectBufferedFields() bool {
	return s.projectBuffered
}

// SetExtensions installs an ExtensionRegistry containing embedder-
// registered operator overlays. The registry is read-only after this
// call; pass nil to clear. The processor consults this registry
// before falling through to built-in factories. The installed
// instance snapshot's hidden names are applied on top (either call
// order works).
func (s *Service) SetExtensions(r *processing.ExtensionRegistry) {
	s.baseExtensions = r
	s.rescopeExtensions()
}

// rescopeExtensions derives the runtime registry from the installed
// extensions and the instance feature set: a scoped snapshot that hides
// anything makes every operator it hides resolve as never registered
// (processing.ExtensionRegistry.WithHidden). Without hidden names the
// installed registry is used as-is — nil stays nil.
func (s *Service) rescopeExtensions() {
	var hidden func(string) bool
	if inst := s.instance; inst != nil && len(inst.HiddenNames()) > 0 {
		hidden = inst.Hidden
	}
	s.extensions = s.baseExtensions.WithHidden(hidden)
}

// Extensions returns the installed ExtensionRegistry, or nil when no
// extensions are registered. Exposed for descriptor/manifest emission
// and MCP schema-binding paths.
func (s *Service) Extensions() *processing.ExtensionRegistry {
	return s.extensions
}

// SetShardWorkers configures the per-shard parallel worker pool cap.
// Zero falls back to runtime.NumCPU() at dispatch time; 1 disables
// parallelism (strictly serial path). Negative values are not
// rejected here — pulse.New() performs that validation at the public
// API boundary.
func (s *Service) SetShardWorkers(n int) {
	s.shardWorkers = n
}

// SetLimits installs the instance's effective (resolved, validated)
// resource limits. pulse.New resolves and validates them; this setter
// stores them as given.
func (s *Service) SetLimits(l limits.Limits) {
	s.limits = &l
}

// Limits returns the effective resource limits — the built-in defaults
// when SetLimits was never called. The result is a copy.
func (s *Service) Limits() limits.Limits {
	if s.limits == nil {
		return limits.Defaults()
	}
	return *s.limits
}

// ShardWorkers returns the configured cap. Exposed for tests and the
// shard-reduce orchestrator.
func (s *Service) ShardWorkers() int {
	return s.shardWorkers
}

// parallelDecodeRecordThreshold is the minimum cohort record count
// for the buffered Process path to consider per-segment parallel
// decode. Below this floor, worker spawn + state-merge overhead
// dominates the savings from segmenting decode, so the path stays
// serial regardless of decodeWorkers. Chosen to match the in-tree
// BenchmarkBufferedProcessWideCohort row count (100K) where the
// parallel decode win first becomes measurable on the canonical
// reference cohort. Predict reads the same figure
// (limits.ParallelDecodeRecordThreshold, descriptor DecodeFanOut).
const parallelDecodeRecordThreshold = limits.ParallelDecodeRecordThreshold

// SetDecodeWorkers configures the per-cohort parallel decode worker
// pool cap used by the buffered Process path. Zero falls back to
// runtime.NumCPU() at dispatch time when the cohort exceeds
// parallelDecodeRecordThreshold; 1 disables parallelism (strictly
// serial path). Negative values are not rejected here — pulse.New()
// performs that validation at the public API boundary.
func (s *Service) SetDecodeWorkers(n int) {
	s.decodeWorkers = n
}

// DecodeWorkers returns the configured cap. Exposed for tests and
// the buffered-decode orchestrator.
func (s *Service) DecodeWorkers() int {
	return s.decodeWorkers
}

// SetStrict toggles the strict request-validation flag: warnings the
// runtime raises (weighting, vectors) become errors.
func (s *Service) SetStrict(strict bool) {
	s.strict = strict
}

// Strict reports the current strict-validation setting.
func (s *Service) Strict() bool {
	return s.strict
}

// SetAutoLabels installs the default LabelBindings injected into read
// requests before validation. Pass nil to clear. See the autoLabels
// field and applyAutoLabels for the schema-aware filtering applied per
// request. Matches pulse.Options.AutoLabels.
func (s *Service) SetAutoLabels(bindings []*types.LabelBinding) {
	s.autoLabels = bindings
}

// AutoLabels returns the configured default bindings. Exposed for tests.
func (s *Service) AutoLabels() []*types.LabelBinding {
	return s.autoLabels
}

// SetEchoRequest toggles per-stage normalized-request capture in
// ProcessChain. When true, ChainResponse carries a NormalizedRequest
// snapshot built during execution; when false, that field is nil.
// Matches pulse.Options.EchoRequest.
func (s *Service) SetEchoRequest(enabled bool) {
	s.echoRequest = enabled
}

// EchoRequest reports the current echo setting.
func (s *Service) EchoRequest() bool {
	return s.echoRequest
}

// SetInstanceSnapshot installs the instance's no-execute view — its
// extension projection plus its resolved feature set and digest.
// pulse.New populates this alongside SetExtensions. Pass nil to clear.
func (s *Service) SetInstanceSnapshot(snap *descx.InstanceSnapshot) {
	s.instance = snap
	s.rescopeExtensions()
}

// scopeRefusal rewrites a refusal leaving the service so its remedy
// prose names only operators the instance offers
// (processing.ExtensionRegistry.ScopeRefusal). Every request entry
// point returns through it; an instance without a feature profile is
// untouched.
func (s *Service) scopeRefusal(err error) error {
	return s.extensions.ScopeRefusal(err)
}

// InstanceSnapshot returns the installed instance snapshot. A nil
// result is unscoped: every feature enabled, no extensions.
func (s *Service) InstanceSnapshot() *descx.InstanceSnapshot {
	return s.instance
}

// slotRefusal is the request-slot gate (descx.SlotRefusal) against this
// service's instance: a capability-gated slot the instance hides is
// refused as PULSE_REQUEST_UNKNOWN_FIELD. Every funnel runs it before
// any other request check, the point an unknown JSON key is refused.
func (s *Service) slotRefusal(v any) error {
	return descx.SlotRefusal(v, s.instance)
}

// SetExtensionsSnapshot installs an extension projection with NO feature
// scoping (descx.UnscopedInstanceSnapshot). For callers that wire a
// service by hand; pulse.New uses SetInstanceSnapshot.
func (s *Service) SetExtensionsSnapshot(snap *descx.ExtensionsSnapshot) {
	s.instance = descx.UnscopedInstanceSnapshot(snap)
	s.rescopeExtensions()
}

// ExtensionsSnapshot returns the descriptor-side projection of the
// registered (visible) extensions, or nil when none are installed.
func (s *Service) ExtensionsSnapshot() *descx.ExtensionsSnapshot {
	return s.instance.Extensions()
}

// expandItems expands every item for_each of req IN PLACE — its
// Features, Attributes, Windows, Aggregations and Matrices become the
// expanded lists, as smart
// defaults resolve in place — through descx.ExpandRequestItems against
// this service's limits. A for_each-free request is untouched (after
// the same MaxDerivedColumns check over its plain items); expanding an
// already-expanded request is a no-op.
func (s *Service) expandItems(req *types.Request) error {
	out, _, _, err := descx.ExpandRequestItems(req, s.Limits(), s.sweepOptions(req))
	if err != nil {
		return err
	}
	if out != req {
		req.Features, req.Attributes, req.Windows = out.Features, out.Attributes, out.Windows
		req.Aggregations, req.Matrices = out.Aggregations, out.Matrices
	}
	return nil
}

// sweepOptions is the instance facts req's item for_each expansion
// judges with: the visible extensions' expression-capable params keys
// (ExtensionRegistry.ScalarParamsByOperator), so an axis token in one is
// PULSE_FOR_EACH_EXPR_SPLICE exactly as predict's
// InstanceSnapshot.SweepOptions refuses it. Built only when req fans
// out: the for_each-free path never reads it.
func (s *Service) sweepOptions(req *types.Request) sweep.Options {
	if !sweep.HasForEach(req) {
		return sweep.Options{}
	}
	return sweep.Options{ExprParams: s.extensions.ScalarParamsByOperator()}
}

// composeSweepOptions is sweepOptions for a compose batch's sweep
// (PULSE_SWEEP_EXPR_SPLICE): built only when the batch sweeps.
func (s *Service) composeSweepOptions(c *types.ComposedRequest) sweep.Options {
	if c == nil || c.Sweep == nil {
		return sweep.Options{}
	}
	return sweep.Options{ExprParams: s.extensions.ScalarParamsByOperator()}
}

// applyDefaults runs descriptor.ResolveDefaults against the cohort schema
// unless defaults are disabled on this Service. Mutates req in place.
func (s *Service) applyDefaults(req *types.Request, schema *encoding.Schema) {
	if s.disableDefaults || req == nil || schema == nil {
		return
	}
	descx.ResolveDefaults(req, schema, s.instance)
}

// Open reads a .pulse file and returns a Cohort with the parsed schema.
// Dispatches on the file's leading magic bytes:
//
//   - "PULSE\x00\x00\x00" (single-file cohort) — reads header + schema
//     directly from the file. Shards is empty.
//   - "PK\x03\x04" (zip archive) — parses the zip central directory,
//     reads the canonical schema from the reserved `_schema.pulse`
//     entry, and populates Shards with every other entry in
//     central-directory order. RecordCount is populated from
//     `_schema.pulse` metadata or shard headers.
//
// Returns PULSE_ARCHIVE_MAGIC_INVALID when the file matches neither
// magic, PULSE_ARCHIVE_CORRUPT when the zip EOCD or central directory
// is unreadable, and PULSE_SHARD_MISSING when an archive lacks the
// reserved `_schema.pulse` entry.
func (s *Service) Open(ctx context.Context, path string) (*Cohort, error) {
	return s.open(ctx, path, false)
}

// OpenExact is Open for a no-execute caller (predict's schema loader):
// headReader's over-reading buffer is off, so not one byte past the
// schema end is read — the predict contract "header + schema, never
// records". The decode is still buffered: encoding.ReadSchema fetches
// only the bytes the lengths decoded so far prove belong to the schema
// block, so a huge inline dictionary costs a few hundred reads, not two
// per entry. Open instead decodes through headReader, which over-reads
// up to one chunk into the payload for fewer reads still. The decoded
// Cohort is the same either way.
func (s *Service) OpenExact(ctx context.Context, path string) (*Cohort, error) {
	return s.open(ctx, path, true)
}

func (s *Service) open(ctx context.Context, path string, exact bool) (*Cohort, error) {
	// Anchor syntax: "archive.pulse#shard.pulse" opens one shard inside
	// the archive as a single-shard cohort. Recognised before the magic
	// dispatch so anchored facades (Process, Sample, Facet, ...) reach
	// the right code path.
	if archivePath, anchor, ok := splitAnchorPath(path); ok {
		return s.OpenAnchor(ctx, archivePath, anchor)
	}

	// Streaming open: read only the 4-byte magic prefix to discriminate
	// between single-file (.pulse) and shard archive (Zip64) layouts.
	// The single-file branch then advances through the 9-byte header +
	// schema block without ever materializing the record payload — on
	// large cohorts (hundreds of MB) this turns an O(file size) alloc
	// into an O(header + schema) read. The shard archive branch reads
	// the zip central directory at the file's tail by random access on
	// the same handle (archiveFromFile), then the canonical entry and
	// each shard's header — never a shard payload.
	f, err := s.fs.Fs().Open(path)
	if err != nil {
		return nil, errors.WrapCodedError(err, errors.SERVICE_RESOURCE,
			fmt.Sprintf("opening cohort file: %s", path))
	}
	defer f.Close()

	var magic [4]byte
	n, err := io.ReadFull(f, magic[:])
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return nil, errors.WrapCodedError(err, errors.SERVICE_RESOURCE,
			fmt.Sprintf("reading magic prefix from cohort file: %s", path))
	}
	if n >= 4 && magic[0] == 'P' && magic[1] == 'K' && magic[2] == 0x03 && magic[3] == 0x04 {
		// Shard archive: random access over this handle. The deferred
		// Close above releases it once the directory and headers are read.
		// An interrupted append is refused first; Open never repairs.
		if jerr := encx.RefuseIncompleteAppend(s.fs.Fs(), path); jerr != nil {
			return nil, jerr
		}
		a, aerr := archiveFromFile(f, path)
		if aerr != nil {
			return nil, aerr
		}
		return s.openArchive(path, a)
	}

	// Single-file branch: headReader replays the already-consumed magic
	// bytes so ReadHeader sees the full 9-byte prefix, then ReadSchema
	// decodes field descriptors + inline dictionary blocks through its
	// bounded chunked buffer: unbuffered, every inline dictionary entry
	// cost two reads off the handle (~0.45 s at 600k entries). The
	// over-read past the schema end is at most one chunk (headReader),
	// and the handle is closed on return. exact (OpenExact) disables the
	// buffer: every read then goes straight to the handle, through
	// ReadSchema's own buffer, which stops exactly at the schema end.
	r := newHeadReader(f, magic[:n], exact)

	pulseVersion, err := encoding.ReadHeader(r)
	if err != nil {
		// A zstd transfer artifact keeps its own code: "decompress
		// first" is the fix, and ENCODING_INVALID would hide it.
		if errors.HasCode(err, errors.PULSE_COHORT_COMPRESSED) {
			return nil, err
		}
		// Keep the cause's message: Error() prints only the outermost
		// message, and an unsupported format version must say so (and
		// that a newer Pulse is needed) rather than just "invalid".
		return nil, errors.WrapCodedError(err, errors.ENCODING_INVALID,
			fmt.Sprintf("invalid pulse file: %s: %s", path, err.Error()))
	}

	schema, err := encoding.ReadSchema(r, pulseVersion)
	if err != nil {
		return nil, errors.WrapCodedError(err, errors.ENCODING_INVALID,
			fmt.Sprintf("reading schema from: %s", path))
	}

	// The payload starts where the parse stopped: the bytes headReader
	// handed the parser (counted ABOVE its buffer, from the file's first
	// byte), never the handle's position, which the buffer has moved up
	// to one chunk further. Recorded so the parallel-decode dispatch
	// counts records from the file length without decoding the schema —
	// and every inline dictionary — a second time (openedRecordCount).
	return &Cohort{
		path:          path,
		schema:        schema,
		fs:            s.fs.Fs(),
		payloadOffset: r.consumed,
	}, nil
}

// OpenAnchor opens a single shard inside a Pulse shard archive as if
// it were a standalone single-file `.pulse` cohort. The schema is
// read from the shard's own header (NOT the archive's canonical
// schema) so anchor-addressed shards stand alone for the purposes of
// facade methods. Shards is empty on the returned Cohort.
//
// Errors:
//   - PULSE_ARCHIVE_MAGIC_INVALID — archivePath is not a Pulse shard archive.
//   - PULSE_SHARD_MISSING — the named entry is not present in the archive.
//   - PULSE_SHARD_RESERVED_NAME — entry is the reserved `_schema.pulse`.
//   - PULSE_SHARD_HEADER_INVALID / ENCODING_INVALID — the shard payload is malformed.
func (s *Service) OpenAnchor(_ context.Context, archivePath, entry string) (*Cohort, error) {
	if err := encx.RefuseReservedAnchor(entry); err != nil {
		return nil, err
	}
	a, err := openArchiveFile(s.fs.Fs(), archivePath)
	if err != nil {
		return nil, err
	}
	defer a.Close()

	// The anchored cohort serves the shard by path (streamingIterator
	// re-opens it), so a backing afero.Fs answers "<archive>#<entry>":
	// for a stored entry, a SectionReader at its data offset over a
	// fresh archive handle per open (no shard byte is read here); a
	// deflated third-party entry is inflated into memory, its only form.
	anchorPath := archivePath + "#" + entry
	overlay, err := s.anchorOverlayFor(a, anchorPath, entry)
	if err != nil {
		return nil, err
	}
	sf, err := overlay.Open(anchorPath)
	if err != nil {
		return nil, err
	}
	defer sf.Close()
	r := bufio.NewReader(sf)
	pulseVersion, err := encoding.ReadHeader(r)
	if err != nil {
		return nil, errors.WrapCodedError(err, errors.PULSE_SHARD_HEADER_INVALID,
			fmt.Sprintf("invalid shard header for anchor: %s#%s", archivePath, entry))
	}
	schema, err := encoding.ReadSchema(r, pulseVersion)
	if err != nil {
		return nil, errors.WrapCodedError(err, errors.ENCODING_INVALID,
			fmt.Sprintf("reading shard schema for anchor: %s#%s", archivePath, entry))
	}

	return &Cohort{
		path:          anchorPath,
		schema:        schema,
		fs:            overlay,
		anchorArchive: archivePath,
		anchorEntry:   entry,
		// No archive terms: the anchored run reads only its shard, so
		// the memory estimate charges it as a single file (predict
		// does the same over the extracted shard's bytes).
	}, nil
}

// anchorOverlayFor builds the anchored cohort's backing fs: the stored
// entry as a section of the archive (a fresh handle per open, so the
// cohort holds no file handle between scans), or — for a deflated
// third-party entry — its inflated bytes.
func (s *Service) anchorOverlayFor(a *archiveFile, anchorPath, entry string) (afero.Fs, error) {
	if _, err := a.arch.OpenAt(entry); err != nil {
		return nil, err // PULSE_SHARD_MISSING
	}
	if a.arch.IsStored(entry) {
		var off, size int64
		for _, e := range a.arch.Entries() {
			if e.Name == entry {
				off, size = e.Offset, e.Size
				break
			}
		}
		return newAnchorSectionOverlay(s.fs.Fs(), anchorPath, a.path, off, size), nil
	}
	rc, err := a.arch.Open(entry)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	payload, err := io.ReadAll(rc)
	if err != nil {
		return nil, errors.WrapCodedError(err, errors.ENCODING_IO,
			fmt.Sprintf("reading anchored shard %q from %s", entry, a.path))
	}
	return newAnchorOverlay(s.fs.Fs(), anchorPath, payload), nil
}

// openArchive reads an opened Pulse shard archive (its central
// directory already parsed, archiveFile) and constructs a
// Cohort whose Schema reads from the archive's reserved
// `_schema.pulse` entry and whose Shards slice enumerates every
// non-reserved entry in central-directory order.
//
// Record counts on every ShardEntry are populated by peeking each
// shard's own header — that is the authoritative source per the
// design contract (§3 of the sharding placeholder). The
// `_schema.pulse` extension's AggregateRecordCount is a cached
// sanity check; the per-shard headers win.
func (s *Service) openArchive(path string, a *archiveFile) (*Cohort, error) {
	arch := a.arch

	// Read canonical schema + sharding metadata from the reserved
	// _schema.pulse entry via ReadSchemaDoc.
	rc, err := arch.Open(encx.ReservedSchemaName)
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	doc, err := encx.ReadSchemaDoc(rc)
	if err != nil {
		return nil, errors.WrapCodedError(err, errors.ENCODING_INVALID,
			fmt.Sprintf("reading schema doc from %s in archive: %s",
				encx.ReservedSchemaName, path))
	}

	// Enumerate shard entries — every entry except the reserved
	// schema. Per-shard RecordCount comes from peeking each shard's
	// header.
	entries := arch.Entries()
	shards := make([]ShardEntry, 0, len(entries))
	for _, e := range entries {
		if e.Name == encx.ReservedSchemaName {
			continue
		}
		count, perr := arch.PeekShardRecordCount(e.Name)
		if perr != nil {
			return nil, perr
		}
		shards = append(shards, ShardEntry{
			Filename:    e.Name,
			RecordCount: count,
		})
	}

	return &Cohort{
		path:           path,
		schema:         doc.Schema,
		fs:             s.fs.Fs(),
		shards:         shards,
		directoryBytes: a.arch.DirectoryBytes(),
	}, nil
}

// Process executes a single request against the specified cohort.
// Records are streamed from disk — the full file is never held in memory as raw bytes
// alongside the decoded records.
func (s *Service) Process(ctx context.Context, req *types.Request) (*types.Response, error) {
	ctx, release := s.BoundRequest(ctx)
	defer release()
	resp, err := s.process(ctx, req)
	return resp, s.scopeRefusal(MapRequestTimeout(ctx, err))
}

func (s *Service) process(ctx context.Context, req *types.Request) (*types.Response, error) {
	if req.Cohort == nil && len(req.Union) == 0 {
		return nil, errors.NewCodedError(errors.SERVICE_VALIDATION, "request cohort is required")
	}
	// Every expression of this run folds the request's params: the
	// arms below compile through the per-request registry.
	s = s.forRequest(req)
	// A Compose fit's adstock sink is this run's alone: cleared on ctx
	// so no nested run fills it (adstock_lineage.go).
	sink := adstockSinkFrom(ctx)
	if sink != nil {
		ctx = withAdstockSink(ctx, nil)
	}

	// A slot the instance hides is an unknown field. It runs before the
	// join-count rule and the crosstab / joins dispatch below, so a
	// hidden slot never reaches the code that would execute it.
	if err := s.slotRefusal(req); err != nil {
		return nil, markLocated(err)
	}
	// The union rules, as predict runs them right after the slot gate
	// (descx.UnionExecRefusal): a valid union is read as one cohort by
	// the dispatch below (openRequestCohort) — a join's left side
	// included.
	if err := descx.UnionExecRefusal(req); err != nil {
		return nil, err
	}
	// Every item for_each expands next, before any other check reads
	// the item lists (descx.ExpandRequestItems — the expansion predict
	// runs, with the MaxDerivedColumns preflight before any item
	// renders).
	if err := s.expandItems(req); err != nil {
		return nil, markLocated(err)
	}

	// The v1 join-count rule, shared with predict and the validators.
	// It runs before the crosstab dispatch so a crosstab carrying more
	// than one JoinSpec is refused under the same code.
	if err := descx.JoinCountRefusal(req); err != nil {
		return nil, markLocated(err)
	}
	// The matrix-host rule (joins / crosstab), shared with predict and
	// the validators: matrix operators have neither a join nor a
	// crosstab arm, so a request carrying both is refused, never
	// silently dropped.
	if err := mergegate.MatrixRefusal(req); err != nil {
		return nil, markLocated(err)
	}
	// Every regression `save` path and their uniqueness, shared with
	// predict (model.CheckRequestSaves): refused before any record is
	// read.
	if cerr := model.CheckRequestSaves(req); cerr != nil {
		return nil, markLocated(cerr)
	}
	// Strict mode: an explicit metric that fits its vector's kind
	// poorly (PULSE_VECTOR_METRIC_UNSUITED) is refused here, before any
	// record is read — the issue list predict reports as errors.
	if err := s.metricUnsuitedRefusal(ctx, req); err != nil {
		return nil, markLocated(err)
	}
	// Strict mode: a FEAT_TARGET_ENCODE (PULSE_FEAT_TARGET_LEAKAGE_RISK)
	// is refused here, before any record is read — predict's error.
	if err := s.targetLeakageRefusal(req); err != nil {
		return nil, markLocated(err)
	}
	// The request's `models`: every file read and decoded, bound beside
	// what ctx already binds (a Compose pre-pass binds a slot's ahead),
	// before any record is read — predict loads them at the same point.
	ctx, err := s.bindRequestModels(ctx, model.RequestRefs(req))
	if err != nil {
		return nil, markLocated(err)
	}
	// Every comparison slot's {record} reference: looked up once, here,
	// before any processor builds, and bound beside the models (a
	// Compose slot's or chain stage 0's pre-bound set included).
	ctx, err = s.bindReferenceRecords(ctx, req, req.Cohort)
	if err != nil {
		return nil, err
	}

	// Every slot naming an operator type the run's registry does not
	// resolve (hidden included) is refused before anything builds one —
	// the refusal predict reports (descx.UnregisteredOperatorRefusals):
	// one code, sentence (with its "did you mean" suggestion) and
	// details.
	if cerr := descx.UnregisteredOperatorRefusal(req, s.extensions); cerr != nil {
		return nil, markLocated(cerr)
	}
	// The multiplicity blocks resolve before any dispatch (every arm —
	// crosstab, join, shard, parallel decode, serial — shares it); a
	// Compose slot was resolved with the whole ComposedRequest.
	plan, err := s.resolveMultiplicity(ctx, req)
	if err != nil {
		return nil, err
	}
	// The `return` block resolves beside it (descx.ResolveReturn — the
	// pass predict runs), so a bad block is refused before any record
	// is read. The selection is APPLIED by the outermost facade, never
	// here: Compose overlays and chain stages read the unshaped
	// response. What it lets the run SKIP compiles into the ComputePlan
	// every arm below consults (compute_plan.go); dispatch still reads
	// the original request.
	retPlan, err := descx.ResolveReturn(req, s.instance)
	if err != nil {
		return nil, markLocated(err)
	}
	compute := s.resolveComputePlan(ctx, req, retPlan, plan)
	ctx = withComputePlan(ctx, compute)

	resp, err := s.processDispatch(ctx, req)
	if err != nil {
		return nil, err
	}
	// Per-slot partial success: every arm turned a regression, test or
	// matrix slot's data-dependent refusal into a result carrying its
	// error; each one is lifted here, once, to a PULSE_SLOT_FAILED
	// warning — or, under Strict, fails the run with the slot's own code.
	// A regression result's own warnings: under Strict each warned slot
	// fails with its first warning's code (so Apply below refuses the
	// run); otherwise they are lifted onto Response.Warnings. A matrix
	// result's missing-figure warnings (liftedMatrixWarnings) follow the
	// same rule.
	if err := escalateAttributeGroupWarnings(resp, s.strict); err != nil {
		return nil, err
	}
	escalateRegressionWarnings(resp, s.strict)
	escalateMatrixWarnings(resp, s.strict)
	slotfail.Scope(resp, s.scopeRefusal)
	if err := slotfail.Apply(req, resp, s.strict); err != nil {
		return nil, err
	}
	liftRegressionWarnings(resp)
	liftMatrixWarnings(req, resp)
	// The advisories a fitted regression carries beside its undefined
	// figures (never warnings; Options.SuppressAdvisories drops them).
	attachRegressionAdvisories(req, resp, s.instance)
	// Observability row counters (no-op off): read off Metadata, which
	// every arm builds, so they never depend on Components.
	execInfoFrom(ctx).addRows(resp)
	// The multiplicity post-hook: every arm's response — crosstab,
	// join, shard-parallel, parallel decode, serial (streaming or
	// buffered orchestration) — is corrected here, once, after the arm
	// returns. Raw p-values are never modified.
	if err := foldRequestMultiplicity(plan, resp); err != nil {
		return nil, err
	}
	// The MATRIX_RESULT overlays read Response.Matrices AFTER the fold,
	// so they see auxiliary.p_adjusted; a Compose slot's run after the
	// batch's barrier fold instead (deferMatrixResultOverlays).
	if err := s.matrixResultOverlays(ctx, req, resp, compute); err != nil {
		return nil, err
	}
	s.appendVectorWarnings(ctx, req, resp)
	s.appendTargetLeakageWarnings(req, resp)
	// A media-mix fit's adstock lineage, over the windows as this run
	// resolved them: for a Compose fit's binding (the sink) and for the
	// model files.
	lineage := s.adstockLineage(ctx, req, resp, sink != nil)
	if sink != nil {
		sink.records = lineage
	}
	// Model files: every regression `save`, from the full-precision
	// results (a `return` shapes the response later, in the facade).
	if err := s.saveRegressionModels(ctx, req, resp, lineage); err != nil {
		return nil, err
	}
	return resp, nil
}

// processDispatch routes a validated, multiplicity-resolved Request to
// its execution arm: crosstab, join, shard-parallel, parallel decode,
// or the serial scan. process wraps it with the multiplicity fold.
func (s *Service) processDispatch(ctx context.Context, req *types.Request) (*types.Response, error) {
	// Observability phase clock (no-ops off): everything since the
	// operation started — refusals, multiplicity, return / ComputePlan —
	// is plan; each arm laps its own open, plan tail and scan.
	ei := execInfoFrom(ctx)
	ei.Lap(observe.PhasePlan)
	if req.Crosstab != nil {
		return s.processCrosstab(ctx, req)
	}

	if len(req.Joins) > 0 {
		return s.processWithJoin(ctx, req)
	}

	// The request's cohort — or, for a union, its members merged into
	// one archive-shaped cohort (openRequestCohort): every arm below
	// reads either the same way.
	cohort, path, err := s.openRequestCohort(ctx, req)
	if err != nil {
		return nil, err
	}
	ei.Lap(observe.PhaseOpen)
	resp, err := s.processCohort(ctx, req, cohort, path)
	if err != nil {
		return nil, err
	}
	unionWarnings(resp, cohort)
	return resp, nil
}

// processCohort is processDispatch's non-crosstab, non-join arm over
// the opened cohort (path names it on the response; "" for a union).
func (s *Service) processCohort(ctx context.Context, req *types.Request, cohort *Cohort, path string) (*types.Response, error) {
	ei := execInfoFrom(ctx)
	countReads(ctx, cohort)

	// Smart-defaults resolution: fill in operator types that the caller
	// omitted, based on each named field's schema type. Caller can opt
	// out via SetDisableDefaults / pulse.Options{DisableDefaults: true}.
	s.applyDefaults(req, cohort.Schema())
	zones, err := s.resolveZones(req, cohort.Schema())
	if err != nil {
		return nil, err
	}
	if err := s.checkFieldRefs(ctx, req, cohort.Schema()); err != nil {
		return nil, err
	}
	lin, err := s.limitInputs(ctx, cohort, path)
	if err != nil {
		return nil, err
	}
	if err := s.limitsPreflight(req, cohort.Schema(), lin); err != nil {
		return nil, err
	}
	// The per-shard arm's merge window, from the pre-flight's own
	// inputs: the worker count, shrunk to fit a set MaxEstimatedMemory
	// (descx.ShardMergeWindow — predict's rule).
	window := descx.ShardMergeWindow(req, cohort.Schema(), s.instance, s.Limits(), lin)

	// Inject configured default label bindings (schema-filtered) before
	// validation so registered tables render display strings without the
	// caller specifying bindings per request.
	s.applyAutoLabels(&req.Labels, cohort.Schema(), s.autoLabelOccupied(req, cohort.Schema()), nil, req.Attributes)

	// Label-binding validation runs before any record bytes are read so
	// schema / table / collision failures surface as typed errors.
	if err := s.validateProcessLabels(req, cohort.Schema()); err != nil {
		return nil, err
	}

	// Every arm below runs the zoned request: an inherited non-UTC zone
	// rides on its slot (a copy — req itself stays as the caller sees
	// it). Zone-free and UTC requests run req unchanged.
	req = s.zoned(req, zones)
	ei.Lap(observe.PhasePlan)

	// Per-shard parallel fast path: when the cohort is archive-backed,
	// the request is mergeable, and ShardWorkers != 1, fan out across
	// a bounded worker pool and reduce partials in shard insertion
	// order. Non-mergeable requests (percentiles, windows, tier-2
	// tests, etc.) fall through to the serial shardIter path below
	// with byte-for-byte identical semantics.
	if workers, ok := s.shouldFanOut(req, cohort); ok {
		return s.processShardArchiveParallel(ctx, req, cohort, path, workers, window)
	}

	// Per-cohort parallel decode fast path (single-file branch). When
	// the request is mergeable (processing.CanMergeRequestWithExtensions), the cohort
	// is a single .pulse file (not a shard archive — those route through
	// shouldFanOut above), the cohort is large enough to amortise
	// per-worker spawn overhead (recordCount >= the documented threshold),
	// mmap is available on this fs (resolveRealPath succeeds), and the
	// caller has not forced strictly serial (DecodeWorkers != 1),
	// segment the mmap'd record region across N workers and fold
	// per-worker partial aggregator state in worker-index order.
	//
	// The eligibility gate is the canParallelDecode predicate; it stays
	// pure (no mmap, no payload decode) so the bail path is free. Record
	// count is taken from the header-fast pulse.CountRecords path, NOT
	// a whole-file slurp — a cohort that bails on the threshold check
	// must not pay the parallel path's mmap setup cost.
	//
	// On eligibility we re-derive the same DecodePlan + projection the
	// scanIter would have installed (processing.NeededFields →
	// internal/encoding.BuildDecodePlan(schema, retained)), build the parallelDecodeContext, and
	// dispatch into reduceParallelBuffered. Ineligible (and any post-
	// gate failure that doesn't surface a hard error) drops through to
	// the serial scanIter path below — byte-equal vs today's output for
	// every bail case is a load-bearing acceptance criterion.
	if resp, ok, err := s.processSingleFileParallelMaybe(ctx, req, cohort, path); err != nil {
		return nil, err
	} else if ok {
		return resp, nil
	}

	iter := s.newScanIter(cohort, path)
	defer iter.Close()

	projected := s.applyProjection(ctx, iter, req, cohort.Schema())

	proc := s.newProcessor(ctx, cohort.Schema(), req)
	resp, err := proc.Process(ctx, req, iter)
	if err != nil {
		return nil, err
	}
	execInfoFrom(ctx).setPlan(pathArm(proc.LastPath() == processing.PathStreaming), 1, len(cohort.Shards()), projected)
	if iter.Err() != nil {
		return nil, iter.Err()
	}

	if resp.Metadata != nil {
		resp.Metadata.CohortFile = path
	}
	stampShardCount(resp, cohort)

	if err := s.buildAndApplyLabels(req, resp); err != nil {
		return nil, err
	}

	return resp, nil
}

// stampShardCount writes Components.Run.ShardCount on the SERIAL arm over
// a shard archive. The processing layer reads records off one iterator
// and has no shard concept, so every serial exit leaves it 0 while the
// per-shard parallel reducer reported the real count — the same request
// answering `shard_count` or not depending on Options.ShardWorkers. The
// field is a fact about the cohort ("the number of shards processed when
// the cohort resolved to a shard archive"), not about the execution arm.
// No-op for a single-file cohort (the omitempty wire form is unchanged)
// and when Components are disabled (Run is nil).
func stampShardCount(resp *types.Response, cohort *Cohort) {
	if resp == nil || resp.Components == nil || resp.Components.Run == nil || cohort == nil {
		return
	}
	if n := len(cohort.Shards()); n > 0 {
		resp.Components.Run.ShardCount = n
	}
}

// processSingleFileParallelMaybe is the per-cohort parallel-decode
// dispatcher invoked from Process. Returns (resp, true, nil) on a
// successful parallel-reduce run; (nil, false, nil) when the gate
// rejects (caller falls through to the serial scanIter path); or
// (nil, false, err) on a hard failure that should not be silently
// swallowed (e.g. corrupted cohort header surfaced during the parallel
// context setup).
//
// The gate composes canParallelDecode with the parallel context setup
// (which does the actual mmap). Even after canParallelDecode accepts,
// the post-pctx checks shouldFanOutDecode and buildParallelDecodeContext
// can still bail (mmap failure on a real path, empty cohort, etc.); in
// every bail branch we release any cleanup the setup already acquired
// and return (nil, false, nil) so Process drops into the serial arm
// with byte-equal output.
//
// The DecodePlan + projection passed into buildParallelDecodeContext
// mirrors what scanIter + applyProjection would have installed on the
// serial path: when ProjectBufferedFields is enabled and the request
// has a narrower needed-set than the schema, we build the same plan
// the streamingIterator caches and feed it to the parallel decoder so
// per-record decode cost is the same as the serial projected path.
// When projection is disabled or the needed set is wide, plan == nil
// and the parallel decoder falls back to ReadRecordWithWide — same as
// today's serial unprojected path.
func (s *Service) processSingleFileParallelMaybe(
	ctx context.Context,
	req *types.Request,
	cohort *Cohort,
	path string,
) (*types.Response, bool, error) {
	schema := cohort.Schema()

	// Resolve worker count once. canParallelDecode treats workers != 1
	// as "may parallelise"; the resolution (zero → NumCPU, cap at record
	// count) lives inside shouldFanOutDecode so we keep the worker-cap
	// math in one place.
	workers := s.decodeWorkers

	// Cheap pre-gate: every condition canParallelDecode checks EXCEPT
	// the record-count threshold. We pay this round of probes BEFORE
	// calling CountRecords so a MemMapFs/shard-archive/serial-forced
	// cohort never opens the file an extra time. Counting records on
	// the single-file branch costs one Open + header+schema read;
	// negligible for an mmap'd OsFs cohort but observable on hermetic
	// MemMapFs tests that count file opens to assert mmap is NOT
	// engaging (see internal/service/fs_counting_test.go). The downstream
	// canParallelDecode call duplicates these checks so the gate stays
	// a pure single-call predicate for callers that already know the
	// record count.
	if workers == 1 {
		return nil, false, nil
	}
	if len(cohort.Shards()) > 0 {
		return nil, false, nil
	}
	if cohort.fs == nil {
		return nil, false, nil
	}
	if _, bail := mappableRealPath(cohort.fs, path); bail != "" {
		return nil, false, nil
	}
	if !processing.CanMergeRequestWithExtensions(req, schema, s.extensions) {
		return nil, false, nil
	}

	// Header-fast record count via the CountRecords path — single-file
	// branch reads only header + schema bytes (no payload decode), so
	// the gate cost is bounded regardless of cohort size. A failure here
	// is unusual (we already opened the cohort upstream) but if it does
	// occur we fall back to serial; the serial path will surface the
	// same error if it is a real cohort-integrity issue.
	count, err := s.openedRecordCount(ctx, cohort, path)
	if err != nil {
		return nil, false, nil
	}
	if eligible, _ := s.canParallelDecode(req, schema, cohort, workers, int(count)); !eligible {
		return nil, false, nil
	}

	// Compute the projected decode plan + keep filter so the parallel
	// workers walk the same plan the serial streamingIterator would
	// have installed. Mirrors installProjection in service.go and the
	// streamingIterator.installPlan path in stream.go.
	keep, plan, projected := s.decodeProjection(ctx, req, schema)
	projectMapHint := len(schema.Fields)
	if keep != nil {
		projectMapHint = projected
	}

	pctx, cleanup, available, err := buildParallelDecodeContext(
		s, path, schema, plan, keep, projectMapHint,
	)
	if err != nil {
		// A real header/schema replay error inside buildParallelDecodeContext
		// is surfaced as a typed error; the serial path would re-read the
		// same bytes and hit the same failure, so bubble it up.
		return nil, false, err
	}
	if !available {
		// pctx unavailable: empty cohort, mmap rejected, RealPather
		// missed despite canParallelDecode's probe. Fall back to serial.
		return nil, false, nil
	}
	// The workers' fresh records reserve the attribute labels' slots.
	pctx.binding = recordBindingFor(schema, plan, keep, attributeLabels(req)...)
	resolvedWorkers, ok := shouldFanOutDecode(workers, pctx.totalRecords)
	if !ok {
		// Post-pctx resolved worker count fell below 2 (e.g. cohort
		// totalRecords from buildParallelDecodeContext disagreed with
		// the header-fast count, or the cap collapsed). Release the
		// mmap and bail.
		if cleanup != nil {
			_ = cleanup()
		}
		return nil, false, nil
	}
	defer func() {
		if cleanup != nil {
			_ = cleanup()
		}
	}()
	if ei := execInfoFrom(ctx); ei != nil {
		ei.setPlan(observe.ArmParallelDecode, resolvedWorkers, 0, projected)
		ei.addBytes(int64(len(pctx.mmapBytes)))
		// Mapping the cohort for the workers is its open.
		ei.Lap(observe.PhaseOpen)
	}

	resp, err := s.reduceParallelBuffered(ctx, req, schema, pctx, resolvedWorkers)
	if err != nil {
		return nil, false, err
	}
	execInfoFrom(ctx).Lap(observe.PhaseReduce)
	if resp.Metadata != nil {
		resp.Metadata.CohortFile = path
	}
	if err := s.buildAndApplyLabels(req, resp); err != nil {
		return nil, false, err
	}
	return resp, true, nil
}

// decodeProjection is the projected decode a parallel reducer installs
// for req over schema — the plan the serial scan iterator would install
// through applyProjection (installProjection + SetProjection), built
// ONCE per run and shared read-only by every worker: keep is the
// retained-field filter, plan its DecodePlan and projected the retained
// count. (nil, nil, 0) is full decode — projection disabled, a wide
// needed set, or one that retains every field. A BuildDecodePlan error
// keeps keep with a nil plan: the defensive map decode, as the serial
// iterators fall back.
func (s *Service) decodeProjection(ctx context.Context, req *types.Request, schema *encoding.Schema) (encx.FieldFilter, *encx.DecodePlan, int) {
	if !s.projectBuffered || req == nil || schema == nil {
		return nil, nil, 0
	}
	needed := s.neededFields(ctx, req, schema)
	if needed.IsWide() {
		return nil, nil, 0
	}
	size := needed.Len()
	if size == 0 || size >= len(schema.Fields) {
		return nil, nil, 0
	}
	keep := encx.FieldFilter(func(name string) bool { return needed.Has(name) })
	plan, err := encx.BuildDecodePlan(schema, retainedFromFilter(schema, keep))
	if err != nil {
		plan = nil
	}
	return keep, plan, size
}

// scanIterator is the internal interface satisfied by both the
// single-file streamingIterator and the multi-shard shardIter. It
// extends processing.RecordIterator with the auxiliary hooks Service
// needs (projection, reuse, error reporting, lifecycle). Callers
// constructed via newScanIter receive whichever implementation matches
// the cohort shape — shard archives route through shardIter, single
// files through streamingIterator. The processing layer sees only
// processing.RecordIterator and consumes both uniformly.
type scanIterator interface {
	processing.RecordIterator
	SetProjection(keep encx.FieldFilter, size int)
	// SetExtras reserves positional slots for the off-schema names
	// (attribute labels) the run writes onto every fresh buffered
	// record (processing.BindRecords' extras). Before the first Next().
	SetExtras(labels []string)
	SetReuse(reuse bool)
	Err() error
	Close() error
}

// newScanIter dispatches on whether the cohort backs onto a shard
// archive (non-empty Shards) or a single .pulse file. The returned
// iterator carries the same semantics in both branches; the multi-
// shard variant walks shards in central-directory order and folds
// records through the same processing pipeline as a concatenated
// single-file cohort.
//
// The iterator is constructed against the cohort's own fs handle
// rather than the service's fs. For regular Open these are the
// same; for OpenAnchor the cohort carries an in-memory overlay so
// the streaming iterator can resolve the virtual `archive#shard`
// path back to the anchored shard bytes.
func (s *Service) newScanIter(cohort *Cohort, path string) scanIterator {
	fsys := cohort.fs
	if fsys == nil {
		fsys = s.fs.Fs()
	}
	if cohort.union != nil {
		return newUnionShardIter(cohort)
	}
	if shards := cohort.Shards(); len(shards) > 0 {
		return newShardIter(fsys, path, cohort.Schema(), shards)
	}
	return newStreamingIterator(fsys, path, cohort.Schema())
}

// applyProjection installs a NeededFields-based projection filter on
// the scanning iterator when ProjectBufferedFields is enabled and the
// request's needed-field set is provably narrower than the schema. A
// wide set (extraction couldn't introspect) leaves the iterator on
// the full-decode path. Works uniformly for single-file and multi-
// shard iterators via the scanIterator interface.
//
// It also reserves the request's attribute labels on the iterator's
// fresh records (SetExtras), projection or not.
func (s *Service) applyProjection(ctx context.Context, iter scanIterator, req *types.Request, schema *encoding.Schema) int {
	if iter != nil {
		iter.SetExtras(attributeLabels(req))
	}
	if !s.projectBuffered || iter == nil || req == nil || schema == nil {
		return 0
	}
	return s.installProjection(ctx, iter, req, schema)
}

// applyCrosstabProjection is the crosstab-specific variant of
// applyProjection that ignores the SetProjectBufferedFields gate.
// Crosstab always materializes the filter-passing record set; on wide
// cohorts the projection win is the difference between a working query
// and an out-of-memory event, so the optimisation is mandatory for the
// crosstab path even when the cohort-wide flag is off. Falls back to
// full decode silently when the needed-field set widens (extension
// operator without FieldInputs, malformed expression, etc.).
func (s *Service) applyCrosstabProjection(ctx context.Context, iter scanIterator, req *types.Request, schema *encoding.Schema) int {
	if iter != nil {
		iter.SetExtras(attributeLabels(req))
	}
	if iter == nil || req == nil || schema == nil {
		return 0
	}
	return s.installProjection(ctx, iter, req, schema)
}

// installProjection is the shared mechanics behind applyProjection
// and applyCrosstabProjection. The two callers diverge only on the
// gate that decides whether projection is attempted at all. It returns
// the retained-field count it installed, 0 when it left full decode.
func (s *Service) installProjection(ctx context.Context, iter scanIterator, req *types.Request, schema *encoding.Schema) int {
	needed := s.neededFields(ctx, req, schema)
	if needed.IsWide() {
		return 0
	}
	size := needed.Len()
	if size == 0 || size >= len(schema.Fields) {
		return 0
	}
	iter.SetProjection(func(name string) bool {
		return needed.Has(name)
	}, size)
	return size
}

// Compose executes multiple requests, returning a response for each.
//
// Before dispatching any slot, the validate phase synthesizes a default
// Label of `request_<index+1>` (1-based) on every slot whose caller-
// supplied Label is empty, against an in-memory clone of each *Request
// so the caller's pointer is not mutated. Two slots resolving to the
// same final Label are rejected with PULSE_COMPOSE_LABEL_COLLISION.
// Compose-only overlay kinds resolve sibling references by final Label
// so the names must be unique across the batch.
func (s *Service) Compose(ctx context.Context, composed *types.ComposedRequest) (*types.ComposedResponse, error) {
	resp, _, err := s.ComposeResolved(ctx, composed)
	return resp, err
}

// ComposeResolved is Compose that also returns the slot requests the
// responses ran — the label- and defaults-resolved clones, index-aligned
// with ComposedResponse.Responses (nil on error). The facade resolves
// each slot's `return` plan from them (descx.ResolveReturn reads the
// defaults-resolved request for its precision exemptions) and shapes
// the finished, overlay-folded response; the service never shapes.
func (s *Service) ComposeResolved(ctx context.Context, composed *types.ComposedRequest) (*types.ComposedResponse, []*types.Request, error) {
	// RequestTimeout bounds the whole Compose call; every slot's
	// Process runs under the same deadline (BoundRequest nests).
	ctx, release := s.BoundRequest(ctx)
	defer release()
	var slots []*types.Request
	resp, err := s.compose(ctx, composed, &slots)
	if err != nil {
		return nil, nil, s.scopeRefusal(MapRequestTimeout(ctx, err))
	}
	return resp, slots, nil
}

func (s *Service) compose(ctx context.Context, composed *types.ComposedRequest, slots *[]*types.Request) (*types.ComposedResponse, error) {
	// The sweep expands first, so every check below — the slot limit,
	// the hidden-slot refusal, multiplicity, labels, the overlay fold —
	// reads the effective request (explicit slots, then sweep slots).
	composed, ext, err := s.expandCompose(composed)
	if err != nil {
		return nil, err
	}
	// Hidden slots — the composed root's own, then every slot's — are
	// refused before any slot runs (details.request locates a slot's).
	if err := s.slotRefusal(composed); err != nil {
		return nil, err
	}
	// The fits' structural rules, before anything else past the slot
	// gate (predict runs the same model.CheckFitsIn); the batch then
	// runs with every from_sweep fit resolved, the echo keeps the
	// request as expanded.
	echoed := composed
	composed, err = checkComposeFits(composed, ext)
	if err != nil {
		return nil, err
	}
	// Then the optimize blocks' rules (predict runs the same
	// descx.OptimizeRefusal at the same point).
	optLoaded, err := s.optimizeRefusal(composed, ext)
	if err != nil {
		return nil, err
	}
	// Then the nested-model comparisons' rules (predict runs the same
	// regcompare.Check at the same point); every fit a comparison reads
	// then runs with a capture its engine offers its figures to
	// (cmpFigs, carried on the fit pass's ctx below).
	cmpPlans, err := s.compareRefusal(composed, ext)
	if err != nil {
		return nil, err
	}
	cmpFigs := newComparisonFigures(composed.Compare)
	// Then the post-fit entries' rules (postfit.Check).
	if err := s.postFitRefusal(composed); err != nil {
		return nil, err
	}
	// Then the batch's saves and loads (model.CheckComposeBatch — every
	// slot's save path, every save's uniqueness, every `models` entry)
	// and every model file read, before any fit or slot runs.
	pre, err := s.composeModelsPrepass(composed)
	if err != nil {
		return nil, err
	}
	multPlan, err := s.resolveComposeMultiplicity(composed)
	if err != nil {
		return nil, err
	}
	// The Compose-level `return` (top-level overlays) resolves before
	// any slot runs; each slot's own block resolves inside its Process.
	// What it lets the batch skip: the Compose-host overlays, unless a
	// multiplicity family claims one (composeOverlaysComputed).
	composeRet, err := descx.ResolveComposeReturn(composed, s.instance)
	if err != nil {
		return nil, err
	}
	foldOverlays := composeOverlaysComputed(composed, composeRet, multPlan)
	fitCtx := ctx
	ctx = withinCompose(ctx)

	requests, err := applyComposeLabelDefaults(composed)
	if err != nil {
		return nil, err
	}
	*slots = requests
	// A Compose overlay reads the slots it names after they run, so a
	// named slot's `return` may not skip its Components; an unnamed
	// slot skips what its selection excludes. A skipped Compose overlay
	// reads nothing, so it vetoes nothing.
	var vetoes []componentsVeto
	if foldOverlays {
		vetoes = s.composeSlotVetoes(composed.Overlays, requests)
	}
	// Observability (no-ops off): the batch's planning is its plan
	// phase; each slot is a child operation timed under its own
	// carrier, so the parent's clock skips the slots (Mark).
	ei := execInfoFrom(ctx)
	responses := make([]*types.Response, len(requests))
	deferred := make([]func() error, len(requests))
	// runOne runs slot i: its located error (slotErr), or a fatal one
	// building its bound set.
	runOne := func(i int, models *model.Set) (slotErr, fatal error) {
		req := requests[i]
		slotSet, err := pre.slotSet(models, i)
		if err != nil {
			return nil, err
		}
		slotCtx, end := startChild(bindSlotModels(ext.slotContext(deferMatrixResultOverlays(composeSlotContext(ctx, vetoes, multPlan, i), &deferred[i]), i), slotSet, req), i, req)
		resp, err := s.Process(slotCtx, req)
		end(err)
		if err != nil {
			return fmt.Errorf("request %d: %w", i, locate(err, "request", i)), nil
		}
		echoSlotLabel(resp, req)
		responses[i] = resp
		return nil, nil
	}
	runSlots := func(idx []int, models *model.Set) error {
		ei.Lap(observe.PhasePlan)
		defer ei.Mark()
		for _, i := range idx {
			slotErr, err := runOne(i, models)
			if err != nil {
				return err
			}
			if slotErr != nil {
				return slotErr
			}
		}
		return nil
	}
	// An adaptive sweep's rounds run on the same loop, each slot's
	// failure collected rather than returned (compose_adaptive.go).
	var adapt *adaptiveRun
	if ext.adaptive != nil {
		adapt = &adaptiveRun{requests: requests, responses: responses, pre: pre, mult: &multPlan,
			round: func(idx []int, models *model.Set) ([]error, error) {
				ei.Lap(observe.PhasePlan)
				defer ei.Mark()
				out := make([]error, len(idx))
				for k, i := range idx {
					slotErr, err := runOne(i, models)
					if err != nil {
						return nil, err
					}
					out[k] = slotErr
				}
				// A done ctx fails its slots; it is the batch's error,
				// never a penalised point.
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return out, nil
			}}
	}
	// The fit pre-pass: every fit runs once, as a standalone request,
	// before any slot; every slot then carries the bound models. A fit
	// bound from the sweep runs the sweep slots and their rank first
	// (runComposeFitPhases — ran marks them).
	models, fitResults, fitWarnings, ran, err := s.runComposeFitPhases(withComparisonFigures(fitCtx, cmpFigs), composed, pre, 1, ext, requests, responses, multPlan, runSlots, adapt)
	if err != nil {
		return nil, err
	}
	// The result pre-phase: every slot a block's result() reads runs
	// now, once, before the blocks (runComposeResultPhase — ran marks
	// it for the slot phase below). A failed one stops the batch before
	// any block, its error naming the slot (resultPhaseFailure).
	ran, _, err = runComposeResultPhase(composed, len(requests), ran, models, runSlots)
	if err != nil {
		return nil, err
	}
	// The optimize blocks, once the fits are bound and before every slot
	// the result pre-phase did not run: they read no record
	// (runComposeOptimize).
	optimizations, optWarnings, err := s.runComposeOptimize(composed, ext, models, optLoaded, responses)
	if err != nil {
		return nil, err
	}
	fitWarnings = append(fitWarnings, optWarnings...)
	// The post-fit entries read every slot's result, so the slots run
	// first when any is declared; then the entries (runComposePostFit).
	if len(composed.PostFit) > 0 {
		if err := runSlots(unranSlots(len(requests), ran), models); err != nil {
			return nil, err
		}
		ran = allRan(len(requests))
	}
	postFit, pfWarnings, err := s.runComposePostFit(composed, models, responses, optimizations)
	if err != nil {
		return nil, err
	}
	fitWarnings = append(fitWarnings, pfWarnings...)
	// The nested-model comparisons read the finished fits only
	// (runComposeCompare).
	comparisons, cmpWarnings, err := s.runComposeCompare(cmpPlans, fitResults, cmpFigs, composed, ext)
	if err != nil {
		return nil, err
	}
	fitWarnings = append(fitWarnings, cmpWarnings...)
	if err := runSlots(unranSlots(len(requests), ran), models); err != nil {
		return nil, err
	}

	// Compose-only overlay barrier. Runs AFTER every slot has
	// produced a finalised *Response and BEFORE the response is
	// returned to the caller. The serial path has no CollectErrors knob
	// (a slot error returned early above), so when we reach this
	// barrier every slot succeeded — the hook is unconditional.
	// Empty / nil req.Overlays short-circuits with no allocation
	// (byte-identical JSON vs the overlay-free baseline).
	var layers []types.OverlayLayer
	if foldOverlays {
		// Each layer comes back carrying its own warnings
		// (distributeComposeWarnings, routed by layer position).
		layers, _, err = s.applyComposeOverlays(ctx, composed, requests, responses)
		if err != nil {
			return nil, err
		}
		ei.Lap(observe.PhaseOverlay)
	}

	// Build the ComposedResponse wrapper. Overlay-free composes leave
	// `Overlays == nil` (no make-with-zero-len allocation, no
	// `overlays: []` empty-array marshalling) so the byte-identity
	// contract locked by TestComposedResponse_OverlayFreeByteIdentical
	// (types/types_test.go:1106) is preserved when the caller declared
	// no Compose-only overlays. The `Responses` slot is the SAME slice
	// that the pre-lift facade returned bare — no per-slot shape
	// change.
	out := &types.ComposedResponse{Responses: responses, Fits: fitResults, Optimizations: optimizations, Comparisons: comparisons, PostFit: postFit, Warnings: fitWarnings}
	if s.echoRequest {
		out.NormalizedRequest = echoed
	}
	if len(layers) > 0 {
		// applyComposeOverlays already folded each warning into its
		// layer's `Warnings` slot (distributeComposeWarnings, routed by
		// layer position). Shared with `service.ComposeParallel` so
		// serial and parallel paths surface identical layer-warning
		// shapes.
		out.Overlays = layers
	}
	// The multiplicity barrier fold: every slot and every Compose-host
	// layer has finished, so the `compose` family pools them all and
	// each slot's own families correct inside the slot. Shared with the
	// other orchestrator, so serial and parallel answer identically.
	if err := foldComposeMultiplicity(multPlan, out, composed.Overlays); err != nil {
		return nil, err
	}
	// Each slot's own MATRIX_RESULT overlays, after the barrier fold.
	if err := runDeferredMatrixResultOverlays(deferred); err != nil {
		return nil, err
	}
	// The sweep seed echo and rank read the finished, folded,
	// still-unshaped slots.
	if err := applyComposeSweep(ext, requests, out); err != nil {
		return nil, err
	}
	// The banner stitch reads the same finished, folded, unshaped slots.
	if err := applyComposeBanner(ext.banner, out); err != nil {
		return nil, err
	}

	return out, nil
}

// resolveCohortPath builds the file path from a Cohort specification.
func resolveCohortPath(c *types.Cohort) string {
	if c.DataDir != "" {
		return c.DataDir + "/" + c.Filename
	}
	return c.Filename
}

// splitAnchorPath splits an archive-and-anchor path of the form
// "archive.pulse#entry.pulse" into (archivePath, entry, true). Returns
// ("", "", false) when no `#` is present. Resolves at the FIRST `#` —
// literal `#` in a filename is not supported in v1.
func splitAnchorPath(path string) (string, string, bool) {
	return SplitAnchorPath(path)
}

// SplitAnchorPath is the exported form of splitAnchorPath, used by the
// pulse facade (Predict, Inspect) so anchor paths resolve consistently
// across every entry point. See splitAnchorPath for semantics.
func SplitAnchorPath(path string) (string, string, bool) {
	return encx.SplitAnchorPath(path)
}
