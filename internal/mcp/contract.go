// Package mcp is the SDK-free core of the Pulse MCP surface. It defines the
// public typed contract for every registered tool — an exported In/Out struct
// pair per tool — and reflects an input + output JSON Schema for each at
// package-init time, carrying both as json.RawMessage.
//
// The package imports NO MCP SDK. It depends only on the Pulse domain
// packages (types, descriptor, errors, imports, examples, skills, the root
// facade) plus the schema reflector github.com/google/jsonschema-go. A thin
// adapter (mcp/gosdk, a later story) mounts these descriptors onto a
// caller-supplied go-sdk server via the low-level Server.AddTool path, which
// accepts any value that JSON-marshals to a valid 2020-12 schema — exactly the
// json.RawMessage this package emits. Keeping the schema carrier type-erased is
// what lets external programs import the contract without pulling an MCP SDK.
//
// Recursive-type note: jsonschema-go's reflector returns an error on a Go-level
// type cycle (and the go-sdk generic AddTool would turn that into a panic). The
// payload request/response types referenced below (types.Request, types.Response,
// types.ComposedResponse, the Crosstab matrix, overlay layers) are non-cyclic at
// the Go level, so direct reflection succeeds. Were a future field to introduce
// a cycle, type it as any / json.RawMessage in the In/Out struct so reflection
// stays error-free. The init-time reflection records any error per tool (see
// schema.go) so the unit test fails loudly rather than the package panicking.
package mcp

import (
	"encoding/json"

	"github.com/frankbardon/pulse"
	"github.com/frankbardon/pulse/descriptor"
	perr "github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/examples"
	"github.com/frankbardon/pulse/internal/imports"
	"github.com/frankbardon/pulse/internal/skills"
	pio "github.com/frankbardon/pulse/io"
	"github.com/frankbardon/pulse/types"
)

// --- Thin-tool inputs ---------------------------------------------------------

// InspectIn is the input contract for pulse_inspect.
type InspectIn struct {
	Path string `json:"path" jsonschema:"Filesystem path to the .pulse file"`
	// Joins names the cohorts the session's requests will join. It
	// changes no inspect output: on a server binding tools on inspect,
	// the request-carrying tools widen their field enums with each
	// target's joined names (mcp.BindForInstanceWithJoins).
	Joins []InspectJoin `json:"joins,omitempty" jsonschema:"Join targets for the schema-bound tools: each {right, as} widens the bound field enums with the right cohort's joined names (as + field) and binds joins[].on[].right_field. Inspect output is unchanged; a target that does not open widens nothing."`
}

// InspectJoin is one pulse_inspect join target — the right cohort path
// and the prefix the request's JoinSpec will carry.
type InspectJoin struct {
	Right string `json:"right" jsonschema:"Right-side cohort path, as in a request's joins[].right"`
	As    string `json:"as,omitempty" jsonschema:"The as prefix the request's join will carry (empty: none)"`
}

// SampleIn is the input contract for pulse_sample.
type SampleIn struct {
	Path  string `json:"path,omitempty" jsonschema:"Filesystem path to the .pulse file. Required unless union is set; never both."`
	Count int    `json:"count,omitempty" jsonschema:"Maximum rows to return (default 10)"`
	// Union samples several labelled cohorts read as one record stream
	// in place of path (types.SampleRequest.Union).
	Union []types.UnionMember `json:"union,omitempty" jsonschema:"Several labelled cohorts ({cohort, label}) sampled as one record stream in place of path, rows in member order, each carrying its member label in the virtual union_source_field field."`
	// UnionSourceField names the union's virtual source field.
	UnionSourceField string `json:"union_source_field,omitempty" jsonschema:"Name of the virtual source field a union adds (default _source); only with union, and never a member's own field name."`
}

// FacetIn is the input contract for pulse_facet.
type FacetIn struct {
	Path  string `json:"path" jsonschema:"Filesystem path to the .pulse file"`
	Field string `json:"field" jsonschema:"Field name to facet"`
}

// SkillsListIn is the input contract for pulse_skills_list. With no
// intent it lists every skill, sorted by name.
type SkillsListIn struct {
	Intent string `json:"intent,omitempty" jsonschema:"Intent-taxonomy ID (e.g. compare_groups, relationship). Lists only that intent's skills, ranked: the intents skill, design skills covering its operators, then their atomic skills basic to advanced. Unknown: PULSE_RECOMMEND_INTENT_UNKNOWN"`
}

// SkillsGetIn is the input contract for pulse_skills_get.
type SkillsGetIn struct {
	Name string `json:"name" jsonschema:"Skill name (e.g. 'aggregation-design')"`
}

// ManifestIn is the input contract for pulse_manifest. With no intent
// it returns the full slim manifest.
type ManifestIn struct {
	Intent string `json:"intent,omitempty" jsonschema:"Intent-taxonomy ID (e.g. compare_groups, relationship). Returns the manifest scoped to that intent: only its operators and skills, the fixed sections dropped and listed in elided, the intent record in scope. Unknown: PULSE_RECOMMEND_INTENT_UNKNOWN"`
}

// ExamplesSearchIn is the input contract for pulse_examples_search. All four
// filters are optional and ANDed.
type ExamplesSearchIn struct {
	Query    string   `json:"query,omitempty" jsonschema:"Plain words or a name. One word is a case-insensitive substring of name, description or operators; several words must each match a whole word of name, description, operators, intents or tags. Known operator aliases (anova, chisq.test, pearson) and phrases from an intent's sounds (move together) also match; failing those, near-miss spellings (regon finds region)"`
	Tags     []string `json:"tags,omitempty" jsonschema:"Canonical taxonomy tags; results must carry every tag (AND)"`
	Category string   `json:"category,omitempty" jsonschema:"Exact example category; the manifest's example_categories lists this server's. Shipped categories: aggregations, attributes, compose, crosstab, facet, features, filterers, groupers, materialize, matrices, overlays, regression, tests, windows."`
	Intent   string   `json:"intent,omitempty" jsonschema:"Intent-taxonomy ID (e.g. compare_groups, relationship); results must declare it. Unknown: PULSE_RECOMMEND_INTENT_UNKNOWN"`
}

