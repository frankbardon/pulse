// Package weighting is the one declaration of how built-in operators
// treat a resolved row weight, plus the per-row weight-validity rule.
// It is a leaf (stdlib + types only) so the no-execute layer
// (internal/descriptor: resolver, predict, manifest) and the engine
// (internal/processing, internal/service) read the SAME table and the
// SAME validity rule — predict cannot claim a weight the runtime does
// not apply, and no two execution modes can disagree on which rows a
// weight excludes. Contract: .claude/reference/weighting.md.
package weighting

import (
	"math"

	"github.com/frankbardon/pulse/internal/model"
	"github.com/frankbardon/pulse/internal/totalcall"
	"github.com/frankbardon/pulse/types"
)

// Class is an operator's weight classification.
type Class int

const (
	// ClassNone: the table does not govern the operator — a row-local
	// attribute, a non-quantile grouper, a filterer, a feature, an
	// overlay (classed by its Inferential flag in internal/descriptor),
	// an extension operator or an unknown name. A weight does not
	// change it; the resolver reports a resolved weight on it as
	// skipped.
	ClassNone Class = iota

	// ClassAware: the operator computes a weighted figure.
	ClassAware

	// ClassNotWeightable: the operator has no weighted meaning. A
	// default (Options) weight is skipped on it; an explicit weight
	// (slot or request) is PROCESSING_CONFIG.
	ClassNotWeightable

	// ClassRefuse: the operator has no weighted form; any weight in
	// force on its slot — the instance default included — is
	// PULSE_WEIGHT_UNSUPPORTED. The slot's `weight: null` opts out. An
	// operator with a RefusalReason is refused permanently and the
	// refusal states why; one without is an inferential operator whose
	// weighted computation has not landed yet.
	ClassRefuse

	// ClassFrequencyOnly: the operator computes a weighted figure under
	// kind frequency only (exact on the expanded rows) and Pulse has no
	// probability-weighted form for it (none is standard, or — the
	// Mann-Whitney / Kruskal-Wallis design-based rank tests of
	// survey::svyranktest — it needs design information Pulse does not
	// carry and is not the expansion test). A frequency weight is applied;
	// a probability weight in force on its slot — the instance default
	// included — is PULSE_WEIGHT_UNSUPPORTED naming the kind. The slot's
	// `weight: null` opts out.
	ClassFrequencyOnly
)

// aggregatorClasses classifies every built-in aggregator. TestClassify
// in this package holds it complete against types.AllAggregationTypes.
var aggregatorClasses = map[types.AggregationType]Class{
	types.AGG_COUNT:         ClassAware,
	types.AGG_SUM:           ClassAware,
	types.AGG_AVERAGE:       ClassAware,
	types.AGG_WEIGHTED_MEAN: ClassAware,
	types.AGG_VARIANCE:      ClassAware,
	types.AGG_STDDEV:        ClassAware,
	types.AGG_WELFORD:       ClassAware,
	types.AGG_SKEWNESS:      ClassAware,
	types.AGG_KURTOSIS:      ClassAware,
	types.AGG_MEDIAN:        ClassAware,
	types.AGG_PERCENTILE:    ClassAware,
	types.AGG_MODE:          ClassAware,
	types.AGG_MODE_COUNT:    ClassAware,

	types.AGG_FREQUENCY:           ClassAware,
	types.AGG_RATIO:               ClassAware,
	types.AGG_SET_FREQUENCY:       ClassAware,
	types.AGG_SET_CARDINALITY_SUM: ClassAware,
	types.AGG_SET_CARDINALITY_AVG: ClassAware,

	types.AGG_MIN:                 ClassNotWeightable,
	types.AGG_MAX:                 ClassNotWeightable,
	types.AGG_RANGE:               ClassNotWeightable,
	types.AGG_DISTINCT_COUNT:      ClassNotWeightable,
	types.AGG_DISTINCT_SUM:        ClassNotWeightable,
	types.AGG_NULL_COUNT:          ClassNotWeightable,
	types.AGG_SET_UNION:           ClassNotWeightable,
	types.AGG_SET_INTERSECTION:    ClassNotWeightable,
	types.AGG_SET_DISTINCT_VALUES: ClassNotWeightable,
	types.AGG_ZSCORE:              ClassNotWeightable,

	// U12 E5-S1: the normal-critical bound on N* (Σw / Kish n_eff).
	types.AGG_CI_LOWER: ClassAware,
	types.AGG_CI_UPPER: ClassAware,

	// fit-scoring E2-S1: model error as a ratio of two weighted sums,
	// Σw·loss / Σw (RMSE its square root).
	types.AGG_MAPE: ClassAware,
	types.AGG_RMSE: ClassAware,
	types.AGG_MAE:  ClassAware,
	// The weighted probability a positive outranks a negative; the
	// DeLong interval is withheld under a weight (se_note).
	types.AGG_AUC: ClassAware,

	// vector-metrics-aggregates E2-S2: per element Σw·x (AGG_VEC_SUM)
	// and Σw·x / Σw (AGG_VEC_MEAN); matrix-extensions-hardening E5-S1:
	// the per-element sample sd on N* (Σw under frequency, Kish n_eff
	// under probability — the one inference rule) (AGG_VEC_SD).
	types.AGG_VEC_MEAN: ClassAware,
	types.AGG_VEC_SUM:  ClassAware,
	types.AGG_VEC_SD:   ClassAware,

	// A constant has no weighted meaning and nothing to skip: a request
	// or default weight passes it by (skipped_not_weight_aware); the
	// resolver refuses a weight on its own slot (constantSlotWeight).
	types.AGG_CONSTANT: ClassNone,
}

