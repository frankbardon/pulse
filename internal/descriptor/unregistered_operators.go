package descriptor

import (
	"strconv"

	"github.com/frankbardon/pulse/descriptor"
	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/didyoumean"
	"github.com/frankbardon/pulse/internal/model"
	"github.com/frankbardon/pulse/internal/vectors"
	"github.com/frankbardon/pulse/internal/windowparams"
	"github.com/frankbardon/pulse/types"
)

// OperatorRegistry is the operator view UnregisteredOperatorRefusals
// judges a request against, keyed by the didyoumean.Family* names.
// Registered reports whether the instance resolves name in family (a
// built-in it does not hide, or an extension of the category);
// Candidates is the family's sorted registered names, the "did you
// mean" candidate list — every test type for both test families.
// Predict's view is newPredictRegistry's (the instance snapshot); the
// engine's is processing.ExtensionRegistry, the registry it builds
// operators from. The two answer alike for every name — the invariant
// the predict/runtime parity suites pin.
type OperatorRegistry interface {
	Registered(family, name string) bool
	Candidates(family string) []string
}

// newPredictRegistry is predict's OperatorRegistry over the instance
// snapshot inst and the extension projection snap (nil = inst's own).
// A struct value: the walk, generic over its registry, reads it
// without boxing it (TestObservabilityOffNoAllocs).
func newPredictRegistry(inst *InstanceSnapshot, snap *ExtensionsSnapshot) predictRegistry {
	if snap == nil {
		snap = inst.Extensions()
	}
	return predictRegistry{inst: inst, snap: snap}
}

type predictRegistry struct {
	inst *InstanceSnapshot
	snap *ExtensionsSnapshot
}

// extOf is the snapshot's extension metas of family (nil snapshot:
// none).
func (r predictRegistry) extOf(family string) []descriptor.OperatorMeta {
	s := r.snap
	if s == nil {
		return nil
	}
	switch family {
	case didyoumean.FamilyAggregation:
		return s.Aggregators
	case didyoumean.FamilyGroup:
		return s.Groupers
	case didyoumean.FamilyFilter:
		return s.Filterers
	case didyoumean.FamilyAttribute:
		return s.Attributes
	case didyoumean.FamilyFeature:
		return s.Features
	case didyoumean.FamilyWindow:
		return s.Windows
	case didyoumean.FamilyRowTest, didyoumean.FamilyPostTest:
		return s.Tests
	case didyoumean.FamilyRegression:
		return s.Regressions
	case didyoumean.FamilyMatrix:
		return s.MatrixOps
	case didyoumean.FamilyOverlay:
		return s.Overlays
	}
	return nil
}

// Registered allocates nothing (TestObservabilityOffNoAllocs): it reads
// the per-family built-in sets, then the snapshot.
func (r predictRegistry) Registered(family, name string) bool {
	if r.inst.Hidden(name) {
		return false
	}
	var builtin bool
	switch family {
	case didyoumean.FamilyAggregation:
		builtin = builtinAggregations[types.AggregationType(name)]
	case didyoumean.FamilyGroup:
		builtin = builtinGroups[types.GroupType(name)]
	case didyoumean.FamilyFilter:
		builtin = builtinFilterers[types.FiltererType(name)]
	case didyoumean.FamilyAttribute:
		builtin = builtinAttributes[types.AttributeType(name)]
	case didyoumean.FamilyFeature:
		builtin = builtinFeatureTypes[types.FeatureType(name)]
	case didyoumean.FamilyWindow:
		builtin = builtinWindows[types.WindowType(name)]
	case didyoumean.FamilyRowTest, didyoumean.FamilyPostTest:
		builtin = builtinTests[types.TestType(name)]
	case didyoumean.FamilyRegression:
		// The regression registry's own reading (checkRegressionSpec).
		_, builtin = knownRegressionTypes[types.RegressionType(name)]
		_, _, extension := regressionExtensionFor(r.inst, nil, types.RegressionType(name))
		return builtin || extension
	}
	return builtin || snapshotHasName(r.extOf(family), name)
}

