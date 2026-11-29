package processing

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strconv"

	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/model"
	"github.com/frankbardon/pulse/internal/slotfail"
	"github.com/frankbardon/pulse/internal/vectors"
	"github.com/frankbardon/pulse/internal/weighting"
	"github.com/frankbardon/pulse/linalg"
	"github.com/frankbardon/pulse/types"
)

// matrix.go is the engine half of Request.Matrices: one matrixSlot per
// spec, the analogue of the per-aggregation onlineEntry. A slot folds
// every filter-passing row into per-merge-block linalg.CoMoment
// partials (BlockCoMoments) keyed by the row's ABSOLUTE record position,
// and finalizes through the one fixed merge tree — so the matrix is a
// function of the filtered rows alone, whatever path (streaming or
// buffered) or worker count delivered them. The slot is a BlockMerger;
// the parallel reducers hold a partition's slots as MatrixSlots and
// merge them by absorbing blocks.
//
// The members, their order and the decoded params come from
// internal/vectors.ResolveMatrices — the resolver the field-reference
// pass (runtime and predict) already ran, so a request reaching here
// resolves.

// matrixSlot is the running state of one Request.Matrices spec.
type matrixSlot struct {
	plan   vectors.Matrix
	weight *types.WeightSpec
	state  *BlockCoMoments
	// cols are the folded fields (plan.Columns(): the members, then
	// any MAT_PARTIAL_CORRELATION control outside them), the co-moment
	// axis.
	cols []string
	x    []float64
	// fill reads cols off a record (the shared member fill: a native
	// vector's element members read the vector in place).
	fill memberFill
	// rows is a BUFFERED slot's admitted rows (the plan is not
	// Streamable: a finalizer that needs the whole row set, e.g. a
	// rank method); nil on a co-moment slot. A buffered slot still
	// folds its co-moments, which carry the floor counts and the
	// data-quality warnings, so both kinds render them alike. Rows do
	// not merge: a buffered spec is never Mergeable, so the merge gate
	// keeps its request serial.
	rows *matrixRows
	// dropped counts the filter-passing rows listwise deletion dropped
	// (a null member). An integer, summed across partitions at Merge,
	// so it is worker-invariant like the blocks. Always 0 under
	// pairwise.
	dropped int64
	// allNull counts the filter-passing rows whose every member is
	// null — the rows pairwise admits nowhere (its n_null). Summed at
	// Merge like dropped.
	allNull int64
	// compute is the run's plan: which result sub-parts and whether
	// the Components entry finalize renders (result).
	compute ComputePlan
	// dist is a MAT_DISTANCE slot's between-grouper state (one
	// co-moment set per bucket); nil on every other type. Its base
	// state (state) then folds every BUCKETED row once.
	dist *distanceState
	// extOp is an extension MAT_* slot's finalizer (shared by every
	// bucket of a grouped run; matrix_extension.go); nil on a built-in.
	// extComponents reports a declared ComponentSchema with keys.
	extOp         MatrixOpFinalizer
	extComponents bool
	// bound is a params.fit slot's prebuilt state (the bound vector
	// fit rebuilt in cols order, bindMatrixFit): the slot folds no row
	// and emits from it; nil folds the filtered rows.
	bound *fittedState
	// fitFailed is the per-slot error of a params.fit slot whose vector
	// fit failed on its data (bindMatrixFit; nil otherwise): the slot
	// folds no row and fails alone with it (slotResult).
	fitFailed *types.SlotError
	// capture receives the slot's closed listwise state when it is a
	// Compose vector fit request's battery (nil otherwise).
	capture *model.VectorCapture
	// semGroups is a grouped MAT_SEM slot's per-level state
	// (params.group; matrix_sem_group.go); nil otherwise. Its base
	// state (state) then folds every grouped row once.
	semGroups *semGroupState
	// ctx is the run's context on the buffered path (bindMatrixContext;
	// nil elsewhere): a finalizer that loops — MAT_SEM's bootstrap —
	// reads it between iterations.
	ctx context.Context
	// semSeedSpec is a bootstrapped MAT_SEM slot's wire form for the
	// rng_seed 0 derivation (semSeedSpec); nil on every other slot.
	semSeedSpec []byte
}

// bindMatrixContext hands ctx to every slot (the buffered path's
// finalizers read it).
func bindMatrixContext(slots []*matrixSlot, ctx context.Context) {
	for _, s := range slots {
		s.ctx = ctx
	}
}

var _ BlockMerger = (*matrixSlot)(nil)

