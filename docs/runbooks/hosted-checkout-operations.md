# Hosted checkout operations runbook

This runbook applies to every hosted-checkout provider. Use Billmesh identifiers
as the primary incident references and treat provider identity as internal
diagnostic context. Never put a checkout token, token hash, provider secret,
signature, raw webhook body, card or bank data, return URL, or branding snapshot
in tickets, chat, metrics, traces, or screenshots.

Use the audited Admin lookup with exactly one safe reference:

```text
GET /v1/admin/payments/lookup?checkout_session_id=<uuid>
GET /v1/admin/payments/lookup?subscription_transition_id=<uuid>
GET /v1/admin/payments/lookup?credit_pack_purchase_id=<uuid>
GET /v1/admin/payments/lookup?payment_id=<uuid>
GET /v1/admin/payments/lookup?provider_object_id=<provider-reference>
GET /v1/admin/payments/lookup?event_id=<provider-event-reference>
GET /v1/admin/payments/lookup?request_id=<request-reference>
```

The endpoint requires an Admin client, enforces tenant scope for tenant-bound
credentials, returns normalized support fields, and audits successful access.
Do not query production tables directly unless the incident commander approves
time-bound break-glass access.

## Hosted checkout incident

1. Assign an incident commander and record the environment, first observed time,
   affected purposes, provider cohort, release, and alert names.
2. Check checkout conversion, lifecycle outcomes, provider health, webhook delay
   and backlog, processing age, reconciliation backlog, late captures, refunds,
   and captured-but-unfulfilled payments.
3. Use the Admin lookup for representative sessions. Browser redirects and
   customer screenshots are not payment evidence; verified webhooks and
   reconciliation remain authoritative.
4. Stop rollout expansion when final-state error rate or processing age breaches
   the approved SLO. Do not make a terminal resource payable again manually.
5. Close only after affected payments converge, fulfilment is exactly once,
   finance approves monetary remediation, customer support has an approved
   message, alerts clear, and evidence has a follow-up owner.

## Provider outage

1. Confirm the affected provider, operations, status classes, timeouts, rate
   limiting, and cohort. Separate provider failure from database or API failure.
2. Keep existing sessions pinned to their stored adapter. Do not switch them to
   another provider or invent provider references. A policy change may route only
   newly created sessions after an approved change and readiness check.
3. Keep webhook ingestion and reconciliation active when healthy. If session
   creation is disabled, return an explicit unavailable response and preserve
   idempotency records.
4. After recovery, monitor provider error rate, reconciliation backlog, checkout
   processing age, orphan objects, and fulfilment mismatches through two clean
   operational windows.

## Webhook failure or backlog

1. Confirm signature-failure rate, unprocessed event count, webhook delay,
   acknowledgement latency, API saturation, database health, and admission
   limits. Never bypass signature verification or acknowledge undurable input.
2. Compare provider environment and merchant identity with the persisted adapter
   pin. Check current and still-valid previous webhook secret identifiers without
   exposing their values.
3. Replay only through the provider's supported delivery mechanism. Duplicate
   event IDs are expected to be idempotent; never synthesize a capture event.
4. Keep reconciliation running for the affected interval. Close after every
   event is processed or superseded by verified reconciliation evidence and the
   backlog remains zero for two refresh intervals.

## Late capture

1. Page payments engineering and finance immediately. Locate the session,
   payment, payable resource, provider event, and open `late_capture` issue.
2. Verify that the session was already cancelled or expired and that Billmesh did
   not reopen or fulfil it. Preserve the provider event and reconciliation audit.
3. Finance chooses the approved refund or documented exception. Do not change
   checkout, transition, purchase, invoice, or ledger state by direct SQL.
4. Confirm the refund event, refund record, credit note, and customer message,
   then resolve the reconciliation issue with a support-safe note.

## Refund failure

1. Compare the verified provider refund with the Billmesh payment, refund,
   credit note, invoice, entitlement reversal, and ledger evidence.
2. Treat missing, duplicate, partial, currency-mismatched, or amount-mismatched
   evidence as unresolved. Acknowledge the issue while investigating; do not
   suppress the alert by editing records.
3. Finance owns the monetary decision. Payments engineering owns a safe replay or
   code remediation. Customer support communicates only the approved outcome.
4. Resolve after provider and Billmesh totals agree, required financial records
   exist exactly once, and the refund backlog returns to zero.

## Token leak

1. Treat any checkout token in logs, analytics, screenshots, tickets, browser
   reports, or support exports as a security incident. Do not copy or validate the
   token in another tool.
2. Restrict the artifact, notify security/incident response, identify the session
   through safe context, and expire or revoke the affected session using an
   approved operational change. Rotating the signing key requires assessing all
   unexpired sessions and using the documented key-overlap policy.
3. Search every approved telemetry and support sink for the exposure window.
   Purge according to each system's incident procedure while preserving an
   access-controlled incident record without the token.
4. Verify rejected-token metrics, ensure no payment or fulfilment state was
   derived from token possession, and document root cause and prevention.

## Rollback

The component-by-component actions and prohibited operations are defined in
[`hosted-checkout-rollback-boundaries.md`](../hosted-checkout-rollback-boundaries.md).

1. Stop cohort expansion and record the release, configuration revision, provider
   selection policy, database migration state, and rollback owner.
2. Prefer configuration rollback for new-session selection or frontend release
   rollback. Existing sessions must continue on their persisted provider pin and
   contract version.
3. Do not roll back a database migration when hosted sessions contain provider or
   financial evidence. Follow the migration preflight and retain evidence-bearing
   rows until an approved forward repair is available.
4. Verify create, redirect, return, polling, webhook, reconciliation, and support
   lookup after rollback. Monitor processing, late captures, refunds, and
   fulfilment until the incident commander declares convergence.

For the response-emission rollback, keep `HOSTED_CHECKOUT_ENABLED`,
`HOSTED_CHECKOUT_UI_ENABLED`, and
`HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED` enabled, preserve the cohort
and provider selection, and set only
`HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED=false`. This stops selection for new
sessions without disabling token validation, provider launch, polling,
webhooks, reconciliation, refunds, or support processing for sessions already
issued. Exercise that boundary before promotion with:

```sh
make test-hosted-checkout-emission-pause
```

Use `make test-hosted-checkout-web-rollback` to verify that an independently
restored hosted web release preserves issued URLs without restarting the API.

## Exercise evidence

Run the repeatable tabletop and alert-contract exercise only against a
non-production environment:

```sh
BILLMESH_EXERCISE_ENVIRONMENT=development \
BILLMESH_EXERCISE_OPERATOR=payments-on-call \
BILLMESH_EXERCISE_CHANGE_REFERENCE=INC-1234 \
./tools/api/ci/run-hosted-checkout-incident-exercise.sh
```

The command rejects production environment names and creates a timestamped,
checksum-sealed evidence directory under the ignored
`tmp/hosted-checkout-exercise/` path. Copy that directory to the approved
incident-evidence store before closing the exercise. The tracked schema example
is `docs/hosted-checkout-incident-exercise-evidence.example.yaml`.

For every non-production exercise, retain the date, environment, release,
scenario, injected signal, fired and cleared alerts, dashboard snapshot location,
runbook sections followed, safe session/payment references, participants,
timeline, recovery proof, gaps, and follow-up owners. Evidence must contain no
checkout token, secret, raw payload, or payment instrument data.