// attributeClasses classes the attributes the table governs: the
// reference-distribution attributes place each row's value against a
// whole-cohort mean / spread / rank (refused until weighted, or
// permanently — RefusalReason); a min-max rescale has no weighted
// meaning; the regression attributes refit REG_OLS and share its kinds
// (a weighted refit: β is WLS, leverage the diagonal of
// W½X(XᵀWX)⁻¹XᵀW½, residuals raw y − ŷ). ATTR_ZSCORE / ATTR_TSCORE
// standardise against the weighted mean and the weighted POPULATION sd
// √(M2_w/Σw) — scale-free, so identical under both kinds (statsmodels
// DescrStatsW(ddof = 0)). Every other attribute is row-local
// (ClassNone) — ATTR_REG_PREDICT included: it scores a bound fit,
// whose own weight applied when the fit ran; a weight in force on the
// scoring slot changes no score and is reported skipped.
var attributeClasses = map[types.AttributeType]Class{
	types.ATTR_ZSCORE:     ClassAware,
	types.ATTR_TSCORE:     ClassAware,
	types.ATTR_PERCENTILE: ClassRefuse,
	types.ATTR_NORMALIZED: ClassNotWeightable,
	// ATTR_PREVIOUS_STATE reads a value off another record of the
	// subject — no estimate, so no weighted meaning.
	types.ATTR_PREVIOUS_STATE: ClassNotWeightable,

	types.ATTR_REG_FITTED:   ClassAware,
	types.ATTR_REG_RESIDUAL: ClassAware,
	types.ATTR_REG_LEVERAGE: ClassAware,
	// ATTR_REG_INFLUENCE (U65 E1-S2) reads each record as w identical
	// observations and emits one copy's Cook's distance / DFFITS (the
	// rep() expansion); a probability weight defines no observation to
	// delete (kindRefusalReasons). ATTR_REG_RESIDUAL's standardized /
	// studentized kinds take the same class per spec (AttributeClassOf).
	types.ATTR_REG_INFLUENCE: ClassFrequencyOnly,

	// The fitted vector attributes fold one weighted co-moment for the
	// fit and read N* and M2* = c·M2 on w* (TEST_HOTELLING_T2's rule);
	// the weight shapes the fit only, every row is scored.
	types.ATTR_MAHALANOBIS:  ClassAware,
	types.ATTR_PC_SCORE:     ClassAware,
	types.ATTR_FACTOR_SCORE: ClassAware,
	// ATTR_SEM_SCORE's inline SEM fit is MAT_SEM's: a frequency weight
	// is a replication count (S = M2_w/Σw, N = Σw); a probability
	// weight has no ML reading. The weight shapes the fit only.
	types.ATTR_SEM_SCORE: ClassFrequencyOnly,
	// ATTR_VEC_DISTANCE's fitted metrics (std_euclidean, mahalanobis)
	// read that same weighted fit; a centroid reference (either
	// comparison type, U30 E3-S1) is the per-element weighted mean
	// Σw·x / Σw (AGG_VEC_MEAN's). A row-local metric over any other
	// reference reads no weight (a weight in force changes no value).
	types.ATTR_VEC_DISTANCE:       ClassAware,
	types.ATTR_PROFILE_SIMILARITY: ClassAware,
}

