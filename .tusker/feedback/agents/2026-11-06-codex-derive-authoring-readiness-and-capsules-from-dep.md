# Agent Feedback

- context: Authoring and checking inert wave W-0051 with 13 tasks
- friction: Wave frontiers correctly block dependencies, but task capsules say ready and validation flags 11 stale readiness labels. Decision-evaluation prose also triggered raw-log detection solely from repeated pass/fail words.
- product-idea: Derive authoring readiness and capsules from dependency state; detect raw logs from line structure rather than isolated prose words.
- impact: Cold readers get contradictory next actions and harmless contracts need wording changes to avoid warnings.
- related: W-0051; cmd/tusker/direct_authoring_cmd.go; cmd/tusker/v7_validation.go
- dedupe-key: wave-authoring-readiness-and-prose-validation
