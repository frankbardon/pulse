# describe_income_by_region

6 calls, 3 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_process` {"cohort": {"filename": "customers.pulse"}, "groups": [{"type": "GROUP_CATEGORY", "field": "region"}], "aggregations": [{"type": "AGG_MEAN", "field": "income"}] — **error:** {"code":"SERVICE_VALIDATION","message":"sort[0]: field income_mean is not produced by the pipeline (no schema field, aggregation, attribute, group, or window output matches)","details":{"field":"incom
3. `pulse_process` {"cohort": {"filename": "customers.pulse"}, "groups": [{"type": "GROUP_CATEGORY", "field": "region"}], "aggregations": [{"type": "AGG_MEAN", "field": "income"}] — **error:** {"code":"PROCESSING_CONFIG","message":"unknown aggregation type: AGG_MEAN"}
4. `pulse_process` {"cohort": {"filename": "customers.pulse"}, "groups": [{"type": "GROUP_CATEGORY", "field": "region"}], "aggregations": [{"type": "AGG_AVG", "field": "income"}]} — **error:** {"code":"PROCESSING_CONFIG","message":"unknown aggregation type: AGG_AVG"}
5. `pulse_examples_search` {"query": "mean group", "category": "aggregations"}
6. `pulse_process` {"cohort": {"filename": "customers.pulse"}, "groups": [{"type": "GROUP_CATEGORY", "field": "region"}], "aggregations": [{"type": "AGG_AVERAGE", "field": "income

Submission: `{"tool": "pulse_process", "arguments": {"cohort": {"filename": "customers.pulse"}, "groups": [{"type": "GROUP_CATEGORY", "field": "region"}], "aggregations": [{"type": "AGG_AVERAGE", "field": "income"}]}}`

## Agent answer

Average income by region in customers.pulse (200 rows):
- north: 46,281.20 (highest)
- east: 45,221.82
- west: 41,859.66
- south: 41,548.78

North earns the most.

Tool call that answers the question:
{"tool": "pulse_process", "arguments": {"cohort": {"filename": "customers.pulse"}, "groups": [{"type": "GROUP_CATEGORY", "field": "region"}], "aggregations": [{"type": "AGG_AVERAGE", "field": "income"}]}}
