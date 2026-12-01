package descriptor

import (
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/frankbardon/pulse/internal/vectors"
	"github.com/frankbardon/pulse/types"
)

// FeatureKind classifies one row of the feature table. It is the
// vocabulary feature profiles are written in: a profile lists feature
// NAMES, and the kind decides how a name is spelled and which surface it
// gates.
type FeatureKind string

// The four feature kinds. Operators are spelled bare (their registered
// SCREAMING_SNAKE name); every other kind is spelled `<kind>:<name>`.
const (
	// FeatureKindCapability is an engine capability: a facade method
	// family, its CLI leaves and MCP tools, or a request slot.
	FeatureKindCapability FeatureKind = "capability"
	// FeatureKindOperator is a registered operator — every
	// types.All*Types() entry (AGG/ATTR/FILTER/GROUP/WIN/FEAT/TEST/REG/
	// OVERLAY). Extension operators are operators too, but they are not
	// rows of this table: they carry no Since.
	FeatureKindOperator FeatureKind = "operator"
	// FeatureKindIOFormat is one tabular I/O format, gating BOTH its
	// import and its export direction.
	FeatureKindIOFormat FeatureKind = "io_format"
	// FeatureKindMCPExtra is an MCP surface that is neither a tool nor
	// core: a prompt or the cohort-resource enumeration.
	FeatureKindMCPExtra FeatureKind = "mcp_extra"
)

// AllFeatureKinds returns the four kinds in a stable order.
func AllFeatureKinds() []FeatureKind {
	return []FeatureKind{
		FeatureKindCapability,
		FeatureKindOperator,
		FeatureKindIOFormat,
		FeatureKindMCPExtra,
	}
}

// BuiltinFeatureSince is the Since every built-in feature carries: the
// v1.0.0 line is the baseline the feature table starts from.
const BuiltinFeatureSince = "1.0.0"

// Feature is one row of the internal feature table. It is deliberately
// NOT a field on any public struct (descriptor.Operator and friends stay
// untouched), so the manifest and public API goldens do not move.
type Feature struct {
	// Name is the one spelling a profile uses: bare for operators,
	// `<kind>:<name>` for every other kind. There are no aliases.
	Name string
	// Kind classifies the row.
	Kind FeatureKind
	// Since is the Pulse release (major.minor.patch) that introduced the
	// feature.
	Since string
	// DependsOn is the feature's dependency expression: the AND of its
	// groups, each group an any-of set of feature names. A feature is
	// usable only when, for EVERY group, at least one named feature is
	// also present. nil means no dependency. Rows never spell this by
	// hand — withDependencies derives it from the host rules and the
	// hard-edge table below.
	DependsOn [][]string
}

// FeatureName spells a feature of kind k whose bare name is bare: the
// bare name itself for an operator, `<kind>:<bare>` otherwise.
func FeatureName(k FeatureKind, bare string) string {
	if k == FeatureKindOperator {
		return bare
	}
	return string(k) + ":" + bare
}

func capability(bare string) Feature {
	return Feature{Name: FeatureName(FeatureKindCapability, bare), Kind: FeatureKindCapability, Since: BuiltinFeatureSince}
}

func ioFormat(bare string) Feature {
	return Feature{Name: FeatureName(FeatureKindIOFormat, bare), Kind: FeatureKindIOFormat, Since: BuiltinFeatureSince}
}

func mcpExtra(bare string) Feature {
	return Feature{Name: FeatureName(FeatureKindMCPExtra, bare), Kind: FeatureKindMCPExtra, Since: BuiltinFeatureSince}
}

func op(name string) Feature {
	return Feature{Name: name, Kind: FeatureKindOperator, Since: BuiltinFeatureSince}
}

// Capability feature names, referenced by the MCP tool and command
// binding tables and the instance manifest.
var (
	featProcess           = FeatureName(FeatureKindCapability, "process")
	featCompose           = FeatureName(FeatureKindCapability, "compose")
	featComposeSweep      = FeatureName(FeatureKindCapability, "compose_sweep")
	featSweepSampling     = FeatureComposeSweepSampling
	featSweepAdaptive     = FeatureComposeSweepAdaptive
	featComposeFits       = FeatureName(FeatureKindCapability, "compose_fits")
	featComposeOpt        = FeatureComposeOptimize
	featComposeCompare    = FeatureName(FeatureKindCapability, "compose_compare")
	featComposePostFit    = FeatureComposePostFit
	featSweepBind         = FeatureComposeSweepBind
	featComposeBanner     = FeatureName(FeatureKindCapability, "compose_banner")
	featComposeBase       = FeatureName(FeatureKindCapability, "compose_base")
	featModelSave         = FeatureModelSave
	featRegHoldout        = FeatureRegressionHoldout
	featRegOrder          = FeatureRegressionOrder
	featModels            = FeatureModels
	featForEach           = FeatureForEach
	featProcessChain      = FeatureName(FeatureKindCapability, "process_chain")
	featFacet             = FeatureName(FeatureKindCapability, "facet")
	featSample            = FeatureName(FeatureKindCapability, "sample")
	featLookup            = FeatureName(FeatureKindCapability, "lookup")
	featImport            = FeatureName(FeatureKindCapability, "import")
	featDedup             = FeatureName(FeatureKindCapability, "dedup")
	featMaterialize       = FeatureName(FeatureKindCapability, "materialize")
	featMaterializeOutput = FeatureMaterializeOutput
	featRake              = FeatureName(FeatureKindCapability, "rake")
	featRecommend         = FeatureName(FeatureKindCapability, "recommend")
	featExplain           = FeatureName(FeatureKindCapability, "explain")
	featLabels            = FeatureName(FeatureKindCapability, "labels")
	featRangeTables       = FeatureName(FeatureKindCapability, "range_tables")
	featLookupTables      = FeatureLookupTables
	featCrosstab          = FeatureName(FeatureKindCapability, "crosstab")
	featCrosstabCells     = FeatureCrosstabCells
	featJoins             = FeatureName(FeatureKindCapability, "joins")
	featUnion             = FeatureUnion
	featStream            = FeatureName(FeatureKindCapability, "stream")
	featWatch             = FeatureName(FeatureKindCapability, "watch")
	featFilterToFile      = FeatureName(FeatureKindCapability, "filter_to_file")
	featIndex             = FeatureName(FeatureKindCapability, "index")
	featShard             = FeatureName(FeatureKindCapability, "shard")
	featWiden             = FeatureName(FeatureKindCapability, "widen")
	featSynth             = FeatureName(FeatureKindCapability, "synth")
	featExport            = FeatureName(FeatureKindCapability, "export")
	featWeighting         = FeatureWeighting
	featMultiplicity      = FeatureMultiplicity
	featMatrices          = FeatureName(FeatureKindCapability, "matrices")
	featParams            = FeatureParams
	featSEMMeans          = FeatureSEMMeanStructure
	featSEMGroups         = FeatureSEMGroups
	featSEMDefined        = FeatureSEMDefined
	featSEMBootstrap      = FeatureSEMBootstrap
	featSEMOrdinal        = FeatureSEMOrdinal
)

// FeatureSEMMeanStructure is capability:sem_meanstructure — MAT_SEM's
// mean structure: params.meanstructure and the `~ 1` intercept / latent
// mean lines of params.model, and the outputs only a mean structure
// emits (auxiliary.implied_means / observed_means). Hidden, the params
// key is an unknown key and a `~ 1` line is refused (vectors.SEMHidden).
const FeatureSEMMeanStructure = vectors.SEMFeatureMeanStructure

// FeatureSEMGroups is capability:sem_groups — MAT_SEM's joint
// multi-group fit: params.group, group_reference, group_equal,
// group_partial and the per-group c(...) modifiers of params.model,
// and the per-level outputs (auxiliary.<name>.<level>, vectors.group /
// label, scalars chi2_group_<level> / n_group_<level>). A grouped fit
// always models the means, so it needs capability:sem_meanstructure.
const FeatureSEMGroups = vectors.SEMFeatureGroups

// FeatureSEMDefined is capability:sem_defined — MAT_SEM's lavaan
// defined parameters: the `name := expr` lines of params.model, whose
// rows (delta-method SE, z, p, interval) close auxiliary.estimates. It
// owns model syntax only — no params key, no output key. Hidden, a :=
// line is refused (vectors.SEMHidden).
const FeatureSEMDefined = vectors.SEMFeatureDefined

// FeatureSEMBootstrap is capability:sem_bootstrap — MAT_SEM's seeded
// non-parametric bootstrap (lavaan's se = "bootstrap"): params.resample,
// bootstrap_iters, rng_seed and ci_level, and the scalars
// bootstrap_requested / bootstrap_succeeded. Hidden, its keys are
// unknown keys and its scalars leave the manifest.
const FeatureSEMBootstrap = vectors.SEMFeatureBootstrap

// FeatureSEMOrdinal is capability:sem_ordinal — MAT_SEM's ordinal
// estimators (lavaan's DWLS / WLSMV over polychoric and polyserial
// correlations): params.estimator and params.ordered, the `x | tk`
// threshold rows and the WLSMV scaled-test scalars — and ATTR_SEM_SCORE's
// same keys (an inline ordinal fit, empirical Bayes modal scores).
// Hidden, its keys are unknown keys and its scalars leave the manifest.
const FeatureSEMOrdinal = vectors.SEMFeatureOrdinal

// FeatureParams is capability:params — the request `params` object
// (types.Request.Params): named constants every request-scoped
// expression reads as params.<name>. Exported for the MCP bound schema.
const FeatureParams = "capability:params"

// FeatureMaterializeOutput is capability:materialize_output — the
// materialize-only `output` slot (types.Request.Output), which lays out
// the schema of the cohort a materialize run writes. Hidden, a set
// `output` is an unknown field on every operation.
const FeatureMaterializeOutput = "capability:materialize_output"

