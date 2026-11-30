---
name: template-substitution
description: Request-template body syntax — the four substitution forms ($var slot markers, {{}} string sugar, $when guards, $each repeated array elements), their scoping beside for_each / sweep axes, and the refusals each raises. Entry skill: request-templating.
kind: design
type: guide
applies_to: process, compose, sample, facet, predict
covers: [templates, substitution, $var, $when, $each]
requires: [capability:templates]
---

# Template substitution

The whole grammar of a template body (wrapper, variables, lifecycle: `request-templating`). No expression language: a body is a request with holes.

## Four forms

| Form | Rule |
|---|---|
| `{"$var":"bucket"}` | Marker **iff** `$var` is the only key and its value a non-empty string; replaced whole, **type-preserving** — `{"interval":{"$var":"bucket"}}` → `{"interval":10}`, never `"10"`. `{"$var":"x","other":1}` is literal data. |
| `"{{name}}"` | Text inside a **string value** only; `{{ name }}` works, `{{{{` escapes `{{`. `list`/`period` have no text form → `_VAR_TYPE`. `{{` in an object **key** is rejected. |
| `{"$when":"segs",…}` | Survives iff the variable resolved — **presence, not truthiness**: drops only when unsupplied AND undefaulted; supplied `""`/`[]`/`0`/`false` KEEPS it. Key stripped either way. Guards run **before** descent: markers in a dropped block never raise. Array drops compact the slice; root-level `$when` errors. |
| `{"$each":"segs","as":"s","body":…}` | An **array element** only: expands to one rendered `body` per item of list `segs`, in order; inside, `{"$var":"s"}` / `{{s}}` bind the item. Empty list → zero elements. |

Substituted values are data, never re-walked.

## `$each` rules

```jsonc
"aggregations":[{"type":"<count aggregator>"},
 {"$each":"metrics","as":"m","body":{"type":"<sum aggregator>","field":{"$var":"m"},"label":"sum_{{m}}"}}]
```

`{"metrics":["spend","reach"]}` → the count, then two sums (`<…>` = any manifest operator). Any array slot: `filterers`, `groups`, `aggregations`, crosstab axes, an include filter's `values` (strings: use `"{{s}}"`).

- **Closed block**: `$each`, `as`, `body` (never `null`), optional `$when`; anything else `_INVALID`. `$each` names a declared `list`; `as` is literal. A block as an object value, the root or another block's `body` is `_INVALID` — wrap it in an array.
- **Unresolved list** → `_UNRESOLVED`; `"$when":"segs"` on the block drops the expansion instead. A `$when` inside `body` acts per element.
- **Names**: `as` equal to a declared variable, an enclosing axis or binding — or an axis in the body equal to `as` — is `_AXIS_COLLISION`.
- **Expressions**: `{{s}}` in an expression string is `_EXPR_SPLICE`; a whole `{"$var":"s"}` may supply it.
- **Cap**: 10,000 elements per render across blocks, nested ones per outer item → `_EACH_LIMIT`. A list spliced whole with `{"$var":"segs"}` is uncapped.
- Nested blocks expand as a cross product.

## Axes beside variables

<!-- feature: capability:for_each -->
A `for_each` item's axis placeholders pass through to its expansion (`item-fan-out`). `$each` repeats at render, in any array; `for_each` fans one item out after render, with `zip` / `product` modes, without a template. A list variable can feed a `for_each` axis's `values`.
<!-- /feature -->
<!-- feature: capability:compose_sweep -->
A `sweep`'s axis placeholders pass through in its `request`, `overlays`, `label` only (`compose-sweeps`).
<!-- /feature -->
Axis names are literal; a variable sharing one is `_AXIS_COLLISION`.

## See

`request-templating` (entry: wrapper, types, lifecycle, errors) · `request-params` (values into expressions).
