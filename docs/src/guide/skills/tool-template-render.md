```yaml
name: tool-template-render
kind: tool
description: Render a stored request template with variable values into request JSON, strictly decoded against its target — never run.
type: reference
applies_to: mcp
```

## When to use

CALL TO TURN A STORED REQUEST TEMPLATE PLUS VARIABLE VALUES INTO REQUEST JSON.
After `pulse_templates` lists a template that fits and gets its variables. Render only fills values in: it never executes the request and never opens a cohort.

## Input

- `name` (required) — from `pulse_templates`.
- `vars` — an object of variable values keyed by variable name, each the JSON type its declaration says (`{"metric": "revenue", "bucket": 10, "segs": ["north"]}`). Omit a variable to take its default; omit `vars` when every variable has one.

## Output

No envelope: `{name, target, rendered}`. `rendered` is the substituted request JSON, exactly as rendered (integers keep every digit), already strictly decoded against `target`'s request shape. Next:

1. `pulse_predict` — a `request` body as is; a `composed`, `chain` or `facet` body under that root key. `sample` has no predict.
2. Run it with the tool that executes `target`.

## Gotchas

- Shape only: field names, types and operators are unchecked until predict. A `field` variable is a plain string.
- Caller faults: `PULSE_TEMPLATE_VAR_MISSING` (required, no default), `_VAR_UNKNOWN` (a key the template does not declare — never ignored), `_VAR_TYPE` (wrong JSON type; `integer` refuses `1.5`), `_VAR_ENUM` (not a member, case-sensitive).
- Template faults: `_UNRESOLVED` (a marker with nothing to fill it), `_RENDER_INVALID` (the body does not decode: `details.path`, `suggestion`), `_EACH_LIMIT`, `_INVALID` (the file never parsed; named `<name>.json`). `pulse_errors_lookup` explains each.
- Edit `rendered` freely before predict; it is a plain request.

## See

- [`tool-templates`](tool-templates.md) — list templates and read their variable declarations.
- [`template-substitution`](template-substitution.md) — how values fill `$var`, `{{}}`, `$when` and `$each`.
- [`tool-predict`](tool-predict.md) — validate the rendered request.
