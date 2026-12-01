# Adding a Facet Capability Variant

**Audience:** Pulse internals contributors extending the
`pulse.FacetSchema` endpoint with a new top-level facet behaviour — a
streaming auto-range histogram, a new aggregation kind on numeric
fields, a new contribution-style accumulator.

The facet endpoint sits behind `descriptor.FacetCapability` and runs
through `internal/service/facet_rich.go`. New behaviours land in five files in
lockstep — request type, accumulator dispatch, capability flag,
validator, MCP JSON Schema builder — plus the facet skills.

## 1. Extend the request / result types

Add the new fields to `types.FacetRequest` and `types.FacetResult` in
`types/facet.go`. Keep JSON tags backward-compatible — additive only.
Renames or removals trigger a `format_version` bump per the [Output
Format Contract](https://github.com/frankbardon/pulse/blob/main/CLAUDE.md#output-format-contract);
new fields use `omitempty` and do not bump.

## 2. Implement per-row accumulation

Add the per-row accumulation in `internal/service/facet_rich.go`, dispatching
off the schema field type via `newKindAccumulator`. An accumulator
implements `kindAccumulator`: `update(record, field)` runs per row during
the facet pass, and `finalize(req)` returns the field's
`*types.FacetField` plus an optional warning.

A new field-type arm also widens the one field-type rule,
`descx.FacetFieldTypeRefusal` (predict and the runtime both call it),
and, for a numeric arm, the one numeric predicate
`descx.FacetIsNumeric`. A new `FacetField.Kind` (as `"set"` was) is an
additive wire value — say so where the kind is documented, since a
client may switch on it — and needs three more decisions: its
`FacetGroupBound` arm (the `MaxGroups` bound predict reports), the
FACET-host overlay gate (`overlayhost.FacetHostSetRefusal` refuses a
set host for every built-in kind on both sides; a new kind needs the
same explicit refuse-or-handle call), and its `additive_fields`
behaviour (the additive path builds the same accumulator).

## 3. Capability flag

Add the capability flag in `internal/descriptor/capabilities_facet.go` so the
manifest exposes the new behaviour to LLM agents.
`TestManifestFacetCapability` enforces parity between the capability
block and the runtime surface.

## 4. Validator

`internal/descriptor/facet.go::ValidateFacet` runs without importing
`service` / `processing` (it is structurally no-execute, governed by
`TestPredictNoExecutionImports`). Any new structural rule lands here
as a `SERVICE_VALIDATION` error or an advisory warning.

## 5. MCP JSON Schema builder

Update the JSON Schema builder in `internal/mcp/bind.go` —
the `buildFacetSchemaRequestSchema` function — so the LLM sees the
new fields in the `pulse_facet_schema` tool surface.
`TestMCPSchemaBinding_SampleAndFacetFieldEnum` enforces parity.

## 6. Update the facet skills

Update `skills/facet-design.md` (the entry skill: field kinds, request
and output shape) with the new behaviour's request shape, output shape,
and any worked example; a change to the FACET-host overlays goes in its
child, `skills/facet-overlays.md`. Both sit under the 6000-byte design
budget: split a topic that outgrows it, never trim it. When the behaviour
warrants a runnable fixture, add it under `internal/examples/facet/` and
update the example metadata. `TestExamples_*` enforces the fixture
contract.

## 7. Run the gates

```bash
go test -count=1 ./internal/skills/ ./internal/examples/ ./descriptor/ ./internal/descriptor/
go test -count=1 ./internal/service/ -run TestFacet
go test -count=1 ./internal/mcp/ -run TestMCPSchemaBinding
```

A new request or result field also changes the payload schema and
manifest goldens (`go test -count=1 ./descriptor/ -update`, then rerun
without it).

The Update Demand row for facet-capability changes covers all of
these in one PR; see [The Update Demand](update-demand.md).