// testClasses are the built-in tests whose weighted computation exists
// (every other TEST_* refuses). The moment tests read the shared
// weighted Welford bucket (Welford, inference.go) on w* under both
// kinds; TEST_PROP_Z reads Σw_success/Σw_g with N*_g and TEST_CHISQ
// the Σw table (scaled to n_eff under probability — a first-order Kish
// approximation, not Rao-Scott). The rank tests are frequency-only:
// weighted mid-ranks (a row of weight w ranks as w identical rows), the
// tie corrections on the expanded tie sizes and Kendall's pair weights
// w_i·w_j equal the unweighted test on the expanded rows. Pulse has no
// probability-weighted form: the design-based rank tests
// (survey::svyranktest, Lumley & Scott 2013, for Mann-Whitney /
// Kruskal-Wallis) need design information Pulse does not carry and are
// not the expansion test, and Spearman / Kendall have no standard one
// (U12 review WS-08). Fisher's exact test (the
// exact test on the Σw table), KS (weighted ECDFs, asymptotic p on the
// expanded sizes) and Brown-Forsythe (ANOVA on |x − the frequency
// weighted median|) are frequency-only for the same reason: each is the
// unweighted test on the expanded rows. A row test reads its slot's
// stamped weight.
var testClasses = map[types.TestType]Class{
	types.TEST_T:            ClassAware,
	types.TEST_WELCH:        ClassAware,
	types.TEST_PAIRED_T:     ClassAware,
	types.TEST_Z_TWO_SAMPLE: ClassAware,
	types.TEST_ANOVA_F:      ClassAware,
	types.TEST_ANOVA_WELCH:  ClassAware,
	types.TEST_PEARSON_R:    ClassAware,
	types.TEST_PROP_Z:       ClassAware,
	types.TEST_CHISQ:        ClassAware,
	// TEST_HOTELLING_T2 folds one weighted co-moment per level and
	// reads N* and M2* = c·M2 on w* (the frequency formula on w*).
	types.TEST_HOTELLING_T2: ClassAware,
	// TEST_MANOVA: the same per-level co-moments; E = Σ M2*_g, H from
	// the N*_g-weighted level means (TEST_ANOVA_F's per-level c_g).
	types.TEST_MANOVA: ClassAware,
	// TEST_BARTLETT_SPHERICITY: one weighted co-moment (the matrix
	// slot's block fold) at N* = Σw or Kish n_eff — MAT_PCA's Bartlett.
	types.TEST_BARTLETT_SPHERICITY: ClassAware,
	// TEST_BOX_M: per-level co-moments on w*, ν_g = N*_g − 1.
	types.TEST_BOX_M: ClassAware,

	types.TEST_MANN_WHITNEY_U: ClassFrequencyOnly,
	types.TEST_WILCOXON_SR:    ClassFrequencyOnly,
	types.TEST_KRUSKAL_WALLIS: ClassFrequencyOnly,
	types.TEST_SPEARMAN_R:     ClassFrequencyOnly,
	types.TEST_KENDALL_TAU:    ClassFrequencyOnly,
	types.TEST_FISHER_EXACT:   ClassFrequencyOnly,
	types.TEST_KS:             ClassFrequencyOnly,
	types.TEST_BROWN_FORSYTHE: ClassFrequencyOnly,
	// TEST_MARDIA: N = Σw, Σw-weighted x̄ and ML covariance, b1p / b2p
	// over w_i·w_j / w_i — the unweighted test on the expanded rows. Its
	// asymptotics are iid-sample results with no design-based form.
	types.TEST_MARDIA: ClassFrequencyOnly,
}

