package processing

import (
	"encoding/json"
	"strings"

	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/internal/daterange"
	"github.com/frankbardon/pulse/internal/didyoumean"
	"github.com/frankbardon/pulse/internal/exprenv"
	"github.com/frankbardon/pulse/internal/extscalar"
	"github.com/frankbardon/pulse/internal/model"
	"github.com/frankbardon/pulse/internal/numrange"
	"github.com/frankbardon/pulse/internal/paramread"
	"github.com/frankbardon/pulse/internal/postfit"
	"github.com/frankbardon/pulse/internal/prevstate"
	"github.com/frankbardon/pulse/internal/processing/feature"
	"github.com/frankbardon/pulse/internal/processing/regression"
	"github.com/frankbardon/pulse/internal/processing/window"
	"github.com/frankbardon/pulse/internal/tablecall"
	"github.com/frankbardon/pulse/internal/vectors"
	"github.com/frankbardon/pulse/types"
)

// FieldInputsFunc reports the additional source-field names an
// extension operator reads beyond the spec's explicit Field/Field2/
// PartitionBy/etc. references. raw carries the operator's Params
// block (may be nil for filterers). Return value is consumed by the
// buffered-projection extractor; nil/empty means "no extra fields."
type FieldInputsFunc func(raw json.RawMessage) []string

