# Regression cases and policy simulation

A regression case is a saved record of one session: the commands that ran and the business steps that were declared. Saving a case does not execute anything.

## Export

`POST /api/v1/sessions/:id/export-case` returns the case. Send `{"save": true, "name": "payout"}` to store it.

```bash
vaultrun replay export <session-id> --save --name payout
```

The dashboard session page has **Save as regression test**.

## Simulate

`POST /api/v1/policies/simulate` (master key) evaluates the current command policy against every saved case, or against `case_ids`. The response lists commands whose decision would change.

```bash
vaultrun replay simulate
```

Step decisions are included in the case. They are not re-decided here, because the step policy is an external service. Proofline replays a process model against old evidence packs and compares each step.
