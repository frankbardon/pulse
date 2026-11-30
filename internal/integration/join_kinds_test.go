package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/frankbardon/pulse"
	"github.com/frankbardon/pulse/descriptor"
	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/processing"
	"github.com/frankbardon/pulse/types"
	"github.com/spf13/afero"
)

// join_kinds_test.go pins the left and anti join kinds (v1-backlog
// E3-S2, TODO #679) end to end, predict against runtime, over every
// consumer of the joined schema: plain process (streaming and
// buffered), the null advisories, the chain stage-0 schema, both
// crosstab arms, and a shard-archive left side under every worker
// count.
//
// Left (id nullable, region, score):
//
//	1 north 10 · 2 north 20 · null south 30 · 4 south 40 · 5 east 50
//
// Right (id, tier, picks, emb, bonus — none nullable):
//
//	1 gold {a} [1 2] 100 · 1 silver {} [3 4] 200 · 4 gold {b} [5 6] 400 ·
//	9 gold {a} [7 8] 900
//
// Inner: 3 rows (id 1 twice, id 4). Left: 6 rows — those 3 plus id 2,
// the null-key row and id 5, each with every right field null. Anti: the
// 3 unmatched left rows (id 2, null, id 5), score 20 + 30 + 50.

const (
	joinKindsLeft  = "jk_left.pulse"
	joinKindsRight = "jk_right.pulse"
)

var joinKindsLeftRows = []pulse.CohortRow{
	{uint64(1), "north", 10.0},
	{uint64(2), "north", 20.0},
	{nil, "south", 30.0},
	{uint64(4), "south", 40.0},
	{uint64(5), "east", 50.0},
}

func joinKindsLeftSchema() encoding.Schema {
	return encoding.Schema{Fields: []encoding.Field{
		{Name: "id", Type: encoding.FieldTypeU32, Nullable: true, Description: "Left join key; one row has none."},
		{Name: "region", Type: encoding.FieldTypeCategoricalU8, ByteOffset: 4, CsvColumnIdx: 1, Dictionary: encoding.NewDictionary(), Description: "Sales region of the left row."},
		{Name: "score", Type: encoding.FieldTypeF64, ByteOffset: 5, CsvColumnIdx: 2, Description: "Left-side score in points."},
	}}
}

// buildJoinCohort writes rows to path under schema.
func buildJoinCohort(t *testing.T, p *pulse.Pulse, path string, schema encoding.Schema, rows []pulse.CohortRow) {
	t.Helper()
	b, err := p.NewCohortBuilder(context.Background(), path, schema, pulse.CohortBuilderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if err := b.Append(r); err != nil {
			t.Fatalf("append %v: %v", r, err)
		}
	}
	if _, err := b.Close(); err != nil {
		t.Fatal(err)
	}
}

// joinKindsFS writes the left cohort (single file, plus a two-shard
// archive "jk_archive.pulse" of the same rows in the same order) and
// the right cohort.
func joinKindsFS(t *testing.T) afero.Fs {
	t.Helper()
	fs := afero.NewMemMapFs()
	p, err := pulse.New(pulse.Options{FS: fs})
	if err != nil {
		t.Fatal(err)
	}
	buildJoinCohort(t, p, joinKindsLeft, joinKindsLeftSchema(), joinKindsLeftRows)
	buildJoinCohort(t, p, "jk_s0.pulse", joinKindsLeftSchema(), joinKindsLeftRows[:2])
	buildJoinCohort(t, p, "jk_s1.pulse", joinKindsLeftSchema(), joinKindsLeftRows[2:])
	if _, err := p.CreateShardArchive(context.Background(), "jk_archive.pulse", []string{"jk_s0.pulse", "jk_s1.pulse"}); err != nil {
		t.Fatalf("CreateShardArchive: %v", err)
	}
	members := encoding.NewDictionary()
	for _, m := range []string{"a", "b"} {
		if _, err := members.Add(m); err != nil {
			t.Fatal(err)
		}
	}
	right := encoding.Schema{Fields: []encoding.Field{
		{Name: "id", Type: encoding.FieldTypeU32, Description: "Right join key."},
		{Name: "tier", Type: encoding.FieldTypeCategoricalU8, ByteOffset: 4, CsvColumnIdx: 1, Dictionary: encoding.NewDictionary(), Description: "Loyalty tier of the customer."},
		{Name: "picks", Type: encoding.FieldTypeSetU8, ByteOffset: 5, CsvColumnIdx: 2, Dictionary: members, Description: "Product lines the customer picked."},
		{Name: "emb", Type: encoding.FieldTypeVecF64, ByteOffset: 6, CsvColumnIdx: 3, Description: "Two-dimension customer embedding."},
		{Name: "bonus", Type: encoding.FieldTypeF64, ByteOffset: 22, CsvColumnIdx: 4, Description: "Bonus points granted to the customer."},
	}, Vectors: []encoding.VectorField{{FieldIndex: 3, Dim: 2}}}
	buildJoinCohort(t, p, joinKindsRight, right, []pulse.CohortRow{
		{uint64(1), "gold", []string{"a"}, []float64{1, 2}, 100.0},
		{uint64(1), "silver", []string{}, []float64{3, 4}, 200.0},
		{uint64(4), "gold", []string{"b"}, []float64{5, 6}, 400.0},
		{uint64(9), "gold", []string{"a"}, []float64{7, 8}, 900.0},
	})
	return fs
}

