package mcp

// bind.go is the SDK-free half of schema-bind-on-inspect: given a cohort
// schema (and an optional embedder extensions snapshot) it derives the
// per-tool JSON Schemas whose field-name / operator-type enums are
// constrained to that cohort. The result is a name→json.RawMessage map the
// go-sdk adapter (mcp/gosdk) feeds into a per-session Server.AddTool swap.
//
// Everything here is pure: it imports only the Pulse domain packages
// (encoding, descriptor, types) plus the leaf toolmeta. No MCP SDK — the
// import firewall (firewall_test.go) keeps it that way. The per-session
// server mutation that consumes these schemas lives in the adapter, not here.
//
// JSON Schema limitations note: per-element correlation between an
// operator-type enum and the field-name enum (e.g. "AGG_SUM permitted only
// for numeric fields") is hard to express across array elements. The v1 cut
// applies enums on field names and on the operator-type catalogues, and
// relies on Type-level descriptions to convey operator compatibility. Strict
// correlation enforcement remains the job of predict.

import (
	"encoding/json"
	"github.com/frankbardon/pulse/internal/reglink"
	"github.com/frankbardon/pulse/internal/regsolve"
	"maps"
	"slices"
	"sort"

	"github.com/frankbardon/pulse/descriptor"
	"github.com/frankbardon/pulse/encoding"
	descx "github.com/frankbardon/pulse/internal/descriptor"
	"github.com/frankbardon/pulse/internal/labelcodes"
	"github.com/frankbardon/pulse/internal/mcp/toolmeta"
	"github.com/frankbardon/pulse/internal/sweep"
	"github.com/frankbardon/pulse/types"
)

// fieldClassification slots schema fields into the coarse categories the
// JSON Schema builders care about. Membership is mutually exclusive within
// the primary slots (numeric vs categorical vs date vs bool); AllFields is
// the union for filterer/group references.
type fieldClassification struct {
	AllFields     []string
	Numeric       []string // u4/u8/u16/u32/u64, f32/f64, decimal128
	NumericNoDec  []string // numeric minus decimal (kept for symmetry with capabilities tables)
	Categorical   []string // categorical_u8/u16/u32
	Date          []string // date
	Bool          []string // packed_bool
	Set           []string // set_u8/u16/u32/u64/u128/u256 multi-select bitmasks
	NumericOrDate []string // window OrderBy targets
	Weight        []string // weight-capable columns (descx.IsWeightFieldType): u4…u64, f32, f64

	// JoinLeft / JoinRight are set only on a classification widened by
	// join targets (withJoinTargets): JoinLeft is the bound cohort's own
	// fields (joins[].on[].left_field), JoinRight the targets' unprefixed
	// fields (right_field). Nil: left_field reads AllFields and
	// right_field is unconstrained.
	JoinLeft  []string
	JoinRight []string

	// Types maps every name in AllFields to its field type (a joined
	// name to its right field's type), so a per-operator accepted-types
	// rule (attributeFieldBranches) can bind exactly the fields it
	// admits.
	Types map[string]encoding.FieldType
}

// classifyFields sorts schema fields into per-type-category buckets. Order
// within each slice follows declaration order in the schema; we do not
// resort because the JSON Schema enum order is preserved verbatim and a
// stable order keeps test goldens deterministic.
func classifyFields(schema *encoding.Schema) fieldClassification {
	c := fieldClassification{}
	if schema == nil {
		return c
	}
	c.Types = make(map[string]encoding.FieldType, len(schema.Fields))
	for _, f := range schema.Fields {
		c.AllFields = append(c.AllFields, f.Name)
		if _, dup := c.Types[f.Name]; !dup {
			c.Types[f.Name] = f.Type
		}
		if descx.IsWeightFieldType(f.Type) {
			c.Weight = append(c.Weight, f.Name)
		}
		switch {
		case isNumericType(f.Type):
			c.Numeric = append(c.Numeric, f.Name)
			c.NumericOrDate = append(c.NumericOrDate, f.Name)
			if !f.Type.IsDecimal() {
				c.NumericNoDec = append(c.NumericNoDec, f.Name)
			}
		case f.Type.IsCategorical():
			c.Categorical = append(c.Categorical, f.Name)
		case f.Type.IsSet():
			c.Set = append(c.Set, f.Name)
		case f.Type == encoding.FieldTypeDate:
			c.Date = append(c.Date, f.Name)
			c.NumericOrDate = append(c.NumericOrDate, f.Name)
		case f.Type == encoding.FieldTypePackedBool:
			c.Bool = append(c.Bool, f.Name)
		}
	}
	return c
}

// withJoinTargets widens c with each join target's joined field names
// (`As` + right field) in every bucket, deduplicated, left names first,
// and records the join-key enums (JoinLeft / JoinRight). c is never
// mutated. No usable target, or capability:joins hidden, returns c as is.
func withJoinTargets(c fieldClassification, joins []JoinTarget, inst *descx.InstanceSnapshot) fieldClassification {
	if inst.Hidden(descx.FeatureName(descx.FeatureKindCapability, "joins")) {
		return c
	}
	out := c
	widened := false
	for _, j := range joins {
		if j.Schema == nil {
			continue
		}
		if !widened {
			widened = true
			out.JoinLeft = slices.Clone(c.AllFields)
			for _, b := range out.buckets() {
				*b = slices.Clone(*b)
			}
			out.Types = maps.Clone(c.Types)
			if out.Types == nil {
				out.Types = map[string]encoding.FieldType{}
			}
		}
		r := classifyFields(j.Schema)
		for _, name := range r.AllFields {
			if n := j.As + name; !slices.Contains(out.AllFields, n) {
				out.Types[n] = r.Types[name]
			}
		}
		out.JoinRight = appendUnique(out.JoinRight, r.AllFields, "")
		rb := r.buckets()
		for i, b := range out.buckets() {
			*b = appendUnique(*b, *rb[i], j.As)
		}
	}
	return out
}

// buckets lists the classification's per-type field slices, in one fixed
// order, for widening.
func (c *fieldClassification) buckets() []*[]string {
	return []*[]string{&c.AllFields, &c.Numeric, &c.NumericNoDec, &c.Categorical, &c.Date, &c.Bool, &c.Set, &c.NumericOrDate, &c.Weight}
}

// appendUnique appends prefix+name for each name in add not already in dst.
func appendUnique(dst, add []string, prefix string) []string {
	for _, name := range add {
		if n := prefix + name; !slices.Contains(dst, n) {
			dst = append(dst, n)
		}
	}
	return dst
}

// isNumericType reports whether the type participates in numeric operators
// as seen by the MCP schema binder. Delegates to the canonical
// encoding.FieldType.IsNumericForAnalytics() so the LLM-facing "numeric
// field" enum matches what aggregator + regression validators now accept
// (bit-packed integer encodings included). Date stays in this bucket too
// because the binder treats it as a numeric-orderable target via
// classifyFields' NumericOrDate slice.
func isNumericType(t encoding.FieldType) bool {
	return t.IsNumericForAnalytics()
}

// stringSlice is a small helper so the builders can stay dense.
func stringSlice[T ~string](in []T) []string {
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = string(v)
	}
	return out
}

// Bind returns per-tool JSON Schemas keyed by tool name with no embedder
// extensions applied. Equivalent to BindWithExtensions with a nil snapshot.
func Bind(schema *encoding.Schema) (map[string]json.RawMessage, error) {
	return BindWithExtensions(schema, nil)
}

// BindWithExtensions returns per-tool JSON Schemas keyed by tool name,
// merging any embedder-registered operator names into the per-category
// enums so LLM agents can author requests that reference custom operators.
// Empty schemas are omitted so the caller can decide which tools to
// override. SDK-free: the go-sdk adapter consumes the returned map.
// Unscoped: equivalent to BindForInstance with no feature profile.
func BindWithExtensions(schema *encoding.Schema, snap *descx.ExtensionsSnapshot) (map[string]json.RawMessage, error) {
	return BindForInstance(schema, descx.UnscopedInstanceSnapshot(snap))
}

// BindForInstance is BindWithExtensions scoped to one instance: every
// operator / overlay-kind enum keeps only the names inst enables (plus
// its visible extension names), the labels table enum is absent when
// capability:labels is hidden, and a request slot the instance hides is
// dropped from the schema. A hidden name is therefore advertised exactly
// as a never-registered one. A nil or unscoped inst is byte-identical to
// BindWithExtensions(schema, inst.Extensions()).
func BindForInstance(schema *encoding.Schema, inst *descx.InstanceSnapshot) (map[string]json.RawMessage, error) {
	return BindForInstanceWithJoins(schema, nil, inst)
}

// JoinTarget is one join target a bound schema widens its field enums
// with: the right cohort's schema and the `as` prefix the request's
// JoinSpec will carry ("" = none).
type JoinTarget struct {
	Schema *encoding.Schema
	As     string
}

// BindForInstanceWithJoins is BindForInstance for a cohort the session
// joins (#260). The request-carrying tools (pulse_process, pulse_predict,
// pulse_compose, pulse_process_chain) widen every field enum with each
// target's joined names (`as` + right field, the names predict resolves
// against the joined schema), bind joins[].on[].right_field to the
// targets' own fields and keep left_field left-only. pulse_sample,
// pulse_facet and pulse_facet_schema read the bound cohort alone and stay
// unwidened. A nil target schema is skipped; with capability:joins
// hidden no target widens anything. No targets is byte-identical to
// BindForInstance.
func BindForInstanceWithJoins(schema *encoding.Schema, joins []JoinTarget, inst *descx.InstanceSnapshot) (map[string]json.RawMessage, error) {
	if schema == nil {
		return nil, nil
	}
	left := classifyFields(schema)
	c := withJoinTargets(left, joins, inst)

	out := make(map[string]json.RawMessage, 5)

	// pulse_process and pulse_predict share the same Request shape; the
	// builder produces one schema body and we register it under both names.
	reqBody, err := buildRequestSchemaWithExtensions(c, inst)
	if err != nil {
		return nil, err
	}
	out[toolmeta.ToolProcess] = reqBody

	composeBody, err := buildComposeSchemaWithExtensions(c, inst)
	if err != nil {
		return nil, err
	}
	out[toolmeta.ToolCompose] = composeBody

	sampleBody, err := buildSampleSchema(left, inst)
	if err != nil {
		return nil, err
	}
	out[toolmeta.ToolSample] = sampleBody

	facetBody, err := buildFacetSchema(left)
	if err != nil {
		return nil, err
	}
	out[toolmeta.ToolFacet] = facetBody

	facetSchemaBody, err := buildFacetSchemaRequestSchema(left, inst)
	if err != nil {
		return nil, err
	}
	out[toolmeta.ToolFacetSchema] = facetSchemaBody

	chainBody, err := buildProcessChainSchemaWithExtensions(c, inst)
	if err != nil {
		return nil, err
	}
	out[toolmeta.ToolProcessChain] = chainBody

	predictBody, err := buildPredictSchema(reqBody, map[string]json.RawMessage{
		"composed": composeBody,
		"facet":    facetSchemaBody,
		"chain":    chainBody,
	}, inst)
	if err != nil {
		return nil, err
	}
	out[toolmeta.ToolPredict] = predictBody

	return out, nil
}

// buildPredictSchema describes pulse_predict: the bound request schema
// (a bare request at the root, as pulse_process takes it) plus one
// property per alternative root the instance offers, each carrying its
// own execution tool's bound body. No root key is required — an
// alternative stands alone, without a root cohort.
func buildPredictSchema(reqBody json.RawMessage, roots map[string]json.RawMessage, inst *descx.InstanceSnapshot) (json.RawMessage, error) {
	var schema map[string]any
	if err := json.Unmarshal(reqBody, &schema); err != nil {
		return nil, err
	}
	props, _ := schema["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		schema["properties"] = props
	}
	for _, r := range predictRoots {
		if inst.Hidden(r.feature) {
			continue
		}
		var body map[string]any
		if err := json.Unmarshal(roots[r.key], &body); err != nil {
			return nil, err
		}
		body["description"] = "Predict this request shape instead of a bare request; alone at the root, never beside another key. " + stringOr(body["description"])
		props[r.key] = body
	}
	delete(schema, "required")
	return json.Marshal(schema)
}

// stringOr returns v as a string, or "" when it is not one.
func stringOr(v any) string {
	s, _ := v.(string)
	return s
}

// buildProcessChainSchemaWithExtensions describes the pulse_process_chain
// tool with the per-cohort enum constraints applied to every stage's inner
// Request shape.
func buildProcessChainSchemaWithExtensions(c fieldClassification, inst *descx.InstanceSnapshot) (json.RawMessage, error) {
	inner, err := buildRequestSchemaWithExtensions(c, inst)
	if err != nil {
		return nil, err
	}
	var reqSchema map[string]any
	if err := json.Unmarshal(inner, &reqSchema); err != nil {
		return nil, err
	}

	stageItem := map[string]any{
		"type":        "object",
		"description": "One stage in the source-rooted linear chain. Stage 0's request supplies the source cohort; later stages consume the prior stage's synthesised output.",
		"properties": map[string]any{
			"name":    map[string]any{"type": "string", "description": "Optional stage label used in PULSE_CHAIN_NOT_MERGEABLE error details."},
			"request": reqSchema,
		},
		"required":             []string{"request"},
		"additionalProperties": true,
	}

	requestObject := map[string]any{
		"type":        "object",
		"description": "A process-chain request: a source-rooted linear chain of stages.",
		"properties": map[string]any{
			"cohort": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"filename": map[string]any{"type": "string"},
					"data_dir": map[string]any{"type": "string"},
				},
				"required":             []string{"filename"},
				"additionalProperties": true,
			},
			"stages": map[string]any{
				"type":        "array",
				"description": "Ordered list of chain stages, each limited to the mergeable operators the manifest's process_chain block lists.",
				"items":       stageItem,
			},
			"overlays": overlaysSchemaForFacade(overlayFacadeChain, inst),
			"params":   inheritedParamsSchema("stage's request", ""),
		},
		"required":             []string{"stages"},
		"additionalProperties": true,
	}
	addUnionSlots(requestObject["properties"].(map[string]any))
	dropHiddenSlots(requestObject, &types.ChainRequest{}, inst)

	return json.Marshal(requestObject)
}