// buildMatrixSlots resolves req.Matrices against the processor's
// schema and returns one fresh slot per spec (nil when there is none,
// or when the processor's plan accumulates no matrix). req is the
// STAMPED request: each spec's `weight` is its resolved weight. A type
// the instance hides is an unknown type.
func (p *Processor) buildMatrixSlots(req *types.Request) ([]*matrixSlot, error) {
	return buildMatrixSlotsWith(req, p.schema, p.exts, p.compute, p.models)
}

// buildMatrixSlotsFor is buildMatrixSlots over an explicit schema,
// registry and plan with no bound models.
func buildMatrixSlotsFor(req *types.Request, schema *encoding.Schema, exts *ExtensionRegistry, compute ComputePlan) ([]*matrixSlot, error) {
	return buildMatrixSlotsWith(req, schema, exts, compute, nil)
}

// buildMatrixSlotsWith is buildMatrixSlots over an explicit schema,
// registry, plan and bound models (a params.fit slot binds its vector
// fit there; a Compose vector fit request's set carries the capture) —
// shared by the Processor and the parallel reducers (BuildMatrixSlots).
func buildMatrixSlotsWith(req *types.Request, schema *encoding.Schema, exts *ExtensionRegistry, compute ComputePlan, models *model.Set) ([]*matrixSlot, error) {
	set, err := resolveMatrixPlans(req, schema, exts, compute, models)
	if err != nil || set == nil {
		return nil, err
	}
	set.models = models
	return set.fresh()
}

// matrixPlanSet is a request's resolved Request.Matrices specs: the
// plan and the stamped weight per spec, in spec order. Resolved once
// per run; fresh() mints zero-state slots from it (once for an
// ungrouped run, once per bucket for a grouped one).
type matrixPlanSet struct {
	plans   []vectors.Matrix
	weights []*types.WeightSpec
	compute ComputePlan
	// schema and exts build a MAT_DISTANCE slot's between grouper.
	schema *encoding.Schema
	exts   *ExtensionRegistry
	// extOps / extComponents are the extension plans' finalizers and
	// component declarations, index-aligned with plans (nil when the
	// request names no extension operator; buildMatrixOps).
	extOps        []MatrixOpFinalizer
	extComponents []bool
	// models are the run's bound models: a params.fit plan binds its
	// vector fit (bindMatrixFit) and a Compose vector fit request's set
	// carries the capture. Nil binds nothing.
	models *model.Set
	// ctx is the buffered run's context, handed to every slot fresh()
	// mints (nil: none).
	ctx context.Context
	// semSeeds are the bootstrapped MAT_SEM plans' seed wire forms
	// (semSeedSpec), index-aligned with plans; nil entries elsewhere.
	semSeeds [][]byte
}

// resolveMatrixPlans resolves req.Matrices against schema (nil when
// there is no spec). req is the STAMPED request. A type the instance
// hides is an unknown type. A plan that accumulates no matrix (the
// `matrices` slot and components.matrices both excluded) resolves to
// nil too: no slot is minted, so no record is ever folded — the
// request-derived Request.Vectors warnings are raised elsewhere and
// stay. models are the run's bound models: the windows-first decision a
// window-label member reads (vectors.ResolveMatricesWith's catalog).
func resolveMatrixPlans(req *types.Request, schema *encoding.Schema, exts *ExtensionRegistry, compute ComputePlan, models *model.Set) (*matrixPlanSet, error) {
	if req == nil || len(req.Matrices) == 0 || !compute.AccumulatesMatrices() {
		return nil, nil
	}
	// Every built-in type the instance offers resolves, streamable or
	// not: a buffered spec (vectors.Matrix.Streamable false) gets a row
	// buffer, never an unknown_type refusal. An offered extension
	// operator resolves through its registration (declared tier,
	// opaque params, Accepts).
	plans, verr := vectors.ResolveMatricesWith(req, schema, exts.Classifier(catalogOf(models)), vectors.MatrixResolve{
		Known: func(t types.MatrixType) bool {
			return slices.Contains(types.AllMatrixTypes(), t) && !exts.isHidden(string(t))
		},
		Route: func(t types.GroupType) types.GroupType {
			if exts.isHidden(string(t)) {
				return ""
			}
			return t
		},
		BetweenExt: func(name string) bool {
			// A registered extension grouper is a MAT_DISTANCE between
			// like a built-in (ResolveGroups' ext).
			_, ok := exts.LookupGrouper(types.GroupType(name))
			return ok
		},
		Extension: exts.matrixExtension,
		// An unknown type's suggestion, over predict's list.
		Candidates: exts.Candidates,
		// A MAT_SEM params surface the instance hides resolves as never
		// existing (predict reads the same instance: resolveMatricesFor).
		Hidden: exts.isHidden,
	})
	if verr != nil {
		return nil, verr
	}
	set := &matrixPlanSet{plans: plans, weights: make([]*types.WeightSpec, len(plans)), compute: compute, schema: schema, exts: exts}
	for i := range plans {
		set.weights[i] = req.Matrices[i].Weight.Spec()
		if plans[i].Type == types.MAT_SEM && plans[i].SEM.Bootstrap() {
			if set.semSeeds == nil {
				set.semSeeds = make([][]byte, len(plans))
			}
			set.semSeeds[i] = semSeedSpec(req.Matrices[i])
		}
	}
	if err := set.buildMatrixOps(req); err != nil {
		return nil, err
	}
	return set, nil
}

