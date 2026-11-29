# change_monthly_order_revenue

4 calls, 0 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_examples_search` {"query": "month", "category": "groupers"}
3. `pulse_examples_get` {"name": "group_date_month"}
4. `pulse_process` {"aggregations": [{"type": "AGG_SUM", "field": "revenue", "label": "total"}], "cohort": {"filename": "orders.pulse"}, "groups": [{"type": "GROUP_DATE", "field":

Submission: `{"tool": "pulse_process", "arguments": {"cohort": {"filename": "orders.pulse"}, "groups": [{"type": "GROUP_DATE", "field": "order_date", "params": {"component": "month"}}], "aggregations": [{"type": "AGG_SUM", "field": "revenue", "label": "total"}], "sort": [{"field": "order_date"}]}}`

## Agent answer

Total order revenue by month in 2025, from orders.pulse (200 orders, all dated 2025):

Jan 8,547.09; Feb 8,309.43; Mar 4,082.05; Apr 8,977.72; May 10,873.12; Jun 6,352.74; Jul 16,551.35; Aug 5,661.58; Sep 11,102.19; Oct 11,268.51; Nov 15,010.21; Dec 6,669.32.

The month-by-month pattern is uneven. Revenue slipped from Jan to Mar, which was the low at 4,082. It rose to 10.9k in May and dipped in Jun. July was the best month at 16,551.35. After a drop in Aug, revenue recovered to about 11k in Sep and Oct. November was second best at 15,010, and December fell back to 6.7k.

Tool call that answers it:
{"tool": "mcp__pulse-eval__pulse_process", "arguments": {"cohort": {"filename": "orders.pulse"}, "groups": [{"type": "GROUP_DATE", "field": "order_date", "params": {"component": "month"}}], "aggregations": [{"type": "AGG_SUM", "field": "revenue", "label": "total"}], "sort": [{"field": "order_date"}]}}
