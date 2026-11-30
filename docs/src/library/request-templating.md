# Request Templating

**Audience:** Go embedders and operators who want a request *shape*
fixed once — reviewed, stored, version-controlled — and callers who
supply only the parts that legitimately vary.

A **template** is a JSON document at rest that renders into a
**validated, typed Pulse request**. The analytical shape (which
aggregations, which groupers, which filters, which cohort) is
authored once; a caller passes a small map of variables and gets back
a `*types.Request` — or one of the four other request roots — ready
to hand to `Process`.

Rendering is **execution-free**. It never opens a cohort, never reads
a record, and never touches the filesystem beyond the template file
itself.

> **Not `expr-lang`.** Template variables and Pulse's expression
> runtime are different axes that happen to both use braces. `$var`,
> `{{name}}` and `$when` are *request-authoring* parameters,
> substituted **before** the JSON is decoded into a request.
> `ATTR_FORMULA` and `FILTER_EXPRESSION` are `expr-lang` expressions
> over *row fields*, evaluated **during** execution. A formula cannot
> see a template variable, and the renderer never splices text into
> an expression: a `{{name}}` inside an expression string is refused
> (`PULSE_TEMPLATE_EXPR_SPLICE`). A value reaches an expression as a
> request parameter — see
> [Request params are not template variables](#request-params-are-not-template-variables).

## Why the wrapper

A template file is not a bare request with holes punched in it. It is
an explicit four-part wrapper:

```json
{
  "name": "finance/revenue",
  "description": "Revenue bucketed by size, optionally segmented",
  "target": "request",
  "variables": [],
  "body": {}
}
```

| Key | Required | Why it exists |
|---|---|---|
| `target` | yes | Names the request root the rendered body strict-decodes into. It **cannot be inferred** — the five roots overlap enough in shape that guessing would silently pick the wrong one. |
| `variables` | no | Declares every parameter a caller may (or must) supply. Declaration-first is what lets a UI build a form, or an agent build a prompt, from the template alone — without rendering it first to discover what it wants. |
| `body` | yes | The parameterised request, markers still in place. Deliberately **not runnable as-is**: it becomes a request only once rendered. |
| `name` | no | Optional, and the file path is authoritative. A `name` that disagrees with the derived path name is rejected rather than silently renaming the author's template. |
| `description` | no | Human-facing prose, surfaced in listings. |

Unknown top-level keys are **rejected**, so a typo'd `"varaibles"`
fails instead of silently declaring zero variables.

`target` is one of five lowercase values, each selecting a public
request root:

| `target` | Decodes into | Execute with |
|---|---|---|
| `request` | `types.Request` | `Process`, `Predict`, `ProcessStream` |
| `composed` | `types.ComposedRequest` | `Compose`, `ComposeParallel` |
| `chain` | `types.ChainRequest` | `ProcessChain` |
| `facet` | `types.FacetRequest` | `FacetSchema` |
| `sample` | `types.SampleRequest` | `SampleWithRequest` |

## A worked example

Put this at `<root>/finance/revenue.json`, which names it
`finance/revenue`:

```json
{
  "target": "request",
  "variables": [
    {"name": "metric", "type": "field", "required": true},
    {"name": "bucket", "type": "integer", "default": 10},
    {"name": "segs", "type": "list", "items": "string"}
  ],
  "body": {
    "label": "total {{metric}}",
    "cohort": {"filename": "sales.pulse"},
    "aggregations": [
      {"type": "AGG_SUM", "field": {"$var": "metric"}}
    ],
    "groups": [
      {"type": "GROUP_RANGE", "field": {"$var": "metric"}, "interval": {"$var": "bucket"}},
      {"$when": "segs", "type": "GROUP_CATEGORY", "field": "region", "include": {"$var": "segs"}}
    ]
  }
}
```

Point an engine at the directory and render it:

```go
p, err := pulse.New(pulse.Options{
    DataDir:      "/var/data/pulse",
    TemplateDirs: []string{"/etc/pulse/templates"},
})
if err != nil {
    log.Fatal(err)
}

req, err := p.RenderTemplateRequest("finance/revenue", map[string]any{
    "metric": "revenue",
})
if err != nil {
    log.Fatal(err)
}

resp, err := p.Process(ctx, req)
```

The rendered request is:

```json cohort=orders
{
  "label": "total revenue",
  "cohort": {"filename": "sales.pulse"},
  "aggregations": [{"type": "AGG_SUM", "field": "revenue"}],
  "groups": [{"type": "GROUP_RANGE", "field": "revenue", "interval": 10}]
}
```

Three things happened. `metric` was substituted into both a string
(`"total {{metric}}"`) and a slot (`{"$var": "metric"}`). `bucket`
fell back to its declared default and spliced in as the **number**
`10`, not the string `"10"`. And the `segs`-guarded grouper — no
value supplied, no default — was dropped entirely, with the array
compacted so no `null` hole was left behind.

## Substitution — four forms, and nothing else

There is no expression language in a template body. A body is a
request with holes in it, not a program. The whole grammar is four
forms: slot markers, string sugar, `$when` guards and `$each` blocks.

### Slot markers — `{"$var": "name"}`

An object is a marker **if and only if** `$var` is its single key and
its value is a non-empty string. The whole object is replaced by the
resolved value, and the substitution is **type-preserving**:

```json
{"interval": {"$var": "bucket"}}
```

renders to `{"interval": 10}` — never `{"interval": "10"}`. This is
what lets a marker fill a numeric, boolean, array or object slot.

`{"$var": "x", "other": 1}` is not a marker; it is literal data and
passes through untouched. A lone `$var` whose value is *not* a
non-empty string is rejected at validation rather than passed through
as data.

Substituted values are spliced as data and are **not re-walked**. A
caller who supplies the literal string `"{{metric}}"` gets that string
verbatim in the rendered request, not a second round of interpolation.

### String sugar — `"{{name}}"`

Inside a **string value**, `{{name}}` interpolates the variable's
natural text: strings verbatim, numbers as their exact literal,
booleans as `true`/`false`, dates as their ISO string. Whitespace is
tolerated — `{{ name }}` works. `{{{{` is the escape for a literal
`{{`.

Two types have no natural text form: a `list` and a `period` inside a
string are `PULSE_TEMPLATE_VAR_TYPE`. Splice them with a marker
instead.

Object **keys** are not interpolated. `{{` appearing in a key is
rejected outright at validation, so this is never a silent no-op.

**Never inside an expression.** A `{{name}}` token inside an
expression-bearing string — a filterer's or an attribute's
`expression` (a `total()` argument included, and the filterers nested
in an attribute's `params`), a regression's `holdout`, an overlay's
`params.formula`, a feature's `params.fit_on`, a `WIN_FORMULA`
window's `params.expression`, an optimize bound, a
window's or an embedder extension's expression-capable param (the
manifest marks it `expression: true`), at any depth of any
target — is `PULSE_TEMPLATE_EXPR_SPLICE`, raised at declaration
validation, so the file fails at `pulse.New()`. Spliced text could
rewrite the expression's logic (`"wave == {{w}}"` with `w` =
`"1 || true"`). A `for_each` or `sweep` axis token there is refused the
same way: that expansion would splice the axis value's text just as the
renderer would splice a variable's (a request written without a
template is refused at expansion, `PULSE_FOR_EACH_EXPR_SPLICE` /
`PULSE_SWEEP_EXPR_SPLICE`). Two things stay legal there: a whole-value
`{"$var": "f"}` marker supplying the entire expression, and the `{{{{`
escape.

