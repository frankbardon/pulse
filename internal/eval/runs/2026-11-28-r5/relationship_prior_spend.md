# relationship_prior_spend

5 calls, 1 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_process` {"cohort": {"filename": "experiment.pulse"}, "tests": [{"type": "TEST_PEARSON", "field": "revenue_before", "field2": "revenue"}]} — **error:** {"code":"PULSE_TEST_UNKNOWN_TYPE","message":"test type TEST_PEARSON is not registered as a row test","details":{"tier":"tests","type":"TEST_PEARSON"}}
3. `pulse_examples_search` {"query": "correlation"}
4. `pulse_examples_get` {"name": "pearson_correlation"}
5. `pulse_process` {"aggregations": [{"type": "AGG_COUNT", "field": "revenue", "label": "n"}], "cohort": {"filename": "experiment.pulse"}, "return": {"precision": 4}, "tests": [{"

Submission: `{"tool": "pulse_process", "arguments": {"aggregations": [{"type": "AGG_COUNT", "field": "revenue", "label": "n"}], "cohort": {"filename": "experiment.pulse"}, "return": {"precision": 4}, "tests": [{"type": "TEST_PEARSON_R", "field": "revenue", "field2": "revenue_before", "alpha": 0.05, "label": "revenue_pre_post_pearson"}]}}`

## Agent answer

Yes. In experiment.pulse (n=400), customers who spent more before the experiment also spend more during it, and the link is very strong. Pearson r between revenue_before and revenue is 0.967 (95% CI 0.960 to 0.973, df 398, p about 1.8e-238, t=75.7). That is close to a perfect straight-line relationship. It shows the two measures move together. It does not show cause, and it says nothing about whether spending rose overall.

Answering tool call:
{"tool": "mcp__pulse-eval__pulse_process", "arguments": {"aggregations": [{"type": "AGG_COUNT", "field": "revenue", "label": "n"}], "cohort": {"filename": "experiment.pulse"}, "return": {"precision": 4}, "tests": [{"type": "TEST_PEARSON_R", "field": "revenue", "field2": "revenue_before", "alpha": 0.05, "label": "revenue_pre_post_pearson"}]}}