// ExtensionRegistry holds per-Service overlays for every operator
// category that supports the public extension API. A nil receiver is
// the no-extension case — all Lookup methods fall through to the
// built-in package-level registries.
//
// The overlay maps are read-only after pulse.New populates them; the
// runtime never mutates them. Two Service instances with different
// Extensions inputs hold distinct ExtensionRegistry values, so a
// process can host more than one Pulse with disjoint extension sets.
type ExtensionRegistry struct {
	Aggregators map[types.AggregationType]AggregatorFactory
	Attributes  map[types.AttributeType]AttributeFactory
	Filterers   map[types.FiltererType]FiltererFactory
	Groupers    map[types.GroupType]GrouperFactory
	Windows     map[types.WindowType]window.WindowFactory
	Features    map[types.FeatureType]feature.Factory
	RowTests    map[types.TestType]RowTestFactory
	PostTests   map[types.TestType]PostTestFactory
	// MatrixOps are the extension MAT_* operators
	// (pulse.MatrixOpRegistration, matrix_extension.go), read through
	// LookupMatrixOp: a finalizer the built-in matrix slot runs in
	// place of a matrixFinalizers entry.
	MatrixOps map[types.MatrixType]MatrixOp
	// Regressions are the extension REG_* models
	// (pulse.RegressionRegistration), adapted onto the engine's
	// regression.Factory and read through LookupRegression ahead of the
	// built-in registry. Their declared form rides Streamable under
	// "regression|<name>" (RegressionSpecStreamable) and their
	// WeightAware declaration WeightAware.
	Regressions map[types.RegressionType]regression.Factory

	// RegressionScorers are the extension REG_* models' row scorers
	// (pulse.RegressionRegistration.Scorer), keyed like Regressions; a
	// registration without one has no entry, so its fits run but do not
	// score (RegressionScorer).
	RegressionScorers map[types.RegressionType]model.ScorerFactory

	// Overlays are the extension OVERLAY_<NS>_<NAME> kinds
	// (pulse.OverlayRegistration, overlay_extension.go): each one's
	// declared contract and its per-host handlers, read through
	// extensionOverlay on the overlay route (a hidden kind is never
	// found).
	Overlays map[types.OverlayKind]*ExtensionOverlay

	// PostFits are the extension POSTFIT_<NS>_<NAME> operators
	// (pulse.PostFitRegistration): each one's declaration and function,
	// run by the Compose post-fit phase (internal/service,
	// runComposePostFit). The engine itself never reads them.
	PostFits map[types.PostFitType]*postfit.Operator

	// Streamable is the per-(category, name) override consulted by
	// IsStreamable. Built-in entries are not stored here; the
	// fallback path consults the per-type Streamable() method.
	//
	// For an extension operator this is the DECLARED registration flag
	// and it is authoritative: Processor.canStream routes aggregators,
	// groupers, attributes and tier-1 row tests on it, never on the
	// built-in per-type tables (which know no extension name) nor on
	// whichever optional interface the constructed value carries.
	// Probe-validation at pulse.New guarantees a true entry's factory
	// returns the matching streaming interface.
	Streamable map[string]bool

	// Mergeable is the per-(category, name) merge declaration consulted
	// by IsMergeable, keyed like Streamable. Built-in entries are not
	// stored here; the fallback consults the per-type Mergeable()
	// method. For an extension aggregator or grouper this is the
	// DECLARED pulse.AggregatorRegistration.Mergeable /
	// pulse.GrouperRegistration.Mergeable flag, probe-validated at
	// pulse.New (PULSE_EXTENSION_MERGEABLE_MISMATCH) so a true entry's
	// adapted value implements MergeableAggregator / MergeableGrouper. Absent
	// reads as the built-in answer, which is false for any name the
	// built-in tables do not know.
	Mergeable map[string]bool

	// MarginReducibility is the per-aggregator crosstab margin class
	// declared by pulse.AggregatorRegistration.MarginReducibility — the
	// extension half of types.AggregationType.MarginReducibility().
	// Consulted through AggregatorMarginReducibility by the fused
	// crosstab gate. A registered aggregator always has an entry (empty
	// included, which reads as types.MarginRecompute), so a missing key
	// means "not an extension" and falls back to the built-in table.
	// Probe-validated at pulse.New
	// (PULSE_EXTENSION_MARGIN_REDUCIBILITY_MISMATCH): a fusable class is
	// only ever recorded alongside a true Mergeable entry.
	MarginReducibility map[types.AggregationType]types.MarginReducibility

	// WeightAware is the per-(category, name) row-weight declaration
	// (pulse.AggregatorRegistration / AttributeRegistration /
	// TestRegistration .WeightAware), keyed like Streamable and
	// consulted through IsExtensionWeightAware by StampWeightsWith: a
	// true entry's slot is stamped with its resolved weight, so the
	// adapted operator reads it through extend.Record.Weight(). Built-in
	// operators are not stored here (internal/weighting classes them).
	WeightAware map[string]bool

	// TwoPassAttributes records which extension attributes declared the
	// two-pass streaming tier (pulse.AttributeModeTwoPass) — the
	// extension half of the built-in two-pass set (ZSCORE, TSCORE,
	// NORMALIZED, REG_*). A two-pass attribute takes the PrePass +
	// Finalize streaming drive and, like its built-in siblings, does not
	// compose with grouped or feature streaming. Absent reads false.
	TwoPassAttributes map[types.AttributeType]bool

	// ComponentAttributes records which extension attributes emit a
	// Response.Components.Attributes entry (a registration with a
	// ComponentsFunc or declared ComponentSchema keys). Such an
	// attribute is admitted to the parallel reducers and ProcessChain
	// (registryMergeFacts.Attribute) only when its registration also
	// declares Mergeable (Mergeable["attribute|<name>"]): its
	// per-worker tallies then fold through extend.MergeableAttribute.
	// Otherwise the request runs serial. Absent reads false.
	ComponentAttributes map[types.AttributeType]bool

	// VectorAggregators records the extension aggregators declared
	// VectorInput (pulse.AggregatorRegistration.VectorInput, with
	// ArrayValued): their slots read vector / fields by the built-in
	// vector rules (vectors.ResolveAggregations), and an ArrayValued one
	// is refused wherever one number is needed and honours expand —
	// and those declared NonScalar (pulse.AggregatorRegistration.
	// NonScalar), refused as an overlay's scored aggregation, or
	// EmitsInputValue (pulse.AggregatorRegistration.EmitsInputValue),
	// refused as one over a categorical / packed_bool input.
	// Read through AggregationKinds. Absent reads as a field-reading,
	// scalar operator.
	VectorAggregators map[types.AggregationType]vectors.ExtensionAggregation

	// FansOut is the per-grouper fan-out declaration recorded from
	// pulse.GrouperRegistration.FansOut — true when one record can
	// land in MORE THAN ONE bucket, so the bucket counts SUM to more
	// than the record total. Grouper-only: no other category fans out.
	//
	// Built-in entries are NOT stored here; types.GroupType.FansOut()
	// answers those, and types.CheckPairwiseSlabPartitionWith owns the
	// built-in-first resolution order shared with the predict arm.
	// A registered grouper always has an entry (false included), so a
	// missing key means "registered nowhere", not "declared false".
	//
	// Probe-validated against processing.MultiKeyStreamingGrouper at
	// pulse.New (PULSE_EXTENSION_FANOUT_MISMATCH), so the runtime may
	// trust the declaration without reconstructing the grouper — which
	// matters because the overlay hook has no schema in reach.
	FansOut map[types.GroupType]bool

	// ExprFunctions are merged into the runtime expression environment
	// used by ATTR_FORMULA and FILTER_EXPRESSION. Each entry is
	// callable from a request expression under its declared Name. The
	// shape mirrors pulse.ExprFunction (pulse package can't be
	// imported here without a cycle) — the public pulse.ExprFunction
	// is the canonical embedder-facing surface.
	ExprFunctions []ExprFunction

	// LookupTables are exposed to the runtime expression environment
	// via the built-in lookup() function. Mirrors pulse.LookupTable.
	LookupTables map[string]LookupTable

	// ReferenceVectors are the registered reference-vector tables
	// (pulse.Options.Extensions.ReferenceVectors, copied read-only by
	// vectors.NewReferenceTables) the ref() expression built-in reads.
	ReferenceVectors vectors.ReferenceTables

	// LabelTables are the string-valued ID→label maps consumed by the
	// output-time label resolver. Mirrors pulse.LabelTable. Indexed
	// by the user-facing table name.
	LabelTables map[string]LabelTable

	// RangeTables are the named labeled-date-range sets a
	// GROUP_DATE_RANGES grouper or FILTER_DATE_RANGES filter may
	// reference by name. Mirrors pulse.RangeTable. Indexed by the
	// user-facing table name. Each entry's ranges are validated at
	// pulse.New time via compileDateRanges; operator→table resolution
	// consumes this map.
	RangeTables map[string]RangeTable

	// FieldInputs is the per-(category, name) field-introspection
	// callback consulted by the buffered-projection extractor
	// (NeededFields). When the registry contains an entry for an
	// extension operator the projection extractor calls the callback
	// with the operator's raw Params; otherwise the extractor widens
	// the projection to "every field" so the runtime stays correct
	// for embedders that haven't opted in.
	FieldInputs map[string]FieldInputsFunc

	// AttributeDictionaries is each attribute registration's
	// InheritsDictionary declaration (the source param, "" for the
	// slot's Field), keyed by operator name — the map predict's
	// ExtensionsSnapshot.AttributeDictionaries carries, built by the
	// same root function. Processor.prepare's dictionary-inheritance
	// view (prevstate.KeySchemaWith) and the reducers' grouper key
	// schema read it. Nil when none declares one.
	AttributeDictionaries prevstate.Inherits

	// ScalarParams are the expression-capable params keys
	// (pulse.ParamMeta.Expression) per extension operator, keyed
	// StreamabilityKey(paramread category, name) — "test" for either
	// test tier — each sorted. ResolveExtensionScalars rewrites every
	// such key written as an expression string to its number before the
	// factory decodes its params; FieldInputsFor hands the field
	// callback a stand-in number in its place. Absent: none.
	ScalarParams map[string][]string

	// hidden is the instance feature-set predicate installed by
	// WithHidden: true for an operator name that resolves on this
	// build but is not offered by the instance's feature profile. Every
	// Lookup* and every streamability / mergeability fact consults it
	// FIRST, so a hidden name takes exactly the path a never-registered
	// name takes — its site's own unknown-name error, no re-wording and
	// no pre-check. Nil hides nothing.
	hidden func(name string) bool

	// params are the running request's normalized parameters
	// (exprenv.NormalizeParams over types.Request.Params), installed by
	// WithParams on a per-request copy: every expression compile the
	// registry contributes options to (exprBound) folds them as
	// constants. Nil declares none.
	params exprenv.Params
}

