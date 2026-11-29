package processing

import (
	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/didyoumean"
	"github.com/frankbardon/pulse/types"
)

// Registered reports whether the registry resolves name in family (the
// didyoumean.Family* keys): the engine's half of the unknown-type
// pre-pass (internal/descriptor.OperatorRegistry), read through the
// same Lookup methods every build uses, so a hidden name misses.
// Nil-receiver-safe.
func (r *ExtensionRegistry) Registered(family, name string) bool {
	switch family {
	case didyoumean.FamilyAggregation:
		return r.HasAggregator(types.AggregationType(name))
	case didyoumean.FamilyGroup:
		return r.HasGrouper(types.GroupType(name))
	case didyoumean.FamilyFilter:
		return r.HasFilterer(types.FiltererType(name))
	case didyoumean.FamilyAttribute:
		return r.HasAttribute(types.AttributeType(name))
	case didyoumean.FamilyFeature:
		return r.HasFeature(types.FeatureType(name))
	case didyoumean.FamilyWindow:
		return r.HasWindow(types.WindowType(name))
	case didyoumean.FamilyRowTest, didyoumean.FamilyPostTest:
		// Predict's reading: a test type either tier registers. One
		// registered in the other tier only is the tier's own build
		// refusal (planRowTests / buildPostTests), later in the run.
		return r.HasRowTest(types.TestType(name)) || r.HasPostTest(types.TestType(name))
	case didyoumean.FamilyRegression:
		_, ok := r.LookupRegression(types.RegressionType(name))
		return ok
	}
	return false
}

// Candidates is family's "did you mean" candidate list: the built-in
// types (types.All*Types) and the registry's extension operators of the
// category, less every name the instance hides, sorted — predict's
// list (internal/descriptor's predict registry) over the same instance. Both test
// families answer every test type, row and post alike.
// Nil-receiver-safe.
func (r *ExtensionRegistry) Candidates(family string) []string {
	var hidden func(string) bool
	if r != nil {
		hidden = r.hidden
	}
	var ext []string
	switch family {
	case didyoumean.FamilyAggregation:
		if r != nil {
			ext = keyNames(r.Aggregators)
		}
		return didyoumean.Names(types.AllAggregationTypes(), hidden, ext)
	case didyoumean.FamilyGroup:
		if r != nil {
			ext = keyNames(r.Groupers)
		}
		return didyoumean.Names(types.AllGroupTypes(), hidden, ext)
	case didyoumean.FamilyFilter:
		if r != nil {
			ext = keyNames(r.Filterers)
		}
		return didyoumean.Names(types.AllFiltererTypes(), hidden, ext)
	case didyoumean.FamilyAttribute:
		if r != nil {
			ext = keyNames(r.Attributes)
		}
		return didyoumean.Names(types.AllAttributeTypes(), hidden, ext)
	case didyoumean.FamilyFeature:
		if r != nil {
			ext = keyNames(r.Features)
		}
		return didyoumean.Names(types.AllFeatureTypes(), hidden, ext)
	case didyoumean.FamilyWindow:
		if r != nil {
			ext = keyNames(r.Windows)
		}
		return didyoumean.Names(types.AllWindowTypes(), hidden, ext)
	case didyoumean.FamilyRowTest, didyoumean.FamilyPostTest:
		if r != nil {
			ext = append(keyNames(r.RowTests), keyNames(r.PostTests)...)
		}
		return didyoumean.Names(types.AllTestTypes(), hidden, ext)
	case didyoumean.FamilyRegression:
		if r != nil {
			ext = keyNames(r.Regressions)
		}
		return didyoumean.Names(types.AllRegressionTypes(), hidden, ext)
	case didyoumean.FamilyMatrix:
		if r != nil {
			ext = keyNames(r.MatrixOps)
		}
		return didyoumean.Names(types.AllMatrixTypes(), hidden, ext)
	case didyoumean.FamilyOverlay:
		if r != nil {
			ext = keyNames(r.Overlays)
		}
		return didyoumean.Names(types.AllOverlayKinds(), hidden, ext)
	}
	return nil
}

// unknownTypeRefusal is the PROCESSING_CONFIG an engine build site
// raises for an operator type the registry does not resolve: message
// (prefix + name) and details {type}, with the "did you mean"
// suggestion over family's candidates. Process and Materialize refuse
// such a request earlier, at the service's pre-pass, with the slot
// located too (descx.UnregisteredOperatorRefusals); a site reached
// without it (a facet's or a sample's filterers) answers with this.
func (r *ExtensionRegistry) unknownTypeRefusal(family, prefix, name string) *errors.CodedError {
	msg, details := didyoumean.Annotate(prefix+name, map[string]any{"type": name}, name, r.Candidates(family))
	return errors.NewCodedErrorWithDetails(errors.PROCESSING_CONFIG, msg, details)
}

func keyNames[K ~string, V any](m map[K]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, string(k))
	}
	return out
}

// overlayCandidates is the overlay kinds' candidate list, the one the
// unknown-kind refusals (overlayhost.KindUnknownRefusal) suggest from.
func (r *ExtensionRegistry) overlayCandidates() []string {
	return r.Candidates(didyoumean.FamilyOverlay)
}