### Optional blocks — `{"$when": "name", ...}`

A block carrying `$when` survives if and only if the named variable
resolved. The `$when` key is stripped either way, so it never reaches
the decoder.

**`$when` is presence, not truthiness.** It drops only when the
variable was neither supplied nor defaulted. A caller who supplies
`""`, `[]`, `0`, or `false` has supplied a value, and the block
**stays** — a legitimate zero has to be templatable.

Guards evaluate **before** the walk descends, so an unresolved marker
inside a dropped block never raises. That ordering is the entire point
of the guard: it is how an author says "this slot is optional".

A dropped object is removed from its parent array with the slice
compacted (a `null` hole would decode to a nil operator slot), or its
key is removed from its parent object. `$when` on the root body is an
error.

A surviving *unguarded* marker naming a variable that resolved to
nothing is `PULSE_TEMPLATE_UNRESOLVED`. A marker never silently
vanishes — optionality is spelled `$when`, always.

### Repeated elements — `{"$each": "list", "as": "x", "body": ...}`

A `$each` block standing as an **array element** expands, at render
time, to one rendered copy of `body` per item of a `list` variable, in
list order. Inside `body`, the `as` name is bound to the current item:
`{"$var": "x"}` splices it type-preserving and `{{x}}` interpolates
its text, exactly as for a scalar variable.

```json
{
  "variables": [{"name": "metrics", "type": "list", "items": "field"}],
  "body": {
    "aggregations": [
      {"type": "AGG_COUNT", "label": "n"},
      {"$each": "metrics", "as": "m",
       "body": {"type": "AGG_SUM", "field": {"$var": "m"}, "label": "sum_{{m}}"}}
    ]
  }
}
```

Rendered with `{"metrics": ["spend", "reach"]}`, `aggregations` holds
three elements: the count, then `AGG_SUM` over `spend` and over
`reach`. Literal siblings keep their places, and several blocks may
share one array. It works in any array slot — `filterers`, `groups`,
`aggregations`, crosstab axes, a `FILTER_INCLUDE` `values` list —
because nothing downstream ever sees the block: the engine receives an
ordinary request.

The rules, shared by declaration validation and the render walk:

- **Array elements only.** `$each` is a reserved key: any object
  carrying it is a block, and a block anywhere else — an object value,
  the root body, another block's `body` — is `PULSE_TEMPLATE_INVALID`
  at `pulse.New()`. To fill a whole array, make the block its only
  element.
