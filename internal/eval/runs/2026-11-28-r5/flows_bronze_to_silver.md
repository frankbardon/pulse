# flows_bronze_to_silver

5 calls, 0 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_inspect` {"path": "tier_migrations.pulse"}
3. `pulse_examples_search` {"query": "transition matrix"}
4. `pulse_examples_get` {"name": "crosstab-markov"}
5. `pulse_process` {"cohort": {"filename": "tier_migrations.pulse"}, "crosstab": {"rows": [{"type": "GROUP_CATEGORY", "field": "from_tier"}], "columns": [{"type": "GROUP_CATEGORY"

Submission: `{"tool": "pulse_process", "arguments": {"cohort": {"filename": "tier_migrations.pulse"}, "crosstab": {"rows": [{"type": "GROUP_CATEGORY", "field": "from_tier"}], "columns": [{"type": "GROUP_CATEGORY", "field": "to_tier"}], "cell": {"type": "AGG_COUNT", "field": "id", "label": "n"}, "normalize": "row"}}}`

## Agent answer

Of members who start a month in bronze, about 17.4% end it in silver (0.17391 = 4/23). This comes from a row-normalized crosstab of from_tier by to_tier on tier_migrations.pulse (154 member-month rows).

The bronze row of the transition table:
- stay in bronze: 65.2%
- move to silver: 17.4%
- move to gold: 4.3%
- churn: 13.0%

Tool call that answers the question:
{"tool": "mcp__pulse-eval__pulse_process", "arguments": {"cohort": {"filename": "tier_migrations.pulse"}, "crosstab": {"rows": [{"type": "GROUP_CATEGORY", "field": "from_tier"}], "columns": [{"type": "GROUP_CATEGORY", "field": "to_tier"}], "cell": {"type": "AGG_COUNT", "field": "id", "label": "n"}, "normalize": "row"}}}
