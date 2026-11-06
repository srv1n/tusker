# Agent Feedback

- context: Closing W-0051 at implementation commit 2a318445 after 23 executed task checks.
- friction: The public done command closed 13 tasks, but show W-0051 --check reports proof_blocked and zero delivered because thinDoneOneWithChecks writes passing ledger rows without the legacy authenticated receipts consumed by the wave projection. Task 0013 also retains a stale wait-for-0014 next action after that dependency closed.
- product-idea: Make wave proof and next-action projections consume the supported completion records consistently; keep execution evidence and landing state explicit.
- impact: Operators see contradictory completion and readiness states despite successfully executed checks. No proof state was manually edited.
- related: W-0051; WMI-T-0001; WMI-T-0013; cmd/tusker/lifecycle_thin.go; cmd/tusker/v7_verification_execution.go; cmd/tusker/commands_v7.go
- dedupe-key: wmi-done-wave-projection
