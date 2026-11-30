package embeddersmoke

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math/rand/v2"

	"github.com/frankbardon/pulse"
	"github.com/frankbardon/pulse/descriptor"
	"github.com/frankbardon/pulse/encoding"
	perrors "github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/extend"
	pio "github.com/frankbardon/pulse/io"
	"github.com/frankbardon/pulse/linalg"
	"github.com/frankbardon/pulse/linalg/detmath"
	"github.com/frankbardon/pulse/mcp/gosdk"
	"github.com/frankbardon/pulse/mcpserve"
	"github.com/frankbardon/pulse/optimize"
	"github.com/frankbardon/pulse/synth"
	"github.com/frankbardon/pulse/types"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/afero"
)

// Compile-only checks. Each assignment pins a spelling or a signature
// from the embedder migration guide; a rename, a removal or a move under
// internal/ breaks the build of this module rather than an embedder's.

// Root facade: construction and the instance methods that replaced the
// descriptor free functions and the index-manifest helpers.
var (
	_ func(pulse.Options) (*pulse.Pulse, error)                                                                          = pulse.New
	_ func() string                                                                                                      = pulse.Version
	_ func(string) (int64, error)                                                                                        = pulse.ParseMemoryLimit
	_ func() (int64, error)                                                                                              = pulse.MemoryCeiling
	_ func(*pulse.Pulse, context.Context, *pulse.Request) (*pulse.Response, error)                                       = (*pulse.Pulse).Process
	_ func(*pulse.Pulse, context.Context, *pulse.ComposedRequest) (*pulse.ComposedResponse, error)                       = (*pulse.Pulse).Compose
	_ func(*pulse.Pulse, context.Context, *pulse.ComposedRequest, pulse.ComposeOptions) (*pulse.ComposedResponse, error) = (*pulse.Pulse).ComposeParallel
	_ func(*pulse.Pulse, context.Context, []byte, *descriptor.InspectOptions) (*descriptor.Envelope, error)              = (*pulse.Pulse).InspectBytes
	_ func(*pulse.Pulse, context.Context, []byte, *pulse.Request) (*descriptor.Envelope, error)                          = (*pulse.Pulse).PredictBytes
	_ func(*pulse.Pulse, context.Context, *pulse.Request) (*descriptor.Envelope, error)                                  = (*pulse.Pulse).PredictEnvelope
	_ func(*pulse.Pulse, context.Context, *pulse.ComposedRequest) (*descriptor.Envelope, error)                          = (*pulse.Pulse).PredictCompose
	_ func(*pulse.Pulse, context.Context, *pulse.FacetRequest) (*descriptor.Envelope, error)                             = (*pulse.Pulse).PredictFacet
	_ func(*pulse.Pulse, context.Context, *pulse.ChainRequest) (*descriptor.Envelope, error)                             = (*pulse.Pulse).PredictChain
	// The predict-root envelopes' Data types.
	_                                                                                                = pulse.ComposePredictResult{}
	_                                                                                                = pulse.FacetPredictResult{}
	_                                                                                                = pulse.ChainPredictResult{}
	_                                                                                                = pulse.ChainOverlaySchemaDivergence{}
	_ func(*pulse.Pulse, context.Context, string) ([]string, error)                                  = (*pulse.Pulse).CohortArtifacts
	_ func(*pulse.Pulse, context.Context, pulse.ListCohortsOptions) ([]pulse.CohortListEntry, error) = (*pulse.Pulse).ListCohorts
	_                                                                                                = pulse.CohortListField{}
	_ func(*pulse.Pulse, context.Context, string, []string) (*pulse.BuildIndexResult, error)         = (*pulse.Pulse).BuildIndex
	_ func(*pulse.Pulse, context.Context, *pio.ImportJob) (*pio.ImportReport, error)                 = (*pulse.Pulse).Import
	_ func(*pulse.Pulse, context.Context, *pio.ExportJob) (*pio.ExportReport, error)                 = (*pulse.Pulse).Export
	_ func(*pulse.Pulse, context.Context, pulse.ImportSpec) (*pulse.ImportResult, error)             = (*pulse.Pulse).ImportFile
	_ func(io.Reader, *encoding.Schema, string) (pulse.LoadMemberSetResult, error)                   = pulse.LoadMemberSetFromReader
)

