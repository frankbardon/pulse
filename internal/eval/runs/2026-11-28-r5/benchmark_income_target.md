# benchmark_income_target

3 calls, 0 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_examples_get` {"name": "t_test_one_sample"}
3. `pulse_process` {"cohort": {"filename": "customers.pulse"}, "aggregations": [{"type": "AGG_AVERAGE", "field": "income", "label": "avg_income"}, {"type": "AGG_COUNT", "field": "

Submission: `{"tool": "pulse_process", "arguments": {"cohort": {"filename": "customers.pulse"}, "aggregations": [{"type": "AGG_AVERAGE", "field": "income", "label": "avg_income"}, {"type": "AGG_COUNT", "field": "income", "label": "n"}], "tests": [{"type": "TEST_T", "field": "income", "alpha": 0.05, "label": "income_vs_35000", "params": {"mu": 35000}}], "return": {"precision": 4}}}`

## Agent answer

The real average is clearly above 35,000, and the gap is very unlikely to be noise.

I ran a one-sample t-test of `income` in customers.pulse (200 customers) against 35,000.
- **Average income:** about 43,780.
- **95% confidence interval:** roughly 39,980 to 47,580. The whole interval sits above 35,000.
- **Test result:** t = 4.55 on 199 degrees of freedom, p = 9.3e-6, so the null of a 35,000 mean is rejected at alpha 0.05.
- **Effect size:** Cohen's d is about 0.32, a small-to-medium gap relative to how much individual incomes vary.

Individual customers still vary widely (variance about 7.4e8), so many earn less than 35,000 even though the average clears it.

The tool call that answers the question:

{"tool": "mcp__pulse-eval__pulse_process", "arguments": {"cohort": {"filename": "customers.pulse"}, "aggregations": [{"type": "AGG_AVERAGE", "field": "income", "label": "avg_income"}, {"type": "AGG_COUNT", "field": "income", "label": "n"}], "tests": [{"type": "TEST_T", "field": "income", "alpha": 0.05, "label": "income_vs_35000", "params": {"mu": 35000}}], "return": {"precision": 4}}}