// WithParams returns a registry that resolves exactly like r and whose
// expression options fold params (exprenv.Bound.Params) — the
// per-request view a run with a `params` object compiles its
// expressions through. r is not mutated: the result is a shallow copy
// sharing r's read-only maps, so concurrent requests with different
// params never see each other's values. Empty params returns r
// unchanged (byte-identical for a request without params).
func (r *ExtensionRegistry) WithParams(params exprenv.Params) *ExtensionRegistry {
	if len(params) == 0 {
		return r
	}
	var out ExtensionRegistry
	if r != nil {
		out = *r
	}
	out.params = params
	return &out
}

// Params returns the parameters WithParams installed (nil: none).
// Nil-receiver-safe.
func (r *ExtensionRegistry) Params() exprenv.Params {
	if r == nil {
		return nil
	}
	return r.params
}

// WithHidden returns a registry that resolves exactly like r except that
// every operator name hidden reports true for answers as never
// registered. r is not mutated: the result is a shallow copy sharing r's
// read-only maps. A nil r yields a registry carrying only the predicate
// (no extension operators), which every method treats like a nil
// registry for any name the predicate does not hide. A nil hidden
// returns r unchanged, so an instance without a feature profile keeps
// the exact registry it had.
func (r *ExtensionRegistry) WithHidden(hidden func(name string) bool) *ExtensionRegistry {
	if hidden == nil {
		return r
	}
	var out ExtensionRegistry
	if r != nil {
		out = *r
	}
	out.hidden = hidden
	return &out
}

// isHidden reports whether name is hidden by the instance feature set.
// Nil-receiver-safe: a nil registry hides nothing.
func (r *ExtensionRegistry) isHidden(name string) bool {
	return r != nil && r.hidden != nil && r.hidden(name)
}

// AggregationKinds is the runtime's view of the aggregation types for
// the vector rules: a hidden name routes to "" (unknown), and a
// registered extension aggregator reports its declared VectorInput /
// ArrayValued. Predict builds the same view from the extensions
// snapshot. Nil-receiver-safe (the built-in view).
func (r *ExtensionRegistry) AggregationKinds() vectors.AggregationKinds {
	if r == nil {
		return vectors.AggregationKinds{}
	}
	return vectors.AggregationKinds{
		Route: func(t types.AggregationType) types.AggregationType {
			if r.isHidden(string(t)) {
				return ""
			}
			return t
		},
		Extension: func(name string) vectors.ExtensionAggregation {
			t := types.AggregationType(name)
			if !r.isExtensionAggregator(t) {
				return vectors.ExtensionAggregation{}
			}
			e := r.VectorAggregators[t]
			e.Registered = true
			return e
		},
	}
}

// ExprFunction is the runtime-side mirror of pulse.ExprFunction. The
// processor injects every entry into the expr-lang environment when
// compiling ATTR_FORMULA / FILTER_EXPRESSION expressions.
type ExprFunction struct {
	Name string
	Fn   any
	// Derivative is pulse.ExprFunction.Derivative (nil: no derivative
	// rule; an optimize block calling the function falls back to finite
	// differences).
	Derivative func(args ...any) ([]float64, error)
}

// LookupTable is the runtime-side mirror of pulse.LookupTable. The
// expr environment's lookup() built-in consults this map; exactly one
// of Rows or Lookup is populated per table.
type LookupTable struct {
	Rows   map[string]float64
	Lookup func(keys ...string) (float64, bool, error)
	// Axes are the table's declared key axes' values in argument order
	// (an inline axis its values, a range-table axis that table's
	// labels); nil when it declares none. Read only by the static
	// literal-call check (tablecall, TablesCatalog).
	Axes [][]string
}

// LabelTable is the runtime-side mirror of pulse.LabelTable. The
// label resolver consults this map when a request supplies a
// LabelBinding referencing the table by name; exactly one of Rows or
// Lookup is populated per table.
type LabelTable struct {
	Rows   map[string]string
	Lookup func(key string) (string, bool, error)
	// Order is the table's entry order (pulse.LabelTable.Order); nil
	// when the table states none.
	Order []string
}

// RangeTable is the runtime-side mirror of pulse.RangeTable. It holds
// the ordered labeled date-range specs registered under a table name.
// The specs are validated at pulse.New time; a consumer resolving a
// table by name compiles them into a *dateRangeSet via compileDateRanges
// (validation is idempotent — the compile cannot fail post-registration).
type RangeTable struct {
	Ranges []DateRangeSpec
	// NumericRanges is a numeric table's ranges (pulse.RangeTable.
	// NumericRanges); exactly one of Ranges / NumericRanges is set.
	NumericRanges []numrange.Spec
}

// Kind is the table's kind, typed by its bounds: daterange.KindNumeric
// when it carries numeric ranges, else daterange.KindDate.
func (t RangeTable) Kind() string {
	if len(t.NumericRanges) > 0 {
		return daterange.KindNumeric
	}
	return daterange.KindDate
}

// Named tables are not features; each rides its capability. These are
// the internal/descriptor feature names (pinned by
// TestNamedTableFeatureNames), spelled here because the engine does not
// import the descriptor layer.
const (
	featureLabels      = "capability:labels"
	featureRangeTables = "capability:range_tables"
)

// referenceTables returns the registry's reference-vector tables;
// nil-safe.
func (r *ExtensionRegistry) referenceTables() vectors.ReferenceTables {
	if r == nil {
		return nil
	}
	return r.ReferenceVectors
}

// TablesCatalog is the registry's named tables as the static
// lookup() / range_label() literal-call check reads them
// (internal/tablecall): the overlay FORMULA gate's view, the same
// answers internal/descriptor reads off the instance snapshot.
// Nil-receiver-safe.
func (r *ExtensionRegistry) TablesCatalog() tablecall.Catalog { return registryTables{r} }