// regressionClasses are the built-in regressions whose weighted fit
// exists (every other REG_* refuses). REG_OLS — plain and penalised
// (ridge / lasso / elastic net) — fits on the Σw-weighted streaming
// moments: β is WLS (the penalty scaled by Σw, so β is kind-free and
// invariant to rescaling the weights) and every inferential figure is
// the frequency formula on w* (df = N* − p − 1). REG_GLM runs IRLS with
// prior weights w* (R glm(weights = w*): SEs and deviances on w*, the
// expansion under frequency). REG_BAYES_LINEAR is
// frequency-only: the conjugate posterior with X'WX, X'Wy, y'Wy and Σw
// equals the posterior on the expanded rows, while under probability
// weights it is a pseudo-posterior with no reference form. A regression
// carrying a bootstrap resample or a selection modifier is refused at
// the slot, whatever its class (the resolver's weightSlot.reason); a
// jackknife is weighted (JK1 — every replicate refits the remaining
// rows with their own weights). REG_ORDINAL takes REG_GLM's rule: prior
// weights w* in the likelihood (β kind-free; the information, deviances
// and SEs on w*, the expansion under frequency; no two_log_lik / aic
// under probability).
var regressionClasses = map[types.RegressionType]Class{
	types.REG_OLS:          ClassAware,
	types.REG_GLM:          ClassAware,
	types.REG_BAYES_LINEAR: ClassFrequencyOnly,
	// REG_MULTINOMIAL reads REG_GLM's prior-weight rule: the likelihood
	// on w* (the rep() expansion under frequency, multinom(weights = w*)
	// under probability, which reports no likelihood figure).
	types.REG_MULTINOMIAL: ClassAware,
	types.REG_ORDINAL:     ClassAware,
}

// matrixClasses are the built-in matrix operators' weight classes.
// MAT_CORRELATION folds the same weighted co-moments and reads r off
// them (scale-free, so the two kinds agree). MAT_COVARIANCE folds rows into a weighted linalg.CoMoment (weighted
// Welford–West): its matrix is M2_w / (Σw − ddof) under both kinds —
// statsmodels DescrStatsW(weights, ddof).cov — the frequency formula on
// the expansion and, under a probability weight, the same descriptive
// figure with no design-based variance. A row of weight 0 counts toward
// the matrix's n but adds no mass (CoMoment semantics, unlike the
// weighted aggregators, which skip it).
var matrixClasses = map[types.MatrixType]Class{
	types.MAT_CORRELATION: ClassAware,
	types.MAT_COVARIANCE:  ClassAware,
	// MAT_PARTIAL_CORRELATION reads the same weighted correlation and
	// inverts it (corpcor::cor2pcor on the weighted r): scale-free, so
	// the two kinds agree, as for MAT_CORRELATION.
	types.MAT_PARTIAL_CORRELATION: ClassAware,
	// MAT_RELIABILITY reads the weighted co-moments: alpha is a ratio
	// of the weighted covariance (scale-free), omega fits the weighted
	// correlation; item_sd takes the kind's denominator (frequency
	// Σw − 1, probability Σw − Σw²/Σw — per pair under pairwise
	// deletion, each entry over its own rows, where the probability
	// factor is no longer uniform and alpha reads it too).
	types.MAT_RELIABILITY: ClassAware,
	// MAT_PCA decomposes the weighted correlation (scale-free, kind
	// free) or the weighted covariance (the kind's denominator, as
	// MAT_RELIABILITY's item_sd); Bartlett's test reads N* = Σw
	// (frequency) or Kish n_eff (probability) — under pairwise deletion
	// the smallest pair's own Σw / Kish n_eff.
	types.MAT_PCA: ClassAware,
	// MAT_COLLINEARITY reads the weighted correlation (VIF, centered
	// Belsley) and the weighted uncentered moments W(Σ + μμᵀ) scaled
	// to unit diagonal (uncentered Belsley): scale-free ratios, so the
	// two kinds agree.
	types.MAT_COLLINEARITY: ClassAware,
	// MAT_FACTOR factors the weighted correlation (scale-free, so the
	// kinds agree); Bartlett's test and the empirical chi-square read
	// N* = Σw (frequency) or Kish n_eff (probability), as MAT_PCA.
	types.MAT_FACTOR: ClassAware,
	// MAT_DISTANCE compares weighted centroids (weighted means, kind
	// free); standardize divides by the w* spread and mahalanobis reads
	// the w*-pooled within-bucket covariance (N* = Σw frequency, Kish
	// n_eff probability), the one weighted-inference rule. A
	// GROUP_KMEANS between makes the spec frequency-only
	// (DistanceClassOf).
	types.MAT_DISTANCE: ClassAware,
	// MAT_SEM fits the weighted covariance M2_w/Σw with N = Σw: under a
	// frequency weight exactly semopy's fit on the expanded rows (the
	// likelihood, the information matrix and every fit index read N).
	// semopy has no probability-weighted (design-based) form, so a
	// probability weight is refused rather than given a figure it never
	// produces.
	types.MAT_SEM: ClassFrequencyOnly,
}

