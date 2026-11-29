# distribution_income_skew

4 calls, 0 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_examples_search` {"query": "skewness"}
3. `pulse_examples_get` {"name": "shape_moments"}
4. `pulse_process` {"aggregations": [{"type": "AGG_AVERAGE", "field": "income", "label": "mean_income"}, {"type": "AGG_STDDEV", "field": "income", "label": "stddev_income"}, {"typ

Submission: `{"tool": "pulse_process", "arguments": {"cohort": {"filename": "customers.pulse"}, "aggregations": [{"type": "AGG_AVERAGE", "field": "income", "label": "mean_income"}, {"type": "AGG_STDDEV", "field": "income", "label": "stddev_income"}, {"type": "AGG_SKEWNESS", "field": "income", "label": "skew_income"}, {"type": "AGG_KURTOSIS", "field": "income", "label": "kurt_income"}], "return": {"preset": "standard", "precision": 4}}}`

## Agent answer

Customer income is lopsided, with a long tail of high earners. In customers.pulse (200 customers), income has skewness 1.603, so it is strongly right-skewed. Excess kurtosis is 2.991, so extreme incomes are far more common than a bell curve would predict. The mean is about 43,780 and the standard deviation about 27,210, roughly 0.62 of the mean, which also points to a wide, lopsided spread. The median and percentiles would show the pull of the tail more directly, but I did not compute them.

Tool call that answers the question:
{"tool": "mcp__pulse-eval__pulse_process", "arguments": {"cohort": {"filename": "customers.pulse"}, "aggregations": [{"type": "AGG_AVERAGE", "field": "income", "label": "mean_income"}, {"type": "AGG_STDDEV", "field": "income", "label": "stddev_income"}, {"type": "AGG_SKEWNESS", "field": "income", "label": "skew_income"}, {"type": "AGG_KURTOSIS", "field": "income", "label": "kurt_income"}], "return": {"preset": "standard", "precision": 4}}}
