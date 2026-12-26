# Policy comparison and reason codes

Status: **shipped**. Dry-run a candidate command/file policy against a baseline over the same scenarios. Decisions carry stable machine-readable `reason_code` values.

## Compare

`POST /api/v1/policies/compare` (master key) evaluates each scenario under a **baseline** and a **candidate** policy. Nothing is executed and the server’s loaded policy is not replaced.

Each side is a policy source:

| Field | Meaning |
|---|---|
| `use_current` | Use the policy currently loaded by the API |
| `mode` | `allow_all` or `deny_all` (tests / baselines without Rego) |
| `rego` | Full Rego module (`package vaultrun`, `allow_command` / `allow_file`) |

Scenarios:

```json
{
  "baseline": { "use_current": true },
  "candidate": { "rego": "package vaultrun\nimport rego.v1\n…" },
  "scenarios": [
    { "id": "shell", "group": "dangerous", "type": "command", "command": "bash" },
    { "id": "write", "group": "files", "type": "file", "path": "/etc/passwd", "write": true }
  ]
}
```

The response lists every scenario with baseline/candidate decisions (`allow` / `deny`), human `reason`, stable `reason_code`, and `changed`. Aggregate metrics (`newly_blocked`, `newly_allowed`, allow/deny counts) are under `overall` and `by_group`.

```bash
vaultrun policy compare --file compare.json
```

Existing `POST /api/v1/policies/simulate` is unchanged: it still replays the **current** policy over saved regression cases.

## Reason codes

Additive `reason_code` fields appear on policy eval, simulate diffs, compare outcomes, step decisions, and approval responses. Human `reason` strings may change; codes stay stable:

| Code | When |
|---|---|
| `policy.explicit_allow` | Allowed by the hook / Rego |
| `policy.explicit_deny` | Denied with a specific reason (e.g. blocked command) |
| `policy.default_deny` | Denied by default without a custom deny reason |
| `policy.approval_required` | Step waits for a person |
| `policy.evaluation_failed` | Rego evaluation error |
| `policy.rate_limited` | Rate limit |
| `policy.scope_mismatch` | Out of scope / out of order |
| `policy.step_unavailable` | Step policy endpoint failed |
| `approval.pending` | Waiting in the queue |
| `approval.approved` | Person approved |
| `approval.rejected` | Person denied |
| `approval.expired` | Approval link past expiry |
| `approval.aborted` | Session aborted |

## Pre-approval impact preview

Pending approvals include a computed `impact_preview` (not stored):

```json
{
  "risk_level": "high",
  "summary": "Approving \"pay out\" may authorize a destructive or external side effect …",
  "affected_targets": ["amount=1200", "host=api.example.com", "api_key=[redacted]"],
  "reversible": false
}
```

Secret-looking keys and values are redacted. The dashboard Approvals page shows the preview next to the args digest and snapshot id.