type registryTables struct{ r *ExtensionRegistry }

func (t registryTables) HasLookup() bool { return t.r != nil && len(t.r.LookupTables) > 0 }

func (t registryTables) LookupAxes(name string) ([][]string, bool) {
	if t.r == nil {
		return nil, false
	}
	lt, ok := t.r.LookupTables[name]
	return lt.Axes, ok
}

func (t registryTables) RangeKind(name string) (string, bool) {
	rt, ok := t.r.LookupRangeTable(name)
	if !ok {
		return "", false
	}
	return rt.Kind(), true
}

// LookupRangeTable returns the RangeTable registered under name, and the
// standard "found" signal. Nil-safe: a nil registry or absent name
// returns ok=false. A range table rides capability:range_tables: with
// it hidden every table misses, exactly as on an instance that
// registered none.
func (r *ExtensionRegistry) LookupRangeTable(name string) (RangeTable, bool) {
	if r == nil || r.isHidden(featureRangeTables) {
		return RangeTable{}, false
	}
	t, ok := r.RangeTables[name]
	return t, ok
}

// ExtensionAware is the optional interface that AttributeComputer /
// FiltererBuilder instances implement when they want the Processor
// to inject the live ExtensionRegistry after construction. The
// formula attribute and expression filterer use this hook to expose
// embedder-registered ExprFunctions and LookupTables to the expr
// environment.
type ExtensionAware interface {
	SetExtensions(r *ExtensionRegistry)
}

// ApplyGrouperExtensions injects the live registry into a freshly
// constructed grouper when it implements ExtensionAware. Unlike filterers
// (which have a factory→SetExtensions→Build lifecycle), grouper factories
// return a ready Grouper with no post-construction Build step, so this hook
// is threaded through every grouper construction site. It is the mechanism
// GROUP_DATE_RANGES uses to resolve a named `table:` source (the grouper
// factory signature cannot reach the ExtensionRegistry). No-op for every
// grouper that does not implement ExtensionAware, so existing groupers are
// unaffected. Nil-registry-safe; returns g for call-site convenience.
func ApplyGrouperExtensions(g Grouper, exts *ExtensionRegistry) Grouper {
	if aware, ok := g.(ExtensionAware); ok {
		aware.SetExtensions(exts)
	}
	return g
}

// BuildFilters compiles a slice of types.Filterer into runtime
// FilterFuncs against the given schema. Mirrors the per-Processor
// helper so non-Processor consumers (FacetSchema, Sample variants) can
// reuse the same factory + extension semantics. Returns nil when
// filterers is empty.
func BuildFilters(filterers []*types.Filterer, schema *encoding.Schema, exts *ExtensionRegistry) ([]FilterFunc, error) {
	return BuildFiltersWithModels(filterers, schema, exts, nil)
}

// BuildFiltersWithModels is BuildFilters for a request whose
// expressions read bound models through coef() — a Compose slot's fits
// (model.SetFrom on the slot's ctx). Nil binds nothing.
func BuildFiltersWithModels(filterers []*types.Filterer, schema *encoding.Schema, exts *ExtensionRegistry, models *model.Set) ([]FilterFunc, error) {
	return BuildFiltersWithVectors(filterers, schema, exts, models, nil)
}

// BuildFiltersWithVectors is BuildFiltersWithModels for a request that
// defines named vectors: a FILTER_EXPRESSION reads each one it names as
// a []float64 identifier. vecs is ExprVectors(req, schema); nil binds
// nothing.
func BuildFiltersWithVectors(filterers []*types.Filterer, schema *encoding.Schema, exts *ExtensionRegistry, models *model.Set, vecs []vectors.Resolved) ([]FilterFunc, error) {
	if len(filterers) == 0 {
		return nil, nil
	}
	out := make([]FilterFunc, 0, len(filterers))
	for _, f := range filterers {
		factory, ok := exts.LookupFilterer(f.Type)
		if !ok {
			return nil, exts.unknownTypeRefusal(didyoumean.FamilyFilter, "unknown filter type: ", string(f.Type))
		}
		builder := factory()
		if aware, ok := builder.(ExtensionAware); ok {
			aware.SetExtensions(exts)
		}
		if mb, ok := builder.(modelBinder); ok {
			if err := mb.bindModels(models); err != nil {
				return nil, err
			}
		}
		if vb, ok := builder.(vectorBinder); ok {
			vb.bindVectors(vecs)
		}
		fn, err := builder.Build(f, schema)
		if err != nil {
			return nil, err
		}
		out = append(out, wrapFilterPrecompute(fn, f, schema, exts))
	}
	return out, nil
}

// StreamabilityKey is the canonical map key for ExtensionRegistry.Streamable.
// Format: "<category>|<name>". The category strings are the lowercase
// singular forms used in error details and the manifest: aggregator,
// attribute, filterer, grouper, window, feature, test.
func StreamabilityKey(category, name string) string {
	return category + "|" + name
}

// LookupAggregator returns the factory for an aggregator type. The
// overlay map wins over the built-in registry. The boolean second
// return is the standard "found" signal.
func (r *ExtensionRegistry) LookupAggregator(t types.AggregationType) (AggregatorFactory, bool) {
	if r.isHidden(string(t)) {
		return nil, false
	}
	if r != nil {
		if f, ok := r.Aggregators[t]; ok {
			return f, true
		}
	}
	f, ok := aggregatorRegistry[t]
	return f, ok
}

// LookupAttribute returns the factory for an attribute type. Overlay
// wins.
func (r *ExtensionRegistry) LookupAttribute(t types.AttributeType) (AttributeFactory, bool) {
	if r.isHidden(string(t)) {
		return nil, false
	}
	if r != nil {
		if f, ok := r.Attributes[t]; ok {
			return f, true
		}
	}
	f, ok := attributeRegistry[t]
	return f, ok
}