// Record-by-record reader: Cohort.Reader and the exact-typed CohortRow.
var (
	_ func(*pulse.Cohort) (*pulse.CohortReader, error)          = (*pulse.Cohort).Reader
	_ func(*pulse.CohortReader) *encoding.Schema                = (*pulse.CohortReader).Schema
	_ func(*pulse.CohortReader) int64                           = (*pulse.CohortReader).Len
	_ func(*pulse.CohortReader, int64) (pulse.CohortRow, error) = (*pulse.CohortReader).RecordAt
	_ func(*pulse.CohortReader) error                           = (*pulse.CohortReader).Close
	_ []any                                                     = pulse.CohortRow(nil)
)

// Row-at-a-time builder: Pulse.NewCohortBuilder, Append / Close / Abort
// and the result + options it names.
var (
	_ func(*pulse.Pulse, context.Context, string, encoding.Schema, pulse.CohortBuilderOptions) (*pulse.CohortBuilder, error) = (*pulse.Pulse).NewCohortBuilder
	_ func(*pulse.CohortBuilder, pulse.CohortRow) error                                                                      = (*pulse.CohortBuilder).Append
	_ func(*pulse.CohortBuilder) (*pulse.CohortBuildResult, error)                                                           = (*pulse.CohortBuilder).Close
	_ func(*pulse.CohortBuilder) error                                                                                       = (*pulse.CohortBuilder).Abort
	_                                                                                                                        = pulse.CohortBuilderOptions{Strict: true, Overwrite: true, Groups: []pio.GroupDecl{{Key: []string{"k"}, Members: []string{"m"}}}, ElideConstants: true, RatioFloor: 2}
	_                                                                                                                        = pulse.CohortBuildResult{Groups: []pio.GroupReport(nil), ElidedConstants: []string(nil), Shards: []string(nil)}
	_                                                                                                                        = pulse.CohortBuilderOptions{Shards: &pulse.ShardSplit{MaxRecords: 1000}}
	_                                                                                                                        = pulse.CohortBuildResult{Target: "", Records: 0, FormatVersion: encoding.FormatVersionV1, Schema: (*encoding.Schema)(nil), Warnings: []*perrors.CodedError(nil), InvalidatedSidecars: []pulse.StaleSidecar(nil), Shards: []string(nil), ElidedConstants: []string(nil)}
)

// Derived-column materialization: Pulse.Materialize and the options and
// result it names.
var (
	_ func(*pulse.Pulse, context.Context, *pulse.Request, string, pulse.MaterializeOptions) (*pulse.MaterializeResult, error) = (*pulse.Pulse).Materialize
	_                                                                                                                         = pulse.MaterializeOptions{Overwrite: true, Strict: true}
	_                                                                                                                         = pulse.MaterializeResult{Target: "", Records: 0, DerivedColumns: []string(nil), Warnings: []*perrors.CodedError(nil), InvalidatedSidecars: []pulse.StaleSidecar(nil), Groups: []pio.GroupReport(nil)}
	// The materialize-only output slot and its column entries.
	_ = pulse.Request{Output: &types.MaterializeOutput{Exclude: []string(nil),
		Shards: &types.MaterializeShards{MaxRecords: 1}, ElideConstants: true,
		Groups: []types.MaterializeGroup{{Key: []string{"k"}, Members: []string{"m"}}},
		Columns: []types.MaterializeOutputColumn{{From: "a", As: "b", Description: (*string)(nil), Nullable: (*bool)(nil),
			Type: "u8", Precision: (*int)(nil), Scale: (*int)(nil), OnCastError: "null",
			Recode: &types.MaterializeRecode{Map: map[string]*string(nil), Order: []string(nil)},
			Bucket: &types.MaterializeBucket{RangeTable: "t",
				Ranges: []types.MaterializeBucketRange{{Label: "a", Start: json.RawMessage(nil), End: json.RawMessage(nil)}}}}}}}
	// The no-execute materialize verdict and its result types.
	_ func(*pulse.Pulse, context.Context, *pulse.Request) (*descriptor.Envelope, error) = (*pulse.Pulse).PredictMaterialize
	_                                                                                   = descriptor.MaterializePredictResult{Valid: true, SchemaInfo: (*descriptor.PredictSchemaInfo)(nil),
		Columns: []descriptor.MaterializePredictColumn{{Name: "", Type: "", Nullable: false, Description: "", From: "", Derived: false,
			Dictionary: (*descriptor.DictionaryInfo)(nil), Precision: (*uint8)(nil), Scale: (*uint8)(nil)}},
		DerivedColumns: []string(nil), Risks: []descriptor.MaterializeRisk{{Column: "", Path: "", Code: "", Check: ""}},
		Container: &descriptor.MaterializeContainer{Kind: "file", MaxRecords: 0, MaxShards: (*int64)(nil), ElideConstants: false,
			Groups: []descriptor.MaterializeGroupPlan{{Label: "", Origin: "", Key: []string(nil), Members: []string(nil),
				SourceFields: []string(nil), Verdict: "", Reason: "", Member: "", Change: ""}}}}
)