// ExamplesGetIn is the input contract for pulse_examples_get.
type ExamplesGetIn struct {
	Name string `json:"name" jsonschema:"Example name from the _meta.name field (e.g. 't_test_one_sample')"`
}

// ErrorsLookupIn is the input contract for pulse_errors_lookup. At least one
// axis must be set; supplied axes are intersected.
type ErrorsLookupIn struct {
	Code   string `json:"code,omitempty" jsonschema:"Exact error code identifier (e.g. 'PULSE_LOOKUP_MISS')"`
	Domain string `json:"domain,omitempty" jsonschema:"Domain prefix (PULSE, ENCODING, PROCESSING, SERVICE, DATA, CLI); case-insensitive"`
	Query  string `json:"query,omitempty" jsonschema:"Case-insensitive substring across descriptions and fixup hints"`
}

// ImportIn is the input contract for pulse_import.
type ImportIn struct {
	Source    string `json:"source" jsonschema:"Filesystem path to the source file (relative to PULSE_DATA_DIR)"`
	Format    string `json:"format,omitempty" jsonschema:"Format override: csv, tsv, ndjson, jsonarray, parquet, arrow, excel, spss, pulse"`
	Handle    string `json:"handle,omitempty" jsonschema:"Managed handle name; defaults to source basename without extension"`
	TTL       string `json:"ttl,omitempty" jsonschema:"TTL: Go duration ('24h', '30m') or day form ('7d', '30d'); 'pin' disables expiry. Default 7d."`
	Sheet     string `json:"sheet,omitempty" jsonschema:"Excel sheet name; ignored for non-Excel sources"`
	Charset   string `json:"charset,omitempty" jsonschema:"SPSS ONLY: character encoding override for a .sav / .zsav source (e.g. 'windows-1252', 'cp1252', 'latin1'; spelling is forgiving). Ignored for every other format. Empty leaves the file's own declaration in force. Reach for it when an import fails PULSE_SPSS_CHARSET_INVALID or PULSE_SPSS_CHARSET_UNSUPPORTED — typically a file that kept a stale record 7/20 name after being transcoded, or a pre-Unicode file that declares no encoding at all and so fails the strict UTF-8 default on its first 8-bit byte. Decoding only; the file's own declaration is still retained."`
	Overwrite bool   `json:"overwrite,omitempty" jsonschema:"Replace an existing handle of the same name. Default false."`
	// SourceTZ / ColumnSourceTZ / SourceTZField / DSTPolicy are io.ImportJob's
	// source-zone options, persisted onto the managed sidecar.
	SourceTZ       string            `json:"source_tz,omitempty" jsonschema:"Zone the source's naive datetime values (no Z, no offset) were recorded in: an IANA name such as 'America/New_York', 'UTC', or a fixed '+HH:MM' / '-HH:MM' offset. Applies to every datetime column (date columns are skipped); the stored value is always the UTC instant. A value with its own Z or offset ignores it. Empty (default) reads naive values as UTC. Unknown zone: PULSE_TIMEZONE_UNKNOWN."`
	ColumnSourceTZ map[string]string `json:"column_source_tz,omitempty" jsonschema:"Per-column source zone, {column: zone}, same spellings as source_tz; wins over source_tz for that column. A key naming no column, or a column that is not datetime, is SERVICE_VALIDATION."`
	SourceTZField  string            `json:"source_tz_field,omitempty" jsonschema:"Column whose cell holds each ROW's source zone (same spellings as source_tz). Every naive datetime column not named in column_source_tz reads in its own row's zone; a value with its own Z or offset ignores it. source_tz becomes the fallback for an empty zone cell (without it that row is a row error); an unknown zone name is a row error coded PULSE_TIMEZONE_UNKNOWN naming the row. The zone column itself imports as an ordinary column. A column the source does not carry, or a datetime column, is SERVICE_VALIDATION. Kept on the sidecar."`
	DSTPolicy      string            `json:"dst_policy,omitempty" jsonschema:"How a naive value a DST transition makes ambiguous (repeated hour) or nonexistent (skipped hour) resolves under a source zone: 'error' (default; the import fails with PULSE_IMPORT_DST_AMBIGUOUS / PULSE_IMPORT_DST_NONEXISTENT naming the row), 'earlier' (pre-transition offset) or 'later' (post-transition offset). A resolved value is counted in a PULSE_IMPORT_DST_RESOLVED entry on zone_warnings."`
	// ZoneField is io.ImportJob.ZoneField: the managed cohort's declared
	// default per-row zone field (the ZONE schema section).
	ZoneField string `json:"zone_field,omitempty" jsonschema:"Declare the imported cohort's DEFAULT per-row zone field: a column of IANA zone names ('UTC' or Area/Location; never a fixed offset) that imports as categorical. Every zone-capable request slot then reads each row in its own zone unless the request names a zone (predict echoes source cohort). Declared explicitly, never implied by source_tz_field (they may name the same column). A column the cohort lacks, or one that is not categorical, is SERVICE_VALIDATION (details.option zone_field); an entry that is not a zone is PULSE_TIMEZONE_UNKNOWN (details.zone_field, dictionary_index). Refused on a .pulse source. Kept on the sidecar."`
	// Groups and SuggestGroups carry the parent-group surface. See the
	// slot-policy note below for why there is no ratio-floor or strict
	// slot beside them.
	Groups        []pio.GroupDecl `json:"groups,omitempty" jsonschema:"Parent-group declarations, one object per group: {key: [fields...], members: [fields...]}. Each distinct member tuple is stored ONCE and every row carries a 4-byte index instead — use it when the source is a denormalized join, where a parent's attributes (members) repeat on every child row and are determined by the parent's ID (key). The import FAILS with PULSE_GROUP_MEMBER_NOT_CONSTANT if a member varies within its key; omit key for a plain tuple group with no such check. Take declarations from suggest_groups candidates (their key/members are this exact shape) rather than guessing. Weak groups are reported, not refused: group_warnings carries PULSE_GROUP_TOO_NARROW (dropped) or PULSE_DEDUP_LOW_RATIO (written, under 2 rows per distinct tuple or no smaller). Unknown keys inside an entry are rejected with PULSE_GROUP_DECLARATION_INVALID. Writes format 0x02, which older pulse binaries cannot read. Not allowed on a .pulse passthrough."`
	SuggestGroups bool            `json:"suggest_groups,omitempty" jsonschema:"Also detect candidate parent groups and return them as group_candidates, each measured over every row (ratio, resident dictionary bytes, projected file size, verdict) with key/members ready to pass back as a groups entry. Suggests only: the import still writes exactly what groups declares. Costs one extra full pass over the source. The loop is: import with suggest_groups, read group_candidates (the suggested list is the non-overlapping viable set), then re-import with groups and overwrite=true."`
	// Vectors / VectorKinds are io.ImportJob.Vectors in the CLI's own
	// --vector / --vector-kind syntax, parsed by the same
	// io.ParseVectorDecl / io.ApplyVectorKinds.
	Vectors     []string `json:"vectors,omitempty" jsonschema:"Fold sibling columns into one native vector field (vec_f64 by default), one string per vector in the CLI --vector syntax: 'NAME:COL1,COL2,...' (element order as listed), 'NAME:/REGEX/' (matching columns in source order; the first capture group labels each element, else the full column name) or 'NAME:f32:...' for vec_f32; a bare 'NAME' / 'NAME:f32' reads the native list column NAME (Arrow FixedSizeList / LIST, Parquet LIST, an NDJSON / JSON array; no labels) as a vec_f64 / vec_f32 field whose dim is the list length — every list the same length, numbers and nulls only (a null element is NaN), csv / tsv / excel refused. Folds 2..1024 columns; the members vanish and the vector takes the first member's position. Per row: all element cells empty = null vector, some empty = NaN elements, a non-numeric cell fails the row (PULSE_IMPORT_ROW_ERROR). Refused before any row with PULSE_IMPORT_VECTOR_INVALID (details.reason): dim out of range, a regex matching nothing, a column claimed twice (two vectors, or a vector and a groups entry), an unknown column; a list column holding a variable-length, non-numeric or out-of-range list. Requests then name the vector field directly in vector slots. Writes format 0x02. Not allowed on a .pulse passthrough."`
	VectorKinds []string `json:"vector_kinds,omitempty" jsonschema:"Kind of a declared vector, one string per vector: 'NAME:KIND' or 'NAME:KIND:MIN:MAX' with KIND one of measure, scale, composition, binary and MIN:MAX the declared value range (e.g. 'brand_rating:scale:1:7'). Never inferred. A name no vectors entry declares is PULSE_IMPORT_VECTOR_INVALID."`
	// Schema / IgnoreExtra / Float are io.ImportJob's explicit-schema and
	// float-width options, the CLI's --schema / --ignore-extra / --float.
	// None is persisted on the sidecar (see imports.Spec.Schema).
	Schema      []ImportSchemaField `json:"schema,omitempty" jsonschema:"Explicit schema: an array of field objects {name, type, nullable, description} (precision / scale for decimal128) — the same document pulse import --schema reads. Omit it to infer the schema. Fields are matched to source columns BY NAME (exact spelling), never position; the array order is the cohort's field order. Refused before any row is read: a field with no column PULSE_IMPORT_SCHEMA_FIELD_MISSING, a column no field names PULSE_IMPORT_SCHEMA_COLUMN_UNMAPPED (unless ignore_extra), a repeated name PULSE_IMPORT_SCHEMA_DUPLICATE, an NDJSON / JSON-array key first seen after the first object PULSE_IMPORT_SCHEMA_KEY_LATE, an unknown type name PULSE_IMPORT_SCHEMA_TYPE_UNKNOWN, an unknown entry key, an empty array or a schema on a .pulse source PULSE_IMPORT_SCHEMA_INVALID. A null in a non-nullable field is PULSE_IMPORT_ROW_ERROR."`
	IgnoreExtra bool                `json:"ignore_extra,omitempty" jsonschema:"With schema: drop source columns (and late NDJSON / JSON-array keys) the schema does not name instead of refusing with PULSE_IMPORT_SCHEMA_COLUMN_UNMAPPED / PULSE_IMPORT_SCHEMA_KEY_LATE. A schema field with no column is still refused. Inert without schema. Default false."`
	Float       string              `json:"float,omitempty" jsonschema:"Width an inferred all-float column takes: 'f64' (default; exact decimals) or 'f32' (half the bytes, rounds to ~7 significant digits). Any other value is PULSE_IMPORT_FLOAT_WIDTH_INVALID. Steers inference only: inert for fields an explicit schema types."`
}