// Candidates is the family's built-ins the instance does not hide plus
// its extension operators, sorted.
func (r predictRegistry) Candidates(family string) []string {
	var builtins []string
	switch family {
	case didyoumean.FamilyAggregation:
		builtins = stringsOf(types.AllAggregationTypes())
	case didyoumean.FamilyGroup:
		builtins = stringsOf(types.AllGroupTypes())
	case didyoumean.FamilyFilter:
		builtins = stringsOf(types.AllFiltererTypes())
	case didyoumean.FamilyAttribute:
		builtins = stringsOf(types.AllAttributeTypes())
	case didyoumean.FamilyFeature:
		builtins = stringsOf(types.AllFeatureTypes())
	case didyoumean.FamilyWindow:
		builtins = stringsOf(types.AllWindowTypes())
	case didyoumean.FamilyRowTest, didyoumean.FamilyPostTest:
		builtins = stringsOf(types.AllTestTypes())
	case didyoumean.FamilyRegression:
		builtins = stringsOf(types.AllRegressionTypes())
	case didyoumean.FamilyMatrix:
		builtins = stringsOf(types.AllMatrixTypes())
	case didyoumean.FamilyOverlay:
		builtins = stringsOf(types.AllOverlayKinds())
	}
	ext := r.extOf(family)
	names := make([]string, len(ext))
	for i, m := range ext {
		names[i] = m.Name
	}
	return didyoumean.Names(builtins, r.inst.Hidden, names)
}

