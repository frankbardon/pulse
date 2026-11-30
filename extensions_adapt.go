package pulse

import (
	stderrors "errors"
	"fmt"
	"math"
	"strconv"

	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/extend"
	descx "github.com/frankbardon/pulse/internal/descriptor"
	"github.com/frankbardon/pulse/internal/prevstate"
	"github.com/frankbardon/pulse/internal/processing"
	"github.com/frankbardon/pulse/internal/processing/feature"
	"github.com/frankbardon/pulse/internal/processing/window"
	"github.com/frankbardon/pulse/internal/vectors"
	"github.com/frankbardon/pulse/internal/weighting"
	"github.com/frankbardon/pulse/types"
)

// This file adapts operators authored against the public extend
// contract onto the engine's processing interfaces. Built-ins never
// pass through here; they keep the concrete *processing.Record path.
//
// Every optional sibling interface is forwarded EXPLICITLY. The adapter
// picks one concrete wrapper type per capability combination, so an
// engine type assertion (OnlineAggregator, RichAggregator,
// MetaAggregator, …) succeeds on the wrapper iff the embedder's value
// implements the matching extend sibling (or, for Meta*, iff the
// registration supplies a ComponentsFunc). Embedding an INTERFACE in a
// wrapper would promote only that interface's method set and silently
// hide every sibling — the failure where a
// Streamable aggregator with a ComponentsFunc would fall back to the
// buffered path. Embedding the small concrete forwarders below is safe: a
// struct's promoted methods are its full method set.

// extRecord is the extend.Record view of an engine row
// (processing.ExtRecord, shared with the engine's regression adapter):
// every handoff to an extend operator wraps its *processing.Record in
// it.
type extRecord = processing.ExtRecord

// echoToUint64 is processing.EchoToUint64: a float64 echo as uint64,
// saturating at math.MaxUint64.
var echoToUint64 = processing.EchoToUint64

// readFault is the result error of an extension call over rec: the
// fault its StringValue latched on rec (taken, so a reused row never
// carries it on), else err. The fault wins — an embedder that answers
// the ("", false) with its own error is answering the corrupt code.
func readFault(rec *processing.Record, err error) error {
	if f := rec.TakeReadFault(); f != nil {
		return f
	}
	return err
}

// readFaultRows is readFault over a buffered call's rows: every row's
// latch is taken, the first fault wins.
func readFaultRows(records []*processing.Record, err error) error {
	var first error
	for _, rec := range records {
		if f := rec.TakeReadFault(); f != nil && first == nil {
			first = f
		}
	}
	if first != nil {
		return first
	}
	return err
}

// recordRows is the zero-copy extend.Rows view over the engine's
// buffered row slice. Converting the slice header to recordRows copies
// no rows.
type recordRows []*processing.Record

func (r recordRows) Len() int               { return len(r) }
func (r recordRows) At(i int) extend.Record { return extRecord{Record: r[i]} }

// ---- row weights -------------------------------------------------------

// slotWeighting is the resolved row weight of one WeightAware extension
// slot (processing.StampWeightsWith left it set on the spec). Nil on an
// unweighted slot and on every non-aware operator, whose records reach
// it as-is and report Weight() == (0, false).
type slotWeighting struct {
	field string
	kind  types.WeightKind
}

// newSlotWeighting returns the slot's weighting, or nil when aware is
// false or no weight is set on the slot.
func newSlotWeighting(aware bool, w types.SlotWeight) *slotWeighting {
	spec := w.Spec()
	if !aware || spec == nil {
		return nil
	}
	return &slotWeighting{field: spec.Field, kind: spec.EffectiveKind()}
}

// judge reads the row's weight and reports whether it is VALID
// (weighting.Classify: finite, non-negative, an integer under
// frequency). Invalid weights are never coerced.
func (s *slotWeighting) judge(rec *processing.Record) (float64, bool) {
	w, ok := rec.NumericValue(s.field)
	return w, weighting.Classify(w, ok, s.kind) == weighting.Valid
}

// weightedRecord is the per-slot view a WeightAware operator receives:
// the engine row plus its valid weight. Its Weight shadows the engine
// row's always-false one.
type weightedRecord struct {
	extRecord
	w float64
}

func (r *weightedRecord) Weight() (float64, bool) { return r.w, true }

// weightedRows is the extend.Rows view over the valid-weight rows of a
// buffered aggregator call.
type weightedRows []weightedRecord

func (r weightedRows) Len() int               { return len(r) }
func (r weightedRows) At(i int) extend.Record { return &r[i] }

// validWeightRows keeps the records whose weight is valid, each paired
// with it. A row with an invalid weight never reaches the operator.
func (s *slotWeighting) validWeightRows(records []*processing.Record) weightedRows {
	out := make(weightedRows, 0, len(records))
	for _, rec := range records {
		if w, ok := s.judge(rec); ok {
			out = append(out, weightedRecord{extRecord: extRecord{Record: rec}, w: w})
		}
	}
	return out
}

// mixedRows is the extend.Rows view an attribute receives: every row,
// the valid-weight ones as weightedRecord views.
type mixedRows []extend.Record

func (r mixedRows) Len() int               { return len(r) }
func (r mixedRows) At(i int) extend.Record { return r[i] }

// allRows views every record for an attribute (which owes each row a
// value): a valid-weight row reports its weight, an invalid one reports
// false.
func (s *slotWeighting) allRows(records []*processing.Record) mixedRows {
	views := make([]weightedRecord, len(records))
	out := make(mixedRows, len(records))
	for i, rec := range records {
		if w, ok := s.judge(rec); ok {
			views[i] = weightedRecord{extRecord: extRecord{Record: rec}, w: w}
			out[i] = &views[i]
			continue
		}
		out[i] = extRecord{Record: rec}
	}
	return out
}

// rowView is a reusable single-row view (the extend reuse contract: a
// Record is valid only for the call that received it, so one view per
// operator instance is safe). It returns the view and true for a
// valid-weight row, or (rec, false) for an invalid one.
type rowView struct {
	s    *slotWeighting
	view weightedRecord
}

func (v *rowView) of(rec *processing.Record) (extend.Record, bool) {
	w, ok := v.s.judge(rec)
	if !ok {
		return extRecord{Record: rec}, false
	}
	v.view = weightedRecord{extRecord: extRecord{Record: rec}, w: w}
	return &v.view, true
}

// ---- aggregators -------------------------------------------------------

// aggCore forwards the base Aggregator method. On a weighted
// WeightAware slot (wt non-nil) only the valid-weight rows reach the
// operator, each reporting its weight.
type aggCore struct {
	inner extend.Aggregator
	wt    *slotWeighting
	// arr is an ArrayValued registration's slot shape (nil otherwise).
	arr *arrayShape
}

// arrayShape is an ArrayValued registration's slot: the element label
// per member (the resolved params.labels, member order) and whether
// params.expand asked for one column per member.
type arrayShape struct {
	name   types.AggregationType
	labels []string
	expand bool
}

