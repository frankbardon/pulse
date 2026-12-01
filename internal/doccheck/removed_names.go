package doccheck

// MigrationGuide is the embedder migration guide, a book page that names
// old, removed and pre-1.0 spellings by design (its Old column). Every
// mention scan over docs/src skips it, as it skips the generated coverage
// page: the removed-name scans (TestNoRemovedNamesInDocs, the removednames
// sweep, which instead seeds the denylist from its removals tables), the
// documentation-coverage book corpus and the CLI-leaf corpus. The link
// check, the snippet runs and the reference-pointer check still read it.
const MigrationGuide = "docs/src/upgrading/v1.md"

// RemovedNames is the removed-name denylist: spellings that existed before
// v1 (at v0.39.0, or only in pre-1.0 plans) and are gone, so served text
// must not use them. Seeded by `go run ./internal/tools/removednames`
// (v0.39.0 → HEAD) and pruned by the owner: a name still exported by some
// package, still a method or still a live string is never listed (it
// would flag correct prose). Add an entry when you remove a public name
// whose spelling is distinctive. TestNoRemovedNamesInDocs (root) and its
// heavy sibling TestNoRemovedNamesInPromptsAndReference (mcp/gosdk) read
// it; a qualified io.<Name> entry also matches pio.<Name> (Spellings).
var RemovedNames = []DeniedName{
	// Public names deleted at v1 (sweep of v0.39.0).
	{Name: "ApplyOverlays", Reason: "test-only processing helper, removed in U02 with no replacement; drive overlays through Request.Overlays or (*Pulse).ApplySeriesOverlays"},
	{Name: "CompileDateRanges", Reason: "processing helper removed in U02; range tables are validated at pulse.New"},
	{Name: "DateRangeSet", Reason: "processing type removed in U02; use pulse.DateRangeSpec"},
	{Name: "CategoricalAggregationIssues", Reason: "descriptor helper removed in U02; predict reports the issue"},
	{Name: "InspectFromBytes", Reason: "descriptor function replaced by (*Pulse).InspectBytes in U02 (#182)"},
	{Name: "PredictFromBytes", Reason: "descriptor function replaced by (*Pulse).PredictBytes in U02 (#182)"},
	{Name: "NormalizeRequest", Reason: "descriptor function removed in U02; predict and process normalise the request"},
	{Name: "ValidateChain", Reason: "test-only descriptor wrapper deleted in U34 (#194); use (*Pulse).PredictChain"},
	{Name: "ValidateChainFromBytes", Reason: "test-only descriptor wrapper deleted in U34 (#194); use (*Pulse).PredictChain"},
	{Name: "DistributionRegistration", Reason: "pulse type retired in U34 (#197); synthetic-data distributions are not an extension category"},
	{Name: "FromExt", Reason: "io/format function replaced in U02 by io.FormatFromPath"},
	{Name: "SupportedImport", Reason: "io/format function replaced in U02 by io.Formats() and Format.CanRead()"},
	{Name: "PromoteAdd", Reason: "encoding decimal helper removed before v1"},
	{Name: "PromoteMul", Reason: "encoding decimal helper removed before v1"},
	{Name: "PromoteDiv", Reason: "encoding decimal helper removed before v1"},
	{Name: "ValidatePrecisionScale", Reason: "encoding decimal helper removed before v1"},
	{Name: "PROCESSING_REGRESSION_NOT_IMPLEMENTED", Reason: "error code removed before v1: every regression operator is implemented"},
	// Error codes no path raised, retired in pre-v1 (#796).
	{Name: "PROCESSING_STATE", Reason: "error code retired before v1: never raised"},
	{Name: "PROCESSING_REGRESSION_SINGULAR_GRAM", Reason: "error code retired before v1: a singular Gram is PROCESSING_REGRESSION_RANK_DEFICIENT"},
	{Name: "SERVICE_REGISTRY", Reason: "error code retired before v1: an unknown operator type is PROCESSING_CONFIG"},
	{Name: "DATA_PARSE", Reason: "error code retired before v1: never raised"},
	{Name: "DATA_CONFIG", Reason: "error code retired before v1: never raised"},
	{Name: "DATA_CALCULATION", Reason: "error code retired before v1: never raised"},
	{Name: "DATA_INTERNAL", Reason: "error code retired before v1: never raised"},
	{Name: "CLI_COMMAND", Reason: "error code retired before v1: never raised; a CLI leaf's uncoded fallback is CLI_ERROR"},
	{Name: "CLI_INTERNAL", Reason: "error code retired before v1: never raised"},
	{Name: "PULSE_PROFILE_FIELD_UNSUPPORTED", Reason: "error code retired before v1: profile capture summarises every field type"},
	{Name: "PULSE_TEST_TUKEY_REQUIRES_K_GE_3", Reason: "error code retired before v1: TEST_TUKEY_HSD on k < 3 is PULSE_TEST_SPLIT_GROUPS_LT_2 (details.min_required 3)"},
	{Name: "PULSE_TEST_SHAPIRO_N_BOUND", Reason: "error code retired before v1: n > 5000 runs with an advisory details warning"},
	{Name: "PULSE_TEST_FISHER_R_OR_C_GT_2", Reason: "error code retired before v1: a non-2x2 TEST_FISHER_EXACT table is PULSE_TEST_CONTINGENCY_DEGENERATE"},
	{Name: "PULSE_CROSSTAB_EMPTY_COLUMNS", Reason: "error code retired before v1: a crosstab without columns runs with one implicit Total column"},
	{Name: "PULSE_INDEX_UNSUPPORTED_SHARDED", Reason: "error code retired before v1: point-lookup indexes accept shard archives"},
	// Pre-1.0 spellings that never shipped or were replaced.
	{Name: "OVERLAY_CORR_PVALUE", Reason: "planned overlay dropped in favour of MatrixSpec.multiplicity"},
	{Name: "MCP version 1.0.0", Reason: "pre-1.0 MCP server version; the server reports pulse.Version()"},
	// Migration-guide removals (MigrationGuide, docs/src/upgrading/v1.md).
	{Name: "service.Cohort", Reason: "removed with (*Pulse).Service() in U02; use the facade methods"},
	{Name: "io.NewConvertJob", Reason: "removed in U02; build &io.ConvertJob{} directly"},
	{Name: "io.InferSchema", Reason: "moved internal in U02; inference runs inside io.ImportJob"},
	{Name: "mmmpulse.Extensions", Reason: "the media-mix pack is registered by the embedder, not reached through a pack-level Extensions value"},
}
