# Adding an I/O Format

**Audience:** internals contributors adding a new bidirectional
tabular format (a peer to the existing `csv/`, `tsv/`, `ndjson/`,
`jsonarray/`, `arrow/`, `parquet/`, `excel/`, `spss/` sub-packages under
`internal/io/`).

> **Run the site checklist first.** `make sites ARGS="io <format>"` prints, for an existing format or a new one, every table that lists formats, the adapter package and its importers; `make sites ARGS="io <Hook>"` does the same for an `iocore` reader / writer hook — its implementers and the import / convert / widen / export pipelines that type-assert to it. See [Finding Change Sites](finding-change-sites.md).

The binding companion list is the Update Demand's I/O rows
(`.claude/reference/update-demand/io-import.md` and `io-export.md`);
this page explains each step.

## 1. Create the sub-package

Each format is a sub-package under `internal/io/`. Create
`internal/io/<format>/<format>.go` with both a reader and a writer.

The two interfaces to implement live in the `internal/iocore` leaf
(the public `io` package aliases them as `io.Reader` / `io.Writer`).
An adapter imports `internal/iocore` for the contracts and, only if it
must drive a job itself (the SPSS writer's row path runs an
`ImportJob`), `internal/io` for the jobs. It must **never** import the
public `io` package: `io`'s factory imports every adapter, so that
would be a cycle. `TestIOImportBoundary` enforces it — add the new
package to its `belowFacade` list.

```go
// Reader
type Reader interface {
    ReadHeader() ([]string, error)
    ReadRows(ctx context.Context, fn func(row []string) error) error
    Close() error
}

// Writer
type Writer interface {
    WriteHeader(columns []string) error
    WriteRow(values []any) error
    Close() error
}
```

Offer all four constructors — `NewReader(fs, path)`,
`NewReaderFromBytes(data)`, `NewWriter(fs, path)` and
`NewWriterToBuffer()` plus a `Bytes() []byte` method on the writer —
because the factory's `NewReaderFromBytes` / `NewWriterToBuffer` must
cover every format it advertises.

If the reader needs schema inference (header sample, then full
import), also implement `io.ResetReader.Reset()` so the import job
can rewind after sampling.

### Headerless formats: the first record is still a record

Some formats carry no header line at all — NDJSON and a top-level JSON
array both derive their column names from the keys of the **first
object**. That object is a RECORD as well as a column declaration, so
`ReadHeader` must buffer it and `ReadRows` must replay it as row one.

Getting this wrong is invisible: no error, no warning, every import
one row short and a single-record file importing nothing. `internal/io/ndjson`
and `internal/io/jsonarray` both keep the decoded first object in a `pending`
field and emit it before resuming the scan; copy that shape.

Only the first object's KEYS define the column set. Replaying the
record does not widen the columns, and a key that first appears in a
later object is still not a column.

## 2. Tests

Add `internal/io/<format>/<format>_test.go` with the standard round-trip
checks: write rows, read them back, verify equality. Hermetic tests
should use `afero.NewMemMapFs()` — see [Testing
Conventions](../contributing/testing.md).

For a headerless format, assert the record COUNT on a one-record and a
many-record source, and assert the first record's VALUES — a count
alone passes on a reader that drops record one and duplicates another.

### Third-party decoders: recover at the boundary, cap what they trust

A reader that hands source bytes to a library Pulse does not own (the
Arrow IPC and Parquet readers, the xlsx parser) must survive any input
with a coded error:

- `defer iocore.RecoverDecode("<format>", &err)` in every method that
  calls into the library. A panic there becomes `DATA_FILE` with
  `details.format` and `details.panic`. In `ReadRows`, recover only
  around the library's cell reads: a panic raised by the caller's row
  callback is the caller's own and must propagate. The Arrow and
  Parquet readers track this with an `inCallback` flag.
- Wrap every library error as `iocore.SourceFileError` (`DATA_FILE`,
  the library error kept as `Cause`).