// fresh returns one zero-state slot per spec, in spec order, counting
// each as a matrix accumulator (WorkStats.MatrixAccumulators).
func (s *matrixPlanSet) fresh() ([]*matrixSlot, error) {
	slots := make([]*matrixSlot, len(s.plans))
	for i, plan := range s.plans {
		mode := linalg.Listwise
		if plan.Pairwise {
			mode = linalg.Pairwise
		}
		cols := plan.Columns()
		st, err := NewBlockCoMoments(len(cols), mode)
		if err != nil {
			return nil, err
		}
		slots[i] = &matrixSlot{
			plan:    plan,
			weight:  s.weights[i],
			state:   st,
			cols:    cols,
			x:       make([]float64, len(cols)),
			fill:    memberFillOf(cols, s.schema),
			compute: s.compute.ForMatrix(plan),
		}
		if s.extOps != nil {
			slots[i].extOp, slots[i].extComponents = s.extOps[i], s.extComponents[i]
		}
		slots[i].capture = s.models.Capture()
		slots[i].ctx = s.ctx
		if s.semSeeds != nil {
			slots[i].semSeedSpec = s.semSeeds[i]
		}
		if plan.Fit != "" {
			if err := slots[i].bindMatrixFit(s.models); err != nil {
				return nil, err
			}
		}
		switch {
		case plan.Type == types.MAT_DISTANCE:
			// The between grouper keys (or keeps) the rows; the slot
			// keeps no member-row buffer of its own.
			if slots[i].dist, err = newDistanceState(plan, s.weights[i], s.schema, s.exts); err != nil {
				return nil, err
			}
		case plan.Type == types.MAT_SEM && plan.SEM.Grouped():
			// A bootstrapped grouped fit (buffered) keeps each level's
			// rows beside its co-moments, for the within-group draws.
			slots[i].semGroups = newSEMGroupState(plan, s.schema)
		case !plan.Streamable:
			slots[i].rows = newMatrixRows(len(cols), plan.Pairwise)
		}
		workMatrixAccumulators.Add(1)
	}
	return slots, nil
}

// UpdateRow folds one filter-passing record. A null member is NaN
// (missing: listwise skips the row and counts it dropped, pairwise
// skips it per pair); on a weighted slot an invalid row
// weight (null, NaN / ±Inf, negative, fractional under frequency) is
// handed to the co-moment as NaN, which counts it in n_weight_invalid
// and skips the row. A weight of 0 is valid: the row counts toward n
// and adds no mass. The field argument is ignored (BlockMerger shape).
func (m *matrixSlot) UpdateRow(r *Record, _ string) error {
	if m.bound != nil || m.fitFailed != nil {
		// A bound fit is already folded, a failed one has no state: no
		// row is read.
		return nil
	}
	if m.dist != nil {
		return m.dist.update(m, r)
	}
	if m.semGroups != nil {
		return m.semGroups.update(m, r)
	}
	w, err := m.readRow(r)
	if err != nil {
		return err
	}
	if m.rows != nil {
		m.rows.add(m.x, w)
	}
	return m.state.Add(r, m.x, w)
}

// readRow reads r's members into m.x (a null member NaN; MAT_RELIABILITY
// scored and keyed), counts the row dropped / all-null, and returns its
// weight: 1 unweighted, NaN when the row weight is invalid.
func (m *matrixSlot) readRow(r *Record) (float64, error) {
	null, all := false, true
	m.fill.fill(r, m.x, nil)
	for _, v := range m.x {
		isNaN := math.IsNaN(v)
		null = null || isNaN
		all = all && isNaN
	}
	if m.plan.HasScale {
		if err := m.scoreReliability(); err != nil {
			return 0, err
		}
	}
	if null && !m.plan.Pairwise {
		m.dropped++
	}
	if all && len(m.x) > 0 {
		m.allNull++
	}
	w := 1.0
	if m.weight != nil {
		wv, reason := readWeight(r, m.weight)
		if reason != weighting.Valid {
			wv = math.NaN()
		}
		w = wv
	}
	return w, nil
}