// FeatureMultiplicity is capability:multiplicity — the multiple-
// comparison correction surface: every `multiplicity` slot (Request,
// Test, OverlaySpec, ComposeOverlaySpec, ComposedRequest) and
// pulse.Options.DefaultMultiplicity. Exported because the root facade
// (DefaultMultiplicity refusal) reads it too.
const FeatureMultiplicity = "capability:multiplicity"

// FeatureCrosstabCells is capability:crosstab_cells — the multi-measure
// crosstab: the `cells` key on CrosstabSpec (several measures as stub
// rows) and the MEASURE-folded payload slots it produces
// (MatrixPayload.cell_labels / measures, CrosstabComponents.measures).
// Exported for the MCP bound schema.
const FeatureCrosstabCells = "capability:crosstab_cells"

// FeatureForEach is capability:for_each — the item fan-out: the
// `for_each` key on Window, Feature, Attribute, Aggregation,
// MatrixSpec and OptimizeSpec. Exported because the
// MCP binder (nested for_each properties) reads it.
const FeatureForEach = "capability:for_each"

// FeatureModelSave is capability:model_save — the `save` key on a
// RegressionSpec and a ComposedRequest `fits` entry, which writes the
// fit as a model file. Exported for the MCP bound schema.
const FeatureModelSave = "capability:model_save"

// FeatureRegressionHoldout is capability:regression_holdout — the
// `holdout` predicate on a regression slot (RegressionSpec.Holdout) and
// the out-of-sample figures it produces (RegressionResult.Holdout).
const FeatureRegressionHoldout = "capability:regression_holdout"

// FeatureRegressionOrder is capability:regression_order — the `order`
// block on a regression slot (RegressionSpec.Order): the engine sorts
// the rows and refuses a gap or a repeat before any fit.
const FeatureRegressionOrder = "capability:regression_order"

// FeatureLookupTables is capability:lookup_tables — the registered
// LookupTables (Options.Extensions.LookupTables and the
// Options.LookupTablesDir / PULSE_LOOKUP_TABLES_DIR files) and the
// lookup() expression function over them. Hidden, pulse.New registers
// no lookup table (withoutHiddenExtensions), so lookup() is undeclared
// at predict and at run exactly as on an instance that registered none.
// Exported for the root package's drop.
const FeatureLookupTables = "capability:lookup_tables"

// FeatureModels is capability:models — the `models` key on a Request
// and a FacetRequest, which loads saved model files by name into the
// bound-model namespace. Exported for the MCP bound schema.
const FeatureModels = "capability:models"

// FeatureComposeSweepSampling is capability:compose_sweep_sampling —
// the compose sweep's sampling modes (random / lhs) with their
// `samples`, `rng_seed`, axis `range` and the ComposedResponse
// `sweep_seed` echo. Exported because the MCP binder (the bound sweep
// schema) reads it too.
const FeatureComposeSweepSampling = "capability:compose_sweep_sampling"

// FeatureComposeSweepAdaptive is capability:compose_sweep_adaptive —
// the compose sweep's adaptive modes (each round's points chosen from
// the ranked values of the rounds before) with their `budget`.
// Exported because the MCP binder (the bound sweep schema) reads it
// too.
const FeatureComposeSweepAdaptive = "capability:compose_sweep_adaptive"

// FeatureComposeOptimize is capability:compose_optimize — the
// ComposedRequest `optimize` blocks (a block's `posterior` included:
// it optimises over a REG_MMM_BAYES fit's draws and adds each
// variable's `interval`) and the ComposedResponse `optimizations` they
// produce. Exported because the MCP binder (the
// bound compose schema) reads it too.
const FeatureComposeOptimize = "capability:compose_optimize"

// FeatureComposeSweepBind is capability:compose_sweep_bind — a `fits`
// entry's `from_sweep`, which binds the ranked sweep winner's
// regression as a named fit. Exported because the MCP binder (the bound
// fits schema) reads it too.
const FeatureComposeSweepBind = "capability:compose_sweep_bind"

// FeatureComposePostFit is capability:compose_post_fit — the
// ComposedRequest `post_fit` entries (runs of embedder-registered
// POSTFIT_<NAMESPACE>_<NAME> operators over the batch's finished fits)
// and the ComposedResponse `post_fit` results. Every registered post-fit
// operator depends on it, as a built-in MAT_* operator depends on
// capability:matrices. Exported because the root facade (the feature
// universe's extension edges) reads it too.
const FeatureComposePostFit = "capability:compose_post_fit"

// FeatureUnion is capability:union — the cohort union: the `union` and
// `union_source_field` slots of a Request, ChainRequest, FacetRequest,
// SampleRequest and LookupRequest, which read several labelled cohorts
// as one record stream tagged by a virtual source field. Hidden, a set
// union slot is an unknown field on every root. Exported for the root
// facade and the MCP binder.
const FeatureUnion = "capability:union"

// FeatureWeighting is capability:weighting — the row-weight surface:
// the request-root `weight`, every per-slot `weight`, and
// pulse.Options.DefaultWeight (.claude/reference/weighting.md, Feature
// profile). Exported because the root facade (DefaultWeight refusal)
// and the MCP binder (nested weight properties) read it too.
const FeatureWeighting = "capability:weighting"