- Never let the library size an allocation from a length the source
  merely declares. Cap it from the source size before decoding: the
  xlsx unzip limit is `1032 x` the input (DEFLATE's maximum ratio), and
  the Arrow reader's `preflightIPC` refuses flatbuffer counts and
  compressed-buffer claims the bytes cannot back, plus buffer lists
  shorter than the schema reads (the decoder indexes past them). The
  Parquet reader's `checkRowGroups` refuses a row group that declares
  more rows than one of its column chunks holds values, and its guarded
  SNAPPY codec (`snappy_guard.go`, registered in the decoder library's
  process-wide codec registry) refuses a block whose stream header
  declares more bytes than its page holds. Also bound work
  that grows with declared structure instead of stored bytes: an xlsx
  grid far sparser than its stored cells, or Arrow Null-typed rows and
  nested elements (a `list<null>` child, say) no buffer backs.
- Check what the decoder actually does with a block, not what the block
  says it is. The Arrow decoder reads every footer dictionary block as a
  dictionary batch without checking the message's header type, so
  `preflightIPC` checks it as one whatever that type byte says.
- Give the reader an unexported `open` seam so a test can inject a
  panicking decoder. Add a `Fuzz<Format>Import` target under
  `internal/testutil/fuzzcontract` with `MaxAlloc` set
  (`internal/io/arrow/arrow_fuzz_test.go` is the model).

### The fuzz target

Every importer gets a fuzz target, whether or not a third-party library
does the decoding. Pulse's own JSON readers have targets too
(`internal/io/ndjson/ndjson_fuzz_test.go` is the smallest model). In
`internal/io/<format>/<format>_fuzz_test.go`:

1. `func Fuzz<Format>Import(f *testing.F)`. Seed it with `f.Add`: a
   valid file, an empty one, a truncated one and a few typed or
   malformed ones. Seeds run in the fast tier, so keep each small.
2. In `f.Fuzz`, pass the input to `fuzzcontract.Run`. When a decoder
   can size a buffer from a length the input declares (any binary
   format), use `fuzzcontract.Contract{MaxAlloc: 1 << 30}.Run` instead.
   The target function drives the whole read: `ImportJob.Predict`, then
   `ImportJob.Run` with schema inference into an `afero.NewMemMapFs()`,
   plus any sidecar or overlay read. It returns the first error.
3. Run it locally for a few minutes (`go test -run '^$' -fuzz
   '^Fuzz<Format>Import$' -fuzztime 2m -fuzzminimizetime 20x
   ./internal/io/<format>`). Fix every crasher it finds and commit the
   crasher file under `testdata/fuzz/Fuzz<Format>Import/` as its
   regression entry.
4. Add the target's leg to the `.github/workflows/fuzz.yml` matrix:
   `- { pkg: "./internal/io/<format>", target: Fuzz<Format>Import }`.
   `TestRepoFuzzMatrix_InSync` fails until you do.

The contract, the weekly workflow and crasher reproduction are in
[Running CI Gates Locally](../contributing/local-ci.md#fuzzing).

## 3. Register and wire it up

Registration is spread across **four** places, and a format wired into
only some of them is reachable by one verb and mysteriously absent from
another.

**`io/format.go` + `io/factory.go`** — the one dispatch every surface
(CLI import / export / convert, `imports.Manager`, embedders) shares:

- a `Format` constant and its entry in the `formats` list behind
  `Formats()` (which also drives `Format.CanRead` / `CanWrite`);
- an `ext → Format` case in `FormatFromPath` (this is what makes
  `pulse convert`, `pulse import auto` and `pulse_import` detect the
  file at all);
- a case in each of `NewReader`, `NewReaderFromBytes`, `NewWriter` and
  `NewWriterToBuffer`, returning the adapter pointer itself — never a
  wrapper, or every optional interface the jobs discover by type
  assertion is lost (`TestFactory_ReturnsAdapterUnwrapped`);
- a per-format options sub-struct on `ReaderOptions` / `WriterOptions`
  only when the CLI or `imports.Spec` actually reaches a knob. Sub-structs
  for other formats are ignored silently, so one options value serves
  every leaf. Validate anything that can be wrong at construction and
  return a coded error.

`Formats()` is what documentation and help output enumerate, so a
format with no entry there is reachable only by accident — and an entry
with a missing factory case advertises an adapter the engine cannot
build. `TestFactory_EveryAdvertisedFormatConstructs` closes that loop;
`TestFromExt_Matrix` pins the extension mapping and
`TestFactory_RoundTripEveryFormat` writes and reads a table through all
four constructors. An unknown, empty or native `pulse` format is
`PULSE_IO_FORMAT_UNSUPPORTED`. A read-only format would make
`CanWrite` false and return its OWN coded error from the writer
constructors naming the format, not the generic code — the extension is
recognised, so "unsupported" says the wrong thing.

**`internal/cli/import.go`** — an `importFormatCmd("yourformat")` line
in the `Commands:` slice on `ImportCommand()`. Reader construction
(`makeImportReader`) and the per-format flags (`readerOptionsFrom`)
already route through the factory; a new reader knob gets a flag here
and a field in `readerOptionsFrom`.

**`internal/cli/export.go`** — an `exportFormatCmd("yourformat")` line
in `ExportCommand()`, when a writer exists; a new writer knob gets a
flag and a field in `writerOptionsFrom`.

**`internal/descriptor/capabilities_export.go`** — the manifest capability
blocks. `importCapability()` gains an `ImportFormatCapability`
(name, extensions, `SchemaSource` — `inferred` or `authoritative` —
and whether the same format can be written); `exportCapability()`
gains an `ExportFormatCapability` only when a writer actually exists.
Both slices are alphabetised so the golden manifest stays stable, and
`TestManifestImportCapability_MatchesFormatRegistry` pins the
hand-declared table against `io.Formats()`, `FormatFromPath` and
`Format.CanWrite`.

Two prose surfaces hardcode the format list and are easy to miss:
`internal/mcp/contract.go` (the `ImportIn.Format` jsonschema description) and
`internal/mcp/toolmeta/meta.go` (`DescImport`).

Regenerate the manifest golden afterwards — never hand-edit it:

```bash
go test ./descriptor/ -run 'Test.*Golden' -update
```

## 4. Schema mapping

If the new format has a native type system (Arrow / Parquet do, CSV
does not), share the type map with neighbouring formats via the
`internal/io/arrow` package the way Parquet already does. CSV / TSV / NDJSON
/ JSON-array share `internal/io/jsonshared` for value coercion.

### Explicit schemas are matched by header NAME

A caller-authored schema (`ImportJob.Schema` / `ConvertJob.Schema`,
CLI `--schema`) is matched to your reader's columns by the exact names
`ReadHeader` returns — `resolveExplicitSchema` in
`internal/io/explicit_schema.go`, the one resolver `ImportJob.Run`,
`ImportJob.Predict` (and its measured pass) and `ConvertJob.Run` /
`Predict` all run. It rewrites `CsvColumnIdx` on a copy of the schema
and refuses a field with no column (`PULSE_IMPORT_SCHEMA_FIELD_MISSING`),
a column no field names (`PULSE_IMPORT_SCHEMA_COLUMN_UNMAPPED`, unless
`IgnoreExtra`) and a repeated name (`PULSE_IMPORT_SCHEMA_DUPLICATE`)
before any row is read. Your adapter needs no code for it, but two
things must hold: `ReadHeader` must be idempotent and must not consume
a row the next `ReadRows` would emit, and the header names must
correspond position-for-position to the cells of every row.

A keyed format whose column set is the first record's keys (NDJSON,
JSON array) should also implement the optional `io.LateKeyRefuser`
(public alias of `iocore.LateKeyRefuser`; `RefuseLateKeys(on bool)`,
kept across `Reset`). The explicit-schema resolver — `ImportJob` and
`ConvertJob`, `Run` and `Predict` alike — calls `RefuseLateKeys(true)`
when extra columns are not ignored and `RefuseLateKeys(false)` under
`IgnoreExtra`; an inferred import never calls it. Armed, the reader
fails `ReadRows` with a `*errors.CodedError` of code
`PULSE_IMPORT_SCHEMA_KEY_LATE` (details `column`, `row` 1-based,
`columns` = the header) at the first record carrying a key the header
lacks, instead of dropping it. Built-in adapters share
`jsonshared.LateKeys` for the state and the refusal; a reader outside the
library implements the interface against the public `io` and `errors`
packages (`io/late_key_refuser_test.go` is a worked example).

A format whose cells can hold NATIVE lists (Arrow, Parquet, JSON) should
implement the optional `iocore.ListAwareReader`
(`RowList(col int, dst *iocore.ListCell) error`, valid inside the
`ReadRows` callback; return nil unless the source failed to READ the
cell): it hands a column-less vector declaration (`--vector NAME`)
the cell's elements typed — `ListNull`, `ListValues` (NaN at a null
element), `ListNotList` or `ListNonNumeric` — so they never round-trip
through the pipe-joined text the set ladder reads. Reuse
`internal/io/arrow.ListCellAt` over an Arrow array and
`jsonshared.ListCellOf` over a decoded JSON value. The import consults
it only under such a declaration and needs a `ResetReader` (it probes
the dim, then rewinds); a format without it refuses the declaration
(`no_columns`). Cover it in `internal/io/veclist`.

### Native datetimes: instant or wall clock

The row path is text, and an import source zone (`ImportJob.SourceTZ`)
applies only to a datetime literal with no `Z` and no offset. A reader
with a native datetime type must therefore decide, per column, which of
two literals it emits — and the choice IS the zone contract:

- A value that names an **instant** (an Arrow timestamp with a
  `TimeZone`, a Parquet `TIMESTAMP` with `isAdjustedToUTC=true`) renders
  as the canonical UTC literal (`encoding.FormatDateTime`, `…Z`), which
  no source zone reinterprets.
- A **wall clock** (a zone-less Arrow timestamp, `isAdjustedToUTC=false`,
  legacy Parquet `INT96`, every SPSS `DATETIME`) renders as a naive
  literal (`2006-01-02T15:04:05`), so the source zone and DST policy
  apply; with no zone it reads as UTC.

Floor sub-second values toward the past (also before 1970) and report
any floored fraction through `SourceWarningEmitter` as one
`PULSE_IMPORT_TIMESTAMP_TRUNCATED` per pass — never per row, never
silently. Reset the tally at the top of each `ReadRows` so an inference
sample followed by the row pass does not double it. The Arrow helpers
(`internal/io/arrow` `FormatTimestamp`, `TimestampTally`) are shared
with Parquet.

### The external form of a `set_*` cell