// buildFacetSchemaRequestSchema describes the pulse_facet_schema tool with
// field enums constrained to the bound cohort.
func buildFacetSchemaRequestSchema(c fieldClassification, inst *descx.InstanceSnapshot) (json.RawMessage, error) {
	filterTypes := mergeEnumNames(stringSlice(types.AllFiltererTypes()), inst, "filterer")
	requestObject := map[string]any{
		"type":        "object",
		"description": "A pulse_facet_schema request, bound to this cohort: the fields and additive_fields enums list its fields.",
		"properties": map[string]any{
			"cohort": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"filename": map[string]any{"type": "string"},
					"data_dir": map[string]any{"type": "string"},
				},
				"required":             []string{"filename"},
				"additionalProperties": true,
			},
			"fields": map[string]any{
				"type":  "array",
				"items": enumStringField(c.AllFields, "Field name to summarise."),
			},
			"additive_fields": map[string]any{
				"type":  "array",
				"items": enumStringField(c.AllFields, "Field name to compute additive contribution counts for."),
			},
			"filterers": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":       enumStringField(filterTypes, ""),
						"field":      enumStringField(c.AllFields, "Field to filter on. FILTER_EXPRESSION may omit this."),
						"values":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"expression": map[string]any{"type": "string"},
						"params":     map[string]any{"description": "Operator-specific configuration (e.g. FILTER_DATE_RANGES' inline `ranges`)."},
						"tz":         zoneSchema("Per-slot IANA zone override; empty inherits time_zone. Accepted only on zone-capable filterers."),
						"tz_field":   zoneFieldSchema("Per-slot per-row zone: a categorical field of IANA zone names read for each row; empty inherits time_zone_field. Not with `tz`; accepted only on zone-capable filterers over a datetime field."),
					},
					"required":             []string{"type"},
					"additionalProperties": true,
				},
			},
			"time_zone":       zoneSchema("IANA zone (`UTC` or an `Area/Location` name) inherited by every zone-capable filterer that sets no `tz`. Empty inherits the instance default, then UTC."),
			"time_zone_field": zoneFieldSchema("Per-row zone: a categorical field of IANA zone names inherited by every zone-capable filterer that sets neither `tz` nor `tz_field`; outranks time_zone."),
			"discrete_top_k": map[string]any{
				"type":        "integer",
				"description": "Cap discrete values per field; 0 means no cap.",
			},
			"numeric_percentiles": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "number", "description": "Strictly in (0, 1)."},
			},
			"include_histogram": map[string]any{"type": "boolean"},
			"histogram_bins":    map[string]any{"type": "integer"},
			"histogram_range": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "number"},
				"minItems":    2,
				"maxItems":    2,
				"description": "[min, max] bounds for fixed-width histogram binning. Required when include_histogram=true.",
			},
			"overlays": overlaysSchemaForFacade(overlayFacadeFacet, inst),
		},
		"required":             []string{"fields"},
		"additionalProperties": true,
	}
	if labels := buildLabelsSchema(c, inst); labels != nil {
		requestObject["properties"].(map[string]any)["labels"] = labels
	}
	requestObject["properties"].(map[string]any)["models"] = modelsSchema("Saved model files loaded by name for the filterers' coef() calls (one namespace).")
	facetParams := paramsSchema()
	facetParams["description"] = "Named constants the filterer expressions read, read-only, as params.<name> — the Request params rules: a number (integers kept exact), a string, a bool or a list of ONE of those kinds; never null. Reading an undeclared name is PULSE_PARAMS_UNDECLARED."
	requestObject["properties"].(map[string]any)["params"] = facetParams
	addUnionSlots(requestObject["properties"].(map[string]any))
	dropHiddenSlots(requestObject, &types.FacetRequest{}, inst)
	dropHiddenMultiplicity(requestObject, inst)
	return json.Marshal(requestObject)
}

// extensionNames returns the operator-name slice for a category from the
// snapshot, or nil when no snapshot is registered.
func extensionNames(snap *descx.ExtensionsSnapshot, category string) []string {
	if snap == nil {
		return nil
	}
	var metas []descriptor.OperatorMeta
	switch category {
	case "aggregator":
		metas = snap.Aggregators
	case "attribute":
		metas = snap.Attributes
	case "filterer":
		metas = snap.Filterers
	case "grouper":
		metas = snap.Groupers
	case "window":
		metas = snap.Windows
	case "feature":
		metas = snap.Features
	case "test":
		metas = snap.Tests
	case "matrix":
		metas = snap.MatrixOps
	case "regression":
		metas = snap.Regressions
	case "overlay":
		metas = snap.Overlays
	case "post_fit":
		metas = snap.PostFits
	default:
		return nil
	}
	if len(metas) == 0 {
		return nil
	}
	out := make([]string, len(metas))
	for i, m := range metas {
		out[i] = m.Name
	}
	return out
}

// enabledNames keeps the names inst enables, in order. A nil or
// unscoped inst returns names unchanged (same slice), so a profile-free
// enum is byte-identical.
func enabledNames(names []string, inst *descx.InstanceSnapshot) []string {
	if !inst.Scoped() {
		return names
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if inst.Enabled(n) {
			out = append(out, n)
		}
	}
	return out
}

// mergeEnumNames merges the built-in names inst enables with the
// instance's extension names, sorting the combined list and removing
// duplicates. Extension names arrive already visible-only (pulse.New
// drops the ones a feature profile omits).
func mergeEnumNames(builtin []string, inst *descx.InstanceSnapshot, category string) []string {
	builtin = enabledNames(builtin, inst)
	customs := extensionNames(inst.Extensions(), category)
	if len(customs) == 0 {
		return builtin
	}
	combined := make([]string, 0, len(builtin)+len(customs))
	combined = append(combined, builtin...)
	combined = append(combined, customs...)
	seen := make(map[string]struct{}, len(combined))
	out := make([]string, 0, len(combined))
	for _, n := range combined {
		if _, dup := seen[n]; dup {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// orderKeySchema is the shared schema for OrderKey entries used by windows
// and tier-1/tier-2 tests.
func orderKeySchema(enumFields []string) map[string]any {
	field := map[string]any{
		"type":        "string",
		"description": "Field name to order by",
	}
	if len(enumFields) > 0 {
		field["enum"] = enumFields
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"field": field,
			"desc": map[string]any{
				"type":        "boolean",
				"description": "Descending order (default false)",
			},
		},
		"required":             []string{"field"},
		"additionalProperties": true,
	}
}

// buildRequestSchemaWithExtensions produces a JSON Schema describing
// types.Request with per-field enums for the bound cohort.
func buildRequestSchemaWithExtensions(c fieldClassification, inst *descx.InstanceSnapshot) (json.RawMessage, error) {
	aggTypes := mergeEnumNames(stringSlice(types.AllAggregationTypes()), inst, "aggregator")
	attrTypes := mergeEnumNames(stringSlice(types.AllAttributeTypes()), inst, "attribute")
	filterTypes := mergeEnumNames(stringSlice(types.AllFiltererTypes()), inst, "filterer")
	groupTypes := mergeEnumNames(stringSlice(types.AllGroupTypes()), inst, "grouper")
	windowTypes := mergeEnumNames(stringSlice(types.AllWindowTypes()), inst, "window")
	featureTypes := mergeEnumNames(stringSlice(types.AllFeatureTypes()), inst, "feature")
	testTypes := mergeEnumNames(stringSlice(types.AllTestTypes()), inst, "test")

	requestObject := map[string]any{
		"type":        "object",
		"description": "A request, schema-bound for this cohort: field-name enums are constrained to the cohort's actual fields.",
		"properties": map[string]any{
			"cohort": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"filename": map[string]any{"type": "string"},
					"data_dir": map[string]any{"type": "string"},
				},
				"required":             []string{"filename"},
				"additionalProperties": true,
			},
			"aggregations": map[string]any{
				"type":        "array",
				"description": "Aggregation operations. The request key is \"aggregations\" (NOT \"aggregators\" — \"aggregators\" is the manifest's operator-catalog field name). Each entry selects an AGG_* operator.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":   enumStringField(aggTypes, "Aggregator. Operators differ in the field types they accept: most need a numeric field, AGG_MIN and AGG_MAX also take a date, and AGG_COUNT takes any field. The manifest's accepts_types per operator is the full table."),
						"field":  enumStringField(c.AllFields, "Field to aggregate. Categorical and decimal fields are valid for some operators only — see the type's description and its manifest accepts_types."),
						"label":  map[string]any{"type": "string"},
						"params": map[string]any{},
						"weight": slotWeightSchema(c),
					},
					"required":             []string{"type"},
					"anyOf":                columnInputAnyOf(),
					"additionalProperties": true,
				},
			},
			"attributes": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":       enumStringField(attrTypes, ""),
						"field":      enumStringField(c.Numeric, attributeFieldDescription),
						"label":      map[string]any{"type": "string"},
						"expression": map[string]any{"type": "string"},
						"params":     map[string]any{},
						"weight":     slotWeightSchema(c),
					},
					"required":             []string{"type"}, // ATTR_FORMULA reads an expression, ATTR_REG_PREDICT params.fit, a vector attribute vector / fields
					"additionalProperties": true,
				},
			},
			"filterers": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":       enumStringField(filterTypes, ""),
						"field":      enumStringField(c.AllFields, "Field to filter on. FILTER_EXPRESSION may omit this."),
						"values":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"expression": map[string]any{"type": "string"},
					},
					"required":             []string{"type"},
					"additionalProperties": true,
				},
			},
			"groups": map[string]any{
				"type":        "array",
				"description": "Grouping operations. The request key is \"groups\" (NOT \"groupers\" — \"groupers\" is the manifest's operator-catalog field name). Each entry selects a GROUP_* operator.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":     enumStringField(groupTypes, ""),
						"field":    enumStringField(c.AllFields, "Field to group by. GROUP_CATEGORY takes any field but a set or vector. GROUP_ROUNDED, GROUP_RANGE and GROUP_NUMERIC_RANGES expect numeric. GROUP_DATE expects date or datetime."),
						"interval": map[string]any{"type": "number"},
						"params":   map[string]any{},
						"weight":   slotWeightSchema(c),
					},
					"required":             []string{"type"},
					"anyOf":                columnInputAnyOf(),
					"additionalProperties": true,
				},
			},
			"windows": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":         enumStringField(windowTypes, ""),
						"field":        enumStringField(c.AllFields, "Source field for the window operator (omitted for WIN_ROW_NUMBER / WIN_RANK / WIN_DENSE_RANK)."),
						"label":        map[string]any{"type": "string"},
						"partition_by": map[string]any{"type": "array", "items": enumStringField(c.AllFields, "Partition key field name.")},
						"order_by":     map[string]any{"type": "array", "items": orderKeySchema(c.NumericOrDate)},
						"frame":        map[string]any{"type": "object"},
						"params":       map[string]any{},
					},
					"required":             []string{"type", "order_by"},
					"additionalProperties": true,
				},
			},
			"features": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":   enumStringField(featureTypes, ""),
						"field":  enumStringField(c.AllFields, "Source field for the feature operator."),
						"label":  map[string]any{"type": "string"},
						"params": map[string]any{},
					},
					"required":             []string{"type"},
					"additionalProperties": true,
				},
			},
			"sort": map[string]any{
				"type":  "array",
				"items": orderKeySchema(nil), // sort keys may reference output labels; do not constrain
			},
			"tests":      testsArraySchema(c, testTypes),
			"post_tests": testsArraySchema(c, testTypes),
			"crosstab":   crosstabSchema(c, aggTypes, groupTypes),
			"overlays":   overlaysSchemaForFacade(overlayFacadeRequest, inst),
			"outputs": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"format":      map[string]any{"type": "string"},
						"filename":    map[string]any{"type": "string"},
						"pretty":      map[string]any{"type": "boolean"},
						"include_nil": map[string]any{"type": "boolean"},
					},
					"additionalProperties": true,
				},
			},
		},
		"additionalProperties": true,
	}
	if labels := buildLabelsSchema(c, inst); labels != nil {
		requestObject["properties"].(map[string]any)["labels"] = labels
	}
	reqProps := requestObject["properties"].(map[string]any)
	addRequestSlotDetail(reqProps, c, inst)
	reqProps["weight"] = weightSpecSchema(c, "Request-level row weight, inherited by every weight-bearing slot that sets no `weight` of its own.")
	if overlays, ok := reqProps["overlays"].(map[string]any); ok {
		if items, ok := overlays["items"].(map[string]any); ok {
			items["properties"].(map[string]any)["weight"] = slotWeightSchema(c)
		}
	}
	reqProps["multiplicity"] = multiplicitySchema(
		"Request-level multiple-comparison correction, inherited by every test, post-test and overlay that sets no `multiplicity` of its own (each field on its own: slot, then request, then the compose request, then the instance default). Raw p-values never move; corrected p_adjusted / significant_adjusted ride beside them. {\"method\":\"none\"} opts out. Family `compose` is valid only on a pulse_compose slot.",
		types.AllMultiplicityFamilies(), true)
	bindAttributeFieldTypes(reqProps, c, attrTypes, inst)
	bindSetFieldTypes(reqProps, c, aggTypes, filterTypes, groupTypes)
	dropHiddenSlots(requestObject, &types.Request{}, inst)
	if ct, ok := reqProps["crosstab"].(map[string]any); ok {
		dropHiddenSlots(ct, &types.CrosstabSpec{}, inst)
	}
	dropHiddenWeights(requestObject, inst)
	dropHiddenMultiplicity(requestObject, inst)
	relaxForEachItems(reqProps)

	return json.Marshal(requestObject)
}

// forEachPlaceholderPattern matches a for_each axis placeholder
// (`{{axis}}`, surrounding spaces tolerated) anywhere in a string — the
// grammar the item expansion substitutes. JSON Schema patterns are
// unanchored, so a string carrying one placeholder among literal text
// (`{{ch}}_spend`) matches.
const forEachPlaceholderPattern = `\{\{\s*[A-Za-z_][A-Za-z0-9_]*\s*\}\}`

// relaxForEachItems lets a features / attributes / windows /
// aggregations / matrices item that
// carries a `for_each` spell any cohort-bound string — the operator type,
// a field, partition_by / order_by entries, a regression target or
// predictor, a weight field — as an axis placeholder, while an item
// WITHOUT for_each keeps the strict enum. Each such string becomes
// {"type":"string","anyOf":[{"enum":[…]},{"pattern":…}]}, and the item
// gains `"if":{"required":["for_each"]}` with an `else` that forbids the
// placeholder form at the same sites (unless the string is itself an
// enum member — a field literally named `{{x}}`) — plain draft 2020-12 keywords every
// validating client implements. The `for_each` value itself is never
// relaxed. A slot without a bound `for_each` (capability:for_each hidden:
// the key was never added) is left untouched, so the placeholder branch
// disappears with the capability.
func relaxForEachItems(props map[string]any) {
	for _, slot := range forEachSlots {
		arr, _ := props[slot].(map[string]any)
		item, _ := arr["items"].(map[string]any)
		ip, _ := item["properties"].(map[string]any)
		if _, ok := ip["for_each"]; !ok {
			continue
		}
		forbid := map[string]any{}
		for _, k := range slices.Sorted(maps.Keys(ip)) {
			if k == "for_each" {
				continue
			}
			relaxed, mirror := relaxEnumStrings(ip[k])
			ip[k] = relaxed
			if mirror != nil {
				forbid[k] = mirror
			}
		}
		// A per-type branch (attributeFieldBranches) narrows the same
		// strings: relax its `then` alike, so an item carrying for_each
		// keeps the placeholder form there too. The base `else` above
		// already forbids the placeholder without for_each.
		if branches, ok := item["allOf"].([]any); ok {
			nb := make([]any, len(branches))
			for i, b := range branches {
				bm, _ := b.(map[string]any)
				if then, ok := bm["then"]; ok {
					cp := maps.Clone(bm)
					cp["then"], _ = relaxEnumStrings(then)
					nb[i] = cp
					continue
				}
				nb[i] = b
			}
			item["allOf"] = nb
		}
		if len(forbid) == 0 {
			continue
		}
		item["if"] = map[string]any{"required": []string{"for_each"}}
		item["else"] = map[string]any{"properties": forbid}
	}
}

// relaxEnumStrings returns a copy of a schema node with every enum-bound
// string inside it (through properties, items, oneOf and anyOf) widened
// to also accept an axis placeholder, plus the mirror schema that, applied
// at the node, refuses the placeholder form at exactly those sites (nil
// when the node holds no enum-bound string). The input is never mutated:
// bound schema fragments are shared between slots.
func relaxEnumStrings(node any) (any, map[string]any) {
	n, ok := node.(map[string]any)
	if !ok {
		return node, nil
	}
	if enum, ok := n["enum"]; ok && n["type"] == "string" {
		out := make(map[string]any, len(n)+1)
		for k, v := range n {
			if k != "enum" {
				out[k] = v
			}
		}
		out["anyOf"] = []any{
			map[string]any{"enum": enum},
			map[string]any{"pattern": forEachPlaceholderPattern, "description": "A for_each axis placeholder ({{axis}}); valid only on an item carrying for_each."},
		}
		// The placeholder form is refused unless it is itself an enum
		// member: a cohort field literally named `{{x}}` stays nameable
		// on an item without for_each (#379).
		return out, map[string]any{"not": map[string]any{"type": "string", "pattern": forEachPlaceholderPattern, "not": map[string]any{"enum": enum}}}
	}
	out := make(map[string]any, len(n))
	for k, v := range n {
		out[k] = v
	}
	mirror := map[string]any{}
	if p, ok := n["properties"].(map[string]any); ok {
		np := make(map[string]any, len(p))
		mp := map[string]any{}
		for k, v := range p {
			r, m := relaxEnumStrings(v)
			np[k] = r
			if m != nil {
				mp[k] = m
			}
		}
		out["properties"] = np
		if len(mp) > 0 {
			mirror["properties"] = mp
		}
	}
	if it, ok := n["items"]; ok {
		r, m := relaxEnumStrings(it)
		out["items"] = r
		if m != nil {
			mirror["items"] = m
		}
	}
	var all []any
	for _, kw := range []string{"oneOf", "anyOf"} {
		branches, ok := n[kw].([]any)
		if !ok {
			continue
		}
		nb := make([]any, len(branches))
		for i, b := range branches {
			r, m := relaxEnumStrings(b)
			nb[i] = r
			if m != nil {
				all = append(all, m)
			}
		}
		out[kw] = nb
	}
	if len(all) > 0 {
		mirror["allOf"] = all
	}
	if len(mirror) == 0 {
		return out, nil
	}
	return out, mirror
}