// values checks an ArrayValued instance's Rich value: a []float64 of
// the member count, else PROCESSING_INTERNAL — the registration
// promised one figure per member.
func (s *arrayShape) values(v any) ([]float64, error) {
	vals, ok := v.([]float64)
	if !ok || len(vals) != len(s.labels) {
		return nil, errors.NewCodedErrorWithDetails(errors.PROCESSING_INTERNAL,
			fmt.Sprintf("extension aggregator %s is registered ArrayValued, so Rich must return a []float64 of %d (one per member); it returned %T of length %d", s.name, len(s.labels), v, richLen(v)),
			map[string]any{"aggregation_type": string(s.name), "members": len(s.labels), "rich_type": fmt.Sprintf("%T", v)})
	}
	return vals, nil
}

func richLen(v any) int {
	if vals, ok := v.([]float64); ok {
		return len(vals)
	}
	return -1
}

// ExpandedElements is processing's expand hook (ElementExpander), on
// every adapted aggregator: an ArrayValued slot whose params set expand
// writes the Rich array as one column per member; any other answers
// ok=false and is written as usual.
func (a aggCore) ExpandedElements() ([]string, []float64, bool, error) {
	if a.arr == nil || !a.arr.expand {
		return nil, nil, false, nil
	}
	rich, ok := a.inner.(extend.RichAggregator)
	if !ok {
		return nil, nil, false, nil
	}
	v, err := rich.Rich()
	if err != nil {
		return nil, nil, false, err
	}
	vals, err := a.arr.values(v)
	if err != nil {
		return nil, nil, false, err
	}
	return append([]string(nil), a.arr.labels...), vals, true, nil
}

var _ processing.ElementExpander = aggCore{}

func (a aggCore) Aggregate(records []*processing.Record, field string) (float64, error) {
	var v float64
	var err error
	if a.wt != nil {
		v, err = a.inner.Aggregate(a.wt.validWeightRows(records), field)
	} else {
		v, err = a.inner.Aggregate(recordRows(records), field)
	}
	if err = readFaultRows(records, err); err != nil {
		return 0, err
	}
	return v, nil
}

// extendInner exposes the embedder's own value. Every aggregator
// wrapper embeds aggCore, so aggMerge can unwrap its merge partner.
func (a aggCore) extendInner() extend.Aggregator { return a.inner }

// extendAggregatorWrapper is satisfied by every adapted aggregator.
type extendAggregatorWrapper interface {
	extendInner() extend.Aggregator
}

// aggOnline forwards extend.OnlineAggregator as
// processing.OnlineAggregator. On a weighted WeightAware slot (view
// non-nil) a row with an invalid weight is skipped and every other row
// is handed over with its weight.
type aggOnline struct {
	online extend.OnlineAggregator
	view   *rowView
}

func (a aggOnline) UpdateRow(rec *processing.Record, field string) error {
	if a.view != nil {
		v, ok := a.view.of(rec)
		if !ok {
			return nil
		}
		return readFault(rec, a.online.UpdateRow(v, field))
	}
	return readFault(rec, a.online.UpdateRow(extRecord{Record: rec}, field))
}

func (a aggOnline) Finalize() (float64, error) { return a.online.Finalize() }

// aggMerge forwards extend.MergeableAggregator as
// processing.MergeableAggregator. The engine hands MergeOnline another
// ADAPTED instance; Merge receives the embedder's own value behind it,
// so the embedder's type assertion to its concrete type succeeds. A
// partner the adapter did not build is a programming error, reported
// as PROCESSING_INTERNAL like the built-ins' type-mismatch merge.
type aggMerge struct {
	merge extend.MergeableAggregator
	name  types.AggregationType
}

func (a aggMerge) MergeOnline(other processing.OnlineAggregator) error {
	w, ok := other.(extendAggregatorWrapper)
	var partner extend.OnlineAggregator
	if ok {
		partner, ok = w.extendInner().(extend.OnlineAggregator)
	}
	if !ok {
		return errors.NewCodedErrorWithDetails(errors.PROCESSING_INTERNAL,
			fmt.Sprintf("extension aggregator %s: MergeOnline partner %T is not an adapted extension aggregator", a.name, other),
			map[string]any{"aggregation_type": string(a.name), "partner": fmt.Sprintf("%T", other)})
	}
	return a.merge.Merge(partner)
}

// aggRich forwards extend.RichAggregator; on an ArrayValued slot (arr
// non-nil) the value must be the per-member []float64.
type aggRich struct {
	rich extend.RichAggregator
	arr  *arrayShape
}

func (a aggRich) Rich() (any, error) {
	v, err := a.rich.Rich()
	if err != nil || a.arr == nil {
		return v, err
	}
	if _, err := a.arr.values(v); err != nil {
		return nil, err
	}
	return v, nil
}

// aggMeta synthesizes processing.MetaAggregator from the registration's
// ComponentsFunc. The emitter receives the embedder's own instance, so
// a type assertion to its concrete type inside the func succeeds.
type aggMeta struct {
	inner extend.Aggregator
	emit  AggregatorComponentsFunc
}

func (a aggMeta) Components() (map[string]any, error) { return a.emit(a.inner) }

// componentsEmitter is the structural shape of a value that emits its
// own per-operator components (the type-level twin of ComponentsFunc).
type componentsEmitter interface {
	Components() (map[string]any, error)
}

// One wrapper per capability combination: (O)nline, (R)ich, (M)eta,
// mer(G)e. extend.MergeableAggregator embeds OnlineAggregator, so G
// only ever appears alongside O: twelve combinations, not sixteen.
type (
	aggAdapted  struct{ aggCore }
	aggAdaptedO struct {
		aggCore
		aggOnline
	}
	aggAdaptedR struct {
		aggCore
		aggRich
	}
	aggAdaptedM struct {
		aggCore
		aggMeta
	}
	aggAdaptedOR struct {
		aggCore
		aggOnline
		aggRich
	}
	aggAdaptedOM struct {
		aggCore
		aggOnline
		aggMeta
	}
	aggAdaptedRM struct {
		aggCore
		aggRich
		aggMeta
	}
	aggAdaptedORM struct {
		aggCore
		aggOnline
		aggRich
		aggMeta
	}
	aggAdaptedOG struct {
		aggCore
		aggOnline
		aggMerge
	}
	aggAdaptedORG struct {
		aggCore
		aggOnline
		aggRich
		aggMerge
	}
	aggAdaptedOMG struct {
		aggCore
		aggOnline
		aggMeta
		aggMerge
	}
	aggAdaptedORMG struct {
		aggCore
		aggOnline
		aggRich
		aggMeta
		aggMerge
	}
)

// Capability bits for the adaptAggregator switch.
const (
	aggCapOnline = 1 << iota
	aggCapRich
	aggCapMeta
	aggCapMerge
)