A set column's *external* form is its selected **labels**, never the
bitmask. `ExportJob.Run` hands a Writer one string per set cell:
the selected dictionary labels joined with `iocore.DefaultSetDelimiter`
(`"|"`), in ascending **bit** order — which is dictionary-index
order, not the order the tokens appeared in the source. This is the
exact inverse of the import obligation above, which is what makes a
set column survive `cohort → format → cohort`.

#### The three states, and the one marker that carries them

A set cell is not two-valued. It has **null** (no answer), an
**empty mask** (answered, selected nothing) and a selection, and all
three are distinct inside the cohort: null rides the per-record null
bitmap, an empty mask is a real zero-width selection. For survey
data the middle state is load-bearing — "ticked none of these" and
"skipped the question" give different denominators — so an adapter
that collapses them corrupts an analysis without failing anything.

The external forms, identical at every rung from `set_u8` to
`set_u256`:

| State | Flat text (`csv` / `tsv` / `excel`) | JSON (`ndjson` / `jsonarray`) | `arrow` / `parquet` |
|---|---|---|---|
| null | `""` (any `isNullToken` spelling) | `null` | validity bit clear |
| empty mask | `iocore.EmptySetCell` — a bare `"|"`, no token | `"|"` on write, `[]` also accepted on read | zero-length `LIST<UTF8>` |
| selection | `A|B` | `"A|B"` | `["A","B"]` |

`iocore.EmptySetCell` is one marker for every format, so the convention
cannot drift between adapters, and it survives a round trip through a
third-party tool because it is ordinary cell **text**: unlike CSV's
`,,` versus `,"",`, a spreadsheet or a generic CSV writer has nothing
to normalise away. It costs nothing at the other two states — a null
cell is still `""` and a **non-empty** cell is still its joined
tokens, byte for byte.

It works by the composition of two documented behaviours in the
shared import path, and **both are part of the contract**:
`isNullToken` recognises exactly `""`, `na`, `n/a` and `null`, so
`"|"` reaches value conversion instead of being read as null; and
`splitSetTokens` trims each part and drops the empty ones, so `"|"`
yields zero tokens — mask 0, with no dictionary mutation. Widening
the null-token set to cover a lone delimiter, or making
`splitSetTokens` retain empty tokens, re-collapses the two states
SILENTLY: both spellings keep importing and only the meaning changes.

**Implementer obligations.**

- A Writer that stringifies (`csv`, `tsv`, `excel`, and the JSON
  adapters via `jsonshared.CoerceValue`) needs no set-specific code:
  the marker is already in the string `ExportJob.Run` hands over.
- A Writer with a native list type MUST route set cells through
  `parrow.AppendSetList` (or reproduce it): `nil` and `""` are the
  **null** cell and take the validity bit; anything else opens a
  list, empty for the marker. Never read `""` as an empty list.
- A Reader with a native list type must render a present zero-length
  list as `iocore.EmptySetCell`, not `""` — `""` is a null token and the
  null cell already has its own channel one level up. `internal/io/arrow`'s
  `formatStringListSlice` is the reference.
- A Reader over JSON must map `[]` to the marker
  (`jsonshared.ValueToString`), so a producer that does not know the
  convention and simply emits `[]` still imports as an empty
  selection.

The matrix that pins all of this for every adapter at a narrow rung
and a wide rung is `internal/io/settristate/`.

`categorical_*` has the same empty-string-vs-null collapse, and it has
a real out-of-band null channel — see "The categorical
null cell" below. The two mechanisms do not overlap: a set cell's
present-but-empty state stays on the `iocore.EmptySetCell` marker at
every adapter, including the four with a null channel.