// addUnionSlots declares a root's `union` / `union_source_field`
// slots (types.Request, types.ChainRequest, types.FacetRequest, and
// pulse_sample's arguments) on its properties: the payload schema's
// parity holds them in step. Each caller drops them with the root's
// other hidden slots (dropHiddenSlots) when capability:union is hidden.
func addUnionSlots(props map[string]any) {
	props["union"] = map[string]any{
		"type":        "array",
		"description": "Several labelled cohorts read as one record stream, in place of cohort (never both). Member schemas merge by the shard-archive rules; a virtual categorical source field (union_source_field, default _source) carries each record's member label.",
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"cohort": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"filename": map[string]any{"type": "string"},
						"data_dir": map[string]any{"type": "string"},
					},
					"required":             []string{"filename"},
					"additionalProperties": true,
				},
				"label": map[string]any{"type": "string", "description": "The member's value in the source field: non-empty, unique within the union."},
			},
			"required":             []string{"cohort", "label"},
			"additionalProperties": true,
		},
	}
	props["union_source_field"] = map[string]any{"type": "string", "description": "Name of the union's virtual source field (default _source); only with union, and never a member's own field name."}
}

// addRequestSlotDetail completes a bound Request schema with the slots
// and per-slot keys the payload schema's Request def declares beyond the
// core operator arrays: the slot label, zones, response shaping, the
// components override, joins, regressions, vectors and matrices, plus
// the zone / include / params / regression-attribute keys of the nested
// slots and the window frame. TestBindForInstance_PayloadSchemaParity
// holds the two in step.
func addRequestSlotDetail(props map[string]any, c fieldClassification, inst *descx.InstanceSnapshot) {
	props["label"] = map[string]any{"type": "string", "description": "Slot label. In a pulse_compose batch it names this slot for Compose overlay reference / targets (empty auto-defaults to request_<i+1>); standalone it has no effect."}
	addUnionSlots(props)
	props["time_zone"] = zoneSchema("Request-level IANA zone (`UTC` or an `Area/Location` name) inherited by every zone-capable slot that sets no `tz` of its own. Empty inherits the instance default, then UTC.")
	props["time_zone_field"] = zoneFieldSchema("Request-level per-row zone: a categorical field of IANA zone names inherited by every zone-capable slot that sets neither `tz` nor `tz_field`; outranks time_zone (expressions' to_day() still read time_zone).")
	props["disable_components"] = map[string]any{"type": "boolean", "description": "true suppresses the response's components for this request; false forces them on even when the engine default disables them. Omit to inherit."}
	props["return"] = returnSchema("Response shaping for this request: a preset, include / exclude paths over the response, a wire float precision. Omitted on pulse_process / pulse_compose slots, the MCP default preset `standard` applies; {\"preset\":\"full\"} returns everything.")
	props["joins"] = joinsSchema(c)
	props["regressions"] = regressionsSchema(c, inst)
	props["vectors"] = vectorsSchema()
	props["matrices"] = matricesSchema(c, inst)
	props["models"] = modelsSchema("Saved model files loaded by name, before any record is read, into the namespace Compose `fits` bind: ATTR_REG_PREDICT `fit` and coef() resolve a loaded name like a fit. A name bound twice is PULSE_MODEL_NAME_COLLISION.")
	props["populations"] = populationsSchema()
	props["params"] = paramsSchema()

	itemProps := func(slot string) map[string]any {
		arr, _ := props[slot].(map[string]any)
		items, _ := arr["items"].(map[string]any)
		p, _ := items["properties"].(map[string]any)
		return p
	}
	slotZone := zoneSchema("Per-slot IANA zone override; empty inherits the request's time_zone. Accepted only on zone-capable operators (manifest operator `zone` key).")
	slotZoneField := zoneFieldSchema("Per-slot per-row zone: a categorical field of IANA zone names read for each row; empty inherits the request's time_zone_field. Not with `tz`; accepted only on zone-capable operators over a datetime field.")
	for _, slot := range []string{"filterers", "groups", "features", "attributes"} {
		itemProps(slot)["tz"] = slotZone
		itemProps(slot)["tz_field"] = slotZoneField
	}
	itemProps("filterers")["params"] = map[string]any{"description": "Operator-specific configuration (e.g. FILTER_DATE_RANGES' inline `ranges`)."}
	itemProps("groups")["include"] = groupIncludeSchema()
	itemProps("groups")["vector"] = groupVectorSchema()
	itemProps("groups")["fields"] = groupFieldsSchema()
	aggs := itemProps("aggregations")
	aggs["vector"] = map[string]any{"type": "string", "description": "Vector aggregators (AGG_VEC_MEAN, AGG_VEC_SUM, AGG_VEC_SD, and any extension aggregator whose manifest entry declares vector_input): the request's vectors entry whose members are aggregated; exactly one of vector / fields, and no field."}
	aggs["fields"] = map[string]any{"type": "array", "description": "Vector aggregators (built-in, or an extension declaring vector_input): inline members (names and / or globs); exactly one of vector / fields.", "items": map[string]any{"type": "string"}}
	attr := itemProps("attributes")
	attr["target"] = enumStringField(c.Numeric, "Dependent variable for the regression attributes (ATTR_REG_FITTED / RESIDUAL / LEVERAGE / INFLUENCE).")
	attr["predictors"] = map[string]any{"type": "array", "description": "Independent variables for the regression attributes; at least one.", "items": enumStringField(c.Numeric, "")}
	attr["penalty"] = enumStringField([]string{"l1", "l2", "elasticnet"}, "Regression-attribute OLS penalty; omit for none. ATTR_REG_LEVERAGE / ATTR_REG_INFLUENCE (and ATTR_REG_RESIDUAL kind standardized / studentized) refuse one.")
	attr["alpha"] = map[string]any{"type": "number", "description": "Penalty strength (> 0) when penalty is set."}
	attr["l1_ratio"] = map[string]any{"type": "number", "description": "Elastic-net mixing in (0, 1) when penalty is elasticnet."}
	attr["vector"] = map[string]any{"type": "string", "description": "Vector-input attributes (ATTR_MAHALANOBIS, ATTR_PC_SCORE, ATTR_FACTOR_SCORE, ATTR_SCALE_SCORE, ATTR_PROFILE_SIMILARITY, ATTR_VEC_DISTANCE): the request's vectors entry whose members are the attribute's fields; exactly one of vector / fields."}
	attr["fields"] = map[string]any{"type": "array", "description": "Vector-input attributes: inline members (names and / or globs); exactly one of vector / fields.", "items": map[string]any{"type": "string"}}
	attr["subject_field"] = enumStringField(c.AllFields, "ATTR_PREVIOUS_STATE: the field identifying each record's subject (any scalar type but a set or vector).")
	attr["order_field"] = enumStringField(c.AllFields, "ATTR_PREVIOUS_STATE: the date or datetime field ordering each subject's records by instant.")
	itemProps("windows")["frame"] = frameSchema()
	if inst.Enabled(descx.FeatureForEach) {
		for _, slot := range forEachSlots {
			if ip := itemProps(slot); ip != nil {
				ip["for_each"] = forEachSchema()
			}
		}
	}

	if ct, ok := props["crosstab"].(map[string]any); ok {
		ctProps, _ := ct["properties"].(map[string]any)
		for _, axis := range []string{"rows", "columns"} {
			a, _ := ctProps[axis].(map[string]any)
			items, _ := a["items"].(map[string]any)
			p, _ := items["properties"].(map[string]any)
			// Both axes share one item map: write a fresh copy per axis
			// so the marshalled schema never aliases.
			np := make(map[string]any, len(p)+2)
			for k, v := range p {
				np[k] = v
			}
			np["include"] = groupIncludeSchema()
			np["vector"] = groupVectorSchema()
			np["fields"] = groupFieldsSchema()
			np["tz"] = slotZone
			np["tz_field"] = slotZoneField
			nItems := make(map[string]any, len(items))
			for k, v := range items {
				nItems[k] = v
			}
			nItems["properties"] = np
			a["items"] = nItems
		}
	}
}

// zoneSchema is an IANA zone name (`UTC` or `Area/Location`).
func zoneSchema(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

// zoneFieldSchema is a per-row zone field key (`tz_field`,
// `time_zone_field`): a field name. Deliberately not an enum of the
// bound cohort's categoricals — a joined or chain-stage column is a
// valid zone field the bound schema does not list; the request-time
// resolver judges it.
func zoneFieldSchema(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

// groupIncludeSchema is Group.include: the bucket allowlist.
// groupVectorSchema / groupFieldsSchema declare a grouper slot's
// vector input (GROUP_KMEANS), on groups and both crosstab axes.
func groupVectorSchema() map[string]any {
	return map[string]any{"type": "string", "description": "Vector-input groupers (GROUP_KMEANS): the request's vectors entry whose members are clustered; exactly one of vector / fields, and no field."}
}

func groupFieldsSchema() map[string]any {
	return map[string]any{"type": "array", "description": "Vector-input groupers (GROUP_KMEANS): inline members (names and / or globs); exactly one of vector / fields.", "items": map[string]any{"type": "string"}}
}

func groupIncludeSchema() map[string]any {
	return map[string]any{
		"type":        "array",
		"description": "Bucket allowlist, in output order, for GROUP_CATEGORY / GROUP_SET_VALUE / GROUP_SET_PER_ELEMENT (flagged on other groupers); omit for every bucket.",
		"items":       map[string]any{"type": "string"},
	}
}

// returnSchema is the {preset, include, exclude, precision} block
// (types.Return).
func returnSchema(description string) map[string]any {
	paths := func(d string) map[string]any {
		return map[string]any{"type": "array", "description": d, "items": map[string]any{"type": "string"}}
	}
	return map[string]any{
		"type":        "object",
		"description": description,
		"properties": map[string]any{
			"preset":        enumStringField(stringSlice(types.AllReturnPresets()), "Predefined selection; an include list without one starts from an empty base."),
			"include":       paths("Paths to add (`.` separates keys, `[*]` steps into arrays, a trailing `*` globs a key prefix)."),
			"exclude":       paths("Paths to remove; exclude wins over include. An excluded part is absent, never null."),
			"precision":     map[string]any{"type": "integer", "minimum": 0, "maximum": 17, "description": "Significant digits per wire float, 1-17; 0 is unlimited."},
			"date_instants": map[string]any{"type": "boolean", "description": "Adds, rather than selects: true gives every GROUP_DATE bucket in the grouper components a period_start_at instant (RFC 3339 with offset, the period's start in the slot's zone); keys are unchanged. Needs components kept (not under standard / minimal alone). Refused on a Compose-level return."},
		},
		"additionalProperties": false,
	}
}

// joinsSchema is Request.joins (types.JoinSpec). left_field names this
// cohort's fields; right_field names the join targets' fields when the
// schema was bound with them (BindForInstanceWithJoins), else it is a
// free string.
func joinsSchema(c fieldClassification) map[string]any {
	leftFields := c.AllFields
	if c.JoinLeft != nil {
		leftFields = c.JoinLeft
	}
	rightField := map[string]any{"type": "string", "description": "Key field on the right cohort."}
	if len(c.JoinRight) > 0 {
		rightField = enumStringField(c.JoinRight, "Key field on the right cohort.")
	}
	return map[string]any{
		"type":        "array",
		"description": "Hash join against another cohort (at most one per request). Field enums carry the joined names only for a join target named when the schema was bound (pulse_inspect `joins`); predict resolves the joined schema.",
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"right": map[string]any{"type": "string", "description": "Right-side cohort path (single file, shard archive or archive#shard.pulse)."},
				"kind":  map[string]any{"type": "string", "description": "Join kind, SQL semantics: inner (the default; matched rows only), left (every left row; an unmatched row's right fields are null), anti (the left rows with no match, left fields only) or outer (every left row, then every unmatched right row with null left fields). Omit for inner."},
				"as":    map[string]any{"type": "string", "description": "Prefix prepended to every right-side field name."},
				"on": map[string]any{
					"type":        "array",
					"description": "Equi-join key pairs, AND-ed; at least one.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"left_field":  enumStringField(leftFields, "Key field on this cohort."),
							"right_field": rightField,
						},
						"required":             []string{"left_field", "right_field"},
						"additionalProperties": false,
					},
				},
			},
			"required":             []string{"right", "on"},
			"additionalProperties": false,
		},
	}
}

// regressionTargets is a regression target's field set: the numeric
// fields, plus the categorical ones REG_MULTINOMIAL models, sorted.
func regressionTargets(c fieldClassification) []string {
	out := append(append([]string(nil), c.Numeric...), c.Categorical...)
	slices.Sort(out)
	return slices.Compact(out)
}