// LookupFilterer returns the factory for a filterer type. Overlay wins.
func (r *ExtensionRegistry) LookupFilterer(t types.FiltererType) (FiltererFactory, bool) {
	if r.isHidden(string(t)) {
		return nil, false
	}
	if r != nil {
		if f, ok := r.Filterers[t]; ok {
			return f, true
		}
	}
	f, ok := filtererRegistry[t]
	return f, ok
}

// LookupGrouper returns the factory for a grouper type. Overlay wins.
func (r *ExtensionRegistry) LookupGrouper(t types.GroupType) (GrouperFactory, bool) {
	if r.isHidden(string(t)) {
		return nil, false
	}
	if r != nil {
		if f, ok := r.Groupers[t]; ok {
			return f, true
		}
	}
	f, ok := grouperRegistry[t]
	return f, ok
}

// LookupWindow returns the factory for a window type. Overlay wins.
// Falls through to window.Lookup for built-ins.
func (r *ExtensionRegistry) LookupWindow(t types.WindowType) (window.WindowFactory, bool) {
	if r.isHidden(string(t)) {
		return nil, false
	}
	if r != nil {
		if f, ok := r.Windows[t]; ok {
			return f, true
		}
	}
	return window.Lookup(t)
}

// LookupRegression returns the factory for a regression type: an
// extension REG_* model's adapted factory, else the built-in registry.
// A type the instance feature set hides misses exactly like one nothing
// registered, so regression.BuildWith raises predict's
// PULSE_REGRESSION_INVALID unknown-type refusal.
func (r *ExtensionRegistry) LookupRegression(t types.RegressionType) (regression.Factory, bool) {
	if r.isHidden(string(t)) {
		return nil, false
	}
	if r != nil {
		if f, ok := r.Regressions[t]; ok {
			return f, true
		}
	}
	return regression.Lookup(t)
}

// RegressionScorer is the instance's model.ScorerSource: a registered,
// visible extension regression's scorer factory, else the built-ins'
// (regression.BuiltinScorer). An extension type whose registration
// supplies no Scorer resolves none, and so does a hidden one (pulse.New
// never registers it). A built-in scores whatever the profile — a
// bound fit of its type exists only from a load. Nil-receiver-safe.
func (r *ExtensionRegistry) RegressionScorer(t types.RegressionType) (model.ScorerFactory, bool) {
	if r != nil && !r.isHidden(string(t)) {
		if _, ok := r.Regressions[t]; ok {
			f, ok := r.RegressionScorers[t]
			return f, ok && f != nil
		}
	}
	return regression.BuiltinScorer(t)
}

// ScorableRegression is the instance's model.ScorableFunc: whether
// RegressionScorer resolves a factory for t. Predict's twin is the
// extensions snapshot's (ExtensionRegression.Scorer).
// Nil-receiver-safe.
func (r *ExtensionRegistry) ScorableRegression(t types.RegressionType) bool {
	_, ok := r.RegressionScorer(t)
	return ok
}

// RegressionRegistered is the instance's model.RegisteredFunc: whether
// t is a registered extension regression its feature profile does not
// hide. Nil-receiver-safe.
func (r *ExtensionRegistry) RegressionRegistered(t types.RegressionType) bool {
	if r == nil || r.isHidden(string(t)) {
		return false
	}
	_, ok := r.Regressions[t]
	return ok
}

// RegressionSpecStreamable is the instance's spec-level streamability of
// a regression spec: an extension model's DECLARED form folded with the
// spec's modifier downgrade (types.RegressionSpec.StreamableAs), else
// the built-in types.RegressionSpec.Streamable. A hidden type is not
// streamable. Predict's twin is internal/descriptor's
// regressionSpecStreamable. Nil-receiver-safe.
func (r *ExtensionRegistry) RegressionSpecStreamable(spec types.RegressionSpec) bool {
	if r.isHidden(string(spec.Type)) {
		return false
	}
	if r != nil {
		if _, ok := r.Regressions[spec.Type]; ok {
			return spec.StreamableAs(r.Streamable[StreamabilityKey("regression", string(spec.Type))])
		}
	}
	return spec.Streamable()
}

// hiddenOverlayRoute is the kind a hidden overlay kind is ROUTED as: a
// value no handler table, kind switch or types-side catalog knows.
const hiddenOverlayRoute types.OverlayKind = ""

// overlayRoute returns the kind every kind-keyed decision on an overlay
// spec is taken on: the authored kind, or hiddenOverlayRoute when the
// instance feature set hides it. The five per-host handler tables, the
// OVERLAY_FORMULA special case, the streamability downgrade and every
// per-kind pre-dispatch gate (Level/Within, pairwise and panel slab
// partitions, compose MATRIX-shape) key on the route, so a hidden kind
// takes exactly the branches a never-registered kind takes. Messages
// and details keep naming the authored kind. Nil-receiver-safe.
func (r *ExtensionRegistry) overlayRoute(kind types.OverlayKind) types.OverlayKind {
	if r.isHidden(string(kind)) {
		return hiddenOverlayRoute
	}
	return kind
}

// LookupFeature returns the factory for a feature type. Overlay wins.
// Falls through to feature.Lookup for built-ins.
func (r *ExtensionRegistry) LookupFeature(t types.FeatureType) (feature.Factory, bool) {
	if r.isHidden(string(t)) {
		return nil, false
	}
	if r != nil {
		if f, ok := r.Features[t]; ok {
			return f, true
		}
	}
	return feature.Lookup(t)
}

// LookupRowTest returns the tier-1 row-test factory for a test type.
// Overlay wins.
func (r *ExtensionRegistry) LookupRowTest(t types.TestType) (RowTestFactory, bool) {
	if r.isHidden(string(t)) {
		return nil, false
	}
	if r != nil {
		if f, ok := r.RowTests[t]; ok {
			return f, true
		}
	}
	f, ok := rowTestRegistry[t]
	return f, ok
}

// LookupPostTest returns the tier-2 post-test factory for a test type.
// Overlay wins.
func (r *ExtensionRegistry) LookupPostTest(t types.TestType) (PostTestFactory, bool) {
	if r.isHidden(string(t)) {
		return nil, false
	}
	if r != nil {
		if f, ok := r.PostTests[t]; ok {
			return f, true
		}
	}
	f, ok := postTestRegistry[t]
	return f, ok
}