func joinKindsPulse(t *testing.T, fs afero.Fs, opts pulse.Options) *pulse.Pulse {
	t.Helper()
	opts.FS = fs
	p, err := pulse.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func joinKindsSpec(kind string) []*types.JoinSpec {
	return []*types.JoinSpec{{Right: joinKindsRight, Kind: kind, As: "r_", On: []types.OnPair{{LeftField: "id", RightField: "id"}}}}
}

// joinKindsReq counts rows and right-side nulls per region. AGG_COUNT
// counts non-null values, AGG_NULL_COUNT null ones: an unmatched row
// filled with 0 / an empty mask / a zero vector would move a count from
// one to the other. (AGG_SUM over no value is its defined empty sum, 0.)
func joinKindsReq(cohort, kind string) *types.Request {
	return &types.Request{
		Cohort: &types.Cohort{Filename: cohort},
		Joins:  joinKindsSpec(kind),
		Groups: []*types.Group{{Type: types.GROUP_CATEGORY, Field: "region"}},
		Aggregations: []*types.Aggregation{
			{Type: types.AGG_COUNT, Field: "score", Label: "rows"},
			{Type: types.AGG_SUM, Field: "score", Label: "score"},
			{Type: types.AGG_COUNT, Field: "r_bonus", Label: "bonus_n"},
			{Type: types.AGG_SUM, Field: "r_bonus", Label: "bonus"},
			{Type: types.AGG_NULL_COUNT, Field: "r_id", Label: "null_id"},
			{Type: types.AGG_NULL_COUNT, Field: "r_tier", Label: "null_tier"},
			{Type: types.AGG_NULL_COUNT, Field: "r_picks", Label: "null_picks"},
			{Type: types.AGG_NULL_COUNT, Field: "r_emb", Label: "null_emb"},
		},
	}
}

// antiReq is joinKindsReq without the right-side slots an anti join's
// schema does not carry.
func antiReq(cohort string) *types.Request {
	req := joinKindsReq(cohort, types.JoinKindAnti)
	req.Aggregations = req.Aggregations[:2]
	return req
}

// rowsByRegion renders resp.Data keyed by region, as the wire writes it.
func rowsByRegion(t *testing.T, resp *types.Response) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, row := range resp.Data {
		b, err := types.MarshalFinite(row)
		if err != nil {
			t.Fatal(err)
		}
		out[fmt.Sprint(row["region"])] = string(b)
	}
	return out
}