// scoreReliability applies MAT_RELIABILITY's declared scale range to
// the row in m.x: every present member must lie in [scale_min,
// scale_max] — a value outside it is PROCESSING_CONFIG (never clamped:
// a reversal of an out-of-range value would be silently wrong) — and
// each reverse-keyed member is flipped x' = min + max − x before the
// fold, so the co-moment (and every merge) sees the keyed battery. The
// range check and the flip are the shared vectors.ScaleKey
// ATTR_SCALE_SCORE also reads — which, unlike this slot, scores an
// out-of-range value as missing instead of refusing the run.
func (m *matrixSlot) scoreReliability() error {
	key := m.plan.ScaleKey()
	if i := key.FirstOutOfRange(m.x); i >= 0 {
		lo, hi, v := key.Lo, key.Hi, m.x[i]
		return errors.NewCodedErrorWithDetails(errors.PROCESSING_CONFIG,
			"matrix "+m.plan.Name+": item "+m.cols[i]+" holds "+strconv.FormatFloat(v, 'g', -1, 64)+
				", outside the declared scale range ["+strconv.FormatFloat(lo, 'g', -1, 64)+", "+strconv.FormatFloat(hi, 'g', -1, 64)+"]; fix params.scale_min / scale_max or the data (values are never clamped)",
			map[string]any{"matrix": m.plan.Name, "field": m.cols[i], "value": v, "scale_min": lo, "scale_max": hi})
	}
	key.ApplyReverse(m.x)
	return nil
}

// Finalize satisfies OnlineAggregator for the BlockMerger opt-in; a
// matrix slot has no scalar, its figure is result().
func (m *matrixSlot) Finalize() (float64, error) { return math.NaN(), nil }

// BlockMoments returns the slot's per-block state.
func (m *matrixSlot) BlockMoments() *BlockCoMoments { return m.state }

// result combines the blocks through the fixed tree and renders what
// the slot's plan computes: the operator's MatrixResult under
// MatricesSlot (zero otherwise) — its auxiliary / scalars / vectors
// sub-parts each only under their own flag — and its
// Response.Components.Matrices entry under Matrices (nil otherwise).
// A skipped sub-part is never built: absent on the wire, zero in Go.
func (m *matrixSlot) result() (types.MatrixResult, *types.MatrixComponents, error) {
	if m.dist != nil {
		if err := m.dist.prepare(m); err != nil {
			return types.MatrixResult{}, nil, err
		}
	}
	cm, err := m.merged()
	if err != nil {
		return types.MatrixResult{}, nil, err
	}
	if err := m.offerCapture(cm); err != nil {
		return types.MatrixResult{}, nil, err
	}
	var res types.MatrixResult
	var op map[string]any
	if m.compute.MatricesSlot {
		if res, op, err = m.render(cm); err != nil {
			return types.MatrixResult{}, nil, err
		}
	}
	if !m.compute.Matrices {
		return res, nil, nil
	}
	if !m.compute.MatricesSlot && (finalizerComponents[m.plan.Type] || m.extComponents) {
		// Components kept, the slot skipped: the operator keys still
		// need the finalizer (its result parts are all off in the
		// plan, so none is built).
		out, ferr := m.finalize(cm, false)
		if ferr != nil {
			return types.MatrixResult{}, nil, ferr
		}
		op = out.Operator
	}
	c := m.components(cm)
	if len(op) > 0 {
		if c.Operator == nil {
			c.Operator = make(map[string]any, len(op))
		}
		for k, v := range op {
			c.Operator[k] = v
		}
	}
	return res, c, nil
}

// slotResult is result with the per-slot rule applied: a
// data-dependent refusal (slotfail.MatrixCodes — a singular or non-PSD
// matrix, too few rows, …) fails this slot alone, as a result carrying
// the error (its Name and Type, no matrix) and no Components entry; any
// other error is returned and fails the run. A params.fit slot whose
// vector fit failed on its data fails alone the same way, with the
// fit's own code plus details.fit (model.FailedFitSlotError).
func (m *matrixSlot) slotResult() (types.MatrixResult, *types.MatrixComponents, error) {
	if m.fitFailed != nil {
		return types.MatrixResult{Name: m.plan.Name, Type: m.plan.Type, Error: m.fitFailed}, nil, nil
	}
	res, c, err := m.result()
	if err == nil && m.plan.Encoding == types.MatrixEncodingRecords && m.compute.MatricesSlot {
		if se := recordsEncode(&res); se != nil {
			return types.MatrixResult{Name: m.plan.Name, Type: m.plan.Type, Error: se}, nil, nil
		}
	}
	if err == nil {
		return res, c, nil
	}
	se, ok := slotfail.From(slotfail.KindMatrices, err)
	if !ok {
		return types.MatrixResult{}, nil, err
	}
	return types.MatrixResult{Name: m.plan.Name, Type: m.plan.Type, Error: se}, nil, nil
}

