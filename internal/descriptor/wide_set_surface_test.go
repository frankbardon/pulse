package descriptor

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/frankbardon/pulse/descriptor"
	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/types"
)

// wideSetDictionary builds a dictionary of n members ("m0".."m{n-1}").
// 206 is the motivating SPSS multi-response size: past 128 (so set_u256
// is the only rung that holds it) and past DefaultDictionaryLimit (so
// inspect must truncate it).
func wideSetDictionary(t *testing.T, n int) *encoding.Dictionary {
	t.Helper()
	d := encoding.NewDictionary()
	for i := range n {
		if _, err := d.Add("m" + strconv.Itoa(i)); err != nil {
			t.Fatalf("dict.Add(%d): %v", i, err)
		}
	}
	return d
}

// registeredFieldTypeNames walks encoding's FieldType registry the same
// way rawCohortFieldTypes does and returns every known type name.
func registeredFieldTypeNames(t *testing.T) []string {
	t.Helper()
	var out []string
	for i := range 256 {
		ft := encoding.FieldType(i)
		if !ft.IsKnown() {
			break
		}
		name := ft.String()
		if len(name) > 7 && name[:7] == "unknown" {
			continue
		}
		out = append(out, name)
	}
	return out
}

// TestDefaults_WideSetsMatchNarrow pins FR-21: a wide set column gets
// the same smart defaults a narrow one does, and Field.Nullable never
// changes the inferred operator.
func TestDefaults_WideSetsMatchNarrow(t *testing.T) {
	t.Parallel()

	narrow, ok := defaultRules[encoding.FieldTypeSetU64]
	if !ok {
		t.Fatal("defaultRules has no set_u64 row to compare against")
	}
	for _, ft := range []encoding.FieldType{encoding.FieldTypeSetU128, encoding.FieldTypeSetU256} {
		rule, ok := defaultRules[ft]
		if !ok {
			t.Errorf("defaultRules has no %s row", ft)
			continue
		}
		if rule.Agg != narrow.Agg || rule.Group != narrow.Group {
			t.Errorf("%s rule = {%s, %s}, want the set_u64 pair {%s, %s}",
				ft, rule.Agg, rule.Group, narrow.Agg, narrow.Group)
		}
	}

	for _, nullable := range []bool{false, true} {
		schema := &encoding.Schema{Fields: []encoding.Field{
			{Name: "tags", Type: encoding.FieldTypeSetU256, Nullable: nullable,
				Dictionary: wideSetDictionary(t, 206), Description: "Multi-select survey tags"},
		}}
		req := &types.Request{
			Aggregations: []*types.Aggregation{{Field: "tags"}},
			Groups:       []*types.Group{{Field: "tags"}},
		}
		applied := ResolveDefaults(req, schema, nil)
		if len(applied) != 2 {
			t.Fatalf("nullable=%v: ResolveDefaults applied %d defaults, want 2", nullable, len(applied))
		}
		if req.Aggregations[0].Type != narrow.Agg {
			t.Errorf("nullable=%v: aggregation default = %q, want %q", nullable, req.Aggregations[0].Type, narrow.Agg)
		}
		if req.Groups[0].Type != narrow.Group {
			t.Errorf("nullable=%v: grouper default = %q, want %q", nullable, req.Groups[0].Type, narrow.Group)
		}
	}

	// Explicit Type is never overridden.
	schema := &encoding.Schema{Fields: []encoding.Field{
		{Name: "tags", Type: encoding.FieldTypeSetU128, Dictionary: wideSetDictionary(t, 120),
			Description: "Multi-select survey tags"},
	}}
	req := &types.Request{Aggregations: []*types.Aggregation{{Field: "tags", Type: types.AGG_SET_UNION}}}
	if applied := ResolveDefaults(req, schema, nil); len(applied) != 0 {
		t.Errorf("ResolveDefaults overrode an explicit Type: %+v", applied)
	}
}

// TestCapabilities_AllCohortFieldTypesMatchesRegistry keeps the
// "literal every field type" promise in allCohortFieldTypes' own doc
// comment honest in BOTH directions: a registered type missing from the
// list under-declares AGG_COUNT / AGG_NULL_COUNT / FILTER_NULL, which
// handle every column shape, and a listed name encoding does not
// register over-declares them with a shape the codec rejects. Both
// failures are silent at the only place anyone reads them — the
// manifest.
//
// This started as a set-rung-only assertion (E2-S4) whose doc comment
// named the rest of the drift: five legacy `nullable_*` names and a
// missing `u4`. Generalising it to exact registry equality subsumes the
// set case and closes the rest, and it cannot go stale because the
// expectation is walked off encoding's own FieldType registry rather
// than written down here.
func TestCapabilities_AllCohortFieldTypesMatchesRegistry(t *testing.T) {
	t.Parallel()

	registered := registeredFieldTypeNames(t)
	for _, name := range registered {
		if !slices.Contains(allCohortFieldTypes, name) {
			t.Errorf("allCohortFieldTypes missing registered field type %q", name)
		}
	}
	for _, name := range allCohortFieldTypes {
		if !slices.Contains(registered, name) {
			t.Errorf("allCohortFieldTypes carries %q, which encoding does not register", name)
		}
	}
	if !slices.IsSorted(allCohortFieldTypes) {
		t.Errorf("allCohortFieldTypes is not sorted; manifest determinism depends on it: %v", allCohortFieldTypes)
	}
}