// TestJoinKinds_LeftAndAntiFigures: per region, the left join keeps
// every left row (fan-out included) and reads every right field of an
// unmatched row null — categorical, set, vector and the key alike, the
// null-key row included; the anti join keeps exactly the unmatched rows.
// Predict accepts both requests.
func TestJoinKinds_LeftAndAntiFigures(t *testing.T) {
	t.Parallel()

	fs := joinKindsFS(t)
	p := joinKindsPulse(t, fs, pulse.Options{})
	ctx := context.Background()
	cases := []struct {
		name string
		req  *types.Request
		want map[string]string
	}{
		{"inner", joinKindsReq(joinKindsLeft, types.JoinKindInner), map[string]string{
			"north": `{"bonus":300,"bonus_n":2,"null_emb":0,"null_id":0,"null_picks":0,"null_tier":0,"region":"north","rows":2,"score":20}`,
			"south": `{"bonus":400,"bonus_n":1,"null_emb":0,"null_id":0,"null_picks":0,"null_tier":0,"region":"south","rows":1,"score":40}`,
		}},
		{"left", joinKindsReq(joinKindsLeft, types.JoinKindLeft), map[string]string{
			"north": `{"bonus":300,"bonus_n":2,"null_emb":1,"null_id":1,"null_picks":1,"null_tier":1,"region":"north","rows":3,"score":40}`,
			"south": `{"bonus":400,"bonus_n":1,"null_emb":1,"null_id":1,"null_picks":1,"null_tier":1,"region":"south","rows":2,"score":70}`,
			"east":  `{"bonus":0,"bonus_n":0,"null_emb":1,"null_id":1,"null_picks":1,"null_tier":1,"region":"east","rows":1,"score":50}`,
		}},
		{"anti", antiReq(joinKindsLeft), map[string]string{
			"north": `{"region":"north","rows":1,"score":20}`,
			"south": `{"region":"south","rows":1,"score":30}`,
			"east":  `{"region":"east","rows":1,"score":50}`,
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pred, err := p.Predict(ctx, c.req)
			if err != nil || !pred.Valid {
				t.Fatalf("predict refused: %v %+v", err, pred)
			}
			resp, err := p.Process(ctx, c.req)
			if err != nil {
				t.Fatal(err)
			}
			got := rowsByRegion(t, resp)
			if len(got) != len(c.want) {
				t.Errorf("regions = %v, want %v", got, c.want)
			}
			for k, w := range c.want {
				if got[k] != w {
					t.Errorf("%s = %s\n want %s", k, got[k], w)
				}
			}
		})
	}
}