// ImportSchemaField is one entry of pulse_import's `schema` argument —
// the CLI --schema document's field shape (io.SchemaFileField), with
// nullable and description optional as they are in a schema file
// (absent = false / empty). HandleImport converts the entries and hands
// them to the CLI's own decoder, io.SchemaFromFields, so type names and
// layout resolve identically on both surfaces.
type ImportSchemaField struct {
	Name        string `json:"name" jsonschema:"Field name; must equal a source column header exactly (case and whitespace included). Matched BY NAME, never position."`
	Type        string `json:"type" jsonschema:"Field type name as pulse import schema-template emits it: u4, u8, u16, u32, u64, f32, f64, date, datetime, packed_bool, categorical_u8/u16/u32, decimal128, set_u8/u16/u32/u64/u128/u256, vec_f32/vec_f64 (with dim). An unknown name is PULSE_IMPORT_SCHEMA_TYPE_UNKNOWN, never coerced."`
	Nullable    bool   `json:"nullable,omitempty" jsonschema:"Whether the field may hold null. Default false: a null in it is PULSE_IMPORT_ROW_ERROR, never a silent widening."`
	Description string `json:"description,omitempty" jsonschema:"Field description stored in the cohort header (max 1000 bytes)."`
	Precision   uint8  `json:"precision,omitempty" jsonschema:"decimal128 only: total significant digits."`
	Scale       uint8  `json:"scale,omitempty" jsonschema:"decimal128 only: digits after the decimal point."`
	// Dim / Labels / Kind / ScaleMin / ScaleMax are the vector keys of
	// io.SchemaFileField (vec_f32 / vec_f64 only).
	Dim      int      `json:"dim,omitempty" jsonschema:"vec_f32 / vec_f64 only, and REQUIRED for them: element count, 2..1024. A vec_f32 / vec_f64 field also needs a vectors entry of the same name (its columns, or a native list column)."`
	Labels   []string `json:"labels,omitempty" jsonschema:"vec_f32 / vec_f64 only: one name per element (exactly dim). Absent takes the labels the vec_f32 / vec_f64 vectors entry derives (none for a list column)."`
	Kind     string   `json:"kind,omitempty" jsonschema:"vec_f32 / vec_f64 only: measure, scale, composition or binary."`
	ScaleMin *float64 `json:"scale_min,omitempty" jsonschema:"vec_f32 / vec_f64 only: declared value-range lower bound; needs scale_max."`
	ScaleMax *float64 `json:"scale_max,omitempty" jsonschema:"vec_f32 / vec_f64 only: declared value-range upper bound; needs scale_min."`
}

