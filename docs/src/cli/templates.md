# `pulse templates`

**Audience:** operators who keep [request templates](../library/request-templating.md)
in a directory and want to list, check and render them from a shell.

`pulse templates` lists, prints and renders the request templates the
instance loaded at startup. The CLI reads them from `PULSE_TEMPLATES_DIR`
only: a list of directories separated by the OS path-list separator
(`:` on Unix, `;` on Windows), where the first directory wins a name
clash. There is no flag for the template root. Each leaf calls one
library method (`ListTemplates`, `GetTemplate`, `DescribeTemplate` or
`RenderTemplate`) and formats the result.

```bash
export PULSE_TEMPLATES_DIR=/srv/pulse/templates
pulse templates list
pulse templates get finance/revenue
pulse templates get finance/revenue --cohort sales.pulse
pulse templates render finance/revenue --vars '{"metric": "revenue", "bucket": 25}' > req.json
pulse api predict --request req.json
pulse api process --request req.json
```

A template's name is its path relative to its directory, minus `.json`:
`<dir>/finance/revenue.json` is `finance/revenue`.

## `pulse templates list`

Lists every template in name order. Each line has the name, the
`target` (the request root the template renders into) and the
description. The lines below it show the variable names, the source
file, every same-named file the entry shadows in a later directory, and
the fault of a broken file. A broken entry still served from its last
good parse keeps its target. An entry that never parsed shows `-`: it
cannot be fetched until its file is fixed.

With `--json`, `data` is the library's `[]TemplateSummary`: `name`,
`description`, `target`, `variables`, `path`, `shadows`, `broken` and
`error`. The value is `[]` when no template is configured.

## `pulse templates get NAME`

Prints the template as the library parsed it: `name`, `description`,
`target`, every variable declaration (`type`, `required`, `default`,
`values`, `items`, `description`) and the `body` with its markers
intact. With `--json` the same document is the envelope's `data`.

### `--cohort PATH`

Prints the library's `DescribeTemplate` result instead: the template's
`name`, `description`, `target`, the `cohort`, and every variable
declaration (no `body`). Each field variable (a `field`, or a `list` of
`field` items) gains `fields`: the cohort's fields it may name, in schema
order, narrowed by its `class` (`numeric`, `categorical`, `datetime`,
`set`), each `{name, type, class, dictionary}`. A categorical or set
field's dictionary is cut at 100 values (`truncated`, `total_entries`;
`pulse cohort inspect --full-dict` shows the rest). Only the cohort's
header and schema are read, never a record. The list is a convenience:
render still opens no cohort, and `pulse api predict` decides whether the
rendered request runs. A cohort that cannot be opened is
`SERVICE_RESOURCE`.

## `pulse templates render NAME --vars JSON|@FILE`

Renders the template with the given variable values and prints the
rendered request JSON. **Nothing runs and no cohort is opened**: render
checks only that the result decodes into the target's request shape.
Field names, types and operators are checked when you pass the output to
`pulse api predict` (a `request`, `composed`, `chain` or `facet` target),
then run it with the leaf for its target.

`--vars` is one JSON object keyed by variable name, or `@FILE` naming a
file that holds one. An omitted variable takes its declared default. An
integer keeps every digit: the value is never read as a float. Without
`--vars`, every variable takes its default.

The text output is the rendered JSON exactly as the library produced it
(`Rendered.JSON`, re-indented), so it can be saved as a request file. With
`--json`, `data` is `{name, target, rendered}`, the same object the
`pulse_template_render` MCP tool returns.

## Host paths

The CLI is the operator's view, so it keeps the host paths: `path`,
`shadows` and a fault's file. The MCP tools `pulse_templates` and
`pulse_template_render` read the same templates but return no host path
(see [Request templating](../library/request-templating.md#cli-and-mcp)).

## Exit codes / coded errors

Exit status: 0 on success, 1 on any coded error below (in the envelope's
`errors` under `--json`), 2 on a usage error. See [Exit
status](flags.md#exit-status).

| Code | Meaning |
|---|---|
| `PULSE_TEMPLATE_NOT_FOUND` | No template has that name (`get`, `render`) |
| `PULSE_TEMPLATE_INVALID` | The file never parsed; the details name it (`get`, `render`) |
| `DATA_FILE` | The template file cannot be read |
| `SERVICE_RESOURCE` / `ENCODING_INVALID` | `get --cohort`: the cohort cannot be opened, or its header or schema is malformed |
| `PULSE_TEMPLATE_VAR_MISSING` / `_VAR_UNKNOWN` / `_VAR_TYPE` / `_VAR_ENUM` | A `--vars` value is missing, undeclared, of the wrong JSON type, or not an enum member |
| `PULSE_TEMPLATE_UNRESOLVED` / `_RENDER_INVALID` / `_EACH_LIMIT` | The render cannot complete: a marker has no value, the body does not decode, or `$each` passes its cap |
| `CLI_INPUT` | `--vars` is not one JSON object, or its `@FILE` cannot be read; or the name is missing |

A malformed template file at startup fails every leaf that builds an
instance, naming the file: fix the file or remove it from
`PULSE_TEMPLATES_DIR`.