// Survey weighting: Pulse.Rake, its request (margins, joint cells) and
// the result's report types — every one reachable by its pulse spelling.
var (
	_ func(*pulse.Pulse, context.Context, pulse.RakeRequest) (*pulse.RakeResult, error) = (*pulse.Pulse).Rake
	_                                                                                   = pulse.RakeRequest{
		Cohort: "in.pulse", Out: "out.pulse", WeightField: pulse.RakeDefaultWeightField, By: "wave", BaseWeight: "dw",
		Missing: "base", MinWeight: 0.3, MaxWeight: 3, MaxIter: pulse.RakeDefaultMaxIter, Tol: pulse.RakeDefaultTol, Total: 1000, Overwrite: true,
		Margins: []pulse.RakeMargin{
			{Field: "gender", Targets: map[string]float64{"F": 0.51, "M": 0.49}, TargetsAs: "shares"},
			{Fields: []string{"age", "region"}, Cells: []pulse.RakeCell{{Values: []string{"18-34", "NE"}, Target: 1}}},
		},
	}
	_ = pulse.RakeResult{
		Target: "", Records: 0, WeightField: "", Iterations: 0, Converged: true, Residual: 0,
		Margins:    []pulse.RakeMarginReport{{Fields: nil, NMissing: 0, Categories: []pulse.RakeCategoryReport{{Values: nil, ObservedN: 0, Observed: 0, Target: 0, Achieved: 0}}}},
		Groups:     []pulse.RakeGroupReport{{Value: "1", Records: 0, Efficiency: pulse.RakeEfficiency{}}},
		Efficiency: pulse.RakeEfficiency{N: 0, SumWeights: 0, NEff: 0, DeffKish: 0, EfficiencyPct: 0, WeightMin: 0, WeightMax: 0, WeightRangeRatio: 0, WeightCV: 0, NCapped: 0},
		Warnings:   []*perrors.CodedError(nil), InvalidatedSidecars: []pulse.StaleSidecar(nil),
	}
)

// Options carries the crosstab-fusion switch that replaced mutating the
// service, alongside the filesystem an embedder supplies, and the
// operation panic-recovery opt-out.
var _ = pulse.Options{
	FS:                    afero.NewMemMapFs(),
	DisableCrosstabFusion: true,
	DisablePanicRecovery:  true,
}

// ComposeOptions is a root alias with the parallel-compose knobs.
var _ = pulse.ComposeOptions{MaxWorkers: 2, CollectErrors: true}

// WriteComposeStream writes a finished Compose run as the CLI's NDJSON;
// ComposeStreamOptions.TerminalFits adds the terminal fits line.
var (
	_ func(io.Writer, *pulse.ComposedRequest, *pulse.ComposedResponse, pulse.ComposeStreamOptions) error = pulse.WriteComposeStream
	_                                                                                                    = pulse.ComposeStreamOptions{TerminalFits: true}
)

// Root aliases and root-native types an embedder spells by name.
var (
	_ pulse.BuildIndexResult
	_ pulse.SetWidening
	_ pulse.CreateShardArchiveResult
	_ pulse.AddShardResult
	_ pulse.RemoveShardResult
	_ pulse.GroupReconciliation
	_ pulse.VerifyResult
	_ pulse.ShardRepairResult
	_ pulse.AddShardOptions
	_ pulse.ShardEntry
	_ pulse.VerifyIndexResult
	_ pulse.IndexFreshnessReason
	_ pulse.IndexInfo
	_ pulse.Row
	_ pulse.RowIter
	_ pulse.ImportSpec
	_ pulse.ImportResult
	_ pulse.ImportEntry
	_ pulse.Example
	_ pulse.CohesionWarning
	_ pulse.GroupIndexHeadroom
	_ pulse.SidecarIndex
	_ pulse.SidecarIndexKeySpec
	_ pulse.SidecarIndexBucket
	_ pulse.SidecarIndexEntry
	_ pulse.CohortFingerprint
	_ pulse.Template
	_ pulse.TemplateSummary
	_ pulse.TemplateTarget
	_ pulse.TemplateVarType
	_ pulse.TemplateVariable
	_ pulse.LoadMemberSetResult
	_ pulse.MemberSet
)

