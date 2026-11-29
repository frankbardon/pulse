# measure_engagement_scale

4 calls, 0 with errors:

1. `pulse_cohorts_list` {}
2. `pulse_examples_search` {"query": "cronbach alpha reliability"}
3. `pulse_examples_get` {"name": "scale_reliability"}
4. `pulse_process` {"cohort": {"filename": "battery.pulse"}, "matrices": [{"type": "MAT_RELIABILITY", "name": "battery", "fields": ["bat_energy", "bat_proud", "bat_absorbed", "bat

Submission: `{"tool": "pulse_process", "arguments": {"cohort": {"filename": "battery.pulse"}, "matrices": [{"type": "MAT_RELIABILITY", "name": "battery", "fields": ["bat_energy", "bat_proud", "bat_absorbed", "bat_recommend", "bat_time_flies", "bat_dread"], "params": {"reverse": ["bat_dread"], "scale_min": 1, "scale_max": 5}}], "return": {"precision": 4}}}`

## Agent answer

Yes, the six ratings are consistent enough to combine into one engagement score. I ran MAT_RELIABILITY on battery.pulse (300 respondents, none dropped). I reversed bat_dread (scale 1-5) before scoring, since it is worded negatively.

- **Cronbach's alpha:** 0.824 (standardized 0.825).
- **McDonald's omega:** 0.827.
- **Mean inter-item correlation:** 0.44.
- **Corrected item-total correlations:** 0.52 to 0.67, so every item moves with the rest.
- **Alpha if deleted:** 0.78 to 0.81 for every item, all below the full-scale 0.824. Dropping any item would lower reliability, so none is worth removing.
- **Weakest items:** bat_recommend and bat_time_flies, with item-total r of about 0.52. They still contribute.

Caveats:
- The reversal matters. Without it, bat_dread would work against the other items and alpha would fall sharply.
- Consistency is not the same as one dimension. A principal-component or factor analysis would check that.
- Consistency also does not show the score measures what its name claims.

Answering tool call:
{"tool": "pulse_process", "arguments": {"cohort": {"filename": "battery.pulse"}, "matrices": [{"type": "MAT_RELIABILITY", "name": "battery", "fields": ["bat_energy", "bat_proud", "bat_absorbed", "bat_recommend", "bat_time_flies", "bat_dread"], "params": {"reverse": ["bat_dread"], "scale_min": 1, "scale_max": 5}}], "return": {"precision": 4}}}