// DistanceClassOf is a MAT_DISTANCE spec's weight class given its
// params.between grouper type: GROUP_KMEANS reads the weight as w
// coincident points (frequency only, as the grouper itself), so the
// spec is ClassFrequencyOnly; any other between leaves MAT_DISTANCE's
// own class.
func DistanceClassOf(between types.GroupType) Class {
	if between == types.GROUP_KMEANS {
		return ClassFrequencyOnly
	}
	return ClassOf(string(types.MAT_DISTANCE))
}

// AttributeClassOf is an attribute spec's weight class: its type's
// (attributeClasses) unless it is an ATTR_FORMULA whose expression
// calls total(expr), which is ClassFrequencyOnly (survey-tables E1-S3,
// #398): the cohort total folds Σw·expr — the expanded-row total under
// a frequency weight — and a probability weight, whose scale is
// arbitrary, would make the total (and every share read off it) move
// with the weight scale, so it is refused rather than given that
// figure. A row-local formula stays ClassNone (the weight is skipped).
// A regression attribute naming params.fit (model.FitReferenced;
// custom-regressions D2, and ATTR_REG_LEVERAGE / ATTR_REG_INFLUENCE
// since U65 E1-S2) scores a bound fit whose own weight applied when the
// fit ran — ClassNone, skipped, the ATTR_REG_PREDICT rule (a
// design-reading slot refuses a weighted fit: model.CheckFitDesign); without params.fit it is the weighted OLS
// refit (ClassAware) — ClassFrequencyOnly when an ATTR_REG_RESIDUAL's
// params.kind is standardized / studentized (model.PerObservationRefit:
// one observation's figure, as ATTR_REG_INFLUENCE).
func AttributeClassOf(a *types.Attribute) Class {
	if a == nil {
		return ClassNone
	}
	if model.FitReferenced(a.Type, a) {
		return ClassNone
	}
	if a.Type == types.ATTR_FORMULA && totalcall.Contains(a.Expression) {
		return ClassFrequencyOnly
	}
	if a.Type == types.ATTR_REG_RESIDUAL && model.PerObservationRefit(a.Type, a) {
		// A standardized / studentized refit residual is one
		// observation's (ATTR_REG_INFLUENCE's rule, U65 E1-S2).
		return ClassFrequencyOnly
	}
	return ClassOf(string(a.Type))
}

