```yaml
name: tool-templates
kind: tool
description: List the stored request templates, or get one template's variable declarations — the form a render call fills.
type: reference
applies_to: mcp
```

## When to use

CALL TO FIND A STORED REQUEST TEMPLATE AND THE VARIABLES IT TAKES.
A template is a request this deployment keeps ready, its shape fixed: you supply only variable values, so prefer a template whose description fits the question over hand-built JSON. List first, get the one you pick, then render it with `pulse_template_render`.

## Input

- `name` (optional) — absent: list every template. Present: get that one. A name is the template's path relative to its directory, minus `.json` (`finance/revenue`).
- `cohort` (optional, with `name`) — a `.pulse` path: binds each field variable to it (header only).

## Output

No envelope. List: `{templates: [...]}` in name order, `[]` when none are configured (never null, never an error). Each entry:

- `name`, `description`, `target` (`request`, `composed`, `chain`, `facet` or `sample`: the request root it renders).
- `variables` — declared names, author order.
- `shadow_count` — same-named templates a higher-precedence directory overrides (absent when 0).
- `broken` + `error` — the file stopped parsing. With a `target`, a get still serves its last good parse; with no `target` it never parsed and a get is `PULSE_TEMPLATE_INVALID`.

Get: `{template: {name, description, target, variables}}`, each variable its full declaration — `name`, `type` (`string`, `number`, `integer`, `boolean`, `field`, `enum`, `list`, `date`, `period`), `required`, `default`, `values` (enum members), `items` (list element type), `class`, `description`. The body is not returned; render to see the request. With `cohort`, each field variable gains `fields` [{name, type, class, dictionary}]: the fields its `class` admits, dictionaries capped at 100 (`truncated`).

## Gotchas

- No host path is ever returned: a file is named `<name>.json`, relative to its template directory.
- `required` with a `default` never goes missing. A variable with neither may be omitted: its guarded part of the body drops.
- `field` is a plain string to render (no cohort opened); `fields` is a hint, `pulse_predict` decides.
- `date` is `YYYY-MM-DD` only. `period` is an object with exactly one of `ranges` or `table`.
- An unknown name is `PULSE_TEMPLATE_NOT_FOUND`. Templates hot-reload: a file added after startup appears within about a second.

## See

- [`tool-template-render`](tool-template-render.md) — fill the variables and get the request JSON.
- [`request-templating`](request-templating.md) — the template document, variable types and lifecycle.
