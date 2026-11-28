# lookup_experiment_unit

2 calls, 0 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_lookup` {"cohort": {"filename": "experiment.pulse"}, "field": "id", "value": "42"}

Submission: `{"tool": "pulse_lookup", "arguments": {"cohort": {"filename": "experiment.pulse"}, "field": "id", "value": "42"}}`

## Agent answer

Experiment unit 42 (cohort experiment.pulse) was in the control arm (treatment = control), region south, segment segment_a. Their revenue was 86.32, up from revenue_before of 84.29. The rest of the record: converted = no, session_minutes = 17.56, period = 2026-01-09.

Tool call that answers the question:
{"tool": "mcp__pulse-eval__pulse_lookup", "arguments": {"cohort": {"filename": "experiment.pulse"}, "field": "id", "value": "42"}}
