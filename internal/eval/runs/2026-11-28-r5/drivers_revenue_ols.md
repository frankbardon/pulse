# drivers_revenue_ols

4 calls, 0 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_examples_search` {"query": "ols regression"}
3. `pulse_examples_get` {"name": "clustered_covariance"}
4. `pulse_process` {"cohort": {"filename": "experiment.pulse"}, "regressions": [{"type": "REG_OLS", "name": "revenue_both", "target": "revenue", "predictors": ["revenue_before", "

Submission: `{"tool": "pulse_process", "arguments": {"cohort": {"filename": "experiment.pulse"}, "regressions": [{"type": "REG_OLS", "name": "revenue_both", "target": "revenue", "predictors": ["revenue_before", "session_minutes"]}], "return": {"precision": 4}}}`

## Agent answer

Both predict revenue, but prior spending is far stronger. I ran OLS of revenue on revenue_before and session_minutes over experiment.pulse (400 rows). The fit had R2 = 0.936.
- revenue_before: coefficient 1.214, 95% CI 1.18 to 1.25, p about 1e-239. This is the dominant predictor.
- session_minutes: coefficient 0.273, 95% CI 0.08 to 0.46, p = 0.0048. It is significant but adds a small effect once prior spend is in the model.

This is an association in this data, not a causal effect. I did not fit the two predictors separately, so I have no single-predictor R2 to compare.

Tool call that answers the question:
{"tool": "mcp__pulse-eval__pulse_process", "arguments": {"cohort": {"filename": "experiment.pulse"}, "regressions": [{"type": "REG_OLS", "name": "revenue_both", "target": "revenue", "predictors": ["revenue_before", "session_minutes"]}], "return": {"precision": 4}}}