// walkSidecarIndex spells every type in SidecarIndex's closure by its
// root alias and walks the structure: an external module can read a
// BuildIndexResult.Index end to end without an internal import.
func walkSidecarIndex(idx *pulse.SidecarIndex) (fp pulse.CohortFingerprint, keys []string, rowIDs []uint64) {
	fp = idx.Fingerprint
	for _, k := range idx.Keys {
		var spec pulse.SidecarIndexKeySpec = k
		keys = append(keys, spec.Name)
	}
	for _, b := range idx.Buckets {
		var bucket pulse.SidecarIndexBucket = b
		for _, e := range bucket.Entries {
			var entry pulse.SidecarIndexEntry = e
			rowIDs = append(rowIDs, entry.RowIDs...)
		}
	}
	return fp, keys, rowIDs
}

// Template targets and variable types have root spellings: an embedder
// compares Template.Target / TemplateVariable.Type against these, never
// against String().
var (
	_ = []pulse.TemplateTarget{
		pulse.TemplateTargetRequest, pulse.TemplateTargetComposed, pulse.TemplateTargetChain,
		pulse.TemplateTargetFacet, pulse.TemplateTargetSample,
	}
	_ = []pulse.TemplateVarType{
		pulse.TemplateVarString, pulse.TemplateVarNumber, pulse.TemplateVarInteger,
		pulse.TemplateVarBoolean, pulse.TemplateVarField, pulse.TemplateVarEnum,
		pulse.TemplateVarList, pulse.TemplateVarDate, pulse.TemplateVarPeriod,
	}
)

// DateRangeSpec is root-native and feeds a RangeTable extension.
var _ = pulse.RangeTable{Ranges: []pulse.DateRangeSpec{{Label: "all"}}}

// NumericRangeSpec is root-native and feeds a numeric RangeTable.
var _ = pulse.RangeTable{NumericRanges: []pulse.NumericRangeSpec{{Label: "all"}}}.Kind()

// io: the format factory, its option sub-structs and the jobs.
var (
	_ func(pio.Format, afero.Fs, string, pio.ReaderOptions) (pio.Reader, error) = pio.NewReader
	_ func(pio.Format, afero.Fs, string, pio.WriterOptions) (pio.Writer, error) = pio.NewWriter
	_ func(pio.Format, []byte, pio.ReaderOptions) (pio.Reader, error)           = pio.NewReaderFromBytes
	_ func(pio.Format, pio.WriterOptions) (pio.BufferWriter, error)             = pio.NewWriterToBuffer
	_ func(pio.Reader, string) *pio.ImportJob                                   = pio.NewImportJob
	_ func(string, pio.Writer) *pio.ExportJob                                   = pio.NewExportJob
	_ func(string) pio.Format                                                   = pio.FormatFromPath
	_ func() []pio.Format                                                       = pio.Formats
	_ []pio.Format                                                              = []pio.Format{
		pio.FormatCSV, pio.FormatTSV, pio.FormatNDJSON, pio.FormatJSONArray,
		pio.FormatArrow, pio.FormatParquet, pio.FormatExcel, pio.FormatSPSS, pio.FormatPulse,
	}
	_ = pio.ReaderOptions{
		Excel: pio.ExcelReaderOptions{Sheet: "Sheet1"},
		SPSS:  pio.SPSSReaderOptions{Charset: "UTF-8", MissingMode: pio.SPSSMissingNull},
	}
	_                              = pio.WriterOptions{SPSS: pio.SPSSWriterOptions{SanitizeNames: true, Compression: pio.SPSSCompressionZSAV}}
	_ func() []pio.SPSSCompression = pio.SPSSCompressions
	_ pio.RowError
	// The export column plan a typed external writer is handed.
	_ func([]pio.ExportColumn, *encoding.Schema, []string) []*encoding.Field = pio.ColumnFields
	_ []pio.ExportColumnKind                                                 = []pio.ExportColumnKind{
		pio.ExportColumnField, pio.ExportColumnLabel, pio.ExportColumnElement, pio.ExportColumnList,
	}
	_ func(pio.ColumnAwareWriter, []pio.ExportColumn) = pio.ColumnAwareWriter.SetExportColumns
	// RowList's error return: a source's failure to READ a list cell.
	_ func(pio.ListAwareReader, int, *pio.ListCell) error = pio.ListAwareReader.RowList
	// The explicit-schema late-key refusal a keyed external reader arms.
	_ func(pio.LateKeyRefuser, bool) = pio.LateKeyRefuser.RefuseLateKeys
)

