package service

import (
	"context"

	"github.com/frankbardon/pulse/descriptor"
	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	descx "github.com/frankbardon/pulse/internal/descriptor"
	encx "github.com/frankbardon/pulse/internal/encoding"
	"github.com/frankbardon/pulse/internal/limits"
	"github.com/frankbardon/pulse/internal/processing"
	"github.com/frankbardon/pulse/observe"
	"github.com/frankbardon/pulse/types"
)

// processWithJoin handles a Request whose Joins slot is non-empty.
// v1 supports exactly one join per Request, kind inner, left, anti or
// outer (the HashJoinIterator applies the kind; an outer join runs the
// buffered processor arm, encx.JoinBufferedReason). The right side is
// opened, fully decoded into a slice of Records, hashed by the
// join-key tuple, then the left side is streamed via a HashJoinIterator
// that emits joined records through the standard processor pipeline.
//
// Defer: multi-join chains, spill, parallel shards on
// the join leg. See skills/join-design.md for the v1
// scope envelope.
func (s *Service) processWithJoin(ctx context.Context, req *types.Request) (*types.Response, error) {
	// Strip Joins from the spec passed to the processor so the
	// processor's standard pipeline runs against the joined records
	// without re-triggering join logic. Defaults, zones, field
	// references and the limits pre-flight run on the joined schema
	// before the build side decodes a record (openJoinStream's
	// preflight hook).
	//
	// The clone deliberately SHARES req's *Aggregation pointers: the
	// defaults resolved below reach the caller's request, whose return
	// plan's precision-exact set the facade derives after the run
	// (TestReturn_PrecisionJoinedDefaultCount).
	clone := *req
	clone.Joins = nil
	clone.Cohort = nil
	var zones []descriptor.ResolvedZone
	join, joinedSchema, left, leftIter, err := s.openJoinStream(ctx, req, func(joined *encoding.Schema, lin descx.LimitInputs) (*types.Request, error) {
		s.applyDefaults(&clone, joined)
		z, err := s.resolveZones(&clone, joined)
		if err != nil {
			return nil, err
		}
		zones = z
		if err := s.checkFieldRefs(ctx, &clone, joined); err != nil {
			return nil, err
		}
		return &clone, s.limitsPreflight(&clone, joined, lin)
	})
	if err != nil {
		return nil, err
	}
	defer leftIter.Close()
	ei := execInfoFrom(ctx)
	ei.setPlan(observe.ArmJoin, 1, 0, 0)
	// Opening both sides and building the right side's hash table; the
	// processor laps the probe-side scan.
	ei.Lap(observe.PhaseOpen)

	proc := s.newProcessor(ctx, joinedSchema, req)
	// The clone runs Joins-stripped; the kind's streaming verdict reads
	// the spec here (an outer join runs buffered).
	proc.SetJoin(req.Joins[0])
	resp, err := proc.Process(ctx, s.zoned(&clone, zones), join)
	if err != nil {
		return nil, err
	}
	// A probe-side refusal (a corrupt categorical key code) ends the
	// stream early; it fails the run rather than truncating it.
	if err := join.Err(); err != nil {
		return nil, err
	}
	if resp.Metadata != nil {
		resp.Metadata.CohortFile = left.path
	}
	unionWarnings(resp, left.cohort)
	// Inject configured default label bindings against the joined output
	// schema before rendering. Defaults whose field was renamed by a
	// JoinSpec.As prefix simply do not match and are skipped.
	s.applyAutoLabels(&req.Labels, joinedSchema, s.autoLabelOccupied(req, joinedSchema), nil, req.Attributes)
	if err := s.buildAndApplyLabels(req, resp); err != nil {
		return nil, err
	}
	return resp, nil
}