// TestJoinKinds_RefusalsMatchPredict: outer (not implemented yet) and an
// unknown kind are refused PULSE_JOIN_KIND_NOT_IMPLEMENTED {kind}, and an
// anti join naming a right field is an unknown field — with the same
// code, message and details from predict and the runtime. Without `as`
// an anti join never collides; a left join still does.
func TestJoinKinds_RefusalsMatchPredict(t *testing.T) {
	t.Parallel()

	fs := joinKindsFS(t)
	p := joinKindsPulse(t, fs, pulse.Options{})
	ctx := context.Background()
	refused := func(req *types.Request, code errors.Code) {
		t.Helper()
		_, rerr := p.Process(ctx, req)
		requireCode(t, rerr, code)
		env, err := p.PredictEnvelope(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		sameEntry(t, env, rerr)
	}
	for _, kind := range []string{types.JoinKindOuter, "cross"} {
		refused(joinKindsReq(joinKindsLeft, kind), errors.PULSE_JOIN_KIND_NOT_IMPLEMENTED)
	}
	refused(&types.Request{
		Cohort: &types.Cohort{Filename: joinKindsLeft}, Joins: joinKindsSpec(types.JoinKindAnti),
		Aggregations: []*types.Aggregation{{Type: types.AGG_SUM, Field: "r_bonus", Label: "b"}},
	}, errors.SERVICE_VALIDATION)

	noAs := func(kind string) *types.Request {
		req := antiReq(joinKindsLeft)
		req.Joins[0].Kind, req.Joins[0].As = kind, ""
		return req
	}
	refused(noAs(types.JoinKindLeft), errors.PULSE_JOIN_FIELD_COLLISION)
	if _, err := p.Process(ctx, noAs(types.JoinKindAnti)); err != nil {
		t.Fatalf("anti join without as: %v", err)
	}
	if pred, err := p.Predict(ctx, noAs(types.JoinKindAnti)); err != nil || !pred.Valid {
		t.Fatalf("predict refused an anti join without as: %v %+v", err, pred)
	}
}

// TestJoinKinds_NullAdvisoryReachesRightFields: a left join makes every
// right field nullable on the one joined-schema rule predict and the
// runtime share, so an ATTR_FORMULA over a right field raises
// PULSE_ADVISORY_FORMULA_NULLABLE_OPERAND exactly when Process aborts on
// an unmatched row — under left, never under inner.
func TestJoinKinds_NullAdvisoryReachesRightFields(t *testing.T) {
	t.Parallel()

	fs := joinKindsFS(t)
	p := joinKindsPulse(t, fs, pulse.Options{})
	ctx := context.Background()
	for _, c := range []struct {
		kind  string
		fires bool
	}{{types.JoinKindInner, false}, {types.JoinKindLeft, true}} {
		req := &types.Request{
			Cohort:       &types.Cohort{Filename: joinKindsLeft},
			Joins:        joinKindsSpec(c.kind),
			Attributes:   []*types.Attribute{{Type: types.ATTR_FORMULA, Expression: "r_bonus + 1", Label: "out"}},
			Aggregations: []*types.Aggregation{{Type: types.AGG_SUM, Field: "out", Label: "s"}},
		}
		pred, err := p.Predict(ctx, req)
		if err != nil || !pred.Valid {
			t.Fatalf("%s: predict refused: %v %+v", c.kind, err, pred)
		}
		fired := false
		for _, a := range pred.Advisories {
			fired = fired || a.Code == string(errors.PULSE_ADVISORY_FORMULA_NULLABLE_OPERAND)
		}
		_, perr := p.Process(ctx, req)
		if perr != nil && !errors.HasCode(perr, errors.PROCESSING_RUNTIME) {
			t.Fatalf("%s: Process failed for another reason: %v", c.kind, perr)
		}
		if fired != c.fires || (perr != nil) != c.fires {
			t.Errorf("%s: advisory %v, Process aborted %v (%v); want both %v", c.kind, fired, perr != nil, perr, c.fires)
		}
	}
}

// TestJoinKinds_StreamingMatchesBuffered: the streaming and the buffered
// processor arm read the same joined stream, so a left / anti join
// answers alike on both (a non-streamable ATTR_PERCENTILE forces the
// buffered arm), and predict's streamable verdict is the runtime gate's
// over the joined schema.
func TestJoinKinds_StreamingMatchesBuffered(t *testing.T) {
	t.Parallel()

	fs := joinKindsFS(t)
	p := joinKindsPulse(t, fs, pulse.Options{})
	ctx := context.Background()
	load := schemaLoaderFor(fs)
	left, err := load(joinKindsLeft)
	if err != nil {
		t.Fatal(err)
	}
	right, err := load(joinKindsRight)
	if err != nil {
		t.Fatal(err)
	}
	for _, mk := range []func() *types.Request{
		func() *types.Request { return joinKindsReq(joinKindsLeft, types.JoinKindLeft) },
		func() *types.Request { return antiReq(joinKindsLeft) },
	} {
		streamed, buffered := mk(), mk()
		buffered.Attributes = []*types.Attribute{{Type: types.ATTR_PERCENTILE, Field: "score", Label: "pct"}}
		joined, err := processing.JoinedSchema(left, right, streamed.Joins[0])
		if err != nil {
			t.Fatal(err)
		}
		var answers []map[string]string
		for i, req := range []*types.Request{streamed, buffered} {
			pred, err := p.Predict(ctx, req)
			if err != nil || !pred.Valid {
				t.Fatalf("predict refused: %v %+v", err, pred)
			}
			if want := i == 0; pred.Streamable != want || processing.CanStreamRequest(req, joined) != want {
				t.Fatalf("%s variant %d: predict streamable %v, runtime gate %v, want %v",
					req.Joins[0].Kind, i, pred.Streamable, processing.CanStreamRequest(req, joined), want)
			}
			resp, err := p.Process(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			answers = append(answers, rowsByRegion(t, resp))
		}
		a, _ := json.Marshal(answers[0])
		b, _ := json.Marshal(answers[1])
		if string(a) != string(b) || len(answers[0]) != 3 {
			t.Errorf("%s: streamed %s, buffered %s", streamed.Joins[0].Kind, a, b)
		}
	}
}

// TestJoinKinds_ShardsAndWorkers: a shard-archive left side answers a
// left / anti join exactly as its single-file twin does, under every
// ShardWorkers and DecodeWorkers count.
func TestJoinKinds_ShardsAndWorkers(t *testing.T) {
	t.Parallel()

	fs := joinKindsFS(t)
	ctx := context.Background()
	for _, mk := range []func(cohort string) *types.Request{
		func(c string) *types.Request { return joinKindsReq(c, types.JoinKindLeft) },
		antiReq,
	} {
		var ref string
		for i, cell := range []struct {
			cohort         string
			shards, decode int
		}{
			{joinKindsLeft, 1, 1},
			{joinKindsLeft, 1, 7},
			{"jk_archive.pulse", 1, 1},
			{"jk_archive.pulse", 3, 1},
			{"jk_archive.pulse", 3, 7},
		} {
			p := joinKindsPulse(t, fs, pulse.Options{ShardWorkers: cell.shards, DecodeWorkers: cell.decode})
			resp, err := p.Process(ctx, mk(cell.cohort))
			if err != nil {
				t.Fatalf("%+v: %v", cell, err)
			}
			b, err := types.MarshalFinite(resp.Data)
			if err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				ref = string(b)
				if len(resp.Data) != 3 {
					t.Fatalf("reference data = %s, want three regions", ref)
				}
				continue
			}
			if string(b) != ref {
				t.Errorf("%+v: %s\n want %s", cell, b, ref)
			}
		}
	}
}

// TestJoinKinds_ChainStage0: a chain's stage 0 resolves its smart
// defaults and gate against the kind's joined schema on both sides — an
// untyped aggregation over a left join's right field defaults and runs;
// over an anti join the same field is unknown, refused alike.
func TestJoinKinds_ChainStage0(t *testing.T) {
	t.Parallel()

	fs := joinKindsFS(t)
	p := joinKindsPulse(t, fs, pulse.Options{})
	ctx := context.Background()
	chain := func(kind string) *types.ChainRequest {
		return &types.ChainRequest{
			Cohort: &types.Cohort{Filename: joinKindsLeft},
			Stages: []*types.ChainStage{
				{Name: "s0", Request: &types.Request{
					Joins:  joinKindsSpec(kind),
					Groups: []*types.Group{{Type: types.GROUP_CATEGORY, Field: "region"}},
					Aggregations: []*types.Aggregation{
						{Field: "r_bonus", Label: "bonus"},
						{Type: types.AGG_NULL_COUNT, Field: "r_tier", Label: "unmatched"},
					},
				}},
				{Name: "s1", Request: &types.Request{
					Aggregations: []*types.Aggregation{{Type: types.AGG_SUM, Field: "unmatched", Label: "total_unmatched"}},
				}},
			},
		}
	}
	env, err := p.PredictChain(ctx, chain(types.JoinKindLeft))
	if err != nil || len(env.Errors) != 0 {
		t.Fatalf("predict-chain refused a left-join stage 0: %v %+v", err, env)
	}
	resp, err := p.ProcessChain(ctx, chain(types.JoinKindLeft))
	if err != nil {
		t.Fatalf("runtime refused what predict accepts: %v", err)
	}
	if got := resp.Final.Data; len(got) != 1 || got[0]["total_unmatched"] != float64(3) {
		t.Errorf("final = %v, want total_unmatched 3", got)
	}

	_, rerr := p.ProcessChain(ctx, chain(types.JoinKindAnti))
	if rerr == nil {
		t.Fatal("an anti-join stage 0 read a right field")
	}
	env, err = p.PredictChain(ctx, chain(types.JoinKindAnti))
	if err != nil {
		t.Fatal(err)
	}
	sameEntry(t, env, rerr)
}

// TestJoinKinds_Crosstab: a crosstab over a left / anti join crosstabs
// the kind's joined rows on the fused-enabled and fused-disabled engine
// alike (a join always runs the buffered crosstab), predict accepts it,
// and every unmatched left row reaches the cells and the grand total.
func TestJoinKinds_Crosstab(t *testing.T) {
	t.Parallel()

	fs := joinKindsFS(t)
	ctx := context.Background()
	crosstab := func(kind, cell string, agg types.AggregationType) *types.Request {
		return &types.Request{
			Cohort: &types.Cohort{Filename: joinKindsLeft},
			Joins:  joinKindsSpec(kind),
			Crosstab: &types.CrosstabSpec{
				Rows:    []*types.Group{{Type: types.GROUP_CATEGORY, Field: "region"}},
				Columns: []*types.Group{{Type: types.GROUP_CATEGORY, Field: "region"}},
				Cell:    &types.Aggregation{Type: agg, Field: cell, Label: "c"},
				Margins: types.CrosstabMargins{Grand: true},
				Shape:   types.CrosstabShapeMatrix,
			},
		}
	}
	for _, c := range []struct {
		name  string
		req   func() *types.Request
		grand float64
	}{
		{"left rows", func() *types.Request { return crosstab(types.JoinKindLeft, "score", types.AGG_COUNT) }, 6},
		{"left unmatched", func() *types.Request { return crosstab(types.JoinKindLeft, "r_bonus", types.AGG_NULL_COUNT) }, 3},
		{"anti rows", func() *types.Request { return crosstab(types.JoinKindAnti, "score", types.AGG_COUNT) }, 3},
	} {
		var matrices []string
		for _, disable := range []bool{false, true} {
			p := joinKindsPulse(t, fs, pulse.Options{DisableCrosstabFusion: disable})
			env, err := p.PredictEnvelope(ctx, c.req())
			if err != nil || len(env.Errors) != 0 || !env.Data.(*descriptor.PredictResult).Valid {
				t.Fatalf("%s: predict refused: %v %+v", c.name, err, env)
			}
			resp, err := p.Process(ctx, c.req())
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			if g := resp.Crosstab.Matrix.GrandTotal.Scalar(); g != c.grand {
				t.Errorf("%s (fusion disabled %v): grand total = %v, want %v", c.name, disable, g, c.grand)
			}
			b, _ := json.Marshal(resp.Crosstab)
			matrices = append(matrices, string(b))
		}
		if matrices[0] != matrices[1] {
			t.Errorf("%s: the two engines disagree:\n %s\n %s", c.name, matrices[0], matrices[1])
		}
	}
}

// TestJoinKinds_ComposeSlot: a Compose slot carrying a join is judged
// against the kind's joined schema by PredictCompose and Compose alike —
// a left-join slot reading a right field runs; an anti-join slot reading
// one is refused with the same entry on both sides.
func TestJoinKinds_ComposeSlot(t *testing.T) {
	t.Parallel()

	fs := joinKindsFS(t)
	p := joinKindsPulse(t, fs, pulse.Options{})
	ctx := context.Background()
	composed := func(kind string) *types.ComposedRequest {
		return &types.ComposedRequest{Requests: []*types.Request{{
			Label:        "joined",
			Cohort:       &types.Cohort{Filename: joinKindsLeft},
			Joins:        joinKindsSpec(kind),
			Aggregations: []*types.Aggregation{{Type: types.AGG_NULL_COUNT, Field: "r_bonus", Label: "unmatched"}},
		}}}
	}
	env, err := p.PredictCompose(ctx, composed(types.JoinKindLeft))
	if err != nil || len(env.Errors) != 0 {
		t.Fatalf("predict-compose refused a left-join slot: %v %+v", err, env)
	}
	resp, err := p.Compose(ctx, composed(types.JoinKindLeft))
	if err != nil {
		t.Fatalf("runtime refused what predict accepts: %v", err)
	}
	if got := resp.Responses[0].Data; len(got) != 1 || got[0]["unmatched"] != float64(3) {
		t.Errorf("slot data = %v, want unmatched 3", got)
	}

	_, rerr := p.Compose(ctx, composed(types.JoinKindAnti))
	if rerr == nil {
		t.Fatal("an anti-join slot read a right field")
	}
	env, err = p.PredictCompose(ctx, composed(types.JoinKindAnti))
	if err != nil {
		t.Fatal(err)
	}
	sameEntry(t, env, rerr)
}