// builtinFeatures is THE feature table. Adding an operator, capability,
// I/O format or MCP extra means adding its row here, by hand —
// TestFeaturesHaveSince fails on any registry entry without a row and on
// any row without a registry entry. Synth distributions, field types,
// named tables and expr functions are deliberately absent: they are not
// features (capability:synth gates every distribution).
var builtinFeatures = withDependencies([]Feature{
	// Capabilities.
	capability("process"),            // Process (+ outputs/sort/labels/time_zone request slots)
	capability("stream"),             // ProcessStream, ProcessStreamResult
	capability("watch"),              // Watch*
	capability("compose"),            // Compose, ComposeParallel, ApplySeriesOverlays
	capability("compose_sweep"),      // ComposedRequest.Sweep + ComposedResponse.Ranking
	capability("compose_fits"),       // ComposedRequest.Fits + ComposedResponse.Fits
	capability("compose_banner"),     // ComposedRequest.Banner + ComposedResponse.Banner
	capability("model_save"),         // RegressionSpec.Save + FitSpec.Save (model + population files)
	capability("regression_holdout"), // RegressionSpec.Holdout + RegressionResult.Holdout
	capability("regression_order"),   // RegressionSpec.Order (the engine-enforced row order)
	capability("models"),             // Request.Models + FacetRequest.Models + Request.Populations (load saved files)
	capability("for_each"),           // the `for_each` item fan-out on Window / Feature / Attribute / Aggregation / MatrixSpec / OptimizeSpec
	capability("process_chain"),      // ProcessChain
	capability("facet"),              // Facet, FacetSchema
	capability("sample"),             // Sample, SampleWithRequest
	capability("joins"),              // Request.Joins slot
	capability("union"),              // the union / union_source_field slots (several labelled cohorts read as one)
	capability("crosstab"),           // Request.Crosstab slot
	capability("crosstab_cells"),     // CrosstabSpec.Cells (several measures as stub rows)
	capability("lookup"),             // Lookup
	capability("index"),              // BuildIndex, VerifyIndex, ListIndexes, DropIndex
	capability("shard"),              // every shard-archive method
	capability("import"),             // managed import pool
	capability("export"),             // Export, Convert, PredictExport, PredictConvert, ImportTransfer, ExportTransfer
	capability("filter_to_file"),     // FilterToFile*
	capability("dedup"),              // Dedup
	capability("materialize"),        // pulse_materialize, pulse api materialize (the facade stays ungated)
	capability("materialize_output"), // Request.Output: the materialize-only output-schema slot
	capability("rake"),               // pulse_rake, pulse rake: rim / cell weights written to a new cohort (the facade stays ungated)
	capability("widen"),              // WidenSetField
	capability("templates"),          // request templates: pulse_templates, pulse_template_render, pulse templates (the facade stays ungated)
	capability("synth"),              // Synth, SynthStream, data-profile capture; gates every synth distribution
	capability("labels"),             // label tables + resolve
	capability("range_tables"),       // range tables
	capability("lookup_tables"),      // lookup tables + the lookup() expr function
	capability("weighting"),          // Request.Weight + every per-slot weight + Options.DefaultWeight
	capability("multiplicity"),       // every `multiplicity` slot + Options.DefaultMultiplicity
	capability("matrices"),           // Request.Vectors + Request.Matrices
	capability("sem_meanstructure"),  // MAT_SEM params.meanstructure + `~ 1` model lines
	capability("sem_groups"),         // MAT_SEM params.group / group_reference / group_equal / group_partial + c(...) modifiers
	capability("sem_defined"),        // MAT_SEM `name := expr` model lines (defined parameters)
	capability("sem_bootstrap"),      // MAT_SEM params.resample / bootstrap_iters / rng_seed / ci_level
	capability("sem_ordinal"),        // MAT_SEM params.estimator (dwls / wlsmv) / ordered
	capability("params"),             // Request.Params + FacetRequest.Params (params.<name> in expressions)
	capability("recommend"),          // pulse_recommend, pulse recommend (the facade stays ungated)
	capability("explain"),            // pulse_explain, pulse explain (the facade stays ungated)
	// The compose sweep's seeded random / lhs modes: SweepSpec.Samples /
	// RNGSeed, SweepAxis.Range and ComposedResponse.SweepSeed.
	capability("compose_sweep_sampling"),
	// The compose sweep's adaptive modes: SweepSpec.Budget and every
	// registered adaptive SweepMode, run in rounds inside phase 0.
	capability("compose_sweep_adaptive"),
	// The compose `optimize` blocks: ComposedRequest.Optimize and
	// ComposedResponse.Optimizations.
	capability("compose_optimize"),
	// A `fits` entry's `from_sweep`: the ranked sweep winner bound as a
	// named fit (FitSpec.FromSweep).
	capability("compose_sweep_bind"),
	// The nested-model comparisons of two fits: ComposedRequest.Compare
	// and ComposedResponse.Comparisons.
	capability("compose_compare"),
	// The runs of embedder-registered post-fit operators over the
	// finished fits: ComposedRequest.PostFit and ComposedResponse.PostFit.
	capability("compose_post_fit"),
	// The Compose `base`: ComposedRequest.Base, merged into every
	// explicit slot.
	capability("compose_base"),

	// I/O formats — io.Formats(). One name gates import AND export.
	ioFormat("csv"),
	ioFormat("tsv"),
	ioFormat("ndjson"),
	ioFormat("jsonarray"),
	ioFormat("parquet"),
	ioFormat("arrow"),
	ioFormat("excel"),
	ioFormat("spss"),

	// MCP extras — the cohort-resource enumeration plus one row per
	// registered prompt (see mcpPromptFeatures).
	mcpExtra("cohort_resources"),
	mcpExtra("prompt_bootstrap"),
	mcpExtra("prompt_author_request"),
	// One prompt per analytic intent (intentRegistry order; see
	// MCPIntentPrompts). Each depends on the tools its script calls.
	mcpExtra("prompt_describe"),
	mcpExtra("prompt_compare_groups"),
	mcpExtra("prompt_relationship"),
	mcpExtra("prompt_drivers"),
	mcpExtra("prompt_change_over_time"),
	mcpExtra("prompt_composition"),
	mcpExtra("prompt_benchmark"),
	mcpExtra("prompt_distribution_shape"),
	mcpExtra("prompt_segment"),
	mcpExtra("prompt_measure_construct"),
	mcpExtra("prompt_flows"),
	mcpExtra("prompt_data_quality"),

	// Aggregators — types.AllAggregationTypes().
	op("AGG_COUNT"),
	op("AGG_SUM"),
	op("AGG_AVERAGE"),
	op("AGG_MIN"),
	op("AGG_MAX"),
	op("AGG_STDDEV"),
	op("AGG_RANGE"),
	op("AGG_MODE_COUNT"),
	op("AGG_ZSCORE"),
	op("AGG_MEDIAN"),
	op("AGG_VARIANCE"),
	op("AGG_MODE"),
	op("AGG_SKEWNESS"),
	op("AGG_KURTOSIS"),
	op("AGG_DISTINCT_COUNT"),
	op("AGG_PERCENTILE"),
	op("AGG_FREQUENCY"),
	op("AGG_NULL_COUNT"),
	op("AGG_WEIGHTED_MEAN"),
	op("AGG_RATIO"),
	op("AGG_DISTINCT_SUM"),
	op("AGG_CI_LOWER"),
	op("AGG_CI_UPPER"),
	op("AGG_WELFORD"),
	op("AGG_MAPE"),
	op("AGG_RMSE"),
	op("AGG_MAE"),
	op("AGG_AUC"),
	op("AGG_SET_UNION"),
	op("AGG_SET_INTERSECTION"),
	op("AGG_SET_FREQUENCY"),
	op("AGG_SET_CARDINALITY_SUM"),
	op("AGG_SET_CARDINALITY_AVG"),
	op("AGG_SET_DISTINCT_VALUES"),
	op("AGG_VEC_MEAN"),
	op("AGG_VEC_SUM"),
	op("AGG_VEC_SD"),
	op("AGG_CONSTANT"),
	// Attributes — types.AllAttributeTypes().
	op("ATTR_CODE_IN"),
	op("ATTR_DATE_PART"),
	op("ATTR_FACTOR_SCORE"),
	op("ATTR_FORMULA"),
	op("ATTR_MAHALANOBIS"),
	op("ATTR_NORMALIZED"),
	op("ATTR_PC_SCORE"),
	op("ATTR_PERCENTILE"),
	op("ATTR_PREVIOUS_STATE"),
	op("ATTR_PROFILE_SIMILARITY"),
	op("ATTR_REG_FITTED"),
	op("ATTR_REG_INFLUENCE"),
	op("ATTR_REG_LEVERAGE"),
	op("ATTR_REG_PREDICT"),
	op("ATTR_REG_RESIDUAL"),
	op("ATTR_SCALE_SCORE"),
	op("ATTR_SEM_SCORE"),
	op("ATTR_SET_HAS"),
	op("ATTR_SET_POPCOUNT"),
	op("ATTR_TSCORE"),
	op("ATTR_VEC_DISTANCE"),
	op("ATTR_ZSCORE"),
	// Filterers — types.AllFiltererTypes().
	op("FILTER_DATE_RANGES"),
	op("FILTER_EXCLUDE"),
	op("FILTER_EXPRESSION"),
	op("FILTER_FALSE"),
	op("FILTER_INCLUDE"),
	op("FILTER_NULL"),
	op("FILTER_RANGE"),
	op("FILTER_SET_CONTAINS_ALL"),
	op("FILTER_SET_CONTAINS_ANY"),
	op("FILTER_SET_CONTAINS_NONE"),
	op("FILTER_SET_EQUALS"),
	op("FILTER_TRUE"),
	// Groupers — types.AllGroupTypes().
	op("GROUP_CATEGORY"),
	op("GROUP_DATE"),
	op("GROUP_DATE_RANGES"),
	op("GROUP_KMEANS"),
	op("GROUP_NUMERIC_RANGES"),
	op("GROUP_QUANTILE"),
	op("GROUP_RANGE"),
	op("GROUP_ROUNDED"),
	op("GROUP_SET_PER_ELEMENT"),
	op("GROUP_SET_VALUE"),
	// Windows — types.AllWindowTypes().
	op("WIN_DELTA"),
	op("WIN_DENSE_RANK"),
	// Renamed from WIN_ADSTOCK before v1.0.0 (no alias); Since unchanged.
	op("WIN_DISTRIBUTED_LAG"),
	op("WIN_EWMA"),
	op("WIN_FORMULA"),
	op("WIN_LAG"),
	op("WIN_LEAD"),
	op("WIN_LIFT"),
	op("WIN_MOVING_AVG"),
	op("WIN_PCT_CHANGE"),
	op("WIN_RANK"),
	op("WIN_ROW_NUMBER"),
	op("WIN_RUNNING_AVG"),
	op("WIN_RUNNING_SUM"),
	op("WIN_SHARE"),
	// Features — types.AllFeatureTypes().
	op("FEAT_BUCKETIZE"),
	op("FEAT_DATE_FEATURES"),
	op("FEAT_FREQUENCY_ENCODE"),
	op("FEAT_LOG"),
	op("FEAT_ONE_HOT"),
	op("FEAT_POLY"),
	op("FEAT_SQRT"),
	op("FEAT_TARGET_ENCODE"),
	op("FEAT_TRAIN_TEST_SPLIT"),
	// Statistical tests — types.AllTestTypes(). One row per test covers BOTH tiers (row test and post test).
	op("TEST_ANOVA_F"),
	op("TEST_ANOVA_RM"),
	op("TEST_ANOVA_WELCH"),
	op("TEST_BARTLETT_SPHERICITY"),
	op("TEST_BOX_M"),
	op("TEST_BROWN_FORSYTHE"),
	op("TEST_CHISQ"),
	op("TEST_FISHER_EXACT"),
	op("TEST_HOTELLING_T2"),
	op("TEST_KENDALL_TAU"),
	op("TEST_KRUSKAL_WALLIS"),
	op("TEST_KS"),
	op("TEST_MANN_WHITNEY_U"),
	op("TEST_MANOVA"),
	op("TEST_MARDIA"),
	op("TEST_PAIRED_T"),
	op("TEST_PEARSON_R"),
	op("TEST_PROP_Z"),
	op("TEST_SHAPIRO_WILK"),
	op("TEST_SPEARMAN_R"),
	op("TEST_T"),
	op("TEST_TREND"),
	op("TEST_TUKEY_HSD"),
	op("TEST_WELCH"),
	op("TEST_WILCOXON_SR"),
	op("TEST_Z_TWO_SAMPLE"),
	// Regressions — types.AllRegressionTypes().
	op("REG_BAYES_LINEAR"),
	op("REG_GLM"),
	op("REG_MMM_BAYES"),
	op("REG_MMM_HILL"),
	op("REG_MULTINOMIAL"),
	op("REG_OLS"),
	op("REG_ORDINAL"),
	// Matrix operators — types.AllMatrixTypes().
	op("MAT_COLLINEARITY"),
	op("MAT_CORRELATION"),
	op("MAT_COVARIANCE"),
	op("MAT_DISTANCE"),
	op("MAT_FACTOR"),
	op("MAT_PARTIAL_CORRELATION"),
	op("MAT_PCA"),
	op("MAT_RELIABILITY"),
	op("MAT_SEM"),
	// Overlay kinds — types.AllOverlayKinds().
	op("OVERLAY_CHISQ_COL"),
	op("OVERLAY_CHISQ_MATRIX"),
	op("OVERLAY_CHISQ_ROW"),
	op("OVERLAY_CHISQ_VS_POP"),
	op("OVERLAY_CHISQ_VS_REF"),
	op("OVERLAY_CORRESPONDENCE"),
	op("OVERLAY_DELTA_VS_BASELINE"),
	op("OVERLAY_DELTA_VS_MARGIN"),
	op("OVERLAY_DELTA_VS_PRIOR"),
	op("OVERLAY_DELTA_VS_REF"),
	op("OVERLAY_DELTA_VS_SIBLING"),
	op("OVERLAY_DELTA_VS_STAGE"),
	op("OVERLAY_FISHER_EXACT_CELL"),
	op("OVERLAY_FORMULA"),
	op("OVERLAY_INDEX_VS_BASELINE"),
	op("OVERLAY_INDEX_VS_MARGIN"),
	op("OVERLAY_INDEX_VS_POP"),
	op("OVERLAY_INDEX_VS_PRIOR"),
	op("OVERLAY_INDEX_VS_REF"),
	op("OVERLAY_INDEX_VS_ROLLING_MEAN"),
	op("OVERLAY_INDEX_VS_SIBLING"),
	op("OVERLAY_INDEX_VS_STAGE"),
	op("OVERLAY_INDEX_VS_TOTAL"),
	op("OVERLAY_KS_VS_POP"),
	op("OVERLAY_MARKOV"),
	op("OVERLAY_MATRIX_GROUP_SUMMARY"),
	op("OVERLAY_PAIRWISE_PROBIT_T"),
	op("OVERLAY_PAIRWISE_PROP_Z"),
	op("OVERLAY_PAIRWISE_TWO_MEANS_Z"),
	op("OVERLAY_PAIRWISE_WEIGHTED_TWO_MEANS_Z"),
	op("OVERLAY_PAIRWISE_WELCH_T"),
	op("OVERLAY_PANEL_INDEX_VS_REF"),
	op("OVERLAY_PROP_Z_CELL"),
	op("OVERLAY_PROP_Z_PANEL"),
	op("OVERLAY_PROP_Z_VS_PRIOR"),
	op("OVERLAY_RAKE"),
	op("OVERLAY_RANK"),
	op("OVERLAY_RETENTION"),
	op("OVERLAY_SHARE_OF_COL"),
	op("OVERLAY_SHARE_OF_ROW"),
	op("OVERLAY_SHARE_OF_TOTAL"),
	op("OVERLAY_STD_RESIDUAL"),
	op("OVERLAY_SYMMETRY"),
	op("OVERLAY_T_CELL"),
	op("OVERLAY_T_VS_PRIOR"),
	op("OVERLAY_T_VS_REF"),
	op("OVERLAY_YOY"),
	op("OVERLAY_ZSCORE_VS_MARGIN"),
	op("OVERLAY_ZSCORE_VS_POP"),
	op("OVERLAY_ZSCORE_VS_ROLLING"),
	op("OVERLAY_ZSCORE_VS_TOTAL"),
	op("OVERLAY_Z_CELL"),
	op("OVERLAY_Z_VS_PRIOR"),
	op("OVERLAY_Z_VS_REF"),
})

