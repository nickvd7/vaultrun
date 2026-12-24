# Session evidence packs

Status: **shipped**.

An evidence pack is a signed record of everything one sandbox session did, including
the declared steps, made
for someone who does not run your VaultRun server and should not have to trust
it: an auditor, a regulator, a customer's security team.

The audit log's HMAC signatures prove integrity only to whoever holds
`AUDIT_HMAC_KEY`, which is you. An evidence pack is signed with **Ed25519 and
ML-DSA-44**: the verifier needs both public keys and the file, works offline,
and detects a change to any byte. Packs signed before this change stay
verifiable with the Ed25519 key alone.

## What a pack contains

| Section | Content |
|---|---|
| `session` | Image, sandbox runtime (e.g. `runsc` for gVisor, from the signed `session.created` entry), network (off, allowlist, unrestricted), CPU/memory/timeout limits, creator, timestamps |
| `runs` | Every command, oldest first: command, arguments, working directory, status, exit code, timing, stdout/stderr (up to 64 KiB each, marked when cut) and the SHA-256 of the **full** output. Also `input_sha256` (command, arguments, working directory) and `files_sha256_start` / `files_sha256_end` (the workspace listing before and after the command) |
| `files` | Every workspace file at export time with size and SHA-256. Symlinks are listed, never followed |
| `steps` | Declared business steps: case, activity, args, decision, and when the effect ran `used_at`, `used_effect`, `used_by`. A fetch step also records the host. Credentials are not in the pack |
| `audit` | The session's audit entries with the server's verification result for each (`valid`, `invalid` with the reason, ...) at export time |
| `notes` | What the pack leaves out (limits reached, workspace already removed) |

**Audit scope:** a regular API key gets its own audit entries only, the same
scope as `GET /api/v1/audit`; the master key gets all of them. The pack records
which (`audit.scope`), and the verifier says so.

Limits per pack: 10,000 runs, 10,000 files, 1,000 steps, 50,000 audit entries
(newest kept; noted in the pack when reached).

## Setup

`make up` generates `EVIDENCE_SIGNING_KEY` and `EVIDENCE_MLDSA_KEY` in `.env`
when they are empty. Otherwise set both yourself:

```bash
vaultrun evidence keygen            # prints both private keys, writes both public keys
EVIDENCE_SIGNING_KEY=/etc/vaultrun/evidence.pem   # or a PKCS#8 PEM file:
                                                  # openssl genpkey -algorithm ed25519 -out evidence.pem
```

The API refuses to start when signing is on and either key is unusable. Without
`EVIDENCE_SIGNING_KEY`, evidence export answers `501`.

Hand the **public** key to whoever verifies packs:

```bash
vaultrun evidence public-key > vaultrun-evidence.pub
```

Keep the private key as secret as `AUDIT_HMAC_KEY`. Rotating it means a new
public key; packs signed before stay verifiable with the old public key, so
keep old public keys with the packs they signed (the pack names its `key_id`).

## Export

```bash
vaultrun evidence export <session-id> -o evidence.json
# or
curl -H "X-API-Key: $KEY" https://vaultrun.example.com/api/v1/sessions/<id>/evidence -o evidence.json
```

Every session the key can see, for a period, into a directory:

```bash
vaultrun evidence export --all --since 2026-10-01 --until 2026-11-01 -d packs/
```

Exports work for stopped and deleted sessions too (their runs and audit entries
are kept; deleted workspaces have no files). Every export is itself audited as
`evidence.exported`.

## Verify (offline)

```bash
vaultrun evidence public-key --pq > vaultrun-evidence-mldsa.pub
vaultrun evidence verify evidence.json --key vaultrun-evidence.pub --pq-key vaultrun-evidence-mldsa.pub
```

```
VALID signature (ed25519, key 37718810960690c1)

Pack      c79117f1-..., exported 2026-10-29 07:24:18 UTC by master (vaultrun 0.4.12)
Session   fc37619d-... "invoice-agent", running
          image python:3.12-slim, runtime runsc, 1 CPU, 512 MB
          network off
Runs      1 (1 exit 0, 0 other)
          2026-10-29 07:24:18  exit 0   python report.py
Files     1
Audit     3 entries (scope all), 3 verified by the server at export
```