// extend.Record: the exact u64 read beside the float64 NumericValue echo.
var _ func(extend.Record, string) (uint64, bool) = extend.Record.Uint64Value

// encoding: schema nouns, the raw ungrouped write primitives and the
// record-locator geometry.
var (
	_ func(io.Writer) error                                                  = encoding.WriteHeader
	_ func(io.Writer, *encoding.Schema) error                                = encoding.WriteSchema
	_ func(io.Writer, encoding.FieldType, uint64) error                      = encoding.WriteFieldValue
	_ func(io.Reader, encoding.FieldType) (uint64, error)                    = encoding.ReadFieldValue
	_ func(io.Reader) (byte, error)                                          = encoding.ReadHeader
	_ func(io.Reader, byte) (*encoding.Schema, error)                        = encoding.ReadSchema
	_ func(*bytes.Reader, *encoding.Schema) (*encoding.RecordLocator, error) = encoding.NewRecordLocator
	_ func(string) (encoding.FieldType, bool)                                = encoding.ParseFieldType
	_ func(string) (uint32, error)                                           = encoding.ParseDate
	_ func(uint64) int32                                                     = encoding.DateDays
	_ func(uint64) int64                                                     = encoding.DateTimeSeconds
	_ func([]byte, int) bool                                                 = encoding.BitmapIsNull
	_ func([]byte, int)                                                      = encoding.BitmapSetNull
	_ func(*encoding.RecordLocator, uint64) int64                            = (*encoding.RecordLocator).Offset
)

// descriptor + errors.
var (
	_ func(any) *descriptor.Envelope            = descriptor.NewEnvelope
	_ func(string) (perrors.LookupResult, bool) = perrors.Lookup
	_ func() []perrors.Code                     = perrors.AllCodes
	_ error                                     = (*perrors.CodedError)(nil)
)

// synth: the fixture-building entry points stay public.
var (
	_ func(afero.Fs, *synth.Spec, string, synth.Options) (*synth.Result, error) = synth.Synth
	_ func(*synth.Spec, synth.Options) ([]byte, *synth.Result, error)           = synth.SynthBytes
)

// MCP: mount onto a caller-owned go-sdk server, or serve directly.
var (
	_ func(*mcpsdk.Server, *pulse.Pulse, gosdk.Config) error                            = gosdk.Register
	_                                                                                   = gosdk.Config{Version: "embedder", DisableCohortScan: true}
	_                                                                                   = mcpserve.Options{Version: "embedder", DisableCohortScan: true}
	_ func(context.Context, *pulse.Pulse, mcpserve.Options, io.Reader, io.Writer) error = mcpserve.Serve
	_                                                                                   = mcpserve.Options{FeatureProfileFile: "profile.json"}
	_ func(pulse.Options, mcpserve.Options) (*pulse.Pulse, error)                       = mcpserve.NewPulse
	_ func([]byte) (*pulse.FeatureProfile, error)                                       = pulse.ParseFeatureProfile
	_ func(*pulse.Pulse, mcpserve.Options) mcpserve.ServeInfo                           = mcpserve.Describe
	_ func(*pulse.Pulse) string                                                         = (*pulse.Pulse).FeatureSetDigest
	_ func(*pulse.Pulse) (*pulse.FeatureProfile, bool)                                  = (*pulse.Pulse).FeatureProfile
	_ func(*pulse.Pulse) ([]byte, error)                                                = (*pulse.Pulse).PayloadSchema
	_ func() []string                                                                   = pulse.ExampleFeatureProfiles
	_ func(string) (*pulse.FeatureProfile, error)                                       = pulse.ExampleFeatureProfile
)