// merged is the state the slot emits from: the bound fit's co-moment
// (a fresh copy per call, so no finalizer can disturb the binding) or
// the fixed merge tree over the folded blocks — z-scored once here,
// after the tree, when the slot's vector sets standardize
// (standardizeCoMoment), so every path emits the same bits.
func (m *matrixSlot) merged() (*linalg.CoMoment, error) {
	var cm *linalg.CoMoment
	if m.bound != nil {
		cm = m.bound.co.Clone()
	} else {
		var err error
		if cm, err = m.state.Tree(); err != nil {
			return nil, err
		}
	}
	if m.plan.Members.Standardize == "" {
		return cm, nil
	}
	return standardizeCoMoment(cm, len(m.plan.Members.Members))
}

// bindMatrixFit binds the slot's params.fit: the named vector fit
// (model.Set.LookupVector — PULSE_MODEL_UNKNOWN / _KIND_MISMATCH,
// details.matrix), aligned to the slot's column labels by label
// (plan.FitLabels; PULSE_VECTOR_REFERENCE_MISMATCH labels_differ) and
// rebuilt in column order — every figure copied, none recomputed. The
// fit's own weight basis governs the result (the slot's weight is
// replaced by the basis's kind), as for a fitted attribute. A failed
// vector fit binds no state: the slot fails alone (fitFailed).
func (m *matrixSlot) bindMatrixFit(models *model.Set) error {
	if se, failed := models.FailedOfKind(m.plan.Fit, types.FitKindVector); failed {
		m.fitFailed = model.FailedFitSlotError(m.plan.Fit, se)
		m.fitFailed.Details["matrix"] = m.plan.Name
		return nil
	}
	vf, err := models.LookupVector(m.plan.Fit)
	if err != nil {
		if ce, ok := err.(*errors.CodedError); ok {
			ce.Details["matrix"] = m.plan.Name
			ce.Message = "matrix " + m.plan.Name + ": " + ce.Message
		}
		return err
	}
	perm, err := labelPermutationAt("matrix", m.plan.Name, vf, m.plan.FitLabels())
	if err != nil {
		return err
	}
	st, err := fittedStateFromVector(vf, perm)
	if err != nil {
		return err
	}
	m.bound = &st
	m.weight = basisWeightSpec(st.basis)
	return nil
}

// basisWeightSpec is the weight spec whose basis is b (nil unweighted):
// a bound slot's figures follow its fit's basis, never a row weight.
func basisWeightSpec(b weighting.Basis) *types.WeightSpec {
	switch b {
	case weighting.Frequency:
		return &types.WeightSpec{Kind: types.WeightKindFrequency}
	case weighting.Probability:
		return &types.WeightSpec{Kind: types.WeightKindProbability}
	}
	return nil
}

// offerCapture hands a Compose vector fit request's battery state (cm,
// listwise) to the fit pre-pass, under the slot's fit labels.
func (m *matrixSlot) offerCapture(cm *linalg.CoMoment) error {
	if m.capture == nil || m.plan.Type == types.MAT_SEM {
		// A MAT_SEM battery binds a SEM fit (its finalizer offers it).
		return nil
	}
	vf, err := newFittedState(cm, weighting.BasisOf(m.weight)).vectorFit("", m.plan.FitLabels(), m.cols)
	if err != nil {
		return err
	}
	vf.Operator = string(m.plan.Type)
	m.capture.Offer(vf)
	return nil
}

// render is the slot's MatrixResult off the merged state cm: the
// operator's finalizer (matrixFinalizers) builds every part, and render
// assembles them. A finalizer's error — a coded refusal such as
// PULSE_MATRIX_SINGULAR — is returned as is. A part the run's plan
// skips is dropped even if a finalizer built it, so the plan, not the
// operator, decides what is on the wire.
func (m *matrixSlot) render(cm *linalg.CoMoment) (types.MatrixResult, map[string]any, error) {
	workMatrixResultBuilds.Add(1)
	out, err := m.finalize(cm, true)
	if err != nil {
		return types.MatrixResult{}, nil, err
	}
	if out.Primary == nil {
		return types.MatrixResult{}, nil, errors.NewCodedErrorWithDetails(errors.PROCESSING_INTERNAL,
			"matrix finalizer returned no primary matrix", map[string]any{"type": string(m.plan.Type)})
	}
	res := types.MatrixResult{
		Name:     m.plan.Name,
		Type:     m.plan.Type,
		Primary:  out.Primary,
		Warnings: out.Warnings,
	}
	if m.compute.MatrixScalars && out.Scalars != nil {
		workMatrixScalarBuilds.Add(1)
		res.Scalars = out.Scalars
	}
	if m.compute.MatrixAuxiliary && out.Auxiliary != nil {
		workMatrixAuxiliaryBuilds.Add(1)
		res.Auxiliary = out.Auxiliary
	}
	if m.compute.MatrixVectors && out.Vectors != nil {
		workMatrixVectorBuilds.Add(1)
		res.Vectors = out.Vectors
	}
	return res, out.Operator, nil
}

