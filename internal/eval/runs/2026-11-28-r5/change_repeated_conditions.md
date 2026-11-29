# change_repeated_conditions

5 calls, 0 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_examples_search` {"query": "repeated measures"}
3. `pulse_inspect` {"path": "repeated_measures.pulse"}
4. `pulse_examples_get` {"name": "rm_anova_three_conditions"}
5. `pulse_process` {"aggregations": [{"type": "AGG_AVERAGE", "field": "metric", "label": "avg_metric"}], "cohort": {"filename": "repeated_measures.pulse"}, "tests": [{"type": "TES

Submission: `{"tool": "pulse_process", "arguments": {"aggregations": [{"type": "AGG_AVERAGE", "field": "metric", "label": "avg_metric"}], "cohort": {"filename": "repeated_measures.pulse"}, "tests": [{"type": "TEST_ANOVA_RM", "field": "metric", "split_by": "condition", "subject_field": "subject_id", "alpha": 0.05, "label": "metric_rm_anova"}]}}`

## Agent answer

Yes, the measurements changed across the three conditions. A one-way repeated-measures ANOVA on repeated_measures.pulse (40 subjects x 3 conditions) gave F = 545.15, df = 2, p = 1.4e-46, so the null of no change is rejected at alpha 0.05. The effect is very large (partial eta squared 0.933). The overall mean metric is 22.87. I did not run pairwise comparisons, so this shows that the conditions differ but not which pairs do.

Tool call that answers the question:
{"tool": "mcp__pulse-eval__pulse_process", "arguments": {"aggregations": [{"type": "AGG_AVERAGE", "field": "metric", "label": "avg_metric"}], "cohort": {"filename": "repeated_measures.pulse"}, "tests": [{"type": "TEST_ANOVA_RM", "field": "metric", "split_by": "condition", "subject_field": "subject_id", "alpha": 0.05, "label": "metric_rm_anova"}]}}