// FormulaTotalKindReason is why a total-bearing ATTR_FORMULA refuses a
// probability weight (AttributeClassOf); it rides the
// PULSE_WEIGHT_UNSUPPORTED refusal's message (details.reason is
// ReasonFrequencyOnly).
const FormulaTotalKindReason = "total(expr) under a probability weight would scale with the arbitrary weight scale, so every share or ratio read off it would move with it"

// MatrixClassOf is a matrix spec's weight class: its type's
// (matrixClasses) unless rankMethod — a MAT_CORRELATION params.method
// of "spearman" or "kendall" — which is ClassFrequencyOnly: the rank
// matrix is TEST_SPEARMAN_R / TEST_KENDALL_TAU per pair, whose weighted
// form is the frequency expansion (weighted mid-ranks, pair masses
// w_i·w_j) with no probability-weighted reference form.
func MatrixClassOf(t types.MatrixType, rankMethod bool) Class {
	if rankMethod && t == types.MAT_CORRELATION {
		return ClassFrequencyOnly
	}
	return ClassOf(string(t))
}

// The details.reason tokens of PULSE_WEIGHT_UNSUPPORTED: a closed set
// (UnsupportedReasons), one per cause, so every arm of the one code
// carries a stable snake_case value a client can switch on. The human
// explanation stays in the refusal's message.
const (
	// ReasonNoWeightedForm: a built-in with no weighted form in this
	// build (the pending arm: "has no weighted form yet").
	ReasonNoWeightedForm = "no_weighted_form"
	// ReasonUnweightedInputs: the operator reads inputs that carry no
	// row weights — a post-test (the aggregated result rows),
	// TEST_TUKEY_HSD and TEST_TREND (likewise), the pairwise two-means
	// z (an unweighted Welford triple) and a FACET-host overlay
	// (unweighted counts).
	ReasonUnweightedInputs = "unweighted_inputs"
	// ReasonNoReferenceWeightedForm: no standard weighted form any
	// reference software reproduces (TEST_SHAPIRO_WILK, TEST_ANOVA_RM,
	// ATTR_PERCENTILE, OVERLAY_PAIRWISE_PROBIT_T).
	ReasonNoReferenceWeightedForm = "no_reference_weighted_form"
	// ReasonWeightedBootstrap: a bootstrap resample (a regression's
	// resample: bootstrap, MAT_SEM params.resample) is replicate-weight
	// territory with no standard weighted form.
	ReasonWeightedBootstrap = "weighted_bootstrap"
	// ReasonWeightedModelSelection: a regression selection modifier's
	// information criterion has no standard form under weights.
	ReasonWeightedModelSelection = "weighted_model_selection"
	// ReasonFrequencyOnly: a frequency-only operator (or a
	// frequency-only read of a host cell) under a probability weight;
	// details kind / supported_kinds name the kinds.
	ReasonFrequencyOnly = "frequency_only"
	// ReasonDecimalValueField: an aggregation over a decimal128 value
	// field (value_field): the decimal path has no weighted form.
	ReasonDecimalValueField = "decimal_value_field"
)

// UnsupportedReasons returns the closed set of PULSE_WEIGHT_UNSUPPORTED
// details.reason tokens, in declaration order. A fresh slice per call.
func UnsupportedReasons() []string {
	return []string{ReasonNoWeightedForm, ReasonUnweightedInputs, ReasonNoReferenceWeightedForm,
		ReasonWeightedBootstrap, ReasonWeightedModelSelection, ReasonFrequencyOnly, ReasonDecimalValueField}
}

// IsUnsupportedReason reports whether s is one of UnsupportedReasons.
func IsUnsupportedReason(s string) bool {
	for _, r := range UnsupportedReasons() {
		if r == s {
			return true
		}
	}
	return false
}

// Refusal is one PERMANENT weight refusal's cause: Token, the
// details.reason token (UnsupportedReasons), and Prose, the sentence
// the refusal's message states ("<slot>: <op> cannot be weighted:
// <prose>").
type Refusal struct {
	Token string
	Prose string
}