// adaptAggregator wraps an extend.Aggregator so the engine sees exactly
// the siblings it implements, plus MetaAggregator when emit is non-nil.
// name is carried only for the merge-partner diagnostic; wt is the
// slot's row weighting (nil: records pass as-is).
//
// A value that carries its own Components() method and no registration
// ComponentsFunc keeps the type-level emission path: the method is
// adopted as the emitter, exactly as the engine's MetaAggregator
// assertion saw it before adaptation.
func adaptAggregator(name types.AggregationType, inner extend.Aggregator, emit AggregatorComponentsFunc, wt *slotWeighting) processing.Aggregator {
	return adaptAggregatorShaped(name, inner, emit, wt, nil)
}

// adaptAggregatorShaped is adaptAggregator with an ArrayValued slot's
// shape (nil for any other slot): Rich is checked against it and
// ExpandedElements honours its expand.
func adaptAggregatorShaped(name types.AggregationType, inner extend.Aggregator, emit AggregatorComponentsFunc, wt *slotWeighting, arr *arrayShape) processing.Aggregator {
	if emit == nil {
		if self, ok := inner.(componentsEmitter); ok {
			emit = func(extend.Aggregator) (map[string]any, error) { return self.Components() }
		}
	}
	core := aggCore{inner: inner, wt: wt, arr: arr}
	online, isOnline := inner.(extend.OnlineAggregator)
	rich, isRich := inner.(extend.RichAggregator)
	merge, isMerge := inner.(extend.MergeableAggregator)
	o := aggOnline{online: online}
	if wt != nil {
		o.view = &rowView{s: wt}
	}
	r := aggRich{rich: rich, arr: arr}
	m := aggMeta{inner: inner, emit: emit}
	g := aggMerge{merge: merge, name: name}
	caps := 0
	if isOnline {
		caps |= aggCapOnline
	}
	if isRich {
		caps |= aggCapRich
	}
	if emit != nil {
		caps |= aggCapMeta
	}
	if isMerge {
		caps |= aggCapMerge
	}
	switch caps {
	case aggCapOnline | aggCapRich | aggCapMeta | aggCapMerge:
		return &aggAdaptedORMG{core, o, r, m, g}
	case aggCapOnline | aggCapRich | aggCapMerge:
		return &aggAdaptedORG{core, o, r, g}
	case aggCapOnline | aggCapMeta | aggCapMerge:
		return &aggAdaptedOMG{core, o, m, g}
	case aggCapOnline | aggCapMerge:
		return &aggAdaptedOG{core, o, g}
	case aggCapOnline | aggCapRich | aggCapMeta:
		return &aggAdaptedORM{core, o, r, m}
	case aggCapOnline | aggCapRich:
		return &aggAdaptedOR{core, o, r}
	case aggCapOnline | aggCapMeta:
		return &aggAdaptedOM{core, o, m}
	case aggCapRich | aggCapMeta:
		return &aggAdaptedRM{core, r, m}
	case aggCapOnline:
		return &aggAdaptedO{core, o}
	case aggCapRich:
		return &aggAdaptedR{core, r}
	case aggCapMeta:
		return &aggAdaptedM{core, m}
	default:
		return &aggAdapted{core}
	}
}

// adaptAggregatorFactory turns a registration's extend factory into the
// engine factory registered on processing.ExtensionRegistry. A nil
// instance passes through as nil (the engine reports it); probe-
// validation already refuses a factory that returns nil. A WeightAware
// registration on a slot stamped with a weight reads it through
// extend.Record.Weight().
func adaptAggregatorFactory(reg AggregatorRegistration) processing.AggregatorFactory {
	inner, emit, name, aware, array := reg.Factory, reg.ComponentsFunc, reg.Name, reg.WeightAware, reg.ArrayValued
	validate := reg.Validate
	return func(agg *types.Aggregation, schema *encoding.Schema) (processing.Aggregator, error) {
		// The spec-only Validate hook, before the factory — predict's
		// own call (descx.ExtensionAggregatorValidateRefusal).
		if cerr := descx.ExtensionAggregatorValidateRefusal(agg, validate); cerr != nil {
			return nil, cerr
		}
		instance, err := inner(agg, schema)
		if err != nil {
			return nil, err
		}
		if instance == nil {
			return nil, nil
		}
		var wt *slotWeighting
		if agg != nil {
			wt = newSlotWeighting(aware, agg.Weight)
		}
		var arr *arrayShape
		if array && agg != nil {
			if arr, err = arrayShapeOf(name, agg); err != nil {
				return nil, err
			}
		}
		return adaptAggregatorShaped(name, instance, emit, wt, arr), nil
	}
}

// arrayShapeOf reads an ArrayValued slot's shape off the prepared spec
// (vectors.AggregationSlotRewrite: Fields the literal members,
// params.labels their display labels, params.expand as written).
func arrayShapeOf(name types.AggregationType, agg *types.Aggregation) (*arrayShape, error) {
	p, cerr := vectors.DecodeExtensionVecAggParams("aggregation", name, agg.Params)
	if cerr != nil {
		return nil, cerr
	}
	labels := p.Labels
	if len(labels) != len(agg.Fields) {
		labels = agg.Fields
	}
	return &arrayShape{name: name, labels: append([]string(nil), labels...), expand: p.Expand}, nil
}

// ---- groupers ----------------------------------------------------------

// grpCore forwards the base Grouper method, translating the extend
// index map back to the engine's record-slice map. The name is carried
// only for the out-of-range diagnostic.
type grpCore struct {
	inner extend.Grouper
	name  types.GroupType
}

func (g grpCore) Group(records []*processing.Record, field string) (map[string][]*processing.Record, error) {
	idx, err := g.inner.Group(recordRows(records), field)
	if err = readFaultRows(records, err); err != nil {
		return nil, err
	}
	if idx == nil {
		return nil, nil
	}
	out := make(map[string][]*processing.Record, len(idx))
	for key, rows := range idx {
		bucket := make([]*processing.Record, len(rows))
		for j, i := range rows {
			if i < 0 || i >= len(records) {
				return nil, errors.NewCodedErrorWithDetails(errors.PROCESSING_INTERNAL,
					fmt.Sprintf("extension grouper %s returned row index %d outside [0, %d) for bucket %q", g.name, i, len(records), key),
					map[string]any{"group_type": string(g.name), "bucket": key, "index": i, "rows": len(records)})
			}
			bucket[j] = records[i]
		}
		out[key] = bucket
	}
	return out, nil
}

// grpStreaming forwards extend.StreamingGrouper as
// processing.StreamingGrouper. extend.ErrGrouperKeyNull maps to
// ok=false, the engine's "no bucket" answer.
//
// It also synthesizes processing.StreamableGrouper (KeyFor) from the
// field the grouper was constructed for, so a single-key extension
// grouper takes the fused crosstab arm like its built-in twins. The
// engine's field-bound callers (the fused crosstab keyer) pass "" to
// KeyForRow because built-ins bind their field at factory time; the
// embedder's KeyForRow always receives the real field name instead.
// StreamableGrouper itself stays engine-only — extend never exposes it.
type grpStreaming struct {
	streaming extend.StreamingGrouper
	field     string
}

