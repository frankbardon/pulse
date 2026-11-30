```yaml
name: join-keys
description: Join keys — which OnPair key types pair, why set and vector keys are refused, exact u64 and decimal128 keys, and the As prefix that resolves field collisions. Routed from join-design.
type: guide
kind: design
applies_to: process, predict
covers: [OnPair, JoinSpec.As]
requires: [capability:joins]
```

# Join keys

A join's `on` pairs and its `as` prefix, for every kind. The join itself (kinds, limits, validation): [`join-design`](join-design.md).

## OnPair key type compatibility

Equi-keys must compare equal after normalisation. Accepted:

- Identical types (`u32` ↔ `u32`).
- `categorical_*` ↔ `categorical_*` at any width (dictionary strings compare as text).
- The unsigned-int / float / date numeric family, interchangeably (`u32` ↔ `f64` ↔ `date`) — except `u64` ↔ float.

Rejected:

- **Any `set_*` field, either side, even at identical rungs.** A bitmask has no unambiguous equality value, and the key would be a lossy float echo of the mask, so different selections collapse onto one key and unrelated rows join silently. Filter on set membership instead. Carrying a set field THROUGH a join (non-key) is fine.
- `decimal128` ↔ any other type (precision/scale matter for hashing).
- `categorical_*` ↔ a non-categorical numeric type.
- `u64` ↔ `f32` / `f64` (`details.reason = "u64_float_key"`): a `u64` key is exact, a float above 2^53 cannot be.

A mismatch is `PULSE_JOIN_TYPE_MISMATCH` with both field names + types in `details`; a set-key rejection adds `details.reason = "set_key"`. Fix by re-importing one side with a matching type.

A `u64` key compares on its exact stored word, so ids above 2^53 one float apart never join as equal; `decimal128` keys compare on their exact mantissa.

## Field collisions and the `as` prefix

Two fields with the same name in the union ⇒ `PULSE_JOIN_FIELD_COLLISION`. Set `as` to prefix every right-side field (`"as": "r_"` turns `bonus` into `r_bonus`). Categorical right-side fields keep their own dictionaries, so they render the right side's strings.

An anti join's output is the left schema alone, so it carries no right field: `as` has no effect and nothing can collide.

## See

[`join-design`](join-design.md) (kinds, limits, validating a join) · [`cohort-schema-design`](cohort-schema-design.md) (field types).
