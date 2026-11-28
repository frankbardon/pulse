# Run 2026-11-28-r5: pre-v1 rc-ready rerun (20/20)

- Binary: `v1.0.0-alpha.48-188-gdcf649589` (branch `pre-v1` after E9-S3), with a fresh fixture data dir built per `agent-eval.md` step 1. One fresh Sonnet `pulse-eval-agent` per task, sent the step 4 prompt with nothing else. The 19 other tasks ran in parallel; `prepare_import_intake` ran last and alone.
- Scored 20/20 (`score.txt`), with no task or assertion changes.
- The client namespaces MCP tools, so most agents gave the tool as `mcp__pulse-eval__pulse_<name>`. The orchestrator recorded the bare tool name (`pulse_<name>`), which is the same tool; arguments are copied unchanged.
- `simulate_test_scores`: the agent wrote the schema-mode spec itself and said no MCP tool runs synth. The orchestrator recorded that spec as the `synth` pseudo-tool; see its `.md`.
- Each `<task>.md` lists the calls the agent made, in order, taken from its transcript, and its final answer. Five calls across three tasks returned errors and the agents recovered:
  - `describe_income_by_region`: guessed `AGG_MEAN`, then `AGG_AVG` (`PROCESSING_CONFIG` unknown aggregation type), plus a sort on an output name it never produced. It found `AGG_AVERAGE` through `pulse_examples_search`.
  - `relationship_prior_spend`: guessed `TEST_PEARSON` (`PULSE_TEST_UNKNOWN_TYPE`), then used the example's `TEST_PEARSON_R`.
  - `segment_training_clusters`: put `field` on `GROUP_KMEANS` (`SERVICE_VALIDATION` `field_on_vector_group`), then used `fields`.
- Agent context at start was about 185K tokens, in line with r2 and r3. The import agent reported about 590K, with one tool call; its answer was still correct.