// refusalReasons are the PERMANENT refusals: operators with no standard
// weighted form any reference software reproduces. The token rides the
// PULSE_WEIGHT_UNSUPPORTED refusal's details.reason, the prose its
// message. Every key must be ClassRefuse (TestRefusalReasons_AreRefused).
var refusalReasons = map[string]Refusal{
	string(types.TEST_SHAPIRO_WILK): {ReasonNoReferenceWeightedForm, "a frequency-weighted W' would need the expected normal order statistics of all Σw expanded rows and Royston's p-value calibration on a tie-heavy sample, and no probability-weighted form exists"},
	string(types.TEST_TUKEY_HSD):    {ReasonUnweightedInputs, "it reads the aggregated per-group result rows, which carry no row weights, and weighted Tukey-Kramer has no reference form"},
	string(types.TEST_ANOVA_RM):     {ReasonNoReferenceWeightedForm, "a per-row weight has no defined meaning in the subject-by-condition table repeated-measures ANOVA reads"},
	string(types.TEST_TREND):        {ReasonUnweightedInputs, "it runs Mann-Kendall over the aggregated result rows, which carry no row weights"},
	string(types.ATTR_PERCENTILE):   {ReasonNoReferenceWeightedForm, "a weighted percentile rank shares tied rows inclusively, which cannot reproduce the unweighted attribute's distinct ranks at unit weights"},
}

// operatorClasses is the whole built-in table: the aggregators above
// plus the non-aggregator families (.claude/reference/weighting.md,
// Refusal rules) — every TEST_* and REG_* refuses unless listed above,
// as does ATTR_PERCENTILE (each flips to ClassAware or
// ClassFrequencyOnly only once its weighted computation exists, never
// before: that would run it unweighted silently); ATTR_NORMALIZED and
// every WIN_* are not weightable.
var operatorClasses = func() map[string]Class {
	m := make(map[string]Class, len(aggregatorClasses))
	for op, c := range aggregatorClasses {
		m[string(op)] = c
	}
	for _, t := range types.AllTestTypes() {
		m[string(t)] = ClassRefuse
	}
	for t, c := range testClasses {
		m[string(t)] = c
	}
	for _, r := range types.AllRegressionTypes() {
		m[string(r)] = ClassRefuse
	}
	for r, c := range regressionClasses {
		m[string(r)] = c
	}
	for a, c := range attributeClasses {
		m[string(a)] = c
	}
	for _, t := range types.AllMatrixTypes() {
		m[string(t)] = ClassRefuse
	}
	for t, c := range matrixClasses {
		m[string(t)] = c
	}
	// GROUP_QUANTILE cuts its buckets at the weighted order statistics
	// (Hmisc wtd.quantile; probability weights rescaled to the row
	// count, normwt = TRUE) under both kinds (U12 E5-S2).
	m[string(types.GROUP_QUANTILE)] = ClassAware
	// GROUP_KMEANS clusters the frequency-expanded rows (a row of
	// weight w is w coincident points: weighted centroids, mass-weighted
	// k-means++ draws and within-SS); a probability weight is refused
	// permanently (kindRefusalReasons).
	m[string(types.GROUP_KMEANS)] = ClassFrequencyOnly
	for _, w := range types.AllWindowTypes() {
		m[string(w)] = ClassNotWeightable
	}
	return m
}()

// ClassOf returns the weight class of the named built-in operator;
// ClassNone for any name the table does not govern.
func ClassOf(op string) Class {
	return operatorClasses[op]
}

// IsAware reports whether the named built-in operator computes a
// weighted figure under at least one weight kind (ClassAware or
// ClassFrequencyOnly); KindsOf says which.
func IsAware(op string) bool { return len(KindsOf(op)) > 0 }

// KindsOf returns the weight kinds under which the named built-in
// operator computes a weighted figure, in manifest order: frequency
// then probability for ClassAware, frequency alone for
// ClassFrequencyOnly, nil for every other class. A fresh slice per
// call.
func KindsOf(op string) []types.WeightKind {
	return KindsOfClass(ClassOf(op))
}