// There is deliberately no spss_missing slot on ImportIn. The mode's default
// ("auto") is the fidelity-preserving one — every numeric user-missing value
// is null in its analytic column AND a generated `<var>_missing` sibling
// records why — and the only alternative, "null", drops those siblings. A knob
// whose sole effect is to discard information does not belong on a
// general-purpose import tool; `pulse import spss --spss-missing=null` is
// where asking for it is an explicit act. Charset is the opposite case: it is
// the only recourse for a file that is wrong about its own encoding, and
// without it such a file is unimportable over MCP by any means.
//
// The same policy decides the parent-group slots. groups earns one: it is
// the only way to write a deduplicated cohort through the managed pool,
// and suggest_groups is the only way an agent can SEE candidates at all
// (there is no import-predict tool). The ratio floor and strict mode do
// not: neither changes a byte written — the floor only decides whether
// PULSE_DEDUP_LOW_RATIO is raised (at the default 2.0) and strict only
// promotes that warning to a failure — so an agent reading group_warnings
// already holds both. A partial import is the same case: rows_dropped and
// the PULSE_IMPORT_ROWS_DROPPED entry on dropped_warnings say what was
// skipped, and a server built with Options.Strict refuses it outright
// (pulse.ImportFile sets imports.Spec.StrictRows), so there is no per-call
// strict slot either. Constant elision is absent for the same reason as
// spss_missing's opposite: its value is at-rest bytes, and a managed
// import is a transient TTL'd cache file.

// DedupIn is the input contract for pulse_dedup.
//
// The slot policy is pulse_import's (see the note above): groups and
// suggest_groups earn slots because they are the only way to write, or
// even see, a deduplicated cohort over MCP; the ratio floor and strict
// mode change no byte written, so an agent reading group_warnings holds
// both already; constant elision stays CLI + library only — it is an
// at-rest opt-in the user makes deliberately (`pulse dedup
// --elide-constants`). out is the one slot pulse_import has no need
// of: it is how an agent converts WITHOUT destroying the original.
type DedupIn struct {
	Path          string          `json:"path" jsonschema:"Path to the existing single-file .pulse cohort to deduplicate (relative to PULSE_DATA_DIR). Shard archives are refused with SERVICE_VALIDATION."`
	Groups        []pio.GroupDecl `json:"groups,omitempty" jsonschema:"Parent-group declarations, one object per group: {key: [fields...], members: [fields...]} — the same shape pulse_import takes. Each distinct member tuple is stored ONCE and every row carries a 4-byte index. FAILS with PULSE_GROUP_MEMBER_NOT_CONSTANT (cohort untouched) if a member varies within its key. Take declarations from suggest_groups candidates rather than guessing. An already-grouped cohort is regrouped from scratch. Unknown keys inside an entry are rejected with PULSE_GROUP_DECLARATION_INVALID."`
	SuggestGroups bool            `json:"suggest_groups,omitempty" jsonschema:"Detect candidate parent groups over the cohort's records and return them as group_candidates (ratio, resident dictionary bytes, projected size, verdict), each with key/members ready to pass back as a groups entry. With no groups this call is READ-ONLY. The loop is: call with suggest_groups only, read group_candidates.suggested, call again with those as groups."`
	Out           string          `json:"out,omitempty" jsonschema:"Write the deduplicated cohort to this NEW path (must not exist) and leave the original untouched. Omit to rewrite the cohort IN PLACE (destructive, atomic: a failure leaves it unchanged). Prefer out unless the user asked for an in-place conversion."`
}