// finalize runs the slot's operator over the merged state cm: the
// built-in finalizer (matrixFinalizers), else the extension operator's
// (finalizeExtension) — built-in first, so an extension never shadows
// one (names cannot collide: pulse.New refuses it). want is false on a
// components-only run (every result part off).
func (m *matrixSlot) finalize(cm *linalg.CoMoment, want bool) (matrixOutput, error) {
	if fin, ok := matrixFinalizers[m.plan.Type]; ok {
		return fin(&matrixFinalizeInput{CM: cm, Rows: m.rows, slot: m})
	}
	if m.extOp != nil {
		return m.finalizeExtension(cm, want)
	}
	return matrixOutput{}, errors.NewCodedErrorWithDetails(errors.PROCESSING_INTERNAL,
		"matrix operator has no finalizer", map[string]any{"type": string(m.plan.Type)})
}

// components renders the slot's Response.Components.Matrices entry off
// the merged state cm and the integer row tallies — every input is
// worker-invariant, so the entry is too.
func (m *matrixSlot) components(cm *linalg.CoMoment) *types.MatrixComponents {
	workMatrixComponentBuilds.Add(1)
	c := &types.MatrixComponents{
		Name:             m.plan.Name,
		Type:             m.plan.Type,
		N:                int(cm.N()),
		NListwiseDropped: int(m.dropped),
	}
	if m.plan.Pairwise {
		c.NNull = int(m.allNull)
		p := len(m.cols)
		if p > 0 {
			lo, hi := cm.PairN(0, 0), cm.PairN(0, 0)
			for i := 0; i < p; i++ {
				for j := i; j < p; j++ {
					n := cm.PairN(i, j)
					lo, hi = min(lo, n), max(hi, n)
				}
			}
			minN, maxN := int(lo), int(hi)
			c.MinPairN, c.MaxPairN = &minN, &maxN
		}
	} else {
		c.NNull = int(m.dropped)
	}
	if m.weight != nil {
		sw, inv := cm.W(), int(cm.NWeightInvalid())
		c.SumWeights, c.NWeightInvalid = &sw, &inv
		if m.weight.EffectiveKind() == types.WeightKindProbability {
			neff := cm.NEff()
			c.NEff = &neff
		}
	}
	if m.plan.Type == types.MAT_COVARIANCE {
		c.Operator = map[string]any{"ddof": m.plan.DDOF}
	}
	if m.dist != nil {
		m.distanceComponents(c)
	}
	return c
}

// matrixFinalizers is the built-in MAT_* registry: one finalizer per
// types.AllMatrixTypes() entry. An extension MAT_* operator's finalizer
// rides its slot instead (matrixSlot.extOp, matrix_extension.go).
// The contract is matrixFinalizer (matrix_finalize.go).
var matrixFinalizers = map[types.MatrixType]matrixFinalizer{
	types.MAT_COVARIANCE:          finalizeCovariance,
	types.MAT_CORRELATION:         finalizeCorrelation,
	types.MAT_PARTIAL_CORRELATION: finalizePartialCorrelation,
	types.MAT_RELIABILITY:         finalizeReliability,
	types.MAT_PCA:                 finalizePCA,
	types.MAT_COLLINEARITY:        finalizeCollinearity,
	types.MAT_FACTOR:              finalizeFactor,
	types.MAT_DISTANCE:            finalizeDistance,
	types.MAT_SEM:                 finalizeSEM,
}

// finalizeCovariance is MAT_COVARIANCE: M2 / (W − ddof), NaN where
// W − ddof ≤ 0 or a member has no mass, with the shared co-moment
// outputs (coMomentOutput).
func finalizeCovariance(in *matrixFinalizeInput) (matrixOutput, error) {
	return in.coMomentOutput(in.CM.Cov(in.Plan().DDOF)), nil
}