// Feature-profile tooling: init / check / diff / describe without a
// *pulse.Pulse, for CI.
var (
	_ func(string, ...pulse.Extensions) (*pulse.FeatureProfile, error)                                  = pulse.InitFeatureProfile
	_ func(*pulse.FeatureProfile, pulse.FeatureProfileCheckOptions) (*pulse.FeatureProfileCheck, error) = pulse.CheckFeatureProfile
	_ func(*pulse.FeatureProfile, ...pulse.Extensions) (*pulse.FeatureProfileDiff, error)               = pulse.DiffFeatureProfile
	_ func(*pulse.FeatureProfile, ...pulse.Extensions) (*pulse.FeatureProfileDescription, error)        = pulse.DescribeFeatureProfile
	_                                                                                                   = pulse.FeatureProfileCheckOptions{Extensions: pulse.Extensions{}, Offline: true}
	_                                                                                                   = pulse.FeatureProfileCheck{Unverified: []string{}, Warnings: []*descriptor.EnvelopeEntry{}}
	_                                                                                                   = pulse.FeatureProfileDiff{Missing: []pulse.FeatureProfileMissing{{New: true}}, Unknown: []pulse.FeatureProfileUnknownName{{DidYouMean: "capability:process"}}}
	_                                                                                                   = pulse.FeatureProfileDescription{Features: []pulse.FeatureDescription{{DependsOn: [][]string{}, Unknown: &pulse.FeatureProfileUnknownName{}}}}
)

// Guided-analysis vocabulary: the glossary and intent taxonomy, as
// copies an embedder may mutate.
var (
	_ func() []descriptor.Term   = pulse.Glossary
	_ func() []descriptor.Intent = pulse.Intents
)

// Expression read sets: what one expression reads, from a parse alone.
var (
	_ func(string) (descriptor.ExprReads, error) = pulse.ExpressionReads
	_                                            = descriptor.ExprReads{Vars: []string{}, Params: []string{}, Funcs: []string{}, UsesEnv: true}
)

// Request read maps: what every slot of a request document reads.
var (
	_ func(*pulse.Pulse, []byte, descriptor.ReadsRoot) (descriptor.RequestReads, error) = (*pulse.Pulse).RequestReads
	_                                                                                   = descriptor.RequestReads{Root: descriptor.ReadsRootComposed, Slots: []descriptor.SlotReads{{
		Path: "requests[0].filterers[0]", Key: "expression", Request: "requests[0]",
		Columns: []string{}, Params: []string{}, Variables: []string{}, Funcs: []string{}, UsesEnv: true,
		Error: &descriptor.EnvelopeEntry{},
	}}}
	_ = []descriptor.ReadsRoot{descriptor.ReadsRootRequest, descriptor.ReadsRootChain, descriptor.ReadsRootFacet}
)

// Post-window plan of a draft, with no cohort (the schema optional).
var (
	_ func(*pulse.Pulse, context.Context, *pulse.Request, *encoding.Schema) (*descriptor.PostWindowPlan, error) = (*pulse.Pulse).ClassifyPostWindow
	_                                                                                                           = descriptor.PostWindowPlan{WindowsFirst: true, WindowLabels: []string{}, Attributes: []descriptor.PostWindowAttribute{{
		Index: 0, Label: "", DependsOn: "", WindowReads: []string{},
	}}}
)

// Instance discovery: the pruned skill ontology and the skill pack as
// this instance serves them (what an embedder's discovery UI reads).
var (
	_ func(*pulse.Pulse) descriptor.Ontology    = (*pulse.Pulse).Ontology
	_ func(*pulse.Pulse) []pulse.SkillMetadata  = (*pulse.Pulse).Skills
	_ func(*pulse.Pulse, string) (string, bool) = (*pulse.Pulse).Skill
	_                                           = pulse.SkillMetadata{Name: "op-agg-count", Requires: []string{}}
	_                                           = descriptor.OntologyEdge{Kind: descriptor.OntologyEdgeServesIntent}
	_                                           = descriptor.OntologyNode{Kind: descriptor.OntologyNodeSkill}
)

// Deterministic math: the FMA-free transcendental ports whose bits are
// the same on every architecture, for packs that must match Pulse's own.
var (
	_ []func(float64) float64 = []func(float64) float64{detmath.Exp, detmath.Expm1, detmath.Log, detmath.Log1p,
		detmath.Sin, detmath.Cos, detmath.Tan, detmath.Asin, detmath.Erf, detmath.Erfinv}
	_ []func(float64, float64) float64 = []func(float64, float64) float64{detmath.Pow, detmath.Atan2}
	_ func(float64) (float64, int)     = detmath.Lgamma
	_ []func(*rand.Rand) float64       = []func(*rand.Rand) float64{detmath.NormFloat64, detmath.ExpFloat64}
)