// MaterializeIn is the input contract for pulse_materialize. The request
// is NESTED under `request` (a pulse_process body) rather than spread at
// the root, because out / overwrite are not request slots: spreading them
// would make a misspelled request slot indistinguishable from a tool
// argument. Strict mode (description quality) stays CLI + library only,
// as pulse_dedup's: it changes no byte written, and the warnings it
// would escalate are returned either way.
type MaterializeIn struct {
	Request   *types.Request `json:"request" jsonschema:"The request whose derived fields to write: a pulse_process body (cohort required) carrying only cohort, label, features, filterers, attributes, windows, sort (the output row order), weight, time_zone, output (the written cohort's columns: columns XOR exclude, each {from, as, description, nullable, type, precision, scale, on_cast_error, recode, bucket}, applied last; recode {map, order} rewrites a categorical's labels before type, a map key the source dictionary lacks refused with PULSE_MATERIALIZE_RECODE_UNKNOWN_LABEL; bucket {ranges XOR range_table} writes a numeric or date column as the categorical of its range labels, a value outside every range failing like a cast; type casts exactly or fails PULSE_MATERIALIZE_CAST_FAILED unless on_cast_error is null; with it no derived field is required) and disable_components. Any other slot is refused with PULSE_MATERIALIZE_SLOT_UNSUPPORTED (details.slot); an unknown key with PULSE_REQUEST_UNKNOWN_FIELD. A union in place of cohort writes several labelled cohorts read as one, each record's member label written as the union_source_field column (default _source)."`
	Out       string         `json:"out,omitempty" jsonschema:"Path of the NEW single-file .pulse cohort to write (relative to PULSE_DATA_DIR). Required unless predict is set. An existing file is refused with SERVICE_VALIDATION unless overwrite is set; an archive#shard target is refused."`
	Overwrite bool           `json:"overwrite,omitempty" jsonschema:"Replace an existing cohort at out (atomic: a failure leaves it as it was). Sidecars beside it become stale and are listed under invalidated_sidecars, each with its rebuild command; nothing is rebuilt."`
	Predict   bool           `json:"predict,omitempty" jsonschema:"Validate without executing: answer under predict with the output schema the run would write (columns: name, type, nullable, description, from, derived, dictionary), the derived column names and the data-dependent risks, every static refusal as a coded errors entry (valid false). Reads the source's header and schema only; nothing is written and out is not needed."`
}

// RakeIn is the input contract for pulse_rake: a pulse.RakeRequest
// spread at the root (cohort, out and overwrite ARE request keys here,
// so nothing needs nesting). It declares the request's fields in the
// request's order and types, differing only in the schema descriptions,
// so HandleRake converts it with a plain type conversion — a field added
// to, removed from or retyped on pulse.RakeRequest without this mirror
// fails to compile. Every judgement on it is pulse.Rake's.
type RakeIn struct {
	Cohort      string             `json:"cohort" jsonschema:"Source cohort path (relative to PULSE_DATA_DIR): a single file, a shard archive or an archive#shard anchor. Required."`
	Out         string             `json:"out" jsonschema:"Path of the NEW single-file .pulse cohort to write (relative to PULSE_DATA_DIR): every source field verbatim plus the weight field. Required. An existing file is refused with SERVICE_VALIDATION unless overwrite is set; an archive#shard target is refused."`
	WeightField string             `json:"weight_field,omitempty" jsonschema:"Name of the output weight field (nullable f64). Default rake_weight. A name the source already carries is refused (PULSE_RAKE_INVALID reason weight_field_exists) unless overwrite is set, which replaces that field in place."`
	Margins     []pulse.RakeMargin `json:"margins" jsonschema:"The target distributions the weights must reproduce, applied in order each sweep. A rim margin is {field, targets: {category: target}}; a joint margin (cell weighting) is {fields: [two or more], cells: [{values: [one category per field], target}]}. Categories are dictionary labels, decimal integers or true/false. targets_as is shares (default; the targets sum to 1 or 100) or counts (any positive total). Every category a record holds needs a target (PULSE_RAKE_UNTARGETED_CATEGORY); a target the field cannot hold is PULSE_RAKE_UNKNOWN_CATEGORY."`
	By          string             `json:"by,omitempty" jsonschema:"Rake every group of this field (e.g. a survey wave) separately to the SAME targets; each group is normalised on its own. A null by value is PULSE_RAKE_MISSING_VALUE."`
	BaseWeight  string             `json:"base_weight,omitempty" jsonschema:"A design-weight field the raking starts from: the output is that weight times the raking adjustment. Null, negative or non-finite values are PULSE_RAKE_INVALID (reason base_weight_invalid)."`
	Missing     string             `json:"missing,omitempty" jsonschema:"Null margin value policy: refuse (default; PULSE_RAKE_MISSING_VALUE with the offending row count) or base (the record keeps its current factor for that margin and is not counted by it)."`
	MinWeight   float64            `json:"min_weight,omitempty" jsonschema:"Lower cap on every weight, relative to its group's mean weight (0 = no cap), applied after every sweep."`
	MaxWeight   float64            `json:"max_weight,omitempty" jsonschema:"Upper cap on every weight, relative to its group's mean weight (0 = no cap), applied after every sweep. Caps trade margin fit for efficiency."`
	MaxIter     int                `json:"max_iter,omitempty" jsonschema:"Sweep ceiling (0 = 100). A run that stops there still writes the cohort, with a PULSE_RAKE_NOT_CONVERGED warning."`
	Tol         float64            `json:"tol,omitempty" jsonschema:"Convergence tolerance: the largest absolute achieved-vs-target share gap over every margin category (0 = 1e-6)."`
	Total       float64            `json:"total,omitempty" jsonschema:"Normalise every group's weights to sum to this value (0 = the group's record count, so the mean weight is 1)."`
	Overwrite   bool               `json:"overwrite,omitempty" jsonschema:"Replace an existing cohort at out (atomic) and an existing source field named weight_field. Sidecars beside an overwritten cohort become stale and are listed under invalidated_sidecars with a PULSE_RAKE_SIDECARS_INVALIDATED warning; nothing is rebuilt."`
}

// DropIn is the input contract for pulse_drop.
type DropIn struct {
	Handle string `json:"handle" jsonschema:"Managed handle name to remove"`
}

// ImportsListIn is the (empty) input contract for pulse_imports_list.
type ImportsListIn struct{}

// CohortsListIn is the input contract for pulse_cohorts_list.
type CohortsListIn struct {
	Dir string `json:"dir,omitempty" jsonschema:"Optional subdirectory of the data directory to list (relative, inside it); omit to list the whole data directory"`
}

// LabelTablesIn is the (empty) input contract for pulse_label_tables.
type LabelTablesIn struct{}

// RangeTablesIn is the (empty) input contract for pulse_range_tables.
type RangeTablesIn struct{}

// LookupTablesIn is the (empty) input contract for pulse_lookup_tables.
type LookupTablesIn struct{}