// finalizeCorrelation is MAT_CORRELATION. Under params.inference the
// primary's per-pair p-values and Fisher-z intervals join the
// auxiliaries (pearsonInference / rankInference, matrix_inference.go,
// matrix_rank_inference.go).
// C_ij / √(M2_ii·M2_jj) clamped to [−1, 1] — CoMoment.Corr, whose
// one-root form is TEST_PEARSON_R's arithmetic. A member with zero
// spread (constant, a single massed row, no rows) has no defined
// correlation: its whole row and column, diagonal included, are NaN.
// A rank method (params.method "spearman" / "kendall") reads the
// buffered rows instead (rankCorrelation, matrix_rank.go); every other
// output — warnings, determinant, auxiliary.n, top_pairs — is the
// shared co-moment set over that primary.
func finalizeCorrelation(in *matrixFinalizeInput) (matrixOutput, error) {
	if vectors.IsRankMethod(in.Plan().Method) {
		infer := in.Plan().Inference && in.WantAuxiliary()
		r, pv, err := rankCorrelation(in, infer)
		if err != nil {
			return matrixOutput{}, err
		}
		out := in.coMomentOutput(r)
		if infer {
			aux, warns := in.rankInference(r, pv)
			out.addAuxiliary(aux)
			out.Warnings = append(out.Warnings, warns...)
		}
		return out, nil
	}
	r := in.CM.Corr()
	out := in.coMomentOutput(r)
	if in.Plan().Inference && in.WantAuxiliary() {
		aux, warns := in.pearsonInference(r)
		out.addAuxiliary(aux)
		out.Warnings = append(out.Warnings, warns...)
	}
	return out, nil
}

// addAuxiliary merges aux into the output's auxiliary matrices.
func (o *matrixOutput) addAuxiliary(aux map[string]*types.MatrixValues) {
	if len(aux) == 0 {
		return
	}
	if o.Auxiliary == nil {
		o.Auxiliary = make(map[string]*types.MatrixValues, len(aux))
	}
	for k, v := range aux {
		o.Auxiliary[k] = v
	}
}

// values renders a square symmetric matrix over the slot's OUTPUT
// axis (plan.OutputMembers: every member, or a
// MAT_PARTIAL_CORRELATION's non-control members) in its encoding: full
// rows, or the upper triangle (row r from column r). at reads cell
// (r, c) in output-axis coordinates.
func (m *matrixSlot) values(at func(r, c int) float64) *types.MatrixValues {
	members, labels := m.plan.OutputMembers()
	p := len(members)
	out := &types.MatrixValues{
		Kind:       types.MatrixKindSquareSymmetric,
		Encoding:   m.plan.Encoding,
		RowKeys:    members,
		ColumnKeys: append([]string(nil), members...),
		Values:     make([][]float64, p),
	}
	if m.plan.ExplicitLabels {
		out.Labels = labels
	}
	for r := 0; r < p; r++ {
		start := 0
		if m.plan.Encoding == types.MatrixEncodingUpper {
			start = r
		}
		row := make([]float64, 0, p-start)
		for c := start; c < p; c++ {
			row = append(row, at(r, c))
		}
		out.Values[r] = row
	}
	return out
}

// topPairs is MAT_CORRELATION's params.summary.top_pairs: the k
// off-diagonal pairs of r with the largest |r|. Candidates are taken in
// (row, col) axis order over the strict upper triangle and stably
// sorted by |r| descending, so equal |r| keep axis order — the ranking
// is a function of the (worker-invariant) matrix bits alone. A pair
// whose r is undefined (NaN) is not a candidate; k past the candidate
// count lists them all. pairN gives each pair's n (CoMoment.PairN: its
// own N under pairwise, the listwise N otherwise).
func topPairs(r *linalg.Sym, pairN func(i, j int) int64, members []string, k int) []types.MatrixPair {
	p := len(members)
	out := make([]types.MatrixPair, 0, p*(p-1)/2)
	for i := 0; i < p; i++ {
		for j := i + 1; j < p; j++ {
			v := r.At(i, j)
			if math.IsNaN(v) {
				continue
			}
			out = append(out, types.MatrixPair{Row: members[i], Col: members[j], R: v, N: int(pairN(i, j))})
		}
	}
	slices.SortStableFunc(out, func(a, b types.MatrixPair) int {
		return cmp.Compare(math.Abs(b.R), math.Abs(a.R))
	})
	if k < len(out) {
		out = out[:k:k]
	}
	return out
}

