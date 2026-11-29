# segment_revenue_bands

4 calls, 0 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_examples_search` {"query": "quartile"}
3. `pulse_examples_get` {"name": "group_quantile_income"}
4. `pulse_process` {"cohort": {"filename": "experiment.pulse"}, "groups": [{"type": "GROUP_QUANTILE", "field": "revenue", "interval": 4}], "aggregations": [{"type": "AGG_COUNT", "

Submission: `{"tool": "pulse_process", "arguments": {"cohort": {"filename": "experiment.pulse"}, "groups": [{"type": "GROUP_QUANTILE", "field": "revenue", "interval": 4}], "aggregations": [{"type": "AGG_COUNT", "field": "id", "label": "n"}, {"type": "AGG_AVERAGE", "field": "session_minutes", "label": "avg_session_minutes"}]}}`

## Agent answer

I split the 400 people in experiment.pulse into four equal bands of 100 by revenue (Q1 is the lowest spenders, Q4 the highest) and averaged session_minutes in each.

| Band | n | Avg session minutes |
|---|---|---|
| Q1 (lowest) | 100 | 13.354 |
| Q2 | 100 | 14.136 |
| Q3 | 100 | 13.676 |
| Q4 (highest) | 100 | 14.912 |

Average session length does not rise steadily with revenue. Q2 is above Q3, though the top band has the longest sessions and the bottom band the shortest.

Tool call that answers the question:
{"tool": "pulse_process", "arguments": {"cohort": {"filename": "experiment.pulse"}, "groups": [{"type": "GROUP_QUANTILE", "field": "revenue", "interval": 4}], "aggregations": [{"type": "AGG_COUNT", "field": "id", "label": "n"}, {"type": "AGG_AVERAGE", "field": "session_minutes", "label": "avg_session_minutes"}]}}