// regressionsSchema is Request.regressions (types.RegressionSpec).
func regressionsSchema(c fieldClassification, inst *descx.InstanceSnapshot) map[string]any {
	num := func(d string) map[string]any { return map[string]any{"type": "number", "description": d} }
	integer := func(d string) map[string]any { return map[string]any{"type": "integer", "description": d} }
	out := map[string]any{
		"type":        "array",
		"description": "Regression fits (REG_*), each a result in the response's regressions.",
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"type":        enumStringField(mergeEnumNames(stringSlice(types.AllRegressionTypes()), inst, "regression"), ""),
				"name":        map[string]any{"type": "string", "description": "Result name; defaults from type and target."},
				"target":      enumStringField(regressionTargets(c), "Response variable: numeric, or categorical for REG_MULTINOMIAL."),
				"predictors":  map[string]any{"type": "array", "description": "Predictor fields; at least one.", "items": enumStringField(c.Numeric, "")},
				"penalty":     enumStringField([]string{"l1", "l2", "elasticnet"}, "REG_OLS / REG_GLM (binomial, poisson, negative_binomial) / REG_MULTINOMIAL (symmetric: every category, no reference) regularization; omit for none."),
				"alpha":       num("Penalty strength (> 0) when penalty is set."),
				"l1_ratio":    num("Elastic-net mixing in (0, 1); elasticnet only."),
				"unpenalized": map[string]any{"type": "array", "description": "REG_OLS, REG_GLM or REG_MULTINOMIAL, any penalty (l1, l2 or elasticnet): predictors the penalty skips (glmnet penalty.factor 0); no penalty refuses it.", "items": enumStringField(c.Numeric, "")},
				"bounds": map[string]any{
					"type":        "object",
					"description": "REG_OLS only: {nonnegative: [predictors]} constrains those slopes >= 0; a binding bound nulls the inference (resample bootstrap for replicate SEs). Refused with a penalty, selection or robust covariance.",
					"properties": map[string]any{
						"nonnegative": map[string]any{"type": "array", "description": "Predictors whose coefficient must be >= 0.", "items": enumStringField(c.Numeric, "")},
					},
					"additionalProperties": false,
				},
				"family":     enumStringField(reglink.Families(), "REG_GLM error family (required for REG_GLM); negative_binomial is NB2 for over-dispersed counts, theta estimated unless theta fixes it."),
				"link":       enumStringField(reglink.All(), "REG_GLM link, one of the family's: binomial logit (default), probit, cloglog; poisson log (default), identity, sqrt; gamma inverse (default), log, identity; negative_binomial log (default), identity, sqrt."),
				"theta":      num("REG_GLM negative_binomial only: a fixed theta > 0 (glm(negative.binomial(theta))); omit to estimate it by maximum likelihood."),
				"dispersion": enumStringField(types.AllNegBinDispersions(), "REG_GLM negative_binomial with a fixed theta only: fixed (default, phi = 1) or estimated (Pearson chi-square / df, t inference)."),
				"reference":  map[string]any{"type": "string", "description": "REG_MULTINOMIAL only (unpenalized): the baseline category, one of the target's labels; omit for the first fitted level."},
				"max_iters":  integer("Iteration cap for iterative fits; 0 uses the operator default."),
				"tol":        num("Relative convergence tolerance; 0 uses the operator default."),
				"prior":      map[string]any{"type": "string", "description": "REG_BAYES_LINEAR prior family: nig."},
				"prior_mu":   map[string]any{"type": "array", "description": "REG_BAYES_LINEAR prior mean, intercept first then one per predictor.", "items": map[string]any{"type": "number"}},
				"prior_precision": map[string]any{
					"description": "REG_BAYES_LINEAR prior precision: a number (every coefficient; 0 = default 1e-3) or one entry per coefficient, intercept first then predictors (0 = flat prior).",
					"oneOf":       []any{map[string]any{"type": "number", "minimum": 0}, map[string]any{"type": "array", "items": map[string]any{"type": "number", "minimum": 0}}},
				},
				"prior_shape":      num("REG_BAYES_LINEAR inverse-gamma shape."),
				"prior_rate":       num("REG_BAYES_LINEAR inverse-gamma rate."),
				"credible_level":   num("REG_BAYES_LINEAR credible-interval mass; 0 means 0.95."),
				"conf_level":       num("Coverage of the coefficient intervals ci_lower / ci_upper, 0 < c < 1; 0 means 0.95 (REG_BAYES_LINEAR: credible_level)."),
				"resample":         enumStringField([]string{"jackknife", "bootstrap"}, "Resampling layer; omit for none."),
				"bootstrap_iters":  integer("Bootstrap replicates when resample is bootstrap, used as given; <= 0 means 1000. Echoed as bootstrap_requested / bootstrap_succeeded."),
				"jackknife_groups": integer("resample jackknife only: delete-a-group jackknife over this many seeded random groups (>= 2) instead of leave-one-out; exclusive with jackknife_by."),
				"jackknife_by":     map[string]any{"type": "string", "description": "resample jackknife only: field whose distinct values are the delete-a-cluster jackknife's groups; exclusive with jackknife_groups."},
				"rng_seed":         integer("Bootstrap RNG and jackknife_groups assignment seed."),
				"selection":        enumStringField([]string{"forward", "backward", "stepwise"}, "Subset selection; omit for none."),
				"intercept":        map[string]any{"type": "boolean", "description": "REG_OLS only: false fits through the origin (intercept pinned to 0, null inference on it; uncentred R², df N − p). Unpenalized, unbounded, classical covariance only."},
				"solver":           enumStringField(regsolve.Solvers(), "REG_OLS least-squares method of an unpenalized, unbounded fit: qr (default, streaming QR) or normal (normal equations by Cholesky, less accurate on an ill-conditioned design)."),
				"criterion":        enumStringField([]string{"aic", "bic"}, "Information criterion; required with selection."),
				"vcov":             map[string]any{"type": "boolean", "description": "Also emit the coefficient covariance (vcov) and its correlation matrix; replicate covariance under resample, the final refit's under selection; refused on l1 / elasticnet."},
				"covariance": map[string]any{
					"type":        "object",
					"description": "REG_OLS / REG_GLM / REG_BAYES_LINEAR standard-error estimator (REG_MULTINOMIAL / REG_ORDINAL: hc0, hc1, cluster); omit for classical. Drives std_errors, p_values, ci_lower / ci_upper and vcov (Bayes: Muller sandwich posterior replaces the posterior covariance). Robust types run buffered; refused beside penalty, resample or selection.",
					"properties": map[string]any{
						"type":     enumStringField(stringSlice(types.AllCovarianceTypes()), "classical, hc0-hc3 (heteroskedasticity-robust), cluster (CR1; REG_OLS df = clusters - 1; two-way with cluster2), hac (Newey-West; per entity with entity), driscoll_kraay (panel: period-summed scores, Newey-West over the periods)."),
						"cluster":  map[string]any{"type": "string", "description": "type cluster: categorical or unsigned-integer field whose levels are the clusters (at least 2)."},
						"cluster2": map[string]any{"type": "string", "description": "type cluster, beside cluster: a second cluster field for two-way clustering (Cameron-Gelbach-Miller V1 + V2 - V12; REG_OLS df = min(clusters) - 1). REG_OLS / REG_GLM / REG_BAYES_LINEAR only."},
						"order_by": map[string]any{"type": "string", "description": "types hac / driscoll_kraay: date, datetime or numeric field ordering the series; unique per row (per entity with entity)."},
						"entity":   map[string]any{"type": "string", "description": "types hac / driscoll_kraay: categorical, unsigned-integer, date, datetime or packed_bool field naming the panel entity (hac: per-entity Newey-West); an entity may not repeat an order_by value."},
						"lags": map[string]any{
							"description": "types hac / driscoll_kraay: truncation lag, a non-negative integer or \"auto\" (default) = floor(4*(n/100)^(2/9)), n the rows (plain hac) or the distinct order_by periods.",
							"oneOf":       []any{map[string]any{"type": "integer", "minimum": 0}, map[string]any{"const": "auto"}},
						},
					},
					"required":             []string{"type"},
					"additionalProperties": false,
				},
				"margins": map[string]any{
					"type":        "object",
					"description": "REG_OLS / REG_GLM / REG_MULTINOMIAL or a model declaring margins (per level on a categorical response, keys \"<level>:<term>\"): report marginal effects (margins) with delta-method SEs on the fit's covariance (under resample, each replicate re-estimates them: replicate SEs); {} = average marginal effects of every predictor on the response scale. Refused beside penalty, selection or bounds, and over a derived predictor.",
					"properties": map[string]any{
						"type":   enumStringField(types.AllMarginsTypes(), "ame (default): average marginal effect over the fitted rows; mem: at the predictor means."),
						"terms":  map[string]any{"type": "array", "description": "Predictors to report (each a listed predictor, once); omit for all.", "items": enumStringField(c.Numeric, "")},
						"scale":  enumStringField(types.AllMarginsScales(), "response (default): d mean / dx; link: d eta / dx (the coefficient)."),
						"binary": enumStringField(types.AllMarginsBinary(), "slope (default); contrast: a predictor whose fitted values are all 0/1 reports mu(1) - mu(0), listed in contrasts."),
					},
					"additionalProperties": false,
				},
				"collinearity": map[string]any{
					"type":        "object",
					"description": "REG_OLS / REG_GLM only: report each term's variance inflation factor (collinearity: vif, tolerance, df; gvif_scaled with groups); {} = the VIF of every predictor on the fit's design. Refused without an intercept, beside selection, under fewer than two terms, and on REG_GLM with a penalty unless basis is predictors.",
					"properties": map[string]any{
						"basis": enumStringField(types.AllCollinearityBases(), "model (default): the fit's weighted design (car::vif on the fit; IRLS working weights on REG_GLM); predictors: the prior-weighted predictor correlation alone."),
						"groups": map[string]any{
							"type":        "array",
							"description": "Multi-predictor terms judged together by the generalized VIF (e.g. a one-hot block's dummies); every other predictor is its own term.",
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"name":       map[string]any{"type": "string", "description": "The term's key in the result; unlike every other term's."},
									"predictors": map[string]any{"type": "array", "description": "The term's predictors, each a listed predictor in at most one group.", "items": enumStringField(c.Numeric, "")},
								},
								"required":             []string{"name", "predictors"},
								"additionalProperties": false,
							},
						},
					},
					"additionalProperties": false,
				},
				"term_tests":   map[string]any{"type": "boolean", "description": "REG_MULTINOMIAL only: add term_tests — per predictor the joint Wald χ² (the fit's covariance) and LR χ² (refit without it; absent under a probability weight) of its K−1 coefficients, df K−1 (car::Anova(multinom)). Refused beside penalty, selection or resample, and on every other type."},
				"exponentiate": map[string]any{"type": "boolean", "description": "REG_MULTINOMIAL / REG_ORDINAL only: add exponentiated {estimates, std_errors, ci_lower, ci_upper} beside the raw coefficients — relative-risk ratios exp(β) (multinomial, every key), cumulative odds ratios (ordinal, predictors only), delta-method SE exp(β)·SE, exp of each interval bound — on the fit's own covariance. Refused on every other type."},
				"weight":       slotWeightSchema(c),
				"multiplicity": regressionMultiplicitySchema(),
				"params": map[string]any{
					"type":        "object",
					"description": "An extension REG_* model's own configuration: only the keys its manifest entry (extensions.regressions[].params, those not marked slot) declares; any other key is PULSE_REQUEST_UNKNOWN_FIELD, and a value not of its declared json_type or a missing required param is PULSE_REQUEST_PARAM_INVALID. A built-in REG_* type takes no params: its options are the entry's top-level keys.",
				},
			},
			"required":             []string{"type", "target"},
			"additionalProperties": true,
		},
	}
	addModelSave(out, inst, "Write the finished fit as a model file at this path (relative to the data root, ending .pulse-model.json), atomically; overwriting warns PULSE_MODEL_OVERWRITTEN.")
	addRegressionHoldout(out, inst)
	addRegressionOrder(out, inst)
	return out
}

// addRegressionOrder adds the `order` property to the regressions array
// schema's items when inst enables capability:regression_order.
func addRegressionOrder(arr map[string]any, inst *descx.InstanceSnapshot) {
	if !inst.Enabled(descx.FeatureRegressionOrder) {
		return
	}
	gaps := make([]string, 0, len(types.AllOrderGaps()))
	for _, g := range types.AllOrderGaps() {
		gaps = append(gaps, string(g))
	}
	props := arr["items"].(map[string]any)["properties"].(map[string]any)
	props["order"] = map[string]any{
		"type":        "object",
		"description": "Fit the rows in order: {field (an unsigned integer period index, date or datetime), partition (optional: the field splitting a panel into series), gaps (\"refuse\", the default)}. The rows are sorted by field per series after listwise deletion; a repeated period or a step that is not the cadence fails the slot alone (PROCESSING_REGRESSION_ORDER). Required by an order-dependent model; forces the buffered path.",
		"properties": map[string]any{
			"field":     map[string]any{"type": "string"},
			"partition": map[string]any{"type": "string"},
			"gaps":      map[string]any{"type": "string", "enum": gaps},
		},
		"required":             []string{"field"},
		"additionalProperties": false,
	}
}

// addRegressionHoldout adds the `holdout` property to the regressions
// array schema's items when inst enables capability:regression_holdout.
func addRegressionHoldout(arr map[string]any, inst *descx.InstanceSnapshot) {
	if !inst.Enabled(descx.FeatureRegressionHoldout) {
		return
	}
	props := arr["items"].(map[string]any)["properties"].(map[string]any)
	props["holdout"] = map[string]any{
		"type":        "string",
		"description": "Boolean expression over the built record (schema fields, features, attributes, windows, post-window attributes): true rows are held out of the fit and scored after it, null rows join neither. Adds holdout {n, n_null, rmse, mae, r2} to the result; forces the buffered path.",
	}
}

// addModelSave adds the `save` property to an array schema's items when
// inst enables capability:model_save.
func addModelSave(arr map[string]any, inst *descx.InstanceSnapshot, desc string) {
	if !inst.Enabled(descx.FeatureModelSave) {
		return
	}
	props := arr["items"].(map[string]any)["properties"].(map[string]any)
	props["save"] = map[string]any{"type": "string", "description": desc}
}

// modelsSchema is Request.models / FacetRequest.models
// (types.ModelRef): model files a `save` wrote, loaded by name. Dropped
// with the slot when capability:models is hidden (dropHiddenSlots).
func modelsSchema(desc string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": desc,
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":   map[string]any{"type": "string", "description": "The name references use; unique across the request's models and any fit."},
				"path":   map[string]any{"type": "string", "description": "The model file, relative to the data root, ending .pulse-model.json (or .pulse-sem.json: a saved SEM fit). Set exactly one of path and inline."},
				"inline": map[string]any{"type": "object", "description": "An inline coefficient-only model instead of a file: the model-file document (model_format_version 1, type, target, predictors, terms, coefficients); any number may be a scalar expression over params.<name>. Types REG_OLS, REG_GLM, REG_BAYES_LINEAR, REG_MMM_HILL, REG_MMM_BAYES. coef(), sweep_axis() and response() read it; scoring it is refused."},
			},
			"required":             []string{"name"},
			"additionalProperties": false,
		},
	}
}

// populationsSchema is Request.populations (types.PopulationRef):
// population files a vector fit's `save` wrote, loaded by name as
// vector fits. Dropped with the slot when capability:models is hidden
// (dropHiddenSlots).
// inheritedParamsSchema is a root's top-level params (pulse_compose,
// pulse_process_chain): paramsSchema's shape, merged into every
// sub-request before any runs, a name the sub-request declares itself
// winning. Dropped with the slot when capability:params is hidden
// (dropHiddenSlots).
func inheritedParamsSchema(sub, extra string) map[string]any {
	out := paramsSchema()
	out["description"] = "Named constants every " + sub + " inherits into its own params (a name it declares itself wins), read as params.<name>. Same value rules as a request's params: a number, a string, a bool or a list of ONE of those kinds; never null." + extra
	return out
}

// paramsSchema is Request.params: named constants the request's
// expressions read as params.<name> — the payload schema's shape
// (identifier names; a number, string, bool or a one-kind list).
func paramsSchema() map[string]any {
	list := func(t string) map[string]any {
		return map[string]any{"type": "array", "items": map[string]any{"type": t}}
	}
	return map[string]any{
		"type":          "object",
		"description":   "Named constants every expression of this request (formulas, filter expressions, total() arguments, a regression holdout, overlay formulas) reads, read-only, as params.<name> — typed values, never spliced into the expression text. A value is a number (integers kept exact), a string, a bool or a list of ONE of those kinds (for `x in params.list`); never null. Reading an undeclared name is PULSE_PARAMS_UNDECLARED.",
		"propertyNames": map[string]any{"pattern": "^[A-Za-z_][A-Za-z0-9_]*$"},
		"additionalProperties": map[string]any{
			"anyOf": []any{
				map[string]any{"type": "number"},
				map[string]any{"type": "string"},
				map[string]any{"type": "boolean"},
				list("number"),
				list("string"),
				list("boolean"),
			},
		},
	}
}

func populationsSchema() map[string]any {
	return map[string]any{
		"type":        "array",
		"description": "Saved population files (a Compose vector fit's save) loaded by name, before any record is read, as vector fits: a fitted attribute's or MAT_* slot's params.fit resolves a loaded name like a Compose vector fit, aligned by member label. A name bound twice is PULSE_MODEL_NAME_COLLISION.",
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name": map[string]any{"type": "string", "description": "The name params.fit uses; unique across the request's models, populations and any fit."},
				"path": map[string]any{"type": "string", "description": "The population file, relative to the data root, ending .pulse-population.json."},
			},
			"required":             []string{"name", "path"},
			"additionalProperties": false,
		},
	}
}

