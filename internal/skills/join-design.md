---
name: join-design
description: Pushdown hash-join surface — Request.Joins envelope, JoinSpec, the inner / left / anti / outer kinds and their null fill, limits, and validating a join before running it. Key types and the As prefix in join-keys.
type: guide
kind: design
applies_to: process, predict
covers: [Joins, JoinSpec, OnPair]
requires: [capability:joins]
---

# Join design

`Request.Joins` is a pushdown hash join, **exactly one join per Request**: the right (build) side materialises in RAM, hashed by the join-key tuple; the left streams as the probe (an outer join then appends the unmatched right rows, so it runs buffered). Joined records then flow through the ordinary pipeline (filter → attribute → group → aggregate) exactly like single-cohort records.

## When to join

Join when the question needs fields that live in two cohorts sharing a key (orders + customers, responses + panel demographics). Skip it when:

- the second cohort only supplies a display name for a code — a label table does that at output time without a join<!-- feature: capability:labels --> (`label-display`)<!-- /feature -->;
- the lookup is a small numeric `key → value` map used inside an expression — an embedder `LookupTables` entry is cheaper (`expression-language`);
- you need several analyses over one cohort — that is a batch, not a join<!-- feature: capability:compose --> (`compose-requests`)<!-- /feature -->.

```jsonc
{
  "cohort": {"filename": "left.pulse"},
  "joins": [{
    "right": "right.pulse",
    "kind":  "inner",
    "as":    "r_",
    "on":    [{"left_field": "id", "right_field": "user_id"}]
  }],
  "aggregations": [
    {"type": "<aggregator>", "field": "score"},
    {"type": "<aggregator>", "field": "r_bonus"}
  ]
}
```

`<aggregator>` stands for any aggregator the manifest lists (`components.aggregators[]`); the join is independent of what runs downstream.

| Field | Meaning |
|---|---|
| `right` | Right-side cohort: single-file `.pulse`, shard archive, or `archive.pulse#shard.pulse` anchor. |
| `kind` | `"inner"` (empty = `"inner"`), `"left"`, `"anti"` or `"outer"` (see Kinds). |
| `on` | Equi-join key pairs (`OnPair[]`), AND-ed for composite keys. |
| `as` | Optional prefix on every right-side field name in the joined schema. |

The joined schema is `left_fields + right_fields` (right prefixed by `as`). Every downstream slot sees the union; reference right-side fields by their prefixed name (`r_bonus`).

## Kinds

SQL semantics. A null key never matches, not even a null, and keys are never coalesced.

| Kind | Rows out | Joined schema |
|---|---|---|
| `inner` | One per matched (left, right) pair; an unmatched or null-key left row is dropped. | Left + right. |
| `left` | Every left row: one per match, else once with every right field null. | Left + right, every right field nullable. |
| `anti` | Each left row with no match (a null-key row included), once. | Left only; `as` and the collision rule do not apply. |
| `outer` | Every left row as `left`, then each right row no left row matched, once, with every left field null. | Left + right, every field nullable. |

A left or outer join's missing side is a real null on every type: a categorical has no level, a `set_*` is null (not the empty selection), a vector is null, a number is never 0.<!-- feature: AGG_NULL_COUNT --> `AGG_NULL_COUNT` over a field of the missing side counts the unmatched rows.<!-- /feature --><!-- feature: AGG_COUNT --> `AGG_COUNT` skips them.<!-- /feature --> `pulse_predict` sees those fields as nullable, so its null advisories (a formula reading `r_bonus`; under outer, `score` too) fire. An outer join runs buffered (its unmatched right rows follow the last left row); `pulse_predict` names it in `streamable_reasons`. An anti-join request naming a right field is an unknown field.

## Limits

The manifest `join` block (`max_joins_per_request`, `kinds`, `spill_bytes`, `limitations`) is the live statement of these limits.

- **One join per Request.** Two or more ⇒ `PULSE_JOIN_TOO_MANY`. For a multi-hop question, pre-join into a cohort.<!-- feature: capability:process_chain --> In a chain only stage 0 may join.<!-- /feature -->
- **Four kinds.** Any other kind ⇒ `PULSE_JOIN_KIND_NOT_IMPLEMENTED` (`details.kind`).
- **A null key never matches**, not even a null: a row null on ANY key field, either side, joins nothing — an unmatched row, which inner drops and left / anti / outer emit.
- **No spill.** The right side materialises fully in RAM, `O(right_records)`. Put the SMALLER cohort on the right; the build side is always `right` (no automatic swap). A right side over the instance's `max_join_build_rows` limit — or a join whose memory estimate passes a set `max_estimated_memory` — is refused `PULSE_LIMIT_EXCEEDED` before any record decodes; `pulse_predict` reports it as a `certain` `limit_findings` entry. `pulse_inspect` reports each side's `record_count` without reading records.
<!-- feature: capability:crosstab -->
- **Crosstab honours the join.** `Request.Crosstab` crosstabs the JOINED rows of the kind — axes and cell may name `as`-prefixed fields; an inner join's unmatched left rows reach no cell or margin, a left / anti / outer join's do; always buffered.
<!-- /feature -->
- **No shard-parallel join.** A shard-archive left side runs serial on a joined request.

## Keys and collisions

Which key types pair, why a `set_*` or vector key is refused, exact `u64` / `decimal128` keys and the `as` prefix: `join-keys`.

## Validate before executing

`pulse_predict` validates a join against BOTH cohorts' headers + schemas, never their records: kind, key existence, key-type compatibility, empty keys, collisions and the one-join limit, with the SAME codes, messages and details the runtime raises (`PULSE_JOIN_KIND_NOT_IMPLEMENTED`, `PULSE_JOIN_FIELD_UNKNOWN`, `PULSE_JOIN_TYPE_MISMATCH`, `PULSE_JOIN_KEYS_EMPTY`, `PULSE_JOIN_FIELD_COLLISION`, `PULSE_JOIN_TOO_MANY`). Every other slot is then checked against the JOINED schema, so a typo'd `r_` field surfaces before any decode. `pulse errors lookup CODE` gives each code's fixups.

## Cost

- **Build** scales with right-side record count; a tall right cohort (10M+ rows) can dominate memory.
- **Probe** is `O(left_records)`, one hash lookup per row; categorical keys resolve through the dictionary per row.

## See

`join-keys` (key types, `as`) · `aggregation-design` (operators over the joined schema) · `cohort-schema-design` (shard archives + `archive.pulse#shard.pulse` anchors) <!-- feature: capability:process_chain --> · `process-chain` (joining at stage 0)<!-- /feature -->.