// TestCapabilities_SetOperatorsDeclareEveryRung asserts no set rung is
// silently missing from an operator that declares the others. This is
// the declaration half of E2: the operators read every rung at runtime,
// so a manifest that stops at set_u64 tells a caller the opposite.
func TestCapabilities_SetOperatorsDeclareEveryRung(t *testing.T) {
	t.Parallel()

	allRungs := []string{"set_u8", "set_u16", "set_u32", "set_u64", "set_u128", "set_u256"}
	groups := map[string][]descriptor.Operator{
		"aggregator": aggregatorCapabilities(),
		"attribute":  attributeCapabilities(),
		"filterer":   filtererCapabilities(),
		"grouper":    grouperCapabilities(),
		"window":     windowCapabilities(),
		"feature":    featureCapabilities(),
	}
	for kind, ops := range groups {
		for _, op := range ops {
			declaresAny := false
			for _, rung := range allRungs {
				if slices.Contains(op.AcceptsTypes, rung) {
					declaresAny = true
					break
				}
			}
			if !declaresAny {
				continue
			}
			for _, rung := range allRungs {
				if !slices.Contains(op.AcceptsTypes, rung) {
					t.Errorf("%s %s declares some set rungs but not %q — partial set support is never the truth",
						kind, op.Name, rung)
				}
			}
		}
	}
}

// numericEchoOperators are the operators that read their field through
// Record.NumericValue, which refuses set columns outright. Declaring a
// set type on any of them is a promise the runtime cannot keep: before
// the refusal they matched the mask's lossy float echo, after it they
// would drop every row. Both are silent, so the declaration is the fix.
var numericEchoOperators = []string{
	string(types.FILTER_INCLUDE),
	string(types.FILTER_EXCLUDE),
	string(types.GROUP_CATEGORY),
	string(types.AGG_MODE_COUNT),
	string(types.AGG_MODE),
	string(types.AGG_DISTINCT_COUNT),
}

func TestCapabilities_NumericEchoOperatorsDeclareNoSetType(t *testing.T) {
	t.Parallel()

	var ops []descriptor.Operator
	ops = append(ops, aggregatorCapabilities()...)
	ops = append(ops, filtererCapabilities()...)
	ops = append(ops, grouperCapabilities()...)

	seen := map[string]bool{}
	for _, op := range ops {
		if !slices.Contains(numericEchoOperators, op.Name) {
			continue
		}
		seen[op.Name] = true
		for _, tn := range op.AcceptsTypes {
			if len(tn) > 4 && tn[:4] == "set_" {
				t.Errorf("%s declares %q but reads the field's numeric echo; a set column would answer silently wrong",
					op.Name, tn)
			}
		}
	}
	for _, name := range numericEchoOperators {
		if !seen[name] {
			t.Errorf("capability tables carry no operator named %q", name)
		}
	}
}

// TestManifest_CohortTypesCarryWideSets checks the manifest's
// cohort_types block and its capability cross-references reach the new
// rungs, so an LLM bootstrapping from pulse_manifest sees a coherent
// 20-type world.
func TestManifest_CohortTypesCarryWideSets(t *testing.T) {
	t.Parallel()

	m := BuildManifest()
	byName := map[string]descriptor.CohortFieldType{}
	for _, ct := range m.CohortTypes {
		byName[ct.Name] = ct
	}
	for _, name := range []string{"set_u128", "set_u256"} {
		ct, ok := byName[name]
		if !ok {
			t.Fatalf("manifest cohort_types missing %q", name)
		}
		if !slices.Contains(ct.CompatibleAggregators, string(types.AGG_SET_UNION)) {
			t.Errorf("%s CompatibleAggregators missing AGG_SET_UNION: %v", name, ct.CompatibleAggregators)
		}
		if !slices.Contains(ct.CompatibleFilterers, string(types.FILTER_SET_CONTAINS_ANY)) {
			t.Errorf("%s CompatibleFilterers missing FILTER_SET_CONTAINS_ANY: %v", name, ct.CompatibleFilterers)
		}
		if !slices.Contains(ct.CompatibleGroupers, string(types.GROUP_SET_VALUE)) {
			t.Errorf("%s CompatibleGroupers missing GROUP_SET_VALUE: %v", name, ct.CompatibleGroupers)
		}
		if !slices.Contains(ct.CompatibleAttributes, string(types.ATTR_SET_POPCOUNT)) {
			t.Errorf("%s CompatibleAttributes missing ATTR_SET_POPCOUNT: %v", name, ct.CompatibleAttributes)
		}
		if slices.Contains(ct.CompatibleGroupers, string(types.GROUP_CATEGORY)) {
			t.Errorf("%s CompatibleGroupers still advertises GROUP_CATEGORY", name)
		}
	}
	// Narrow rungs must keep the same shape — the wide rungs are not a
	// separate world.
	narrow := byName["set_u64"]
	if !slices.Equal(narrow.CompatibleAggregators, byName["set_u256"].CompatibleAggregators) {
		t.Errorf("set_u64 and set_u256 disagree on CompatibleAggregators:\n%v\n%v",
			narrow.CompatibleAggregators, byName["set_u256"].CompatibleAggregators)
	}
}