// requestHosts is the any-of group every request-executing feature
// depends on: an operator or request slot is incoherent without at least
// one capability that executes a Request.
var requestHosts = []string{featProcess, featCompose, featProcessChain}

// processOnly lists the capabilities that exist only as a mode of Process
// (streaming, watching, filter-to-file, materialize — which runs Process's
// pre-flight and record-level pipeline) and so depend on it alone.
var processOnly = map[string]bool{
	featStream:       true,
	featWatch:        true,
	featFilterToFile: true,
	featMaterialize:  true,
}

// requestSlotCapabilities are request slots modelled as capabilities;
// like operators they need a request-executing host.
var requestSlotCapabilities = map[string]bool{
	featJoins:      true,
	featCrosstab:   true,
	featWeighting:  true,
	featMatrices:   true,
	featForEach:    true,
	featModelSave:  true,
	featRegHoldout: true,
	featRegOrder:   true,
	// capability:params rides modelsHosts instead: a facet's filterers
	// read params too.
}

// modelsHosts is the any-of host group of capability:models and
// capability:params: every request host, plus capability:facet
// (FacetRequest.Models feeds the facet filterers' coef(),
// FacetRequest.Params their params.<name> reads).
var modelsHosts = []string{featProcess, featCompose, featProcessChain, featFacet}

// unionHosts is the any-of host group of capability:union: every root
// carrying the union slots — the request hosts (a Process, a Compose
// slot, a chain's stage 0; streaming and materialize ride Process), the
// rich facet, sample and the point lookup.
var unionHosts = []string{featProcess, featCompose, featProcessChain, featFacet, featSample, featLookup}

// slotTokenSet is the prose vocabulary one slot-owning capability owns:
// the wire tokens that name its request / response slots, and the topic
// a guidance sentence naming one of them must be about.
type slotTokenSet struct {
	// tokens are whole [A-Za-z0-9_] runs. hiddenProseNames adds them
	// when the capability is hidden, so the prose scrub drops every
	// sentence naming one.
	tokens []string
	// topic matches a sentence that is ABOUT the slot once the tokens
	// are cut out of it (the SLOT-TOKEN guidance lint): a sentence that
	// names a token without being about the slot would be over-dropped
	// on an instance hiding the capability. nil only when tokens is
	// empty.
	topic *regexp.Regexp
}

// slotTokens maps every capability that owns a request slot (a
// gatedSlots key whose visibility it decides) to the wire tokens the
// prose scrub removes when the capability is hidden. An entry may be
// empty; a missing one fails TestSlotTokens_EveryRequestSlotCapability.
// Tokens are wire-specific: a slot key that is also an everyday English
// word ("joins", "weight", "crosstab" as a noun several hosts share) is
// left out, since dropping every sentence using the word would
// over-drop. Request.Return and the other ungated slots have no owning
// capability, so no entry.
var slotTokens = map[string]slotTokenSet{
	featMultiplicity: {
		tokens: []string{"multiplicity", "p_adjusted", "significant_adjusted"},
		topic:  regexp.MustCompile(`(?i)\b(?:adjust\w*|correct\w*|multiple\s+comparisons?|family|family-wise|false\s+discovery|bonferroni|holm)\b`),
	},
	featWeighting: {
		// `weight` itself is English (body weight, AGG_WEIGHTED_MEAN's
		// weight_field); sum_weights / n_eff are AGG_WEIGHTED_MEAN's own
		// component keys too, so they stay visible without the slot.
		tokens: []string{"n_weight_invalid", "weight_aware"},
		topic:  regexp.MustCompile(`(?i)weight`),
	},
	featMatrices: {
		tokens: []string{"vectors", "matrices", "n_listwise_dropped", "min_pair_n", "max_pair_n"},
		topic:  regexp.MustCompile(`(?i)\b(?:matri\w*|vectors?|MAT_[A-Z_]+|correlation|covariance)\b`),
	},
	featCrosstab: {
		// `crosstab` names the MATRIX host other capabilities' overlays
		// describe too (OVERLAY_SHARE_OF_TOTAL runs on a series host).
		tokens: []string{"margin_aggregations"},
		topic:  regexp.MustCompile(`(?i)\b(?:margins?|crosstab)\b`),
	},
	// `joins` is an English verb ("joins the family").
	featJoins: {},
	// `union` is set-algebra English too (a set field's union, a
	// widened dictionary); the source-field key is wire-specific.
	featUnion: {
		tokens: []string{"union_source_field"},
		topic:  regexp.MustCompile(`(?i)\b(?:union|cohorts?|members?|_source|labell?ed)\b`),
	},
	// The overlay hosts' slot is `overlays`, shared by all four hosts;
	// the overlay kinds a hidden host runs are operator names the scrub
	// already removes.
	featCompose:      {},
	featProcessChain: {},
	featFacet:        {},
	// `sweep` and `ranking` are everyday English; no guidance sentence
	// names the slot yet.
	featComposeSweep: {},
	// `samples`, `range` and `seed` are everyday English, `rng_seed` is
	// MAT_SEM's and REG_RESAMPLE's key too; no guidance sentence names
	// the `sweep_seed` echo.
	featSweepSampling: {},
	// `budget` is everyday English; no guidance sentence names it.
	featSweepAdaptive: {},
	// `optimize` / `optimizations` are everyday English; no guidance
	// sentence names the slot yet.
	featComposeOpt: {},
	// `fits` is everyday English; no guidance sentence names the slot.
	featComposeFits: {},
	// `from_sweep` names the key only; no guidance sentence names it
	// yet.
	featSweepBind: {},
	// `compare` / `comparisons` are everyday English; no guidance
	// sentence names the slot.
	featComposeCompare: {},
	// `post_fit` names the slot only; no guidance sentence names it.
	featComposePostFit: {},
	// `banner` names the slot only; no guidance sentence names it yet.
	featComposeBanner: {},
	// `base` is everyday English; no guidance sentence names the slot.
	featComposeBase: {},
	// `save` is everyday English; no guidance sentence names the slot.
	featModelSave: {},
	// `holdout` is everyday modelling English (a train / holdout split
	// with a filter or a range grouper); no guidance sentence names the
	// slot.
	featRegHoldout: {},
	// `order` is everyday English; no guidance sentence names the slot.
	featRegOrder: {},
	// `models` is everyday English; no guidance sentence names the slot.
	featModels: {},
	// `params` is every operator's own configuration key too (a
	// filterer's, an overlay's params.formula), so the request slot
	// owns no token.
	featParams: {},
	// `for_each` names the item key only; no guidance sentence names it.
	featForEach: {},
	// `output` is everyday English (an operator's output columns), so
	// the slot's own refusal codes are its tokens: a sentence naming
	// one (pulse_materialize's description) is about the slot.
	featMaterializeOutput: {
		tokens: []string{"PULSE_MATERIALIZE_OUTPUT_ONLY", "PULSE_MATERIALIZE_OUTPUT_INVALID",
			"PULSE_MATERIALIZE_OUTPUT_UNKNOWN_COLUMN", "PULSE_MATERIALIZE_OUTPUT_DUPLICATE", "PULSE_MATERIALIZE_OUTPUT_NULL"},
		topic: regexp.MustCompile(`(?i)\boutput\b`),
	},
	// pulse_explain's `sample` root slot: "sample" is everyday English
	// (a sample of rows, sample size).
	featSample: {},
	// `cells` and `measures` are everyday English, and no guidance
	// sentence names the `cell_labels` payload slot yet.
	featCrosstabCells: {},
}

