# Step policy

Status: **shipped**. Business-step declarations checked by an external policy, recorded per case and in the audit chain.

## Idea

Command and file policies (OPA) say *how* an agent may work. They cannot say *what* it may do next in a business process: "pay out" is fine after "assess claim", not before it. A step policy closes that gap:

1. Before the agent acts, it declares the step: `activity` (as named in the approved process model), an optional `case_id` (claim, invoice) and optional `args`.
2. VaultRun sends the activity plus the case **history** (the activities allowed earlier in this case, oldest first) to the step policy.
3. The policy answers allow or deny. VaultRun stores the decision, writes `step.allowed` or `step.denied` to the hash-chained audit log, and returns it. A denied step answers **403**; the agent must not carry it out.

Denied steps are kept as evidence but never become history. Declarations for one case are serialized (Postgres advisory lock), so the policy always sees a consistent history.

The policy is usually a process-model service — for example a verified BPMN/Petri net that replays the history and checks whether the next activity is enabled and not prohibited. VaultRun only needs an HTTP endpoint.

## Sessions without a sandbox

An agent, or a gateway in front of real systems, may take business steps outside a VaultRun sandbox. Create the session with `steps_only`:

```json
POST /api/v1/sessions
{"name": "claim 42", "steps_only": true, "org_id": "…"}
```

It has no container, so commands answer `409`. Steps, files, the audit chain and the evidence pack (`session.steps_only: true`) work as usual. Idle cleanup leaves it alone, because a case may take weeks: it stays open until it is deleted. Deleting it also removes its files. It does not count towards `MAX_SESSIONS_PER_ACTOR`; `MAX_STEPS_ONLY_SESSIONS_PER_ACTOR` (10,000) is its own limit. With `org_id`, every executor in the org can declare steps in it, and each step names the key that declared it.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `STEP_POLICY_URL` | — | Endpoint to ask. Empty = every step is allowed (still recorded and audited). |
| `STEP_POLICY_SECRET` | — | Signs requests (recommended). |
| `STEP_POLICY_TOKEN` | — | Sent as `Authorization: Bearer <token>`, for endpoints with their own API keys. |
| `STEP_POLICY_TIMEOUT_MS` | `2000` | Per-request timeout. |
| `STEP_POLICY_VERIFY_RESPONSE` | `false` | Deny every step whose answer is not signed for its request (see below). Needs `STEP_POLICY_SECRET`. |
| `STEP_ENFORCE` | `false` | Runs, file writes/deletes and fetches need an unused allowed `step_id`. The process default stays off so the quickstart keeps working. `make prod-env`, the DigitalOcean overlay and the Helm chart turn it on. |
| `STEP_TTL_SECONDS` | `0` | Unused allowed steps older than this cannot be spent. `0` = no expiry. |

An enterprise overlay may supply its own hook instead (`enterpriseHooks.stepHook`, `policy.StepHook`).

### Fail-closed

Every failure denies the step, with a reason: timeout, unreachable endpoint, non-2xx status, a redirect (never followed), a response over 64 KB, a body without a boolean `allowed`, or (with `STEP_POLICY_VERIFY_RESPONSE`) an answer that is not signed for this request.

## Policy endpoint contract

VaultRun sends `POST <STEP_POLICY_URL>` with `Content-Type: application/json`:

```json
{
  "session_id": "6f1c…",
  "case_id": "claim-42",
  "activity": "pay out",
  "history": ["register claim", "assess claim"],
  "args": {"amount": 1200},
  "actor": "<api key id>",
  "nonce": "9f0c…"
}
```

`nonce` is present on signed requests only: 128 random bits, new for every request.

With a token, `Authorization: Bearer <token>` is added. With a secret, two headers are added:

- `X-VaultRun-Timestamp`: Unix seconds
- `X-VaultRun-Signature`: `sha256=` + hex(HMAC-SHA256(secret, timestamp + "." + raw body))

Verify the signature over the raw body and reject old timestamps to stop replays.
Because of the nonce no two requests share a signature, so a receiver can also
refuse a signature it has already seen within its timestamp window: that stops
a captured request from being replayed while it is still fresh.

### Signed answers

With `STEP_POLICY_VERIFY_RESPONSE=true` VaultRun only accepts an answer that
carries