A changed pack, or one signed with another key, prints `NOT VALID` and exits
with status 1. `--json` prints the verified content; `--strict` also fails on
warnings (for example audit entries the server could not verify at export).

The verifier needs no API key and no network. It is part of the `vaultrun` CLI
binary from the GitHub releases.

## External timestamps (RFC 3161)

Without one, a pack's time is what the server says: whoever holds the signing
key could sign a new pack about the past. Set `EVIDENCE_TSA_URL` and every
pack carries a timestamp token from an outside Time Stamping Authority over its
signature, which in turn covers every byte of the pack. The verifier shows it:

```
VALID signature (ed25519, key 37718810960690c1)
Timestamp 2026-10-29 07:24:19 UTC by CN=DigiCert SHA256 RSA4096 Timestamp Responder 2025 1,... (RFC 3161, serial ...)
```

- A token that does not belong to the pack (moved from another pack, or
  changed) makes the pack `NOT VALID`.
- A token from an authority that does not chain to the trusted roots as a
  time-stamping certificate is a warning; pass its root with `--tsa-ca`
  (default: the system roots). `--strict` fails on it.
- The server checks the same before handing out a pack and answers `502` when
  the TSA fails, so a deployment that asks for timestamps never exports a pack
  without one.
- Public TSAs put only their own certificate in the token. The intermediate
  CA certificates are fetched once from the certificate's Authority
  Information Access URL when stamping and stored in the pack
  (`timestamp_chain`), so verification stays offline. They only help build a
  chain to a root the verifier already trusts.
- Servers that cannot reach a TSA: stamp the file afterwards from another
  machine with `vaultrun evidence timestamp pack.json --tsa <url>`.

Qualified TSAs under eIDAS (EU) issue tokens with legal standing as qualified
electronic time stamps; use one when that matters to your auditor.

## Compliance report (Enterprise)

VaultRun Enterprise turns a directory of packs into a report for auditors:
`vaultrun-report --key vaultrun-evidence.pub --pq-key vaultrun-evidence-mldsa.pub packs/ -o report.html`. It verifies
every pack and its timestamp, and organises the evidence by control (integrity,
independent time, audit log, traceability, kernel isolation, network egress,
accountability) with exceptions, findings, sessions, commands and the SHA-256
of every input file, as HTML (prints to PDF) and JSON. Contact mail@030.dev.

## Format

```json
{
  "pack": "<base64 of the pack JSON>",
  "signature": { "alg": "ed25519", "key_id": "<16 hex>", "value": "<base64>" },
  "pq_signature": { "alg": "ml-dsa-44", "key_id": "<16 hex>", "value": "<base64>" },
  "timestamp": "<base64 DER RFC 3161 TimeStampToken over signature.value, optional>"
}
```

The signature covers the exact pack bytes, so reformatting the file (`jq .`)
does not break it and verifiers need no JSON canonicalisation. `key_id` is the
first 8 bytes of the SHA-256 of the public key, in hex. Schema:
`vaultrun.evidence.pack.v1`. To verify without the CLI: base64-decode `pack`,
check the Ed25519 signature over those bytes, then parse them as JSON. When
the signed `signature_algorithm` is `ed25519+ml-dsa-44`, also check
`pq_signature` over the same bytes. Removing that second signature fails.
A verifier that has the ML-DSA key must also refuse packs that name only
`ed25519`: whoever can forge Ed25519 writes that field too. Check packs from
before hybrid signing without the ML-DSA key.

`runs[].files_sha256_start` and `files_sha256_end` are also in the run's
closing audit entry, so an edited database row shows as a warning. They are
left out when the workspace has more than 10,000 files.

## What a pack proves, and what not

- It proves the pack is unchanged since the server holding the private key
  signed it, and what that server recorded about the session.
- It does not prove the server was honest when it signed. That trust sits with
  whoever controls the key, the same as for any signed log. The audit entries'
  own chain status, recorded per entry, shows whether the log was tampered with
  before export.
- With an external timestamp it also proves the pack existed no later than the
  TSA's time, which the key holder cannot change afterwards. Export packs
  regularly (for example daily) so that time is close to the events.

API: `GET /api/v1/sessions/:id/evidence`, `GET /api/v1/evidence/public-key`
(viewer access to the session; the public key needs any valid key).