// openJoinStream builds the joined row stream for a Request carrying
// exactly one JoinSpec: the right side is opened and fully decoded into
// a slice of Records, hashed by the join-key tuple, and the left side
// is wrapped in a HashJoinIterator. It is shared by processWithJoin and
// the crosstab arm (processCrosstabWithJoin) so both read the identical
// joined stream. The returned left scan iterator is the one the join
// wraps: the caller owns it (Close, and Err after draining) whenever
// err is nil.
//
// preflight is the host's own checks over the joined schema —
// defaults, zones, field references and the limits pre-flight, which
// reads the LimitInputs built here (the left header count and the
// right one MaxJoinBuildRows / MaxEstimatedMemory read). It runs after
// the join-key rule and the MaxJoinBuildRows check and BEFORE the build
// side decodes a record, so a refusal costs no record decode on either
// side. It returns the request it judged (the host's Joins-stripped,
// defaults-resolved clone) for the build-side memory backstop: once the
// right side is hashed, the most rows one key holds bounds the joined
// stream at left x that multiplicity (plus, for an outer join, a tail
// of at most the right count), and a set MaxEstimatedMemory that
// estimate exceeds is refused (descx.JoinFanOutRefusal) before the
// left side is probed — the pre-flight could only assume one match per
// left row.
//
// Process applied descx.JoinCountRefusal before either caller runs.
func (s *Service) openJoinStream(ctx context.Context, req *types.Request, preflight func(joined *encoding.Schema, lin descx.LimitInputs) (*types.Request, error)) (*processing.HashJoinIterator, *encoding.Schema, joinLeft, scanIterator, error) {
	spec := req.Joins[0]
	if spec == nil {
		return nil, nil, joinLeft{}, nil, errors.NewCodedError(errors.PROCESSING_CONFIG, "JoinSpec is required")
	}
	// The left side is the request's cohort — or its union, merged
	// into one archive-shaped cohort (openRequestCohort; leftPath ""),
	// which every left-side read below takes unchanged. A union is never
	// the right side: JoinSpec.Right names one cohort path.
	leftCohort, leftPath, err := s.openRequestCohort(ctx, req)
	if err != nil {
		return nil, nil, joinLeft{}, nil, err
	}
	rightCohort, err := s.Open(ctx, spec.Right)
	if err != nil {
		return nil, nil, joinLeft{}, nil, err
	}
	countReads(ctx, leftCohort)
	countReads(ctx, rightCohort)
	// Kind and OnPairs, before the right side is decoded: the one
	// join-key rule predict and the validators call
	// (internal/encoding.JoinKeysRefusals). A located refusal, like the
	// join-count rule: Compose adds details.request, a chain
	// details.stage.
	if err := encx.JoinKeysRefusal(leftCohort.Schema(), rightCohort.Schema(), spec); err != nil {
		return nil, nil, joinLeft{}, nil, markLocated(err)
	}

	// MaxJoinBuildRows, before the build decodes a record: the right
	// side is decoded unfiltered, so its header-only count is the exact
	// build size — the figure predict grades certain
	// (descx joinBuildLimitFinding). A located refusal, like the
	// join-key rule.
	l := s.Limits()
	buildBounded := !limits.IsUnlimited(l.MaxJoinBuildRows)
	rightRows := int64(-1)
	if buildBounded || s.memoryBounded() {
		n, err := joinBuildCount(ctx, s, spec.Right)
		if err != nil {
			return nil, nil, joinLeft{}, nil, err
		}
		rightRows = int64(n)
	}
	if buildBounded {
		if lerr := limits.CheckJoinBuildRows(l, rightRows); lerr != nil {
			return nil, nil, joinLeft{}, nil, markLocated(lerr)
		}
	}

	// The host's checks over the joined schema — defaults, zones, field
	// references and the limits pre-flight (MaxEstimatedMemory reads
	// the left header count and the right one above) — before the
	// build decodes a record.
	joined, err := processing.JoinedSchema(leftCohort.Schema(), rightCohort.Schema(), spec)
	if err != nil {
		return nil, nil, joinLeft{}, nil, err
	}
	lin, err := s.limitInputs(ctx, leftCohort, leftPath)
	if err != nil {
		return nil, nil, joinLeft{}, nil, err
	}
	lin.Join, lin.JoinRightRows, lin.JoinSpec = true, rightRows, spec
	judged, err := preflight(joined, lin)
	if err != nil {
		return nil, nil, joinLeft{}, nil, err
	}

	// Materialise the right side as a slice. v1 does not spill; the
	// memory cost is O(right_record_count × per_record_state). Tests
	// and skills call this out.
	rightIter := s.newScanIter(rightCohort, spec.Right)
	defer rightIter.Close()
	var rightRecords []*processing.Record
	poll := processing.NewCtxPoller(ctx)
	for rightIter.Next() {
		// The caller's ctx error, unchanged, every
		// processing.CtxPollInterval build rows.
		if err := poll.Poll(); err != nil {
			return nil, nil, joinLeft{}, nil, err
		}
		// Backstop for a header miscount: refuse as soon as the decode
		// passes the limit, before the slice grows further.
		if buildBounded {
			if lerr := limits.CheckJoinBuildRows(l, int64(len(rightRecords))+1); lerr != nil {
				return nil, nil, joinLeft{}, nil, markLocated(lerr)
			}
		}
		// Copy values so the slice survives iterator reuse.
		src := rightIter.Record()
		values := make(map[string]float64, len(src.Schema().Fields))
		nulls := make(map[string]bool)
		wide := make(map[string]any)
		for _, f := range src.Schema().Fields {
			if v, ok := src.NumericValue(f.Name); ok {
				values[f.Name] = v
			}
			if w, ok := src.WideValue(f.Name); ok {
				wide[f.Name] = w
			}
		}
		rec := processing.NewRecordWithWide(src.Schema(), values, nulls, wide)
		// A u64 value's exact word survives the copy: the float64 echo
		// above loses every bit past 2^53 (#427).
		for _, f := range src.Schema().Fields {
			if f.Type != encoding.FieldTypeU64 {
				continue
			}
			if u, ok := src.Uint64Value(f.Name); ok {
				rec.SetExactU64(f.Name, u)
			}
		}
		rightRecords = append(rightRecords, rec)
	}
	if rightIter.Err() != nil {
		return nil, nil, joinLeft{}, nil, rightIter.Err()
	}

	leftIter := s.newScanIter(leftCohort, leftPath)
	join, joinedSchema, err := processing.NewHashJoinIterator(leftIter, rightRecords, leftCohort.Schema(), rightCohort.Schema(), spec)
	if err != nil {
		_ = leftIter.Close()
		return nil, nil, joinLeft{}, nil, err
	}
	// The build-side memory backstop: the hash is built, no left row is
	// probed yet. Unlimited (the default) skips it — byte-identical.
	if cerr := descx.JoinFanOutRefusal(judged, joined, s.instance, l, lin, int64(join.MaxMatches())); cerr != nil {
		_ = leftIter.Close()
		return nil, nil, joinLeft{}, nil, markLocated(cerr)
	}
	return join, joinedSchema, joinLeft{path: leftPath, cohort: leftCohort}, leftIter, nil
}

// joinLeft is a join's opened left side: the path its response names
// ("" for a union) and the cohort (a union's carries the merge's
// divergences, lifted onto the response by unionWarnings).
type joinLeft struct {
	path   string
	cohort *Cohort
}

// joinBuildCount is the header-only right-side record count the join
// build pre-flight reads (Service.CountRecords — never
// Cohort.RecordCount, which reads the whole file). A variable so a test
// can feed a miscount and prove the in-loop backstop.
var joinBuildCount = func(ctx context.Context, s *Service, path string) (uint64, error) {
	return s.CountRecords(ctx, path)
}
