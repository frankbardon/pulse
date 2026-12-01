package integration_test

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/spf13/afero"

	"github.com/frankbardon/pulse"
	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/types"
)

// TestFacetSchema_SetMembersEmptyAndNull (v1-backlog E1-S3, #817): a
// set_* field facets as Kind "set" — a record counts once for each
// member it holds, labelled from the dictionary, sorted by count desc
// then value; an empty selection counts in empty_count and a null cell
// in null_count, never one for the other. The additive path tallies the
// same shape. Every rung reads the whole mask.
func TestFacetSchema_SetMembersEmptyAndNull(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, ft := range []encoding.FieldType{encoding.FieldTypeSetU8, encoding.FieldTypeSetU64, encoding.FieldTypeSetU128, encoding.FieldTypeSetU256} {
		p, _ := oneFieldCohort(t, ft, []string{"y", "x"}, []string{}, nil, []string{"z", "y"}, []string{})
		res, err := p.FacetSchema(ctx, &types.FacetRequest{
			Cohort: &types.Cohort{Filename: "one.pulse"}, Fields: []string{"f"}, AdditiveFields: []string{"f"},
		})
		if err != nil {
			t.Fatalf("%s: %v", ft, err)
		}
		want := &types.FacetField{
			Kind: "set", TypeName: ft.String(), Description: "The one typed value the constant is compared with",
			NullCount: 1,
			Set: &types.FacetSet{
				Members:       []types.FacetValueCount{{Value: "y", Count: 2}, {Value: "x", Count: 1}, {Value: "z", Count: 1}},
				EmptyCount:    2,
				DistinctCount: 3,
			},
		}
		for slot, got := range map[string]*types.FacetField{"fields": res.Fields["f"], "additive": res.Additive["f"]} {
			if !reflect.DeepEqual(got, want) {
				g, _ := json.Marshal(got)
				w, _ := json.Marshal(want)
				t.Errorf("%s %s = %s, want %s", ft, slot, g, w)
			}
		}
		if len(res.Warnings) != 0 {
			t.Errorf("%s: warnings %v, want none", ft, res.Warnings)
		}
	}
}

// TestFacetSchema_SetTopKAndWideMembers (v1-backlog E1-S3, #817):
// discrete_top_k cuts a set's member list as it cuts discrete values —
// truncated_at plus one PULSE_FACET_VALUES_TRUNCATED warning — and a
// set_u128 / set_u256 member past bit 63 is counted under its label,
// never truncated by a 64-bit read.
func TestFacetSchema_SetTopKAndWideMembers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	labels := make([]string, 70)
	for i := range labels {
		labels[i] = fmt.Sprintf("m%02d", i)
	}
	for _, ft := range []encoding.FieldType{encoding.FieldTypeSetU128, encoding.FieldTypeSetU256} {
		// Row 1 mints every member m00..m69 in order; rows 2 and 3 hold
		// m69 (bit 69) and m00.
		p, _ := oneFieldCohort(t, ft, labels, []string{"m69"}, []string{"m69", "m00"})
		res, err := p.FacetSchema(ctx, &types.FacetRequest{
			Cohort: &types.Cohort{Filename: "one.pulse"}, Fields: []string{"f"}, DiscreteTopK: 2,
		})
		if err != nil {
			t.Fatalf("%s: %v", ft, err)
		}
		set := res.Fields["f"].Set
		wantMembers := []types.FacetValueCount{{Value: "m69", Count: 3}, {Value: "m00", Count: 2}}
		if set == nil || !reflect.DeepEqual(set.Members, wantMembers) || set.DistinctCount != 70 || set.TruncatedAt != 68 {
			t.Fatalf("%s: set %+v, want members %v, distinct 70, truncated 68", ft, set, wantMembers)
		}
		if len(res.Warnings) != 1 || res.Warnings[0].Code != string(errors.PULSE_FACET_VALUES_TRUNCATED) ||
			res.Warnings[0].Details["dropped"] != 68 || res.Warnings[0].Details["field"] != "f" {
			t.Errorf("%s: warnings %+v, want one PULSE_FACET_VALUES_TRUNCATED dropping 68", ft, res.Warnings)
		}
	}
}