// Optimization core: bounded Levenberg–Marquardt least squares, and
// SLSQP over bounds and Eq / Ineq constraints.
var (
	_ func(func([]float64) []float64, func([]float64) [][]float64, []float64, []float64, []float64, optimize.LeastSquaresOptions) (*optimize.LeastSquaresResult, error) = optimize.LeastSquares
	_                                                                                                                                                                   = optimize.LeastSquaresOptions{MaxIter: 2000, CostTol: 1e-13, StepTol: 1e-10}
	_                                                                                                                                                                   = optimize.LeastSquaresResult{X: []float64{}, Cost: 0, JTJ: (*linalg.Sym)(nil), Active: []optimize.ActiveBound{},
		Status: optimize.LSConvergedCost, Iterations: 0, FuncEvals: 0, JacEvals: 0}
	_                                                                                                                                 = []optimize.LeastSquaresStatus{optimize.LSConvergedStep, optimize.LSConvergedDamping, optimize.LSIterLimit}
	_ func(optimize.LeastSquaresStatus) bool                                                                                          = optimize.LeastSquaresStatus.Converged
	_ func(func([]float64) float64, func([]float64) []float64, []float64, optimize.MinimizeOptions) (*optimize.MinimizeResult, error) = optimize.Minimize
	_                                                                                                                                 = optimize.MinimizeOptions{Lower: []float64{}, Upper: []float64{}, Acc: 1e-6, MaxIter: 100,
		Constraints: []optimize.Constraint{{Type: optimize.Eq}, {Type: optimize.Ineq}}}
	_ = optimize.MinimizeResult{Active: []optimize.ActiveBound{optimize.NotActive, optimize.AtLower, optimize.AtUpper},
		Status: optimize.StatusSuccess}
	_ perrors.Code = perrors.PULSE_OPTIMIZE_INVALID
	_ perrors.Code = perrors.PULSE_OPTIMIZE_NOT_CONVERGED
	_ perrors.Code = perrors.PULSE_OPTIMIZE_INFEASIBLE
	_ perrors.Code = perrors.PULSE_MCMC_INVALID
	_ perrors.Code = perrors.PULSE_MCMC_FAILED
)