// TestInspect_WideSetDictionaryTruncates pins FR-22: a 206-member
// set_u256 dictionary renders through the HasDictionary() gate and
// truncates at DefaultDictionaryLimit unless FullDict is set.
func TestInspect_WideSetDictionaryTruncates(t *testing.T) {
	t.Parallel()

	schema := &encoding.Schema{Fields: []encoding.Field{
		{Name: "tags", Type: encoding.FieldTypeSetU256, Dictionary: wideSetDictionary(t, 206),
			Description: "Multi-select survey response tags"},
	}}
	data := buildTestPulseFile(t, schema)

	env := inspectFromBytes(data, nil)
	if len(env.Errors) != 0 {
		t.Fatalf("inspect errors: %v", env.Errors)
	}
	res, ok := env.Data.(*descriptor.InspectResult)
	if !ok {
		t.Fatalf("env.Data is %T, want *InspectResult", env.Data)
	}
	if len(res.Fields) != 1 {
		t.Fatalf("inspect returned %d fields, want 1", len(res.Fields))
	}
	f := res.Fields[0]
	if f.Type != "set_u256" {
		t.Errorf("field type = %q, want set_u256", f.Type)
	}
	if f.Dictionary == nil {
		t.Fatal("set_u256 field rendered no dictionary — the HasDictionary() gate dropped it")
	}
	if f.Dictionary.TotalEntries != 206 {
		t.Errorf("TotalEntries = %d, want 206", f.Dictionary.TotalEntries)
	}
	if !f.Dictionary.Truncated {
		t.Error("Truncated = false for a 206-member dictionary at the default limit")
	}
	if len(f.Dictionary.Values) != DefaultDictionaryLimit {
		t.Errorf("rendered %d values, want DefaultDictionaryLimit (%d)", len(f.Dictionary.Values), DefaultDictionaryLimit)
	}

	full := inspectFromBytes(data, &descriptor.InspectOptions{FullDict: true})
	fullRes := full.Data.(*descriptor.InspectResult)
	fd := fullRes.Fields[0].Dictionary
	if fd == nil || fd.Truncated || len(fd.Values) != 206 {
		t.Fatalf("FullDict inspect = %+v, want all 206 values untruncated", fd)
	}
}

// TestFacet_WideSetNeverNumeric pins FR-23: facet treats a wide set
// exactly like a narrow one — a Kind "set" summary, never a numeric
// one — so numeric percentiles and a histogram on it compute nothing:
// the request is valid and each one set warns
// PULSE_AGG_NOT_MEANINGFUL_FOR_CATEGORICAL, as on every non-numeric
// field, rather than returning gibberish. (Before v1-backlog E1-S3 the
// rich facet refused a set field outright.)
func TestFacet_WideSetNeverNumeric(t *testing.T) {
	t.Parallel()

	schema := &encoding.Schema{Fields: []encoding.Field{
		{Name: "tags", Type: encoding.FieldTypeSetU256, Dictionary: wideSetDictionary(t, 206),
			Description: "Multi-select survey response tags"},
	}}
	data := buildTestPulseFile(t, schema)

	cases := []struct {
		name string
		req  *types.FacetRequest
	}{
		{"percentiles", &types.FacetRequest{Fields: []string{"tags"}, NumericPercentiles: []float64{0.5}}},
		{"histogram", &types.FacetRequest{Fields: []string{"tags"}, IncludeHistogram: true, HistogramRange: [2]float64{0, 1}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := ValidateFacetFromBytes(data, tc.req)
			if len(env.Errors) != 0 {
				t.Fatalf("errors %v, want a valid request", env.Errors)
			}
			found := false
			for _, w := range env.Warnings {
				if w.Code == "PULSE_AGG_NOT_MEANINGFUL_FOR_CATEGORICAL" && w.Details["type"] == "set_u256" {
					found = true
				}
			}
			if !found {
				t.Errorf("no PULSE_AGG_NOT_MEANINGFUL_FOR_CATEGORICAL for %s on a set_u256 field; warnings=%v", tc.name, env.Warnings)
			}
		})
	}
}