// TestFacetSchema_DateTimeNumericWithISOBounds (v1-backlog E1-S3, #817):
// a datetime field facets as Kind "numeric" over epoch seconds, its
// min_iso / max_iso the two bounds as RFC 3339 instants: on the
// request time_zone's wall clock with its offset, else
// Options.DefaultTimeZone's, else UTC; a per-row zone (time_zone_field)
// names no single zone, so UTC. Each literal re-parses to its bound. A
// non-datetime numeric field carries no ISO bounds.
func TestFacetSchema_DateTimeNumericWithISOBounds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const winter, summer = int64(1736942400), int64(1752580800) // 2025-01-15T12:00:00Z, 2025-07-15T12:00:00Z
	build := func(defaultZone string) *pulse.Pulse {
		p, err := pulse.New(pulse.Options{FS: afero.NewMemMapFs(), DefaultTimeZone: defaultZone})
		if err != nil {
			t.Fatal(err)
		}
		schema := encoding.Schema{Fields: []encoding.Field{
			{Name: "at", Type: encoding.FieldTypeDateTime, Nullable: true, Description: "When"},
			{Name: "tz", Type: encoding.FieldTypeCategoricalU8, Dictionary: encoding.NewDictionary(), Description: "Row zone"},
			{Name: "n", Type: encoding.FieldTypeF64, Description: "A number"},
		}}
		b, err := p.NewCohortBuilder(ctx, "dt.pulse", schema, pulse.CohortBuilderOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range []pulse.CohortRow{{summer, "Asia/Tokyo", 1.0}, {nil, "UTC", 2.0}, {winter, "Asia/Tokyo", 3.0}} {
			if err := b.Append(row); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := b.Close(); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cases := []struct {
		name, defaultZone, tz, tzField string
		min, max                       string
	}{
		{"utc", "", "", "", "2025-01-15T12:00:00Z", "2025-07-15T12:00:00Z"},
		{"request", "", "Europe/Berlin", "", "2025-01-15T13:00:00+01:00", "2025-07-15T14:00:00+02:00"},
		{"options", "America/New_York", "", "", "2025-01-15T07:00:00-05:00", "2025-07-15T08:00:00-04:00"},
		{"request over options", "America/New_York", "Europe/Berlin", "", "2025-01-15T13:00:00+01:00", "2025-07-15T14:00:00+02:00"},
		{"per row", "America/New_York", "Europe/Berlin", "tz", "2025-01-15T12:00:00Z", "2025-07-15T12:00:00Z"},
	}
	for _, c := range cases {
		p := build(c.defaultZone)
		req := &types.FacetRequest{
			Cohort: &types.Cohort{Filename: "dt.pulse"}, Fields: []string{"at", "n"}, AdditiveFields: []string{"at"},
			TimeZone: c.tz, TimeZoneField: c.tzField, NumericPercentiles: []float64{0.5},
		}
		res, err := p.FacetSchema(ctx, req)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if env, err := p.PredictFacet(ctx, req); err != nil || len(env.Errors) != 0 {
			t.Fatalf("%s: predict %v %v, want valid", c.name, err, env.Errors)
		}
		for slot, ff := range map[string]*types.FacetField{"fields": res.Fields["at"], "additive": res.Additive["at"]} {
			num := ff.Numeric
			if ff.Kind != "numeric" || ff.NullCount != 1 || num == nil || num.Count != 2 ||
				num.Min != float64(winter) || num.Max != float64(summer) || num.Mean != float64(winter+summer)/2 {
				t.Fatalf("%s %s: %+v %+v, want numeric over epoch seconds", c.name, slot, ff, num)
			}
			if num.MinISO != c.min || num.MaxISO != c.max {
				t.Errorf("%s %s: iso (%s, %s), want (%s, %s)", c.name, slot, num.MinISO, num.MaxISO, c.min, c.max)
			}
			for _, iso := range []string{num.MinISO, num.MaxISO} {
				sec, err := encoding.ParseDateTime(iso)
				if err != nil || (int64(sec) != winter && int64(sec) != summer) {
					t.Errorf("%s %s: %s re-parses to %d %v, not a bound", c.name, slot, iso, sec, err)
				}
			}
		}
		if num := res.Fields["at"].Numeric; num.Percentiles["p50"] != float64(winter+summer)/2 {
			t.Errorf("%s: p50 %v, want the midpoint", c.name, num.Percentiles)
		}
		if n := res.Fields["n"].Numeric; n.MinISO != "" || n.MaxISO != "" {
			t.Errorf("%s: f64 field carries iso bounds (%q, %q)", c.name, n.MinISO, n.MaxISO)
		}
	}
	// An all-null datetime: no bounds to spell.
	p, _ := oneFieldCohort(t, encoding.FieldTypeDateTime, nil, nil)
	res, err := p.FacetSchema(ctx, &types.FacetRequest{Cohort: &types.Cohort{Filename: "one.pulse"}, Fields: []string{"f"}})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(res.Fields["f"].Numeric); string(b) != `{"min":0,"max":0,"mean":0,"stddev":0,"count":0,"sum":0}` {
		t.Errorf("all-null datetime numeric = %s", b)
	}
}

// TestFacetSchema_SetHostOverlayRefusedPredictParity (v1-backlog E1-S3,
// #817): every built-in FACET-host overlay kind refuses a set_* host
// field PULSE_OVERLAY_REF_INCOMPATIBLE_WITH_SHAPE — its member counts
// are multi-response, no distribution — and PredictFacet raises the
// same code, message and details. A datetime host runs as the numeric
// one it is.
func TestFacetSchema_SetHostOverlayRefusedPredictParity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p, _ := oneFieldCohort(t, encoding.FieldTypeSetU8, []string{"y", "x"}, []string{}, []string{"y"})
	kinds := []types.OverlayKind{types.OverlayKindChiSqVsPop, types.OverlayKindIndexVsPop, types.OverlayKindKSVsPop, types.OverlayKindZScoreVsPop}
	for _, kind := range kinds {
		req := &types.FacetRequest{
			Cohort: &types.Cohort{Filename: "one.pulse"}, Fields: []string{"f"},
			Overlays: []types.OverlaySpec{{Name: "o", Kind: kind, Scope: types.OverlayScopeGroup,
				Ref: types.OverlayRef{Population: &types.OverlayPopulationRef{Cohort: "one.pulse"}}}},
		}
		_, runErr := p.FacetSchema(ctx, req)
		var ce *errors.CodedError
		if !stderrors.As(runErr, &ce) || ce.Code != errors.PULSE_OVERLAY_REF_INCOMPATIBLE_WITH_SHAPE ||
			!reflect.DeepEqual(ce.Details, map[string]any{"index": 0, "kind": string(kind), "field": "f", "type": "set_u8"}) {
			t.Fatalf("%s: run error %v, want PULSE_OVERLAY_REF_INCOMPATIBLE_WITH_SHAPE on the set host", kind, runErr)
		}
		env, err := p.PredictFacet(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if !predictCarries(env, ce) {
			t.Errorf("%s: predict errors %v lack the run's %s %q %v", kind, env.Errors, ce.Code, ce.Message, ce.Details)
		}
	}
	dt, _ := oneFieldCohort(t, encoding.FieldTypeDateTime, int64(100), int64(200), int64(300))
	for _, kind := range []types.OverlayKind{types.OverlayKindIndexVsPop, types.OverlayKindKSVsPop, types.OverlayKindZScoreVsPop} {
		req := &types.FacetRequest{
			Cohort: &types.Cohort{Filename: "one.pulse"}, Fields: []string{"f"},
			IncludeHistogram: true, HistogramRange: [2]float64{0, 400}, HistogramBins: 4,
			Overlays: []types.OverlaySpec{{Name: "o", Kind: kind, Scope: types.OverlayScopeGroup,
				Ref: types.OverlayRef{Population: &types.OverlayPopulationRef{Cohort: "one.pulse"}}}},
		}
		res, err := dt.FacetSchema(ctx, req)
		if err != nil || len(res.Overlays) != 1 {
			t.Errorf("%s over datetime: %v, want one layer", kind, err)
		}
		if env, err := dt.PredictFacet(ctx, req); err != nil || len(env.Errors) != 0 {
			t.Errorf("%s over datetime: predict %v %v, want valid", kind, err, env.Errors)
		}
	}
}
