---
name: response-shaping-compute
description: What a `return` selection saves — an excluded response part is never computed (nor validated), which kept consumers veto the skip, and why predict is the validator. Topical design; the `return` block itself in response-shaping.
kind: design
type: guide
applies_to: process, compose, predict
covers: [return, compute plan, excluded not computed]
---

# Excluded means not computed

An excluded `components` part (aggregations incl. `groups`, groupers, filterers, run) is never computed — the run does less work, not just the wire. <!-- feature: capability:matrices -->An excluded `matrices` slot is never accumulated (unless `components.matrices` is kept), and an excluded `auxiliary`, `scalars` or `vectors` is never built. <!-- /feature -->An excluded overlay layer, test or post-test is never computed<!-- feature: capability:multiplicity -->, unless a multiplicity family claims it<!-- /feature -->; excluded regressions are never fitted. **Not computed means not validated:** an excluded part raises no refusal or warning (`PULSE_OVERLAY_COMPONENTS_REQUIRED`, `PULSE_TEST_*`, `PROCESSING_REGRESSION_*`) — predict stays the validator, so predict first. A kept overlay that reads components keeps them computed, still pruned from the wire. Kept figures never change, and the execution path is chosen from the full request.

## See

`response-shaping`, `response-components`, `request-envelope`.