// maxUnsignedValue returns the largest value an unsigned integer field
// type can hold, or (0, false) for a type that is not one. Derived from
// the type's own width so a new rung cannot make it stale.
func maxUnsignedValue(ft encoding.FieldType) (uint64, bool) {
	switch ft {
	case encoding.FieldTypeU4:
		return 15, true
	case encoding.FieldTypeU8:
		return 1<<8 - 1, true
	case encoding.FieldTypeU16:
		return 1<<16 - 1, true
	case encoding.FieldTypeU32:
		return 1<<32 - 1, true
	case encoding.FieldTypeU64:
		return 1<<64 - 1, true
	}
	return 0, false
}

// widestSetRung returns the largest MaxSetEntries across every
// registered set type — the largest popcount ATTR_SET_POPCOUNT can
// produce. Walked from the registry rather than written down.
func widestSetRung(t *testing.T) uint32 {
	t.Helper()
	var widest uint32
	for i := range 256 {
		ft := encoding.FieldType(i)
		if !ft.IsKnown() {
			break
		}
		if ft.IsSet() && ft.MaxSetEntries() > widest {
			widest = ft.MaxSetEntries()
		}
	}
	if widest == 0 {
		t.Fatal("no registered set type found")
	}
	return widest
}

// TestCapabilities_SetPopcountEmitsTypeHoldsWidestRung pins the one
// number ATTR_SET_POPCOUNT's declaration has to be able to hold: a
// fully-selected column at the widest registered rung.
//
// The declaration was "u8" when set_u64 was the top rung — popcount
// 0..64 fits a byte with room to spare. It stopped fitting the moment
// set_u256 landed: a 256-member selection is 256, and u8 stops at 255.
// Exactly one value overflows, at exactly one rung, only when every
// member is ticked — the shape that ships.
//
// The declaration is now the column type, f64 (E4-S9, following #784:
// Materialize writes a nullable f64 column), which holds every whole
// number up to 2^53 exactly; the value domain moved to the note, which
// must name the widest rung's top value. EmitsType never narrows a value
// on the wire — the attribute channel is float64 end to end — so the old
// "u8" was a wrong declaration rather than a truncation; internal/processing/attribute_set_popcount_range_test.go pins the
// wire side. Asserted against the registry so adding a wider rung fails
// here instead of quietly re-breaking the declaration. This is the
// STATIC half: it reads the declaration against the registry without
// executing anything, and so still fires in a no-execute package.
// processing.TestManifestEmitsTypeHoldsAtRuntime is the dynamic half —
// it runs every operator that declares an EmitsType and checks the
// values produced.
func TestCapabilities_SetPopcountEmitsTypeHoldsWidestRung(t *testing.T) {
	t.Parallel()

	var op *descriptor.Operator
	for _, o := range attributeCapabilities() {
		if o.Name == string(types.ATTR_SET_POPCOUNT) {
			op = &o
			break
		}
	}
	if op == nil {
		t.Fatal("attributeCapabilities has no ATTR_SET_POPCOUNT entry")
	}
	if op.EmitsType == "" {
		t.Fatal("ATTR_SET_POPCOUNT declares no EmitsType")
	}
	ft, ok := encoding.ParseFieldType(op.EmitsType)
	if !ok {
		t.Fatalf("ATTR_SET_POPCOUNT EmitsType %q is not a registered field type", op.EmitsType)
	}
	max, ok := maxUnsignedValue(ft)
	if ft == encoding.FieldTypeF64 {
		max, ok = 1<<53, true // every whole number to 2^53 is exact
	}
	if !ok {
		t.Fatalf("ATTR_SET_POPCOUNT EmitsType %q is neither f64 nor an unsigned integer type", op.EmitsType)
	}
	widest := widestSetRung(t)
	if max < uint64(widest) {
		t.Errorf("ATTR_SET_POPCOUNT EmitsType = %q (max %d) but a fully-selected column at the widest rung has popcount %d — the declaration cannot hold its own output",
			op.EmitsType, max, widest)
	}
	if top := "0.." + strconv.FormatUint(uint64(widest), 10); !strings.Contains(op.EmitsTypeNote, top) {
		t.Errorf("ATTR_SET_POPCOUNT EmitsTypeNote %q does not state the widest rung's domain %s", op.EmitsTypeNote, top)
	}
}
