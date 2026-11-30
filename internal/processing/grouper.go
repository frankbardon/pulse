package processing

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/dategroup"
	encx "github.com/frankbardon/pulse/internal/encoding"
	"github.com/frankbardon/pulse/internal/fieldaccept"
	"github.com/frankbardon/pulse/internal/groupfit"
	"github.com/frankbardon/pulse/internal/opconfig"
	"github.com/frankbardon/pulse/internal/paramread"
	"github.com/frankbardon/pulse/internal/temporal"
	"github.com/frankbardon/pulse/internal/weighting"
	"github.com/frankbardon/pulse/types"
)

// formatRoundedNumeric formats a float64 in the same shape every
// numeric-key grouper uses today — integer-valued floats render via
// strconv.FormatInt, fractional values via FormatFloat with -1
// precision. Lifted out of categoryGrouper / roundedGrouper /
// rangeGrouper so the KeyFor and Group paths share a single
// canonicalisation site.
//
// Only an integral value inside int64's range goes through int64(v):
// the conversion of ±Inf or of a magnitude of 2^63 or more is
// platform-defined in Go (amd64 yields MinInt64, arm64 saturates), so
// the key would differ between architectures. Those values take
// FormatFloat's fixed spellings instead — "+Inf", "-Inf", the exact
// integer digits of a huge value ("9223372036854775808" for 2^63) —
// and NaN, never integral, its "NaN". Each still parses back (keyRank).
func formatRoundedNumeric(v float64) string {
	if v == math.Trunc(v) {
		if v >= -0x1p63 && v < 0x1p63 {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// groupKeyResult collects the per-record bucket key plus a "used"
// flag used by every streamable grouper's Group implementation. The
// underlying KeyFor returns an ErrGrouperKeyNull sentinel for null
// rows; we translate that to used=false so Group continues to skip
// them silently (matching its long-standing contract).
func keyForOrSkip(g StreamableGrouper, r *Record) (string, bool, error) {
	key, err := g.KeyFor(r)
	if err != nil {
		if isGrouperKeyNull(err) {
			return "", false, nil
		}
		return "", false, err
	}
	return key, true, nil
}

// isGrouperKeyNull recognises the ErrGrouperKeyNull sentinel without
// pulling stderrors into every grouper file.
func isGrouperKeyNull(err error) bool {
	return err == ErrGrouperKeyNull
}

// includeFilter is the ordered replacement for the order-discarding
// membership map that Group.Include used to compile down to. pos maps
// each accepted key to its FIRST occurrence index in the Group.Include
// slice — later duplicates are ignored, so a key buckets once, at its
// first position. A nil *includeFilter means "accept-all", preserving
// byte-identity against the pre-Include bucket set.
//
// rank, set only by keyOrderFilter, carries a grouper's intrinsic key
// order (the keyOrderer hook) for a filter that does NOT constrain
// membership: pos stays empty, so includeAccepts accepts every key and
// active() stays false — the order applies, the bucket set never moves.
type includeFilter struct {
	pos  map[string]int
	rank func(key string) (float64, bool)
}

// buildIncludeFilter materialises Group.Include into an ordered filter.
// Empty / nil Include returns nil — callers MUST treat nil as
// "accept-all" to preserve byte-identity against the pre-Include
// bucket set. Duplicate values keep their first-occurrence index.
func buildIncludeFilter(include []string) *includeFilter {
	if len(include) == 0 {
		return nil
	}
	pos := make(map[string]int, len(include))
	for i, v := range include {
		if _, seen := pos[v]; !seen {
			pos[v] = i
		}
	}
	return &includeFilter{pos: pos}
}

// active reports whether the filter constrains membership. A nil filter
// (accept-all) is inactive.
func (f *includeFilter) active() bool {
	return f != nil && len(f.pos) > 0
}

// index returns the include-order position of key and whether key is a
// member. A nil / inactive filter reports (0, false) — callers use
// active() to decide whether membership matters.
func (f *includeFilter) index(key string) (int, bool) {
	if f == nil {
		return 0, false
	}
	i, ok := f.pos[key]
	return i, ok
}

// includeAccepts reports whether key passes the include filter. nil
// filter accepts every key; non-nil rejects keys outside the set.
func includeAccepts(filter *includeFilter, key string) bool {
	if !filter.active() {
		return true
	}
	_, ok := filter.pos[key]
	return ok
}

// IncludeOrdered is the optional sibling of Grouper for groupers that
// carry a Group.Include inclusion list and can surface it as an ordered
// filter. GROUP_CATEGORY / GROUP_SET_VALUE / GROUP_SET_PER_ELEMENT
// implement it; every other built-in grouper (and any extension grouper
// that does not opt in) is treated as accept-all by includeFilterOf.
type IncludeOrdered interface {
	Grouper
	// IncludeFilter returns the grouper's ordered include filter, or nil
	// when no Include list was supplied (accept-all).
	IncludeFilter() *includeFilter
}

// emissionOrderer is the emission-order hook (the IncludeOrdered
// sibling) for a grouper whose buckets carry an intrinsic order that is
// not alphabetical — GROUP_KMEANS emits cluster_1..cluster_k by
// descending size, so cluster_10 never precedes cluster_2. The order
// rides the same ordered filter Include compiles to, so every emission
// site that honours Include (the grouped exit, a crosstab axis) honours
// it; it never filters membership (the grouper keys only its own
// clusters). Every other grouper is unaffected, byte-identically.
type emissionOrderer interface {
	emissionOrder() *includeFilter
}

// keyOrderer is the ordered-keys hook: a grouper whose bucket keys carry
// an intrinsic order that alphabetical sorting would scramble declares it
// here, and every emission site — the grouped Data rows (buffered,
// streamed, sharded), a Request.Groups composite, a crosstab axis on both
// the buffered and the fused arm, grouped matrices — emits its buckets in
// that order. GROUP_QUANTILE ranks by bucket id (D1…D10, never D1, D10,
// D2), GROUP_RANGE by its numeric low edge ("-20--10" before "-10-0"
// before "0-10"), GROUP_ROUNDED by its key's value ("-5", "9.5", "10"),
// GROUP_NUMERIC_RANGES by supplied range index, unmatched last, and
// GROUP_CATEGORY over a non-dictionary field by its key's value ("2"
// before "10"; keyOrderGate turns it off over a categorical); keys
// themselves never change. keyRank returns key's
// ascending sort position and false for a key the grouper never mints
// (such a straggler sorts after every ranked key, alphabetically); equal
// ranks tie-break alphabetically. The rank must derive from the key and
// the grouper's configuration alone — never from the records it saw — so
// a fresh instance (a shard merge, the fused arm, a whole-set crosstab
// axis) orders exactly as the instance that partitioned. An explicit
// Group.Include (the include-ordered groupers, any crosstab axis) and an
// explicit Request.Sort both win over it; a grouper with neither the hook
// nor an include list stays alphabetical, byte-identically.
type keyOrderer interface {
	keyRank(key string) (float64, bool)
}

// keyOrderGate is keyOrderer's optional switch, for a grouper whose
// keys carry an intrinsic order under some configurations only
// (GROUP_CATEGORY: over a numeric field, never over a dictionary
// categorical). keyOrdered false means no key order at all — nil, the
// alphabetical path, byte-identically — decided from the grouper's
// configuration alone.
type keyOrderGate interface {
	keyOrdered() bool
}

// KeyRankSource is keyOrderer's exported twin for a grouper the engine
// did not build: the root adapter of an extension grouper implements it
// and forwards the embedder's extend.KeyRanker. KeyRankFunc returns the
// rank (keyRank's contract: from the key and the configuration alone)
// or nil when the adapted value declares none — nil is no key order,
// the alphabetical path, byte-identically.
type KeyRankSource interface {
	KeyRankFunc() func(key string) (float64, bool)
}

// keyOrderFilter returns g's intrinsic key order as an ordering-only
// filter, or nil when g implements neither keyOrderer nor a non-nil
// KeyRankSource (nil g included) or its keyOrderGate is off.
func keyOrderFilter(g Grouper) *includeFilter {
	if gate, ok := g.(keyOrderGate); ok && !gate.keyOrdered() {
		return nil
	}
	if ko, ok := g.(keyOrderer); ok {
		return &includeFilter{rank: ko.keyRank}
	}
	if src, ok := g.(KeyRankSource); ok {
		if rank := src.KeyRankFunc(); rank != nil {
			return &includeFilter{rank: rank}
		}
	}
	return nil
}

// axisOrderFilter is the emission order of one crosstab axis position:
// its explicit Include list when supplied, else the position grouper's
// intrinsic key order (keyOrderer), else nil (alphabetical). g may be nil.
func axisOrderFilter(grp *types.Group, g Grouper) *includeFilter {
	if f := buildIncludeFilter(grp.Include); f != nil {
		return f
	}
	return keyOrderFilter(g)
}

// less reports whether key a emits before key b under f. A filter that
// constrains membership orders members by include index, before any
// non-member straggler (alphabetical among themselves); an ordering-only
// filter orders ranked keys by ascending rank, before unranked keys, with
// rank ties and unranked keys alphabetical; a nil filter is alphabetical.
func (f *includeFilter) less(a, b string) bool {
	if f.active() {
		ia, aok := f.pos[a]
		ib, bok := f.pos[b]
		switch {
		case aok && bok:
			return ia < ib
		case aok != bok:
			return aok
		}
		return a < b
	}
	if f != nil && f.rank != nil {
		ra, aok := f.rank(a)
		rb, bok := f.rank(b)
		switch {
		case aok && bok && ra != rb:
			return ra < rb
		case aok != bok:
			return aok
		}
	}
	return a < b
}

// ordered reports whether f imposes any non-alphabetical order.
func (f *includeFilter) ordered() bool {
	return f.active() || (f != nil && f.rank != nil)
}

// grouperWarner is a grouper that raises Response-level warnings from
// its Group pass (GROUP_KMEANS's non-convergence).
type grouperWarner interface {
	warnings() []*types.ResponseWarning
}

// GrouperWarnings returns grouper's Response-level warnings (nil for a
// grouper that raises none).
func GrouperWarnings(grouper any) []*types.ResponseWarning {
	if w, ok := grouper.(grouperWarner); ok {
		return w.warnings()
	}
	return nil
}

// refitWarnings returns the warnings of a params.fit "within" grouper g
// refitted over ONE outer-segment bucket (internal/groupfit), each
// stamped with that segment: details.group_key = outer (the tuple of
// the groupers before it — plain groups' prefix, a crosstab row tuple
// plus column prefix) and the message suffixed with it. One warning per
// refit and code, never collapsed: each bucket's fit stops at its own
// iteration count, the per-group convention of grouped tests
// (sparseTestResult). The outermost position never refits — its
// "within" is the whole-set fit, whose warnings stay unstamped exactly
// as under "global" — so outer is never empty. Plain groups and both
// crosstab axes (hence every Compose slot) route their refits through
// here, so they raise the same warning set.
func refitWarnings(g Grouper, outer types.AxisKey) []*types.ResponseWarning {
	ws := GrouperWarnings(g)
	if len(ws) == 0 {
		return nil
	}
	out := make([]*types.ResponseWarning, 0, len(ws))
	for _, w := range ws {
		details := make(map[string]any, len(w.Details)+1)
		for k, v := range w.Details {
			details[k] = v
		}
		details["group_key"] = append(types.AxisKey{}, outer...)
		out = append(out, &types.ResponseWarning{
			Code:    w.Code,
			Message: fmt.Sprintf("%s (fit within group %v)", w.Message, []any(outer)),
			Details: details,
		})
	}
	return out
}

// stringsAxisKey is tuple as a types.AxisKey (the GroupKey shape).
func stringsAxisKey(tuple []string) types.AxisKey {
	out := make(types.AxisKey, len(tuple))
	for i, k := range tuple {
		out[i] = k
	}
	return out
}

// includeFilterOf extracts the emission order of a grouper's buckets —
// its fitted emission order (emissionOrderer) first, then an active
// include list (IncludeOrdered), then its intrinsic key order
// (keyOrderer, or an extension grouper's KeyRankSource) — returning nil
// for a grouper with none of them (sort.Strings via orderKeysByInclude).
func includeFilterOf(g Grouper) *includeFilter {
	if eo, ok := g.(emissionOrderer); ok {
		return eo.emissionOrder()
	}
	if io, ok := g.(IncludeOrdered); ok {
		if f := io.IncludeFilter(); f.active() {
			return f
		}
	}
	return keyOrderFilter(g)
}

// orderKeysByInclude returns keys ordered for bucket emission. A nil
// filter funnels through sort.Strings — the byte-identity guarantee for
// the no-include path. An active filter sorts present member keys by
// their include index (first-occurrence order); any non-member straggler
// (which should not occur once KeyFor filters non-members, but is guarded
// defensively) sorts alphabetically after all members. An ordering-only
// filter (keyOrderer) sorts by the grouper's key rank (includeFilter.less).
// keys is not mutated — a fresh slice is returned.
func orderKeysByInclude(f *includeFilter, keys []string) []string {
	out := make([]string, len(keys))
	copy(out, keys)
	if !f.ordered() {
		sort.Strings(out)
		return out
	}
	sort.SliceStable(out, func(i, j int) bool { return f.less(out[i], out[j]) })
	return out
}

// streamableGroup is the shared Group() implementation for streamable
// groupers — pass-1 computes per-record keys via KeyFor, pass-2 fills
// pre-sized per-key slices. Lifted so categoryGrouper / roundedGrouper /
// rangeGrouper / dateGrouper share the exact same partition shape and
// no key-format logic is duplicated.
func streamableGroup(g StreamableGrouper, records []*Record) (map[string][]*Record, error) {
	keys := make([]string, len(records))
	used := make([]bool, len(records))
	counts := make(map[string]int)
	for i, r := range records {
		key, ok, err := keyForOrSkip(g, r)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		keys[i] = key
		used[i] = true
		counts[key]++
	}
	groups := make(map[string][]*Record, len(counts))
	for k, n := range counts {
		groups[k] = make([]*Record, 0, n)
	}
	for i, r := range records {
		if !used[i] {
			continue
		}
		groups[keys[i]] = append(groups[keys[i]], r)
	}
	return groups, nil
}

type categoryGrouper struct {
	schema  *encoding.Schema
	field   string
	include *includeFilter
	// numericKeys reports that every key KeyFor mints is a formatted
	// number (formatRoundedNumeric): the field is no dictionary
	// categorical in the schema — a number, a date part, a decimal, a
	// derived numeric column. A schema-time verdict (the same branch
	// KeyFor takes), never a look at the data; it turns the keyOrderer
	// rank on (#788).
	numericKeys bool

	// liveBuckets mirrors the post-Group / post-KeyForRow state so
	// Components() can emit per-bucket counts without re-scanning the
	// record set. Group() populates the full map from streamableGroup's
	// per-key bucket slices; KeyForRow increments per filter-passing
	// record on the streaming path. KeyFor itself does NOT touch the
	// counter (the fused crosstab path drives KeyFor directly and does
	// not feed Response.Components.Groupers today) — this keeps the
	// equivalence test in grouper_keyfor_test.go from double-counting
	// rows that flow through both Group() and bare KeyFor.
	liveBuckets map[string]int
}

func newCategoryGrouper(grp *types.Group, schema *encoding.Schema) (Grouper, error) {
	// GROUP_CATEGORY partitions on Record.NumericValue, which refuses set
	// columns. Bucketing the mask's float echo was a plausible wrong
	// partition; dropping every row after the refusal is a plausible empty
	// one. Both are silent, so it refuses here and declares
	// nonSetFieldTypes in internal/descriptor/capabilities_groupers.go.
	if err := rejectSetFieldForNumericGrouper(grp, schema); err != nil {
		return nil, err
	}
	return &categoryGrouper{
		schema:      schema,
		field:       grp.Field,
		include:     buildIncludeFilter(grp.Include),
		numericKeys: !dictionaryCategorical(schema, grp.Field),
	}, nil
}

// dictionaryCategorical reports whether field is a categorical field
// carrying its dictionary in schema — the fields whose GROUP_CATEGORY
// keys are labels (categoryGrouper.KeyFor). Every other field keys by
// its formatted number.
func dictionaryCategorical(schema *encoding.Schema, field string) bool {
	if schema == nil {
		return false
	}
	f := schema.Field(field)
	return f != nil && f.Type.IsCategorical() && f.Dictionary != nil
}

// keyRank implements keyOrderer: over a field whose keys are formatted
// numbers (numericKeys — an integer column, an ATTR_DATE_PART hour or
// weekday, a decimal) a key ranks by its value, so buckets emit
// "0", "1", "2", …, "10" where alphabetical order put "10" before "2"
// and scrambled the negatives — as GROUP_ROUNDED's keys rank. A key
// that does not parse, or NaN, is unranked (after every ranked key,
// alphabetically). A label key (a dictionary categorical) is never
// ranked: keyOrdered turns the hook off and the order stays
// alphabetical, byte-identically.
func (g *categoryGrouper) keyRank(key string) (float64, bool) {
	if !g.numericKeys {
		return 0, false
	}
	v, err := strconv.ParseFloat(key, 64)
	if err != nil || math.IsNaN(v) {
		return 0, false
	}
	return v, true
}

// keyOrdered implements keyOrderGate: only numeric keys carry an
// intrinsic order.
func (g *categoryGrouper) keyOrdered() bool { return g.numericKeys }

// KeyFor implements StreamableGrouper.KeyFor. Categorical fields resolve
// the wire-format dictionary index to its label; non-categorical numeric
// fields stringify the value via formatRoundedNumeric so the output
// matches the historical Group() partition key byte-for-byte.
func (g *categoryGrouper) KeyFor(r *Record) (string, error) {
	v, ok := r.NumericValue(g.field)
	if !ok {
		return "", ErrGrouperKeyNull
	}
	var key string
	if g.schema != nil {
		if f := g.schema.Field(g.field); f != nil && f.Type.IsCategorical() && f.Dictionary != nil {
			// An index outside the (widened) dictionary is corrupt
			// record data: refused, never minted as a numeric-key
			// group (U51 E5-S8).
			if err := encx.CategoricalIndexFault(f, v); err != nil {
				return "", err
			}
			key = f.Dictionary.Resolve(uint32(v))
			if key == "" {
				// An in-range entry whose label is the empty string.
				key = strconv.FormatUint(uint64(uint32(v)), 10)
			}
		}
	}
	if key == "" {
		key = formatRoundedNumeric(v)
	}
	if !includeAccepts(g.include, key) {
		return "", ErrGrouperKeyNull
	}
	return key, nil
}

// KeyForRow delegates to KeyFor — single source of truth for the
// category bucket key format. The field argument is accepted for
// StreamingGrouper compatibility; runtime callers always pass
// grp.Field which matches g.field by construction. Bumps the
// per-bucket live counter on success so MetaGrouper.Components()
// has a populated map after the streaming iteration terminates.
func (g *categoryGrouper) KeyForRow(r *Record, _ string) (string, bool, error) {
	key, ok, err := keyForOrSkip(g, r)
	if err != nil || !ok {
		return key, ok, err
	}
	if g.liveBuckets == nil {
		g.liveBuckets = make(map[string]int)
	}
	g.liveBuckets[key]++
	return key, ok, nil
}

func (g *categoryGrouper) Group(records []*Record, field string) (map[string][]*Record, error) {
	groups, err := streamableGroup(g, records)
	if err != nil {
		return nil, err
	}
	// Mirror the bucket population into liveBuckets so Components()
	// can emit per-bucket counts on the buffered path. Allocates
	// exactly len(groups) entries — no oversize, no resizing.
	g.liveBuckets = make(map[string]int, len(groups))
	for k, v := range groups {
		g.liveBuckets[k] = len(v)
	}
	return groups, nil
}

// Components implements MetaGrouper. Returns the per-grouper schema
// declared in internal/descriptor/capabilities_groupers.go for GROUP_CATEGORY:
// {dict_size, buckets: [{key, label, count}]}. dict_size is the
// cardinality of the schema's categorical dictionary on the partition
// field (zero for non-categorical fields). buckets are sorted by key
// for deterministic emission; key and label match the bucket
// identity, which IS the dictionary label for categorical fields and
// the stringified numeric value for non-categorical inputs.
//
// Reads g.liveBuckets, populated by Group() (buffered) or KeyForRow
// (streaming). Returns an empty buckets slice (not nil) when no rows
// were observed so the emitted shape stays consistent across cohorts.
// The universal floor ({total_n, n_null}) is filled by the orchestrator
// — Components() returns operator-specific keys only.
func (g *categoryGrouper) Components() (map[string]any, error) {
	dictSize := 0
	if g.schema != nil {
		if f := g.schema.Field(g.field); f != nil && f.Type.IsCategorical() && f.Dictionary != nil {
			dictSize = f.Dictionary.Count()
		}
	}

	// Order bucket keys for deterministic emission — the grouper's
	// emission order (includeFilterOf): include order when an Include
	// list is active, else numeric order over numeric keys (keyRank),
	// otherwise sort.Strings (byte-identity for a label field). An empty live map collapses to an empty
	// buckets slice — not nil, since downstream JSON consumers prefer a
	// concrete `[]` over `null`.
	keys := make([]string, 0, len(g.liveBuckets))
	for k := range g.liveBuckets {
		keys = append(keys, k)
	}
	keys = orderKeysByInclude(includeFilterOf(g), keys)

	buckets := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		buckets = append(buckets, map[string]any{
			"key":   k,
			"label": k,
			"count": g.liveBuckets[k],
		})
	}
	return map[string]any{
		"dict_size": dictSize,
		"buckets":   buckets,
	}, nil
}

// IncludeFilter implements IncludeOrdered.
func (g *categoryGrouper) IncludeFilter() *includeFilter { return g.include }

// roundedBucketStat tracks the per-bucket aggregates Components()
// emits for GROUP_ROUNDED: the rounded scalar value (low) and the
// row count. The "high" boundary collapses to the same scalar for
// GROUP_ROUNDED (rounded values are points on the value axis, not
// half-open ranges — the Components contract still emits {low,
// high} for caller parity with GROUP_RANGE).
type roundedBucketStat struct {
	low   float64
	count int
}

type roundedGrouper struct {
	field    string
	interval float64

	// liveBuckets mirrors the post-Group / post-KeyForRow state so
	// Components() can emit per-bucket counts + rounded edges without
	// re-scanning the record set. Keyed by the same bucket string the
	// grouper emits via KeyFor so the buffered + streaming code paths
	// share a single source of truth.
	liveBuckets map[string]roundedBucketStat
}

func newRoundedGrouper(grp *types.Group, schema *encoding.Schema) (Grouper, error) {
	if err := rejectSetFieldForNumericGrouper(grp, schema); err != nil {
		return nil, err
	}
	// The interval rule is internal/opconfig's, the one predict calls:
	// a negative interval is refused, an unset (0) one defaults to 1.
	iv, cerr := opconfig.GroupInterval(grp.Type, grp.Interval)
	if cerr != nil {
		return nil, cerr
	}
	grp.Interval = iv
	return &roundedGrouper{field: grp.Field, interval: grp.Interval}, nil
}

// KeyFor implements StreamableGrouper.KeyFor. Floor-rounds the value to
// the configured interval and emits the stringified rounded value via
// formatRoundedNumeric — identical to today's Group() partition key.
func (g *roundedGrouper) KeyFor(r *Record) (string, error) {
	v, ok := r.NumericValue(g.field)
	if !ok {
		return "", ErrGrouperKeyNull
	}
	rounded := math.Floor(v/g.interval) * g.interval
	return formatRoundedNumeric(rounded), nil
}

// keyRank implements keyOrderer: a rounded key ranks by its numeric
// value, so buckets emit ascending — "-5", "9.5", "10" — where
// alphabetical order would put "10" before "9.5" and scramble the
// negatives. formatRoundedNumeric writes shortest-exact decimals, so the
// key round-trips; a key that does not parse, or NaN, is unranked.
func (g *roundedGrouper) keyRank(key string) (float64, bool) {
	v, err := strconv.ParseFloat(key, 64)
	if err != nil || math.IsNaN(v) {
		return 0, false
	}
	return v, true
}

// KeyForRow folds a single observation into the live components state
// after delegating bucket-key derivation to KeyFor. Mirrors the
// categoryGrouper / dateGrouper pattern so MetaGrouper.Components()
// can emit per-bucket counts on the streaming path.
func (g *roundedGrouper) KeyForRow(r *Record, _ string) (string, bool, error) {
	key, ok, err := keyForOrSkip(g, r)
	if err != nil || !ok {
		return key, ok, err
	}
	v, ok2 := r.NumericValue(g.field)
	if !ok2 {
		return key, ok, nil
	}
	if g.liveBuckets == nil {
		g.liveBuckets = make(map[string]roundedBucketStat)
	}
	rounded := math.Floor(v/g.interval) * g.interval
	stat := g.liveBuckets[key]
	stat.low = rounded
	stat.count++
	g.liveBuckets[key] = stat
	return key, ok, nil
}

func (g *roundedGrouper) Group(records []*Record, field string) (map[string][]*Record, error) {
	groups, err := streamableGroup(g, records)
	if err != nil {
		return nil, err
	}
	// Mirror the bucket population into liveBuckets so Components()
	// can emit per-bucket counts + rounded edges on the buffered path.
	// Re-derive count from len(slice) and pull the rounded scalar from
	// the first row of each bucket (every row in a bucket rounds to
	// the same value by construction).
	g.liveBuckets = make(map[string]roundedBucketStat, len(groups))
	for key, bucket := range groups {
		if len(bucket) == 0 {
			continue
		}
		for _, r := range bucket {
			v, ok := r.NumericValue(field)
			if !ok {
				continue
			}
			rounded := math.Floor(v/g.interval) * g.interval
			g.liveBuckets[key] = roundedBucketStat{low: rounded, count: len(bucket)}
			break
		}
	}
	return groups, nil
}

// Components implements MetaGrouper. Returns the per-grouper schema
// declared in internal/descriptor/capabilities_groupers.go for GROUP_ROUNDED:
// {precision, edges: [...], buckets: [{key, low, high, count}]}.
// precision is the rounding increment (Group.Interval). edges are the
// sorted rounded scalars, one per bucket. Per-bucket low == high ==
// the rounded scalar — rounded values are points on the value axis,
// not half-open ranges; {low, high} stays in the emitted shape for
// caller parity with GROUP_RANGE.
//
// Reads g.liveBuckets, populated by Group() (buffered) or KeyForRow
// (streaming). Returns an empty buckets / edges slice (not nil) when
// no rows were observed so the emitted shape stays consistent across
// cohorts. The universal floor ({total_n, n_null}) is filled by the
// orchestrator.
func (g *roundedGrouper) Components() (map[string]any, error) {
	keys := make([]string, 0, len(g.liveBuckets))
	for k := range g.liveBuckets {
		keys = append(keys, k)
	}
	// Sort by the bucket's rounded scalar (numerically), not by string
	// key — keeps edges ascending and matches the GROUP_RANGE shape.
	sort.SliceStable(keys, func(i, j int) bool {
		return g.liveBuckets[keys[i]].low < g.liveBuckets[keys[j]].low
	})

	buckets := make([]map[string]any, 0, len(keys))
	edges := make([]float64, 0, len(keys))
	for _, k := range keys {
		stat := g.liveBuckets[k]
		buckets = append(buckets, map[string]any{
			"key":   k,
			"low":   stat.low,
			"high":  stat.low,
			"count": stat.count,
		})
		edges = append(edges, stat.low)
	}
	return map[string]any{
		"precision": g.interval,
		"edges":     edges,
		"buckets":   buckets,
	}, nil
}

// rangeBucketStat tracks the per-bucket aggregates Components() emits
// for GROUP_RANGE: the half-open [low, high) boundaries and the row
// count. low is the floor-rounded bucket start; high is low+interval
// (subject to the same FP drift the KeyFor partition key exhibits).
type rangeBucketStat struct {
	low   float64
	high  float64
	count int
}

type rangeGrouper struct {
	field    string
	interval float64

	// liveBuckets mirrors the post-Group / post-KeyForRow state so
	// Components() can emit per-bucket counts + edges without re-
	// scanning the record set. Keyed by the same bucket string the
	// grouper emits via KeyFor so the buffered + streaming code paths
	// share a single source of truth.
	liveBuckets map[string]rangeBucketStat
	// rangeMin / rangeMax / liveRangeSet capture the smallest /
	// largest non-null value observed. The grouper has no configured
	// range bounds today, so these mirror the data: every observed
	// value falls inside [rangeMin, rangeMax] by definition, and
	// underflow_count / overflow_count stay at zero.
	rangeMin     float64
	rangeMax     float64
	liveRangeSet bool
	// underflowCount / overflowCount stay at zero on the current
	// rangeGrouper (auto-detected bounds), but the schema requires
	// the keys. Tracked as fields so a future configured-range
	// extension can populate them without touching Components().
	underflowCount int
	overflowCount  int
}

func newRangeGrouper(grp *types.Group, schema *encoding.Schema) (Grouper, error) {
	if err := rejectSetFieldForNumericGrouper(grp, schema); err != nil {
		return nil, err
	}
	// The interval rule is internal/opconfig's, the one predict calls:
	// a negative interval is refused, an unset (0) one defaults to 1.
	iv, cerr := opconfig.GroupInterval(grp.Type, grp.Interval)
	if cerr != nil {
		return nil, cerr
	}
	grp.Interval = iv
	return &rangeGrouper{field: grp.Field, interval: grp.Interval}, nil
}

// KeyFor implements StreamableGrouper.KeyFor. Emits a "lo-hi" range
// string covering the half-open bin [low, low+interval). low+interval
// can drift due to FP error on non-power-of-two intervals; the format
// matches the historical Group() output exactly because both call into
// formatRoundedNumeric on identical inputs.
func (g *rangeGrouper) KeyFor(r *Record) (string, error) {
	v, ok := r.NumericValue(g.field)
	if !ok {
		return "", ErrGrouperKeyNull
	}
	low := float64(math.Floor(v/g.interval) * g.interval)
	high := low + g.interval
	return formatRoundedNumeric(low) + "-" + formatRoundedNumeric(high), nil
}

// keyRank implements keyOrderer: a "lo-hi" bucket key ranks by its
// numeric low edge, so buckets emit ascending — "-20--10", "-10-0",
// "0-10", "10-20" — where alphabetical order would put "10-20" before
// "2-4" and scramble the negatives. The low edge is the text before the
// first '-' past a leading sign; it round-trips exactly
// (formatRoundedNumeric writes shortest-exact decimals, never an
// exponent). A key that does not parse, or a NaN edge, is unranked.
func (g *rangeGrouper) keyRank(key string) (float64, bool) {
	return rangeKeyLow(key)
}

// rangeKeyLow parses the low edge of a GROUP_RANGE "lo-hi" key.
func rangeKeyLow(key string) (float64, bool) {
	if len(key) < 3 {
		return 0, false
	}
	i := strings.IndexByte(key[1:], '-')
	if i < 0 {
		return 0, false
	}
	low, err := strconv.ParseFloat(key[:i+1], 64)
	if err != nil || math.IsNaN(low) {
		return 0, false
	}
	return low, true
}

// KeyForRow folds a single observation into the live components state
// after delegating bucket-key derivation to KeyFor. Mirrors the
// categoryGrouper / dateGrouper pattern so MetaGrouper.Components()
// can emit per-bucket counts + range_min/max on the streaming path.
func (g *rangeGrouper) KeyForRow(r *Record, _ string) (string, bool, error) {
	key, ok, err := keyForOrSkip(g, r)
	if err != nil || !ok {
		return key, ok, err
	}
	v, ok2 := r.NumericValue(g.field)
	if !ok2 {
		return key, ok, nil
	}
	g.trackRangeRow(v, key)
	return key, ok, nil
}

// trackRangeRow folds a single (value, bucket key) observation into the
// range grouper's live components state. Called once per row-producing
// observation by both Group() (buffered) and KeyForRow (streaming) so
// the two code paths fill liveBuckets / rangeMin / rangeMax identically.
func (g *rangeGrouper) trackRangeRow(v float64, key string) {
	if g.liveBuckets == nil {
		g.liveBuckets = make(map[string]rangeBucketStat)
	}
	stat, exists := g.liveBuckets[key]
	if !exists {
		low := float64(math.Floor(v/g.interval) * g.interval)
		stat = rangeBucketStat{low: low, high: low + g.interval}
	}
	stat.count++
	g.liveBuckets[key] = stat
	if !g.liveRangeSet || v < g.rangeMin {
		g.rangeMin = v
	}
	if !g.liveRangeSet || v > g.rangeMax {
		g.rangeMax = v
	}
	g.liveRangeSet = true
}

func (g *rangeGrouper) Group(records []*Record, field string) (map[string][]*Record, error) {
	groups, err := streamableGroup(g, records)
	if err != nil {
		return nil, err
	}
	// Mirror the bucket population into liveBuckets. Group()'s
	// streamableGroup path discards the per-key counts after building
	// the per-key slices, so we walk each bucket's rows once to derive
	// the bucket boundaries (every row in a bucket shares the same
	// floor-rounded low by construction) and feed range_min / range_max.
	g.liveBuckets = make(map[string]rangeBucketStat, len(groups))
	g.liveRangeSet = false
	for key, bucket := range groups {
		if len(bucket) == 0 {
			continue
		}
		for _, r := range bucket {
			v, ok := r.NumericValue(field)
			if !ok {
				continue
			}
			g.trackRangeRow(v, key)
		}
	}
	return groups, nil
}

// Components implements MetaGrouper. Returns the per-grouper schema
// declared in internal/descriptor/capabilities_groupers.go for GROUP_RANGE:
// {interval, range_min, range_max, n_buckets, edges: [...], buckets:
// [{key, low, high, count}], underflow_count, overflow_count}.
// interval mirrors the configured Group.Interval. range_min /
// range_max are the smallest / largest non-null values observed (the
// rangeGrouper has no configured range bounds today; embedders that
// add a configured-range extension fill the overflow / underflow
// counters via trackRangeRow's existing fields).
//
// edges are the sorted unique bucket boundaries — sorted ascending
// lows plus the top bucket's high — giving callers a complete bin
// edge list (n_buckets + 1 entries when buckets are non-adjacent,
// fewer when the inner highs collapse onto neighbouring lows).
//
// Reads g.liveBuckets, populated by Group() (buffered) or KeyForRow
// (streaming). Returns empty slices (not nil) when no rows were
// observed so the emitted shape stays consistent across cohorts. The
// universal floor ({total_n, n_null}) is filled by the orchestrator.
func (g *rangeGrouper) Components() (map[string]any, error) {
	keys := make([]string, 0, len(g.liveBuckets))
	for k := range g.liveBuckets {
		keys = append(keys, k)
	}
	// Sort by bucket's low edge (numerically) so the emitted buckets +
	// edges list ascend monotonically regardless of the lexical key
	// shape (negative bins like "-20--10" must order before "-10-0").
	sort.SliceStable(keys, func(i, j int) bool {
		return g.liveBuckets[keys[i]].low < g.liveBuckets[keys[j]].low
	})

	buckets := make([]map[string]any, 0, len(keys))
	edges := make([]float64, 0, len(keys)+1)
	for i, k := range keys {
		stat := g.liveBuckets[k]
		buckets = append(buckets, map[string]any{
			"key":   k,
			"low":   stat.low,
			"high":  stat.high,
			"count": stat.count,
		})
		edges = append(edges, stat.low)
		// Append the top-bucket high to close the edge list. Interior
		// highs collapse onto the next bucket's low by construction
		// (low_{i+1} = low_i + interval = high_i) so emitting the
		// single trailing high keeps the edge list deduplicated and
		// monotonically ascending.
		if i == len(keys)-1 {
			edges = append(edges, stat.high)
		}
	}

	rangeMin := 0.0
	rangeMax := 0.0
	if g.liveRangeSet {
		rangeMin = g.rangeMin
		rangeMax = g.rangeMax
	}

	return map[string]any{
		"interval":        g.interval,
		"range_min":       rangeMin,
		"range_max":       rangeMax,
		"n_buckets":       len(buckets),
		"edges":           edges,
		"buckets":         buckets,
		"underflow_count": g.underflowCount,
		"overflow_count":  g.overflowCount,
	}, nil
}

// quantileBucketStat tracks the per-bucket aggregates Components()
// emits for GROUP_QUANTILE: the [low, high] value range and the row
// count. Bracket bounds are inclusive at both ends in the strict-
// streaming sense (the lowest value in the bucket is "low", the
// highest is "high"); adjacent buckets share an edge by construction.
type quantileBucketStat struct {
	low   float64
	high  float64
	count int
}

type quantileGrouper struct {
	buckets int

	// weight is the slot's stamped weight (processing.StampWeightsWith;
	// nil when unweighted): the buckets are then cut at the weighted
	// order statistics (weightedBuckets).
	weight *types.WeightSpec

	// frozen* mirrors stamp the post-Group state so Components() can
	// emit operator-specific keys without re-scanning the record set.
	// GROUP_QUANTILE is non-mergeable (needs a sorted view of the full
	// input) — streaming chunks MUST NOT emit components per the
	// per-chunk omission contract. The runtime's terminal buffered
	// flush is the only call site that observes a populated frozen
	// state; calls before Group() collapse to (nil, nil) per the
	// universal-floor convention.
	frozenFinalized bool
	frozenBuckets   []quantileBucketStat
	frozenKeys      []string
	frozenEdges     []float64
}

func newQuantileGrouper(grp *types.Group, schema *encoding.Schema) (Grouper, error) {
	if err := rejectSetFieldForNumericGrouper(grp, schema); err != nil {
		return nil, err
	}
	if _, err := groupfit.Parse(grp.Type, grp.Params); err != nil {
		return nil, err
	}
	// The bucket-count rule is internal/opconfig's, the one predict
	// calls: a negative, NaN, fractional or oversized interval is
	// refused, an unset (0) one defaults to 4.
	buckets, cerr := opconfig.QuantileBuckets(grp.Type, grp.Interval)
	if cerr != nil {
		return nil, cerr
	}
	return &quantileGrouper{buckets: buckets, weight: grp.Weight.Spec()}, nil
}

// quantileMethod returns the interpolation method label emitted on
// Components(). Kept in sync with AGG_PERCENTILE's percentileMethodLinear
// so a single rename re-aligns both surfaces.
func quantileMethod() string {
	return percentileMethodLinear
}

type indexedValue struct {
	record *Record
	value  float64
}

// quantileGrouper deliberately does NOT implement StreamableGrouper.
// Bucket assignment depends on a sorted view of the full record set
// (each row's rank is set by every other row's value), so per-record
// KeyFor would lie. The fused crosstab path detects the missing
// interface via type assertion and falls back to the buffered
// PartitionByAxis route.

func (g *quantileGrouper) Group(records []*Record, field string) (map[string][]*Record, error) {
	groups := make(map[string][]*Record)

	// Reset frozen state on every Group() call so re-use of the
	// grouper instance does not surface stale buckets / edges.
	g.frozenFinalized = true
	g.frozenBuckets = nil
	g.frozenKeys = nil
	g.frozenEdges = nil

	// Collect non-null (record, value) pairs.
	items := make([]indexedValue, 0, len(records))
	for _, r := range records {
		v, ok := r.NumericValue(field)
		if !ok {
			continue
		}
		items = append(items, indexedValue{record: r, value: v})
	}

	n := len(items)
	if n == 0 {
		return groups, nil
	}

	// Sort by value.
	sort.Slice(items, func(i, j int) bool {
		return items[i].value < items[j].value
	})

	prefix := quantileKeyPrefix(g.buckets)

	// Each sorted item's bucket: rank·buckets/n unweighted, the
	// weighted order-statistic cut under a weight (weightedBuckets).
	bucketOf := make([]int, n)
	if g.weight != nil {
		g.weightedBuckets(items, bucketOf)
	} else {
		for rank := range n {
			bucketOf[rank] = rank * g.buckets / n
		}
	}

	// Pass 1: count records per bucket.
	bucketCounts := make([]int, g.buckets)
	for rank := range n {
		bucket := bucketOf[rank]
		if bucket >= g.buckets {
			bucket = g.buckets - 1
		}
		bucketCounts[bucket]++
	}

	// Pre-allocate per-key slices to known final size.
	bucketKeys := make([]string, g.buckets)
	for b := 0; b < g.buckets; b++ {
		if bucketCounts[b] == 0 {
			continue
		}
		key := prefix + strconv.Itoa(b+1)
		bucketKeys[b] = key
		groups[key] = make([]*Record, 0, bucketCounts[b])
	}

	// Track per-bucket low/high in rank order. Items are sorted, so
	// the first item to land in a bucket sets the low; the last sets
	// the high. Stash on a parallel slice indexed by bucket id.
	stats := make([]quantileBucketStat, g.buckets)
	statsSet := make([]bool, g.buckets)

	// Pass 2: assign each item to its pre-sized bucket, stamping
	// the per-bucket {low, high} as we go.
	for rank, item := range items {
		bucket := bucketOf[rank]
		if bucket >= g.buckets {
			bucket = g.buckets - 1
		}
		key := bucketKeys[bucket]
		groups[key] = append(groups[key], item.record)
		if !statsSet[bucket] {
			stats[bucket].low = item.value
			statsSet[bucket] = true
		}
		stats[bucket].high = item.value
		stats[bucket].count++
	}

	// Stamp frozen mirrors in bucket-id order so Components() emits
	// the buckets sorted by ascending value. Empty buckets are
	// dropped — the grouper never partitions a row into them.
	keys := make([]string, 0, g.buckets)
	bucketStats := make([]quantileBucketStat, 0, g.buckets)
	edges := make([]float64, 0, g.buckets+1)
	for b := 0; b < g.buckets; b++ {
		if !statsSet[b] {
			continue
		}
		keys = append(keys, bucketKeys[b])
		bucketStats = append(bucketStats, stats[b])
		edges = append(edges, stats[b].low)
	}
	// Close the edge list with the top bucket's high so callers have
	// the complete cutpoint sequence. Mirrors GROUP_RANGE's emission.
	if len(bucketStats) > 0 {
		edges = append(edges, bucketStats[len(bucketStats)-1].high)
	}
	g.frozenKeys = keys
	g.frozenBuckets = bucketStats
	g.frozenEdges = edges

	return groups, nil
}

// quantileKeyPrefix is the bucket-key prefix for a bucket count: Q
// (quartiles), D (deciles), P (percentiles), else B.
func quantileKeyPrefix(buckets int) string {
	switch buckets {
	case 4:
		return "Q"
	case 10:
		return "D"
	case 100:
		return "P"
	}
	return "B"
}

// keyRank implements keyOrderer: a bucket key ranks by its 1-based
// bucket id, so deciles emit D1, D2, …, D10 (never D1, D10, D2). A key
// not of the form <prefix><1..buckets> is unranked.
func (g *quantileGrouper) keyRank(key string) (float64, bool) {
	prefix := quantileKeyPrefix(g.buckets)
	rest, ok := strings.CutPrefix(key, prefix)
	if !ok {
		return 0, false
	}
	id, err := strconv.Atoi(rest)
	if err != nil || id < 1 || id > g.buckets {
		return 0, false
	}
	return float64(id), true
}

// weightedBuckets writes, for each value-sorted item, its bucket under
// the slot weight — the weighted generalisation of rank·buckets/n that
// cuts at the U11 weighted order statistic (Hmisc wtd.quantile, the
// AGG_PERCENTILE rule): with C the cumulative weight through an item
// (probability weights rescaled so Σw = the contributing row count n,
// Hmisc normwt = TRUE; frequency weights raw; snapped to an integer
// within 1e-9, snapCumWeights) and W the total, the item's bucket is
// ⌊⌊C − 1⌋·buckets / W⌋. Equivalently, bucket b opens at the order
// statistic x₍ᵣ₎ with r = ⌈b·W / buckets⌉ — the first item whose
// cumulative weight reaches the 1-based rank r + 1 (quantileOrderIndex)
// — so a heavy row spanning a cut lands in the higher bucket, its last
// expanded copy's. At w ≡ 1, C = rank + 1 and W = n, which is
// rank·buckets/n exactly. Under frequency weights an item's bucket is
// the bucket of its last copy on the expanded rows; under probability
// weights the rescale makes the buckets invariant to multiplying every
// weight by a constant. A row whose weight is
// invalid or zero carries no mass but is still bucketed by its value
// (the bucket of the item before it; the first bucket when none); the
// bucket `count` stays a raw row count. All-zero mass puts every row in
// the first bucket.
func (g *quantileGrouper) weightedBuckets(items []indexedValue, out []int) {
	cum := make([]float64, len(items))
	total, contributing := 0.0, 0
	for i, it := range items {
		if w, reason := readWeight(it.record, g.weight); reason == weighting.Valid && w > 0 {
			total += w
			contributing++
		}
		cum[i] = total
	}
	if contributing == 0 {
		return // out is all zero: the first bucket
	}
	if n := float64(contributing); g.weight.EffectiveKind() == types.WeightKindProbability && total != n {
		for i := range cum {
			cum[i] = cum[i] * n / total
		}
		total = n
	}
	snapCumWeights(cum)
	k := float64(g.buckets)
	for i, c := range cum {
		b := int(math.Floor(math.Floor(c-1) * k / total))
		if b < 0 {
			b = 0
		}
		out[i] = b
	}
}

// Components implements MetaGrouper. Returns the per-grouper schema
// declared in internal/descriptor/capabilities_groupers.go for GROUP_QUANTILE:
// {n_quantiles, method, edges: [...], buckets: [{key, low, high,
// count}]}. n_quantiles mirrors the configured bucket count
// (Group.Interval, defaulting to 4 = quartiles). method mirrors
// AGG_PERCENTILE's interpolation enum (currently "linear" only) so
// embedders can re-use one method-string-table across both operators.
// edges are the sorted unique cutpoints separating adjacent quantile
// buckets — ascending bucket lows plus the top bucket's high.
//
// ComponentsMergeability=none — quantile cutoffs depend on a sorted
// view of the full input. The streaming path omits per-chunk
// components; the buffered exit emits them. Returns (nil, nil) when
// Group() has not yet been called
// (no frozen state) so the orchestrator's universal-floor pass still
// emits TotalN / NNull.
func (g *quantileGrouper) Components() (map[string]any, error) {
	if !g.frozenFinalized {
		return nil, nil
	}
	buckets := make([]map[string]any, 0, len(g.frozenBuckets))
	for i, stat := range g.frozenBuckets {
		buckets = append(buckets, map[string]any{
			"key":   g.frozenKeys[i],
			"low":   stat.low,
			"high":  stat.high,
			"count": stat.count,
		})
	}
	edges := g.frozenEdges
	if edges == nil {
		edges = []float64{}
	}
	return map[string]any{
		"n_quantiles": g.buckets,
		"method":      quantileMethod(),
		"edges":       edges,
		"buckets":     buckets,
	}, nil
}

type dateGrouper struct {
	field        string
	component    string
	fiscalOffset int // 0 = calendar; non-zero = FY starts at month (((offset%12)+12)%12)+1

	// weekStart is the weekday a `week` bucket begins on (time.Monday,
	// the ISO week, by default). datedWeeks: a non-Monday start keys a
	// week by the local date of its first day instead of `YYYY-Www`.
	weekStart  time.Weekday
	datedWeeks bool
	// hour: a sub-day component (`hour`, `hour_of_day`), whose bucket
	// unit is the local epoch HOUR (temporal.LocalHour) rather than the
	// local epoch day.
	hour bool

	// include is the ordered Group.Include filter (nil = accept-all):
	// KeyFor drops a non-member key, and every emission site orders
	// members by it (IncludeOrdered).
	include *includeFilter

	// date reads Field: epoch SECONDS (a `datetime` column) or epoch
	// DAYS (a `date` column), and for an instant the zone whose local
	// calendar day it lands on (nil: the UTC day). Resolved once at
	// construction by resolveDateField; applied per record by
	// date.epochDay, so labels and period boundaries are local-day
	// calendar values with no formatting change.
	date dateField

	// liveBuckets mirrors the post-Group / post-KeyForRow state per
	// bucket key. count tracks rows assigned to the bucket; periodStart
	// / periodEnd are the canonical ISO-8601 boundaries derived from
	// the first row observed in that bucket (every row in the bucket
	// shares the same boundaries by construction). KeyFor itself does
	// NOT touch the live map (fused crosstab path) — see categoryGrouper
	// for the rationale.
	liveBuckets map[string]dateBucketStat
	// rangeMinDay / rangeMaxDay carry the earliest / latest bucket unit
	// (days since epoch; hours since epoch for `hour`) observed across
	// all rows. Used to populate
	// {range_start, range_end} on Components() in the same ISO-8601
	// formatter family that produces per-bucket period_start /
	// period_end. liveRangeSet flips to true on the first non-null row
	// so an empty-input grouper emits empty strings rather than the
	// zero-day "1970-01-01" default.
	rangeMinDay  int64
	rangeMaxDay  int64
	liveRangeSet bool

	// instants is the run's `return.date_instants` (ComputePlan
	// DateInstants, installed by applyGrouperPlan): Components() then
	// adds each bucket's period_start_at instant where one exists.
	instants bool
}

// setDateInstants implements dateInstantsSetter.
func (g *dateGrouper) setDateInstants(on bool) { g.instants = on }

// dateBucketStat carries the per-bucket aggregates Components() emits
// for GROUP_DATE: row count plus ISO-8601 period boundaries. The
// boundary strings are computed from the first row to land in the
// bucket (every subsequent row in the same bucket would produce
// identical strings by construction, so first-write is exact).
type dateBucketStat struct {
	count       int
	periodStart string
	periodEnd   string
	// unit is the bucket unit (epoch day; epoch hour for `hour`) of the
	// first row observed — every row of the bucket shares its period,
	// so periodStartAt derives the period's first instant from it.
	unit int64
}

// periodStartAt is the RFC 3339 instant, with its UTC offset, at which
// the period of the bucket holding unit u begins in the slot's zone:
// the local midnight of its first day, or the start of the local hour
// for `hour` (the earlier instant of a fall-back hour). ok=false where
// the bucket has no single instant: a per-row zone field (rows in many
// zones), a `date` column (a calendar day, no instant), a fiscal-offset
// key, day_of_week and hour_of_day (no contiguous span — exactly the
// buckets whose period_start is empty). The zone math is temporal's
// (LocalMidnightUTC, LocalHourStartUTC, FormatLocal).
func (g *dateGrouper) periodStartAt(u int64) (string, bool) {
	if g.fiscalOffset != 0 || !g.date.seconds || g.date.perRow() {
		return "", false
	}
	z := g.date.zone
	if z == nil {
		z = temporal.UTC
	}
	var sec int64
	switch g.component {
	case dategroup.ComponentHour:
		sec = temporal.LocalHourStartUTC(u, z)
	case "day":
		sec = temporal.LocalMidnightUTC(u, z)
	case "week":
		sec = temporal.LocalMidnightUTC(temporal.WeekStartDay(u, g.weekStart), z)
	case "month":
		sec = temporal.LocalMidnightUTC(temporal.TimeToDay(temporal.MonthStart(u)), z)
	case "quarter":
		sec = temporal.LocalMidnightUTC(temporal.TimeToDay(temporal.QuarterStart(u)), z)
	case "year":
		sec = temporal.LocalMidnightUTC(temporal.TimeToDay(temporal.YearStart(u)), z)
	default:
		// day_of_week, hour_of_day: no contiguous span.
		return "", false
	}
	return temporal.FormatLocal(sec, g.date.zone), true
}

// dateRangeBoundaries returns ISO-8601 (YYYY-MM-DD) strings for the
// start and end of the calendar period containing bucket unit u (an
// epoch day; an epoch hour for `hour`) under the configured granularity.
// Day collapses to a single date and hour to a single `YYYY-MM-DDTHH`
// label (both bounds inclusive at the bucket's own resolution); week
// returns the week's first and last day (Monday..Sunday for the ISO
// week, else week_start..week_start+6); month / quarter / year return
// the first day and last day of their span. day_of_week and the fiscal
// variants do not have a contiguous calendar range, so they return
// empty strings — Components() emits them verbatim.
func (g *dateGrouper) dateRangeBoundaries(u int64) (string, string) {
	if g.fiscalOffset != 0 {
		// Fiscal-offset year / quarter spans rotate off the calendar
		// year. The Components contract sticks to calendar ISO-8601
		// boundaries; embedders reading FY-prefixed bucket keys can
		// reconstruct the span from the key + offset. Return empty
		// strings rather than guess the wrong calendar boundary.
		return "", ""
	}
	if g.component == dategroup.ComponentHour {
		s := temporal.HourToTime(u).Format(hourKeyLayout)
		return s, s
	}
	if g.hour {
		// hour_of_day: a profile across days, no contiguous span.
		return "", ""
	}
	day := u
	t := temporal.DayToTime(day)
	switch g.component {
	case "day":
		s := t.Format("2006-01-02")
		return s, s
	case "week":
		first := temporal.DayToTime(temporal.WeekStartDay(day, g.weekStart))
		last := first.AddDate(0, 0, 6)
		return first.Format("2006-01-02"), last.Format("2006-01-02")
	case "month":
		first := temporal.MonthStart(day)
		last := first.AddDate(0, 1, -1)
		return first.Format("2006-01-02"), last.Format("2006-01-02")
	case "quarter":
		first := temporal.QuarterStart(day)
		last := first.AddDate(0, 3, -1)
		return first.Format("2006-01-02"), last.Format("2006-01-02")
	case "year":
		first := temporal.YearStart(day)
		last := first.AddDate(1, 0, -1)
		return first.Format("2006-01-02"), last.Format("2006-01-02")
	}
	// day_of_week, hour_of_day and any unknown component — no calendar
	// span.
	return "", ""
}

// hourKeyLayout is the `hour` component's key: the local wall-clock date
// and hour, the layout OVERLAY_YOY's hourly arm parses.
const hourKeyLayout = "2006-01-02T15"

// hourOfDayKeyLayout is the `hour_of_day` component's key: the local
// wall-clock hour alone, zero-padded "00".."23".
const hourOfDayKeyLayout = "15"

// trackDateRow folds a single (record bucket unit, bucket key) observation
// into the date grouper's live components state. Called once per
// row-producing observation by both Group() (buffered) and KeyForRow
// (streaming) so the two code paths fill liveBuckets identically.
func (g *dateGrouper) trackDateRow(u int64, key string) {
	if g.liveBuckets == nil {
		g.liveBuckets = make(map[string]dateBucketStat)
	}
	stat, exists := g.liveBuckets[key]
	if !exists {
		ps, pe := g.dateRangeBoundaries(u)
		stat = dateBucketStat{periodStart: ps, periodEnd: pe, unit: u}
	}
	stat.count++
	g.liveBuckets[key] = stat
	if !g.liveRangeSet || u < g.rangeMinDay {
		g.rangeMinDay = u
	}
	if !g.liveRangeSet || u > g.rangeMaxDay {
		g.rangeMaxDay = u
	}
	g.liveRangeSet = true
}

func newDateGrouper(grp *types.Group, schema *encoding.Schema) (Grouper, error) {
	// dategroup.Parse is shared with predict, so both refuse a request
	// with the same code and message.
	spec, err := dategroup.Parse(grp.Params)
	if err != nil {
		return nil, err
	}

	// A schema field must be date-family (the accepted-types table's
	// GROUP_DATE row, which predict reads too): a non-temporal column
	// read as epoch days would bucket silently wrong. A field absent from
	// the schema (derived) is not judged here and reads as epoch days.
	// The resolve call then picks the day-vs-second reading; only `hour`
	// — which needs a time of day — insists on a datetime
	// (dategroup.CheckField).
	if cerr := fieldaccept.Check(string(types.GROUP_DATE), fieldaccept.SlotField, grp.Field, schema); cerr != nil {
		return nil, cerr
	}
	date, err := resolveDateField("GROUP_DATE", grp.Field, grp.TimeZone, grp.TimeZoneField, schema, false)
	if err != nil {
		return nil, err
	}
	if err := dategroup.CheckField(spec, grp.Field, schema); err != nil {
		return nil, err
	}

	return &dateGrouper{
		field:        grp.Field,
		component:    spec.Component,
		fiscalOffset: spec.FiscalOffset,
		weekStart:    spec.WeekStart,
		datedWeeks:   spec.DatedWeeks(),
		hour:         dategroup.SubDay(spec.Component),
		date:         date,
		include:      buildIncludeFilter(grp.Include),
	}, nil
}

// fiscalYearQuarter returns the fiscal year (end-year convention) and the
// 1-indexed fiscal quarter for a calendar date under a given fiscal offset.
// Offset normalisation: start_month_1idx = ((offset%12)+12)%12 + 1, so
// offset=3 and offset=-9 both yield start_month=April; offset=9 and
// offset=-3 both yield start_month=October.
func fiscalYearQuarter(t time.Time, offset int) (int, int) {
	startMonth := ((offset%12)+12)%12 + 1
	calYear := t.Year()
	calMonth := int(t.Month())
	fy := calYear
	if startMonth != 1 && calMonth >= startMonth {
		fy = calYear + 1
	}
	elapsed := (calMonth - startMonth + 12) % 12
	fq := elapsed/3 + 1
	return fy, fq
}

// formatDateKey is the shared bucket-key formatter for dateGrouper. Both
// the buffered Group() path and the streaming KeyFor / KeyForRow paths
// call into it so the date / fiscal_offset formatting lives in one
// place. Returns the canonical bucket key for the configured component.
func (g *dateGrouper) formatDateKey(t time.Time) string {
	switch g.component {
	case "year":
		if g.fiscalOffset != 0 {
			fy, _ := fiscalYearQuarter(t, g.fiscalOffset)
			return fmt.Sprintf("FY%d", fy)
		}
		return fmt.Sprintf("%d", t.Year())
	case "quarter":
		if g.fiscalOffset != 0 {
			fy, fq := fiscalYearQuarter(t, g.fiscalOffset)
			return fmt.Sprintf("FY%d-Q%d", fy, fq)
		}
		return fmt.Sprintf("%d-Q%d", t.Year(), (int(t.Month())-1)/3+1)
	case "month":
		return t.Format("2006-01")
	case "week":
		if g.datedWeeks {
			return temporal.DayToTime(temporal.WeekStartDay(temporal.TimeToDay(t), g.weekStart)).Format("2006-01-02")
		}
		y, w := t.ISOWeek()
		return fmt.Sprintf("%d-W%02d", y, w)
	case "day":
		return t.Format("2006-01-02")
	case "day_of_week":
		return t.Weekday().String()
	}
	// Construction rejects unknown components, so this is unreachable
	// in normal use. Return empty string to keep the partition stable
	// if the contract ever drifts.
	return ""
}

// KeyFor implements StreamableGrouper.KeyFor. Per-record date
// classification is fully local — the same calendar conversion the
// buffered Group() path runs, lifted into formatDateKey. GROUP_DATE
// itself remains marked non-streamable for the Process orchestrator
// because grouped streaming Process is not wired through today; the
// crosstab fused path consumes KeyFor directly.
func (g *dateGrouper) KeyFor(r *Record) (string, error) {
	v, ok := r.NumericValue(g.field)
	if !ok {
		return "", ErrGrouperKeyNull
	}
	u, ok := g.unit(r, v)
	if !ok {
		// A null per-row zone cell: the row has no local calendar
		// value, so it lands in no bucket (the grouper's n_null).
		return "", ErrGrouperKeyNull
	}
	var key string
	switch {
	case g.component == dategroup.ComponentHourOfDay:
		key = temporal.HourToTime(u).Format(hourOfDayKeyLayout)
	case g.hour:
		key = temporal.HourToTime(u).Format(hourKeyLayout)
	default:
		key = g.formatDateKey(temporal.DayToTime(u))
	}
	if !includeAccepts(g.include, key) {
		return "", ErrGrouperKeyNull
	}
	return key, nil
}

// IncludeFilter implements IncludeOrdered: an include list restricts
// GROUP_DATE's keys and fixes their emission order.
func (g *dateGrouper) IncludeFilter() *includeFilter { return g.include }

// keyRank implements keyOrderer: a day_of_week key ranks Monday (0)
// through Sunday (6). Every other component's keys already sort
// chronologically as strings — ISO dates, and hour_of_day's zero-padded
// "00".."23" — so they stay unranked: alphabetical, byte-identically.
func (g *dateGrouper) keyRank(key string) (float64, bool) {
	if g.component == dategroup.ComponentDayOfWeek {
		if wd, ok := weekdayRank[key]; ok {
			return float64(wd), true
		}
	}
	return 0, false
}

// weekdayRank maps a day_of_week key (time.Weekday.String) to its ISO
// position, Monday first.
var weekdayRank = map[string]int{
	time.Monday.String(): 0, time.Tuesday.String(): 1, time.Wednesday.String(): 2,
	time.Thursday.String(): 3, time.Friday.String(): 4, time.Saturday.String(): 5,
	time.Sunday.String(): 6,
}

// unit is the bucket unit of decoded value v of record r: its (local)
// epoch day, or its local epoch hour for the `hour` component, in the
// slot's zone or — under a per-row zone field — in r's own zone.
// ok=false when r's zone cell is null (no local value). Bucket keys,
// Components() boundaries and range_start / range_end are derived
// from it.
func (g *dateGrouper) unit(r *Record, v float64) (int64, bool) {
	if g.hour {
		return g.date.epochHourAt(r, v)
	}
	return g.date.epochDayAt(r, v)
}

// KeyForRow is the StreamingGrouper-shape adapter on top of KeyFor.
// Allows downstream code that consults StreamingGrouper to drive
// dateGrouper per record without buffering. Folds the row into the
// live components state so MetaGrouper.Components() can emit per-
// bucket counts + period boundaries after the streaming iteration
// terminates.
func (g *dateGrouper) KeyForRow(r *Record, _ string) (string, bool, error) {
	key, ok, err := keyForOrSkip(g, r)
	if err != nil || !ok {
		return key, ok, err
	}
	v, ok2 := r.NumericValue(g.field)
	if !ok2 {
		// keyForOrSkip already returned a usable key, so the field
		// value is present — guard the cast anyway to keep the
		// tracker safe under contract drift.
		return key, ok, nil
	}
	if u, ok3 := g.unit(r, v); ok3 {
		g.trackDateRow(u, key)
	}
	return key, ok, nil
}

func (g *dateGrouper) Group(records []*Record, field string) (map[string][]*Record, error) {
	groups, err := streamableGroup(g, records)
	if err != nil {
		return nil, err
	}
	// Mirror the bucket population into liveBuckets. Group()'s
	// streamableGroup path discards the per-key counts after building
	// the per-key slices, so we re-derive count from len(slice) and
	// re-extract the per-bucket period boundaries from the first row
	// of each bucket (every row in a bucket shares the same boundaries
	// by construction).
	g.liveBuckets = make(map[string]dateBucketStat, len(groups))
	g.liveRangeSet = false
	for key, bucket := range groups {
		if len(bucket) == 0 {
			continue
		}
		// Resolve the first row's day to derive the bucket boundaries
		// and feed range_start / range_end. Subsequent rows in the
		// same bucket update range_min/max if they widen the span.
		for _, r := range bucket {
			v, ok := r.NumericValue(field)
			if !ok {
				continue
			}
			if u, ok := g.unit(r, v); ok {
				g.trackDateRow(u, key)
			}
		}
	}
	return groups, nil
}

// Components implements MetaGrouper. Returns the per-grouper schema
// declared in internal/descriptor/capabilities_groupers.go for GROUP_DATE:
// {granularity, range_start, range_end, n_buckets, buckets:
// [{key, period_start, period_end, count}]} — plus each bucket's
// period_start_at instant under `return.date_instants`
// (periodStartAt). Granularity mirrors the
// configured component; range_start / range_end are the earliest /
// latest period boundary observed across all rows (ISO-8601
// YYYY-MM-DD); per-bucket period_start / period_end describe the
// calendar span the bucket key represents.
//
// Reads g.liveBuckets, populated by Group() (buffered) or KeyForRow
// (streaming). Returns an empty buckets slice (not nil) when no rows
// were observed so the emitted shape stays consistent across cohorts.
// Fiscal-offset variants emit empty period_start / period_end / range
// strings — embedders can reconstruct the calendar span from the
// FY-prefixed key plus the configured offset. The universal floor
// ({total_n, n_null}) is filled by the orchestrator.
func (g *dateGrouper) Components() (map[string]any, error) {
	keys := make([]string, 0, len(g.liveBuckets))
	for k := range g.liveBuckets {
		keys = append(keys, k)
	}
	keys = orderKeysByInclude(includeFilterOf(g), keys)

	buckets := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		stat := g.liveBuckets[k]
		bucket := map[string]any{
			"key":          k,
			"period_start": stat.periodStart,
			"period_end":   stat.periodEnd,
			"count":        stat.count,
		}
		if g.instants {
			if at, ok := g.periodStartAt(stat.unit); ok {
				bucket["period_start_at"] = at
			}
		}
		buckets = append(buckets, bucket)
	}

	var rangeStart, rangeEnd string
	if g.liveRangeSet {
		rs, _ := g.dateRangeBoundaries(g.rangeMinDay)
		_, re := g.dateRangeBoundaries(g.rangeMaxDay)
		rangeStart = rs
		rangeEnd = re
	}

	return map[string]any{
		"granularity": g.component,
		"range_start": rangeStart,
		"range_end":   rangeEnd,
		"n_buckets":   len(buckets),
		"buckets":     buckets,
	}, nil
}

// dateRangesGroupParams is the wire shape of GROUP_DATE_RANGES params.
// Exactly one of Ranges (inline labeled ranges) or Table (a named,
// pre-registered range table) is the source; supplying both or neither is
// rejected with PULSE_RANGE_SOURCE_AMBIGUOUS. Whichever source is named,
// the resolved ranges run through the same compileDateRanges + Match path.
// UnmatchedLabel overrides the default "unmatched" bucket label for rows
// that fall outside every range.
type dateRangesGroupParams struct {
	Ranges         []DateRangeSpec `json:"ranges,omitempty"`
	UnmatchedLabel string          `json:"unmatched_label,omitempty"`
	// Table names a range table registered via Options.Extensions.RangeTables
	// or the PULSE_RANGE_TABLES_DIR loader. Because a grouper factory cannot
	// reach the ExtensionRegistry at construction (signature is (grp, schema)),
	// a named table is resolved lazily via the ExtensionAware SetExtensions
	// hook; an unknown name surfaces PULSE_RANGE_TABLE_UNKNOWN.
	Table string `json:"table,omitempty"`
}

const defaultUnmatchedRangeLabel = "unmatched"

// dateRangesGrouper buckets each date row by a validated labeled
// date-range set (the E1-S1 shared model). The bucket key is the
// matching range's label; rows outside every range land in the
// configured unmatched bucket. A per-record range→label lookup is
// fully row-local, so the grouper is streamable + mergeable.
type dateRangesGrouper struct {
	field          string
	set            *dateRangeSet
	order          []string // supplied range labels, in author order
	unmatchedLabel string

	// rank maps each supplied label to its author-order index and the
	// unmatched label to len(order): the keyOrderer rank, built from the
	// configuration alone (inline ranges or the resolved table).
	rank map[string]float64
	// include is the ordered Group.Include filter (nil = accept-all).
	include *includeFilter

	// date reads Field (epoch seconds or days, and the slot zone).
	// Resolved once at construction; applied per record by
	// date.epochDay so the range set — compiled in epoch days — is
	// matched against the (local) calendar day containing the instant.
	date dateField

	// tableName is non-empty when the grouper's source is a named range
	// table (rather than inline ranges). Resolution is deferred to
	// SetExtensions because the grouper factory cannot reach the registry.
	tableName string
	// resolveErr holds a deferred table-resolution error (unknown table or
	// a validation failure). It is surfaced at KeyFor time — the grouper has
	// no post-construction Build step to return it from.
	resolveErr error

	// liveBuckets mirrors the post-Group / post-KeyForRow per-bucket row
	// counts so Components() can emit counts without re-scanning. KeyFor
	// itself does NOT touch it (fused crosstab path) — mirrors the
	// categoryGrouper rationale.
	liveBuckets map[string]int
}

func newDateRangesGrouper(grp *types.Group, schema *encoding.Schema) (Grouper, error) {
	// Field must be a date-family column (`date` or `datetime`).
	// Validate against the schema when present (the runtime always
	// supplies one); a nil schema (e.g. a probe with no field) skips
	// the check. A `datetime` Field day-truncates per record.
	date, err := resolveDateField("GROUP_DATE_RANGES", grp.Field, grp.TimeZone, grp.TimeZoneField, schema, true)
	if err != nil {
		return nil, err
	}

	var params dateRangesGroupParams
	paramread.Declare(paramread.Grouper, string(grp.Type), &params)
	if len(grp.Params) > 0 {
		if err := paramread.Decode(paramread.Grouper, string(grp.Type), grp.Params, &params); err != nil {
			return nil, errors.NewCodedError(errors.PROCESSING_CONFIG,
				fmt.Sprintf("invalid GROUP_DATE_RANGES params: %v", err))
		}
	}

	unmatched := defaultUnmatchedRangeLabel
	if params.UnmatchedLabel != "" {
		unmatched = params.UnmatchedLabel
	}
	g := &dateRangesGrouper{
		field:          grp.Field,
		unmatchedLabel: unmatched,
		date:           date,
		include:        buildIncludeFilter(grp.Include),
	}

	// Source selection: exactly one of inline `ranges` or a named `table`.
	// The both/neither ambiguity check needs no registry, so it surfaces at
	// construction. The inline path also resolves eagerly here (preserving
	// construction-time validation of overlap/duplicate/invalid ranges). A
	// named table cannot be resolved yet — the grouper factory has no
	// registry — so it is deferred to SetExtensions (ExtensionAware).
	hasInline := len(params.Ranges) > 0
	hasTable := strings.TrimSpace(params.Table) != ""
	if err := dateRangeSourceAmbiguity("GROUP_DATE_RANGES", hasInline, hasTable); err != nil {
		return nil, err
	}
	if hasInline {
		if err := g.applyRanges(params.Ranges); err != nil {
			return nil, err
		}
	} else {
		g.tableName = strings.TrimSpace(params.Table)
	}

	return g, nil
}

// applyRanges compiles a resolved spec slice into the grouper's live range
// set and preserves the author-order label list for bucket emission
// (compileDateRanges sorts by lower bound internally, so set.Labels() is
// not author order). It also rejects a collision between the unmatched
// label and any range label — that would silently merge out-of-range rows
// into a real bucket. Shared by the eager inline path (factory) and the
// deferred named-table path (SetExtensions).
func (g *dateRangesGrouper) applyRanges(specs []DateRangeSpec) error {
	set, err := compileDateRanges(specs)
	if err != nil {
		return err
	}
	order := make([]string, 0, len(specs))
	for i := range specs {
		label := specs[i].Label
		if label == g.unmatchedLabel {
			return errors.NewCodedError(errors.PROCESSING_CONFIG,
				fmt.Sprintf("GROUP_DATE_RANGES unmatched_label %q collides with a range label", g.unmatchedLabel))
		}
		order = append(order, label)
	}
	g.set = set
	g.order = order
	g.rank = make(map[string]float64, len(order)+1)
	for i, label := range order {
		g.rank[label] = float64(i)
	}
	g.rank[g.unmatchedLabel] = float64(len(order))
	return nil
}

// keyRank implements keyOrderer: a supplied label ranks by its position
// in the ranges (author order), the unmatched label last; any other key
// is unranked. Configuration-only, so every arm emits supplied order.
func (g *dateRangesGrouper) keyRank(key string) (float64, bool) {
	r, ok := g.rank[key]
	return r, ok
}

// IncludeFilter implements IncludeOrdered: an include list restricts
// GROUP_DATE_RANGES' labels (the unmatched one included) and fixes their
// emission order.
func (g *dateRangesGrouper) IncludeFilter() *includeFilter { return g.include }

// SetExtensions implements ExtensionAware. For a named-table grouper it
// resolves the table against the live registry and compiles it into the
// live range set. Any failure (unknown table, or a validation error) is
// stashed in resolveErr and surfaced at KeyFor — the grouper has no
// post-construction Build step to return it from. Inline-source groupers
// (already resolved in the factory) are a no-op.
func (g *dateRangesGrouper) SetExtensions(r *ExtensionRegistry) {
	if g.tableName == "" || g.set != nil || g.resolveErr != nil {
		return
	}
	specs, err := resolveDateRangeSpecs("GROUP_DATE_RANGES", nil, g.tableName, r)
	if err != nil {
		g.resolveErr = err
		return
	}
	g.resolveErr = g.applyRanges(specs)
}

// KeyFor implements StreamableGrouper.KeyFor. Resolves the record's day
// integer against the range set; a match returns the range label, a
// miss returns the unmatched bucket label. Null/missing dates return
// the ErrGrouperKeyNull sentinel.
func (g *dateRangesGrouper) KeyFor(r *Record) (string, error) {
	// A named-table grouper resolves its range set lazily via SetExtensions.
	// Surface a deferred resolution error (unknown table / invalid table)
	// here, and guard the wiring bug where SetExtensions was never called.
	if g.resolveErr != nil {
		return "", g.resolveErr
	}
	if g.set == nil {
		return "", errors.NewCodedError(errors.PROCESSING_INTERNAL,
			"GROUP_DATE_RANGES: range table not resolved (SetExtensions was not called for a table-backed grouper)")
	}
	v, ok := r.NumericValue(g.field)
	if !ok {
		return "", ErrGrouperKeyNull
	}
	day, ok := g.date.epochDayAt(r, v)
	if !ok {
		// A null per-row zone cell: no local day, so no bucket — not
		// even the unmatched one (the grouper's n_null).
		return "", ErrGrouperKeyNull
	}
	key := g.unmatchedLabel
	if label, matched := g.set.Match(day); matched {
		key = label
	}
	if !includeAccepts(g.include, key) {
		return "", ErrGrouperKeyNull
	}
	return key, nil
}

// KeyForRow is the StreamingGrouper adapter on top of KeyFor. Folds the
// row into the live components state so MetaGrouper.Components() has a
// populated per-bucket map after the streaming iteration terminates.
func (g *dateRangesGrouper) KeyForRow(r *Record, _ string) (string, bool, error) {
	key, ok, err := keyForOrSkip(g, r)
	if err != nil || !ok {
		return key, ok, err
	}
	if g.liveBuckets == nil {
		g.liveBuckets = make(map[string]int)
	}
	g.liveBuckets[key]++
	return key, ok, nil
}

func (g *dateRangesGrouper) Group(records []*Record, field string) (map[string][]*Record, error) {
	groups, err := streamableGroup(g, records)
	if err != nil {
		return nil, err
	}
	// Mirror the bucket population into liveBuckets so Components() can
	// emit per-bucket counts on the buffered path.
	g.liveBuckets = make(map[string]int, len(groups))
	for k, v := range groups {
		g.liveBuckets[k] = len(v)
	}
	return groups, nil
}

// Components implements MetaGrouper. Returns the per-grouper schema
// declared in internal/descriptor/capabilities_groupers.go for GROUP_DATE_RANGES:
// {n_ranges, unmatched_label, buckets: [{key, label, count}]}. Buckets
// emit in supplied range order (author order), followed by the
// unmatched bucket when any out-of-range rows were observed. Every
// configured range emits a bucket even at zero count so the customer's
// labels are always present. An include list keeps only its members, in
// its order. The universal floor ({total_n, n_null}) is
// filled by the orchestrator — Components() returns operator keys only.
func (g *dateRangesGrouper) Components() (map[string]any, error) {
	labels := make([]string, 0, len(g.order)+1)
	for _, label := range g.order {
		if includeAccepts(g.include, label) {
			labels = append(labels, label)
		}
	}
	if g.liveBuckets[g.unmatchedLabel] > 0 {
		labels = append(labels, g.unmatchedLabel)
	}
	if g.include.active() {
		// An include list restricts the buckets to its members (a
		// configured range it omits never emits, even at zero count) and
		// orders them by it.
		labels = orderKeysByInclude(g.include, labels)
	}
	buckets := make([]map[string]any, 0, len(labels))
	for _, label := range labels {
		buckets = append(buckets, map[string]any{
			"key":   label,
			"label": label,
			"count": g.liveBuckets[label],
		})
	}
	return map[string]any{
		"n_ranges":        len(g.order),
		"unmatched_label": g.unmatchedLabel,
		"buckets":         buckets,
	}, nil
}

// Compile-time interface locks. Catch interface drift at build time
// and keep the MetaGrouper wiring grep-discoverable.
var (
	_ MetaGrouper = (*categoryGrouper)(nil)
	_ MetaGrouper = (*dateGrouper)(nil)
	_ MetaGrouper = (*dateRangesGrouper)(nil)
	_ MetaGrouper = (*rangeGrouper)(nil)
	_ MetaGrouper = (*roundedGrouper)(nil)
	_ MetaGrouper = (*quantileGrouper)(nil)

	_ StreamableGrouper = (*dateRangesGrouper)(nil)
	_ StreamingGrouper  = (*dateRangesGrouper)(nil)
	// ExtensionAware: the named-table source resolves lazily via the
	// injected registry (see SetExtensions).
	_ ExtensionAware = (*dateRangesGrouper)(nil)

	// IncludeOrdered locks — only the include-capable groupers surface
	// an ordered filter; every other grouper falls through to its
	// keyOrderer rank, else sort.Strings.
	_ IncludeOrdered = (*categoryGrouper)(nil)
	_ IncludeOrdered = (*dateGrouper)(nil)
	_ IncludeOrdered = (*dateRangesGrouper)(nil)

	// keyOrderer locks — the groupers whose keys carry an intrinsic order.
	_ keyOrderer = (*quantileGrouper)(nil)
	_ keyOrderer = (*rangeGrouper)(nil)
	_ keyOrderer = (*roundedGrouper)(nil)
	_ keyOrderer = (*numericRangesGrouper)(nil)
	_ keyOrderer = (*dateGrouper)(nil)
	_ keyOrderer = (*dateRangesGrouper)(nil)
	_ keyOrderer = (*categoryGrouper)(nil)

	_ keyOrderGate = (*categoryGrouper)(nil)
)
