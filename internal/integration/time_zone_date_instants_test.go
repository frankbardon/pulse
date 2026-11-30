package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/frankbardon/pulse"
	"github.com/frankbardon/pulse/internal/temporal"
	"github.com/frankbardon/pulse/types"
	"github.com/spf13/afero"
)

// return.date_instants (#752): a GROUP_DATE bucket gains a
// period_start_at instant — RFC 3339 with the slot zone's offset — on
// every execution arm, and nothing else moves. The fixture is the
// Europe/Berlin DST one (dstInstants), so the expected offsets differ
// across buckets (+01:00 in winter, +02:00 in summer).

// instantsOn is the opt-in block.
func instantsOn() *types.Return { return &types.Return{DateInstants: true} }

// bucketsOf returns the bucket maps of one grouper Operator payload.
func bucketsOf(t *testing.T, op map[string]any) []map[string]any {
	t.Helper()
	b, ok := op["buckets"].([]map[string]any)
	if !ok {
		t.Fatalf("operator payload has no buckets slice: %v", op)
	}
	return b
}

// berlinMidnight is the reference instant of a Berlin calendar day key
// (YYYY-MM-DD), rendered with time.In — independent of temporal.
func berlinMidnight(t *testing.T, key string) string {
	t.Helper()
	z, err := temporal.LoadZone(berlinZone)
	if err != nil {
		t.Fatal(err)
	}
	d, err := time.ParseInLocation("2006-01-02", key, z.Location())
	if err != nil {
		t.Fatalf("bucket key %q: %v", key, err)
	}
	return d.Format(time.RFC3339)
}

// requireDayInstants asserts every bucket carries period_start_at equal
// to its Berlin day's local midnight, and that both DST offsets occur.
func requireDayInstants(t *testing.T, buckets []map[string]any) {
	t.Helper()
	if len(buckets) == 0 {
		t.Fatal("no buckets")
	}
	offsets := map[string]bool{}
	for _, b := range buckets {
		key, _ := b["key"].(string)
		at, ok := b["period_start_at"].(string)
		if !ok {
			t.Fatalf("bucket %v has no period_start_at", b)
		}
		if want := berlinMidnight(t, key); at != want {
			t.Fatalf("bucket %s: period_start_at = %s, want %s", key, at, want)
		}
		offsets[at[len(at)-6:]] = true
	}
	if !offsets["+01:00"] || !offsets["+02:00"] {
		t.Fatalf("offsets seen %v: the fixture must span both Berlin offsets", offsets)
	}
}

