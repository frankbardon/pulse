# prepare_import_intake

1 calls, 0 with errors:

1. `pulse_import` {"source": "intake.csv"}

Submission: `{"tool": "pulse_import", "arguments": {"source": "intake.csv"}}`

## Agent answer

intake.csv is imported into Pulse as managed handle "intake" (300 rows, path imports/intake.pulse, expires 2026-12-05 with the default 7d TTL). Use cohort filename "imports/intake.pulse" (or the handle "intake") in later requests.

{"tool": "mcp__pulse-eval__pulse_import", "arguments": {"source": "intake.csv"}}