// vectorsSchema is Request.vectors (types.VectorSpec). Members may be
// globs, so the field list carries no enum.
func vectorsSchema() map[string]any {
	return map[string]any{
		"type":        "array",
		"description": "Named batteries of numeric fields that matrices reference by name. Set exactly one of fields and pattern.",
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":        map[string]any{"type": "string", "description": "Request-scoped vector name."},
				"fields":      map[string]any{"type": "array", "description": "Member names and / or globs (`*`, `?`, `[`), expanded in schema order.", "items": map[string]any{"type": "string"}},
				"pattern":     map[string]any{"type": "string", "description": "Go regular expression over field names (unanchored)."},
				"labels":      map[string]any{"type": "array", "description": "Display labels, one per resolved member.", "items": map[string]any{"type": "string"}},
				"coerce":      enumStringField(stringSlice(types.AllVectorCoerces()), "binary admits packed_bool members as 0 / 1."),
				"kind":        enumStringField(stringSlice(types.AllVectorKinds()), "What the values mean; picks the default metric when an operator names none and flags a poorly fitting explicit one (PULSE_VECTOR_METRIC_UNSUITED)."),
				"scale_min":   map[string]any{"type": "number", "description": "kind scale only, with scale_max: the battery's response range (stands in for MAT_RELIABILITY's own)."},
				"scale_max":   map[string]any{"type": "number", "description": "kind scale only, with scale_min: the battery's response range."},
				"standardize": enumStringField(stringSlice(types.AllVectorStandardizes()), "zscore z-scores every member (population SD over the matrix's listwise rows) before a listwise co-moment MAT_* reads it; any other consumer refuses the vector."),
			},
			"required":             []string{"name"},
			"additionalProperties": false,
		},
	}
}

// matricesSchema is Request.matrices (types.MatrixSpec).
func matricesSchema(c fieldClassification, inst *descx.InstanceSnapshot) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": "Matrix operators (MAT_*) over a vector or an inline member list, each a result in the response's matrices.",
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"type":     enumStringField(mergeEnumNames(stringSlice(types.AllMatrixTypes()), inst, "matrix"), ""),
				"name":     map[string]any{"type": "string", "description": "Result name; defaults to <TYPE>_<vector> or <TYPE>."},
				"vector":   map[string]any{"type": "string", "description": "A vectors[] entry's name. Set exactly one of vector and fields."},
				"fields":   map[string]any{"type": "array", "description": "Inline members (names and / or globs).", "items": map[string]any{"type": "string"}},
				"params":   map[string]any{"description": "Operator parameters (ddof, missing, max_drop_share, summary); see the operator's skill."},
				"encoding": enumStringField(stringSlice(types.AllMatrixEncodings()), "Values layout; full when omitted."),
				"weight":   slotWeightSchema(c),
				"multiplicity": multiplicitySchema(
					"This spec's own multiple-comparison correction (MAT_CORRELATION / MAT_PARTIAL_CORRELATION only); setting it implies params.inference. Family `matrix` (default) corrects one result's distinct pairs (the upper triangle, per group bucket), `request` pools them with the request's tests. Adds auxiliary.p_adjusted / significant_adjusted beside auxiliary.p. Omit to inherit the request's (it reaches only a spec with params.inference true).",
					[]types.MultiplicityFamily{types.MultiplicityFamilyRequest, types.MultiplicityFamilyMatrix}, true),
			},
			"required":             []string{"type"},
			"additionalProperties": false,
		},
	}
}

// frameSchema is Window.frame (types.FrameSpec).
func frameSchema() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "Window frame bounds. Omitted preceding / following is unbounded; both 0 is the current row.",
		"properties": map[string]any{
			"mode":      enumStringField([]string{"rows"}, "Frame mode (rows is the only mode)."),
			"preceding": map[string]any{"type": "integer", "minimum": 0},
			"following": map[string]any{"type": "integer", "minimum": 0},
		},
		"required":             []string{"mode"},
		"additionalProperties": false,
	}
}

// overlayRefSchema is OverlaySpec.ref (types.OverlayRef): a
// discriminated union with at most one arm set.
func overlayRefSchema() map[string]any {
	obj := func(desc string, props map[string]any) map[string]any {
		return map[string]any{"type": "object", "description": desc, "properties": props, "additionalProperties": false}
	}
	strs := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	return map[string]any{
		"type":          "object",
		"description":   "Discriminated reference: set at most one arm; empty for implicit-margin kinds. Which arm a kind reads is its manifest overlays[].ref_kinds.",
		"maxProperties": 1,
		"properties": map[string]any{
			"margin":         obj("Margin reference.", map[string]any{"axis": map[string]any{"type": "string"}}),
			"sibling":        obj("Sibling bucket reference.", map[string]any{"field": map[string]any{"type": "string"}, "value": map[string]any{"type": "string"}}),
			"baseline_index": obj("Baseline bucket by position or key.", map[string]any{"position": map[string]any{"type": "integer"}, "row": strs, "column": strs}),
			"prior":          obj("Prior-period reference.", map[string]any{"lag": map[string]any{"type": "integer"}}),
			"rolling_mean":   obj("Rolling-mean reference.", map[string]any{}),
			"yoy":            obj("Year-over-year reference.", map[string]any{}),
			"population":     obj("Population cohort (facet kinds).", map[string]any{"cohort": map[string]any{"type": "string"}}),
			"slot":           obj("Compose slot reference.", map[string]any{"name": map[string]any{"type": "string"}}),
			"stage":          obj("Chain stage reference; one of index / name.", map[string]any{"index": map[string]any{"type": "integer", "minimum": 0}, "name": map[string]any{"type": "string"}}),
			"matrix":         obj("Matrix-result reference: a request matrices entry by effective name (every group bucket).", map[string]any{"name": map[string]any{"type": "string"}}),
		},
		"additionalProperties": false,
	}
}

// dropHiddenWeights deletes every nested `weight` property (the per-slot
// weights on aggregations, the crosstab cell / margin aggregations /
// axes, tests, post-tests, regressions, attributes, overlays, groups)
// when inst hides capability:weighting — the properties the instance
// payload schema drops and the request-slot gate refuses. The compose
// and chain tools embed this request schema, so they follow. No-op
// unless weighting is hidden.
func dropHiddenWeights(node any, inst *descx.InstanceSnapshot) {
	if inst.Enabled(descx.FeatureWeighting) {
		return
	}
	var walk func(any)
	walk = func(n any) {
		switch v := n.(type) {
		case map[string]any:
			if props, ok := v["properties"].(map[string]any); ok {
				delete(props, "weight")
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(node)
}

// dropHiddenMultiplicity deletes every nested `multiplicity` property
// (the Request and ComposedRequest roots, tests, post-tests, and the
// Request / Facet / Compose overlay specs) when inst hides
// capability:multiplicity — the properties the instance payload schema
// drops and the request-slot gate refuses. The compose, chain and
// predict tools embed these bodies, so they follow. No-op unless
// multiplicity is hidden.
func dropHiddenMultiplicity(node any, inst *descx.InstanceSnapshot) {
	if inst.Enabled(descx.FeatureMultiplicity) {
		return
	}
	var walk func(any)
	walk = func(n any) {
		switch v := n.(type) {
		case map[string]any:
			if props, ok := v["properties"].(map[string]any); ok {
				delete(props, "multiplicity")
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(node)
}

// multiplicitySchema is the {method, family, alpha} correction block
// (types.Multiplicity). families is the set the slot's surface accepts
// (descriptor multiplicity_resolve's per-surface table, widest case);
// alpha is false where the engine refuses an own alpha (a test's block).
func multiplicitySchema(description string, families []types.MultiplicityFamily, alpha bool) map[string]any {
	props := map[string]any{
		"method": enumStringField(stringSlice(types.AllMultiplicityMethods()), "Correction procedure: none (explicit opt-out), bonferroni, holm (family-wise error), bh, by (false discovery rate). Omit to inherit."),
		"family": enumStringField(stringSlice(families), "Which p-values are corrected together. Omit to inherit, then the surface default."),
	}
	if alpha {
		props["alpha"] = map[string]any{
			"type":             "number",
			"exclusiveMinimum": 0,
			"exclusiveMaximum": 1,
			"description":      "Significance level significant_adjusted compares against, in (0, 1). Omit to inherit, then 0.05.",
		}
	}
	return map[string]any{
		"type":                 "object",
		"description":          description,
		"properties":           props,
		"additionalProperties": false,
	}
}

// regressionMultiplicitySchema is a RegressionSpec's own block
// (types.RegressionMultiplicity): the correction block plus the member
// coefficients.
func regressionMultiplicitySchema() map[string]any {
	out := multiplicitySchema(
		"Opt this regression's coefficient p-values into a multiple-comparison family; a type that reports no p-values refuses it. Only a regression's own block makes it a member; method / family / alpha each inherit the request's when omitted. Family `request` (default) pools with the request's tests, `compose` (pulse_compose slots only) across the batch. Adds p_adjusted / significant_adjusted maps beside p_values.",
		[]types.MultiplicityFamily{types.MultiplicityFamilyRequest, types.MultiplicityFamilyCompose}, true)
	out["properties"].(map[string]any)["coefficients"] = map[string]any{
		"type":        "array",
		"description": "Member coefficients: predictor names or (intercept). Omit for every predictor (the intercept excluded).",
		"items":       map[string]any{"type": "string"},
	}
	return out
}

// overlayMultiplicitySchema is an OverlaySpec's own block on the Request
// or Facet overlay host. A Facet layer has no request or compose family.
func overlayMultiplicitySchema(facade overlayFacade) map[string]any {
	families := []types.MultiplicityFamily{types.MultiplicityFamilyLayer, types.MultiplicityFamilyRow, types.MultiplicityFamilyColumn}
	desc := "This layer's own multiple-comparison correction. Family `layer` (default) corrects the layer's p-values together, `row` / `column` per row / column of a matrix layer."
	if facade == overlayFacadeRequest {
		families = append(families, types.MultiplicityFamilyRequest, types.MultiplicityFamilyCompose)
		desc += " Omit to inherit the request's. `request` pools with the request's tests; `compose` (pulse_compose slots only) pools across the batch."
	} else {
		desc += " Omit to inherit the instance default."
	}
	return multiplicitySchema(desc, families, true)
}

// columnInputAnyOf is the "reads a column" rule of an aggregation or
// grouper item: field, vector or fields — at least one present. `field`
// alone is not required: a vector aggregator / grouper reads vector or
// fields instead, and a strict client would otherwise demand a field of
// it. The exactly-one and per-operator rules are the server's, with
// their own refusals.
func columnInputAnyOf() []any {
	return []any{
		map[string]any{"required": []string{"field"}},
		map[string]any{"required": []string{"vector"}},
		map[string]any{"required": []string{"fields"}},
	}
}

// crosstabArrayValuedVectorSchema / crosstabArrayValuedFieldsSchema
// declare a crosstab aggregation slot's vector input: accepted on the
// wire like every aggregation slot's, refused by the crosstab rule
// unless params.element selects one element.
func crosstabArrayValuedVectorSchema() map[string]any {
	return map[string]any{"type": "string", "description": "Vector aggregators only (AGG_VEC_*, or an extension declaring vector_input), which a crosstab refuses when array-valued (the manifest's crosstab.array_valued_aggregators, an extension's array_valued) unless a built-in AGG_VEC_* sets params.element to one member label (a scalar cell)."}
}

func crosstabArrayValuedFieldsSchema() map[string]any {
	return map[string]any{"type": "array", "description": "Vector aggregators only (AGG_VEC_*), which a crosstab refuses (array-valued) unless params.element selects one member label (a scalar cell).", "items": map[string]any{"type": "string"}}
}

// crosstabSchema returns the JSON Schema for the Crosstab section.
func crosstabSchema(c fieldClassification, aggTypes, groupTypes []string) map[string]any {
	groupItem := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"type":     enumStringField(groupTypes, ""),
			"field":    enumStringField(c.AllFields, "Field to group by on this axis."),
			"interval": map[string]any{"type": "number"},
			"params":   map[string]any{},
			"weight":   slotWeightSchema(c),
		},
		"required":             []string{"type"},
		"anyOf":                columnInputAnyOf(),
		"additionalProperties": true,
	}
	return map[string]any{
		"type":        "object",
		"description": "Cross-tabulation directive. Composes rows × columns groupers with a cell aggregation; emits matrix or long-form result. Mutually exclusive with top-level groups + aggregations.",
		"properties": map[string]any{
			"rows": map[string]any{
				"type":        "array",
				"description": "Row-axis groupers. Multiple entries produce nested rows.",
				"items":       groupItem,
			},
			"columns": map[string]any{
				"type":        "array",
				"description": "Column-axis groupers. Multiple entries produce nested columns. Optional: absent or empty yields one implicit column keyed \"Total\" (column_header type TOTAL) holding every record whose row key resolved.",
				"items":       groupItem,
			},
			"cell": map[string]any{
				"type":        "object",
				"description": "Cell aggregation. Most aggregators emit scalar cells (number in matrix payload). Map-valued aggregators (the manifest's crosstab.map_valued_cell_aggregators) emit per-label row-count maps (object); pairing them with normalize=row/column/total raises PULSE_CROSSTAB_NORMALIZE_MAP_VALUED.",
				"properties": map[string]any{
					"type":   enumStringField(aggTypes, ""),
					"field":  enumStringField(c.AllFields, "Field the cell aggregation reads. AGG_COUNT may name any field."),
					"label":  map[string]any{"type": "string"},
					"params": map[string]any{},
					"weight": slotWeightSchema(c),
					"vector": crosstabArrayValuedVectorSchema(),
					"fields": crosstabArrayValuedFieldsSchema(),
				},
				"required":             []string{"type"},
				"anyOf":                columnInputAnyOf(),
				"additionalProperties": true,
			},
			"cells": map[string]any{
				"type":        "array",
				"minItems":    1,
				"description": "Several cell aggregations — measures — rendered as stub rows; mutually exclusive with cell (PULSE_CROSSTAB_CELLS_INVALID when both are set). The matrix row axis gains an innermost MEASURE position (row_header field _measure, type MEASURE): every row key ends with its measure's effective label (label, else TYPE_field), and matrix.cell_labels names each row's measure. Each measure runs exactly as a single-cell crosstab would — its own cells, margins, normalize denominators and components; column margins and the grand total are per measure, on matrix.measures / components.crosstab.measures. Effective labels must be unique (PULSE_CROSSTAB_CELLS_DUPLICATE_LABEL). Only the OVERLAY_PAIRWISE_* overlays run on such a crosstab, once per measure (pairs never cross measures).",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":   enumStringField(aggTypes, ""),
						"field":  enumStringField(c.AllFields, "Field the measure reads. AGG_COUNT may name any field."),
						"label":  map[string]any{"type": "string"},
						"params": map[string]any{},
						"weight": slotWeightSchema(c),
						"vector": crosstabArrayValuedVectorSchema(),
						"fields": crosstabArrayValuedFieldsSchema(),
					},
					"anyOf":                columnInputAnyOf(),
					"additionalProperties": true,
				},
			},
			"margin_aggregations": map[string]any{
				"type":        "array",
				"description": "Auxiliary MARGIN-ONLY aggregations: evaluated into the row / column / grand margin accumulators and never into a cell. Use it to carry a second figure — canonically an unweighted respondent base beside a weighted cell metric — without a second scan of the cohort. Effective labels (label, else TYPE_field) must be unique across the slot and distinct from the cell's, because margin components are keyed by label (PULSE_CROSSTAB_MARGIN_AGG_DUPLICATE_LABEL). Declaring it on a section that displays no margin warns PULSE_CROSSTAB_MARGIN_AGG_UNOBSERVED — the figures have nowhere to land; a normalize direction does not satisfy it, because the margin it requires is a denominator and an auxiliary is never a denominator. Figures surface on components.crosstab as row_margin_aggregations / column_margin_aggregations / grand_total_aggregations, one map per margin slot keyed by effective label, each {value, present, components}; a slot that admitted no record carries present:false and NO value. An auxiliary sees the same record admission as the CELL — a record contributes only if it contributed to a cell — so a null cell field and an axis key its include list drops are absent from it while the cell's own margins still count them.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":   enumStringField(aggTypes, ""),
						"field":  enumStringField(c.AllFields, "Field the auxiliary margin aggregation reads. AGG_COUNT may name any field."),
						"label":  map[string]any{"type": "string"},
						"params": map[string]any{},
						"weight": slotWeightSchema(c),
						"vector": crosstabArrayValuedVectorSchema(),
						"fields": crosstabArrayValuedFieldsSchema(),
					},
					"required":             []string{"type"},
					"anyOf":                columnInputAnyOf(),
					"additionalProperties": true,
				},
			},
			"margins": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"rows":    map[string]any{"type": "boolean"},
					"columns": map[string]any{"type": "boolean"},
					"grand":   map[string]any{"type": "boolean"},
				},
				"additionalProperties": false,
			},
			"normalize": map[string]any{
				"type":        "string",
				"enum":        []string{"none", "row", "column", "total"},
				"description": "Normalization direction. Row/column/total each divide cells by the corresponding margin; none leaves cells raw.",
			},
			"shape": map[string]any{
				"type":        "string",
				"enum":        []string{"matrix", "long"},
				"description": "Output shape. matrix (default) fills the response's crosstab.matrix; long emits tuple rows under data.",
			},
			"normalize_level": map[string]any{
				"type":        "integer",
				"minimum":     0,
				"description": "Zero-indexed depth in the nested axis whose value constitutes the 100% denominator. 0 selects the top-level grouper; len(axis)-1 (default) selects the leaf. Applies only when normalize is row or column; rejected when set with normalize=none or normalize=total.",
			},
			"normalize_within": map[string]any{
				"type":        "integer",
				"minimum":     0,
				"description": "Zero-indexed depth on the OPPOSITE axis whose value fixes a partition of the 100% denominator. With normalize=row it fixes a prefix of the column axis (so the denominator collapses only columns deeper than this level while holding the full row key); with normalize=column it fixes a prefix of the row axis. Composes independently with normalize_level. Rejected when normalize is none or total.",
			},
		},
		"required":             []string{"rows"},
		"additionalProperties": true,
	}
}

