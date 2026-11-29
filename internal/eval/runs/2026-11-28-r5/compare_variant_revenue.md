# compare_variant_revenue

5 calls, 0 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_examples_search` {"query": "t test two groups"}
3. `pulse_facet` {"path": "experiment.pulse", "field": "treatment"}
4. `pulse_examples_get` {"name": "t_test_two_sample"}
5. `pulse_process` {"aggregations": [{"type": "AGG_AVERAGE", "field": "revenue", "label": "avg_revenue"}], "cohort": {"filename": "experiment.pulse"}, "return": {"precision": 4}, 

Submission: `{"tool": "pulse_process", "arguments": {"aggregations": [{"type": "AGG_AVERAGE", "field": "revenue", "label": "avg_revenue"}], "cohort": {"filename": "experiment.pulse"}, "return": {"precision": 4}, "tests": [{"type": "TEST_T", "field": "revenue", "split_by": "treatment", "alpha": 0.05, "label": "revenue_treatment_ttest"}]}}`

## Agent answer

Yes. The variant arm brought in more revenue than control, and the gap is larger than chance would explain.

I ran a Welch two-sample t-test on revenue split by treatment, using the experiment.pulse cohort (400 rows):
- Mean revenue was 164.5 for variant (n=207) and 138.1 for control (n=193), a gap of about 26.4 per person.
- t = -3.158, df about 397.6, two-sided p = 0.0017, which is well below alpha 0.05, so the null of equal means is rejected.
- The 95% CI for the difference is -42.83 to -9.96. The sign is negative because the difference is control minus variant, and the interval excludes zero.
- Cohen's d is about 0.31, a small-to-moderate effect, so the two arms still overlap heavily.

The test is two-sided, so it shows a difference in means rather than a one-sided "more than" test. The variant direction is clear from the means.

Tool call that answers the question:
{"tool": "mcp__pulse-eval__pulse_process", "arguments": {"aggregations": [{"type": "AGG_AVERAGE", "field": "revenue", "label": "avg_revenue"}], "cohort": {"filename": "experiment.pulse"}, "return": {"precision": 4}, "tests": [{"type": "TEST_T", "field": "revenue", "split_by": "treatment", "alpha": 0.05, "label": "revenue_treatment_ttest"}]}}