// TestDateInstants_EveryArm: the day buckets of a Berlin GROUP_DATE carry
// their local-midnight instant on the buffered, streamed, shard (parallel
// and serial merge), fused and buffered crosstab and Compose arms, for
// a zone from the request; predict reports the opt-in.
func TestDateInstants_EveryArm(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	cohort, archive := importDST(t, fs, dstInstants())
	ctx := context.Background()
	p := zonePulse(t, fs, "")
	pBuffered, err := pulse.New(pulse.Options{FS: fs, DisableCrosstabFusion: true})
	if err != nil {
		t.Fatal(err)
	}
	pSerialShards, err := pulse.New(pulse.Options{FS: fs, ShardWorkers: 1})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(path string) *types.Request {
		return &types.Request{
			Cohort:       &types.Cohort{Filename: path},
			TimeZone:     berlinZone,
			Return:       instantsOn(),
			Aggregations: []*types.Aggregation{{Type: types.AGG_COUNT, Field: "n", Label: "count"}},
			Groups:       []*types.Group{berlinDayGroup("")},
		}
	}
	crosstab := func() *types.Request {
		return &types.Request{
			Cohort:   &types.Cohort{Filename: cohort},
			TimeZone: berlinZone,
			Return:   instantsOn(),
			Crosstab: &types.CrosstabSpec{
				Rows:    []*types.Group{berlinDayGroup("")},
				Columns: []*types.Group{{Type: types.GROUP_CATEGORY, Field: "cat"}},
				Cell:    &types.Aggregation{Type: types.AGG_COUNT, Field: "n"},
			},
		}
	}
	grouperBuckets := func(t *testing.T, c *types.ResponseComponents) []map[string]any {
		t.Helper()
		if c == nil || len(c.Groupers) != 1 {
			t.Fatalf("components.groupers = %+v", c)
		}
		return bucketsOf(t, c.Groupers[0].Operator)
	}
	rowKeyBuckets := func(t *testing.T, resp *types.Response) []map[string]any {
		t.Helper()
		if resp.Components == nil || resp.Components.Crosstab == nil {
			t.Fatal("no crosstab components")
		}
		// One bucket payload per row key, in row-key order.
		rk := resp.Components.Crosstab.RowKeyComponents
		if len(rk) == 0 {
			t.Fatal("no row_key_components")
		}
		return rk
	}

	t.Run("process", func(t *testing.T) {
		resp, err := p.Process(ctx, mk(cohort))
		if err != nil {
			t.Fatal(err)
		}
		requireDayInstants(t, grouperBuckets(t, resp.Components))
	})
	t.Run("stream", func(t *testing.T) {
		it, err := p.ProcessStream(ctx, mk(cohort))
		if err != nil {
			t.Fatal(err)
		}
		defer it.Close()
		for {
			_, ok, err := it.Next(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !ok {
				break
			}
		}
		requireDayInstants(t, grouperBuckets(t, it.Components()))
	})
	t.Run("shards-parallel", func(t *testing.T) {
		resp, err := p.Process(ctx, mk(archive))
		if err != nil {
			t.Fatal(err)
		}
		requireDayInstants(t, grouperBuckets(t, resp.Components))
	})
	t.Run("shards-serial", func(t *testing.T) {
		resp, err := pSerialShards.Process(ctx, mk(archive))
		if err != nil {
			t.Fatal(err)
		}
		requireDayInstants(t, grouperBuckets(t, resp.Components))
	})
	t.Run("multi-grouper", func(t *testing.T) {
		req := mk(cohort)
		req.Groups = append(req.Groups, &types.Group{Type: types.GROUP_CATEGORY, Field: "cat"})
		resp, err := p.Process(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Components == nil || len(resp.Components.Groupers) != 2 {
			t.Fatalf("components.groupers = %+v", resp.Components)
		}
		requireDayInstants(t, bucketsOf(t, resp.Components.Groupers[0].Operator))
	})
	t.Run("crosstab-fused", func(t *testing.T) {
		pr, err := p.Predict(ctx, crosstab())
		if err != nil || !pr.Valid || pr.CrosstabFusable == nil || !*pr.CrosstabFusable {
			t.Fatalf("predict: the fused arm is not taken (err=%v)", err)
		}
		resp, err := p.Process(ctx, crosstab())
		if err != nil {
			t.Fatal(err)
		}
		requireDayInstants(t, rowKeyBuckets(t, resp))
	})
	t.Run("crosstab-buffered", func(t *testing.T) {
		resp, err := pBuffered.Process(ctx, crosstab())
		if err != nil {
			t.Fatal(err)
		}
		requireDayInstants(t, rowKeyBuckets(t, resp))
	})
	t.Run("compose", func(t *testing.T) {
		out, err := p.Compose(ctx, &types.ComposedRequest{Requests: []*types.Request{mk(cohort)}})
		if err != nil {
			t.Fatal(err)
		}
		requireDayInstants(t, grouperBuckets(t, out.Responses[0].Components))
	})
	t.Run("predict", func(t *testing.T) {
		pr, err := p.Predict(ctx, mk(cohort))
		if err != nil || !pr.Valid || pr.Return == nil || !pr.Return.DateInstants {
			t.Fatalf("predict does not report the opt-in: err=%v return=%+v", err, pr.Return)
		}
		if !pr.Return.Identity {
			t.Fatalf("date_instants moved the selection's identity: %+v", pr.Return)
		}
	})
}

// stripInstants deletes every period_start_at key of a response's
// grouper and crosstab key components, in place.
func stripInstants(resp *types.Response) {
	if resp.Components == nil {
		return
	}
	strip := func(op map[string]any) {
		if b, ok := op["buckets"].([]map[string]any); ok {
			for _, m := range b {
				delete(m, "period_start_at")
			}
		}
	}
	for _, g := range resp.Components.Groupers {
		strip(g.Operator)
	}
	if x := resp.Components.Crosstab; x != nil {
		// Axis key components are one bucket payload per key.
		for _, b := range x.RowKeyComponents {
			delete(b, "period_start_at")
		}
		for _, b := range x.ColumnKeyComponents {
			delete(b, "period_start_at")
		}
	}
}

// TestDateInstants_OnlyAddsTheField: with the opt-in absent the response
// carries no period_start_at; with it on, removing those keys leaves the
// response byte-identical to the off run — data keys, order, the
// crosstab matrix and every other component are unchanged — on the
// grouped and the crosstab arms. A block without the opt-in (preset
// full) is the absent run, byte for byte.
func TestDateInstants_OnlyAddsTheField(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	cohort, _ := importDST(t, fs, dstInstants())
	ctx := context.Background()
	p := zonePulse(t, fs, berlinZone)

	grouped := func(ret *types.Return) *types.Request {
		return &types.Request{
			Cohort:       &types.Cohort{Filename: cohort},
			Return:       ret,
			Aggregations: []*types.Aggregation{{Type: types.AGG_COUNT, Field: "n", Label: "count"}},
			Groups:       []*types.Group{{Type: types.GROUP_DATE, Field: "ts", Params: json.RawMessage(`{"component":"hour"}`)}},
		}
	}
	crosstab := func(ret *types.Return) *types.Request {
		return &types.Request{
			Cohort: &types.Cohort{Filename: cohort},
			Return: ret,
			Crosstab: &types.CrosstabSpec{
				Rows:    []*types.Group{{Type: types.GROUP_CATEGORY, Field: "cat"}},
				Columns: []*types.Group{{Type: types.GROUP_DATE, Field: "ts", Params: json.RawMessage(`{"component":"week"}`)}},
				Cell:    &types.Aggregation{Type: types.AGG_COUNT, Field: "n"},
			},
		}
	}
	wire := func(t *testing.T, resp *types.Response) []byte {
		t.Helper()
		b, err := json.Marshal(resp)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for name, mk := range map[string]func(*types.Return) *types.Request{"grouped": grouped, "crosstab": crosstab} {
		t.Run(name, func(t *testing.T) {
			off, err := p.Process(ctx, mk(nil))
			if err != nil {
				t.Fatal(err)
			}
			offWire := wire(t, off)
			if bytes.Contains(offWire, []byte("period_start_at")) {
				t.Fatal("period_start_at emitted without the opt-in")
			}
			full, err := p.Process(ctx, mk(&types.Return{Preset: types.ReturnPresetFull}))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(wire(t, full), offWire) {
				t.Fatal("a block without date_instants is not byte-identical to no block")
			}
			on, err := p.Process(ctx, mk(instantsOn()))
			if err != nil {
				t.Fatal(err)
			}
			onWire := wire(t, on)
			if !bytes.Contains(onWire, []byte("period_start_at")) {
				t.Fatal("the opt-in emitted no period_start_at")
			}
			if on.Returned != nil {
				t.Fatalf("the opt-in alone stamped a returned marker: %+v", on.Returned)
			}
			stripInstants(on)
			if got := wire(t, on); !bytes.Equal(got, offWire) {
				t.Fatalf("beyond period_start_at the opt-in moved the response:\n on  %s\n off %s", got, offWire)
			}
		})
	}
}

// TestDateInstants_PeriodsAndOmissions pins the instant per component in
// the Berlin DST zone — the fall-back hour's EARLIER instant, week /
// month / quarter / year starts at both offsets — and its absence where
// a bucket has no single instant: fiscal keys, day_of_week, hour_of_day.
func TestDateInstants_PeriodsAndOmissions(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	cohort, _ := importDST(t, fs, dstInstants())
	ctx := context.Background()
	p := zonePulse(t, fs, "")

	run := func(t *testing.T, params string) map[string]map[string]any {
		t.Helper()
		resp, err := p.Process(ctx, &types.Request{
			Cohort:       &types.Cohort{Filename: cohort},
			Return:       instantsOn(),
			Aggregations: []*types.Aggregation{{Type: types.AGG_COUNT, Field: "n", Label: "count"}},
			Groups:       []*types.Group{{Type: types.GROUP_DATE, Field: "ts", Params: json.RawMessage(params), TimeZone: berlinZone}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp.Components == nil || len(resp.Components.Groupers) != 1 {
			t.Fatalf("components = %+v", resp.Components)
		}
		out := map[string]map[string]any{}
		for _, b := range bucketsOf(t, resp.Components.Groupers[0].Operator) {
			out[b["key"].(string)] = b
		}
		return out
	}
	for _, c := range []struct {
		params string
		want   map[string]string // key → period_start_at
	}{
		{`{"component":"hour"}`, map[string]string{
			"2026-10-25T01": "2026-10-25T01:00:00+02:00",
			"2026-10-25T02": "2026-10-25T02:00:00+02:00", // fall-back hour: the earlier instant
			"2026-10-25T03": "2026-10-25T03:00:00+01:00",
			"2026-03-29T01": "2026-03-29T01:00:00+01:00",
			"2026-03-29T03": "2026-03-29T03:00:00+02:00", // after the skipped 02:xx
		}},
		{`{"component":"week"}`, map[string]string{
			"2026-W13": "2026-03-23T00:00:00+01:00",
			"2026-W43": "2026-10-19T00:00:00+02:00",
		}},
		{`{"component":"week","week_start":"sunday"}`, map[string]string{
			"2026-03-29": "2026-03-29T00:00:00+01:00",
			"2026-10-25": "2026-10-25T00:00:00+02:00",
		}},
		{`{"component":"month"}`, map[string]string{
			"2026-03": "2026-03-01T00:00:00+01:00",
			"2026-10": "2026-10-01T00:00:00+02:00",
		}},
		{`{"component":"quarter"}`, map[string]string{
			"2026-Q1": "2026-01-01T00:00:00+01:00",
			"2026-Q4": "2026-10-01T00:00:00+02:00",
		}},
		{`{"component":"year"}`, map[string]string{"2026": "2026-01-01T00:00:00+01:00"}},
	} {
		t.Run(c.params, func(t *testing.T) {
			got := run(t, c.params)
			for key, want := range c.want {
				b, ok := got[key]
				if !ok {
					t.Fatalf("no bucket %s among %v", key, got)
				}
				if b["period_start_at"] != want {
					t.Fatalf("bucket %s: period_start_at = %v, want %s", key, b["period_start_at"], want)
				}
			}
		})
	}
	for _, params := range []string{
		`{"component":"year","fiscal_offset":3}`,
		`{"component":"quarter","fiscal_offset":3}`,
		`{"component":"day_of_week"}`,
		`{"component":"hour_of_day"}`,
	} {
		t.Run("omitted "+params, func(t *testing.T) {
			for key, b := range run(t, params) {
				if _, ok := b["period_start_at"]; ok {
					t.Fatalf("bucket %s carries period_start_at %v; no single instant exists", key, b["period_start_at"])
				}
			}
		})
	}
}

// TestDateInstants_PerRowZoneAndDateColumn: a per-row zone field (rows
// in three zones) and a `date` column (a calendar day, no instant)
// carry no period_start_at; a slot zone over the same datetime does.
func TestDateInstants_PerRowZoneAndDateColumn(t *testing.T) {
	t.Parallel()

	fs, cohort := zoneFieldCohort(t)
	p := zonePulse(t, fs, "")
	month := json.RawMessage(`{"component":"month"}`)
	for _, c := range []struct {
		name  string
		group types.Group
		want  bool
	}{
		{"slot zone", types.Group{Type: types.GROUP_DATE, Field: "ts", Params: month, TimeZone: "America/Los_Angeles"}, true},
		{"utc", types.Group{Type: types.GROUP_DATE, Field: "ts", Params: month}, true},
		{"per-row zone", types.Group{Type: types.GROUP_DATE, Field: "ts", Params: month, TimeZoneField: "zone"}, false},
		{"date column", types.Group{Type: types.GROUP_DATE, Field: "d", Params: month}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			grp := c.group
			resp, err := p.Process(context.Background(), &types.Request{
				Cohort:       &types.Cohort{Filename: cohort},
				Return:       instantsOn(),
				Aggregations: countAgg(),
				Groups:       []*types.Group{&grp},
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range bucketsOf(t, resp.Components.Groupers[0].Operator) {
				at, ok := b["period_start_at"].(string)
				if ok != c.want {
					t.Fatalf("bucket %v: period_start_at present = %v, want %v", b["key"], ok, c.want)
				}
				if ok && c.name == "utc" && !strings.HasSuffix(at, "Z") {
					t.Fatalf("UTC bucket instant %s, want the canonical Z form", at)
				}
				if ok && c.name == "slot zone" && !strings.HasSuffix(at, "-08:00") && !strings.HasSuffix(at, "-07:00") {
					t.Fatalf("Los Angeles bucket instant %s carries no Pacific offset", at)
				}
			}
		})
	}
}

// TestDateInstants_InstanceDefault: an instance `return` default carrying
// date_instants stamps the instants and predict reports it; a request's
// own block replaces the default entirely, so one without the switch
// turns it off — runtime and predict agree in each case.
func TestDateInstants_InstanceDefault(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	cohort, _ := importDST(t, fs, dstInstants())
	ctx := context.Background()
	p, err := pulse.New(pulse.Options{FS: fs, DefaultReturn: instantsOn()})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		ret  *types.Return
		want bool
	}{
		{nil, true},
		{&types.Return{Preset: types.ReturnPresetFull}, false},
		{instantsOn(), true},
	} {
		t.Run(fmt.Sprintf("request block %+v", c.ret), func(t *testing.T) {
			req := func() *types.Request {
				return &types.Request{
					Cohort:       &types.Cohort{Filename: cohort},
					TimeZone:     berlinZone,
					Return:       c.ret,
					Aggregations: []*types.Aggregation{{Type: types.AGG_COUNT, Field: "n", Label: "count"}},
					Groups:       []*types.Group{berlinDayGroup("")},
				}
			}
			pr, err := p.Predict(ctx, req())
			if err != nil || !pr.Valid || pr.Return == nil {
				t.Fatalf("predict: err=%v return=%+v", err, pr.Return)
			}
			resp, err := p.Process(ctx, req())
			if err != nil {
				t.Fatal(err)
			}
			_, got := bucketsOf(t, resp.Components.Groupers[0].Operator)[0]["period_start_at"]
			if got != c.want || pr.Return.DateInstants != c.want {
				t.Fatalf("runtime stamps = %v, predict date_instants = %v, want %v", got, pr.Return.DateInstants, c.want)
			}
		})
	}
}