- **The block is closed.** It holds `$each`, `as`, `body` and an
  optional `$when`; any other key is `PULSE_TEMPLATE_INVALID`. `$each`
  names a declared `list` variable; `as` is a non-empty literal name;
  `body` is any JSON value except `null`.
- **Items are scalars.** A list's items are always scalars (lists do
  not nest), so an item is a string, number, boolean or date.
- **Empty is zero.** An empty list yields zero elements. An unresolved
  list is `PULSE_TEMPLATE_UNRESOLVED`, unless the block carries a
  `$when` — `{"$each": "metrics", "$when": "metrics", ...}` drops the
  whole expansion instead.
- **Guards inside work.** A `$when` inside `body` is evaluated per
  element; a dropped body contributes no element.
- **Names never collide.** An `as` name sharing its name with a
  declared variable, an enclosing `for_each` / `sweep` axis or an
  enclosing block's binding — or a `for_each` / `sweep` axis inside the
  body named like the binding — is `PULSE_TEMPLATE_AXIS_COLLISION`.
- **Never inside an expression.** A `{{x}}` binding token in an
  expression string is `PULSE_TEMPLATE_EXPR_SPLICE`, as a variable's
  is. A whole-value `{"$var": "x"}` marker may still supply the
  expression.
- **Capped.** One render expands at most 10,000 elements across all
  its blocks, a nested block counted once per outer item
  (`template.MaxEachElements`); past it, `PULSE_TEMPLATE_EACH_LIMIT`.
  Splicing a list whole with `{"$var": "list"}` is not capped.

Blocks nest: a block whose `body` holds an array with another block in
it expands as a cross product, outer item outermost.

**`$each` or `for_each`?** `$each` repeats at render time, in any
array, and the engine never sees it. `for_each` (below) is a request
feature that fans one window, feature, attribute, aggregation or matrix
item out over parameter axes after render, with `zip` / `product`
modes, and works in a request written without a template. Inside a
template, a list variable can feed a `for_each` axis's `values`
directly.

### Items that fan out — `for_each`

A window, feature, attribute, aggregation or matrix item may carry a
`for_each`, which fans
it out over parameter axes after the template renders, using the same
two placeholder spellings (`{{axis}}` in a non-expression string,
`{"$var": "axis"}` as a whole value inside `params`). The renderer recognises such an item
structurally — an object whose `for_each` lists `axes` with literal
`name`s — and leaves **that item's own axis placeholders untouched** for
the expansion. No escape is needed.

Template variables keep working everywhere else, including beside the
axis placeholders and inside the `for_each` value itself, so a template
variable can supply an axis's values:

```jsonc
{"target": "request",
 "variables": [{"name": "metric", "type": "field", "required": true},
               {"name": "decays", "type": "list", "items": "number", "required": true}],
 "body": {"cohort": {"filename": "media.pulse"},
  "windows": [{"type": "<smoothing window>", "field": {"$var": "metric"},
    "label": "{{metric}}_ad{{d}}", "order_by": [{"field": "week"}],
    "params": {"decay": {"$var": "decay"}},
    "for_each": {"axes": [{"name": "d", "values": [30, 50, 70]},
                          {"name": "decay", "values": {"$var": "decays"}}],
                 "mode": "zip"}}]}}
```

`{{metric}}` and both `{"$var": "metric"}` / `{"$var": "decays"}`
substitute at render; `{{d}}` and `{"$var": "decay"}` reach the
rendered request as written and resolve when the request runs or is
predicted.

Two rules keep this unambiguous, both checked at declaration time:

- An axis `name` must be **literal**. Written as `{{…}}` or as a
  `$var` marker it is `PULSE_TEMPLATE_INVALID` — the renderer has to
  know the axis names before any variable resolves.
- A template variable may not share a name with an axis of a
  `for_each` item in the body: inside that item the placeholder would
  mean two things. That is `PULSE_TEMPLATE_AXIS_COLLISION`; rename one
  of them.

An axis is scoped to its own item: the same `{{d}}` in a sibling item
without that `for_each` is an undeclared reference
(`PULSE_TEMPLATE_INVALID`), as is an axis placeholder inside the
`for_each` value.

### Compose sweeps — `sweep`

A `target: composed` body may carry a Compose `sweep`, whose `request`,
`overlays` and `label` use the same `{{axis}}` / `{"$var": "axis"}`
placeholders, substituted per slot when the sweep expands (never a
`{{axis}}` inside an expression: carry the value through the slot
request's `params`, `"params": {"x": {"$var": "x"}}`, read as
`params.x`). The same
structural rule applies one level down: an object whose `sweep` lists
`axes` with literal `name`s scopes those names over the sweep's
`request`, `overlays` and `label` — and nowhere else. The sweep's
`axes`, `mode` and `rank` render in the enclosing scope, so a template
variable can supply an axis's values:

```jsonc
{"target": "composed",
 "variables": [{"name": "metric", "type": "field", "required": true},
               {"name": "channels", "type": "list", "items": "string", "required": true}],
 "body": {"requests": [],
  "sweep": {"axes": [{"name": "ch", "values": {"$var": "channels"}},
                     {"name": "width", "values": [10, 20]}],
            "label": "{{ch}}_w{{width}}",
            "request": {"cohort": {"filename": "sales.pulse"},
              "aggregations": [{"type": "AGG_SUM", "field": {"$var": "metric"}}],
              "groups": [{"type": "GROUP_RANGE", "field": "{{ch}}_spend",
                          "interval": {"$var": "width"}}]}}}}
```

The literal-name and collision rules above hold for sweep axes too
(`PULSE_TEMPLATE_INVALID`, `PULSE_TEMPLATE_AXIS_COLLISION`), and an
axis placeholder outside the sweep's `request` / `overlays` / `label`
— in an explicit `requests` slot, or in `rank` — is an undeclared
reference.

## Variable types

| Type | Accepts | Extra declaration slot | Notes |
|---|---|---|---|
| `string` | any JSON string | — | |
| `number` | any JSON number | — | integral or fractional |
| `integer` | a JSON number with no fractional part | — | `1` and `1.0` qualify; `1.5` does not |
| `boolean` | a JSON bool | — | |
| `field` | a JSON string naming a cohort field | `class` (optional) | shape-identical to `string` at render; tells a form or an agent the value is a field name, and [`DescribeTemplate`](#describing-a-template-against-a-cohort) lists the cohort fields it may name |
| `enum` | a string in the declared set | `values` (required) | membership is exact and **case-sensitive** |
| `list` | a JSON array | `items` (required) | `items` must be a **scalar** type — lists do not nest |
| `date` | a string parsing as `YYYY-MM-DD` | — | a strict subset of `encoding.DateFormats`; `03/04/2024` is ambiguous and rejected |
| `period` | an object carrying exactly one of `ranges` or `table` | — | mirrors the `GROUP_DATE_RANGES` / `FILTER_DATE_RANGES` `Params` shape |

The scalar types — `string`, `number`, `integer`, `boolean`, `field`,
`date` — are the six legal `items` values. The three non-scalars are
excluded for distinct reasons: `list` would nest and a nested list has
no element-type slot to declare; `period` is a JSON object rather than
a scalar; `enum` is scalar on the wire but draws its membership set
from the variable-level `values` slot, which a list declaration cannot
express per-element unambiguously.

Every declaration also carries:

- **`required`** — the variable must resolve at render.
  `required` together with a `default` is legal and not a
  contradiction: the default resolves the variable, so a required
  variable carrying a default can never go missing.
- **`default`** — the value used when the caller supplies none, held
  as raw JSON so integer fidelity survives to the render walk. An
  explicit JSON `null` means "no default", identical to omitting it.
- **`description`** — optional prose, so a caller can build a form or
  a prompt from the declaration alone.

A `field` variable — or a `list` whose `items` is `field` — may also
declare **`class`**, narrowing the cohort fields
[`DescribeTemplate`](#describing-a-template-against-a-cohort) lists for
it: `numeric` (u4, u8, u16, u32, u64, f32, f64, decimal128),
`categorical` (categorical_u8 / _u16 / _u32), `datetime` (date,
datetime) or `set` (the set_* types). A `class` on any other variable,
or one outside those four, is `PULSE_TEMPLATE_INVALID` at load. Render
never checks it: render never opens a cohort.

```json
{"name": "metric", "type": "field", "class": "numeric", "required": true}
```

Unknown keys inside a `period` object, and inside each
`{label, start, end}` range, are rejected — a `"startt"` typo must not
silently become an open bound.

## Layered template directories

`Options.TemplateDirs []string` is the ordered list of directory
roots. When it is empty, `PULSE_TEMPLATES_DIR` applies instead, split
on `os.PathListSeparator` (`:` on Unix, `;` on Windows) — the same
PATH-style shape, so a deployment can layer a site-override directory
ahead of a shipped default without a second variable. The
programmatic option wins outright: when `TemplateDirs` is non-empty
the environment is never consulted.

Every `*.json` file beneath a root is a template. Its **name** is its
path relative to **its own root**, minus the `.json` extension,
forward-slash separated regardless of host OS:

```text
/etc/pulse/templates/finance/revenue.json   →   finance/revenue
```

Subdirectories namespace for free, and the root's own location never
leaks into the name.

**Roots are a precedence list and the first root wins.** The same name
under a later root is *shadowed*, not rejected — that is what makes an
override layer possible. The losing entries are not discarded: their
source paths are recorded on the winner's `TemplateSummary.Shadows`, so "why
is my override not taking effect?" is answerable from
`ListTemplates()` alone. A shadowed entry deliberately gets no summary
of its own; a listing whose entries cannot all be fetched would be a
trap.

Root edge cases:

| Root | Behaviour |
|---|---|
| blank / whitespace-only | **skipped** — an empty element in a PATH-style list is not a fault |
| does not exist | **skipped** — an absent optional override layer is not a fault |
| exists but is a **regular file** | **error**, naming the path — a root pointed at a file is a genuine misconfiguration |
| exists and is a directory | walked |

A file whose derived name would be empty (`.json`, `finance/.json`) is
an error naming the path at startup, not a silent skip.

Pulse's own `*.json` sidecars — a managed import's `.meta.json`, an SPSS
`.spss.json`, an index manifest `.indexes.json`, a saved
`.pulse-model.json` / `.pulse-population.json` / `.pulse-sem.json` — are
skipped unread, as the label-, lookup- and range-table loaders skip
them, so a template root that is also a data directory neither fails
`pulse.New` nor lists a sidecar as a broken template. Any other
malformed `*.json` still fails.

A document fault raised while loading a file names the file in
`details.file`. Its `details.path` is where in the document the fault
sits when the fault has a location (a `PULSE_TEMPLATE_EXPR_SPLICE` slot,
an undeclared marker's `body.…` path), else the file again.

**Filesystem faults use `DATA_FILE`**, not the `PULSE_TEMPLATE_*`
family. That split is deliberate: `PULSE_TEMPLATE_*` describes a fault
in a *document* or a *render*, while an unreadable directory, an
unreadable file, or a root that is a regular file is an ordinary
filesystem problem and reads better under the code every other
filesystem fault in Pulse uses.

Template roots are paths on the instance filesystem when
`Options.FS` is set: an embedder on an in-memory `afero.Fs` writes its
templates there and the store walks, stats and reads them through it.
Without `Options.FS` the roots are host paths (absolute, or relative to
the working directory) read from the OS filesystem, independent of
`DataDir` — what the CLI and the MCP server use.

## The hot-reload lifecycle

Templates reload without a restart. A lookup whose cached snapshot is
more than one second old (a fixed interval, not an option) re-walks the
roots first. A file dropped into a scanned directory becomes
renderable, a changed file starts serving its new content, and a
deleted one stops resolving.

A rescan is a directory walk plus one stat per candidate. A file whose
size *and* modification time both match the copy already parsed is
carried over rather than re-read, so rescanning an unchanged directory
costs syscalls and no JSON parsing.

`ReloadTemplates()` forces that walk immediately. It is an escape
hatch, not the mechanism — reach for it when you need determinism
rather than eventual visibility: a deployment step that writes a
template and must render it on the next line, or a test that would
otherwise have to sleep.

### What a malformed file does depends on when it breaks

This is the load-bearing policy, and the phase split is intentional:

| Phase | A malformed template file | Why |
|---|---|---|
| At `pulse.New()` | **hard-fails startup**, naming the offending path | At boot, a broken document is a deploy error the operator must see immediately. |
| After startup, parsed successfully before | **keeps serving its last-good parse**; marked `Broken` in `ListTemplates()` with the fault in `Error` | A partially-written file is the *normal transient state* when a human edits in place. Killing the catalog over a half-finished save is worse than briefly-stale content. |
| After startup, never parsed successfully | Listed with `Broken: true` and an **empty `Target`**; `GetTemplate` / `RenderTemplate` return `PULSE_TEMPLATE_INVALID` naming the path | There is no last-good copy to fall back to. The entry is listed to be **seen**, not fetched. |

Two consequences follow, and both are deliberate:

**`ReloadTemplates()` returns `nil` for a broken file.** An error there
would tell a caller its whole catalog failed over one half-written
editor save, masking every otherwise-healthy template. Brokenness is
observable through the listing, not through the reload return value.
An unreadable file degrades the same way — it is also one file.

**A root that is not a directory is still a hard error from
`ReloadTemplates()`.** That is a misconfiguration rather than a
transient edit, so it must not be swallowed. A failed walk leaves the
previously loaded templates entirely in place.

Repairing a file clears its broken state on the next rescan.
`TemplateSummary.Broken` and `TemplateSummary.Error` are both
`omitempty`, so a healthy entry carries neither key.

One scoping note: a broken file in a *lower-precedence* root that is
shadowed by a healthy override is tracked internally but not surfaced
in `ListTemplates()`. The entry an operator can actually reach is
fine.

## The facade

Six methods, all on `*pulse.Pulse`:

```go
summaries := p.ListTemplates()                        // []pulse.TemplateSummary
tmpl, err := p.GetTemplate("finance/revenue")         // *pulse.Template
desc, err := p.DescribeTemplate(ctx, "finance/revenue", "sales.pulse") // *pulse.TemplateDescription
rendered, err := p.RenderTemplate(name, vars)         // *pulse.RenderedTemplate — all five targets
req, err := p.RenderTemplateRequest(name, vars)       // *types.Request — the 95% path
err = p.ReloadTemplates()                             // force a rescan now
```

`ListTemplates` is sorted by name and always returns a **non-nil**
slice (possibly empty) so it marshals as `[]` rather than `null`. An
engine with no template directories configured lists nothing; that is
an ordinary deployment, not a fault, though the other three lookup
methods will answer `PULSE_TEMPLATE_NOT_FOUND`.

`RenderTemplate` is the general form. Exactly one of the
`RenderedTemplate`'s typed pointers is populated, selected by its
`Target`: read that pointer (or `Typed()`) and hand it to the matching
execution method. Every target and variable type has a root constant, so switch
on them directly: `pulse.TemplateTargetRequest`, `TemplateTargetComposed`,
`TemplateTargetChain`, `TemplateTargetFacet`, `TemplateTargetSample` for
`Template.Target` / `TemplateSummary.Target` / `RenderedTemplate.Target`, and
`pulse.TemplateVarString` … `TemplateVarPeriod` (one per variable type)
for `TemplateVariable.Type` / `Items`. `RenderTemplateRequest` is the
only per-target shortcut.

`RenderedTemplate.JSON` is the rendered body before decode, retained alongside
the typed value on purpose. **Re-marshaling the typed request would
not reproduce it** — every request struct is dense with `omitempty`,
so any slot that rendered to an explicit zero would silently vanish
from a round trip. If you echo, log, or diff a render, use
`RenderedTemplate.JSON`.

The returned template from `GetTemplate` is the engine's own copy and
must be treated as read-only. Rendering never mutates it.

### Describing a template against a cohort

`DescribeTemplate(ctx, name, cohort)` returns a `TemplateDescription`:
the template's name, description, target and every variable declaration
(`TemplateVariableDescription`, the same keys as a `TemplateVariable`).
With a non-empty `cohort` it echoes the cohort and binds each field
variable (a `field`, or a `list` of `field` items) to it: `fields` lists
the cohort's fields in schema order — all of them, or only those of the
variable's `class` — as `TemplateFieldOption{name, type, class,
dictionary}`. A categorical or set field carries its dictionary values,
cut at `pulse.TemplateDictionaryLimit` (100, inspect's default) with
`truncated` and `total_entries`; `pulse cohort inspect --full-dict` lists
the rest. `fields` is absent when no field of the class exists. An empty
`cohort` describes the declarations alone.

```go
desc, err := p.DescribeTemplate(ctx, "finance/revenue", "sales.pulse")
for _, v := range desc.Variables {
    for _, f := range v.Fields { // empty unless v names fields
        fmt.Println(v.Name, f.Name, f.Type)
    }
}
```

It reads the cohort's header and schema only — never a record — as
`Inspect` does: a shard archive by random access, an
`archive.pulse#shard.pulse` anchor through its one entry. It is a
convenience for building a form or a prompt, not a check: `RenderTemplate`
still never opens a cohort, and `Predict` stays the authority on whether
the rendered request runs.

Under a [feature profile](feature-profiles.md), the template's and each
variable's description lose every sentence naming a hidden feature, and
an enum value (or a string default) that is a hidden operator, tool or
slot name is dropped — a hidden name is described as one that was never
registered. Cohort fields are listed as `Inspect` lists them: a profile
hides features, never a cohort's columns.

Errors: `PULSE_TEMPLATE_NOT_FOUND` / `PULSE_TEMPLATE_INVALID` as
`GetTemplate` (checked before the cohort is opened), `SERVICE_RESOURCE`
for a cohort that cannot be opened, `ENCODING_INVALID` for a malformed
header or schema.

## The error family

The `PULSE_TEMPLATE_*` codes below. Every one carries the template
name under the `template` detail key; the variable-scoped members also
carry `variable`. `pulse errors lookup <CODE>` is authoritative for
the message and fixups.

The organising rule is **provenance, not detection time**:

- A bad **declared default** is an *author* error →
  `PULSE_TEMPLATE_INVALID`, always. Default checking is fully semantic
  at declaration time — enum membership, date parseability, the
  `period` ranges-XOR-table rule — which is what keeps the
  fail-fast-at-`pulse.New()` promise real. A template with an
  unparseable date default must not lie in wait until someone renders
  it.
- A bad **caller-supplied value** is a *caller* error →
  `PULSE_TEMPLATE_VAR_TYPE` / `PULSE_TEMPLATE_VAR_ENUM`.

The same split governs variable *names*. A `$var`, `{{name}}` or
`$when` naming an **undeclared** variable is an author error caught at
validation time — a typo'd `{"$var": "metrc"}` fails at `pulse.New()`,
not on first render. A **declared but unresolved** reference is a
render-time `PULSE_TEMPLATE_UNRESOLVED`.

| Code | Raised when | What the author or caller should do |
|---|---|---|
| `PULSE_TEMPLATE_NOT_FOUND` | the requested name is not registered — including every name on an engine with no template directories | Check the derived name (path relative to its own root, minus `.json`); check the roots are configured and reachable. |
| `PULSE_TEMPLATE_INVALID` | a document failed declaration validation: malformed JSON, unknown wrapper key, non-object body, duplicate variable name, uninterpretable declaration, bad declared default, marker naming an undeclared variable, a malformed or misplaced `$each` block, or `name` disagreeing with the path | Fix the document. This is always an **author** fault, and at startup it is fatal. |
| `PULSE_TEMPLATE_TARGET_UNKNOWN` | `target` is absent or not one of the five roots | Set `target` to one of the lowercase wire spellings (`request`, `composed`, `chain`, `facet`, `sample`). |
| `PULSE_TEMPLATE_TARGET_MISMATCH` | `RenderTemplateRequest` is called on a template declaring some other (perfectly valid) target | The template is fine; the *method* is the mismatch: call `RenderTemplate` and read the pointer named in the message. Details carry `target` and `expected_target`. |
| `PULSE_TEMPLATE_VAR_MISSING` | a `required` variable resolved to nothing — no supplied value, no default | Supply the variable, or give the declaration a default. |
| `PULSE_TEMPLATE_VAR_UNKNOWN` | the caller supplied a variable the template does not declare | Fix the caller's key. Unknown variables are **rejected, never ignored** — silently dropping one produces a request that looks parameterised but is not. |
| `PULSE_TEMPLATE_VAR_TYPE` | a supplied value does not match the declared type — including a `list` or `period` used inside a `{{}}` string, which has no text form | Correct the supplied JSON type, or splice with a `{"$var": ...}` marker instead of string sugar. |
| `PULSE_TEMPLATE_VAR_ENUM` | a supplied value is not a member of an `enum`'s `values` set | Membership is exact and case-sensitive; the details carry the permitted set. |
| `PULSE_TEMPLATE_UNRESOLVED` | an unguarded marker survived substitution — declared, but nothing resolved | Supply the variable, give it a default, or wrap the block in `$when`. Rendering hard-fails rather than emit a request carrying a literal marker string. |
| `PULSE_TEMPLATE_RENDER_INVALID` | substitution succeeded but the rendered JSON failed **strict decode** into the target request type | Usually an unknown field, or a substituted value landing in a slot whose type it does not fit. |
| `PULSE_TEMPLATE_AXIS_COLLISION` | a declared variable shares its name with an axis of a `for_each` item or a `sweep` in the body, or a `$each` binding shares its name with a declared variable, an axis or another binding in scope | Rename one of the two. An **author** fault, raised at declaration validation like `PULSE_TEMPLATE_INVALID`. |
| `PULSE_TEMPLATE_EXPR_SPLICE` | a `{{name}}` token — a variable's, a `for_each` / `sweep` axis's, or a `$each` binding's — sits inside an expression string (`expression`, `holdout`, an overlay's `params.formula`, a feature's `params.fit_on`, an expression-capable param) | Pass the value as a request parameter — `"params": {"x": {"$var": "x"}}` and `params.x` in the expression — or supply the whole expression with a `{"$var": ...}` marker. An **author** fault, raised at declaration validation. |
| `PULSE_TEMPLATE_EACH_LIMIT` | one render's `$each` blocks would expand to more than 10,000 elements (nested blocks counted per outer item) | Supply a shorter list, or stop nesting blocks into a cross product. Details carry `limit` and `elements`. |

Every JSON request Pulse decodes is strict; a template keeps its own
code. An unknown key fails `PULSE_TEMPLATE_RENDER_INVALID` with
`details.field` (the key), `details.path` (its location in the rendered
body, e.g. `requests[1].sort[0].feild`), `details.valid_keys` (that
object's keys) and, when one is close, `details.suggestion`. Unlike a
request file, a rendered body does not tolerate an `internal/examples/`
`_meta` block: a body copied out of an example **with its `_meta` block
still attached** fails, and the message calls that case out explicitly.

## What rendering does not do

**Render never opens a cohort.** A template that renders is well-formed
against the request *shape* — nothing more. Field existence, type
compatibility, operator applicability and streamability are all
[`Predict`](../cli/api-predict.md)'s job, and stay there. A render
that succeeds and a `Predict` that fails is the expected division of
labour, not a bug. Reading a cohort's fields to fill a form is the
separate
[`DescribeTemplate`](#describing-a-template-against-a-cohort), which
leaves render unchanged.

The one engine fact render does consult is the **feature profile**. On
an engine whose profile hides a request slot (`crosstab`, `joins`,
`overlays` — see [Feature profiles](feature-profiles.md)), a rendered
body that sets it fails `PULSE_TEMPLATE_RENDER_INVALID` exactly as a
misspelled key would: same message, same `{template, target, field}`
details, at the same point in the body, even when the slot's value is
empty. An operator *name* is not a slot — a template naming a hidden
operator renders, and fails at execution just as one naming an operator
that never existed.

## CLI and MCP

The same templates are reachable without writing Go. Both surfaces are
thin layers over `ListTemplates`, `GetTemplate`, `DescribeTemplate` and `RenderTemplate`,
and both read the templates the instance loaded at startup — from
`PULSE_TEMPLATES_DIR` (the CLI and `pulse mcp`) or `Options.TemplateDirs`
(an embedder's `mcpserve` instance). Neither adds a flag or option for
the template root.

| Surface | List | Get one | Render |
|---|---|---|---|
| CLI ([`pulse templates`](../cli/templates.md)) | `pulse templates list` | `pulse templates get NAME` | `pulse templates render NAME --vars JSON\|@FILE` |
| MCP | `pulse_templates` | `pulse_templates` with `name` | `pulse_template_render` |
| Bound to a cohort | — | CLI `pulse templates get NAME --cohort PATH`; MCP `pulse_templates` with `name` and `cohort` | — |

Render on either surface returns `Rendered.JSON` as is and **never runs
the request**: hand the output to predict, then to the leaf or tool that
runs its target.

The two differ in what they reveal about the host. The CLI is the
operator's view and keeps everything: a listing's `path` and `shadows`,
a fault's file. The MCP tools serve an agent and return **no host
path**:

- a listing entry drops `path`, reports `shadow_count` (how many
  same-named templates it overrides) instead of `shadows`, and names a
  broken file in `error` as `<name>.json`, relative to its template
  directory;
- a get returns the template's name, description, target and full
  variable declarations — not its body — through `DescribeTemplate`
  (so scrubbed for the instance's feature profile); with `cohort` it
  adds `cohort` and each field variable's `fields`;
- a coded error (`PULSE_TEMPLATE_INVALID` for a file that never parsed,
  `DATA_FILE` for an unreadable one) carries the same `<name>.json` in
  its message and in `details.file` / `details.path`.

Both MCP tools belong to `capability:templates`: a
[feature profile](feature-profiles.md) without it mounts neither.

## Request params are not template variables

A rendered request can carry `"params": {...}`, the request's own
constants. An expression reads one as `params.<name>` (`wave ==
params.from_wave`) instead of having the value spliced into the
expression text. A number, string, bool or one-kind list; read-only; the top-level
`params` of a Compose batch or a chain merges into every sub-request.
Contract: [Request params](../contract/payload-schema.md#request-params);
skill `skills/request-params.md`.

The two compose, and that is the boundary: **params carry values into
expressions; templates never splice text into them.** A template fills
the request's `params` with a type-preserving marker and the
expression reads the parameter:

```json
{"target": "request",
 "variables": [{"name": "from_wave", "type": "number", "required": true}],
 "body": {"cohort": {"filename": "panel.pulse"},
  "params": {"from_wave": {"$var": "from_wave"}},
  "filterers": [{"type": "FILTER_EXPRESSION", "expression": "wave == params.from_wave"}],
  "aggregations": [{"type": "AGG_COUNT", "field": "amount", "label": "n"}]}}
```

Rendered with `from_wave` = `7`, the request's `params` carries the
number `7` (never `"7"`, and an integer beyond 2^53 keeps every
digit); the expression text is untouched. Writing
`"wave == {{from_wave}}"` instead is `PULSE_TEMPLATE_EXPR_SPLICE`.

## A stored reshape recipe

A reshape of a cohort ([`output`](materialize.md#shaping-the-output-the-output-slot):
pick, rename, retype, recode, bucket, shard) is a request like any other, so
it can be authored once and re-run over each new cohort with the cohort as a
variable:

```json
{"target": "request",
 "variables": [{"name": "cohort", "type": "string", "required": true}],
 "body": {"cohort": {"filename": {"$var": "cohort"}},
  "output": {"columns": [
    {"from": "id", "as": "key"},
    {"from": "region"},
    {"from": "spend", "as": "spend_band", "bucket": {"ranges": [
      {"label": "low", "end": 15}, {"label": "high", "start": 15}]}}],
   "elide_constants": true}}}
```

Render it per cohort, validate with `PredictMaterialize`, write with
`Materialize`:

```go
req, err := p.RenderTemplateRequest("reshape/handoff", map[string]any{"cohort": "wave2.pulse"})
env, err := p.PredictMaterialize(ctx, req)
res, err := p.Materialize(ctx, req, "wave2_handoff.pulse", pulse.MaterializeOptions{})
```

`output` is **materialize-only**: handing the rendered request to `Process`
(or any other operation) is `PULSE_MATERIALIZE_OUTPUT_ONLY`. Render still
opens no cohort; a column the new cohort lacks, or a `recode` label its
dictionary no longer holds, surfaces at `PredictMaterialize`, before anything
is written. See [Materializing Derived Columns](materialize.md).

## See also

- [`pulse.New` & Options](options.md) — the rest of the construction
  surface.
- [Go API Overview](overview.md) — the facade methods a rendered
  request is handed to.
- [`pulse api predict`](../cli/api-predict.md) — the cohort-aware
  validation a render deliberately leaves undone.
- `skills/request-templating.md` — the dense, agent-facing version of
  this chapter, reachable at runtime through the MCP skill tools and `pulse skills show`.