// KindsOfClass is KindsOf over a class already looked up (the overlay
// classes live in internal/descriptor).
func KindsOfClass(c Class) []types.WeightKind {
	switch c {
	case ClassAware:
		return []types.WeightKind{types.WeightKindFrequency, types.WeightKindProbability}
	case ClassFrequencyOnly:
		return []types.WeightKind{types.WeightKindFrequency}
	}
	return nil
}

// kindRefusalReasons are the PERMANENT probability-weight refusals of
// frequency-only operators that state why (the reason rides the
// PULSE_WEIGHT_UNSUPPORTED refusal's message; its details.reason is
// ReasonFrequencyOnly, like every kind refusal's). Every
// key must be ClassFrequencyOnly (TestKindRefusalReasons_AreFrequencyOnly).
var kindRefusalReasons = map[string]string{
	string(types.GROUP_KMEANS):       "k-means has no probability-weighted form: a sampling weight does not make a row several coincident points, and no reference implementation defines design-weighted clusters",
	string(types.ATTR_REG_INFLUENCE): ObservationKindReason,
}

// ObservationKindReason is why a per-observation regression figure
// (ATTR_REG_INFLUENCE, ATTR_REG_RESIDUAL kind standardized /
// studentized) refuses a probability weight: it rides the
// PULSE_WEIGHT_UNSUPPORTED refusal's message (details.reason is
// ReasonFrequencyOnly).
const ObservationKindReason = "an influence measure or studentized residual is one observation's figure (a frequency weight is w identical observations), and a sampling weight defines no observation to delete"

// KindRefusalReason returns why the named frequency-only built-in
// refuses a probability weight permanently, "" when it states none.
func KindRefusalReason(op string) string { return kindRefusalReasons[op] }

// RefusalReason returns why the named built-in operator is refused
// permanently under a weight (the prose its message states), "" when it
// is not (a pending ClassRefuse operator, or any other class).
func RefusalReason(op string) string { return refusalReasons[op].Prose }

// RefusalToken returns the details.reason token of the named built-in
// operator's PERMANENT weight refusal, "" when it is not refused
// permanently.
func RefusalToken(op string) string { return refusalReasons[op].Token }

// OverrideClassForTest sets op's class until the returned restore is
// called. Test seam only — a stand-in for an operator whose class a
// later change flips — and not safe alongside parallel tests.
func OverrideClassForTest(op string, c Class) (restore func()) {
	prev, had := operatorClasses[op]
	operatorClasses[op] = c
	return func() {
		if had {
			operatorClasses[op] = prev
		} else {
			delete(operatorClasses, op)
		}
	}
}

// Reason classifies one row's weight value.
type Reason int

const (
	// Valid: a finite, non-negative weight (and an integer one under
	// kind frequency). Zero is valid and contributes nothing.
	Valid Reason = iota
	// Null: the weight column is null on the row.
	Null
	// Negative: a negative weight.
	Negative
	// NaNInf: NaN or ±Inf.
	NaNInf
	// NonIntegerFrequency: a fractional weight under kind frequency.
	NonIntegerFrequency
)

// InvalidReasons lists the invalid reasons in their reporting order;
// Key spells each as its `by_reason` key.
var InvalidReasons = []Reason{Null, Negative, NaNInf, NonIntegerFrequency}

// Key is the reason's `by_reason` key in the PULSE_WEIGHT_INVALID_ROWS
// warning details.
func (r Reason) Key() string {
	switch r {
	case Null:
		return "null"
	case Negative:
		return "negative"
	case NaNInf:
		return "nan_inf"
	case NonIntegerFrequency:
		return "non_integer_frequency"
	}
	return "valid"
}

// Classify judges one weight value: present=false is a null weight.
// Invalid weights are excluded and counted by the caller, never
// coerced.
func Classify(w float64, present bool, kind types.WeightKind) Reason {
	switch {
	case !present:
		return Null
	case math.IsNaN(w) || math.IsInf(w, 0):
		return NaNInf
	case w < 0:
		return Negative
	case kind == types.WeightKindFrequency && w != math.Trunc(w):
		return NonIntegerFrequency
	}
	return Valid
}