// overlayFacade identifies which MCP tool surface a per-facade overlay_kind
// enum belongs to.
type overlayFacade int

const (
	overlayFacadeRequest overlayFacade = iota
	overlayFacadeCompose
	overlayFacadeFacet
	overlayFacadeChain
)

// composeOnlyOverlayKinds enumerates the overlay kinds that resolve their
// Reference / Targets via ComposeOverlaySpec slot labels.
func composeOnlyOverlayKinds() []string {
	return []string{
		string(types.OverlayKindChiSqVsRef),
		string(types.OverlayKindDeltaVsRef),
		string(types.OverlayKindIndexVsRef),
		string(types.OverlayKindPanelIndexVsRef),
		string(types.OverlayKindPropZCell),
		string(types.OverlayKindPropZPanel),
		string(types.OverlayKindRank),
		string(types.OverlayKindTCell),
		string(types.OverlayKindTVsRef),
		string(types.OverlayKindZCell),
		string(types.OverlayKindZVsRef),
	}
}

// chainOnlyOverlayKinds enumerates the overlay kinds whose Ref + Target are
// StageRef values pointing at stages of a ChainRequest.
func chainOnlyOverlayKinds() []string {
	return []string{
		string(types.OverlayKindDeltaVsStage),
		string(types.OverlayKindIndexVsStage),
	}
}

// facetOnlyOverlayKinds enumerates the overlay kinds whose Ref.Population
// resolves to a separate cohort.
func facetOnlyOverlayKinds() []string {
	return []string{
		string(types.OverlayKindChiSqVsPop),
		string(types.OverlayKindIndexVsPop),
		string(types.OverlayKindKSVsPop),
		string(types.OverlayKindZScoreVsPop),
	}
}

// overlayKindEnumForFacade returns the per-facade overlay_kind enum drawn
// from descriptor.OverlayCapabilities() filtered by facade membership, with
// embedder-registered kinds merged in.
func overlayKindEnumForFacade(facade overlayFacade, inst *descx.InstanceSnapshot) []string {
	composeSet := stringSetFrom(composeOnlyOverlayKinds())
	chainSet := stringSetFrom(chainOnlyOverlayKinds())
	facetSet := stringSetFrom(facetOnlyOverlayKinds())

	caps := descx.OverlayCapabilities()
	out := make([]string, 0, len(caps))
	for _, c := range caps {
		name := string(c.Kind)
		switch facade {
		case overlayFacadeRequest:
			if composeSet[name] || chainSet[name] || facetSet[name] {
				continue
			}
		case overlayFacadeCompose:
			if !(composeSet[name] || c.Kind == types.OverlayKindFormula) {
				continue
			}
		case overlayFacadeFacet:
			if !facetSet[name] {
				continue
			}
		case overlayFacadeChain:
			if !chainSet[name] {
				continue
			}
		}
		if !inst.Enabled(name) {
			continue
		}
		out = append(out, name)
	}
	out = append(out, extensionOverlayKinds(facade, inst)...)
	return sortedDedupe(out)
}

// extensionOverlayKinds is the instance's extension overlay kinds the
// facade's slot runs (pulse.New already dropped the hidden ones): the
// Request facade lists a kind with a Matrix or Series handler, the
// Compose facade a kind with a Compose handler; no extension kind runs
// on a chain or facet slot.
func extensionOverlayKinds(facade overlayFacade, inst *descx.InstanceSnapshot) []string {
	snap := inst.Extensions()
	if snap == nil {
		return nil
	}
	var out []string
	for _, name := range extensionNames(snap, "overlay") {
		d := snap.OverlayDetails[name]
		switch {
		case facade == overlayFacadeRequest && len(d.HostShapes) > 0,
			facade == overlayFacadeCompose && d.Compose:
			out = append(out, name)
		}
	}
	return out
}

// stringSetFrom builds a membership set from a slice.
func stringSetFrom(in []string) map[string]bool {
	out := make(map[string]bool, len(in))
	for _, s := range in {
		out[s] = true
	}
	return out
}

// sortedDedupe alphabetises and deduplicates a slice, returning a new slice.
// Per-facade enums consume this so the emitted JSON Schema is byte-stable.
func sortedDedupe(in []string) []string {
	if len(in) == 0 {
		return in
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// overlaysSchemaForFacade returns the JSON Schema fragment describing the
// Overlays array on the named facade's request shape.
func overlaysSchemaForFacade(facade overlayFacade, inst *descx.InstanceSnapshot) map[string]any {
	kinds := overlayKindEnumForFacade(facade, inst)
	kindField := map[string]any{
		"type":        "string",
		"description": "Overlay kind. The enum lists the kinds this request shape (process, compose, facet or chain) accepts; the manifest's overlays entries give each kind's shapes, scopes and ref kinds.",
	}
	if len(kinds) > 0 {
		kindField["enum"] = kinds
	}
	switch facade {
	case overlayFacadeCompose:
		return map[string]any{
			"type":        "array",
			"description": "Compose-only overlay layer specifications. Each entry produces one layer in the response's overlays, in matching order. reference and targets name slot labels (an empty label defaults to request_<i+1>).",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":      map[string]any{"type": "string", "description": "Renderer-facing label. Empty triggers a deterministic default keyed by kind, reference and targets."},
					"kind":      kindField,
					"scope":     map[string]any{"type": "string", "description": "Where the overlay lands relative to the target slot's result."},
					"reference": map[string]any{"type": "string", "description": "The baseline slot's label (after the request_<i+1> default)."},
					"targets":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "One-or-more slot labels whose results this overlay decorates."},
					"level":     map[string]any{"type": "integer", "minimum": 0, "description": "Matrix-shape Compose: same-axis prefix depth. Ignored on non-matrix kinds."},
					"within":    map[string]any{"type": "integer", "minimum": 0, "description": "Matrix-shape Compose: opposite-axis prefix depth. Ignored on non-matrix kinds."},
					"params":    map[string]any{"description": "Kind-specific configuration: the manifest's overlays entry for the kind lists its params."},
					"options": map[string]any{
						"type":        "object",
						"description": "Per-spec optimization knobs.",
						"properties": map[string]any{
							"max_panel_targets": map[string]any{"type": "integer", "minimum": 0, "description": "Cap on target slots a multi-reference kind (OVERLAY_PROP_Z_PANEL) folds; 0 uses the default 16. Over the cap is PULSE_OVERLAY_PANEL_TARGETS_OVER_CAP."},
							"dict_prefix_fast":  map[string]any{"type": "boolean", "description": "Opt into the byte-equal dictionary-prefix fast path for cross-slot categorical comparison (default: the safe by-label join); drifted prefixes are PULSE_OVERLAY_DICT_PREFIX_DRIFT."},
						},
						"additionalProperties": false,
					},
					"multiplicity": multiplicitySchema(
						"This layer's own multiple-comparison correction; omit to inherit the compose request's. Family `layer` (default) corrects the layer's p-values together, `row` / `column` per row / column of a matrix layer, `compose` pools with every compose-family member of the batch.",
						[]types.MultiplicityFamily{types.MultiplicityFamilyLayer, types.MultiplicityFamilyRow, types.MultiplicityFamilyColumn, types.MultiplicityFamilyCompose}, true),
				},
				"required":             []string{"kind", "reference"},
				"additionalProperties": true,
			},
		}
	case overlayFacadeChain:
		stageRef := map[string]any{
			"type":        "object",
			"description": "Discriminated stage reference — populate exactly one of index / name.",
			"properties": map[string]any{
				"index": map[string]any{"type": "integer", "minimum": 0, "description": "Zero-based index into the chain's stages."},
				"name":  map[string]any{"type": "string", "description": "Matches a stage's name verbatim."},
			},
			"additionalProperties": false,
		}
		return map[string]any{
			"type":        "array",
			"description": "Whole-chain overlay layer specifications. Each entry produces one layer in the chain response's overlays, in matching order. ref and target each point at a stage of this chain.",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":   map[string]any{"type": "string", "description": "Renderer-facing label. Empty triggers a deterministic default keyed by kind, ref and target."},
					"kind":   kindField,
					"scope":  map[string]any{"type": "string", "description": "Where the overlay lands relative to the target stage's result. Whole-chain kinds use scope=total."},
					"ref":    stageRef,
					"target": stageRef,
					"params": map[string]any{"description": "Kind-specific configuration."},
				},
				"required":             []string{"kind", "ref", "target"},
				"additionalProperties": true,
			},
		}
	default:
		return map[string]any{
			"type":        "array",
			"description": "Overlay layer specifications. Each entry produces one layer in the response's overlays, in matching order.",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":         map[string]any{"type": "string", "description": "Renderer-facing label. Empty triggers a deterministic default keyed by kind, scope and ref."},
					"kind":         kindField,
					"scope":        map[string]any{"type": "string", "description": "Where the overlay lands relative to the base result."},
					"ref":          overlayRefSchema(),
					"level":        map[string]any{"type": "integer", "minimum": 0, "description": "Same-axis prefix depth. Honoured by the share / index / delta / zscore family; non-zero rejected by implicit-margin kinds."},
					"within":       map[string]any{"type": "integer", "minimum": 0, "description": "Opposite-axis prefix depth. Honoured by the share / index / delta / zscore family; non-zero rejected by implicit-margin kinds."},
					"params":       map[string]any{"description": "Kind-specific configuration: the manifest's overlays entry for the kind lists its params."},
					"multiplicity": overlayMultiplicitySchema(facade),
				},
				"required":             []string{"kind", "scope"},
				"additionalProperties": true,
			},
		}
	}
}

// testsArraySchema returns the JSON Schema for a tests/post_tests array with
// field references constrained by classification.
func testsArraySchema(c fieldClassification, testTypes []string) map[string]any {
	return map[string]any{
		"type": "array",
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"type":          enumStringField(testTypes, ""),
				"field":         enumStringField(c.Numeric, "Primary numeric field under test."),
				"field2":        enumStringField(c.Numeric, "Secondary numeric field (paired / bivariate tests)."),
				"split_by":      enumStringField(c.AllFields, "Categorical split field for two-sample / k-group tests."),
				"rows":          enumStringField(c.AllFields, "Row-axis categorical field for TEST_CHISQ."),
				"cols":          enumStringField(c.AllFields, "Column-axis categorical field for TEST_CHISQ."),
				"subject_field": enumStringField(c.AllFields, "Within-subject grouping for TEST_ANOVA_RM."),
				"vector":        map[string]any{"type": "string", "description": "Vector-input tests (TEST_HOTELLING_T2, TEST_MANOVA, TEST_BOX_M, TEST_BARTLETT_SPHERICITY, TEST_MARDIA): the request's vectors entry whose members are the test's fields; exactly one of vector / fields."},
				"fields":        map[string]any{"type": "array", "description": "Vector-input tests: inline members (names and / or globs); exactly one of vector / fields.", "items": map[string]any{"type": "string"}},
				"vector2":       map[string]any{"type": "string", "description": "Paired vector-input tests: the second member set's vectors entry (same member count)."},
				"fields2":       map[string]any{"type": "array", "description": "Paired vector-input tests: the second member set inline.", "items": map[string]any{"type": "string"}},
				"alpha":         map[string]any{"type": "number"},
				"label":         map[string]any{"type": "string"},
				"order_by":      map[string]any{"type": "array", "items": orderKeySchema(c.NumericOrDate)},
				"params":        map[string]any{},
				"weight":        slotWeightSchema(c),
				"multiplicity": multiplicitySchema(
					"This test's own multiple-comparison correction; omit to inherit the request's. Family `request` (default) pools the request's tests, post-tests and request-family overlays; `compose` (pulse_compose slots only) pools across the batch. No alpha: a test's adjusted flag reads its own `alpha`.",
					[]types.MultiplicityFamily{types.MultiplicityFamilyRequest, types.MultiplicityFamilyCompose}, false),
			},
			"required":             []string{"type"},
			"additionalProperties": true,
		},
	}
}

// buildComposeSchemaWithExtensions describes a ComposedRequest by wrapping
// the bound Request schema in a requests array.
func buildComposeSchemaWithExtensions(c fieldClassification, inst *descx.InstanceSnapshot) (json.RawMessage, error) {
	inner, err := buildRequestSchemaWithExtensions(c, inst)
	if err != nil {
		return nil, err
	}
	var reqSchema map[string]any
	if err := json.Unmarshal(inner, &reqSchema); err != nil {
		return nil, err
	}

	outer := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"requests": map[string]any{
				"type":  "array",
				"items": reqSchema,
			},
			"overlays": overlaysSchemaForFacade(overlayFacadeCompose, inst),
			"multiplicity": multiplicitySchema(
				"Batch-level multiple-comparison correction, inherited by every slot request (below its own request-level block) and every Compose overlay layer that sets none of its own. Family `compose` pools every compose-family member across the slots and the Compose layers.",
				types.AllMultiplicityFamilies(), true),
			"return":   returnSchema("Shapes the TOP-LEVEL Compose overlays only: paths root at the compose result and only `overlays…` paths are valid (each slot is shaped by its own requests[i].return). Omit to leave the overlays whole."),
			"sweep":    sweepSchema(inst),
			"fits":     fitsSchema(reqSchema, inst),
			"banner":   bannerSchema(reqSchema),
			"params":   inheritedParamsSchema("slot request (sweep and banner slots included) and fit request", " A Compose-level OVERLAY_FORMULA and every `optimize` block read them too."),
			"optimize": optimizeSchema(inst),
			"compare":  compareSchema(),
			"post_fit": postFitSchema(inst),
			"base":     baseSchema(reqSchema),
		},
		"required":             []string{"requests"},
		"additionalProperties": true,
	}
	dropHiddenSlots(outer, &types.ComposedRequest{}, inst)
	dropHiddenMultiplicity(outer, inst)
	return json.Marshal(outer)
}

