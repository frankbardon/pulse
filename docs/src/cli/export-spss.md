# pulse export spss

**Audience:** CLI users writing a `.pulse` cohort back out as an IBM SPSS
Statistics system file (`.sav`). Defined in
[`internal/cli/export.go`](https://github.com/frankbardon/pulse/blob/main/internal/cli/export.go);
the adapter is
[`internal/io/spss/`](https://github.com/frankbardon/pulse/tree/main/internal/io/spss).

This is the write half. [`pulse import spss`](import-spss.md) is the read
half, and the two are designed as one round trip: an import writes a
metadata sidecar carrying every dictionary element the `.pulse` byte
format has no slot for, and this leaf reads it back to reproduce the
source dictionary rather than inventing one.

> **All three data encodings are written.** Bytecode by default; ZSAV
> (zlib blocks, magic `$FL3`) when the output path ends in `.zsav` or
> `--compression zsav` asks for it; uncompressed with `--compression none`
> (or `--uncompressed`). See `--compression` under [Flags](#flags).

> **`--include` is refused, not ignored.** The `.sav` writer encodes
> from the cohort's raw storage, not from the rendered row stream it
> transforms. See [What this leaf refuses](#what-this-leaf-refuses). A
> non-UTC `--tz` writes the local wall clock — see [Time
> zones](#time-zones). `--labels` is not a row rewrite
> here: it becomes `.sav` value labels — see [Value labels](#value-labels).

> **Illegal variable names stop the export by default.** `--sanitize-names`
> is the opt-in escape hatch. See [The name boundary](#the-name-boundary).

## Synopsis

```
pulse export spss --input PATH.pulse --output PATH.sav|PATH.zsav
                  [--ignore-sidecar] [--compression none|bytecode|zsav]
                  [--uncompressed]
                  [--charset NAME] [--sanitize-names] [--strict]
                  [--labels FIELD=TABLE[:replace|augment] ...] [--json]
pulse export predict --input PATH.pulse --format spss
                     [--ignore-sidecar] [--compression none|bytecode|zsav]
                     [--uncompressed]
                     [--charset NAME] [--sanitize-names]
                     [--labels FIELD=TABLE[:replace|augment] ...] [--json]
pulse convert PATH.pulse OUT.sav
pulse convert PATH.csv  OUT.sav
pulse convert PATH.zsav OUT.zsav
```

`pulse convert` reaches the same writer and detects the format from the
`.sav` / `.zsav` extension.

## A worked export

```bash
pulse export spss --input survey.pulse --output survey.sav
```

```
Exported 2 rows to survey.sav
```

A cohort with **no SPSS provenance** warns instead, because the dictionary
it gets is a reconstruction rather than a reproduction:

```bash
pulse export spss --input d.pulse --output out.sav
```

```
Exported 2 rows to out.sav
Warning [PULSE_SPSS_SIDECAR_ABSENT]: spss: no metadata sidecar found at
d.pulse.spss.json; the export will synthesise a default SPSS dictionary
from the .pulse schema alone, so value labels, measure levels, print
formats and missing-value specifications will not be restated. This is the
normal state for a cohort that was never SPSS-derived
```

This is the correct state for a cohort produced by `pulse synth` or
imported from CSV. It is a warning and not an error precisely because
nothing was lost — there was never any source metadata to lose.

With `--json`, the same run emits the standard envelope. Note that the
encode-side diagnostics appear **twice**: once on `data.target_warnings`,
which is the adapter's own report slot, and once on the envelope's
top-level `warnings` array, which is where a generic client should read
them:

```json
{
  "format_version": "1.1",
  "data": {
    "rows_exported": 2,
    "target_warnings": [
      {
        "code": "PULSE_SPSS_SIDECAR_ABSENT",
        "message": "spss: no metadata sidecar found at d.pulse.spss.json; ...",
        "details": {
          "cohort": "d.pulse",
          "sidecar": "d.pulse.spss.json"
        }
      }
    ]
  },
  "errors": [],
  "warnings": [
    {
      "code": "PULSE_SPSS_SIDECAR_ABSENT",
      "message": "spss: no metadata sidecar found at d.pulse.spss.json; ...",
      "details": {
        "cohort": "d.pulse",
        "sidecar": "d.pulse.spss.json"
      }
    }
  ]
}
```

`data` speaks snake_case like every import, export, convert and shard
report: empty warning lists are omitted, and each entry is the standard
`{code, message, details}` shape of the envelope's `errors` /
`warnings`.

`pulse export predict --format spss` runs the same checks without
writing — see [Checking first](#checking-first-pulse-export-predict---format-spss).

## The metadata sidecar: absent, stale, ignored

The writer's first act is loading the sidecar (`LoadSidecar` in `internal/io/spss`) against
`<cohort>.pulse.spss.json`. Four outcomes, and the split between them is
the single most load-bearing design decision on this page:

| State | Verdict | Code | What the export does |
|---|---|---|---|
| No sidecar file | **warning** | `PULSE_SPSS_SIDECAR_ABSENT` | synthesises a default dictionary from the `.pulse` schema |
| Cohort size moved since the sidecar was written, or its mtime moved and its content hash differs | **error** | `PULSE_SPSS_SIDECAR_STALE` | nothing — the export stops |
| Not JSON / foreign `kind` / unknown `format_version` / bad digest | **error** | `PULSE_SPSS_SIDECAR_INVALID` | nothing — the export stops |
| `--ignore-sidecar` given, file present or not | **warning** | `PULSE_SPSS_SIDECAR_IGNORED` | synthesises a default dictionary |

**Absent is benign; stale is the dangerous one.** An absent sidecar means
the cohort never had source metadata, so nothing is being discarded. A
stale sidecar is the highest-fidelity-risk state available: the dictionary
is complete and plausible, so applying it to changed data yields a `.sav`
in which `IF q1 EQ 5` addresses a category that has since moved. It looks
authoritative, it is wrong, and no downstream reader can tell. So the
refusal returns **no resolution object at all** — there is no shape in
which a caller ends up holding the stale document and writing it by
accident.

The staleness check is the rule `PULSE_INDEX_STALE` uses. A size and
modification time that both still match are fresh, without hashing. A
changed size is stale, without hashing. A modification time that moved
while the size held escalates to the cohort's SHA-256: unchanged content
(a `touch`, a copy, a restore, an object store's whole-second timestamp)
keeps the sidecar, changed content is stale. The residual gap is the
index's too: an in-place edit that preserves both size and mtime is not
caught. `Document.VerifyDigest` always recomputes the full SHA-256 for a
verify-style pass.

**No option applies a stale dictionary.** The choice is always recorded
metadata or a synthesised default — never fresh-or-stale.

## Flags

Five flags, each exactly one field of `io.SPSSWriterOptions` (`io.WriterOptions.SPSS`).
`--ignore-sidecar`, `--compression`, `--uncompressed` and `--sanitize-names` are also on
`pulse convert` / `convert predict`; `--charset` on `convert` names the
*source* charset, so the write charset is settable only on this leaf.
A sixth, `--strict`, sets `ExportJob.Strict`: see
`PULSE_SPSS_INTEGER_INEXACT` under the write-side diagnostics below.

### `--ignore-sidecar`

Do not read the metadata sidecar; synthesise the dictionary from the
`.pulse` schema alone.

It suppresses the **read**, not merely the staleness verdict. A healthy
sidecar is ignored too, so the flag's effect never flips with an mtime,
and an unreadable one cannot block you. The resulting
`PULSE_SPSS_SIDECAR_IGNORED` warning deliberately cannot say which refusal
(if any) it silenced — nothing on that path read the file.

> **It cannot round-trip a cohort whose derived `set_*` column is still
> present.** That column's dictionary entries *are* its constituents'
> field names, so with the derived registry suppressed, synthesis mints
> indicator variables `Q1A` / `Q1B` beside the real `Q1A` / `Q1B` and
> stops on `PULSE_SPSS_NAME_COLLISION`. Export *without* the flag so the
> registry folds the column away.

### `--compression none|bytecode|zsav`

The data-section encoding (`io.SPSSWriterOptions.Compression`:
`SPSSCompressionNone` / `SPSSCompressionBytecode` / `SPSSCompressionZSAV`).
All three carry identical case data — a file written each way re-imports
to the same cohort.

| Value | Header flag | Magic | What it is |
|---|---|---|---|
| `none` | 0 | `$FL2` | flat 8-byte elements; a readable hex dump |
| `bytecode` | 1 | `$FL2` | SPSS's own `SAVE` default; small whole numbers cost one byte |
| `zsav` | 2 | `$FL3` | the bytecode stream cut into 0x3ff000-byte blocks, each deflated (level 6) as an independent zlib stream behind a `ZHEADER` / `ZTRAILER` index — what SPSS 21+ writes into a `.zsav` |

**Precedence, first match wins:** an explicit `--compression`; then
`--uncompressed` (`none`); then a `.zsav` output extension (case-folded),
which selects `zsav`; otherwise `bytecode`. So `-o survey.zsav` alone
writes a ZSAV, and `--compression bytecode -o survey.zsav` writes a `$FL2`
file under that name — readers open a `.sav` by its magic, not its
extension. The same rule applies to `pulse convert`: `convert survey.zsav
out.zsav` writes ZSAV, `convert survey.zsav out.sav` writes bytecode. Any
other value is `PULSE_SPSS_COMPRESSION_INVALID`, refused before anything
is written (and by `export predict` alike).

The compressed bytes are not a stable artefact: the deflate level and the
block size are pinned, but the Go toolchain's DEFLATE output may change
between releases. The case data never does.

### `--uncompressed`

Write flat 8-byte data elements instead of SPSS's bytecode compression —
the older alias for `--compression none`. An explicit `--compression`
wins over it when both are given.

The two are losslessly equivalent, so this trades file size for a readable
hex dump. Bytecode is the default because it is what SPSS's own `SAVE`
writes.

### `--charset NAME`

The charset the emitted file is written in **and declares**.

Default: whatever the source declared, in the source's own spelling — a
cohort imported from a `cp1252` file goes back out as `cp1252` bytes under
a `cp1252` record `7/20`. A cohort with no SPSS provenance defaults to
UTF-8. Set it when the cohort now holds text the source's codepage cannot
express, which is otherwise `PULSE_SPSS_CHARSET_UNENCODABLE`.

`io.SPSSReaderOptions{Charset}` on the read side changes *decoding* only and is
deliberately not consulted here.

### `--sanitize-names`

Rewrite cohort field names a `.sav` cannot carry, instead of refusing.

See below — the refusal is the default on purpose.

## The name boundary

A `.pulse` field name is any UTF-8 string. An SPSS variable name is at
most 64 bytes, opens with a letter, and is unique **without regard to
case**. All three ways an illegal name fails are quiet — records `7/13`,
`7/7` and the case-fold rule each produce a well-formed file that says
something other than what was meant — so the export refuses instead:

```bash
pulse convert bad.csv bad.sav
```

```
error: PULSE_SPSS_NAME_INVALID: spss: "household income (gross)" is not a
name a .sav can carry as a variable: it contains ' ' at byte 9; an SPSS
name may carry only letters, digits and '.', '_', '$', '#', '@'
```

```bash
pulse convert bad.csv bad2.sav --sanitize-names
```

```
Converted 1 rows: bad.csv -> bad2.sav
Warning [PULSE_SPSS_SIDECAR_ABSENT]: spss: no metadata sidecar found at
converted-rows.pulse.spss.json; ...
Warning [PULSE_SPSS_NAME_SANITIZED]: spss: --sanitize-names rewrote 2
name(s) that a .sav cannot carry: "household income (gross)" ->
"household_income__gross_", "2024 total" -> "V2024_total". The full list
is under "renames"; the emitted variables carry the rewritten names.
```

The rewrite is deterministic and collision-safe — against other renames
**and** against names that were already legal, which never move. The prose
caps the list at three; the `renames` detail never truncates. A leading
digit is prefixed rather than dropped (`2024 total` → `V2024_total`),
because dropping it would collide `2024 total` with `total`.

Note the sidecar path in that transcript: a `convert` from a text source
builds an intermediate cohort named `converted-rows.pulse`, so the absent
sidecar it reports is that intermediate's, not any file on disk.

`--sanitize-names` is **inert on the sidecar path**: those names came from
SPSS and are already legal by construction. It exists for the synthesised
path, where a CSV header's spaces and brackets are perfectly ordinary.

## Derived columns are export-transparent

An SPSS import can produce a cohort **wider** than the source dictionary:
a `<var>_missing` reason sibling per numeric variable declaring
user-missing values, and one `set_*` bitmask per multiple-dichotomy
response set. Both are additive by design.

On the way out they are **consumed, never emitted**. An emitted `.sav`
carries exactly the source's own variables and no `_missing` or `set_*`
artefacts. The fold reads the sidecar's `derived` registry and nothing
else — never the column name, because `income_missing` is a perfectly
legal SPSS variable name and a survey that declares one is not
hypothetical:

| Registry `kind` | Fold | Why |
|---|---|---|
| `numeric_missing` | **restore** — the encoder writes the recorded SPSS code back into every null, instead of the sysmis sentinel | the `.pulse` null bitmap is one bit, so *which* missing state each row was in exists nowhere else |
| `multiple_dichotomy` | **drop** — after checking the constituents really are being emitted | every bit is a second reading of a constituent still in the cohort under its own name |

Two refusals guard the fold, and both are about silence:

- `PULSE_SPSS_COLUMN_UNMAPPED` — a cohort column no emitted variable is
  written from that the registry does not account for. It is data about to
  leave the export invisibly. Checked on the synthesised path too, where
  the registry is empty and every field must bind.
- `PULSE_SPSS_DERIVED_UNFOLDABLE` — a registry entry this binary cannot
  honour: a `kind` outside its vocabulary (a document from a newer
  import), a `numeric_missing` entry with no `reasons` dictionary, an
  entry naming an unemitted source column, or an entry naming a column the
  export is *also* emitting as a variable. Both available guesses — emit
  it, or drop it — are invisible data faults, so it refuses.

**Value labels declared only on user-missing codes come back from the
registry, not from the categories.** An income column labelled at `97` /
`98` and nowhere else is not a coded variable, so the import maps it to
plain `f64` and moves those labels into the sibling's `Derived.Reasons` —
the only place they survive. The write path re-emits them as ordinary
records `3` / `4`.

## Value labels

A cohort with no SPSS provenance writes every categorical as a STRING
variable of its dictionary text. Bind a categorical to a label table and
it goes out as a NUMERIC variable with value labels instead:

```bash
PULSE_LABEL_TABLES_DIR=./labels \
  pulse export spss -i d.pulse -o out.sav --labels region=region_names
```

- **Codes.** The dictionary's own integers when every entry is the
  canonical spelling of one (`"1"`, `"2"`, `"9"` — what an SPSS-origin
  cohort holds). Otherwise, when the bound table states an entry order —
  a table file's key order, `LabelTable.Order` for a programmatic table —
  each entry's code is its position in that order plus one: the TABLE
  position, so every cohort bound to one table codes an entry alike even
  when it holds only some of the entries. Entries the table does not list
  follow, in byte-wise sorted order. With no order (a `Lookup` table, or a
  `Rows` map without `Order`), the code is the entry's rank in byte-wise
  sorted dictionary order plus one. Never the dictionary's first-seen
  order, which only records which row came first. Value labels are written
  in code order.
- **Labels.** The table's label for the entry; an entry the table misses
  keeps its own text as the label (and is counted in a
  `PULSE_LABEL_LOOKUP_MISS` warning). A label that would just repeat an
  integer code is omitted. `replace` and `augment` bindings both write
  value labels — no cell is rewritten and no sibling column is added.
- **Integer-coded fields.** A `u4` / `u8` / `u16` / `u32` field (`1` =
  Male, an ISO weekday `1..7`) takes value labels too. It has no
  dictionary, so its variable stays the ordinary numeric one and its
  stored integers ARE the codes; the bound table's keys are their plain
  decimal spellings (`"1"`, `"7"`), and every key is labelled, whether or
  not a row holds it. A key that is not the canonical decimal spelling of
  a value the type stores — text, a leading zero, a sign, a fraction, or
  past the type's maximum — is `PULSE_LABEL_KEY_INVALID` (details carry
  the key and the maximum), never silently dropped. The table must list
  its entries: a `Rows` table does; a `Lookup` table needs an `Order`, else
  `PULSE_LABEL_TABLE_NOT_ENUMERABLE`. `u64` (values past 2^53 have no
  exact SPSS code), floats and dates stay
  `PULSE_LABEL_FIELD_NOT_CATEGORICAL`.
- **Library.** `io.SPSSWriterOptions.ValueLabels` binds a field to a
  `map[string]string` (nil: label each code with its entry text — on a
  categorical; an integer-coded field needs the map) and an
  optional `Order` — the same mechanism; an `ExportJob` binding replaces
  it on the same field.
- **Refusals,** predicted by `pulse export predict --format spss --labels`
  (`Pulse.PredictExport`, which resolves the bindings against the
  instance's label tables as `Export` does) exactly as the export raises
  them: an unregistered table is `PULSE_LABEL_TABLE_UNKNOWN`, a binding beside an honoured metadata sidecar is
  `PULSE_SPSS_EXPORT_UNSUPPORTED` (the sidecar already carries the
  source's labels; `--ignore-sidecar` relabels from the table), an unknown
  field `PULSE_LABEL_FIELD_UNKNOWN`, a field that is neither categorical
  nor integer-coded `PULSE_LABEL_FIELD_NOT_CATEGORICAL`, an integer-coded
  binding with a bad key `PULSE_LABEL_KEY_INVALID` or no listable entries
  `PULSE_LABEL_TABLE_NOT_ENUMERABLE`, two bindings on one field
  `PULSE_LABEL_DUPLICATE_BINDING`, and a label past 255 bytes
  `PULSE_SPSS_WIDTH_OVERFLOW` (the export's data-free pass sees it too).
  On the CLI a field bound twice is refused while the flags are parsed,
  with the same code, on both leaves.

A cohort written by `Pulse.Materialize` or `Pulse.Rake` from an
SPSS-origin cohort carries the source's metadata sidecar, so its labels
survive without a binding.

## What this leaf refuses

`--include` is **refused with `PULSE_SPSS_EXPORT_UNSUPPORTED`**, not
silently dropped (`details.option` names the flag).

```bash
pulse export spss -i d.pulse -o out.sav --include age
```

## Time zones

A `.sav` DATETIME is a naive wall-clock second count with no offset slot,
so `--tz Zone` (`ExportJob.TimeZone`) writes every `datetime` as its
LOCAL wall-clock reading in `Zone` — `2026-07-01T17:30:00` under
`Asia/Kolkata` for the instant `2026-07-01T12:00:00Z`. `date` variables
are calendar days and never move. No zone, `UTC` or `Etc/UTC` writes UTC
readings, byte-identical to before. The zone is not recorded in the file
or the metadata sidecar: re-import names it.

```bash
pulse export spss -i d.pulse -o out.sav --tz Europe/Berlin
pulse import spss -i out.sav -o back.pulse --source-tz Europe/Berlin --dst-policy earlier
```

The re-import recovers every instant except those in a fall-back hour:
the clock shows that hour twice, so its two instants write the same
number. The export warns `PULSE_SPSS_WALL_CLOCK_AMBIGUOUS` once per
variable holding such a value (`details.cohort_field`, `count`,
`first_row`, `tz`) and writes every case; it is never a refusal, not even
under `--strict`. Re-importing that hour needs `--dst-policy earlier` or
`later`, which reads every value in it as one of the two instants (the
default `error` refuses with `PULSE_IMPORT_DST_AMBIGUOUS`). For offset
literals that keep every instant, export a text format
(`pulse export csv --tz ...`). The manifest labels spss
`export.formats[].time_zone` `local_wall_clock`, distinct from the text
formats' lossless `local_offset`.

The zone is applied to the case values, before any packaging, so a
`.zsav` (`-o out.zsav --tz Europe/Berlin`) carries exactly the same local
readings and the same warning as a bytecode or uncompressed `.sav`.

```
error: PULSE_SPSS_EXPORT_UNSUPPORTED: spss: --include is not available on
a .sav export (age). The .sav writer encodes from the cohort's raw storage
rather than from the rendered row stream those options transform, so
honouring them would mean silently emitting something other than what was
asked for. Project or relabel first — `pulse api process` writing a
narrowed cohort — then export that.
```

The reason is structural. A `.sav` value is derived from a categorical's
dictionary **ID**, a `set_*`'s mask **bits** and the **null bitmap**, and
all three are gone by the time `ExportJob` has rendered a row: a
categorical resolves to its label text (and two SPSS codes may share one
label), and a null renders as `""`, which a string categorical can hold
legitimately. So the writer implements `io.CohortWriter` — the one
optional writer interface that *replaces* the row loop rather than
decorating it — and `WriteRow` is never called on the cohort path.

Overlays are **warn-and-skip**, the same posture as CSV.

Anything else with no honest `.sav` form is
`PULSE_SPSS_EXPORT_UNSUPPORTED` naming the variable, never a quiet
substitution: a dictionary ID the plan records no SPSS code for, an ID two
source values collapsed onto, a `set_*` column with an empty dictionary.

Most of these are answerable before a single byte is written — see
[Checking first](#checking-first-pulse-export-predict---format-spss).

## Checking first: `pulse export predict --format spss`

```bash
pulse export predict --input survey.pulse --format spss --json
```

```json
{
  "format_version": "1.1",
  "data": { "schema": { "fields": [ ... ] }, "estimated_rows": 1200,
            "target_warnings": [ ... ] },
  "errors": [],
  "warnings": [
    { "code": "PULSE_SPSS_SIDECAR_ABSENT",
      "message": "spss: no metadata sidecar beside survey.pulse; the .sav dictionary was synthesised from the .pulse schema" }
  ]
}
```

`predict` writes **nothing**. It declares no `--output`, and the throwaway
writer it builds to ask the question is pointed at an in-memory
filesystem it never flushes.

**Pass the flags you will export with.** The four write knobs are mounted
on this leaf too, and the answer depends on them: `--sanitize-names` in
particular turns a `PULSE_SPSS_NAME_INVALID` refusal into a
`PULSE_SPSS_NAME_SANITIZED` warning, so a predict that could not be told
about it would refuse an export that would have succeeded. `--labels`
likewise: with it, predict resolves the bindings through
`Pulse.PredictExport` and refuses a bad one with the export's code.

**A refusal carries the export's own code**, not a `PREDICT_ERROR`
placeholder, so it is usable with `pulse errors lookup`:

```bash
pulse export predict -i survey.pulse --format spss --json
```

```json
{ "format_version": "1.1", "data": null,
  "errors": [ { "code": "PULSE_SPSS_NAME_INVALID",
                "message": "spss: the cohort field \"household income\" cannot be an SPSS variable name (' ')",
                "details": { "spss_field": "household income" } } ],
  "warnings": [] }
```

Running the export against that cohort fails with the same code. That
parity is the point, and it is asserted end to end rather than assumed.

### What predict can and cannot see

It runs the writer's own **non-data pass** — the sidecar resolution, the
dictionary build, the name policy, the charset transcode of the
dictionary text, the derived fold and the encoder's column checks — and
throws the result away. It never reads a record. That covers most of the
refusal set, because a `.pulse` cohort's records are fixed-width numerics
and every string lives in the schema block's dictionaries.

| Reachable without records | Needs the data pass |
|---|---|
| `PULSE_SPSS_NAME_INVALID` / `_COLLISION` / `_SANITIZED` | `PULSE_SPSS_WIDTH_OVERFLOW` on a value |
| `PULSE_SPSS_SIDECAR_ABSENT` / `_STALE` / `_INVALID` / `_IGNORED` | `PULSE_SPSS_CHARSET_UNENCODABLE` in cell text |
| `PULSE_SPSS_CHARSET_UNSUPPORTED` / `_UNENCODABLE` in dictionary text | `PULSE_SPSS_EXPORT_UNSUPPORTED` for a dictionary ID with no source code |
| `PULSE_SPSS_COLUMN_UNMAPPED`, `PULSE_SPSS_DERIVED_UNFOLDABLE` | |
| `PULSE_SPSS_EXPORT_UNSUPPORTED` for `--include` / a value-label binding beside a sidecar | `PULSE_SPSS_WALL_CLOCK_AMBIGUOUS` under a non-UTC `--tz` |
| `PULSE_LABEL_FIELD_UNKNOWN` / `_NOT_CATEGORICAL` / `_KEY_INVALID` / `_TABLE_NOT_ENUMERABLE` / `_DUPLICATE_BINDING` for a value-label binding | |
| `PULSE_SPSS_COMPRESSION_INVALID` for an unknown `--compression` | |

**So predict is a sound but incomplete filter.** A refusal is real; a pass
means no schema-level refusal was found, not that the export cannot fail.
It deliberately does not guess at the right-hand column — a false refusal
would block an export that would have worked, with no way to appeal it.

Without `--format` the leaf is target-blind, and says so:

```
Schema: 12 fields
Estimated rows: 1200
Target: not checked (pass --format to validate against the format you will export to)
```

No other writer implements `io.CohortValidator`, so against a
non-`.sav` target (`--format csv`) predict reports the schema and row
estimate only.

## Converting from a text source

```bash
pulse convert data.csv out.sav
```

A text source has no cohort behind it, so the writer buffers every row,
builds an intermediate cohort in memory through the ordinary import path,
and exports that. Consequences worth expecting: an **inferred** schema, no
metadata sidecar (so `PULSE_SPSS_SIDECAR_ABSENT`), synthesised SPSS names
(so `--sanitize-names` is live), and a memory profile proportional to the
input, because an intermediate cohort cannot be written until the last row
has been seen. A row path with no rows at all is a refusal, not an empty
file.

## Nulls, and what a synthesised dictionary will not invent

Nulls take the missing state the SPSS type actually has: numeric → the
**sysmis sentinel**; string → **blanks** (no string sentinel exists, and
blank reads back as null); every member of a null `set_*` → sysmis, which
is what keeps null apart from an empty mask on the way back.

Two rules govern the dictionary:

- **Original SPSS codes, never dictionary positions.** The sidecar's
  `code ↔ label ↔ Pulse dictionary ID` triple supplies them. `IF q1 EQ 5`
  addresses a *value*, so renumbering would silently re-point every
  reference in every downstream syntax file.
- **With no sidecar, nothing is invented.** A categorical becomes a
  **string** variable holding the dictionary text, rather than a numeric
  with codes taken from positions. A `set_*` expands into one indicator
  variable per entry (named for that entry, so the mask round-trips, and
  carrying the variable label `<set description or name>: <entry>`, held
  to 255 bytes by shortening the set half) plus a `7/7` dichotomy
  definition. `CategoryCode.Known` stays `false`, so the
  plan itself records which of the two it is.

Two things deliberately do **not** reproduce the source, because
re-emitting them would be wrong rather than merely less faithful:

- **Byte order is always little-endian** (record `7/3` agrees). One
  corollary is easy to miss: a numeric missing-value slot is a `flt64`, so
  the sidecar's verbatim slots are **byte-reversed** when the source was
  big-endian. Re-emitting them as read would declare eight bytes that
  decode here as an unrelated subnormal, and the variable would silently
  stop declaring anything missing at all. A **string** slot is characters
  and is never reversed.
- **`prod_name` identifies Pulse**, not the originating SPSS build.

Records `7/21` and `7/22` carry each variable's **final** name; ReadStat
(haven, pyreadstat) refuses a file that spells the short name there.
MOYR / QYR / WKYR keep both their raw seconds and their format code, so
such a column still renders as a month or a quarter.

## Charset on the way out

Two hard rules, mirroring the read side.

**Never a replacement character.** A character the target charset has no
form for is `PULSE_SPSS_CHARSET_UNENCODABLE` naming the variable, the
value and the code point — never `?`, `0x1A` or U+FFFD. The usual cause is
a cohort edited since import: text a Pulse operation produced is UTF-8 and
need not fit a legacy codepage. Every encode is also decoded back and
compared, so a character that encodes but returns as a *different* one
(GB18030 does this across the Private Use Area) is refused too.

**Never a silent truncation.** SPSS widths are BYTE counts, so transcoding
moves them — `Zürich` is 6 bytes in `windows-1252` and 7 in UTF-8.
Declared widths are recomputed **from the encoded bytes**: a synthesised
width is computed exactly, and a width the source recorded is only ever
**widened** to fit. (SPSS pads to the declared width and the read path
trims it back, so widening loses nothing; narrowing would change a
declaration the source made.) Where the format fixes the width there is
nothing to widen and it is `PULSE_SPSS_WIDTH_OVERFLOW` — a string past
32767 bytes, an 8-byte short name, a value label past the 255 its
one-byte length field counts, the 64-byte file label, an 80-byte document
line.

**Order is the crux: encode, then measure, then segment.** A string past
255 bytes is re-segmented across physical variables per record `7/14` on a
fixed 252-byte stride, so a multi-byte character *can* straddle a
boundary — the reader joins the pieces before decoding, exactly as the
writer encodes the whole value before slicing.

Records `7/10`, `7/17` and `7/18` pass through **verbatim**: their bytes
are the only record of what the source said. That is correct whenever the
target charset is the source's, and it is the only case where overriding
the target is lossy — a non-ASCII payload then rides
`PULSE_SPSS_CHARSET_MISMATCH` as a warning rather than being guessed at or
dropped.

The one exception is the `@PulseType` variable attribute in `7/18`, which
the writer owns: it records the Pulse type of each column SPSS cannot type
natively (`u4`–`u64`, `f32`, `packed_bool`, `decimal128(p,s)`,
`categorical_u16` / `categorical_u32`, a `set_*` rung wider than its
members need — on the sidecar path too, where it rides the set's first
constituent variable — a `vec_f32` element) so a re-import restores it — see
[Pulse type hints](import-spss.md#pulse-type-hints). A hint carried in
from the source is dropped and re-derived from the cohort, so a column
retyped since import never keeps a stale one; a column the plain import
already types correctly gets none, so an SPSS-origin cohort nothing
retyped carries no hints. A source `7/18` the writer cannot parse
stays verbatim and gains no hint. A value-labelled integer column (a
`--labels` binding) carries no hint: its labels make the re-import
categorical.

## Diagnostics raised by the write side

Encode-side diagnostics ride the `io.TargetWarningEmitter` optional
interface onto `ExportReport.TargetWarnings` / `ConvertReport.TargetWarnings`,
and the CLI lifts them onto the `--json` envelope's `warnings` array or
onto `Warning [CODE]` lines on the text path. The CLI re-reads them
**after** `Close`, because a writer that encodes at `Close` — which the
row path does — has raised none of them when the job builds its report.

| Code | Severity | Meaning |
|---|---|---|
| `PULSE_SPSS_SIDECAR_ABSENT` | warning | No sidecar; dictionary synthesised from the `.pulse` schema |
| `PULSE_SPSS_SIDECAR_IGNORED` | warning | `--ignore-sidecar` given; the read was skipped entirely |
| `PULSE_SPSS_SIDECAR_STALE` | error | Cohort size moved since the sidecar was written, or its mtime moved and its content hash differs |
| `PULSE_SPSS_SIDECAR_INVALID` | error | Not JSON, foreign `kind`, unknown `format_version`, bad digest, or a broken `multiple_response_sets[].fields` array |
| `PULSE_SPSS_NAME_INVALID` | error | A cohort field name a `.sav` cannot carry as a variable |
| `PULSE_SPSS_NAME_COLLISION` | error | Two cohort fields resolve to one SPSS variable name (case-insensitively) |
| `PULSE_SPSS_NAME_SANITIZED` | warning | `--sanitize-names` rewrote names; details carry the full `field → name` list |
| `PULSE_SPSS_COLUMN_UNMAPPED` | error | A cohort column would leave the export silently, and the registry does not account for it |
| `PULSE_SPSS_DERIVED_UNFOLDABLE` | error | A registry entry this binary cannot fold back |
| `PULSE_SPSS_EXPORT_UNSUPPORTED` | error | `--include` on a `.sav` export, a value-label binding beside an honoured sidecar, or a value with no honest `.sav` form |
| `PULSE_SPSS_COMPRESSION_INVALID` | error | A `--compression` value other than `none`, `bytecode` or `zsav` (details `option`, `value`) |
| `PULSE_SPSS_CHARSET_UNENCODABLE` | error | A character the target charset cannot represent |
| `PULSE_SPSS_CHARSET_UNSUPPORTED` | error | A `--charset` name Pulse cannot write |
| `PULSE_SPSS_CHARSET_MISMATCH` | warning | A verbatim `7/10` / `7/17` / `7/18` payload under an overridden target charset |
| `PULSE_SPSS_WIDTH_OVERFLOW` | error | An encoded value exceeds a width the format fixes |
| `PULSE_SPSS_WALL_CLOCK_AMBIGUOUS` | warning | A non-UTC `--tz` wrote `datetime` values in a fall-back hour the zone shows twice; one per variable, with `count`, `first_row` and `tz`. Never escalated |
| `PULSE_SPSS_INTEGER_INEXACT` | warning (error under Strict) | A `u64` value past 2^53, which no SPSS double holds unambiguously; one per variable, with `count`, `first_row` and the first `value`. Export predict lists it, without count or row, for every `u64` column |

`PULSE_SPSS_INTEGER_INEXACT` is the one warning Strict escalates: a
library `Export` under `Options.Strict` (or `ExportJob.Strict`), a
`pulse export spss --strict`, and a `pulse convert --strict`
(`ConvertJob.StrictRows`), fail on the first such value and write no
`.sav`.

`pulse errors lookup CODE` is authoritative for the per-code fixups.

## What the fidelity claim rests on

Which parts of the round trip are *proven*, and which rest on the PSPP
specification alone:

**Gated in CI.** `TestRoundTrip_*` runs import → export → import over a
matrix covering all three source encodings, both multiple-response
flavours, all three missing-specification shapes, a non-UTF-8 charset,
very long strings and both endiannesses. It asserts that the re-imported
`.pulse` is **byte-identical** to the first — cohort identity, not `.sav`
byte-identity, which is unreachable for the correct reasons above — that
the emitted `.sav` is a **fixed point** under a second export, and that it
declares exactly the source's own variables.
A coverage gate (`TestRoundTrip_MatrixCoversFR62`) fails if any axis loses its last fixture,
so nothing can be quietly skipped.

**Verified locally, not in CI.** The R cross-checks
(`internal/io/spss/dict_ecosystem_test.go`) hand emitted and round-tripped files to
haven 2.5.5 (ReadStat — the C reader behind haven, pyreadstat and most of
what else opens a `.sav`) and to the independent implementation in
`foreign` 0.8.91, and require each reader's own reading of the cycled file
to match its own reading of the source. Both read every value, value
label, variable label and measure level back exactly, in both write modes.
**These tests `t.Skip` when R, haven or foreign is absent, which is the
state on CI** — they are a recorded local result, not a standing gate.

**Corroborated by no independent reader.** Two parts of the write path are
implemented from the PSPP specification and nothing else has confirmed
them:

- **Multiple-response set subtypes `7/5` and `7/19`.** Neither haven nor
  `foreign` exposes MR metadata at all, so there is no third party that
  can read our set definitions back. The round-trip gate proves only that
  *Pulse* reads what Pulse writes.
- **The two-`int32` form of record `7/11`.** Pulse *reads* both the
  two-int32 and three-int32 shapes; it always *writes* the three-int32
  shape. The two-int32 branch is exercised only by synthetic fixtures.

**ZSAV output** is gated by the same round trip: every fixture in the
matrix is also exported with `--compression zsav` and must re-import
byte-identically (`zsav-out`), the emitted block index is re-read through
the reader's own validation, and each block is checked to be the level-6
deflate of its own chunk (`TestPackZSAV_IndexIsValid`). Locally, haven
(ReadStat) reads a Pulse-written `.zsav` back exactly; `foreign` does not
implement ZSAV at all, so it is not asked.

## Related

- [`pulse import spss`](import-spss.md) — the read half, in full detail
- [`pulse cohort inspect`](cohort-inspect.md) — see the cohort's schema and dictionaries before exporting
- [The manifest](manifest.md) (`pulse --json`) — `import.formats[]` declares `spss` with `export: true`; `export.formats[]` declares its `warn_and_skip` overlay support
- [Adding an I/O Format](../internals/adding-io-format.md) — the `CohortWriter` / `CohortValidator` / `TargetWarningEmitter` contracts this adapter implements
- `skills/spss-cohorts.md` — the agent-facing SPSS surface, read and write
- `skills/session-format-flags.md` — the four write flags in the CLI flag map