// TemplatesIn is the input contract for pulse_templates: no name lists
// every template, a name gets one template's variable declarations, and
// a cohort beside the name binds its field variables to that cohort
// (pulse.DescribeTemplate).
type TemplatesIn struct {
	Name   string `json:"name,omitempty" jsonschema:"Template name to get (directory-relative, minus .json, e.g. 'finance/revenue'); omit to list every template"`
	Cohort string `json:"cohort,omitempty" jsonschema:"With name: a .pulse cohort path (as pulse_inspect takes it) to bind the field variables to: each lists the cohort fields it may name (narrowed by its class) and a categorical or set field's dictionary values (capped at 100, truncated flag). Reads the header only"`
}

// TemplateRenderIn is the input contract for pulse_template_render.
// Each variable value stays raw JSON so an integer reaches the render
// as the literal the caller wrote (no float64 round trip).
type TemplateRenderIn struct {
	Name string                     `json:"name" jsonschema:"Template name, from pulse_templates"`
	Vars map[string]json.RawMessage `json:"vars,omitempty" jsonschema:"Variable values keyed by variable name; an omitted variable takes its declared default"`
}

// LabelResolveIn is the input contract for pulse_label_resolve.
type LabelResolveIn struct {
	Table string `json:"table" jsonschema:"Label table name (from pulse_label_tables, e.g. 'brand')"`
	Query string `json:"query,omitempty" jsonschema:"Name to resolve, case-insensitive; empty returns the first rows (browse mode)"`
	Limit int    `json:"limit,omitempty" jsonschema:"Maximum matches to return. Default 10."`
}

// --- Payload-tool inputs ------------------------------------------------------
//
// Payload tools carry the full structured request as their input. These alias
// the canonical types so a consumer codes against the same payload structs the
// engine validates. They reflect cleanly (non-cyclic at the Go level); the
// rich human-facing payload schema is also available via
// descriptor.BuildPayloadSchema and the pulse://schema resource.

// ProcessIn is the input contract for pulse_process.
type ProcessIn = types.Request

// PredictIn is the input contract for pulse_predict: a bare
// types.Request at the root (the original contract, unchanged), or
// exactly ONE alternative root naming a different request shape. A root
// key beside an alternative, or two alternatives, is SERVICE_VALIDATION;
// an alternative whose capability the instance hides is an unknown key.
type PredictIn struct {
	types.Request
	Composed *types.ComposedRequest `json:"composed,omitempty" jsonschema:"A pulse_compose request to predict instead of a bare request: each slot over its own cohort, then the batch overlays. Alone at the root."`
	Facet    *types.FacetRequest    `json:"facet,omitempty" jsonschema:"A pulse_facet_schema request to predict instead of a bare request. Alone at the root."`
	Chain    *types.ChainRequest    `json:"chain,omitempty" jsonschema:"A pulse_process_chain request to predict instead of a bare request: stage 0 over the cohort, each later stage over the schema the one before produces. Alone at the root."`
}

// ComposeIn is the input contract for pulse_compose.
type ComposeIn = types.ComposedRequest

// ProcessChainIn is the input contract for pulse_process_chain.
type ProcessChainIn = types.ChainRequest

// FacetSchemaIn is the input contract for pulse_facet_schema.
type FacetSchemaIn = types.FacetRequest

// LookupIn is the input contract for pulse_lookup — the structured point-
// lookup request (cohort, key components, return columns, multiplicity) at
// top level.
type LookupIn = types.LookupRequest

// --- Outputs ------------------------------------------------------------------

// InspectOut is the output contract for pulse_inspect: the inspect
// result with the header read's own DIAGNOSTICS beside it.
//
// The result is EMBEDDED, so every key an agent already parses stays
// exactly where it was and `warnings` is purely additive. The slot
// exists because record_count is a DERIVED figure — payload bytes
// divided by the record stride — and a cohort whose payload is not a
// whole multiple of that stride reports the FLOOR. descriptor.Inspect
// raises an ENCODING_INVALID warning saying so; pulse.Inspect discards
// it, so routing this tool through that wrapper left an MCP agent
// unable to see a truncated tail at all. The CLI reads the same
// envelope (`pulse cohort inspect --json`), so the two surfaces now
// report the same thing.
//
// Warnings is []*descriptor.EnvelopeEntry rather than []string on
// purpose: an agent that can read the code can look it up with
// pulse_errors_lookup, and the details map carries record_stride and
// trailing_bytes — the two numbers needed to act on it.
type InspectOut struct {
	descriptor.InspectResult
	Warnings []*descriptor.EnvelopeEntry `json:"warnings,omitempty" jsonschema:"Diagnostics from the header read — coded {code, message, details} entries. A truncated payload tail raises ENCODING_INVALID and record_count is the floor. Absent when the read was clean."`
}

// PredictOut is the output contract for pulse_predict. A bare request
// answers with the PredictResult EMBEDDED, so its keys sit at the root
// byte-identically to the original contract; an alternative root
// answers under the same key it was sent under. Either way the coded
// errors / warnings that explain a `valid: false` verdict ride beside
// it (additive on the bare arm, #256; each omitted when empty).
type PredictOut struct {
	*descriptor.PredictResult
	Composed *pulse.ComposePredictResult `json:"composed,omitempty" jsonschema:"The verdict on a composed root: valid, the echoed request, rejected overlay pairs, overlay cost, p-value count, per-slot detail (streamable, p-value count, correction families) and the advisories, each slot's and the split-families note."`
	Facet    *pulse.FacetPredictResult   `json:"facet,omitempty" jsonschema:"The verdict on a facet root: valid, the echoed request, schema info and the accepted overlays."`
	Chain    *pulse.ChainPredictResult   `json:"chain,omitempty" jsonschema:"The verdict on a chain root: valid, the echoed request, the source schema and each stage's inferred output columns."`
	Errors   []*descriptor.EnvelopeEntry `json:"errors,omitempty" jsonschema:"Every coded refusal behind valid false — {code, message, details}, for a bare request and an alternative root alike. Absent when there is none."`
	Warnings []*descriptor.EnvelopeEntry `json:"warnings,omitempty" jsonschema:"Coded warnings, for a bare request and an alternative root alike. Absent when there is none."`
}