// baseSchema describes the ComposedRequest `base` (a types.Request
// partial): the bound request schema with nothing required. `label`
// stays typed, as the payload schema keeps it, and is refused at run
// time (PULSE_COMPOSE_BASE_COLLISION base_label). Dropped with the slot when capability:compose_base is
// hidden (dropHiddenSlots).
func baseSchema(reqSchema map[string]any) map[string]any {
	out := make(map[string]any, len(reqSchema))
	for k, v := range reqSchema {
		if k != "required" {
			out[k] = v
		}
	}
	out["description"] = "Shared slot parts merged into every `requests` entry (never the sweep body, banner slots or fit requests): a key the slot leaves unset takes the base's, `params` merge key-wise (the slot's key wins), and every list carries the base items first, then the slot's own. A base item sharing a label or name with one of the slot's own in the same list is PULSE_COMPOSE_BASE_COLLISION. Set no `label`."
	return out
}

// fitsSchema describes the ComposedRequest `fits` list (types.FitSpec):
// named regression or vector fits run once before any slot. Dropped with the slot
// when capability:compose_fits is hidden (dropHiddenSlots).
func fitsSchema(reqSchema map[string]any, inst *descx.InstanceSnapshot) map[string]any {
	out := map[string]any{
		"type":        "array",
		"description": "Named fits, each run ONCE before any slot (sweep slots included): a request with one regression (a regression fit), or with no regression and one matrix or fitted vector attribute (a vector fit, read by params.fit). Slots read the fit by name. Each fit's result is returned under the response `fits`, keyed by name (a vector fit as {vector: …}).",
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":    map[string]any{"type": "string", "description": "The fit's bound name, unique in the request."},
				"request": reqSchema,
			},
			"required": []string{"name", "request"},
		},
	}
	addModelSave(out, inst, "Write the bound fit once it has run, at this path relative to the data root: a regression fit as a model file (ending .pulse-model.json), a vector fit as a population file (ending .pulse-population.json, loaded later with `populations`), a SEM fit as a SEM fit file (ending .pulse-sem.json, loaded later with `models`); overwriting warns PULSE_MODEL_OVERWRITTEN.")
	addFitFromSweep(out, inst)
	return out
}

// addFitFromSweep adds a `fits` entry's `from_sweep` binding when
// capability:compose_sweep_bind is enabled; the entry then needs a
// request OR from_sweep (exactly one — the runtime refuses both), so
// only `name` stays required.
func addFitFromSweep(fits map[string]any, inst *descx.InstanceSnapshot) {
	if !inst.Enabled(descx.FeatureComposeSweepBind) {
		return
	}
	items := fits["items"].(map[string]any)
	items["properties"].(map[string]any)["from_sweep"] = map[string]any{
		"type":        "object",
		"description": "Bind the fit from the batch's ranked sweep instead of a request (set exactly one): the rank-1 sweep slot's regression named `regression`, refitted on that slot's rows. Needs sweep.rank; the regression's type, target and predictors must not depend on an axis, and no sweep slot may read this fit.",
		"properties": map[string]any{
			"regression": map[string]any{"type": "string", "description": "The `name` of the sweep body's regression to bind."},
		},
		"required":             []string{"regression"},
		"additionalProperties": false,
	}
	items["required"] = []string{"name"}
}

// compareSchema describes the ComposedRequest `compare` list
// (types.FitComparisonSpec): nested-model comparisons of two `fits`,
// run after the fits with no record data. Dropped when
// capability:compose_compare is hidden (dropHiddenSlots); an entry's
// `multiplicity` drops when capability:multiplicity is
// (dropHiddenMultiplicity).
func compareSchema() map[string]any {
	tests := make([]string, 0, 3)
	for _, t := range types.AllComparisonTests() {
		tests = append(tests, string(t))
	}
	return map[string]any{
		"type":        "array",
		"description": "Nested-model comparisons, each run once after the fits (no record data): is the full fit better than the restricted one? The restricted fit's predictors (and intercept) must all be the full fit's, the two fit requests equal but for the regression's predictors, intercept and reporting knobs (same rows), both REG_OLS, both REG_GLM on one family and link, both REG_MULTINOMIAL (equal reference; df = (K-1) per added predictor, lrt = anova.multinom) or both one model declaring comparisons (REG_ORDINAL: equal params.levels; lrt = anova.polr, wald chi-square, no f); two SEM fits (one MAT_SEM matrix each, the requests equal but for params.model, group_equal, group_partial and the reporting and solver params) compare by lrt only, the chi-square difference (Satorra-Bentler 2001 scaled under wlsmv). Results are returned under the response `comparisons`, in order: the statistic, df, p_value, the tested terms and each fit's residual df and deviance.",
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":       map[string]any{"type": "string", "description": "The comparison's name, unique among the comparisons."},
				"restricted": map[string]any{"type": "string", "description": "The `fits` entry name of the smaller model (the null: the full model's extra coefficients are zero)."},
				"full":       map[string]any{"type": "string", "description": "The `fits` entry name of the larger model."},
				"test":       enumStringField(tests, "f: the F test on the deviance change over the full fit's estimated dispersion (REG_OLS, gamma); lrt: the likelihood-ratio (deviance) test; wald: the Wald test of the extra coefficients on the full fit's own covariance (classical, robust, or under resample the replicate covariance on chi-square). Omit for R's anova default: f on REG_OLS and gamma, lrt otherwise (f refused on REG_MULTINOMIAL and on a declared model such as REG_ORDINAL). f and lrt are refused under a probability weight (use wald)."),
				"multiplicity": multiplicitySchema(
					"This comparison's multiple-comparison correction; omit to inherit the batch's. The only family is `compose` (the default): the comparisons pool with every compose-family member of the batch.",
					[]types.MultiplicityFamily{types.MultiplicityFamilyCompose}, true),
			},
			"required": []string{"name", "restricted", "full"},
		},
	}
}

// postFitSchema describes the ComposedRequest `post_fit` list
// (types.PostFitSpec): runs of embedder-registered post-fit operators
// after the optimize blocks, with no record data. The `type` enum is the
// instance's registered (visible) post-fit operators — empty without
// any, as the payload schema's PostFitType. Dropped with the slot when
// capability:compose_post_fit is hidden (dropHiddenSlots).
func postFitSchema(inst *descx.InstanceSnapshot) map[string]any {
	names := extensionNames(inst.Extensions(), "post_fit")
	if names == nil {
		names = []string{}
	}
	sort.Strings(names)
	return map[string]any{
		"type":        "array",
		"description": "Runs of embedder-registered post-fit operators (POSTFIT_<NAMESPACE>_<NAME>), each once after the optimize blocks and before the comparisons (no record data): the operator reads the regression `fits` it names, the slot results, the optimize solutions and its params. Results are returned under the response `post_fit`, in order: named scalars and named tables.",
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"label":  map[string]any{"type": "string", "description": "The entry's label, unique among the entries."},
				"type":   map[string]any{"type": "string", "enum": names, "description": "A registered post-fit operator (the manifest's extensions.post_fits lists each one's params and outputs)."},
				"fits":   map[string]any{"type": "array", "description": "The regression `fits` entry names the operator reads, each once.", "items": map[string]any{"type": "string"}},
				"params": map[string]any{"type": "object", "description": "The operator's params, checked against its declared params."},
			},
			"required": []string{"label", "type"},
		},
	}
}

// optimizeSchema describes the ComposedRequest `optimize` list
// (types.OptimizeSpec): constrained optimisations solved after the fits
// with no record data. Dropped with the slot when
// capability:compose_optimize is hidden (dropHiddenSlots); a block's
// `models` key drops when capability:models is.
func optimizeSchema(inst *descx.InstanceSnapshot) map[string]any {
	out := optimizeSchemaBase()
	// A block's own `models` ride capability:models, its `for_each`
	// capability:for_each.
	items := out["items"].(map[string]any)
	dropHiddenSlots(items, &types.OptimizeSpec{}, inst)
	if props, _ := items["properties"].(map[string]any); props["for_each"] != nil {
		allowVarMarkers(props)
	}
	return out
}

// allowVarMarkers lets every scalar of an optimize block — its own
// (name, objective, starts, …) and its variables' and constraints' — be
// a `{"$var": "axis"}` marker, the form a fanned-out block's typed
// field takes (types.OptimizeSpec keeps such a block as written; a
// marker without a for_each is refused at decode). Bound only with
// the block's `for_each`.
func allowVarMarkers(props map[string]any) {
	for _, k := range slices.Sorted(maps.Keys(props)) {
		p, _ := props[k].(map[string]any)
		switch {
		case k == "for_each" || p == nil:
		case p["type"] == "array":
			if it, _ := p["items"].(map[string]any); it != nil {
				if ip, _ := it["properties"].(map[string]any); ip != nil {
					allowVarMarkers(ip)
				}
			}
		default:
			props[k] = map[string]any{"anyOf": []any{p, descx.VarMarkerSchema()}}
		}
	}
}

// optimizeSchemaBase is optimizeSchema before the hidden-slot drop.
func optimizeSchemaBase() map[string]any {
	bound := func(d string) map[string]any {
		return map[string]any{
			"description": d,
			"oneOf": []any{
				map[string]any{"type": "number"},
				map[string]any{"type": "string", "minLength": 1, "description": "A scalar expression over literals, params.<name>, coef() / sweep_axis() / response(), result(slot, aggregation) over an ungrouped Compose slot and the built-ins, e.g. \"params.current_tv * params.lower_share\"."},
			},
		}
	}
	return map[string]any{
		"type":        "array",
		"description": "Constrained optimisations, each solved once after the fits (no record data): maximise or minimise an expression over decision variables under eq (expr = 0) / ineq (expr >= 0) constraints and bounds. Expressions read the variables, params.<name>, coef(fit, term) over the batch `fits` and the block's own `models`, and the built-ins (hill(), exp(), …). Results are returned under the response `optimizations`, in order: x*, f*, each variable's marginal df/dx and active bound, each constraint's multiplier (grad f = sum multiplier * grad expr, in the objective's own direction).",
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name": map[string]any{"type": "string", "description": "The block's name, unique among the blocks."},
				"variables": map[string]any{
					"type":        "array",
					"minItems":    1,
					"description": "The decision variables.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"name":  map[string]any{"type": "string", "description": "Identifier the expressions read; unique, not `params` or a function name."},
							"lower": bound("Lower bound: a number or a scalar expression."),
							"upper": bound("Upper bound (>= lower): a number or a scalar expression."),
							"start": bound("First starting value, within the bounds; omit for the midpoint."),
						},
						"required": []string{"name", "lower", "upper"},
					},
				},
				"objective": map[string]any{"type": "string", "description": "The expression to optimise; must yield a number."},
				"direction": enumStringField([]string{string(types.OptimizeMaximize), string(types.OptimizeMinimize)}, "maximize or minimize (required)."),
				"constraints": map[string]any{
					"type":        "array",
					"description": "General constraints; no more eq than variables.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"expr": map[string]any{"type": "string", "description": "A numeric expression over the same names as the objective."},
							"type": enumStringField([]string{string(types.OptimizeConstraintEq), string(types.OptimizeConstraintIneq)}, "eq: expr = 0; ineq: expr >= 0."),
						},
						"required": []string{"expr", "type"},
					},
				},
				"starts":         map[string]any{"type": "integer", "minimum": 1, "maximum": types.OptimizeMaxStarts, "description": "Starting points solved: the start point, then seeded Latin-hypercube points (default 8)."},
				"rng_seed":       map[string]any{"type": "integer", "description": "Seed of the Latin-hypercube starts; omit (0) to derive one from the block."},
				"tolerance":      map[string]any{"type": "number", "minimum": 0, "description": "Solver accuracy goal; omit for 1e-6."},
				"max_iterations": map[string]any{"type": "integer", "minimum": 0, "description": "Major iterations per start; omit for 100."},
				"gradient":       enumStringField([]string{string(types.OptimizeGradientAnalytic), string(types.OptimizeGradientFD)}, "How the solver differentiates: analytic (default; exact forward-mode gradients, finite differences for the whole block when an expression calls a function without a derivative rule) or fd (finite differences throughout)."),
				"models":         modelsSchema("Saved model files loaded by name for this block's coef() calls, above the batch `fits` (no refit). A name a fit already binds is PULSE_MODEL_NAME_COLLISION."),
				"posterior": map[string]any{
					"type":        "object",
					"description": "Optimise over a REG_MMM_BAYES fit's posterior draws instead of its means: the objective is evaluated per draw and aggregated, each constraint held on its mean over the draws; bounds and starts still read the means. The objective and constraints must read exactly one fit (a literal coef() / response() fit name): a REG_MMM_BAYES Compose fit with params.return_draws true, or a block `models` file that kept its draws. Each result variable adds `interval`, the credible_level range of its per-draw optimum.",
					"properties": map[string]any{
						"objective": enumStringField([]string{string(types.OptimizePosteriorMean), string(types.OptimizePosteriorQuantile)}, "mean (default) or quantile (the q-quantile over the draws, type 7)."),
						"q":         map[string]any{"type": "number", "exclusiveMinimum": 0, "exclusiveMaximum": 1, "description": "The quantile objective's probability; quantile only."},
						"draws":     map[string]any{"type": "integer", "minimum": 0, "description": "Evaluate a seeded subsample of this many draws (the block's rng_seed); omit (0) for every draw."},
					},
					"additionalProperties": false,
				},
				"for_each": forEachSchema(),
			},
			"required": []string{"name", "variables", "objective", "direction"},
		},
	}
}

// forEachSlots are the request item lists whose items take a `for_each`,
// in expansion order.
var forEachSlots = []string{"features", "attributes", "windows", "aggregations", "matrices"}

// forEachSchema describes an item `for_each` (types.ForEach): the item
// fanned out over parameter axes before validation. Bound only when
// capability:for_each is enabled.
func forEachSchema() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "Fan this item out over parameter axes before validation: one item per axis combination, in place, rendered from this item's own body — `{{axis}}` inside any string (label, field), {\"$var\": \"axis\"} as a whole value inside params (type-preserving). Every axis must be referenced. A window, feature or attribute item's expansion counts toward the max_derived_columns limit; the aggregations, matrices and optimize blocks it adds count toward the max_expanded_items limit (each rendered matrix needs its own name; an optimize block's name must carry an {{axis}}, and an objective, constraint or bound varies only as a whole {\"$var\": \"axis\"} value). Not on a crosstab cell, nor inside a pulse_compose sweep body.",
		"properties": map[string]any{
			"axes": map[string]any{
				"type":        "array",
				"minItems":    1,
				"description": "The fanned-out parameters.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"name": map[string]any{"type": "string", "description": "Placeholder name: an identifier, unique within this for_each."},
						"values": map[string]any{
							"type":        "array",
							"minItems":    1,
							"description": "The scalar values the axis takes, in expansion order.",
							"items":       map[string]any{"type": []any{"number", "string", "boolean"}},
						},
					},
					"required": []string{"name", "values"},
				},
			},
			"mode": enumStringField([]string{string(types.SweepModeGrid), string(types.SweepModeZip)}, "grid (default): the Cartesian product, first axis slowest; zip: the axes in lockstep (equal lengths) — e.g. a label axis beside a parameter axis."),
		},
		"required": []string{"axes"},
	}
}