// determinantSPD is det(s) through the reference Cholesky (FMA-free,
// arch-independent): the product of the squared pivots, NaN when s is
// not positive definite or carries an undefined cell.
func determinantSPD(s *linalg.Sym) float64 {
	l, err := linalg.Cholesky(s)
	if err != nil {
		return math.NaN()
	}
	det := 1.0
	for i := 0; i < s.N(); i++ {
		d := l.At(i, i)
		det = float64(det*d) * d
	}
	return det
}

// finalizeMatrixSlots renders, in spec order, every slot's result when
// the plan computes the matrices slot, and each one's
// Response.Components.Matrices entry when it computes
// components.matrices; nil when there is no slot (or that half is
// skipped).
func finalizeMatrixSlots(slots []*matrixSlot) ([]types.MatrixResult, []types.MatrixComponents, error) {
	if len(slots) == 0 {
		return nil, nil, nil
	}
	var out []types.MatrixResult
	var comps []types.MatrixComponents
	for _, s := range slots {
		res, c, err := s.slotResult()
		if err != nil {
			return nil, nil, err
		}
		if s.compute.MatricesSlot {
			out = append(out, res)
		}
		if c != nil {
			comps = append(comps, *c)
		}
	}
	return out, comps, nil
}

// attachMatrixComponents appends the matrix entries onto
// resp.Components.Matrices, allocating the shell only when there is
// one — the attachAggregationComponents pattern. Callers gate it on the
// components opt-out.
func attachMatrixComponents(resp *types.Response, comps []types.MatrixComponents) {
	if len(comps) == 0 {
		return
	}
	if resp.Components == nil {
		resp.Components = &types.ResponseComponents{}
	}
	resp.Components.Matrices = append(resp.Components.Matrices, comps...)
}

// AttachMatrixComponents is attachMatrixComponents for the parallel
// reducers.
func AttachMatrixComponents(resp *types.Response, comps []types.MatrixComponents) {
	attachMatrixComponents(resp, comps)
}

// foldMatrixRecords folds a buffered record set into every slot in
// record order.
func foldMatrixRecords(slots []*matrixSlot, records []*Record) error {
	for _, s := range slots {
		for _, r := range records {
			if err := s.UpdateRow(r, ""); err != nil {
				return err
			}
		}
	}
	return nil
}

// MatrixSlots is the parallel reducers' handle on a request's
// Request.Matrices state: one partition's slots (a decode segment's or
// a shard's). Each partition folds its own rows; partitions combine by
// Merge, which moves the other partition's per-block co-moments in
// (BlockCoMoments.Absorb) — never a partial-against-partial combine —
// so the finalized matrices are the one fixed merge tree over the same
// blocks the serial path builds, bit for bit, whatever the worker
// count or the order partitions merge in. A nil *MatrixSlots is a
// request without matrices: every method is a no-op.
type MatrixSlots struct {
	slots []*matrixSlot
}

// BuildMatrixSlots returns fresh slot state for req.Matrices (nil when
// there is none, or when compute accumulates no matrix); models are the
// run's bound models (a params.fit slot binds there). req must be
// the STAMPED request (StampWeightsWith), so each spec's weight is
// resolved, exactly as the Processor builds its slots; compute is the
// run's plan (the Processor's own).
func BuildMatrixSlots(req *types.Request, schema *encoding.Schema, exts *ExtensionRegistry, compute ComputePlan, models *model.Set) (*MatrixSlots, error) {
	slots, err := buildMatrixSlotsWith(req, schema, exts, compute, models)
	if err != nil || len(slots) == 0 {
		return nil, err
	}
	return &MatrixSlots{slots: slots}, nil
}

// UpdateRow folds one filter-passing, merge-position-stamped record
// into every slot.
func (m *MatrixSlots) UpdateRow(r *Record) error {
	if m == nil {
		return nil
	}
	for _, s := range m.slots {
		if err := s.UpdateRow(r, ""); err != nil {
			return err
		}
	}
	return nil
}

// Merge absorbs o's per-block state slot by slot; o must not be used
// afterwards. A slot-count mismatch is PROCESSING_INTERNAL.
func (m *MatrixSlots) Merge(o *MatrixSlots) error {
	if m == nil || o == nil {
		if (m == nil) != (o == nil) {
			return errors.NewCodedError(errors.PROCESSING_INTERNAL,
				"matrix merge: one partition carries matrix state and the other none")
		}
		return nil
	}
	return mergeSlotSets(m.slots, o.slots)
}

// Finalize renders every slot's result and Response.Components.Matrices
// entry in spec order, each as the plan the slots were built under
// computes it (finalizeMatrixSlots).
func (m *MatrixSlots) Finalize() ([]types.MatrixResult, []types.MatrixComponents, error) {
	if m == nil {
		return nil, nil, nil
	}
	return finalizeMatrixSlots(m.slots)
}