// GrouperFanOut reports the fan-out fact declared for an
// extension-registered grouper, and whether the registry carries a
// declaration for t at all. Nil-receiver-safe: ok=false.
//
// Built-in group types deliberately return ok=false — they are not in
// the map and types.GroupType.FansOut() is their authority. Callers
// go through types.CheckPairwiseSlabPartitionWith, which tries the
// built-in first and only then this resolver.
func (r *ExtensionRegistry) GrouperFanOut(t types.GroupType) (fansOut bool, ok bool) {
	if r == nil || r.FansOut == nil {
		return false, false
	}
	v, found := r.FansOut[t]
	return v, found
}

// ExtensionGroupFanOut adapts GrouperFanOut to the types-side resolver
// signature the pairwise slab-partition gate takes. Returns nil for a
// nil registry, which the gate reads as "no extension groupers".
//
// The gate consults types.ResolveBuiltinGroupFanOut BEFORE this
// resolver, so it would read a hidden built-in fan-out grouper as
// fanning out. That is unreachable for a hidden name: both slab gates
// (crosstab pairwise, Compose panel) run only once their host has
// materialised, and materialising it resolved every grouper through
// this registry — a hidden grouper has already failed there with its
// unknown-group-type error.
func (r *ExtensionRegistry) ExtensionGroupFanOut() types.ExtensionGroupFanOutFunc {
	if r == nil {
		return nil
	}
	return r.GrouperFanOut
}

// IsStreamable consults the Streamable overlay first, then the
// built-in per-type Streamable() method. Unknown categories return
// false. Nil-receiver-safe (built-in answers only). Processor.canStream
// reads every aggregator / grouper / attribute / tier-1 test fact
// through here, so an extension's declared flag is what routes it;
// predict reads the same declaration off the ExtensionsSnapshot.
func (r *ExtensionRegistry) IsStreamable(category, name string) bool {
	if r.isHidden(name) {
		return false
	}
	if r != nil && r.Streamable != nil {
		if v, ok := r.Streamable[StreamabilityKey(category, name)]; ok {
			return v
		}
	}
	switch category {
	case "aggregator":
		return types.AggregationType(name).Streamable()
	case "attribute":
		return types.AttributeType(name).Streamable()
	case "filterer":
		return types.FiltererType(name).Streamable()
	case "grouper":
		return types.GroupType(name).Streamable()
	case "window":
		return types.WindowType(name).Streamable()
	case "feature":
		return types.FeatureType(name).Streamable()
	case "test":
		return types.TestType(name).Streamable()
	}
	return false
}

// IsMergeable reports whether the (category, name) operator's running
// state folds across input partitions: the Mergeable overlay first (an
// extension's declaration), then the built-in per-type Mergeable()
// method. Only aggregators and groupers carry a merge fact; every other
// category answers false. Nil-receiver-safe (built-in answers only).
func (r *ExtensionRegistry) IsMergeable(category, name string) bool {
	if r.isHidden(name) {
		return false
	}
	if r != nil && r.Mergeable != nil {
		if v, ok := r.Mergeable[StreamabilityKey(category, name)]; ok {
			return v
		}
	}
	switch category {
	case "aggregator":
		return types.AggregationType(name).Mergeable()
	case "grouper":
		return types.GroupType(name).Mergeable()
	}
	return false
}

// IsExtensionWeightAware reports whether the extension operator name in
// category ("aggregator", "attribute", "test") declared WeightAware. A
// built-in name, an unregistered name and a hidden name answer false.
// Nil-receiver-safe.
func (r *ExtensionRegistry) IsExtensionWeightAware(category, name string) bool {
	if r == nil || r.isHidden(name) {
		return false
	}
	return r.WeightAware[StreamabilityKey(category, name)]
}

// AggregatorMarginReducibility reports the crosstab margin class of
// aggregator t: an extension's DECLARED class (empty reads as
// types.MarginRecompute, the not-fusable default), else the built-in
// per-type MarginReducibility(). Nil-receiver-safe (built-in answers
// only).
func (r *ExtensionRegistry) AggregatorMarginReducibility(t types.AggregationType) types.MarginReducibility {
	if r.isHidden(string(t)) {
		return types.MarginRecompute // the built-in table's answer for any unregistered name
	}
	if r != nil && r.MarginReducibility != nil {
		if v, ok := r.MarginReducibility[t]; ok {
			if v == "" {
				return types.MarginRecompute
			}
			return v
		}
	}
	return t.MarginReducibility()
}

// attributeRequiresTwoPass reports whether an attribute type takes the
// two-pass streaming drive: the built-in two-pass set, or an extension
// attribute that declared pulse.AttributeModeTwoPass. Nil-receiver-safe.
func (r *ExtensionRegistry) attributeRequiresTwoPass(t types.AttributeType) bool {
	if r.isHidden(string(t)) {
		return false
	}
	if requiresTwoPass(t) {
		return true
	}
	return r != nil && r.TwoPassAttributes[t]
}

// attrRequiresTwoPass is the PER-ATTRIBUTE two-pass predicate: the
// type rule (attributeRequiresTwoPass), an ATTR_FORMULA whose
// expression calls total(expr) (formula_total.go), which is row-local
// by type but needs a pre-pass over the post-filter rows, or an
// ATTR_VEC_DISTANCE over a fitted metric (vectors.ComparisonTwoPass:
// std_euclidean / mahalanobis read ATTR_MAHALANOBIS's fit pass) or
// either comparison operator over a centroid reference (its pre-pass
// folds the centroid) — but
// never a fitted slot bound to a prebuilt fit (vectors.FitBound: its
// params.fit state exists before the scan, so it is row-local) — or a
// carried ATTR_REG_PREDICT (model.ScoreCarries: params.order, its
// pre-pass reading every scored row's spend). Every
// routing decision that schedules attributes asks this, never the type
// alone. It reads the slot's params.metric — written out by
// Processor.prepare's rewrite; attrRequiresTwoPassIn also reads a kind
// default off the request's vectors. Nil-receiver-safe.
func (r *ExtensionRegistry) attrRequiresTwoPass(attr *types.Attribute) bool {
	return r.attrRequiresTwoPassIn(attr, nil, nil)
}

