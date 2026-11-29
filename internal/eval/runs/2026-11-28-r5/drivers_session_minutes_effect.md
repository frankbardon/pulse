# drivers_session_minutes_effect

3 calls, 0 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_examples_search` {"query": "ols regression"}
3. `pulse_process` {"cohort": {"filename": "experiment.pulse"}, "regressions": [{"type": "REG_OLS", "target": "revenue", "predictors": ["revenue_before", "session_minutes"]}]}

Submission: `{"tool": "pulse_process", "arguments": {"cohort": {"filename": "experiment.pulse"}, "regressions": [{"type": "REG_OLS", "target": "revenue", "predictors": ["revenue_before", "session_minutes"]}]}}`

## Agent answer

Controlling for pre-experiment spend (revenue_before), each extra session minute goes with about 0.273 more revenue. The 95% CI is 0.084 to 0.462, SE 0.096, p = 0.0048. So the effect is statistically real but small. Revenue_before's coefficient is 1.21, and the model R2 is 0.936 (n=400, experiment.pulse). This is an association, not a causal effect.

Tool call:
{"tool": "mcp__pulse-eval__pulse_process", "arguments": {"cohort": {"filename": "experiment.pulse"}, "regressions": [{"type": "REG_OLS", "target": "revenue", "predictors": ["revenue_before", "session_minutes"]}]}}