// slotTokenHomonyms lists, per slot token, the tokens that mark a
// sentence as naming a DIFFERENT slot spelled the same way: such a
// sentence is never a hit for that token. LookupRequest.multiplicity is
// pulse_lookup's duplicate-key mode, not a correction block.
// pulse_import's `vectors` argument declares native vec_f32 / vec_f64
// FIELDS — a format feature no profile gates — not the request's
// virtual-vector slot capability:matrices owns, so an import sentence
// (one naming a field type, `vector_kinds` or the import refusal) keeps
// its prose under a matrices-free profile.
var slotTokenHomonyms = map[string][]string{
	"multiplicity": {"assert_unique", "LookupMultiplicity", "PULSE_LOOKUP_AMBIGUOUS"},
	"vectors":      {"vec_f32", "vec_f64", "vector_kinds", "PULSE_IMPORT_VECTOR_INVALID"},
}

// SlotTokenHomonymMarkers returns the marker tokens (a fresh slice,
// possibly empty) that make a sentence naming slot token tok name a
// different, same-spelled surface (slotTokenHomonyms).
func SlotTokenHomonymMarkers(tok string) []string {
	return append([]string(nil), slotTokenHomonyms[tok]...)
}

// SlotTokenCapabilities returns the capabilities with a slot-token
// entry, sorted.
func SlotTokenCapabilities() []string {
	out := make([]string, 0, len(slotTokens))
	for c := range slotTokens {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// SlotTokensOf returns the wire tokens capability owns (a fresh slice,
// possibly empty) and whether it has an entry.
func SlotTokensOf(capability string) ([]string, bool) {
	s, ok := slotTokens[capability]
	return append([]string(nil), s.tokens...), ok
}

// overlayHostKinds lists, per host capability, the overlay kinds that
// host can run. It mirrors the engine's per-host overlay handler maps
// one for one, and TestProfileDependenciesComplete (internal/processing)
// asserts equality in both directions:
//
//   - capability:crosstab      ← overlayHandlers (the MATRIX host a
//     crosstab Request produces, under any request-executing host)
//   - capability:compose       ← composeOverlayHandlers +
//     composeOverlayMultiLayerHandlers + seriesOverlayHandlers (the
//     series host is reached only through ApplySeriesOverlays, which the
//     compose capability gates)
//   - capability:process_chain ← chainOverlayHandlers
//   - capability:facet         ← facetOverlayHandlers
//   - capability:matrices      ← matrixResultOverlayHandlers (the
//     MATRIX_RESULT host a Request.Matrices request produces)
//
// An overlay kind depends on the any-of set of every host listing it.
var overlayHostKinds = map[string][]string{
	featCrosstab: {
		"OVERLAY_CHISQ_COL",
		"OVERLAY_CHISQ_MATRIX",
		"OVERLAY_CHISQ_ROW",
		"OVERLAY_CORRESPONDENCE",
		"OVERLAY_DELTA_VS_MARGIN",
		"OVERLAY_FISHER_EXACT_CELL",
		"OVERLAY_FORMULA",
		"OVERLAY_INDEX_VS_MARGIN",
		"OVERLAY_MARKOV",
		"OVERLAY_PAIRWISE_PROBIT_T",
		"OVERLAY_PAIRWISE_PROP_Z",
		"OVERLAY_PAIRWISE_TWO_MEANS_Z",
		"OVERLAY_PAIRWISE_WEIGHTED_TWO_MEANS_Z",
		"OVERLAY_PAIRWISE_WELCH_T",
		"OVERLAY_PROP_Z_VS_PRIOR",
		"OVERLAY_RAKE",
		"OVERLAY_RETENTION",
		"OVERLAY_SHARE_OF_COL",
		"OVERLAY_SHARE_OF_ROW",
		"OVERLAY_SHARE_OF_TOTAL",
		"OVERLAY_STD_RESIDUAL",
		"OVERLAY_SYMMETRY",
		"OVERLAY_T_VS_PRIOR",
		"OVERLAY_ZSCORE_VS_MARGIN",
		"OVERLAY_Z_VS_PRIOR",
	},
	featCompose: {
		// composeOverlayHandlers.
		"OVERLAY_CHISQ_VS_REF",
		"OVERLAY_DELTA_VS_REF",
		"OVERLAY_FORMULA",
		"OVERLAY_INDEX_VS_REF",
		"OVERLAY_PROP_Z_CELL",
		"OVERLAY_PROP_Z_PANEL",
		"OVERLAY_RANK",
		"OVERLAY_T_CELL",
		"OVERLAY_T_VS_REF",
		"OVERLAY_Z_CELL",
		"OVERLAY_Z_VS_REF",
		// composeOverlayMultiLayerHandlers.
		"OVERLAY_PANEL_INDEX_VS_REF",
		// seriesOverlayHandlers.
		"OVERLAY_DELTA_VS_BASELINE",
		"OVERLAY_DELTA_VS_PRIOR",
		"OVERLAY_DELTA_VS_SIBLING",
		"OVERLAY_INDEX_VS_BASELINE",
		"OVERLAY_INDEX_VS_PRIOR",
		"OVERLAY_INDEX_VS_ROLLING_MEAN",
		"OVERLAY_INDEX_VS_SIBLING",
		"OVERLAY_INDEX_VS_TOTAL",
		"OVERLAY_PROP_Z_VS_PRIOR",
		"OVERLAY_SHARE_OF_TOTAL",
		"OVERLAY_T_VS_PRIOR",
		"OVERLAY_YOY",
		"OVERLAY_ZSCORE_VS_ROLLING",
		"OVERLAY_ZSCORE_VS_TOTAL",
		"OVERLAY_Z_VS_PRIOR",
	},
	featMatrices: {
		// matrixResultOverlayHandlers: the MATRIX_RESULT host reads
		// Response.Matrices, which capability:matrices gates.
		"OVERLAY_MATRIX_GROUP_SUMMARY",
	},
	featProcessChain: {
		"OVERLAY_DELTA_VS_STAGE",
		"OVERLAY_INDEX_VS_STAGE",
	},
	featFacet: {
		"OVERLAY_CHISQ_VS_POP",
		"OVERLAY_INDEX_VS_POP",
		"OVERLAY_KS_VS_POP",
		"OVERLAY_ZSCORE_VS_POP",
	},
}

// hardEdges are the component- and result-reading dependencies: each
// value is ONE any-of group ANDed after the host group (most name a
// single operator). They are the edges the engine enforces at run time
// today:
//
//   - The Welford-reading overlays consume the {mean, variance, n} triple
//     only AGG_WELFORD emits on the host's cell/row components (the
//     prior-period T / Z kinds also read an AGG_VARIANCE / AGG_STDDEV
//     measure's; OVERLAY_PROP_Z_VS_PRIOR an AGG_AVERAGE share).
//   - OVERLAY_PAIRWISE_WEIGHTED_TWO_MEANS_Z reads the weighted moments
//     AGG_WEIGHTED_MEAN or a weighted AGG_AVERAGE cell emits — either
//     operator satisfies it.
//   - ATTR_REG_* fit an OLS model through the regression engine.
//   - OVERLAY_YOY refuses any series host whose first grouper is not
//     GROUP_DATE (it reads the date grouper's frequency).
//   - capability:filter_to_file compiles an Expression predicate and
//     every translatable filterer of the request into one
//     engine-internal FILTER_EXPRESSION, so hiding FILTER_EXPRESSION
//     would break FilterToFile for nearly any request.
//   - every MAT_* operator rides the Request.Matrices slot, which
//     capability:matrices gates.
//   - capability:sem_meanstructure is a params surface of any inline
//     SEM fit, MAT_SEM's or ATTR_SEM_SCORE's (and capability:sem_groups,
//     a groupEdges row, also needs it: a multi-group fit always models
//     the means); capability:sem_defined is the same fits' model
//     syntax and capability:sem_ordinal their params surface (an inline
//     ordinal fit, scored by EBM), capability:sem_bootstrap a MAT_SEM
//     params surface.
//   - capability:model_save writes a fitted regression or a vector
//     fit, so it needs any-of the REG_* operators, the fitted vector
//     attributes and capability:matrices.
//   - capability:regression_holdout holds rows out of a regression
//     slot's fit and scores them: it needs any-of the REG_* operators.
//   - capability:params declares constants only an expression reads:
//     it needs any-of ATTR_FORMULA, FILTER_EXPRESSION, OVERLAY_FORMULA,
//     WIN_FORMULA and capability:regression_holdout (a total() argument
//     rides ATTR_FORMULA).
//   - capability:models loads a model only a scoring reference reads
//     (ATTR_REG_PREDICT, an ATTR_REG_FITTED / RESIDUAL params.fit, or
//     coef() in ATTR_FORMULA / FILTER_EXPRESSION)
//     and a population only a params.fit reads (the fitted vector
//     attributes, ATTR_VEC_DISTANCE, capability:matrices).
//
// TEST_TUKEY_HSD after TEST_ANOVA_F is deliberately absent: its inputs
// are plain numeric params, so the pairing is advice, not a dependency.
var hardEdges = map[string][]string{
	"OVERLAY_T_CELL":               {"AGG_WELFORD"},
	"OVERLAY_Z_CELL":               {"AGG_WELFORD"},
	"OVERLAY_T_VS_REF":             {"AGG_WELFORD"},
	"OVERLAY_Z_VS_REF":             {"AGG_WELFORD"},
	"OVERLAY_PAIRWISE_WELCH_T":     {"AGG_WELFORD"},
	"OVERLAY_PAIRWISE_TWO_MEANS_Z": {"AGG_WELFORD"},
	// The prior-period kinds read a measure's moments: the Welford triple
	// (any of the three built-ins carrying it) or an AGG_AVERAGE share.
	"OVERLAY_T_VS_PRIOR":                    {"AGG_STDDEV", "AGG_VARIANCE", "AGG_WELFORD"},
	"OVERLAY_Z_VS_PRIOR":                    {"AGG_STDDEV", "AGG_VARIANCE", "AGG_WELFORD"},
	"OVERLAY_PROP_Z_VS_PRIOR":               {"AGG_AVERAGE"},
	"OVERLAY_PAIRWISE_WEIGHTED_TWO_MEANS_Z": {"AGG_AVERAGE", "AGG_WEIGHTED_MEAN"},
	"ATTR_REG_FITTED":                       {"REG_OLS"},
	"ATTR_REG_LEVERAGE":                     {"REG_OLS"},
	"ATTR_REG_INFLUENCE":                    {"REG_OLS"},
	// Scores a bound fit of any scorable regression type.
	"ATTR_REG_PREDICT":  {"REG_BAYES_LINEAR", "REG_GLM", "REG_MMM_BAYES", "REG_MMM_HILL", "REG_MULTINOMIAL", "REG_OLS", "REG_ORDINAL"},
	"ATTR_REG_RESIDUAL": {"REG_OLS"},
	"OVERLAY_YOY":       {"GROUP_DATE"},
	featFilterToFile:    {"FILTER_EXPRESSION"},
	// MAT_SEM's mean structure and defined parameters are params / model
	// surfaces of every inline SEM fit: MAT_SEM's and ATTR_SEM_SCORE's.
	featSEMMeans:              {string(types.ATTR_SEM_SCORE), string(types.MAT_SEM)},
	featSEMDefined:            {string(types.ATTR_SEM_SCORE), string(types.MAT_SEM)},
	featSEMBootstrap:          {string(types.MAT_SEM)},
	featSEMOrdinal:            {string(types.ATTR_SEM_SCORE), string(types.MAT_SEM)},
	"MAT_COLLINEARITY":        {featMatrices},
	"MAT_CORRELATION":         {featMatrices},
	"MAT_COVARIANCE":          {featMatrices},
	"MAT_DISTANCE":            {featMatrices},
	"MAT_FACTOR":              {featMatrices},
	"MAT_PARTIAL_CORRELATION": {featMatrices},
	"MAT_PCA":                 {featMatrices},
	"MAT_RELIABILITY":         {featMatrices},
	"MAT_SEM":                 {featMatrices},

	// A sweep expands into Compose slots: without Compose there is
	// nothing to expand into.
	featComposeSweep: {featCompose},
	// A sampling mode is a sweep mode: without the sweep there is
	// nothing to draw the slots of.
	featSweepSampling: {featComposeSweep},
	// An optimize block is a Compose slot: without Compose there is no
	// batch to solve it in (its coef() reads the batch's fits, but a
	// block over params alone needs none).
	featComposeOpt: {featCompose},
	// A post-fit entry runs over the batch's finished fits: without
	// `fits` (which needs Compose) there is no fit to read.
	featComposePostFit: {featComposeFits},
	// A base is merged into Compose slots: without Compose there are no
	// slots to merge it into.
	featComposeBase: {featCompose},
	// The output slot lays out a materialize run's cohort: without
	// materialize there is no run to read it.
	featMaterializeOutput: {featMaterialize},
	// The measures are a crosstab's cells: without the crosstab host
	// there is no table to fold them into.
	featCrosstabCells: {featCrosstab},
	// A save writes a fitted regression (a model file) or a vector fit
	// (a population file): without a regression or a vector battery
	// there is nothing to save.
	featModelSave: {string(types.ATTR_FACTOR_SCORE), string(types.ATTR_MAHALANOBIS), string(types.ATTR_PC_SCORE),
		string(types.REG_BAYES_LINEAR), string(types.REG_GLM), string(types.REG_MMM_BAYES), string(types.REG_MMM_HILL), string(types.REG_MULTINOMIAL), string(types.REG_OLS), string(types.REG_ORDINAL), featMatrices},
	// A holdout scores the fit of a regression slot: without a
	// regression there is nothing to hold rows out of.
	featRegHoldout: {string(types.REG_BAYES_LINEAR), string(types.REG_GLM), string(types.REG_MMM_BAYES), string(types.REG_MMM_HILL), string(types.REG_MULTINOMIAL), string(types.REG_OLS), string(types.REG_ORDINAL)},
	// An order sorts a regression slot's rows: without a regression
	// there are no rows to order.
	featRegOrder: {string(types.REG_BAYES_LINEAR), string(types.REG_GLM), string(types.REG_MMM_BAYES), string(types.REG_MMM_HILL), string(types.REG_MULTINOMIAL), string(types.REG_OLS), string(types.REG_ORDINAL)},
	// Parameters are read only by an expression (an optimize block's
	// included): without one there is nothing to read them.
	featParams: {"ATTR_FORMULA", "FILTER_EXPRESSION", "OVERLAY_FORMULA", "WIN_FORMULA", featRegHoldout, featComposeOpt},
	// A loaded model, population or SEM fit file is read only by a
	// reference: a scoring reference (ATTR_REG_PREDICT, coef()) or a
	// params.fit (a fitted vector attribute, ATTR_REG_FITTED / RESIDUAL,
	// ATTR_SEM_SCORE, a MAT_* slot), or an optimize block's coef().
	featModels: {string(types.ATTR_FACTOR_SCORE), "ATTR_FORMULA", string(types.ATTR_MAHALANOBIS), string(types.ATTR_PC_SCORE),
		"ATTR_REG_FITTED", "ATTR_REG_PREDICT", "ATTR_REG_RESIDUAL", string(types.ATTR_SEM_SCORE), string(types.ATTR_VEC_DISTANCE), "FILTER_EXPRESSION", featMatrices,
		// An optimize block's coef() over its own `models`.
		featComposeOpt},
}

// extensionRegressionEdges are the built-in features whose REG_* any-of
// group a registered extension regression (Extensions.Regressions) also
// satisfies, each with whether that regression must carry a Scorer: a
// profile enabling only a custom model can score its fits
// (ATTR_REG_PREDICT) and save them (capability:model_save — a save needs
// the scorer) or fit them in Compose (capability:compose_fits — any
// model). The static groups keep naming the built-ins: an extension is
// not a feature row, so the profile resolver consults this table.
// ATTR_REG_FITTED / RESIDUAL keep their REG_OLS edge — without a
// params.fit they refit OLS themselves.
var extensionRegressionEdges = map[string]bool{
	"ATTR_REG_PREDICT": true,
	featModelSave:      true,
	featRegHoldout:     true,
	featRegOrder:       false,
	featComposeFits:    false,
}

// ExtensionRegressionMeetsGroup reports whether a registered extension
// regression can satisfy feature's dependency group (an any-of naming
// the built-in REG_* operators) and, when it can, whether the
// regression must carry a Scorer.
func ExtensionRegressionMeetsGroup(feature string, group []string) (ok, needsScorer bool) {
	needsScorer, listed := extensionRegressionEdges[feature]
	if !listed || !slices.Contains(group, string(types.REG_OLS)) {
		return false, false
	}
	return true, needsScorer
}

// groupEdges are the dependencies needing MORE than one any-of group
// (hardEdges holds one): each group is ANDed after the host group.
//
//   - capability:compose_fits runs its fits before Compose slots and a
//     fit is one regression or one vector battery (a matrix or a fitted
//     vector attribute): it needs Compose AND any-of the REG_*
//     operators, capability:matrices and the fitted attributes.
var groupEdges = map[string][][]string{
	// A banner expands into Compose slots, each a crosstab: without
	// Compose there is nothing to expand into, without the crosstab host
	// there is no table to stitch.
	featComposeBanner: {{featCompose}, {featCrosstab}},
	// A sweep-bound fit is a `fits` entry bound from the sweep's ranked
	// winner: without the sweep there is no winner, without fits no
	// entry to bind it as.
	featSweepBind: {{featComposeSweep}, {featComposeFits}},
	// An adaptive mode is a sweep mode that searches range axes: without
	// the sweep there is nothing to search, without the sampling modes
	// no range axis (and no rng_seed to pin the search).
	featSweepAdaptive: {{featComposeSweep}, {featSweepSampling}},
	// A nested-model comparison tests two `fits` entries, both REG_OLS,
	// both REG_GLM, both REG_MULTINOMIAL (U68 E5-S2), both REG_ORDINAL
	// (a built-in declaring Compare, U68 E5-S1) or both MAT_SEM fits
	// (U69 #643, the chi-square difference): without fits there is
	// nothing to compare, without one of those operators no fit it can
	// read.
	featComposeCompare: {{featComposeFits}, {string(types.MAT_SEM), string(types.REG_GLM), string(types.REG_MULTINOMIAL), string(types.REG_OLS), string(types.REG_ORDINAL)}},
	// A multi-group fit is an inline SEM fit (MAT_SEM's or
	// ATTR_SEM_SCORE's) that always models the means.
	featSEMGroups: {{string(types.ATTR_SEM_SCORE), string(types.MAT_SEM)}, {featSEMMeans}},
	featComposeFits: {
		{featCompose},
		{string(types.ATTR_FACTOR_SCORE), string(types.ATTR_MAHALANOBIS), string(types.ATTR_PC_SCORE),
			string(types.REG_BAYES_LINEAR), string(types.REG_GLM), string(types.REG_MMM_BAYES), string(types.REG_MMM_HILL), string(types.REG_MULTINOMIAL), string(types.REG_OLS),
			string(types.REG_ORDINAL), featMatrices},
	},
}

// RequestHostCapabilities returns the request-executing host
// capabilities, in a fresh slice: the any-of group every non-overlay
// operator depends on. The profile validator gives extension operators
// the same group, so an extension operator is never enabled without a
// host to run it.
func RequestHostCapabilities() []string {
	return append([]string(nil), requestHosts...)
}

// OverlayHostCapabilities returns the host capabilities an overlay kind
// can run under, sorted. The engine-side gate compares it to handler-map
// membership; nil means the kind is listed under no host.
func OverlayHostCapabilities(kind string) []string {
	var out []string
	for host, kinds := range overlayHostKinds {
		for _, k := range kinds {
			if k == kind {
				out = append(out, host)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// withDependencies fills every row's DependsOn from the rules:
//
//   - non-overlay operators and the request-slot capabilities depend on
//     any-of the request-executing hosts;
//   - Process-only modes depend on Process;
//   - overlay kinds depend on any-of the hosts whose handler map lists
//     them;
//   - an intent prompt depends on each feature-bound tool its script
//     calls (intentPromptDependencies);
//   - then a hard edge appends its any-of group.
func withDependencies(rows []Feature) []Feature {
	for i := range rows {
		f := &rows[i]
		var groups [][]string
		switch {
		case f.Kind == FeatureKindOperator && strings.HasPrefix(f.Name, "OVERLAY_"):
			if hosts := OverlayHostCapabilities(f.Name); len(hosts) > 0 {
				groups = append(groups, hosts)
			}
		case f.Name == featModels, f.Name == featParams:
			groups = append(groups, append([]string(nil), modelsHosts...))
		case f.Name == featUnion:
			groups = append(groups, append([]string(nil), unionHosts...))
		case f.Kind == FeatureKindOperator, requestSlotCapabilities[f.Name]:
			groups = append(groups, append([]string(nil), requestHosts...))
		case processOnly[f.Name]:
			groups = append(groups, []string{featProcess})
		case isIntentPromptFeature(f.Name):
			groups = append(groups, cloneGroups(intentPromptDependencies)...)
		}
		if anyOf := hardEdges[f.Name]; len(anyOf) > 0 {
			groups = append(groups, append([]string(nil), anyOf...))
		}
		groups = append(groups, cloneGroups(groupEdges[f.Name])...)
		f.DependsOn = groups
	}
	return rows
}

func cloneGroups(groups [][]string) [][]string {
	if groups == nil {
		return nil
	}
	out := make([][]string, len(groups))
	for i, g := range groups {
		out[i] = append([]string(nil), g...)
	}
	return out
}

// Core surfaces are ALWAYS present: they are not features, cannot be
// hidden, and a profile that lists one is refused as an unknown feature.
// Kept as data so the profile validator can name them in its refusal.
var coreSurfaces = []string{
	CoreOpen,
	CoreInspect,
	CorePredict,
	CoreCountRecords,
	CoreManifest,
	CorePayloadSchema,
	CoreSkills,
	CoreExamples,
	CoreErrorsLookup,
	CoreCohortArtifacts,
}

// The always-present core surfaces.
const (
	CoreOpen            = "open"             // Open
	CoreInspect         = "inspect"          // Inspect*, ListCohorts, pulse_inspect, pulse_cohorts_list
	CorePredict         = "predict"          // Predict*, pulse_predict
	CoreCountRecords    = "count_records"    // CountRecords
	CoreManifest        = "manifest"         // Manifest, pulse_manifest
	CorePayloadSchema   = "payload_schema"   // payload JSON Schema, pulse://schema
	CoreSkills          = "skills"           // skills list/get
	CoreExamples        = "examples"         // examples search/get, examples data
	CoreErrorsLookup    = "errors_lookup"    // errors lookup
	CoreCohortArtifacts = "cohort_artifacts" // CohortArtifacts
)

// MCPToolBinding records which feature (or core surface) owns one MCP
// tool. Exactly one of Feature and Core is set. Data only today; the
// MCP registration filter consumes it in a later unit.
type MCPToolBinding struct {
	Tool    string
	Feature string
	Core    string
}

// mcpToolBindings binds every registered MCP tool (toolmeta.Names()).
// String literals, not toolmeta constants, so the table stays pure data;
// TestFeaturesHaveSince pins it to toolmeta in both directions.
var mcpToolBindings = []MCPToolBinding{
	{Tool: "pulse_inspect", Core: CoreInspect},
	{Tool: "pulse_cohorts_list", Core: CoreInspect},
	{Tool: "pulse_predict", Core: CorePredict},
	{Tool: "pulse_manifest", Core: CoreManifest},
	{Tool: "pulse_skills_list", Core: CoreSkills},
	{Tool: "pulse_skills_get", Core: CoreSkills},
	{Tool: "pulse_examples_search", Core: CoreExamples},
	{Tool: "pulse_examples_get", Core: CoreExamples},
	{Tool: "pulse_errors_lookup", Core: CoreErrorsLookup},
	{Tool: "pulse_process", Feature: featProcess},
	{Tool: "pulse_compose", Feature: featCompose},
	{Tool: "pulse_process_chain", Feature: featProcessChain},
	{Tool: "pulse_facet", Feature: featFacet},
	{Tool: "pulse_facet_schema", Feature: featFacet},
	{Tool: "pulse_sample", Feature: featSample},
	{Tool: "pulse_lookup", Feature: featLookup},
	{Tool: "pulse_import", Feature: featImport},
	{Tool: "pulse_imports_list", Feature: featImport},
	{Tool: "pulse_drop", Feature: featImport},
	{Tool: "pulse_dedup", Feature: featDedup},
	{Tool: "pulse_materialize", Feature: featMaterialize},
	{Tool: "pulse_rake", Feature: featRake},
	{Tool: "pulse_label_tables", Feature: featLabels},
	{Tool: "pulse_label_resolve", Feature: featLabels},
	{Tool: "pulse_range_tables", Feature: featRangeTables},
	{Tool: "pulse_lookup_tables", Feature: featLookupTables},
	{Tool: "pulse_recommend", Feature: featRecommend},
	{Tool: "pulse_explain", Feature: featExplain},
	{Tool: "pulse_templates", Feature: featTemplates},
	{Tool: "pulse_template_render", Feature: featTemplates},
}

// CommandBinding records which feature (or core surface) owns one
// manifest command (a CLI leaf, Manifest.Commands) or library-only
// operation (Manifest.Operations). Exactly one of Feature, Core and
// Ungated is set. Ungated marks a process-level leaf that describes the
// binary rather than the instance (the MCP server, the build version):
// it is neither a feature nor a core surface and is always listed.
type CommandBinding struct {
	Command string
	Feature string
	Core    string
	Ungated bool
}

// commandBindings binds every manifest command and operation. The
// instance manifest lists an entry iff its binding is core, ungated or
// an enabled feature. TestCommandBindings_Complete pins it to
// commands() / operations() in both directions.
var commandBindings = []CommandBinding{
	// Manifest.Commands.
	{Command: "process", Feature: featProcess},
	{Command: "compose", Feature: featCompose},
	{Command: "process-chain", Feature: featProcessChain},
	{Command: "sample", Feature: featSample},
	{Command: "facet", Feature: featFacet},
	{Command: "lookup", Feature: featLookup},
	{Command: "inspect", Core: CoreInspect},
	{Command: "cohorts", Core: CoreInspect},
	{Command: "predict", Core: CorePredict},
	// The non-Request predict leaves follow the capability owning the
	// request shape they validate (pulse_predict's alternative roots
	// are gated the same way).
	{Command: "predict-compose", Feature: featCompose},
	{Command: "predict-facet", Feature: featFacet},
	{Command: "predict-chain", Feature: featProcessChain},
	{Command: "manifest", Core: CoreManifest},
	{Command: "schema", Core: CorePayloadSchema},
	{Command: "mcp", Ungated: true},
	{Command: "synth", Feature: featSynth},
	{Command: "profile", Feature: featSynth},
	{Command: "shard create", Feature: featShard},
	{Command: "shard add", Feature: featShard},
	{Command: "shard remove", Feature: featShard},
	{Command: "shard list", Feature: featShard},
	{Command: "shard compact", Feature: featShard},
	{Command: "shard verify", Feature: featShard},
	{Command: "shard extract", Feature: featShard},
	{Command: "index build", Feature: featIndex},
	{Command: "index list", Feature: featIndex},
	{Command: "index verify", Feature: featIndex},
	{Command: "index drop", Feature: featIndex},
	{Command: "widen", Feature: featWiden},
	{Command: "dedup", Feature: featDedup},
	// The cohort default zone rides capability:import, as --zone-field
	// does at import (no feature row of its own).
	{Command: "cohort zone set", Feature: featImport},
	{Command: "cohort zone clear", Feature: featImport},
	{Command: "materialize", Feature: featMaterialize},
	{Command: "rake", Feature: featRake},
	{Command: "recommend", Feature: featRecommend},
	{Command: "explain", Feature: featExplain},
	{Command: "templates list", Feature: featTemplates},
	{Command: "templates get", Feature: featTemplates},
	{Command: "templates render", Feature: featTemplates},
	// The example cohorts follow the example library they serve (a
	// core surface): embedded in the binary, never hidden.
	{Command: "examples data", Core: CoreExamples},
	// The feature-profile tooling describes the binary, not an instance.
	{Command: "features init", Ungated: true},
	{Command: "features check", Ungated: true},
	{Command: "features diff", Ungated: true},
	{Command: "features show", Ungated: true},
	// The reference export builds its own in-memory instance (scoped by
	// --feature-profile), so it describes the binary, not this instance.
	{Command: "docs export", Ungated: true},
	{Command: "version", Ungated: true},
	// Shell completion scripts describe the binary's command tree, not
	// an instance: never hidden by a feature profile.
	{Command: "completion", Ungated: true},
	// Manifest.Operations.
	{Command: "filter_to_file", Feature: featFilterToFile},
	{Command: "process_stream", Feature: featStream},
	{Command: "synth_stream", Feature: featSynth},
	{Command: "watch", Feature: featWatch},
}

// CommandBindings returns the manifest command / operation → feature
// table in a stable order.
func CommandBindings() []CommandBinding {
	return append([]CommandBinding(nil), commandBindings...)
}

// CommandBindingOf returns the binding for one manifest command or
// operation name.
func CommandBindingOf(command string) (CommandBinding, bool) {
	for _, b := range commandBindings {
		if b.Command == command {
			return b, true
		}
	}
	return CommandBinding{}, false
}

// mcpPromptFeatures binds every registered MCP prompt
// (gosdk.RegisteredPrompts()) to its mcp_extra feature: the two
// hand-written prompts plus one generated prompt per analytic intent.
var mcpPromptFeatures = buildMCPPromptFeatures()

func buildMCPPromptFeatures() map[string]string {
	out := map[string]string{
		"pulse-bootstrap":      FeatureName(FeatureKindMCPExtra, "prompt_bootstrap"),
		"pulse-author-request": FeatureName(FeatureKindMCPExtra, "prompt_author_request"),
	}
	for _, ip := range MCPIntentPrompts() {
		out[ip.Prompt] = ip.Feature
	}
	return out
}

// intentPromptDependencies is the dependency expression of every
// intent prompt: the script calls pulse_recommend, pulse_explain and
// pulse_process, so each owning feature is its own AND group. The
// script's pulse_inspect and pulse_errors_lookup steps are core
// surfaces, always mounted, so they need no edge.
var intentPromptDependencies = [][]string{{featRecommend}, {featExplain}, {featProcess}}

// MCPIntentPrompt is one generated per-intent MCP prompt: its prompt
// name, the analytic intent it scripts, and its mcp_extra feature.
type MCPIntentPrompt struct {
	Prompt  string
	Intent  string
	Feature string
}

// IntentPromptName spells the MCP prompt of an intent:
// `pulse-<intent-kebab>` (compare_groups → pulse-compare-groups).
func IntentPromptName(intentID string) string {
	return "pulse-" + strings.ReplaceAll(intentID, "_", "-")
}

// MCPIntentPrompts returns one generated prompt per ANALYTIC intent, in
// intent-registry order. The tooling intents (prepare, simulate,
// lookup) route to tools, never to a prompt. A prompt mounts iff its
// feature is enabled AND its intent node survives the instance's
// ontology prune (mcp/gosdk scope.go).
func MCPIntentPrompts() []MCPIntentPrompt {
	var out []MCPIntentPrompt
	for _, in := range intentRegistry {
		if !in.Analytic {
			continue
		}
		out = append(out, MCPIntentPrompt{
			Prompt:  IntentPromptName(in.ID),
			Intent:  in.ID,
			Feature: FeatureName(FeatureKindMCPExtra, "prompt_"+in.ID),
		})
	}
	return out
}

// isIntentPromptFeature reports whether name is a generated intent
// prompt's mcp_extra feature.
func isIntentPromptFeature(name string) bool {
	bare, ok := strings.CutPrefix(name, string(FeatureKindMCPExtra)+":prompt_")
	if !ok {
		return false
	}
	for _, in := range intentRegistry {
		if in.Analytic && in.ID == bare {
			return true
		}
	}
	return false
}

var (
	featureIndexOnce sync.Once
	featureIndex     map[string]Feature
	coreIndex        map[string]bool
)

func buildFeatureIndex() {
	featureIndex = make(map[string]Feature, len(builtinFeatures))
	for _, f := range builtinFeatures {
		if _, dup := featureIndex[f.Name]; !dup {
			featureIndex[f.Name] = f
		}
	}
	coreIndex = make(map[string]bool, len(coreSurfaces))
	for _, c := range coreSurfaces {
		coreIndex[c] = true
	}
}

// Features returns every built-in feature row in table order. The slice
// is a fresh copy; duplicates (a table bug the gate refuses) are kept so
// the gate can see them.
func Features() []Feature {
	out := append([]Feature(nil), builtinFeatures...)
	for i := range out {
		out[i].DependsOn = cloneGroups(out[i].DependsOn)
	}
	return out
}

// FeatureDependencies returns a copy of the dependency groups (AND of
// any-of sets) of the built-in feature spelled name.
func FeatureDependencies(name string) ([][]string, bool) {
	f, ok := LookupFeature(name)
	return cloneGroups(f.DependsOn), ok
}

// FeatureNames returns every built-in feature name in table order.
func FeatureNames() []string {
	out := make([]string, len(builtinFeatures))
	for i, f := range builtinFeatures {
		out[i] = f.Name
	}
	return out
}

// LookupFeature returns the built-in row spelled exactly name.
func LookupFeature(name string) (Feature, bool) {
	featureIndexOnce.Do(buildFeatureIndex)
	f, ok := featureIndex[name]
	f.DependsOn = cloneGroups(f.DependsOn)
	return f, ok
}

// FeatureKindOf returns the kind of the built-in feature spelled name.
func FeatureKindOf(name string) (FeatureKind, bool) {
	f, ok := LookupFeature(name)
	return f.Kind, ok
}

// CoreSurfaces returns the always-present core surface names in a stable
// order. They are not features.
func CoreSurfaces() []string {
	return append([]string(nil), coreSurfaces...)
}

// IsCoreSurface reports whether name is an always-present core surface.
func IsCoreSurface(name string) bool {
	featureIndexOnce.Do(buildFeatureIndex)
	return coreIndex[name]
}

// MCPToolBindings returns the MCP tool → feature/core table in a stable
// order.
func MCPToolBindings() []MCPToolBinding {
	return append([]MCPToolBinding(nil), mcpToolBindings...)
}

// MCPToolBindingOf returns the binding for one MCP tool name.
func MCPToolBindingOf(tool string) (MCPToolBinding, bool) {
	for _, b := range mcpToolBindings {
		if b.Tool == tool {
			return b, true
		}
	}
	return MCPToolBinding{}, false
}

// MCPPromptFeatures returns the MCP prompt name → mcp_extra feature map
// as a fresh copy.
func MCPPromptFeatures() map[string]string {
	out := make(map[string]string, len(mcpPromptFeatures))
	for k, v := range mcpPromptFeatures {
		out[k] = v
	}
	return out
}

// ParseSince parses a feature Since: exactly `major.minor.patch`, each a
// non-negative decimal integer with no sign, prefix or suffix. A
// pre-release or build suffix is refused (ok == false) — a Since names a
// release line, never a build.
func ParseSince(s string) (major, minor, patch int, ok bool) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return 0, 0, 0, false
	}
	var out [3]int
	for i, p := range parts {
		if p == "" || strings.TrimLeft(p, "0123456789") != "" {
			return 0, 0, 0, false
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return 0, 0, 0, false
		}
		out[i] = n
	}
	return out[0], out[1], out[2], true
}

// SinceReached reports whether a feature introduced in since is
// available in the running build version. The running version is
// compared on its major.minor.patch core only, so a pre-release or
// git-describe build of a release line offers that line's features
// (1.0.0-alpha.2 offers Since 1.0.0). A running version with no usable
// core is treated as newest. An unparseable since (a table bug
// TestFeaturesHaveSince refuses) is never reached.
func SinceReached(since, running string) bool {
	sMaj, sMin, sPatch, ok := ParseSince(since)
	if !ok {
		return false
	}
	rMaj, rMin, rPatch, newest := runningVersionCore(running)
	if newest {
		return true
	}
	if rMaj != sMaj {
		return rMaj > sMaj
	}
	if rMin != sMin {
		return rMin > sMin
	}
	return rPatch >= sPatch
}

// runningVersionCore extracts the major.minor.patch core of a running
// build version: a leading "v" is dropped and everything from the first
// "-" or "+" (pre-release, build metadata, git-describe suffix) is cut.
// newest is true for a version with no comparable core: "devel" and
// "devel+<sha>", a bare commit SHA, anything unparseable, and a 0.0.0
// core (the Go pseudo-version of an untagged build), which no release
// carries.
func runningVersionCore(v string) (major, minor, patch int, newest bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	major, minor, patch, ok := ParseSince(v)
	if !ok || (major == 0 && minor == 0 && patch == 0) {
		return 0, 0, 0, true
	}
	return major, minor, patch, false
}

// ReachedFeatureNames returns every built-in feature name whose Since
// the running build version has reached, in table order: the enabled
// set of a profile-free instance with no extensions.
func ReachedFeatureNames(running string) []string {
	out := make([]string, 0, len(builtinFeatures))
	for _, f := range builtinFeatures {
		if SinceReached(f.Since, running) {
			out = append(out, f.Name)
		}
	}
	return out
}

// ProfileWrittenWith returns the `written_with` stamp a generated feature
// profile carries when produced by the running build version: the
// release core (`major.minor.patch`, leading "v" and any pre-release or
// build suffix cut), the same reduction SinceReached applies. A running
// version with no usable core (`devel`, a bare SHA, a 0.0.0
// pseudo-version) is stamped with the newest Since in the feature table
// — the newest release line the build knows — so the stamp is always a
// release a later `Since` can be compared against.
func ProfileWrittenWith(running string) string {
	if major, minor, patch, newest := runningVersionCore(running); !newest {
		return strconv.Itoa(major) + "." + strconv.Itoa(minor) + "." + strconv.Itoa(patch)
	}
	best, bMaj, bMin, bPatch := BuiltinFeatureSince, -1, -1, -1
	for _, f := range builtinFeatures {
		maj, minor, patch, ok := ParseSince(f.Since)
		if !ok {
			continue
		}
		if maj > bMaj || (maj == bMaj && (minor > bMin || (minor == bMin && patch > bPatch))) {
			best, bMaj, bMin, bPatch = f.Since, maj, minor, patch
		}
	}
	return best
}
