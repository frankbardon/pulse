# quality_missing_income

4 calls, 0 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_examples_search` {"query": "null missing rate"}
3. `pulse_examples_get` {"name": "agg_missing_by_channel"}
4. `pulse_process` {"aggregations": [{"type": "AGG_COUNT", "field": "income", "label": "income_present"}, {"type": "AGG_NULL_COUNT", "field": "income", "label": "income_null"}], "

Submission: `{"tool": "pulse_process", "arguments": {"cohort": {"filename": "intake.pulse"}, "groups": [{"type": "GROUP_CATEGORY", "field": "channel"}], "aggregations": [{"type": "AGG_COUNT", "field": "income", "label": "income_present"}, {"type": "AGG_NULL_COUNT", "field": "income", "label": "income_null"}], "return": {"preset": "standard", "precision": 4}}}`

## Agent answer

Income was left blank on 59 of the 300 intake forms, about 19.7%. It is clearly worse for some channels than others. I did not run a significance test.

Blank income by channel, from intake.pulse (100 forms per channel):

| Channel | Income blank | Income present | Blank rate |
|---|---|---|---|
| paper | 42 | 58 | 42% |
| phone | 13 | 87 | 13% |
| web | 4 | 96 | 4% |

Paper forms are blank about 10 times as often as web forms, with phone in between. Because the blanks cluster in paper, an average income over the filled-in rows will lean towards web applicants.

Tool call that answers the question:

{"tool": "mcp__pulse-eval__pulse_process", "arguments": {"cohort": {"filename": "intake.pulse"}, "groups": [{"type": "GROUP_CATEGORY", "field": "channel"}], "aggregations": [{"type": "AGG_COUNT", "field": "income", "label": "income_present"}, {"type": "AGG_NULL_COUNT", "field": "income", "label": "income_null"}], "return": {"preset": "standard", "precision": 4}}}
