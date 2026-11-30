---
name: facet-overlays
description: FACET-host overlays — population-comparison layers on a FacetSchema result (FacetRequest.Overlays), the legal kinds and their host arms, the shared Ref.Population contract, the set-host refusal, streamability and warnings. Per-OVERLAY math in op-overlay-* atomics.
type: guide
kind: design
applies_to: facet
covers: [FacetRequest.Overlays, FacetResult.Overlays, OVERLAY_INDEX_VS_POP, OVERLAY_ZSCORE_VS_POP, OVERLAY_CHISQ_VS_POP, OVERLAY_KS_VS_POP]
requires: [capability:facet]
---

# Facet overlays

`FacetRequest.Overlays` adds population-comparison statistics to a `FacetSchema` run (endpoint, field kinds and streamability: `facet-design`). Each `OverlaySpec` yields one `OverlayLayer` in `FacetResult.Overlays`, in slot order. Legal kinds: manifest `facet.supported_overlay_kinds`, all against a `Ref.Population` cohort:

| Kind | Shape | Stream | Host arm | Computes |
|---|---|---|---|---|
<!-- feature: OVERLAY_INDEX_VS_POP -->
| `OVERLAY_INDEX_VS_POP` | per-value series | yes | discrete or numeric | `(subset_freq / pop_freq) * 100` per value/bin |
<!-- /feature -->
<!-- feature: OVERLAY_ZSCORE_VS_POP -->
| `OVERLAY_ZSCORE_VS_POP` | per-value series | yes | discrete or numeric | `(subset_freq - pop_mean) / pop_sd` |
<!-- /feature -->
<!-- feature: OVERLAY_CHISQ_VS_POP -->
| `OVERLAY_CHISQ_VS_POP` | scalar | buffered | discrete only | χ² goodness-of-fit + df + p-value |
<!-- /feature -->
<!-- feature: OVERLAY_KS_VS_POP -->
| `OVERLAY_KS_VS_POP` | scalar | buffered | numeric only | KS D-statistic + `ks.test` p-value |
<!-- /feature -->

```jsonc
{
  "cohort":   {"filename": "subset.pulse"},
  "fields":   ["region"],
  "overlays": [{"kind": "<FACET-host kind>", "scope": "group",
                "ref": {"population": {"cohort": "population.pulse"}},
                "params": {"field": "region"}}]
}
```

## Common contract

- `ref.population` REQUIRED (`cohort` names the comparison `.pulse`, resolved like the host's: under its `data_dir`); any other family ⇒ `PULSE_OVERLAY_REF_INCOMPATIBLE_WITH_SHAPE`.
- `scope: group` only; `level` / `within` 0 (non-zero ⇒ `_LEVEL_OUT_OF_RANGE`).
- A set `weight` ⇒ `PULSE_WEIGHT_UNSUPPORTED` (facets are never weighted).
- Host field via `params.field`; omit only when the facet lists one field (else `PULSE_OVERLAY_PARAM_MISSING`); an unlisted one ⇒ `PULSE_OVERLAY_FIELD_UNKNOWN` (`available_fields`).
- A discrete-only kind on a numeric field or a numeric-only kind on a discrete one ⇒ `_REF_INCOMPATIBLE_WITH_SHAPE`.
- The run facets the population too, with the same `numeric_percentiles` / `include_histogram`.

## Set host fields

A `set_*` field facets as Kind `set`, but every built-in FACET-host kind refuses it as a host: `PULSE_OVERLAY_REF_INCOMPATIBLE_WITH_SHAPE`, details `{index, kind, field, type}`, raised by predict and the run alike. Member counts are multi-response — a record counts once per member it holds — so they are not a distribution to compare with a population. Facet the set field without the overlay. A `datetime` host is numeric (epoch seconds) and takes the numeric-arm kinds.

## Mixing kinds, warnings

Mixing streamable + buffered kinds runs buffered, same math. Same cohort may serve as host + population (recursion strips `Filterers`). Warning codes: `PULSE_OVERLAY_REF_ZERO` (per entry for the series kinds; once per layer for a degenerate population on the scalar tests), `PULSE_OVERLAY_EXPECTED_LOW` (the χ² kind when any expected cell is `< 5`).

<!-- feature: capability:multiplicity -->
## Multiplicity

Facet overlay specs take `multiplicity` (family `layer`); each layer is corrected alone (`multiplicity-correction`).
<!-- /feature -->

## See

`facet-design` (the endpoint) · `overlay-system` (overlay framework) · `statistical-testing` (row-level χ² / KS) · `op-overlay-index-vs-pop` · `op-overlay-zscore-vs-pop` · `op-overlay-chisq-vs-pop` · `op-overlay-ks-vs-pop` · `pulse_examples_search tags=[facet, overlay]`.
