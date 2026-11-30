---
name: request-templating
description: Stored parameterised JSON requests — the {target, variables, body} wrapper, $var / {{}} / $when / $each substitution, the variable types, directory discovery, hot reload, and the PULSE_TEMPLATE_* family. Not expr-lang.
kind: design
type: guide
applies_to: process, compose, sample, facet, predict
covers: [templates, variables, substitution, PULSE_TEMPLATES_DIR]
requires: [capability:templates]
---

# Request templating

Stored JSON rendering into a **validated typed request** — shape fixed once, caller supplies variables. Execution-free.

**Not expr-lang.** `$var` / `{{}}` / `$when` / `$each` substitute before decode; expressions run on *row fields* (`expression-language`). `{{}}` in an expression string (`expression`, `holdout`, overlay `params.formula`, feature `params.fit_on`, window `params.expression`, an `expression: true` param) is `_EXPR_SPLICE` at load, axis tokens too; whole `$var`, `{{{{` are legal.
<!-- feature: capability:params -->
Use a param: `"params":{"x":{"$var":"x"}}` + `params.x` (`request-params`).
<!-- /feature -->

## File shape

`{"name"?, "description"?, "target", "variables"[], "body"}`; unknown top-level keys rejected. `target` ∈ `request`<!-- feature: capability:compose --> | `composed`<!-- /feature --><!-- feature: capability:process_chain --> | `chain`<!-- /feature --><!-- feature: capability:facet --> | `facet`<!-- /feature --><!-- feature: capability:sample --> | `sample`<!-- /feature --> (lowercase) picks the strict-decode root — required, never inferred. `name` derives from the file path; a disagreeing `name` key is rejected. `body` is a non-empty object, **not** runnable as-is.

## Substitution

Four forms — `{"$var":"x"}` slot marker (whole, type-preserving), `"{{x}}"` string sugar, `{"$when":"x",…}` presence guard, `{"$each":"list","as":"x","body":…}` repeated array element — and the axis scoping beside them: `template-substitution`.

## Variable types

`string`, `number`, `integer` (`1.0` yes, `1.5` no), `boolean`, `field` (a string; optional `class` `numeric`/`categorical`/`datetime`/`set`), `enum` (+`values`, case-sensitive), `list` (+`items`, scalar only — no nesting), `date`, `period`.

- **`date`**: only `YYYY-MM-DD`.
- **`period`**: exactly one of `ranges` or `table`, mirroring the labeled date-range operators' `Params` shape; unknown keys in it or in a `{label,start,end}` range are rejected.

## Worked example

`<root>/finance/revenue.json` → `finance/revenue`:

```jsonc
{"target":"request",
"variables":[{"name":"metric","type":"field","required":true},
 {"name":"bucket","type":"integer","default":10},
 {"name":"segs","type":"list","items":"string"}],
"body":{"label":"total {{metric}}","cohort":{"filename":"sales.pulse"},
 "aggregations":[{"type":"<aggregator>","field":{"$var":"metric"}}],
 "groups":[{"type":"<binning grouper>","field":{"$var":"metric"},"interval":{"$var":"bucket"}},
  {"$when":"segs","type":"<category grouper>","field":"region","include":{"$var":"segs"}}]}}
```

`<…>` = any manifest operator; render never inspects `type`.

`RenderTemplateRequest("finance/revenue", map[string]any{"metric":"revenue"})` →

```json norun placeholder
{"label":"total revenue","cohort":{"filename":"sales.pulse"},
"aggregations":[{"type":"<aggregator>","field":"revenue"}],
"groups":[{"type":"<binning grouper>","field":"revenue","interval":10}]}
```

`bucket` defaulted to the **number** `10`; the `segs` grouper dropped, array compacted.

<!-- feature: capability:materialize_output -->
A **reshape recipe** is a `request` body with `output` and `{"$var":"cohort"}`: render, then `PredictMaterialize` / `Materialize` (`Process` refuses `output`; `derived-cohorts`).
<!-- /feature -->

## Discovery + lifecycle

`Options.TemplateDirs []string`, else `PULSE_TEMPLATES_DIR` split on `os.PathListSeparator`. Name = root-relative path minus `.json`, `/`-separated. **First root wins**; losers land on `Summary.Shadows`, never an error. **Filesystem faults are `DATA_FILE`**, outside the `PULSE_TEMPLATE_*` family.

| Malformed file | Behaviour |
|---|---|
| at `pulse.New()` | **hard-fails startup**, path named |
| after startup, parsed before | **serves last-good parse**; `ListTemplates` marks `Broken` + `Error` |
| after startup, never parsed | listed to be seen, not fetchable; `GetTemplate` → `_INVALID` |

Lookups rescan after 1s. `ReloadTemplates()` forces it; nil for one broken file.

**Surfaces.** MCP: `pulse_templates` lists, or with `name` gets one template's variable declarations; `pulse_template_render` returns `{name, target, rendered}` and never runs it. MCP output names no host path: a file is `<name>.json`, shadowed copies a `shadow_count`. CLI: `pulse templates list|get|render NAME --vars JSON|@FILE` (host paths kept). Roots come only from `PULSE_TEMPLATES_DIR` / `Options.TemplateDirs`.

Facade: `ListTemplates` (non-nil `[]Summary`), `GetTemplate`, `DescribeTemplate` (a cohort's fields per `field` variable, header only), `RenderTemplate` (every target), `RenderTemplateRequest`, `ReloadTemplates`. `Rendered.Target` picks the set pointer; compare it to `pulse.TemplateTarget*`, a variable's type to `pulse.TemplateVar*`, never `.String()`; echo `Rendered.JSON` (re-marshaling drops explicit zeros).

## Errors, by provenance

A bad **declared default** is an author error → `PULSE_TEMPLATE_INVALID` (checked semantically at declaration: enum membership, date parse, period XOR); a bad **caller value** → `_VAR_TYPE` / `_VAR_ENUM`. Same split on names: `$var`/`{{}}`/`$when` naming an **undeclared** variable is an author error caught at validation (`_INVALID`); a **declared but unresolved** reference is render-time `_UNRESOLVED`.

Also `_NOT_FOUND`, `_TARGET_UNKNOWN` (absent/unknown target), `_TARGET_MISMATCH` (`RenderTemplateRequest` on a non-`request` template), `_VAR_MISSING` (required, nothing resolved), `_VAR_UNKNOWN` (supplied, undeclared — never ignored), `_RENDER_INVALID` (strict decode failed, incl. a top-level slot this instance does not offer), `_AXIS_COLLISION` (a variable, axis or `$each` binding shares a name), `_EXPR_SPLICE`, `_EACH_LIMIT` (`$each` cap). Details carry `template` + `variable`; `pulse errors lookup CODE` is authoritative.

## What render does NOT do

Render **never opens a cohort**: shape only; fields, types, operators, streamability are `Predict`'s job. Strict decode: an unknown key (examples `_meta` too) fails `_RENDER_INVALID` (`details.path`, `suggestion`).

## See

`template-substitution` (body syntax) · `tool-templates` · `tool-template-render` · `request-envelope` (body slot map) · `expression-language` (expr-lang over row fields).
