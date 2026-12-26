# Regression cases and policy simulation

A regression case is a saved record of one session: the commands that ran and the business steps that were declared. Saving a case does not execute anything.

## Export

`POST /api/v1/sessions/:id/export-case` returns the case. Send `{"save": true, "name": "payout"}` to store it.

```bash
vaultrun replay export <session-id> --save --name payout
```

The dashboard session page has **Save as regression test**.

## Simulate

`POST /api/v1/policies/simulate` (master key) evaluates the current command policy against every saved case, or against `case_ids`. The response lists commands whose decision would change. Diffs include a stable `reason_code` alongside the human-readable `reason`.

```bash
vaultrun replay simulate
```

To compare two policies (baseline vs candidate) over ad-hoc scenarios without touching saved cases, use `POST /api/v1/policies/compare` / `vaultrun policy compare`. See [policy-compare.md](policy-compare.md).

Step decisions are included in the case. They are not re-decided here, because the step policy is an external service. Proofline replays a process model against old evidence packs and compares each step.