// attrRequiresTwoPassIn is attrRequiresTwoPass over a slot of a request
// whose Request.Vectors are specs, over schema (a named vector's kind —
// a native vector field's from schema — decides an absent metric).
func (r *ExtensionRegistry) attrRequiresTwoPassIn(attr *types.Attribute, specs []types.VectorSpec, schema *encoding.Schema) bool {
	if attr == nil {
		return false
	}
	if r.isHidden(string(attr.Type)) {
		return false
	}
	// A fitted slot bound to a prebuilt fit (params.fit) holds its fit
	// before the scan: row-local, whatever its type's rule says.
	if vectors.FitBound(attr.Type, attr) {
		return false
	}
	if r.attributeRequiresTwoPass(attr.Type) {
		return true
	}
	// A carried ATTR_REG_PREDICT (params.order) pre-passes every scored
	// row's spend (model.ScoreCarries, shared with predict).
	return formulaCallsTotal(attr) || vectors.ComparisonTwoPass(attr.Type, attr, specs, schema) || model.ScoreCarries(attr)
}

// isExtensionAggregator reports whether t is an embedder-registered
// (overlay) aggregator rather than a built-in. Extension names cannot
// collide with built-ins (rejected at pulse.New), so overlay membership
// is the whole test. Used by the decimal128 dispatch: the built-in
// decimal table governs built-ins only, while an extension decides what
// to do with a decimal field itself.
func (r *ExtensionRegistry) isExtensionAggregator(t types.AggregationType) bool {
	if r == nil {
		return false
	}
	_, ok := r.Aggregators[t]
	return ok
}

// isExtensionAttribute reports whether t is an embedder-registered
// (overlay) attribute rather than a built-in. Nil-receiver-safe.
func (r *ExtensionRegistry) isExtensionAttribute(t types.AttributeType) bool {
	if r == nil {
		return false
	}
	_, ok := r.Attributes[t]
	return ok
}

// HasAggregator reports whether name resolves either via overlay or
// built-in registry. Same shape for the remaining categories.
func (r *ExtensionRegistry) HasAggregator(t types.AggregationType) bool {
	_, ok := r.LookupAggregator(t)
	return ok
}
func (r *ExtensionRegistry) HasAttribute(t types.AttributeType) bool {
	_, ok := r.LookupAttribute(t)
	return ok
}
func (r *ExtensionRegistry) HasFilterer(t types.FiltererType) bool {
	_, ok := r.LookupFilterer(t)
	return ok
}
func (r *ExtensionRegistry) HasGrouper(t types.GroupType) bool {
	_, ok := r.LookupGrouper(t)
	return ok
}
func (r *ExtensionRegistry) HasWindow(t types.WindowType) bool {
	_, ok := r.LookupWindow(t)
	return ok
}
func (r *ExtensionRegistry) HasFeature(t types.FeatureType) bool {
	_, ok := r.LookupFeature(t)
	return ok
}
func (r *ExtensionRegistry) HasRowTest(t types.TestType) bool {
	_, ok := r.LookupRowTest(t)
	return ok
}
func (r *ExtensionRegistry) HasPostTest(t types.TestType) bool {
	_, ok := r.LookupPostTest(t)
	return ok
}

// WindowFactories returns the overlay map for window operators, or
// nil when the registry has no entries. Safe to call on a nil
// receiver — the runtime treats nil as "no overlay" and falls
// through to the built-in window registry.
func (r *ExtensionRegistry) WindowFactories() map[types.WindowType]window.WindowFactory {
	if r == nil {
		return nil
	}
	return r.Windows
}

// FeatureFactories returns the overlay map for feature operators.
// Nil-receiver-safe.
func (r *ExtensionRegistry) FeatureFactories() map[types.FeatureType]feature.Factory {
	if r == nil {
		return nil
	}
	return r.Features
}

// FieldInputsFor consults the FieldInputs overlay for the operator
// identified by (category, name). Returns (inputs, true) when the
// registration supplied a callback, ([], true) when no extra fields
// are read, or (nil, false) when the operator is custom but has no
// registered callback — caller should treat that as "can't introspect"
// and widen the projection.
//
// Built-in operators are not stored in this map; callers should only
// reach FieldInputsFor for extension-resolved operators.
func (r *ExtensionRegistry) FieldInputsFor(category, name string, raw json.RawMessage) ([]string, bool) {
	if r == nil || r.FieldInputs == nil {
		return nil, false
	}
	fn, ok := r.FieldInputs[StreamabilityKey(category, name)]
	if !ok {
		return nil, false
	}
	if fn == nil {
		return nil, true
	}
	return fn(r.scalarStandIns(category, name, raw)), true
}

// scalarStandIns is raw with every expression-capable param of
// (category, name) written as an expression string replaced by the
// number 0 (extscalar.StandIns — the rule predict's
// ExtensionsSnapshot.ColumnReads applies too): a projection callback
// runs before the expressions are resolved, and its decode must see the
// param's declared type. raw itself when there is nothing to replace.
func (r *ExtensionRegistry) scalarStandIns(category, name string, raw json.RawMessage) json.RawMessage {
	return extscalar.StandIns(raw, r.ScalarParams[StreamabilityKey(category, name)])
}

// ColumnReads is the registry's vectors.ExtInputs — the extension
// FieldInputs hooks the windows-first classification reads an
// extension aggregator's columns from (FieldInputsFor, the stand-in
// params included); a hook that panics declares nothing, as predict's
// ExtensionsSnapshot.DeclaredFieldInputs treats it. Nil when the
// registry carries no hook, so an extension-free run classifies at no
// cost. Nil-receiver-safe.
func (r *ExtensionRegistry) ColumnReads() vectors.ExtInputs {
	if r == nil || len(r.FieldInputs) == 0 {
		return nil
	}
	return r.columnReads
}