**The form is width-agnostic.** Every rung from `set_u8` to
`set_u256` externalizes identically; a 206-label cell is simply a
longer token list. A Writer therefore never branches on the rung —
but it MUST branch on `Type.IsSet()` if its native type for a set is
a list (`internal/io/arrow`'s `LIST<UTF8>`), because the joined string has to
be split back into elements before it reaches a list builder.
Handing the joined string to a list builder's generic
`AppendValueFromString` makes it parse as JSON, fail on every row,
and produce an export that reports success having written no rows.

On the decode side the wide rungs (`set_u128` / `set_u256`) do not
fit the `uint64` value API at all: `encoding.ReadFieldValue` refuses
them with `ENCODING_TYPE_MISMATCH`, so the export loop reads them
with `encoding.ReadSetMask` instead. A format that walks cohort
bytes itself (`io.CohortWriter`, below) has to make the same split —
branch on `FieldType.IsWideSet()`.

### The categorical null cell: `io.NullAwareWriter` / `io.NullAwareReader`

`categorical_*` has the same two-states-that-look-alike problem and it
cannot be solved the same way. A set's `"|"` marker works because no
legal selection can spell it; **any** text is a legal categorical
value, so every candidate sentinel makes some real value
unrepresentable — a worse bug than the one it would fix. The `.pulse`
format already keeps the pair apart (null rides the bitmap, `""` is an
ordinary dictionary entry), so the distinction has to ride **out of
band**, beside the cell rather than inside it.

| State | export row (`[]any`) | JSON | `arrow` / `parquet` | flat text |
|---|---|---|---|---|
| value | `"red"` | `"red"` | `"red"` | `red` |
| empty-string value | `""` | `""` | present `""` | *(collapses)* |
| null | `nil` | `null` | validity bit clear | *(collapses)* |

**Write side.** `ExportJob.Run` spells a bitmap-null cell as an
untyped **`nil`** and an empty-string value as `""`, then declares the
convention with `io.NullAwareWriter.SetExplicitNulls(true)`.
`ConvertJob` never makes that call, because its rows are source TEXT
in which `""` *is* the null token `isNullToken` recognises — so a
writer's null policy follows the caller's provenance, never the cell's
spelling. Use `iocore.IsNullCell(v, explicit)` rather than testing the
flag by hand. A Writer that ignores the interface entirely keeps the
text convention and is unaffected; `internal/io/csv` and `internal/io/tsv` already
render `nil` as `""`, so they need no change.

**Read side.** `Reader.ReadRows` yields `[]string`, which has no null
channel at all — a JSON null, an Arrow validity bit and an empty JSON
string all arrive as `""`. A source whose format HAS the channel
implements `io.NullAwareReader.RowNulls() []bool`, valid for the row
currently in the callback, and `ImportJob` believes it over the text:
a declared null is null whatever the text says, and a cell the source
declares PRESENT keeps `""` as a value **only** where the type can
hold it — a dictionary-bearing non-set type, and nothing else. `""`
in a `u32` or a `date` column is still a null, because reading it as a
value would turn a recoverable null into a per-row import error.
`set_*` is excluded on purpose: its present-but-empty state already
has the `iocore.EmptySetCell` spelling and must behave identically on
every adapter.

**The adapter matrix, gaps included.**

| Adapter | Carries null vs `""` | How |
|---|---|---|
| `ndjson`, `jsonarray` | yes | JSON `null` vs `""`, via `jsonshared.CoerceValueExplicitNull` on write and key-presence on read |
| `arrow`, `parquet` | yes | `AppendNull` vs `Append("")`; `Array.IsNull` on read |
| `csv`, `tsv` | **no** | RFC 4180 has one spelling for an absent value, and Go's `encoding/csv` does not preserve unquoted-empty vs quoted-empty on read |
| `excel` | **no** (write side only) | the writer already emits a genuinely blank cell for `nil` and an empty-string cell for `""`, so the artefact carries it; excelize's row API (`GetRows` / `Rows.Columns`) drops it, and the per-cell `GetCellType` probe that recovers it is O(rows) per call |
| `spss` | n/a | does not ride the row path — `io.CohortWriter` reads the bitmap itself |

A gap is documented and asserted, never silent, and its **direction is
part of the contract**: an adapter that cannot carry the distinction
reads BOTH states back as **null**. Losing an empty string into null
is recoverable from the source;
inventing an empty-string value where the cohort held a null would be
new data. `internal/io/nullcell/` pins every row of that table, including the
three gaps — flipping an entry fails the matrix.

### Native list cells: `io.ListAwareReader`

A source whose cells can hold a typed numeric list — Arrow
FixedSizeList / LIST, Parquet LIST, a JSON array, or an embedder's own
in-memory or remote source — implements the optional
`io.ListAwareReader` so a column-less vector declaration
(`ImportJob.Vectors` entry carrying only a `Name`; CLI `--vector NAME`)
reads that column as one native `vec_f64` / `vec_f32` field without the
elements ever round-tripping through the `[]string` row:

```go
type ListAwareReader interface {
    Reader
    RowList(col int, dst *ListCell) error
}
```

The contract, which an embedder's reader gets on exactly the same
terms as the built-ins:

- **When.** `RowList` is called only under a column-less declaration,
  only inside the `ReadRows` callback, for the row that call was
  handed, and only for the declared column (`col` indexes the header
  `ReadHeader` returned). It is never called for a cell the source
  declares null through `io.NullAwareReader.RowNulls`. Without such a
  declaration an import never calls it, so implementing it moves no
  byte of any other import. The cell's row TEXT is never read under the
  declaration — render it however the source likes.
- **Rewind.** The dim is probed before the import pass (rows are read
  until the column shows a non-null list, then `Reset` and `ReadHeader`
  again), so the reader must also be an `io.ResetReader`.
- **The cell.** Fill `dst` with `Reset(state)` then `Append(v, null)`;
  both reuse the slices' capacity, and the import hands the same
  `ListCell` back every row, so never retain it. `io.ListNull` is a
  null vector; `io.ListValues` carries `Values` (and `Nulls`, which may
  be left nil when no element is null, else exactly `len(Values)`).
  A vector has no per-element null: a null element is stored as NaN
  whatever `Values` holds there, and a list whose elements are all null
  is a null vector. Every list must have the first non-null list's
  length.
- **Refusals.** Two channels, never mixed. A cell the source READ but
  the vector cannot hold is reported through `State` with a nil error
  — `io.ListNotList` (with `BadValue`) or `io.ListNonNumeric` (with the
  0-based `BadIndex` and `BadValue`) — and the import refuses with
  `PULSE_IMPORT_VECTOR_INVALID` (`not_a_list`, `element_not_numeric`);
  a cell outside the contract (an undeclared `State`, a `Nulls` of the
  wrong length) is `malformed_list_cell`. A cell the source FAILED to
  read (I/O, decode, a corrupt batch) is `RowList`'s non-nil error: the
  import aborts — in the dim probe as in the row pass — with no cohort
  written, and the error travels exactly as a `ReadRows` failure does,
  never restamped. A `*errors.CodedError` keeps its code (`errors.As`),
  its details gaining `vector` / `column` / `row` where it set none; an
  uncoded error stays uncoded, wrapped with the vector, column and row
  in its message. `dst` is ignored when an error is returned. The
  built-in list readers return nil (their read failures surface from
  `ReadRows`). A source WITHOUT the interface refuses the declaration
  with `no_columns`.

`io/list_reader_test.go` pins a custom reader against the NDJSON list
import of the same data, byte for byte, and its `RowList` read failures
(plain, coded, and during the dim probe), and
`internal/embeddersmoke` proves the interface is reachable from an
external module.

### Native list cells on export: `io.ListAwareWriter`

The write-side peer. A `vec_f32` / `vec_f64` field is one cell in the
record but not one column in every target, so `ExportJob.Run` asks the
writer which shape it takes:

```go
type ListAwareWriter interface {
    Writer
    SetListColumns(cols []ListColumn)
}
```

- **With it** (the built-in NDJSON, JSON array, Arrow and Parquet
  writers): `SetListColumns` is called once, before `WriteHeader`, when
  a projected field is a vector. Each `io.ListColumn` names the
  header position (`Index`), the field, its vector type, dim, element
  labels and nullable flag. That column's `WriteRow` cell is a
  `[]float64` of exactly `Dim` elements (`vec_f32` widened exactly;
  NaN / ±Inf verbatim) or `nil` for a null vector, and the slice is
  reused by the next row — encode or copy it before returning. The
  built-ins write a JSON array (a non-finite element and a null vector
  as `null`) or a `FixedSizeList<float32|float64, dim>`; Parquet writes
  a NULLABLE vector as `LIST<…>` because pqarrow cannot encode a null
  fixed-size list. The list import (`--vector NAME`) reads every one of
  these shapes back to the same vector.
- **Without it** the export expands each vector into `Dim` scalar
  columns named `<field>_<label>` (`<field>_1..N` with no labels) in the
  field's place; each cell is the element's text (the scalar `f32` /
  `f64` rendering) and `nil` for a NaN element or a null vector. A
  `SchemaAwareWriter` is handed the schema with each vector replaced by
  those nullable scalar fields. That schema is NOT one field per header
  column — projection and a `_label` sibling move columns off their
  field's index — so never type a column by its position: take the
  export's column plan through `io.ColumnAwareWriter` (next section).
  An expanded name equal to any other column refuses the export with
  `PULSE_EXPORT_COLUMN_COLLISION` before the header is written.
- **Projection and labels** work on fields: `Includes` names the vector,
  never an element column, and a `_label` sibling lands after its field
  whichever shape the vector takes. A `CohortWriter` (`.sav`) lays out
  its own variables — one numeric per element, the element label as the
  variable label, under the ordinary SPSS name policy.
- **Predict.** `ExportJob.Predict` with a Target reports the header it
  would write for a vector cohort on `PredictReport.Columns` (and
  refuses an expansion collision on the same terms).

`io/list_writer_test.go` pins a custom writer against the NDJSON export
of the same cohort, and `internal/embeddersmoke` proves the interface is
reachable from an external module.

### Typing columns on export: `io.ColumnAwareWriter`

A typed target — one with a type per column, like Arrow, Parquet or a
spreadsheet — must know which field each header column comes from, and
the header is not the schema's field list: `ExportJob.Includes` drops
fields, a label augment inserts a `<field>_label` text column right
after its field, and a vector is expanded into dim element columns
unless the writer is a `ListAwareWriter`. Typing column `i` from the
schema's `i`-th field typed columns with another field's type — every
row failed in Arrow / Parquet and Excel wrote mis-formatted cells, and
it was silent whenever the value happened to parse. So the export hands
typed writers its explicit column plan:

```go
type ColumnAwareWriter interface {
    Writer
    SetExportColumns(cols []ExportColumn)
}

type ExportColumn struct {
    Name    string           // the header name
    Kind    ExportColumnKind // ExportColumnField | Label | Element | List
    Source  string           // the source field (the augmented field, the vector)
    Element int              // 0-based vector element, -1 for other kinds
    Field   *encoding.Field  // what TYPES the column; nil = text
}
```

- **When.** `ExportJob.Run` calls `SetExportColumns` once per export,
  vector or not, before `WriteHeader`; `cols[i]` describes the `i`-th
  name `WriteHeader` receives. The order a writer sees is
  `SetPulseSchema`, `SetExplicitNulls`, `SetOverlays`,
  `SetExportColumns`, `SetListColumns` (only when a vector rides as a
  native list), `WriteHeader`, then the rows. A `CohortWriter` is never
  called (it lays out its own columns), nor is any writer under
  `ConvertJob` (its columns are source text with no field behind them)
  or `ExportJob.Predict`. The plan, and the fields it points at, are
  the writer's to retain, read-only.
- **The typing field.** `ExportColumnField` and `ExportColumnList` are
  typed by the source field itself; `ExportColumnElement` by a
  synthesized nullable `f32` / `f64` field named after the column (a
  NaN element is a null cell); `ExportColumnLabel` — and a field whose
  cells a label REPLACE binding rewrites to text (a decimal is never
  replaced) — has a nil `Field`: write it as text.
- **Resolving it.** `io.ColumnFields(cols, schema, header)` returns one
  `*encoding.Field` per header column. With a plan whose names match
  the header it returns the plan's fields; otherwise it falls back to
  the schema field of the SAME NAME (nil — text — for a name with no
  field). Call it in `WriteHeader` with whatever the writer was handed,
  and a writer implementing both `ColumnAwareWriter` and
  `SchemaAwareWriter` types correctly either way.
- **Without it.** A typed writer that implements only
  `SchemaAwareWriter` gets no plan: type each header column by the
  schema field of the same NAME (`io.ColumnFields(nil, schema,
  header)`), never by its position, and treat a name with no field —
  a `_label` column — as text. That fallback cannot see a label
  REPLACE, so a replaced numeric column will hold label text in a
  numeric-typed column; implement `ColumnAwareWriter` to get it right.

The built-in Excel, Arrow and Parquet writers implement it.
`ExportJob.Predict`'s `PredictReport.Columns` lists the same plan's
names. `io/column_writer_test.go` pins an external writer's plan for a
projected, `_label`-augmented, vector-expanded export (and the
list-aware variant), and `internal/embeddersmoke` proves the interface
is reachable from an external module.

### Authoritative schemas: `io.SchemaAwareReader`

By default `ImportJob.Run` samples up to `SampleRows` rows and votes
on each column's type in `internal/io/infer.go` — a guess made from
stringified cells. A format that carries its own dictionary (SPSS
`.sav`) should not be guessed at.
Such a reader implements the optional `io.SchemaAwareReader`:

```go
type SchemaAwareReader interface {
    Reader
    PulseSchema() (*encoding.Schema, error)
}
```

It is the read-side mirror of `io.SchemaAwareWriter`: `ExportJob.Run`
pushes the `.pulse` schema *into* a writer via `SetPulseSchema`;
`ImportJob` pulls the `.pulse` schema *out of* a reader via
`PulseSchema`. Both `ImportJob.Run` and `ImportJob.Predict`
type-assert it, and a reader that does not implement it takes the
unchanged sample-then-infer path byte-for-byte.

**Implementer obligations.** The returned schema is written verbatim,
so every field must be complete: `Name`, `Type`, `Nullable`,
`CsvColumnIdx` (the index into the `[]string` row `ReadRows` yields —
fields are *not* positionally matched to the header), `Precision` /
`Scale` for `decimal128`, and a **pre-populated** `Dictionary` for
every type where `Type.HasDictionary()` is true. That dictionary is
the load-bearing slot: entry order *is* the on-wire encoding —
position `i` is the `categorical_*` ID and the `set_*` mask bit — so
handing over the source's own ordering is what preserves the source
codes. Leave it nil and the importer fills it in first-seen order
from cell text, which is exactly the re-guessing the interface exists
to prevent. Cell text still flows through the normal conversion, so
the dictionary is pre-seeded rather than sealed: a value absent from
it is appended, subject to the type's width limit. `set_*` cells must
arrive as tokens joined with `iocore.DefaultSetDelimiter` (`"|"`).

**Precedence.** `ImportJob` carries four slots that exist only to
steer inference. With an authoritative schema there is nothing to
steer, so three are inert and the fourth is refused:

| Slot | With an authoritative schema |
|---|---|
| `SampleRows` | inert — nothing to sample |
| `SetInferenceMinPct` | inert — no delimited-cell heuristic runs |
| `SetDelimiters` | inert — `DefaultSetDelimiter` is the fixed contract |
| `ColumnTypeOverrides` | refused — `PULSE_IMPORT_OVERRIDE_INVALID`, see below |

`ColumnTypeOverrides` is the managed-import `force_type` escape
hatch, and it loses deliberately — loudly. An override is applied
exactly or refused, never ignored, and it is refused whenever a schema is
supplied, which a reader-supplied schema is: forcing a type onto a
dictionary-carrying column would discard the source's category IDs /
mask bit positions and silently rebuild them in first-seen order. A
text-inference adapter needs no override code of its own — the override
rule (exact header-name match, every present value checked at the forced
type on every row, no promotion) lives in `internal/io/import_override.go`
and runs over whatever `ReadHeader` / `ReadRows` yield. A
caller who genuinely needs a different type sets `ImportJob.Schema`
explicitly — an explicit schema wins outright and `PulseSchema` is
not even called; it is matched to `ReadHeader`'s names like any other
explicit schema (see "Explicit schemas are matched by header NAME").

**No null promotion.** `ImportJob.InferredSchema`'s out-of-sample-null
tolerance does not apply. An authoritative schema is not
inference-originated, so a null in a field the source declares
non-nullable is a genuine data error: it stays a
`PULSE_IMPORT_ROW_ERROR` and the field is never widened.
`ImportReport.PromotedFields` is always empty for such an import, and
setting `InferredSchema` alongside a `SchemaAwareReader` does not
re-enable promotion.

**Failure modes.** A non-nil error fails the import — never a quiet
fallback to inference, because a source that has a dictionary and
could not read it must not produce a differently-typed cohort from
re-guessed text. A `(nil, nil)` return is the deliberate opt-out
("this source carries no authoritative schema") and falls back to
inference, which then requires a `ResetReader` as usual. A schema
with no fields, or a field with a negative `CsvColumnIdx`, is a
malformed contract and fails the import.

`ConvertJob` consults this interface through the same precedence, via
the shared `readerSchema` resolver: an explicit `ConvertJob.Schema`
wins outright, otherwise an authoritative source schema is adopted
before inference is considered, and the intermediate `.pulse` file
`KeepPulseAt` writes is built from it. That matters because
registering an extension on `FormatFromPath` immediately makes
`pulse convert source.ext out.csv` reachable — and a convert that
re-inferred types from the text the reader rendered would throw the
source dictionary away through a command the registration itself
created.

### Declared widths: `DeclaredTypeReader`

A format that types SOME columns but not the whole schema (Arrow,
Parquet) implements `internal/iocore`'s `DeclaredTypeReader` instead:
`DeclaredColumnTypes() (map[string]encoding.Field, error)` names the
pinned columns by header name with their `Type` (plus `Precision` /
`Scale` for `decimal128`). Inference still runs, but a pinned column
skips the type vote and is never widened, so a value it cannot hold is
a per-row `PULSE_IMPORT_ROW_ERROR`, never `PULSE_IMPORT_WIDTH_PROMOTED`.
Nullability, dictionaries, set delimiters and every unpinned column stay
inference's; a `ColumnTypeOverrides` entry beats a pin; an explicit or
authoritative schema makes pins inert; `ConvertJob` reads the same pins.
Pin only types that declare a real width — Arrow / Parquet pin unsigned
integers, `float32` / `float64`, boolean, `date32` / `date64`, timestamp
and `decimal128` (`internal/io/arrow` `DeclaresWidth`), and leave signed
integers, strings, binary, dictionaries and lists to inference. The
shared path is `internal/io/import_pins.go`.

### Non-fatal diagnostics: `io.SourceWarningEmitter`

A reader whose parse can raise warnings that do not stop an import —
an unrecognised metadata record, a column mapped to a wider type than
the ideal, a declared row count that disagrees with the rows present —
implements the read-side peer of `OverlayWarningEmitter`:

```go
type SourceWarningEmitter interface {
    Reader
    Warnings() []*errors.CodedError
}
```

`ImportJob.Run`, `ImportJob.Predict` and `ConvertJob.Run` type-assert
it **after** the row pass (so progressively-discovered warnings are all
knowable) and lift the result onto `ImportReport.SourceWarnings` /
`PredictReport.SourceWarnings` / `ConvertReport.SourceWarnings`. The
CLI then routes those onto the `--json` envelope's `warnings` array and
prints `Warning [CODE]: message` lines on the text path.

Implementations must be pure accessors: calling `Warnings()` must not
itself trigger a parse, and calling it twice must not double the set.
Readers that do not implement the interface contribute `nil`.

### Total failure is fatal, partial failure is not

A per-row refusal — your reader cannot convert a cell, or your writer
refuses a value — lands on `ImportReport.RowErrors` /
`ExportReport.RowErrors` and the job carries on. That is the PARTIAL
contract. The import side also raises one `PULSE_IMPORT_ROWS_DROPPED`
warning per partial pass (`ImportReport.DroppedWarnings`,
`ConvertReport.DroppedWarnings`; details `dropped`, `imported`,
`first_failure {row, column, reason}`), and `StrictRows` makes it the
job's error with nothing written. A coded row error carrying
`details.column` / `details.reason` feeds `first_failure` directly;
an uncoded one reports its text as the reason.

What is not partial is a pass that read rows and got **none** of them
through. `ImportJob.Run`, `ExportJob.Run` and `ConvertJob.Run` classify
that as total failure and return a coded error with **no report**:
`PULSE_IMPORT_ROW_ERROR` / `PULSE_EXPORT_ROW_ERROR` (or the first row
error's own code when it carries one), with `rows_read`, `rows_failed`,
`first_row` and `first_error` in `Details`. Import additionally writes
no `.pulse` file, and convert writes no `KeepPulseAt` intermediate. A
source or cohort with **no rows at all** is an empty cohort and stays a
success.

Convert falls back to the EXPORT code by provenance: its row loop hands
raw cell text through and never objects to it, so every `RowError` it
can record came out of your `WriteRow`.

Convert has one refusal of its own, and it is not row-shaped. A
categorical dictionary that fills its rung mid-pass raises
`PULSE_IMPORT_CATEGORICAL_OVERFLOW` — the IMPORT-half code, by the same
provenance rule, since the overflow happens reading the source — and
`ConvertJob.Run` stops there with no report and no `KeepPulseAt`
intermediate. It is fatal rather than partial because capacity is not a
property of the row: past the limit every further unseen category is
dropped for the rest of the file, and a report would carry a silently
short dictionary.

This matters when you write an adapter because a format-wide mistake —
a column type your writer has no mapping for, a cell shape your reader
never parses — fails identically on every row, and without the verdict
it would look like a successful zero-row run. Your adapter needs no code for this; just do not swallow the per-row
error, because the verdict is computed from the row-error slice.

### Source metadata with no Pulse home: `io.SidecarEmitter`

A source format may declare things a `.pulse` file has nowhere to put.
An SPSS dictionary is the motivating case: measure levels, print
formats, arbitrary value codes, missing-value specifications, declared
string widths, multiple-response sets, document records and a source
charset are all load-bearing for a round trip, and none of them fits a
9-byte header, a schema block or a one-bit-per-field null bitmap.

Such a reader implements the third optional interface:

```go
type SidecarEmitter interface {
    Reader
    WriteSidecar(fs afero.Fs, cohortPath string) error
}
```

`ImportJob.Run` type-asserts it and calls it **after** the cohort has
been written. The ordering is load-bearing: an implementation is
expected to fingerprint the cohort it describes, which requires the
cohort's bytes to exist. `fs` is `ImportJob.FS` and `cohortPath` is
`ImportJob.Target`, so the sidecar lands on the same filesystem as the
cohort and `fs.NewMemMap()` stays hermetic — never reach for `os`.
`ConvertJob`'s `KeepPulseAt` path delegates to `ImportJob.Run`, so it
inherits the hook with no extra wiring.

Four conventions an implementation should follow:

1. **Name it by suffix**, per the `imports.Sidecar` convention —
   append to the cohort filename rather than replacing its extension,
   so cohort and sidecar stay adjacent and sort together. Pick a suffix
   that does not collide with `imports.SidecarSuffix` (`.meta.json`),
   which a managed import writes for the same cohort.
2. **Version the document** and carry a `kind`, so a reader can reject
   one written by something else before trusting its shape.
3. **Carry a fingerprint block** modelled on `encoding.Index`: a
   32-byte SHA-256 plus `SourceSize` (u64) and `SourceModTime` (i64
   Unix ns), over the **cohort** — never over the original source file,
   which may be long gone. The read path then does an O(1) size+mtime
   stat and reserves the full hash for a verify pass. The policy that
   pairs with it: an **absent** sidecar is a warning (a cohort that was
   never derived from that format correctly has none), a **stale** one
   is an error (a stale dictionary over changed data yields a file that
   looks authoritative and is wrong).
4. **Keep the metadata payload flat and self-contained** — no
   filesystem paths, no byte offsets into the source, no references to
   anything outside itself — and hold it in a slot separate from the
   fingerprint, so the payload could move into a `.pulse` schema
   section verbatim.

Build the document with `encoding/json` — never `fmt.Sprintf`. A
returned error **fails the import**: the cohort write on the same
filesystem has just succeeded, so a sidecar write that then fails is a
genuine fault, and a cohort silently missing the only surviving record
of its source dictionary is exactly the quiet degradation the sidecar
exists to prevent. Readers that do not implement the interface write no
extra file and take no extra stat.

### Encoding from raw storage: `io.CohortWriter`

`ExportJob.Run` decodes a cohort, renders each record into `[]any`, and
hands the row to `Writer.WriteRow`. For most targets that is exactly
right. For one class of target it is not, and the mismatch is not close
enough to fake.

`internal/io/spss` is the case that forced the interface. A `.sav` variable's
on-wire value is derived from a categorical's dictionary **ID**, a
`set_*`'s mask **bits** and the **null bitmap** — and every one of those
is gone by the time a row has been rendered. `formatFieldValue` resolves
a categorical to its label text (and two SPSS codes may legitimately
share one label), and a null renders as `""`, which a string categorical
can hold as a real value. Rebuilding the storage from the text would be
a guess in exactly the places fidelity is decided.

```go
type CohortSource struct {
    FS       afero.Fs // ExportJob.FS — a hermetic MemMapFs export stays hermetic
    Path     string   // the `.pulse` cohort path; also where a format sidecar rides
    Includes []string // ExportJob.Includes verbatim
    Labelled bool     // a label resolver is rewriting or augmenting cells
    // ValueLabels: that binding resolved onto the dictionaries — per bound
    // field, entry text -> label (nil for a field that is no categorical)
    ValueLabels map[string]map[string]string
    // ValueLabelOrder: each bound table's entry order, when the resolver reports one
    ValueLabelOrder map[string][]string
    TimeZone string   // ExportJob.TimeZone when NOT UTC-equivalent, else ""
    Strict   bool     // ExportJob.Strict: fail, not warn, on a value stored inexactly
}

type CohortWriter interface {
    Writer
    WriteCohort(ctx context.Context, src CohortSource) (int, error)
}
```

**Dispatch.** `ExportJob.Run` type-asserts the interface **after**
`SetPulseSchema` and **after** `WriteHeader` — so a cohort writer still
receives both, and the header is still the projection-aware column list —
and then calls `WriteCohort` *instead of* its own row loop. Nothing is
double-decoded: the row loop does not run, and `WriteRow` is never
called on that path. Writers that do not implement it take the row
path.

**`Includes`, `Labelled` and `TimeZone` are carried so you can REFUSE them,** not
because a cohort writer is expected to implement them. A writer that
silently ignored `Includes` would answer `pulse export spss --include age`
with a file carrying every column, which is the quiet wrong answer this
whole surface exists to avoid. Return a coded error naming the option
instead. The returned count becomes `ExportReport.RowsExported`.
`TimeZone` is set only when the row stream would have rendered
`datetime` cells off UTC (`--tz`); a writer must honour it or refuse it,
never ignore it. `internal/io/spss` honours it in the one form a `.sav`
DATETIME (a naive wall-clock count) can hold: each instant's LOCAL
wall-clock reading, warning `PULSE_SPSS_WALL_CLOCK_AMBIGUOUS` for a
fall-back hour; declare that as the manifest's `local_wall_clock` label. A label binding is the one
exception a format can honour natively: `ExportJob` resolves it onto the
cohort's dictionaries as `ValueLabels` (in both `Run` and `Predict`), plus
each bound table's entry order as `ValueLabelOrder` when the resolver
reports one (an optional `Order(field string) []string` method), and
`internal/io/spss` writes those as value labels coded in that order; a
writer with no such slot refuses on `Labelled`.

**A writer can implement both paths.** `internal/io/spss` does: `WriteCohort` for
an export whose source is a cohort, and a buffering `WriteRow` for
`pulse convert data.csv out.sav`, where no cohort exists — it collects
the rows, builds an intermediate cohort in memory through the ordinary
import path, and encodes that. Buffering rather than streaming is
inherent: an intermediate cohort cannot be written until the last row has
been seen.

### What the row path lost: `io.SourceAwareWriter`

A target that rebuilds a cohort from the row stream re-derives a schema
by **inferring** it from the text the source just rendered, and inference
cannot recover what the source *declared*. Without this interface, two
things are lost on `pulse convert survey.sav out.sav`, and neither is
recoverable downstream:

- the **declared schema**. A `set_*` column round-trips as `"Q1A|Q1C"`
  tokens, so a re-inferred rung is only as wide as the options somebody
  actually ticked; a value-labelled numeric comes back as a string column
  of bare numerals.
- the **metadata sidecar**. It is the only home of the code / label /
  dictionary-ID triple *and* of the derived-column registry, so the
  rebuilt cohort cannot tell a synthesised multiple-dichotomy `set_*`
  column from a real one. `internal/io/spss` would expand it into member
  variables that collide by name with the constituents already in the
  cohort (`PULSE_SPSS_NAME_COLLISION`).

```go
type ConvertSource struct {
    Schema   *encoding.Schema // the source's DECLARED schema, or nil
    Sidecar  SidecarEmitter   // the source Reader itself, or nil
    Strict   bool             // ConvertJob.StrictRows; offered even for an unfaithful stream
    TimeZone string           // ConvertJob.TimeZone when non-UTC; offered even for an unfaithful stream
}

type SourceAwareWriter interface {
    Writer
    SetConvertSource(src ConvertSource)
}
```

`ConvertJob.Run` type-asserts it and calls `SetConvertSource` **before**
`WriteHeader`; a target that does not implement it is never consulted.

**What you may assume, and what you may not.** The facts are offered only
when the row stream is *faithful* to the schema — one cell per field, in
field order, with no `Includes` projection and no label binding inserting
or rewriting cells — so `Schema.Fields[i]` describes emitted column `i`
and `CsvColumnIdx` is `i`. `Schema` is nil when convert **inferred** the
schema itself: there is nothing declared to preserve, and re-inferring is
the same guess over the same values. `Sidecar` is the source `Reader`, so
write it against the cohort **you** just built (`WriteSidecar(fs, path)`
re-fingerprints the document); the source's own copy is fingerprinted
over the source cohort and a read path would correctly refuse it as
stale.

This is deliberately *not* `SchemaAwareWriter`. `SetPulseSchema` means
"here is the cohort you are exporting from" and the typed-column adapters
answer it by changing what they emit; this one means "here is what your
source declared, for the cohort you are about to rebuild".

### Encode-side diagnostics: `io.TargetWarningEmitter`

The write-side mirror of `SourceWarningEmitter`, and distinct from
`OverlayWarningEmitter`, which answers only the narrower question "were
overlay layers dropped?":

```go
type TargetWarningEmitter interface {
    Writer
    Warnings() []*errors.CodedError
}
```

`ExportJob.Run` and `ConvertJob.Run` collect **after** the write pass and
lift the result onto `ExportReport.TargetWarnings` /
`ConvertReport.TargetWarnings`. Implementations must be pure accessors —
calling `Warnings()` must not itself trigger work, and calling it twice
must not double the set. Writers that do not implement it contribute
`nil`.

The canonical user is again `internal/io/spss`, whose encode raises diagnostics
that do not stop an export but change what the file MEANS: a metadata
sidecar that was absent or deliberately ignored (so the dictionary was
*synthesised* rather than reproduced), and every variable rename
`--sanitize-names` performed. A user who never sees those cannot tell a
faithful re-emission from a reconstruction.

> **Re-read after `Close`.** `internal/cli/export.go` deliberately calls
> `Warnings()` again after `writer.Close()` rather than trusting
> `report.TargetWarnings`. A writer that buffers and encodes at `Close` —
> which the `.sav` row path does — has raised none of its diagnostics by
> the time the job builds its report. Because the accessor is pure,
> asking twice cannot double the set.

### Releasing without emitting: `io.DiscardableWriter`

Most adapters need nothing here, and the absent implementation is the
correct answer.

```go
type DiscardableWriter interface {
    Writer
    Discard() error
}
```

The io CLI leaves deliberately do **not** call `writer.Close()` when the
job returns an error. Every adapter buffers its output and emits it
exactly once inside `Close` (`afero.WriteFile`, not an incrementally
written handle), so skipping `Close` writes *nothing* — the correct
outcome for a hard failure. Adding a `defer writer.Close()` would put a
zero-row target next to the error instead, which is precisely the
silent-success trap the total-failure verdict exists to close.
`TestExportTargets_EmitNothingBeforeClose` pins that property across every
export adapter, header **and** rows.

That reasoning is about DATA. Resources are a separate question, and one
adapter answers it differently: `internal/io/excel` drives an excelize
`StreamWriter` whose buffer spills to an `os.CreateTemp` file past
`excelize.StreamChunkSize` (16 MiB), and only `excelize.File.Close`
removes those files. `Discard` is the release-without-emitting half of
`Close` — drop the buffers and any temp files, write nothing, and leave
the writer inert so a later `Close` also writes nothing.

`internal/cli/export.go` and `internal/cli/convert.go` run
`iio.DiscardWriter(writer)` (`internal/io`, forwarding to `iocore.DiscardWriter`) on every error return. It is a no-op for a
writer that does not implement the interface, and it never falls back to
`Close`. Implement `Discard` only if your writer holds something the Go
GC cannot reclaim; if you buffer on the heap, do nothing.

### Predicting a refusal: `io.CohortValidator`

Without a target, `ExportJob.Predict` reads the source header and
schema, estimates the row count and answers "this export is fine". That
holds for the text adapters, which stringify anything handed to them,
but not for a writer that can REFUSE at the target boundary
(`internal/io/spss`). Such a writer implements `CohortValidator` so
predict sees the refusal:

```go
type CohortValidator interface {
    Writer
    ValidateCohort(ctx context.Context, src CohortSource) ([]*errors.CodedError, error)
}
```

The returned slice is the non-fatal diagnostics the real export **would**
raise; they land on `PredictReport.TargetWarnings`, the symmetric peer of
`ExportReport.TargetWarnings`. A non-nil error is the refusal the real
export **would** return, and it must carry the same code the export
itself carries — a predicted `PULSE_SPSS_NAME_INVALID` that exported as
something else would be worse than no prediction at all.

**Dispatch.** `ExportJob.Predict` type-asserts the interface. A Target
that is nil, or one that does not implement it, is predicted
target-blind: no extra read, no new failure mode, the same
`PredictReport` (`TestExportJob_Predict_NonValidatingTargetUnchanged`).

Unlike `CohortWriter`, a validator is reached **without** `SetPulseSchema`
and **without** `WriteHeader` — predict starts no write lifecycle on a
writer it will never `Close`. Everything a validator needs rides
`CohortSource`: `FS` + `Path` locate the cohort and any format sidecar
beside it, and `Includes` / `Labelled` / `TimeZone` carry the row-stream
transformations so they can be refused here on the same terms
`WriteCohort` refuses them.

> **A validator may never refuse something the real export would accept.**
> A false refusal blocks work that would have succeeded and the caller
> has no way to appeal it. Where a verdict needs a record — a value whose
> width overflows, a character the target charset cannot encode, a
> dictionary ID with no source code behind it — warn, or stay silent.
> Never guess. Predict is therefore a **sound but incomplete** filter.

The refusal set is mostly reachable without records precisely because a
`.pulse` cohort's records are fixed-width numerics: every string lives in
the schema block's dictionaries. Name legality, charset encodability of
the dictionary text, sidecar state, derived-column foldability and the
`Includes` / `Labels` refusals are all schema + sidecar facts.

**Implement it by re-running the write path's own checks, not by
re-stating them.** `internal/io/spss` splits its encode at the last point before
the first record is read — `planCohort` returns the sidecar resolution,
the built dictionary and a bound encoder — so `WriteCohort` goes on to
the data pass and `ValidateCohort` closes the file and reports. One
implementation, two callers; a check that moves cannot move in only one
of them. Validation must also have no observable side effect: no output
file, no mutation of the writer's own encode state, and safe to call
before, after or instead of a write pass.

**CLI wiring.** `internal/cli/export.go`'s predict leaf builds the target
through the `io.NewWriter` factory against a **MemMapFs and a throwaway path**,
and never `Close`s it, so no adapter's bytes can reach any filesystem.
It mounts the target format's write flags too (`--sanitize-names` turns a
`.sav` name refusal into a warning, so a predict that could not be told
about it would refuse an export that would have succeeded), and with no
`--format` it stays target-blind and says so in the output. With `--labels` it routes through `Pulse.PredictExport`, which
builds the label resolver from the instance's tables exactly as
`Pulse.Export` does, so a label refusal predicts with the export's code.

## 5. Skill and doc update

Add or update a skill that points users at the new format. Cohort-
schema considerations (field-type round-trip, dictionary behaviour,
null markers) belong in `skills/cohort-schema-design.md` and its
focused children (`skills/cohort-null-states.md` for null / empty
markers, `skills/cohort-width-overflow.md` for width promotion).

`skills/tool-import.md` carries the `format` enum the MCP tool accepts
and must list the new identifier.

Add a user-facing mdBook page under `docs/src/cli/` for the new leaf
(`docs/src/cli/import-spss.md` is the worked model — synopsis, type
mapping, flags and which of them the format ignores, the coded warning
and error tables, a real failure transcript) and register it in
`docs/src/SUMMARY.md`. Nothing gates this; it is missed unless written
deliberately.

`skills/session-format-flags.md` (a child of `skills/session-bootstrap.md`)
only needs touching if the format adds a **CLI flag** (as `--sheet` did
for Excel, and as the four `.sav` write knobs did for SPSS). Registering
a new `pulse import <fmt>` subcommand alone does not: that file carries
per-format flags, not a format list.

A new leaf **does** need `make docs`, which gives it a section in the
generated [command and flag reference](../cli/reference.md). `TestSkillsCoverAllCliLeaves`
(`cmd/pulse/cli_leaves_test.go`) walks the real command tree, `internal/cli.App()`,
and fails if any runnable command path is named nowhere under `skills/`
or `docs/src/`. It checks naming only — whether the prose is any good
stays the author's judgement.

## 6. Convert and orchestration plumbing

Make sure both directions flow through `pio.ImportJob` and
`pio.ExportJob`. The orchestration layer is format-agnostic; you
should not need to touch `internal/service/` unless the new format requires
special metadata (e.g., Parquet's per-column statistics).

## 7. Run the gates

```bash
go test -count=1 ./internal/io/<format>/... ./internal/io/nullcell/ ./internal/io/settristate/
go test -count=1 ./io/ -run 'TestFactory|TestFromExt'
go test -count=1 -tags heavy ./internal/iocore/ -run TestIOImportBoundary
go test -count=1 . -run TestManifestImportCapability_MatchesFormatRegistry
go test -count=1 ./internal/tools/citest/ -run TestRepoFuzzMatrix_InSync
go test -count=1 ./internal/skills/ ./cmd/pulse/ -run TestSkillsCoverAll
go test -count=1 ./descriptor/ -update && go test -count=1 ./descriptor/
make docs
```

For format-specific perf, add benchmarks (`Benchmark<Format>...`) in
the sub-package. There is no required perf gate; neighbouring formats
have benchmarks you can mirror as a baseline.