// Linear-algebra core: Pulse-owned matrix types, the FMA-free
// reference kernels, the gonum-order SPD path and the gonum-backed
// decompositions. No gonum type may appear in any of these spellings.
var (
	_ func(int, int, []float64) (*linalg.Matrix, error)                        = linalg.NewMatrix
	_ func([][]float64) (*linalg.Matrix, error)                                = linalg.NewMatrixFromRows
	_ func(int, []float64) (*linalg.Sym, error)                                = linalg.NewSym
	_ func([][]float64) (*linalg.Sym, error)                                   = linalg.NewSymFromRows
	_ func([]float64) *linalg.Vec                                              = linalg.NewVec
	_ func(*linalg.Sym) (*linalg.Matrix, error)                                = linalg.Cholesky
	_ func(*linalg.Sym, linalg.RidgeSchedule) (*linalg.Matrix, float64, error) = linalg.CholeskyRidge
	_ func() linalg.RidgeSchedule                                              = linalg.DefaultRidgeSchedule
	_ func(*linalg.Sym, *linalg.Vec) (*linalg.Vec, error)                      = linalg.SolveSPD
	_ func(*linalg.Sym) (*linalg.Sym, error)                                   = linalg.InverseSPD
	_ func(*linalg.Matrix, *linalg.Vec) (*linalg.Vec, error)                   = linalg.Solve
	_ func(*linalg.Matrix) (*linalg.LUFactor, error)                           = linalg.FactorLU
	_ func(*linalg.LUFactor) int                                               = (*linalg.LUFactor).N
	_ func(*linalg.LUFactor) float64                                           = (*linalg.LUFactor).ConditionNumber
	_ func(*linalg.LUFactor, *linalg.Vec) (*linalg.Vec, error)                 = (*linalg.LUFactor).Solve
	_ func(*linalg.LUFactor, *linalg.Matrix) (*linalg.Matrix, error)           = (*linalg.LUFactor).SolveMatrix
	_ func(*linalg.LUFactor) (*linalg.Matrix, error)                           = (*linalg.LUFactor).Inverse
	_ func(int, int, float64) float64                                          = linalg.RankTolerance
	_ float64                                                                  = linalg.Epsilon
	_ float64                                                                  = linalg.DominanceTolerance
	_ func(*linalg.Sym) (*linalg.SymEigenResult, error)                        = linalg.SymEigen
	_ func(*linalg.Matrix) (*linalg.SVDResult, error)                          = linalg.SVD
	_ func(*linalg.Matrix) (*linalg.QRResult, error)                           = linalg.QR
	_ func(*linalg.Matrix, float64) (int, error)                               = linalg.Rank
	_ func(*linalg.Matrix) (float64, error)                                    = linalg.ConditionNumber
	_                                                                          = linalg.SymEigenResult{Values: (*linalg.Vec)(nil), Vectors: (*linalg.Matrix)(nil)}
	_                                                                          = linalg.SVDResult{U: (*linalg.Matrix)(nil), Values: (*linalg.Vec)(nil), V: (*linalg.Matrix)(nil)}
	_                                                                          = linalg.QRResult{Q: (*linalg.Matrix)(nil), R: (*linalg.Matrix)(nil)}
	_ func(*linalg.Sym) (*linalg.SPDFactor, error)                             = linalg.FactorSPD
	_ func(*linalg.SPDFactor) int                                              = (*linalg.SPDFactor).N
	_ func(*linalg.SPDFactor) float64                                          = (*linalg.SPDFactor).ConditionNumber
	_ func(*linalg.SPDFactor, *linalg.Vec) (*linalg.Vec, error)                = (*linalg.SPDFactor).Solve
	_ func(*linalg.SPDFactor) (*linalg.Sym, error)                             = (*linalg.SPDFactor).Inverse
	_ func(*linalg.Matrix, *linalg.Matrix) (*linalg.Matrix, error)             = linalg.Mul
	_ float64                                                                  = linalg.ConditionTolerance
	_ func(int, linalg.CoMomentMode) (*linalg.CoMoment, error)                 = linalg.NewCoMoment
	_ linalg.CoMomentMode                                                      = linalg.Listwise
	_ linalg.CoMomentMode                                                      = linalg.Pairwise
	_ func(linalg.CoMomentMode) string                                         = linalg.CoMomentMode.String
	_ func(*linalg.CoMoment, []float64, float64)                               = (*linalg.CoMoment).Add
	_ func(*linalg.CoMoment, *linalg.CoMoment) error                           = (*linalg.CoMoment).Merge
	_ func(*linalg.CoMoment) *linalg.CoMoment                                  = (*linalg.CoMoment).Clone
	_ func(*linalg.CoMoment) int                                               = (*linalg.CoMoment).P
	_ func(*linalg.CoMoment) linalg.CoMomentMode                               = (*linalg.CoMoment).Mode
	_ func(*linalg.CoMoment) int64                                             = (*linalg.CoMoment).N
	_ func(*linalg.CoMoment) int64                                             = (*linalg.CoMoment).NWeightInvalid
	_ func(*linalg.CoMoment) float64                                           = (*linalg.CoMoment).W
	_ func(*linalg.CoMoment) float64                                           = (*linalg.CoMoment).NEff
	_ func(*linalg.CoMoment, int, int) int64                                   = (*linalg.CoMoment).PairN
	_ func(*linalg.CoMoment, int, int) int64                                   = (*linalg.CoMoment).PairNMass
	_ func(*linalg.CoMoment, int, int) float64                                 = (*linalg.CoMoment).PairW
	_ func(*linalg.CoMoment, int, int) float64                                 = (*linalg.CoMoment).PairW2
	_ func(*linalg.CoMoment, int, int) float64                                 = (*linalg.CoMoment).PairNEff
	_ func(*linalg.CoMoment) *linalg.Vec                                       = (*linalg.CoMoment).Mean
	_ func(*linalg.CoMoment, int) *linalg.Sym                                  = (*linalg.CoMoment).Cov
	_ func(*linalg.CoMoment) *linalg.Sym                                       = (*linalg.CoMoment).Corr
	_ func([]*linalg.CoMoment) (*linalg.CoMoment, error)                       = linalg.MergeTree
	_ int                                                                      = linalg.MergeBlockSize
	_                                                                          = perrors.PULSE_MATRIX_SINGULAR
	_                                                                          = perrors.PULSE_MATRIX_SHAPE_MISMATCH
)
