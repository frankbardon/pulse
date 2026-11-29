# composition_region_share

3 calls, 0 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_examples_get` {"name": "win_share_lift_gains"}
3. `pulse_process` {"cohort": {"filename": "customers.pulse"}, "groups": [{"type": "GROUP_CATEGORY", "field": "region"}], "aggregations": [{"type": "AGG_COUNT", "field": "id", "la

Submission: `{"tool": "pulse_process", "arguments": {"cohort": {"filename": "customers.pulse"}, "groups": [{"type": "GROUP_CATEGORY", "field": "region"}], "aggregations": [{"type": "AGG_COUNT", "field": "id", "label": "customers"}], "windows": [{"type": "WIN_SHARE", "field": "customers", "label": "customer_share", "order_by": [{"field": "customers", "desc": true}]}], "sort": [{"field": "customers", "desc": true}]}}`

## Agent answer

South is the biggest region, with 28% of customers. I used customers.pulse (200 customers) and counted customers per region with each region's share of the total.

| Region | Customers | Share |
|---|---|---|
| south | 56 | 28.0% |
| north | 52 | 26.0% |
| east | 51 | 25.5% |
| west | 41 | 20.5% |

The tool call that answers the question:

{"tool": "pulse_process", "arguments": {"cohort": {"filename": "customers.pulse"}, "groups": [{"type": "GROUP_CATEGORY", "field": "region"}], "aggregations": [{"type": "AGG_COUNT", "field": "id", "label": "customers"}], "windows": [{"type": "WIN_SHARE", "field": "customers", "label": "customer_share", "order_by": [{"field": "customers", "desc": true}]}], "sort": [{"field": "customers", "desc": true}]}}