// columnReads is ColumnReads' callback.
func (r *ExtensionRegistry) columnReads(category, name string, raw json.RawMessage) (names []string) {
	defer func() {
		if recover() != nil {
			names = nil
		}
	}()
	names, _ = r.FieldInputsFor(category, name, raw)
	return names
}

// Classifier is the windows-first classifier of a run over the bound
// models cat (nil: none): cat plus the registry's ColumnReads.
// Nil-receiver-safe.
func (r *ExtensionRegistry) Classifier(cat model.Catalog) vectors.Classifier {
	return vectors.Classifier{Cat: cat, Ext: r.ColumnReads(), Dict: r.Dictionaries()}
}

// Dictionaries is AttributeDictionaries, nil on a nil registry.
func (r *ExtensionRegistry) Dictionaries() prevstate.Inherits {
	if r == nil {
		return nil
	}
	return r.AttributeDictionaries
}

// AttributeDictionaryView is the run's dictionary-inheritance view of
// schema for attrs (prevstate.KeySchemaWith over the registry's
// AttributeDictionaries): the schema plus one virtual field per
// ATTR_PREVIOUS_STATE output and per output of an extension attribute
// declaring InheritsDictionary. Nil-receiver-safe; schema itself when
// nothing contributes.
func (r *ExtensionRegistry) AttributeDictionaryView(attrs []*types.Attribute, schema *encoding.Schema) *encoding.Schema {
	return prevstate.KeySchemaWith(attrs, schema, r.Dictionaries())
}

// ExtensionScalarParams returns the expression-capable params keys of
// extension operator op in category cat (nil: none, or op is hidden) —
// the runtime's extscalar.Flagged. Nil-receiver-safe.
func (r *ExtensionRegistry) ExtensionScalarParams(cat paramread.Category, op string) []string {
	if r == nil || len(r.ScalarParams) == 0 || r.isHidden(op) {
		return nil
	}
	return r.ScalarParams[StreamabilityKey(string(cat), op)]
}

// ScalarParamsByOperator returns ScalarParams keyed by operator name
// alone — an extension name carries its category prefix, so it is
// unique across categories — each list a copy; hidden operators are
// absent, as ExtensionScalarParams answers none for them. Nil when no
// visible operator flags a param. Plain data for a consumer that must
// not import this package: the request-template validator refuses a
// `{{token}}` spliced into one of these keys
// (internal/template.ValidateOptions.ExprParams). Nil-receiver-safe.
func (r *ExtensionRegistry) ScalarParamsByOperator() map[string][]string {
	if r == nil || len(r.ScalarParams) == 0 {
		return nil
	}
	var out map[string][]string
	for key, keys := range r.ScalarParams {
		_, op, ok := strings.Cut(key, "|")
		if !ok || len(keys) == 0 || r.isHidden(op) {
			continue
		}
		if out == nil {
			out = make(map[string][]string)
		}
		out[op] = append([]string(nil), keys...)
	}
	return out
}

// CustomAggregatorNames returns the overlay-only aggregator names in
// sorted-ish order (map iteration; callers sort if needed). Used by
// manifest emission to list extension-shipped operators separately
// from built-ins.
func (r *ExtensionRegistry) CustomAggregatorNames() []types.AggregationType {
	if r == nil {
		return nil
	}
	out := make([]types.AggregationType, 0, len(r.Aggregators))
	for t := range r.Aggregators {
		out = append(out, t)
	}
	return out
}

func (r *ExtensionRegistry) CustomAttributeNames() []types.AttributeType {
	if r == nil {
		return nil
	}
	out := make([]types.AttributeType, 0, len(r.Attributes))
	for t := range r.Attributes {
		out = append(out, t)
	}
	return out
}

func (r *ExtensionRegistry) CustomFiltererNames() []types.FiltererType {
	if r == nil {
		return nil
	}
	out := make([]types.FiltererType, 0, len(r.Filterers))
	for t := range r.Filterers {
		out = append(out, t)
	}
	return out
}

func (r *ExtensionRegistry) CustomGrouperNames() []types.GroupType {
	if r == nil {
		return nil
	}
	out := make([]types.GroupType, 0, len(r.Groupers))
	for t := range r.Groupers {
		out = append(out, t)
	}
	return out
}

func (r *ExtensionRegistry) CustomWindowNames() []types.WindowType {
	if r == nil {
		return nil
	}
	out := make([]types.WindowType, 0, len(r.Windows))
	for t := range r.Windows {
		out = append(out, t)
	}
	return out
}

func (r *ExtensionRegistry) CustomFeatureNames() []types.FeatureType {
	if r == nil {
		return nil
	}
	out := make([]types.FeatureType, 0, len(r.Features))
	for t := range r.Features {
		out = append(out, t)
	}
	return out
}

// CustomRowTestNames returns the tier-1 overlay-only test names.
func (r *ExtensionRegistry) CustomRowTestNames() []types.TestType {
	if r == nil {
		return nil
	}
	out := make([]types.TestType, 0, len(r.RowTests))
	for t := range r.RowTests {
		out = append(out, t)
	}
	return out
}

// CustomPostTestNames returns the tier-2 overlay-only test names.
func (r *ExtensionRegistry) CustomPostTestNames() []types.TestType {
	if r == nil {
		return nil
	}
	out := make([]types.TestType, 0, len(r.PostTests))
	for t := range r.PostTests {
		out = append(out, t)
	}
	return out
}

// PostFitDecls are the registered post-fit operators' declarations by
// name — what internal/postfit.Check judges a `post_fit` entry by (nil
// without any; a nil registry has none).
func (r *ExtensionRegistry) PostFitDecls() map[types.PostFitType]postfit.Decl {
	if r == nil || len(r.PostFits) == 0 {
		return nil
	}
	out := make(map[types.PostFitType]postfit.Decl, len(r.PostFits))
	for n, op := range r.PostFits {
		out[n] = op.Decl
	}
	return out
}
