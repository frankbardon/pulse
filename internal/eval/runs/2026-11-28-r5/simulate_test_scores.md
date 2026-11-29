# simulate_test_scores

3 calls, 0 with errors:

1. `pulse_examples_search` {"query": "synth"}
2. `pulse_skills_list` {}
3. `pulse_skills_get` {"name": "synthetic-data"}

Submission: the agent wrote a schema-mode synth spec but no MCP tool runs synth, so it could not run it. The orchestrator recorded the agent's own spec as the `synth` pseudo-tool, with the agent's `scores.pulse` out and `--seed 42` (`simulate_test_scores.json`). Nothing was completed or changed.

## Agent answer

I did not create scores.pulse. This server has no tool that can generate synthetic data. The `synthetic-data` skill says so directly: "No MCP tool runs synth: an MCP-only agent can author the spec but not run it." The other tools I checked can't substitute. `pulse_import` needs an existing source file, and `pulse_materialize` needs an existing source cohort. So there is no valid MCP tool call that answers the question, and I won't give a made-up one.

The spec below is written from the skill's documented schema-mode shape. I have not run it or checked it against a validator.

Spec (save as spec.json):
{"row_count": 500, "fields": [{"name": "id", "type": "u32", "distribution": "monotonic_from", "params": {"start": 1}}, {"name": "score", "type": "f64", "distribution": "uniform", "params": {"min": 0, "max": 100}}]}

Notes on the spec:
- `monotonic_from` gives ids 1 to 500 with no gaps.
- `uniform` is documented as the half-open range [min, max). If you want exactly 100 to be possible, that needs a different choice, such as a clamped `normal` or a rounded integer type.

CLI command that would create the file (run it by hand):
pulse synth from-schema -s spec.json -o scores.pulse --seed 42

The same spec also runs through the library call `Pulse.Synth`.