// ProcessOut is the output contract for pulse_process.
type ProcessOut = types.Response

// ComposeOut is the output contract for pulse_compose.
type ComposeOut = types.ComposedResponse

// ProcessChainOut is the output contract for pulse_process_chain.
type ProcessChainOut = types.ChainResponse

// FacetSchemaOut is the output contract for pulse_facet_schema.
type FacetSchemaOut = types.FacetResult

// LookupOut is the output contract for pulse_lookup — wraps the matched
// row(s) (Rows) plus any diagnostic Warnings.
type LookupOut = types.LookupResult

// ManifestOut is the output contract for pulse_manifest (the slim manifest is
// the same struct as the full one).
type ManifestOut = descriptor.Manifest

// ExamplesGetOut is the output contract for pulse_examples_get.
type ExamplesGetOut = examples.Example

// ImportOut is the output contract for pulse_import.
type ImportOut = imports.Result

// SampleOut is the output contract for pulse_sample.
type SampleOut struct {
	Rows []map[string]any `json:"rows" jsonschema:"Sampled rows, each a field-name to value map"`
}

// FacetOut is the output contract for pulse_facet.
type FacetOut struct {
	Values []string `json:"values" jsonschema:"Distinct values for the faceted field"`
}

// SkillsListOut is the output contract for pulse_skills_list.
type SkillsListOut struct {
	Skills []skills.Metadata `json:"skills" jsonschema:"Embedded skill-pack entries (name, description, applies_to)"`
}

// SkillsGetOut is the output contract for pulse_skills_get.
type SkillsGetOut struct {
	Body string `json:"body" jsonschema:"Markdown body of the named skill"`
}

// ExamplesSearchOut is the output contract for pulse_examples_search.
type ExamplesSearchOut struct {
	Results []examples.ExampleSummary `json:"results" jsonschema:"Matching example summaries (name, category, tags, operators, description)"`
}

// ErrorsLookupOut is the output contract for pulse_errors_lookup.
type ErrorsLookupOut struct {
	Results []perr.LookupResult `json:"results" jsonschema:"Matching error-code metadata records"`
}

// RecommendIn is the input contract for pulse_recommend. Cohort is a
// path (pulse_inspect's convention), lifted onto
// descriptor.RecommendRequest's cohort by the handler; every other
// slot is the request's own.
type RecommendIn struct {
	Intent string   `json:"intent" jsonschema:"Intent ID naming the kind of question (the intents skill lists every ID). An unknown ID is PULSE_RECOMMEND_INTENT_UNKNOWN; its details.valid lists the IDs."`
	Cohort string   `json:"cohort,omitempty" jsonschema:"Path to a .pulse cohort (relative to PULSE_DATA_DIR). Set it to bind drafts to the cohort's fields and predict-validate each one; omit it for unbound placeholder skeletons."`
	Fields []string `json:"fields,omitempty" jsonschema:"Field hints, cohort only: each names a cohort field whose kind the intent takes and pins the first role it fits. A hint that is not a field, or fits no role, is SERVICE_VALIDATION."`
	Level  string   `json:"level,omitempty" jsonschema:"Rank operators at this level first: basic, intermediate or advanced. Omit to rank the simplest suitable operator first."`
	Limit  int      `json:"limit,omitempty" jsonschema:"Maximum recommendations returned (default 10). truncated reports a cut; candidates_considered counts the survivors before it."`
}

// RecommendOut is the output contract for pulse_recommend.
type RecommendOut = descriptor.RecommendResult

// ExplainIn is the input contract for pulse_explain: the roots of
// descriptor.ExplainRequest as open objects, plus the operator name of
// operator mode. A result root is decoded
// with the undefined-figure rule (a null figure stays undefined, never
// 0); a request root with plain encoding/json.
type ExplainIn struct {
	Request          map[string]any `json:"request,omitempty" jsonschema:"A pulse_process request body. Alone: described before it runs (predict-checked when it names a cohort). Beside response: the request that produced it."`
	Composed         map[string]any `json:"composed,omitempty" jsonschema:"A pulse_compose request. Alone: described before it runs. Beside composed_response: the request that produced it."`
	Chain            map[string]any `json:"chain,omitempty" jsonschema:"A pulse_process_chain request. Alone: described before it runs. Beside chain_response: the request that produced it."`
	Facet            map[string]any `json:"facet,omitempty" jsonschema:"A pulse_facet request. Alone: described before it runs. Beside facet_result: the request that produced it."`
	Sample           map[string]any `json:"sample,omitempty" jsonschema:"A pulse_sample request, described before it runs (never predicted)."`
	Response         map[string]any `json:"response,omitempty" jsonschema:"A pulse_process result to read into findings, exactly as returned (null figures stay undefined)."`
	ComposedResponse map[string]any `json:"composed_response,omitempty" jsonschema:"A pulse_compose result ({responses, overlays}) to read slot by slot."`
	ChainResponse    map[string]any `json:"chain_response,omitempty" jsonschema:"A pulse_process_chain result to read stage by stage (its echoed normalized_request is read first)."`
	FacetResult      map[string]any `json:"facet_result,omitempty" jsonschema:"A pulse_facet result to read field by field."`
	Operator         string         `json:"operator,omitempty" jsonschema:"An operator name, set alone: returns its validation evidence — the external references its figures are pinned to, with tolerance and test files, any stated gap, a pinned weight refusal and NIST certified digits."`
	Detail           string         `json:"detail,omitempty" jsonschema:"terse (default: summary, findings, steps, caveats) or full (adds narrative sentences, glossary refs, follow-ups and assumptions)."`
}

// ExplainOut is the output contract for pulse_explain.
type ExplainOut = descriptor.ExplainResult

// DedupOut is the output contract for pulse_dedup.
type DedupOut = pulse.DedupResult