- `X-VaultRun-Response-Signature`: `sha256=` + hex(HMAC-SHA256(secret, "response." + request signature + "." + raw response body))

where the request signature is the exact `X-VaultRun-Signature` value of the
request being answered. A missing or wrong signature denies the step. This
binds the decision to one request: a recorded "allowed" cannot be replayed as
the answer to another step, and nobody between VaultRun and the endpoint can
turn a "no" into a "yes" without the secret. Keep it off for endpoints that do
not sign their answers.

The endpoint answers `2xx` with:

```json
{"allowed": false, "reason": "pay out needs approval first", "details": {"allowedNext": ["approve payout"]}}
```

`reason` (max 500 characters kept) and `details` (any JSON) are returned to the agent unchanged.

### Approval by a person

Between "allowed" and "denied" a policy can say a step may happen, but only
after a person approved it:

```json
{"allowed": false, "approval_required": true, "reason": "Waiting for approval #4 by a person", "details": {"approval": {"id": 4, "status": "pending"}}}
```

VaultRun stores the declaration with `approval_required: true`, keeps it out of
the case history, audits it as `step.approval_required` and answers the agent
`403` with `"approval_required": true` and `"status": "pending_approval"`. The
status stays `403` on purpose: a client that does not know approvals still
reads "not allowed" and does not act. `approval_required` is ignored when
`allowed` is `true`.

VaultRun then opens an approval in its own queue, snapshots the workspace and
pauses the container, so a waiting sandbox does not keep using CPU. Listed
approvals include a computed `impact_preview` (risk level, summary, redacted
targets) and a stable `reason_code` — see [policy-compare.md](policy-compare.md).
The agent declares the same step again after a person decides:

- `POST /api/v1/approvals/:id/approve` or `/deny` with an API key. The key that
  declared the step cannot decide it. The master key can.
- A short-lived link (`APPROVAL_PUBLIC_URL`, default 30 minutes) can approve,
  deny or abort without an API key. Set `APPROVAL_WEBHOOK_URL` to receive the
  link when the approval opens.

If the policy still answers `approval_required` after VaultRun recorded the
approval, VaultRun allows that one matching step and spends the approval. A
denial keeps the step refused. `POST /api/v1/sessions/:id/abort` cancels
running commands, kills the container and stops the session.

## API

| Method | Path | Role | Purpose |
|---|---|---|---|
| `POST` | `/api/v1/sessions/:id/steps` | executor | Declare a step. `200` allowed, `403` denied or waiting for approval (`approval_required: true`), `409` session stopped. |
| `GET` | `/api/v1/sessions/:id/steps?case_id=&limit=` | viewer | List declarations, denials included. |
| `POST` | `/api/v1/sessions/:id/steps/use` | executor | Spend an unused allowed step on an effect that does not go through `/run` (MCP tools that talk to S3, and similar). |
| `GET` | `/api/v1/approvals` | viewer | List approvals. `?status=pending_approval` keeps only the ones still waiting. |
| `POST` | `/api/v1/approvals/:id/approve` | executor | Approve a waiting step. Body: `{"reason":"…"}`. |
| `POST` | `/api/v1/approvals/:id/deny` | executor | Deny a waiting step. |
| `POST` | `/api/v1/sessions/:id/abort` | executor | Stop running commands and the session now. |
| `POST` | `/api/v1/sessions/:id/fetch` | executor | Call an HTTPS URL from the API. Host must be in `allowed_hosts`. A named secret is attached here and redacted from the response. |
| `POST` | `/api/v1/sessions/:id/s3` | executor | S3 call from the API. The access key stays in a named secret. |
| `POST` | `/api/v1/sessions/:id/query` | executor | Postgres query or statement. The DSN stays in a named secret. |
| `POST` | `/api/v1/sessions/:id/mongo` | executor | MongoDB operation. The URI stays in a named secret. |
| `POST` | `/api/v1/sessions/:id/github` | executor | GitHub comment or default branch. The token stays in a named secret. |

Request: `{"activity": "pay out", "case_id": "claim-42", "args": {"amount": 1200}}`. `case_id` defaults to the session id. Limits: activity and case_id 200 characters, args 16 KB, 1000 steps per case. NUL characters (U+0000) are refused with `400`, so every accepted attempt can be stored and audited. A policy reason is cut to 500 bytes on a character boundary.

Response:

```json
{
  "allowed": false,
  "approval_required": false,
  "reason": "pay out needs approval first",
  "reason_code": "policy.explicit_deny",
  "details": {"allowedNext": ["approve payout"]},
  "case_id": "claim-42",
  "history": ["register claim", "assess claim"],
  "step": {"id": "…", "seq": 3, "activity": "pay out", "allowed": false, "created_at": "…"}
}
```

## Spending a step

With `STEP_ENFORCE=true`, declaring a step is not enough: the effect must send
the unused allowed `step_id`. `case_id` defaults to the session id. `step_args`
must match the args stored with the declaration. The first successful effect
sets `used_at`; a second use is refused.

On a run, stream, async run, file upload or delete, and fetch, the API spends
the step. MCP tools that talk to the API (`run_command`, `upload_file`,
`delete_file`, `http_fetch`, memory) pass the ticket through. Tools that hold
their own credentials (`s3_put_object`, database writes, and similar) call
`POST /sessions/:id/steps/use` when `step_id` is set, or when
`MCP_REQUIRE_STEP=true`. Those tools need a `session_id` argument or
`MCP_STEP_SESSION_ID`.

A session can ask for enforcement itself: create it with `step_enforce: true`,
also on a server where it is off or exempts sandboxes without a network. It
cannot ask for less than the server requires.

A session created while enforcement is on stays enforced when `STEP_ENFORCE`
is turned off later, because its evidence says so. In a steps-only session a
file upload needs no step: there is no container, the file is a record.

A sandbox without a network can change nothing but its own workspace. With
`STEP_ENFORCE_OFFLINE=false`, runs and file writes there need no step, and the
session is recorded with `step_enforce: false`. This is for scripts that reach
other systems only through a gateway that declares and spends the steps itself.

When enforcement is on, a run may not request `secrets`. Use fetch so the
credential stays in the API.

## Who approves

A step the policy answers with `approval_required` waits in the approval queue
and pauses the session. In a steps-only session, uploads of its log and steps
that were allowed go on; there is no container to freeze.

By default an approval in VaultRun lets the step through, also when the policy
still asks for a person. When the policy service decides who may approve, set
`STEP_APPROVALS=policy`: then only the policy's own answer lets the step
through, and the link in the approval webhook can stop the session but not
approve or deny. A name typed on such a link proves nothing about who typed it,
so VaultRun records it as `name (typed on the approval link)`.

## MCP

- `declare_step` — `session_id`, `activity`, optional `case_id`, `args_json`. A denial comes back as an error result starting with `DENIED`, a step waiting for approval as one starting with `AWAITING APPROVAL`. The allowed result includes `step.id` for the next effect.
- `list_steps` — `session_id`, optional `case_id`.
- `http_fetch` — `session_id`, `url`, optional secret and step ticket. Calls the API fetch endpoint.

## Audit

Each decision is one audit entry, `step.allowed`, `step.denied` or `step.approval_required`, with `step_id`, `case_id`, `seq`, `activity` and (on denial) `reason` in its metadata. When the policy reports a person's decision in `details.approval` (`id`, `status` `pending`/`approved`/`rejected`, and optionally `by`, `at`, `note`, `expiresAt`), the entry also carries it as `approval` in its metadata: who approved or rejected the step, when and why. Only those fields are taken, cut to a fixed length. Because the entry is signed, the decision is in the evidence pack, and anyone with the pack can check who approved a step without asking the policy service. The entries are part of the HMAC hash chain, so the sequence of steps per case can be exported and checked afterwards (for example as an event log for conformance checking).

## Limits

- Without `STEP_ENFORCE`, the step policy only sees steps the agent declares. Pair it with a network policy so that external effects (APIs, payments) can only happen through declared steps. With `STEP_ENFORCE`, the API refuses a run, file write or fetch that does not spend an unused allowed step.
- The policy is asked while the case lock is held; its timeout bounds how long other declarations for that case wait.

## Code

- `internal/policy/step.go` — `StepHook`, `AllowAllSteps`, `WebhookStepHook`
- `internal/steps/` — service, Postgres repo
- `cmd/api/handlers/steps.go` — API
- `sdk/mcp/steps.go` — MCP tools
- `migrations/025_session_steps.*.sql`, `migrations/026_step_approval_required.*.sql`, `migrations/028_step_used.*.sql`
