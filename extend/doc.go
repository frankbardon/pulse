// Package extend is the public contract for authoring Pulse extension
// operators. An embedder implements the interfaces here, wraps them in
// the matching registration struct on the root package (for example
// pulse.AggregatorRegistration) and passes them through
// pulse.Options.Extensions. Pulse adapts every extend operator onto its
// internal engine at pulse.New time; predict, manifest, MCP and the
// runtime then treat it exactly like a built-in.
//
// The package is a leaf contract: it imports only the public encoding,
// types, errors and linalg packages plus the standard library, never
// the engine. Nothing here executes a request.
//
// # Reuse contract
//
// The engine decodes rows into reusable buffers. A Record handed to an
// operator method, and a Rows view handed to a buffered call, are valid
// ONLY for the duration of that call:
//
//   - never retain a Record or a Rows past the call that received it —
//     copy out the values you need instead (encoding.SetMask and
//     encoding.Decimal128 are plain values and safe to keep);
//   - never mutate anything reachable from a Record, including the
//     *encoding.Schema returned by Record.Schema;
//   - Record and Rows are consumer-only interfaces. Pulse implements
//     them; embedders call them. Methods may be added to either in a
//     minor release, so an embedder-side implementation (outside tests)
//     is not covered by the compatibility promise.
//
// # Reading values
//
// Record accessors never return an error; every "no value here" answer
// is a false second return. The silent cases worth knowing:
//
//   - NumericValue is false for a null field, a missing or projected-out
//     field, AND every set-typed field (set_u8 .. set_u256). Read sets
//     through SetMaskValue.
//   - A categorical field's NumericValue is its dictionary INDEX, not a
//     label; StringValue resolves the label.
//   - date is epoch DAYS; datetime is epoch SECONDS. Both arrive through
//     NumericValue and are never interchangeable.
//   - NumericValue on a u64 field is a float64 echo, so values above
//     2^53 lose precision through it; Uint64Value returns the exact
//     stored word on every decode path (null is (0, false)).
//   - decimal128 values need DecimalValue for exact precision;
//     NumericValue returns only a rounded float echo.
//   - A vector field (vec_f32 / vec_f64) is false through NumericValue
//     (read it with VectorValue), but its element member "f[k]" — the
//     name a vector-input slot hands the factory for a native vector —
//     reads element k (1-based); a NaN element or a null vector is a
//     null member, exactly as for the scalar-column twin.
//   - A decimal128 target does not change an aggregator's path. A
//     registration declaring Streamable: true streams a decimal field
//     like any other: UpdateRow sees decimal fields via DecimalValue,
//     exactly as the buffered Aggregate does. (Built-in aggregators
//     over decimal128 run buffered; that rule is theirs, not the
//     contract's.)
//
// # Optional siblings
//
// A factory returns the category's base interface (Aggregator, …). The
// engine type-asserts the returned value for optional siblings
// (OnlineAggregator, RichAggregator, …) and takes the faster or richer
// path when they are present. A registration that declares a streaming
// tier (Streamable: true, or an attribute Mode of row_local / two_pass)
// MUST return a value implementing the streaming sibling; pulse.New
// probes aggregator, grouper and attribute factories and rejects a
// mismatch with PULSE_EXTENSION_STREAMABLE_MISMATCH.
//
// A sibling may also declare an ordering rather than a faster path: a
// grouper value implementing KeyRanker emits its buckets by rank on
// every arm instead of in string order. Its rank must derive from the
// key and the grouper's configuration only, because the engine ranks
// keys on fresh instances built from the same spec.
//
// # Matrix operators
//
// A MAT_* extension (MatrixOperator, built by a MatrixFactory) is
// finalize-only: the engine folds the member columns into per-block
// linalg.CoMoment state, merges the blocks through its fixed merge tree
// and calls Finalize once per result (once per group bucket) with the
// merged, READ-ONLY co-moment in MatrixInput — plus the admitted rows
// (MatrixRows) when the registration declares Streamable: false. The
// operator returns the result's parts in MatrixOutput (primary,
// auxiliary, vectors, scalars, warnings, components) and builds its
// matrices with MatrixInput.Square / Rect. Accumulation never leaves
// the engine, so a pure Finalize is bit-identical across every worker
// count and shard split; the engine's block merge itself is not part
// of the contract.
//
// Engine-only capabilities are deliberately absent: component emission
// rides a registration's ComponentsFunc (or the operator's own
// Components() method), never a Meta* interface, and the engine's
// merge, fused-crosstab and registry-injection hooks are not part of
// the contract.
package extend