// UnregisteredOperatorRefusals is every request slot whose operator
// Type reg does not register, as the refusal predict
// (validateRegisteredOperators, every one) and the engine (the
// service's pre-pass, the first one, before any operator builds) both
// raise. Slots, in order: aggregations, groups, filterers, attributes
// (and a fitted attribute's params.fit_on filterers), the crosstab
// axes, cell / cells and margin aggregations, features, windows, tests,
// post_tests, regressions.
//
// The aggregation, group, filter, attribute and feature families are
// PROCESSING_CONFIG "unknown <family> type: <name>" ("unknown crosstab
// margin aggregation type: <name>" for a margin aggregation) with
// details {slot, type} (a feature's also {feature}); a window is
// windowparams.UnknownType's PULSE_WINDOW_INVALID, a test
// PULSE_TEST_UNKNOWN_TYPE {type, tier}, a regression
// model.UnknownRegressionType's PULSE_REGRESSION_INVALID. Each gains
// didyoumean's suggestion over reg.Candidates: " (did you mean X?)" on
// the message and details.did_you_mean — a window's rename hint stands
// in its place. An empty Type is not this walk's fault for the
// families smart defaults fill (validateOperatorTypes reports one still
// empty); a feature, window, test or regression is never defaulted, so
// its empty Type is unknown. ATTR_RANK keeps its removed-type migration
// hint instead while WIN_RANK is offered. Nil when every slot is
// registered; the walk allocates nothing then.
func UnregisteredOperatorRefusals[R OperatorRegistry](req *types.Request, reg R) []*errors.CodedError {
	if req == nil {
		return nil
	}
	var out []*errors.CodedError
	// The slot path and the candidate list are built only for a
	// refusal.
	add := func(code errors.Code, family, msg string, details map[string]any, name string) {
		msg, details = didyoumean.Annotate(msg, details, name, reg.Candidates(family))
		out = append(out, errors.NewCodedErrorWithDetails(code, msg, details))
	}
	report := func(family, message, slot string, i int, name string) {
		if name == "" || reg.Registered(family, name) {
			return
		}
		if i >= 0 {
			slot += "[" + strconv.Itoa(i) + "]"
		}
		add(errors.PROCESSING_CONFIG, family, message+name, map[string]any{"slot": slot, "type": name}, name)
	}
	agg := func(a *types.Aggregation, slot string, i int, message string) {
		if a != nil {
			report(didyoumean.FamilyAggregation, message, slot, i, string(a.Type))
		}
	}
	group := func(g *types.Group, slot string, i int) {
		if g != nil {
			report(didyoumean.FamilyGroup, "unknown group type: ", slot, i, string(g.Type))
		}
	}
	filter := func(f *types.Filterer, slot string, i int) {
		if f != nil {
			report(didyoumean.FamilyFilter, "unknown filter type: ", slot, i, string(f.Type))
		}
	}
	for i, a := range req.Aggregations {
		agg(a, "aggregations", i, "unknown aggregation type: ")
	}
	for i, g := range req.Groups {
		group(g, "groups", i)
	}
	for i, f := range req.Filterers {
		filter(f, "filterers", i)
	}
	for i, a := range req.Attributes {
		if a == nil || a.Type == "" || (a.Type == "ATTR_RANK" && reg.Registered(didyoumean.FamilyWindow, string(types.WIN_RANK))) {
			continue
		}
		if !reg.Registered(didyoumean.FamilyAttribute, string(a.Type)) {
			report(didyoumean.FamilyAttribute, "unknown attribute type: ", "attributes", i, string(a.Type))
			continue
		}
		// A fitted attribute's params.fit_on filterers are built by the
		// one filter build (the runtime's fitOnBinder), where a type the
		// instance hides is unknown exactly as in Request.Filterers
		// (#745).
		for j, f := range vectors.AttributeFitOn(a.Type, a) {
			filter(f, "attributes["+strconv.Itoa(i)+"].params.fit_on", j)
		}
	}
	if ct := req.Crosstab; ct != nil {
		for i, g := range ct.Rows {
			group(g, "crosstab.rows", i)
		}
		for i, g := range ct.Columns {
			group(g, "crosstab.columns", i)
		}
		if ct.HasMeasures() {
			for i, a := range ct.Cells {
				agg(a, "crosstab.cells", i, "unknown aggregation type: ")
			}
		} else {
			agg(ct.Cell, "crosstab.cell", -1, "unknown aggregation type: ")
		}
		for i, a := range ct.MarginAggregations {
			agg(a, "crosstab.margin_aggregations", i, "unknown crosstab margin aggregation type: ")
		}
	}
	for i, f := range req.Features {
		if f == nil || reg.Registered(didyoumean.FamilyFeature, string(f.Type)) {
			continue
		}
		add(errors.PROCESSING_CONFIG, didyoumean.FamilyFeature, "unknown feature type: "+string(f.Type),
			map[string]any{"feature": string(f.Type), "slot": "features[" + strconv.Itoa(i) + "]", "type": string(f.Type)}, string(f.Type))
	}
	for i, w := range req.Windows {
		if w == nil || reg.Registered(didyoumean.FamilyWindow, string(w.Type)) {
			continue
		}
		msg, details := windowparams.UnknownType(i, w.Type, func(t types.WindowType) bool {
			return reg.Registered(didyoumean.FamilyWindow, string(t))
		})
		if _, renamed := details["renamed_to"]; renamed {
			out = append(out, errors.NewCodedErrorWithDetails(errors.PULSE_WINDOW_INVALID, msg, details))
			continue
		}
		add(errors.PULSE_WINDOW_INVALID, didyoumean.FamilyWindow, msg, details, string(w.Type))
	}
	test := func(t *types.Test, family, kind, tier string) {
		if t == nil || reg.Registered(family, string(t.Type)) {
			return
		}
		add(errors.PULSE_TEST_UNKNOWN_TYPE, family, "test type "+string(t.Type)+" is not registered as a "+kind+" test",
			map[string]any{"type": string(t.Type), "tier": tier}, string(t.Type))
	}
	for _, t := range req.Tests {
		test(t, didyoumean.FamilyRowTest, "row", "tests")
	}
	for _, t := range req.PostTests {
		test(t, didyoumean.FamilyPostTest, "post", "post_tests")
	}
	for i, r := range req.Regressions {
		if r == nil || reg.Registered(didyoumean.FamilyRegression, string(r.Type)) {
			continue
		}
		cerr := model.UnknownRegressionType(i, r.Type)
		add(cerr.Code, didyoumean.FamilyRegression, cerr.Message, cerr.Details, string(r.Type))
	}
	return out
}

// UnregisteredOperatorRefusal is the first of
// UnregisteredOperatorRefusals — the one the engine refuses a request
// with before it builds any operator — or nil.
func UnregisteredOperatorRefusal[R OperatorRegistry](req *types.Request, reg R) *errors.CodedError {
	if rs := UnregisteredOperatorRefusals(req, reg); len(rs) > 0 {
		return rs[0]
	}
	return nil
}

// builtinFeatureTypes / builtinWindows / builtinTests: the built-in
// operator names of the families the walk shares with their own
// validators (types.All*Types).
var (
	builtinFeatureTypes = setOf(types.AllFeatureTypes())
	builtinWindows      = setOf(types.AllWindowTypes())
	builtinTests        = setOf(types.AllTestTypes())
)

// overlayCandidates is the overlay kinds' candidate list (the instance's
// built-ins plus its extension kinds), the one the unknown-kind
// refusals (overlayhost.KindUnknownRefusal) suggest from — the
// runtime's ExtensionRegistry list. Nil-receiver-safe.
func (o *PredictOptions) overlayCandidates() []string {
	return newPredictRegistry(o.instance(), nil).Candidates(didyoumean.FamilyOverlay)
}