// bannerSchema describes the ComposedRequest `banner` block
// (types.BannerSpec): sections × column groups (+ a Total block)
// expanded into crosstab slots and stitched into the response `banner`.
// Dropped with the slot when capability:compose_banner is hidden
// (dropHiddenSlots).
func bannerSchema(reqSchema map[string]any) map[string]any {
	// The section, group and overlay keys reuse the bound request's own
	// sub-schemas, so they are typed exactly like a hand-written slot's.
	prop := func(path ...string) any {
		var cur any = reqSchema
		for _, k := range path {
			m, _ := cur.(map[string]any)
			props, _ := m["properties"].(map[string]any)
			if props == nil || props[k] == nil {
				return map[string]any{}
			}
			cur = props[k]
		}
		return cur
	}
	return map[string]any{
		"type":        "object",
		"description": "Banner table: one crosstab slot per section × column group (plus a Total block), appended after `requests` and stitched into the response `banner` — column blocks side by side, per-block letters. Letters compare columns within one group only; the Total block is compared to nothing.",
		"properties": map[string]any{
			"request": reqSchema,
			"sections": map[string]any{
				"type":        "array",
				"minItems":    1,
				"description": "Stub sections; each overrides the base request's crosstab rows / cell(s), appends its own filterers (a different base, e.g. aided-aware) and may replace the banner overlays with its own. Base `labels` ride only the slots whose rows or columns group by the bound field.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"label":     map[string]any{"type": "string", "description": "Section label, unique."},
						"filterers": prop("filterers"),
						"rows":      prop("crosstab", "rows"),
						"cell":      prop("crosstab", "cell"),
						"cells":     prop("crosstab", "cells"),
						// Non-empty, they REPLACE the banner-level
						// overlays on the section's group slots.
						"overlays": prop("overlays"),
					},
					"required": []string{"label"},
				},
			},
			"groups": map[string]any{
				"type":        "array",
				"description": "Column groups (Gender, Age, …); each one crosstab slot per section.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"label":   map[string]any{"type": "string", "description": "Group label, unique."},
						"columns": prop("crosstab", "columns"),
					},
					"required": []string{"label", "columns"},
				},
			},
			"total":    map[string]any{"type": "boolean", "description": "Add the Total block (a crosstab with no column grouper), stitched first."},
			"overlays": prop("overlays"),
		},
		"required": []string{"request", "sections"},
	}
}

// sweepSchema describes the ComposedRequest `sweep` block (types.SweepSpec):
// one request body with axis placeholders expanded over its axes into
// compose slots. Dropped with the slot when capability:compose_sweep is
// hidden (dropHiddenSlots). An instance hiding
// capability:compose_sweep_sampling offers the enumeration modes only:
// no random / lhs, `samples`, `rng_seed` or axis `range`. One hiding
// capability:compose_sweep_adaptive (while offering sampling) offers
// every mode but the adaptive ones, without `budget`.
func sweepSchema(inst *descx.InstanceSnapshot) map[string]any {
	out := samplingSweepSchema()
	switch {
	case !inst.Enabled(descx.FeatureComposeSweepSampling):
		out = enumerationSweepSchema()
	case !inst.Enabled(descx.FeatureComposeSweepAdaptive):
		out = nonAdaptiveSweepSchema()
	}
	// An axis `target` writes request params: offered only where
	// capability:params is.
	if inst.Enabled(descx.FeatureParams) {
		axis := out["properties"].(map[string]any)["axes"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
		axis["target"] = map[string]any{"type": "string", "pattern": `^params\.[A-Za-z_][A-Za-z0-9_]*$`,
			"description": "params.<name>: each slot's request takes the axis value as params.<name> (overriding a declared value), read by its expressions — no placeholder needed. Never with a {\"$var\"} marker naming this axis."}
	}
	return out
}

// samplingSweepSchema is the full sweep schema: every mode, the sampling
// keys and axis `range` (no axis `target`, which sweepSchema adds).
func samplingSweepSchema() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "Parameter sweep: one request body with axis placeholders (`{{axis}}` inside a string, {\"$var\": \"axis\"} as a whole value), expanded over the axes into compose slots appended after `requests`, before any slot runs.",
		"properties": map[string]any{
			"axes": map[string]any{
				"type":        "array",
				"minItems":    1,
				"description": "The swept parameters.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"name": map[string]any{"type": "string", "description": "Placeholder name: an identifier, unique within the sweep."},
						"values": map[string]any{
							"type":        "array",
							"minItems":    1,
							"description": "grid / zip: the scalar values the axis takes, in expansion order.",
							"items":       map[string]any{"type": []any{"number", "string", "boolean"}},
						},
						"range": map[string]any{
							"type":        "object",
							"description": "random / lhs: the interval the axis is drawn from (instead of values).",
							"properties": map[string]any{
								"min":     map[string]any{"type": "number", "description": "Lower bound (> 0 under scale log)."},
								"max":     map[string]any{"type": "number", "description": "Upper bound, above min."},
								"scale":   enumStringField(stringSlice(types.AllSweepScales()), "linear (default): uniform; log: log-uniform."),
								"integer": map[string]any{"type": "boolean", "description": "Draw whole numbers only (rounded, every integer in [min, max] reachable); the range must hold one."},
							},
							"required": []string{"min", "max"},
						},
					},
					"required": []string{"name"},
				},
			},
			"mode":    enumStringField(stringSlice(types.AllSweepModes()), "grid (default): the Cartesian product, first axis slowest; zip: the axes in lockstep (equal lengths); random: `samples` seeded uniform draws from each axis range; lhs: `samples` Latin-hypercube draws (every axis stratum once); de: adaptive differential evolution over `budget` slots, needs rank; bo: adaptive Bayesian optimisation (GP surrogate, expected improvement) over `budget` slots, needs rank."),
			"samples": map[string]any{"type": "integer", "minimum": 1, "description": "random / lhs: the number of slots drawn (counts toward the max_compose_slots limit)."},
			"budget":  map[string]any{"type": "integer", "minimum": 1, "description": "Adaptive modes (required there, with rank): the number of slots evaluated, in rounds — each round's points chosen from the ranked values before (counts toward the max_compose_slots limit). An axis lists values or carries a range."},
			"de": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"description":          "Mode de's knobs (differential evolution, rand/1/bin); refused under every other mode. Round 0 is the population, each later round one generation; a budget remainder runs as a partial last generation.",
				"properties": map[string]any{
					"population": map[string]any{"type": "integer", "minimum": 4, "description": "Population size, at most the budget; default 10 × the axis count, capped at the budget."},
					"f":          map[string]any{"type": "number", "exclusiveMinimum": 0, "maximum": 2, "description": "Differential weight in (0, 2]; default 0.8."},
					"cr":         map[string]any{"type": "number", "minimum": 0, "maximum": 1, "description": "Crossover probability in [0, 1]; default 0.9."},
				},
			},
			"bo": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"description":          "Mode bo's knobs (Bayesian optimisation: a Gaussian-process surrogate, expected-improvement acquisition); refused under every other mode. Round 0 is the initial design, each later round `batch` points.",
				"properties": map[string]any{
					"init":   enumStringField(stringSlice(types.AllSweepBOInits()), "The initial design: lhs (default, Latin hypercube) or random."),
					"n_init": map[string]any{"type": "integer", "minimum": 1, "description": "Initial design size, at most the budget; default 2 × the axis count, capped at the budget."},
					"batch":  map[string]any{"type": "integer", "minimum": 1, "description": "Points per later round, at most the budget; default 1. Above 1 fills by constant liar."},
				},
			},
			"rng_seed": map[string]any{"type": "integer", "description": "random / lhs / adaptive modes: the draw seed; 0 or absent derives one from the spec. The effective seed is echoed as `sweep_seed`."},
			"label":    map[string]any{"type": "string", "description": "Per-slot label pattern with {{axis}} placeholders; default `<axis>=<value>` pairs joined by `_`."},
			"request":  map[string]any{"type": "object", "description": "The slot request body (the request shape) with axis placeholders."},
			"overlays": map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "Compose overlay specs with axis placeholders, substituted per slot and appended to `overlays`."},
			"rank": map[string]any{
				"type":        "object",
				"description": "Orders the finished sweep slots by one number and reports them in the response `ranking`.",
				"properties": map[string]any{
					"by":           map[string]any{"type": "string", "description": "Path of the ranked number in each slot's response."},
					"order":        enumStringField(stringSlice(types.AllSweepRankOrders()), "asc (default) or desc."),
					"top":          map[string]any{"type": "integer", "minimum": 1, "description": "Keep only the first top entries; omit to rank every slot."},
					"profile":      map[string]any{"type": "boolean", "description": "Add `ranking_profile`: per axis value, the best ranked value over the other axes, its slot label and n (ranked slots behind it); a range axis per bin, with its lo / hi edges."},
					"profile_bins": map[string]any{"type": "integer", "minimum": 1, "description": "With profile: the bins each range axis is cut into, equal-width (equal log-width under scale log); default 10."},
				},
				"required": []string{"by"},
			},
		},
		"required": []string{"axes", "request"},
	}
}

// nonAdaptiveSweepSchema is sweepSchema on an instance hiding the
// adaptive modes: every other mode, no `budget`.
func nonAdaptiveSweepSchema() map[string]any {
	out := samplingSweepSchema()
	props := out["properties"].(map[string]any)
	delete(props, "budget")
	delete(props, "de")
	delete(props, "bo")
	mode := props["mode"].(map[string]any)
	mode["enum"] = slices.DeleteFunc(slices.Clone(mode["enum"].([]string)), func(m string) bool { return sweep.IsAdaptive(types.SweepMode(m)) })
	return out
}

// enumerationSweepSchema is sweepSchema on an instance hiding the
// sampling modes: grid / zip over explicit axis values, the sampling
// and adaptive keys and their prose absent.
func enumerationSweepSchema() map[string]any {
	out := samplingSweepSchema()
	props := out["properties"].(map[string]any)
	delete(props, "budget")
	delete(props, "de")
	delete(props, "bo")
	delete(props, "samples")
	delete(props, "rng_seed")
	props["mode"] = enumStringField([]string{string(types.SweepModeGrid), string(types.SweepModeZip)},
		"grid (default): the Cartesian product, first axis slowest; zip: the axes in lockstep (equal lengths).")
	axis := props["axes"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	delete(axis, "range")
	axis["values"].(map[string]any)["description"] = "The scalar values the axis takes, in expansion order."
	return out
}

// buildSampleSchema describes the pulse_sample tool params.
func buildSampleSchema(c fieldClassification, inst *descx.InstanceSnapshot) (json.RawMessage, error) {
	props := map[string]any{
		"path":  map[string]any{"type": "string", "description": "Filesystem path to the .pulse file. Required unless union is set; never both."},
		"count": map[string]any{"type": "number", "description": "Maximum rows to return (default 10)"},
	}
	addUnionSlots(props)
	outer := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": true,
	}
	// SampleIn spreads types.SampleRequest's union slots at its root.
	dropHiddenSlots(outer, &types.SampleRequest{}, inst)
	_ = c
	return json.Marshal(outer)
}

// buildFacetSchema describes the pulse_facet tool with the field arg
// constrained to schema fields.
func buildFacetSchema(c fieldClassification) (json.RawMessage, error) {
	field := map[string]any{
		"type":        "string",
		"description": "Field name to facet (returns distinct values)",
	}
	if len(c.AllFields) > 0 {
		field["enum"] = c.AllFields
	}
	outer := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path":  map[string]any{"type": "string", "description": "Filesystem path to the .pulse file"},
			"field": field,
		},
		"required":             []string{"path", "field"},
		"additionalProperties": true,
	}
	return json.Marshal(outer)
}

// buildLabelsSchema returns the JSON Schema fragment for a Request /
// FacetRequest Labels slot.
//
// The field enum lists the categorical fields, then the integer-coded
// u4 / u8 / u16 / u32 ones (labelcodes.CodeMax, in schema order). A
// binding on an integer-coded field is augment-only on a response
// (PULSE_LABEL_REPLACE_NUMERIC), so with any present each binding
// carries an if/then requiring mode "augment" for them. A cohort with
// no integer-coded field gets the categorical-only fragment unchanged.
func buildLabelsSchema(c fieldClassification, inst *descx.InstanceSnapshot) map[string]any {
	var coded []string
	for _, name := range c.AllFields {
		if _, ok := labelcodes.CodeMax(c.Types[name]); ok && !slices.Contains(coded, name) {
			coded = append(coded, name)
		}
	}
	if len(c.Categorical) == 0 && len(coded) == 0 {
		return nil
	}
	tables := labelTableNames(inst)
	if len(tables) == 0 {
		return nil
	}
	field := map[string]any{
		"type":        "string",
		"description": "Categorical field whose values will be translated to labels.",
		"enum":        c.Categorical,
	}
	if len(coded) > 0 {
		field["description"] = "Categorical field whose values will be translated to labels, or an integer-coded u4 / u8 / u16 / u32 field (mode \"augment\" only; table keys are the codes' decimal spellings)."
		field["enum"] = append(slices.Clone(c.Categorical), coded...)
	}
	table := map[string]any{
		"type":        "string",
		"description": "Registered label-table name (Extensions.LabelTables or PULSE_LABEL_TABLES_DIR).",
		"enum":        tables,
	}
	binding := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"field": field,
			"table": table,
			"mode": map[string]any{
				"type":        "string",
				"description": "replace: rewrite the value with the label. augment: emit a sibling \"<field>_label\" column.",
				"enum":        []string{"replace", "augment"},
			},
		},
		"required":             []string{"field", "table"},
		"additionalProperties": false,
	}
	if len(coded) > 0 {
		binding["if"] = map[string]any{
			"properties": map[string]any{"field": map[string]any{"enum": coded}},
			"required":   []string{"field"},
		}
		binding["then"] = map[string]any{
			"properties": map[string]any{"mode": map[string]any{"const": "augment"}},
			"required":   []string{"mode"},
		}
	}
	return map[string]any{
		"type":        "array",
		"description": "Label bindings translate categorical values to display strings at output time.",
		"items":       binding,
	}
}

// labelsFeature gates the label tables: hidden, the instance lists them
// exactly as one that registered none.
var labelsFeature = descx.FeatureName(descx.FeatureKindCapability, "labels")

// labelTableNames extracts the instance's label-table names in sorted
// order — none when capability:labels is hidden.
func labelTableNames(inst *descx.InstanceSnapshot) []string {
	snap := inst.Extensions()
	if snap == nil || len(snap.LabelTables) == 0 || !inst.Enabled(labelsFeature) {
		return nil
	}
	out := make([]string, 0, len(snap.LabelTables))
	for _, t := range snap.LabelTables {
		out = append(out, t.Name)
	}
	sort.Strings(out)
	return out
}

// dropHiddenSlots deletes from object's properties every top-level slot
// of the request root sample that inst hides (descx.HiddenSlotKeys) — the
// same properties the instance payload schema drops. No-op unscoped.
func dropHiddenSlots(object map[string]any, sample any, inst *descx.InstanceSnapshot) {
	props, _ := object["properties"].(map[string]any)
	for _, k := range descx.HiddenSlotKeys(sample, inst) {
		delete(props, k)
	}
}

// weightSpecSchema is the {field, kind} weight object, its field enum
// drawn from the cohort's weight-capable columns (unsigned integers and
// floats — never decimal, categorical, date-family, bool or set).
func weightSpecSchema(c fieldClassification, description string) map[string]any {
	return map[string]any{
		"type":        "object",
		"description": description,
		"properties": map[string]any{
			"field": enumStringField(c.Weight, "Weight field: an unsigned-integer or float field."),
			"kind":  enumStringField([]string{string(types.WeightKindProbability), string(types.WeightKindFrequency)}, "probability (default) or frequency (a replication count; non-integer values are invalid)."),
		},
		"required":             []string{"field"},
		"additionalProperties": false,
	}
}

// slotWeightSchema is the per-slot weight: a field name, a {field, kind}
// object, or null. null is NOT absence — an absent key inherits the
// request / instance weight, null opts the slot out.
func slotWeightSchema(c fieldClassification) map[string]any {
	return map[string]any{
		"description": "Per-slot row weight. Omit to inherit the request weight (then the instance default); null opts this slot out (runs unweighted); a field name or a {field, kind} object sets the slot's own weight.",
		"oneOf": []any{
			enumStringField(c.Weight, "Weight field (kind probability)."),
			weightSpecSchema(c, "Weight field and kind."),
			map[string]any{"type": "null"},
		},
	}
}

// enumStringField returns a property schema for a string with an enum drawn
// from values. When values is empty the enum is omitted.
func enumStringField(values []string, description string) map[string]any {
	out := map[string]any{
		"type": "string",
	}
	if description != "" {
		out["description"] = description
	}
	if len(values) > 0 {
		out["enum"] = values
	}
	return out
}