func (g grpStreaming) KeyForRow(rec *processing.Record, field string) (string, bool, error) {
	if field == "" {
		field = g.field
	}
	key, ok, err := g.streaming.KeyForRow(extRecord{Record: rec}, field)
	if err = readFault(rec, err); err != nil {
		if stderrors.Is(err, extend.ErrGrouperKeyNull) {
			return "", false, nil
		}
		return "", false, err
	}
	return key, ok, nil
}

// KeyFor is processing.StreamableGrouper's field-bound key: ok=false
// (or extend.ErrGrouperKeyNull) becomes processing.ErrGrouperKeyNull,
// the engine's in-band "no bucket" sentinel for this shape.
func (g grpStreaming) KeyFor(rec *processing.Record) (string, error) {
	key, ok, err := g.KeyForRow(rec, g.field)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", processing.ErrGrouperKeyNull
	}
	return key, nil
}

// grpMulti forwards extend.MultiKeyStreamingGrouper as
// processing.MultiKeyStreamingGrouper, with the same null mapping.
type grpMulti struct {
	multi extend.MultiKeyStreamingGrouper
}

func (g grpMulti) KeysForRow(rec *processing.Record, field string) ([]string, bool, error) {
	keys, ok, err := g.multi.KeysForRow(extRecord{Record: rec}, field)
	if err = readFault(rec, err); err != nil {
		if stderrors.Is(err, extend.ErrGrouperKeyNull) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return keys, ok, nil
}

// grpMeta synthesizes processing.MetaGrouper from the registration's
// ComponentsFunc, handing the emitter the embedder's own instance.
type grpMeta struct {
	inner extend.Grouper
	emit  GrouperComponentsFunc
}

func (g grpMeta) Components() (map[string]any, error) { return g.emit(g.inner) }

// KeyRankFunc is processing.KeyRankSource: the embedder's
// extend.KeyRanker.KeyRank when the value implements it, else nil (no
// key order — string order, byte-identically). On grpCore, so every
// adapted wrapper forwards it without doubling the capability switch.
func (g grpCore) KeyRankFunc() func(key string) (float64, bool) {
	if kr, ok := g.inner.(extend.KeyRanker); ok {
		return kr.KeyRank
	}
	return nil
}

// extendInner exposes the embedder's own value. Every grouper wrapper
// embeds grpCore, so grpMerge can unwrap its merge partner.
func (g grpCore) extendInner() extend.Grouper { return g.inner }

// extendGrouperWrapper is satisfied by every adapted grouper.
type extendGrouperWrapper interface {
	extendInner() extend.Grouper
}

// grpMerge forwards extend.MergeableGrouper as
// processing.MergeableGrouper. The engine hands MergeGrouperState
// another ADAPTED instance; MergeState receives the embedder's own
// value behind it. A nil merge is the declared-only fold: a Mergeable
// registration whose grouper emits no components has no state to fold
// (probe-validation requires extend.MergeableGrouper whenever it
// emits), so the fold is a no-op — the engine merges the per-key
// bucket aggregators and counts the floor itself. A partner the
// adapter did not build is PROCESSING_INTERNAL on both shapes.
type grpMerge struct {
	merge extend.MergeableGrouper
	name  types.GroupType
}

func (g grpMerge) MergeGrouperState(other processing.Grouper) error {
	w, ok := other.(extendGrouperWrapper)
	if !ok {
		return errors.NewCodedErrorWithDetails(errors.PROCESSING_INTERNAL,
			fmt.Sprintf("extension grouper %s: MergeGrouperState partner %T is not an adapted extension grouper", g.name, other),
			map[string]any{"group_type": string(g.name), "partner": fmt.Sprintf("%T", other)})
	}
	if g.merge == nil {
		return nil
	}
	return g.merge.MergeState(w.extendInner())
}

// One wrapper per capability combination: (S)treaming, multi-(K)ey,
// (M)eta, mer(G)e — sixteen, selected by the bitmask switch in
// adaptGrouper. Every sibling is forwarded by an explicit field, never
// by embedding the embedder's interface (the R6 bug).
type (
	grpAdapted  struct{ grpCore }
	grpAdaptedS struct {
		grpCore
		grpStreaming
	}
	grpAdaptedK struct {
		grpCore
		grpMulti
	}
	grpAdaptedM struct {
		grpCore
		grpMeta
	}
	grpAdaptedSK struct {
		grpCore
		grpStreaming
		grpMulti
	}
	grpAdaptedSM struct {
		grpCore
		grpStreaming
		grpMeta
	}
	grpAdaptedKM struct {
		grpCore
		grpMulti
		grpMeta
	}
	grpAdaptedSKM struct {
		grpCore
		grpStreaming
		grpMulti
		grpMeta
	}
	grpAdaptedG struct {
		grpCore
		grpMerge
	}
	grpAdaptedSG struct {
		grpCore
		grpStreaming
		grpMerge
	}
	grpAdaptedKG struct {
		grpCore
		grpMulti
		grpMerge
	}
	grpAdaptedMG struct {
		grpCore
		grpMeta
		grpMerge
	}
	grpAdaptedSKG struct {
		grpCore
		grpStreaming
		grpMulti
		grpMerge
	}
	grpAdaptedSMG struct {
		grpCore
		grpStreaming
		grpMeta
		grpMerge
	}
	grpAdaptedKMG struct {
		grpCore
		grpMulti
		grpMeta
		grpMerge
	}
	grpAdaptedSKMG struct {
		grpCore
		grpStreaming
		grpMulti
		grpMeta
		grpMerge
	}
)

// Capability bits for the adaptGrouper switch.
const (
	grpCapStreaming = 1 << iota
	grpCapMulti
	grpCapMeta
	grpCapMerge
)

// adaptGrouper wraps an extend.Grouper so the engine sees exactly the
// keying siblings it implements, plus MetaGrouper when emit is non-nil
// (or the value carries its own Components() method), plus
// MergeableGrouper when the value implements extend.MergeableGrouper or
// the registration declares mergeable (the no-op fold of a grouper with
// no components state). field is the grouper's target field
// (types.Group.Field), bound so a streaming grouper also satisfies
// processing.StreamableGrouper.
func adaptGrouper(name types.GroupType, field string, inner extend.Grouper, emit GrouperComponentsFunc, mergeable bool) processing.Grouper {
	if emit == nil {
		if self, ok := inner.(componentsEmitter); ok {
			emit = func(extend.Grouper) (map[string]any, error) { return self.Components() }
		}
	}
	core := grpCore{inner: inner, name: name}
	streaming, isS := inner.(extend.StreamingGrouper)
	multi, isK := inner.(extend.MultiKeyStreamingGrouper)
	merge, isG := inner.(extend.MergeableGrouper)
	s := grpStreaming{streaming: streaming, field: field}
	k := grpMulti{multi: multi}
	m := grpMeta{inner: inner, emit: emit}
	g := grpMerge{merge: merge, name: name}
	caps := 0
	if isS {
		caps |= grpCapStreaming
	}
	if isK {
		caps |= grpCapMulti
	}
	if emit != nil {
		caps |= grpCapMeta
	}
	if isG || mergeable {
		caps |= grpCapMerge
	}
	switch caps {
	case grpCapStreaming | grpCapMulti | grpCapMeta | grpCapMerge:
		return &grpAdaptedSKMG{core, s, k, m, g}
	case grpCapStreaming | grpCapMulti | grpCapMeta:
		return &grpAdaptedSKM{core, s, k, m}
	case grpCapStreaming | grpCapMulti | grpCapMerge:
		return &grpAdaptedSKG{core, s, k, g}
	case grpCapStreaming | grpCapMeta | grpCapMerge:
		return &grpAdaptedSMG{core, s, m, g}
	case grpCapMulti | grpCapMeta | grpCapMerge:
		return &grpAdaptedKMG{core, k, m, g}
	case grpCapStreaming | grpCapMulti:
		return &grpAdaptedSK{core, s, k}
	case grpCapStreaming | grpCapMeta:
		return &grpAdaptedSM{core, s, m}
	case grpCapStreaming | grpCapMerge:
		return &grpAdaptedSG{core, s, g}
	case grpCapMulti | grpCapMeta:
		return &grpAdaptedKM{core, k, m}
	case grpCapMulti | grpCapMerge:
		return &grpAdaptedKG{core, k, g}
	case grpCapMeta | grpCapMerge:
		return &grpAdaptedMG{core, m, g}
	case grpCapStreaming:
		return &grpAdaptedS{core, s}
	case grpCapMulti:
		return &grpAdaptedK{core, k}
	case grpCapMeta:
		return &grpAdaptedM{core, m}
	case grpCapMerge:
		return &grpAdaptedG{core, g}
	default:
		return &grpAdapted{core}
	}
}

// adaptGrouperFactory turns a registration's extend factory into the
// engine factory. A nil instance passes through as nil.
func adaptGrouperFactory(reg GrouperRegistration) processing.GrouperFactory {
	inner, emit, name, mergeable := reg.Factory, reg.ComponentsFunc, reg.Name, reg.Mergeable
	validate := reg.Validate
	return func(grp *types.Group, schema *encoding.Schema) (processing.Grouper, error) {
		// The spec-only Validate hook, before the factory — predict's
		// own call (descx.ExtensionGrouperValidateRefusal).
		if cerr := descx.ExtensionGrouperValidateRefusal(grp, validate); cerr != nil {
			return nil, cerr
		}
		instance, err := inner(grp, schema)
		if err != nil {
			return nil, err
		}
		if instance == nil {
			return nil, nil
		}
		field := ""
		if grp != nil {
			field = grp.Field
		}
		return adaptGrouper(name, field, instance, emit, mergeable), nil
	}
}

// ---- filterers ---------------------------------------------------------

// fltCore forwards Build, wrapping the extend FilterFunc onto the
// engine's *processing.Record signature (the record is passed as its
// extRecord view).
type fltCore struct {
	inner extend.FiltererBuilder
	// validate is the registration's spec-only Validate hook, run
	// before Build (the call that sees the spec); nil accepts.
	validate func(*types.Filterer) error
}

func (f fltCore) Build(spec *types.Filterer, schema *encoding.Schema) (processing.FilterFunc, error) {
	// predict's own call (descx.ExtensionFiltererValidateRefusal).
	if cerr := descx.ExtensionFiltererValidateRefusal(spec, f.validate); cerr != nil {
		return nil, cerr
	}
	fn, err := f.inner.Build(spec, schema)
	if err != nil || fn == nil {
		return nil, err
	}
	return func(rec *processing.Record) (bool, error) {
		ok, err := fn(extRecord{Record: rec})
		if err = readFault(rec, err); err != nil {
			return false, err
		}
		return ok, nil
	}, nil
}

// fltMeta synthesizes processing.MetaFilterer from the registration's
// ComponentsFunc.
type fltMeta struct {
	inner extend.FiltererBuilder
	emit  FiltererComponentsFunc
}

func (f fltMeta) Components() (map[string]any, error) { return f.emit(f.inner) }

type (
	fltAdapted  struct{ fltCore }
	fltAdaptedM struct {
		fltCore
		fltMeta
	}
)

// adaptFilterer wraps an extend.FiltererBuilder, adding MetaFilterer
// when emit is non-nil (or the value carries its own Components()).
func adaptFilterer(inner extend.FiltererBuilder, emit FiltererComponentsFunc) processing.FiltererBuilder {
	return adaptFiltererValidated(inner, emit, nil)
}

// adaptFiltererValidated is adaptFilterer with the registration's
// Validate hook judged before every Build.
func adaptFiltererValidated(inner extend.FiltererBuilder, emit FiltererComponentsFunc, validate func(*types.Filterer) error) processing.FiltererBuilder {
	if emit == nil {
		if self, ok := inner.(componentsEmitter); ok {
			emit = func(extend.FiltererBuilder) (map[string]any, error) { return self.Components() }
		}
	}
	core := fltCore{inner: inner, validate: validate}
	if emit != nil {
		return &fltAdaptedM{core, fltMeta{inner: inner, emit: emit}}
	}
	return &fltAdapted{core}
}

// adaptFiltererFactory turns a registration's extend factory into the
// engine factory. A nil builder passes through as nil.
func adaptFiltererFactory(reg FiltererRegistration) processing.FiltererFactory {
	inner, emit, validate := reg.Factory, reg.ComponentsFunc, reg.Validate
	return func() processing.FiltererBuilder {
		builder := inner()
		if builder == nil {
			return nil
		}
		return adaptFiltererValidated(builder, emit, validate)
	}
}

// ---- attributes --------------------------------------------------------

// attrCore forwards the base AttributeComputer method over the
// zero-copy Rows view. On a weighted WeightAware slot (wt non-nil)
// every row still reaches the attribute — it owes each a value — with
// Weight reporting the valid weight, or false on an invalid one.
type attrCore struct {
	inner extend.AttributeComputer
	wt    *slotWeighting
	codes *attrCodes
}

func (a attrCore) Compute(records []*processing.Record, field string) ([]float64, error) {
	var out []float64
	var err error
	if a.wt != nil {
		out, err = a.inner.Compute(a.wt.allRows(records), field)
	} else {
		out, err = a.inner.Compute(recordRows(records), field)
	}
	if err = readFaultRows(records, err); err != nil {
		return nil, err
	}
	if a.codes != nil {
		for _, v := range out {
			if err := a.codes.fault(v); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// attrCodes is the per-slot code check of an attribute declaring
// InheritsDictionary: every value it emits must be a code of
// its source field's n-entry dictionary (prevstate.CodeFault), NaN only
// when the value is an extend.NullableAttribute reporting true (a null).
type attrCodes struct {
	name         types.AttributeType
	label, field string
	n            int
	nullable     bool
}

// fault is v's PULSE_EXTENSION_ATTRIBUTE_OUTPUT_MISMATCH (reason
// dictionary_code_out_of_range), nil for a code (or a null).
func (c *attrCodes) fault(v float64) error {
	if math.IsNaN(v) && c.nullable {
		return nil
	}
	if !math.IsNaN(v) && !prevstate.CodeFault(v, c.n) {
		return nil
	}
	return dictionaryCodeFault(c.name, v, c.n, map[string]any{"field": c.field, "label": c.label})
}

// dictionaryCodeFault is the one dictionary_code_out_of_range refusal,
// raised on a run (extra: the source field and slot label) and by the
// pulse.New probe (extra: stage "probe"). details.value is the emitted
// value as text (it may be non-finite).
func dictionaryCodeFault(name types.AttributeType, v float64, n int, extra map[string]any) error {
	details := map[string]any{
		"category":        "attribute",
		"name":            string(name),
		"value":           strconv.FormatFloat(v, 'g', -1, 64),
		"dictionary_size": n,
		"reason":          "dictionary_code_out_of_range",
	}
	for k, x := range extra {
		details[k] = x
	}
	return errors.NewCodedErrorWithDetails(errors.PULSE_EXTENSION_ATTRIBUTE_OUTPUT_MISMATCH,
		fmt.Sprintf("extension attribute %q emitted %s, which is no code of its source's %d-entry dictionary (InheritsDictionary): return the source field's dictionary index, or NaN from an extend.NullableAttribute for no value", name, details["value"], n),
		details)
}

// EmitsNull satisfies processing.NullEmitter on every adapted tier:
// true iff the embedder value is an extend.NullableAttribute reporting
// true, so its NaN is written as a null in every arm. Any other value
// answers false, which every arm treats exactly as no NullEmitter.
func (a attrCore) EmitsNull() bool {
	ne, ok := a.inner.(extend.NullableAttribute)
	return ok && ne.EmitsNull()
}

var _ processing.NullEmitter = attrCore{}

// extendInner exposes the embedder's own value. Every attribute wrapper
// embeds attrCore, so attrMerge can unwrap its merge partner.
func (a attrCore) extendInner() extend.AttributeComputer { return a.inner }

// extendAttributeWrapper is satisfied by every adapted attribute.
type extendAttributeWrapper interface {
	extendInner() extend.AttributeComputer
}

// attrView hands a weighted slot's per-row view (any row, see attrCore)
// or the record as-is when view is nil.
func attrView(view *rowView, rec *processing.Record) extend.Record {
	if view == nil {
		return extRecord{Record: rec}
	}
	v, _ := view.of(rec)
	return v
}

// attrRow forwards extend.RowLocalAttribute as
// processing.RowLocalAttribute.
type attrRow struct {
	row   extend.RowLocalAttribute
	view  *rowView
	codes *attrCodes
}

func (a attrRow) Row(rec *processing.Record, field string) (float64, error) {
	v, err := a.row.Row(attrView(a.view, rec), field)
	if err = readFault(rec, err); err != nil {
		return 0, err
	}
	if a.codes != nil {
		if err := a.codes.fault(v); err != nil {
			return 0, err
		}
	}
	return v, nil
}

// attrTwoPass forwards the two extra extend.TwoPassAttribute methods;
// paired with attrRow it satisfies processing.TwoPassAttribute.
type attrTwoPass struct {
	two  extend.TwoPassAttribute
	view *rowView
}

func (a attrTwoPass) PrePass(rec *processing.Record, field string) error {
	return readFault(rec, a.two.PrePass(attrView(a.view, rec), field))
}

func (a attrTwoPass) Finalize() error { return a.two.Finalize() }

// attrMeta synthesizes processing.MetaAttribute from the
// registration's ComponentsFunc.
type attrMeta struct {
	inner extend.AttributeComputer
	emit  AttributeComponentsFunc
}

func (a attrMeta) Components() (map[string]any, error) { return a.emit(a.inner) }

// attrMerge forwards extend.MergeableAttribute as
// processing.MergeableAttributeTally. The engine hands MergeTally
// another ADAPTED instance; MergeTally receives the embedder's own
// value behind it, so the embedder's type assertion to its concrete
// type succeeds. A partner the adapter did not build is a programming
// error, reported as PROCESSING_INTERNAL like the built-ins'
// type-mismatch merge.
type attrMerge struct {
	merge extend.MergeableAttribute
}

func (a attrMerge) MergeTally(other processing.RowLocalAttribute) error {
	w, ok := other.(extendAttributeWrapper)
	var partner extend.RowLocalAttribute
	if ok {
		partner, ok = w.extendInner().(extend.RowLocalAttribute)
	}
	if !ok {
		return errors.NewCodedErrorWithDetails(errors.PROCESSING_INTERNAL,
			fmt.Sprintf("extension attribute %T: MergeTally partner %T is not an adapted extension attribute", a.merge, other),
			map[string]any{"partner": fmt.Sprintf("%T", other)})
	}
	return a.merge.MergeTally(partner)
}

// One wrapper per capability tier: buffered, (R)ow-local, (T)wo-pass.
// TwoPassAttribute embeds RowLocalAttribute, so the tiers nest and
// there is no fourth combination. The M variants add MetaAttribute
// (a registration with a ComponentsFunc, or a self-emitting value);
// the G variants add MergeableAttributeTally (a row-local value
// implementing extend.MergeableAttribute — the reducers fold its
// per-run tally; mergegate admits it only on a Mergeable declaration).
type (
	attrAdapted  struct{ attrCore }
	attrAdaptedR struct {
		attrCore
		attrRow
	}
	attrAdaptedT struct {
		attrCore
		attrRow
		attrTwoPass
	}
	attrAdaptedM struct {
		attrCore
		attrMeta
	}
	attrAdaptedRM struct {
		attrCore
		attrRow
		attrMeta
	}
	attrAdaptedRG struct {
		attrCore
		attrRow
		attrMerge
	}
	attrAdaptedRMG struct {
		attrCore
		attrRow
		attrMeta
		attrMerge
	}
	attrAdaptedTM struct {
		attrCore
		attrRow
		attrTwoPass
		attrMeta
	}
)

// adaptAttribute wraps an extend.AttributeComputer so the engine's
// RowLocalAttribute / TwoPassAttribute assertions succeed iff the
// embedder value implements the matching extend sibling,
// MergeableAttributeTally iff a row-local (not two-pass) value
// implements extend.MergeableAttribute, and MetaAttribute iff emit is
// non-nil — or, with no ComponentsFunc, the
// value carries its own Components() method, adopted as the emitter
// exactly as adaptAggregator / adaptGrouper / adaptFilterer adopt it
// (pulse.New probe-validates it against the declared ComponentSchema).
// ExtensionAware is engine-only and never forwarded.
func adaptAttribute(inner extend.AttributeComputer, wt *slotWeighting, emit AttributeComponentsFunc, codes *attrCodes) processing.AttributeComputer {
	if emit == nil {
		if self, ok := inner.(componentsEmitter); ok {
			emit = func(extend.AttributeComputer) (map[string]any, error) { return self.Components() }
		}
	}
	core := attrCore{inner: inner, wt: wt, codes: codes}
	if codes != nil {
		codes.nullable = core.EmitsNull()
	}
	var view *rowView
	if wt != nil {
		view = &rowView{s: wt}
	}
	meta := attrMeta{inner: inner, emit: emit}
	if two, ok := inner.(extend.TwoPassAttribute); ok {
		if emit != nil {
			return &attrAdaptedTM{core, attrRow{row: two, view: view, codes: codes}, attrTwoPass{two: two, view: view}, meta}
		}
		return &attrAdaptedT{core, attrRow{row: two, view: view, codes: codes}, attrTwoPass{two: two, view: view}}
	}
	if row, ok := inner.(extend.RowLocalAttribute); ok {
		r := attrRow{row: row, view: view, codes: codes}
		if merge, isMerge := inner.(extend.MergeableAttribute); isMerge {
			if emit != nil {
				return &attrAdaptedRMG{core, r, meta, attrMerge{merge: merge}}
			}
			return &attrAdaptedRG{core, r, attrMerge{merge: merge}}
		}
		if emit != nil {
			return &attrAdaptedRM{core, r, meta}
		}
		return &attrAdaptedR{core, r}
	}
	if emit != nil {
		return &attrAdaptedM{core, meta}
	}
	return &attrAdapted{core}
}

// adaptAttributeFactory turns a registration's extend factory into the
// engine factory. A nil instance passes through as nil.
func adaptAttributeFactory(reg AttributeRegistration) processing.AttributeFactory {
	inner, aware, emit, validate := reg.Factory, reg.WeightAware, reg.ComponentsFunc, reg.Validate
	inherits := attributeDictionaries([]AttributeRegistration{reg})
	return func(attr *types.Attribute, schema *encoding.Schema) (processing.AttributeComputer, error) {
		// The spec-only Validate hook, before the factory — predict's
		// own call (descx.ExtensionAttributeValidateRefusal).
		if cerr := descx.ExtensionAttributeValidateRefusal(attr, validate); cerr != nil {
			return nil, cerr
		}
		// An InheritsDictionary source — the field-reference walk's
		// rule (prevstate.InheritedSource), re-run before the factory —
		// and the per-value code check over its dictionary.
		var codes *attrCodes
		if inherits != nil && attr != nil {
			src, cerr := prevstate.InheritedSource(attr, schema, inherits)
			if cerr != nil {
				return nil, cerr
			}
			if src != nil {
				codes = &attrCodes{name: reg.Name, label: prevstate.Label(attr), field: src.Name, n: prevstate.CodeCount(src)}
			}
		}
		instance, err := inner(attr, schema)
		if err != nil {
			return nil, err
		}
		if instance == nil {
			return nil, nil
		}
		var wt *slotWeighting
		if attr != nil {
			wt = newSlotWeighting(aware, attr.Weight)
		}
		return adaptAttribute(instance, wt, emit, codes), nil
	}
}

// ---- tests -------------------------------------------------------------

// rowTestAdapted forwards extend.RowTest as processing.RowTest. Row
// tests have no optional siblings. On a weighted WeightAware slot (view
// non-nil) a row with an invalid weight is skipped and every other row
// is handed over with its weight.
type rowTestAdapted struct {
	inner extend.RowTest
	view  *rowView
}

func (t *rowTestAdapted) UpdateRow(rec *processing.Record) error {
	if t.view != nil {
		v, ok := t.view.of(rec)
		if !ok {
			return nil
		}
		return readFault(rec, t.inner.UpdateRow(v))
	}
	return readFault(rec, t.inner.UpdateRow(extRecord{Record: rec}))
}

func (t *rowTestAdapted) Finalize() (*types.TestResult, error) { return t.inner.Finalize() }

// adaptRowTestFactory turns a tier-1 registration's extend factory
// into the engine factory. A nil instance passes through as nil.
func adaptRowTestFactory(reg TestRegistration) processing.RowTestFactory {
	inner, aware, validate := reg.RowFactory, reg.WeightAware, reg.Validate
	return func(spec *types.Test, schema *encoding.Schema) (processing.RowTest, error) {
		// The spec-only Validate hook, before the factory — predict's
		// own call (descx.ExtensionTestValidateRefusal, slot "tests").
		if cerr := descx.ExtensionTestValidateRefusal(spec, false, validate); cerr != nil {
			return nil, cerr
		}
		instance, err := inner(spec, schema)
		if err != nil {
			return nil, err
		}
		if instance == nil {
			return nil, nil
		}
		adapted := &rowTestAdapted{inner: instance}
		if spec != nil {
			if wt := newSlotWeighting(aware, spec.Weight); wt != nil {
				adapted.view = &rowView{s: wt}
			}
		}
		return adapted, nil
	}
}

// adaptPostTestFactory turns a tier-2 registration's extend factory
// into the engine factory. extend.PostTest has the engine's method set
// exactly (it never sees a Record), so the instance is handed over
// as-is; only the factory's named return type differs.
func adaptPostTestFactory(reg TestRegistration) processing.PostTestFactory {
	inner, validate := reg.PostFactory, reg.Validate
	return func(spec *types.Test, schema *encoding.Schema) (processing.PostTest, error) {
		// The spec-only Validate hook, before the factory — predict's
		// own call (descx.ExtensionTestValidateRefusal, slot
		// "post_tests").
		if cerr := descx.ExtensionTestValidateRefusal(spec, true, validate); cerr != nil {
			return nil, cerr
		}
		instance, err := inner(spec, schema)
		if err != nil || instance == nil {
			return nil, err
		}
		return instance, nil
	}
}

// ---- windows -----------------------------------------------------------

// adaptWindowFactory turns a registration's extend factory into the
// engine factory. extend.WindowComputer has the engine's method set
// exactly, so the instance is handed over as-is; the options value is
// translated (both are empty).
func adaptWindowFactory(reg WindowRegistration) window.WindowFactory {
	inner, validate := reg.Factory, reg.Validate
	return func(w *types.Window, _ window.WindowOptions) (window.WindowComputer, error) {
		// The spec-only Validate hook, before the factory — predict's
		// own call (descx.ExtensionWindowValidateRefusal).
		if cerr := descx.ExtensionWindowValidateRefusal(w, validate); cerr != nil {
			return nil, cerr
		}
		instance, err := inner(w, extend.WindowOptions{})
		if err != nil || instance == nil {
			return nil, err
		}
		return instance, nil
	}
}

// ---- features ----------------------------------------------------------

// featureRecord returns the read-only extend view of a feature.Record.
// The engine always hands features its own *processing.Record, viewed
// through extRecord like every other handoff; any other implementation of the
// narrow feature.Record contract degrades to featureRecordView rather
// than panicking.
func featureRecord(r feature.Record) extend.Record {
	if rec, ok := r.(*processing.Record); ok {
		return extRecord{Record: rec}
	}
	if rec, ok := r.(extend.Record); ok {
		return rec
	}
	return featureRecordView{r}
}

// featureRecordView lifts the four-method feature.Record onto
// extend.Record. Only the numeric and categorical reads exist on the
// source; every other read reports "no value".
type featureRecordView struct{ r feature.Record }

func (v featureRecordView) Schema() *encoding.Schema { return nil }

func (v featureRecordView) IsNull(field string) bool {
	if _, ok := v.r.NumericValue(field); ok {
		return false
	}
	_, ok, _ := v.r.StringValueChecked(field)
	return !ok
}

func (v featureRecordView) NumericValue(field string) (float64, bool) {
	return v.r.NumericValue(field)
}

// Uint64Value is the source's exact read when it has one, else its
// float echo through echoToUint64.
func (v featureRecordView) Uint64Value(field string) (uint64, bool) {
	if x, ok := v.r.(interface{ Uint64Value(string) (uint64, bool) }); ok {
		return x.Uint64Value(field)
	}
	f, ok := v.r.NumericValue(field)
	if !ok {
		return 0, false
	}
	return echoToUint64(f), true
}

// StringValue is the source's checked read: a corrupt code reads
// ("", false) and is latched on the source when it has a latch
// (readFaultNoter), exactly as extRecord does; featureReadFault takes it.
func (v featureRecordView) StringValue(field string) (string, bool) {
	s, ok, err := v.r.StringValueChecked(field)
	if err != nil {
		if n, has := v.r.(readFaultNoter); has {
			n.NoteReadFault(err)
		}
		return "", false
	}
	return s, ok
}

// readFaultNoter / readFaultTaker are a feature record's read-fault
// latch (processing.Record carries both).
type (
	readFaultNoter interface{ NoteReadFault(error) }
	readFaultTaker interface{ TakeReadFault() error }
)

// featureReadFault is readFault for a feature record: the fault its
// extension view latched (taken), else err.
func featureReadFault(rec feature.Record, err error) error {
	if t, ok := rec.(readFaultTaker); ok {
		if f := t.TakeReadFault(); f != nil {
			return f
		}
	}
	return err
}

func (v featureRecordView) SetMaskValue(string) (encoding.SetMask, bool) {
	return encoding.SetMask{}, false
}

func (v featureRecordView) DecimalValue(string) (encoding.Decimal128, bool) {
	return encoding.Decimal128{}, false
}

func (v featureRecordView) VectorValue(string) ([]float64, bool) { return nil, false }

// Weight: features are never weighted.
func (v featureRecordView) Weight() (float64, bool) { return 0, false }

// featureRows is the extend.Rows view over the engine's feature record
// slice. It copies no rows.
type featureRows []feature.Record

func (r featureRows) Len() int               { return len(r) }
func (r featureRows) At(i int) extend.Record { return featureRecord(r[i]) }

// toEngineFeatureOutputs converts an extend output map to the engine's.
// FeatureOutput and feature.Output share one underlying struct, so each
// entry converts without copying its slices.
func toEngineFeatureOutputs(in map[string]extend.FeatureOutput) map[string]feature.Output {
	if in == nil {
		return nil
	}
	out := make(map[string]feature.Output, len(in))
	for label, o := range in {
		out[label] = feature.Output(o)
	}
	return out
}

// featCore forwards the base FeatureComputer method.
type featCore struct{ inner extend.FeatureComputer }

func (f featCore) Compute(records []feature.Record, field string) (map[string]feature.Output, error) {
	out, err := f.inner.Compute(featureRows(records), field)
	var first error
	for _, rec := range records {
		if fe := featureReadFault(rec, nil); fe != nil && first == nil {
			first = fe
		}
	}
	if first != nil {
		err = first
	}
	if err != nil {
		return nil, err
	}
	return toEngineFeatureOutputs(out), nil
}

// featStreaming forwards extend.StreamingFeatureComputer as
// feature.StreamingComputer. EmitRow outputs are checked for the
// single-row shape so a malformed extension output is a coded error,
// never an index panic in the engine's write loop.
type featStreaming struct {
	streaming extend.StreamingFeatureComputer
	name      types.FeatureType
}

func (f featStreaming) PrePass(rec feature.Record, field string) error {
	return featureReadFault(rec, f.streaming.PrePass(featureRecord(rec), field))
}

func (f featStreaming) Finalize() error { return f.streaming.Finalize() }

func (f featStreaming) EmitRow(rec feature.Record, field string) (map[string]feature.Output, error) {
	out, err := f.streaming.EmitRow(featureRecord(rec), field)
	if err = featureReadFault(rec, err); err != nil {
		return nil, err
	}
	for label, o := range out {
		isNull := len(o.Nulls) > 0 && o.Nulls[0]
		if len(o.Nulls) > 1 || (!isNull && len(o.Values) != 1) {
			return nil, errors.NewCodedErrorWithDetails(errors.PROCESSING_INTERNAL,
				fmt.Sprintf("extension feature %s EmitRow produced %d values / %d nulls for one row (label %s); want exactly one", f.name, len(o.Values), len(o.Nulls), label),
				map[string]any{"feature_type": string(f.name), "label": label, "values": len(o.Values), "nulls": len(o.Nulls)})
		}
	}
	return toEngineFeatureOutputs(out), nil
}

// One wrapper per capability combination: buffered, (S)treaming.
type (
	featAdapted  struct{ featCore }
	featAdaptedS struct {
		featCore
		featStreaming
	}
)

// adaptFeature wraps an extend.FeatureComputer so the engine's
// StreamingComputer assertion succeeds iff the embedder value
// implements extend.StreamingFeatureComputer.
func adaptFeature(name types.FeatureType, inner extend.FeatureComputer) feature.Computer {
	core := featCore{inner: inner}
	if s, ok := inner.(extend.StreamingFeatureComputer); ok {
		return &featAdaptedS{core, featStreaming{streaming: s, name: name}}
	}
	return &featAdapted{core}
}

// adaptFeatureFactory turns a registration's extend factory into the
// engine factory. A nil instance passes through as nil.
func adaptFeatureFactory(reg FeatureRegistration) feature.Factory {
	inner, name, validate := reg.Factory, reg.Name, reg.Validate
	return func(feat *types.Feature, schema *encoding.Schema) (feature.Computer, error) {
		// The spec-only Validate hook, before the factory — predict's
		// own call (descx.ExtensionFeatureValidateRefusal).
		if cerr := descx.ExtensionFeatureValidateRefusal(feat, validate); cerr != nil {
			return nil, cerr
		}
		instance, err := inner(feat, schema)
		if err != nil {
			return nil, err
		}
		if instance == nil {
			return nil, nil
		}
		return adaptFeature(name, instance), nil
	}
}
