# compare_segment_conversion

4 calls, 0 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_examples_search` {"query": "chi square"}
3. `pulse_examples_get` {"name": "chi_square_independence"}
4. `pulse_process` {"cohort": {"filename": "experiment.pulse"}, "tests": [{"type": "TEST_CHISQ", "rows": "segment", "cols": "converted", "alpha": 0.05, "label": "segment_vs_conver

Submission: `{"tool": "pulse_process", "arguments": {"cohort": {"filename": "experiment.pulse"}, "tests": [{"type": "TEST_CHISQ", "rows": "segment", "cols": "converted", "alpha": 0.05, "label": "segment_vs_converted"}]}}`

## Agent answer

Yes, conversion differs by segment. The gaps are very unlikely to be luck.

I ran a chi-square independence test of segment against converted on experiment.pulse (400 rows). It gave chi-square 35.85 on 2 degrees of freedom, p ≈ 1.6e-8, which rejects the null at alpha 0.05. Cramer's V is about 0.30, a moderate association. I did not look at the per-segment conversion rates, so I can't say which segment is highest or lowest.

Tool call that answers the question:
{"tool": "mcp__pulse-eval__pulse_process", "arguments": {"cohort": {"filename": "experiment.pulse"}, "tests": [{"type": "TEST_CHISQ", "rows": "segment", "cols": "converted", "alpha": 0.05, "label": "segment_vs_converted"}]}}