// MaterializeOut is the output contract for pulse_materialize. A run
// answers with the MaterializeResult EMBEDDED, so its keys sit at the
// root byte-identically to the original contract; a predict answers
// under `predict` alone (the result's own `warnings` key is never
// shadowed).
type MaterializeOut struct {
	*pulse.MaterializeResult
	Predict *MaterializePredictOut `json:"predict,omitempty" jsonschema:"The predict verdict (predict: true): valid, the source schema_info, the output columns in order, the derived column names, the data-dependent risks ({column, path, code, check}: a check only the records settle, failing the run with code), the container plan ({kind, max_records, max_shards, elide_constants, groups}) and the coded errors / warnings behind it."`
}

// MaterializePredictOut is pulse_materialize's predict answer: the
// verdict EMBEDDED, with the coded errors / warnings that explain it
// beside its keys (each omitted when empty).
type MaterializePredictOut struct {
	*descriptor.MaterializePredictResult
	Errors   []*descriptor.EnvelopeEntry `json:"errors,omitempty" jsonschema:"Every coded refusal behind valid false — {code, message, details}, the run's own code and details. Absent when there is none."`
	Warnings []*descriptor.EnvelopeEntry `json:"warnings,omitempty" jsonschema:"Coded warnings (e.g. PULSE_FIELD_DESCRIPTION_LOW_QUALITY on a written field). Absent when there is none."`
}

// RakeOut is the output contract for pulse_rake.
type RakeOut = pulse.RakeResult

// DropOut is the output contract for pulse_drop.
type DropOut struct {
	Handle  string `json:"handle" jsonschema:"The managed handle that was dropped"`
	Dropped bool   `json:"dropped" jsonschema:"True when the handle existed and was removed"`
}

// ImportsListOut is the output contract for pulse_imports_list.
type ImportsListOut struct {
	Imports []imports.Entry `json:"imports" jsonschema:"Managed-import pool entries with sidecar metadata"`
}

// CohortsListOut is the output contract for pulse_cohorts_list.
type CohortsListOut struct {
	Cohorts []pulse.CohortListEntry `json:"cohorts" jsonschema:"Every .pulse cohort under the data directory, sorted by path: path, record_count, fields, shard_archive, managed / handle; error when unreadable"`
}

// LabelTablesOut is the output contract for pulse_label_tables.
type LabelTablesOut struct {
	Tables []pulse.LabelTableInfo `json:"tables" jsonschema:"Registered label tables (name, row count, enumerable flag)"`
}

// TemplatesOut is the output contract for pulse_templates: Templates
// when listing (non-nil, possibly empty), Template when getting one.
// Neither carries a host path (TemplateEntry, TemplateDetail).
type TemplatesOut struct {
	Templates *[]TemplateEntry `json:"templates,omitempty" jsonschema:"Every template in name order (list mode): name, description, target, variable names, shadow_count, broken + error"`
	Template  *TemplateDetail  `json:"template,omitempty" jsonschema:"One template's declaration (get mode): name, description, target and each variable's full declaration"`
}

// TemplateEntry is one pulse_templates listing entry: the library's
// TemplateSummary with every host path removed. Path is dropped, the
// shadowed paths become a count, and a broken file's fault text names
// the file directory-relative (<name>.json).
type TemplateEntry struct {
	Name        string   `json:"name" jsonschema:"Template name: directory-relative path minus .json, forward-slash separated"`
	Description string   `json:"description,omitempty" jsonschema:"What the template produces"`
	Target      string   `json:"target,omitempty" jsonschema:"Request root the template renders into: request, composed, chain, facet or sample; absent on a broken entry that never parsed"`
	Variables   []string `json:"variables,omitempty" jsonschema:"Declared variable names in author order; get the template for their declarations"`
	ShadowCount int      `json:"shadow_count,omitempty" jsonschema:"Same-named templates in lower-precedence directories this entry overrides"`
	Broken      bool     `json:"broken,omitempty" jsonschema:"The file stopped parsing: a get serves its last good parse; with no target it never parsed and cannot be fetched"`
	Error       string   `json:"error,omitempty" jsonschema:"The parse or validation fault behind broken, the file named as <name>.json"`
}

// TemplateDetail is one template's declaration as pulse_templates gets
// it: the variable schema a caller builds pulse_template_render's vars
// from (pulse.DescribeTemplate). The body is left out — render it to
// see the request.
type TemplateDetail struct {
	Name        string                               `json:"name" jsonschema:"Template name"`
	Description string                               `json:"description,omitempty" jsonschema:"What the template produces"`
	Target      string                               `json:"target" jsonschema:"Request root the template renders into: request, composed, chain, facet or sample"`
	Cohort      string                               `json:"cohort,omitempty" jsonschema:"The cohort the field variables are bound to, when one was given"`
	Variables   []*pulse.TemplateVariableDescription `json:"variables" jsonschema:"Every declared variable in author order: name, type, required, default, values (enum), items (list), class (field), description; with a cohort, a field variable's fields [{name, type, class, dictionary}]"`
}

// TemplateRenderOut is the output contract for pulse_template_render.
type TemplateRenderOut struct {
	Name     string          `json:"name" jsonschema:"The rendered template's name"`
	Target   string          `json:"target" jsonschema:"Request root rendered: request, composed, chain, facet or sample. pulse_predict takes a request as is and a composed, chain or facet body under that root key; then execute with that root's tool"`
	Rendered json.RawMessage `json:"rendered" jsonschema:"The substituted request JSON, strictly decoded against the target's request shape. Not run"`
}

// LabelResolveOut is the output contract for pulse_label_resolve.
type LabelResolveOut struct {
	Matches []pulse.LabelMatch `json:"matches" jsonschema:"Ranked (key, value, score) resolution candidates"`
}

// RangeTablesOut is the output contract for pulse_range_tables.
type RangeTablesOut struct {
	Tables []pulse.RangeTableInfo `json:"tables" jsonschema:"Registered range tables (name, kind, range count, ordered labeled ranges)"`
}

// LookupTablesOut is the output contract for pulse_lookup_tables.
type LookupTablesOut struct {
	Tables []pulse.LookupTableInfo `json:"tables" jsonschema:"Registered lookup tables (name, description, key axes, complete flag, cell count; never cell values)"`
}
