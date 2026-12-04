# Provider-neutral hosted checkout implementation plan

This document is the execution tracker for moving every Billmesh paid checkout
flow behind a Billmesh-hosted, provider-neutral redirect experience. It covers
subscription transitions, credit-pack purchases, and future payable resources.
Keep an item unchecked until its implementation and acceptance evidence are
available.

The target consumer flow is deliberately small:

1. Create the relevant Billmesh payable resource.
2. Redirect the customer to the returned Billmesh checkout URL.
3. Return to the application's success or cancellation page.
4. Poll Billmesh until the payable resource reaches a final state.

Consuming applications must never load a provider SDK, construct provider
checkout configuration, submit a provider callback, or infer payment success
from a browser redirect.

## Working agreement

- [ ] Use red-green-refactor for every behavior change and retain evidence that
  each new test failed for the expected reason before implementation.
- [ ] Keep PostgreSQL and Billmesh as the sources of truth for checkout,
  payment, subscription, invoice, ledger, and credit state.
- [ ] Treat redirects, hosted-page JavaScript callbacks, and provider browser
  callbacks as UX signals only; they must never fulfil a payable resource.
- [ ] Allow only verified server-side provider evidence from signed webhooks or
  provider fetch/reconciliation to change authoritative payment state.
- [ ] Keep provider-specific types, SDKs, credentials, errors, and state mapping
  inside Billmesh provider adapters and the Billmesh-hosted checkout surface.
- [ ] Require the same public checkout contract for subscriptions, credit packs,
  and every future paid purpose.
- [ ] Record the test command, result, date, and relevant artifact against every
  completed milestone.
- [ ] Preserve the existing Razorpay behavior until the replacement path passes
  its migration gates; do not remove the fallback before rollback is proven.

## 1. Architecture and lifecycle decisions

### Resource model

- [x] Approve a generic `checkout_session` resource that references a Billmesh
  payable resource by purpose and immutable subject identifier.
- [x] Define the initial purposes as `subscription_transition` and
  `credit_pack_purchase` without embedding those names into provider adapters.
- [x] Define how future invoice, one-time-payment, or renewal purposes can use
  the same service without changing the public checkout response.
- [x] Decide whether one checkout session may own multiple provider attempts or
  whether each retry creates a new session linked to the same payable resource.
- [x] Keep checkout-session state distinct from payment state and from the
  subscription-transition or credit-purchase state.
- [x] Define the relationship among checkout session, payment, invoice,
  subscription transition, credit grant, and provider event records.
- [x] Define which values are immutable snapshots at session creation, including
  product, plan or pack, amount, currency, merchant branding, and return URLs.
- [x] Define a versioning strategy for checkout sessions and adapter contracts.

### Common state model

- [x] Approve the common payable-resource states `requires_payment`,
  `processing`, `completed`, `failed`, `cancelled`, and `expired`.
- [x] Define checkout-session states separately, including open, launched,
  processing, abandoned, completed, cancelled, failed, and expired behavior.
- [x] Publish a transition table listing every allowed state change and the
  evidence required to perform it.
- [x] Define the provider-state mapping for Razorpay capture, authorization,
  failure, cancellation, refund, and unknown states.
- [x] Define the provider-state mapping contract that a future Stripe adapter
  must satisfy.
- [x] Prohibit a failure, cancellation, expiry, or delayed event from
  downgrading already verified captured payment evidence.
- [x] Define when `processing` times out, when reconciliation takes over, and
  when operator attention is required.
- [x] Define whether partial refunds, full refunds, disputes, and chargebacks
  affect the checkout session, payable resource, subscription, and credits.

### Race and recovery policy

- [x] Approve behavior for failure followed by capture.
- [x] Approve behavior for duplicate capture events.
- [x] Approve behavior for capture after checkout expiry.
- [x] Approve behavior for capture after customer or application cancellation.
- [x] Approve behavior for cancellation while a provider payment is processing.
- [x] Approve behavior when provider object creation succeeds but Billmesh loses
  the response.
- [x] Approve behavior when a valid webhook is permanently lost but provider
  reconciliation discovers a capture.
- [x] Approve automatic refund behavior for late captures where supported and
  operator-assisted refund behavior where it is not.
- [x] Pin each in-flight checkout session to its selected provider, environment,
  and merchant account so later policy changes affect only new sessions.

### Milestone exit gate

- [x] Record architecture approval for the resource model, state transition
  table, race precedence, retry semantics, and late-capture policy.

## 2. Public API contract

### Contract design

- [x] Define one public checkout response for every paid purpose:

  ```json
  {
    "checkout": {
      "presentation": "redirect",
      "url": "https://checkout.billme.sh/session/<opaque-token>",
      "expires_at": "<RFC3339 timestamp>",
      "success_url": "https://app.example/success",
      "cancel_url": "https://app.example/cancel"
    }
  }
  ```

- [x] Require `presentation` to be `redirect` for the hosted-checkout contract.
- [x] Use `url` consistently and remove `checkout_url` from the new contract.
- [x] Remove `client_config`, public provider key, provider order ID, provider
  session ID, and provider callback fields from the consumer contract.
- [x] Make provider identity optional diagnostic metadata that consumers are
  forbidden to use for branching.
- [x] Define when `checkout` is `null`, including free transitions and already
  completed payable resources.
- [x] Require `expires_at` to be UTC RFC3339 and identical to the authoritative
  checkout-session and associated payable-resource expiry.
- [x] Keep stable provider-neutral failure codes on payable resources without
  exposing provider error text.
- [x] Define a contract versioning and compatibility window for replacing the
  current Razorpay-specific response.

### Creation and idempotency

- [x] Keep consumer creation flow resource-oriented: creating a paid
  subscription transition or credit-pack purchase returns its hosted checkout.
- [x] Implement one internal checkout-session creation service used by every
  paid resource rather than duplicating session logic in HTTP handlers.
- [x] Require an `Idempotency-Key` for every payable-resource creation request.
- [x] Scope idempotency to the authorized application, environment, account,
  product, operation, and purpose.
- [x] Hash a canonical representation of all behavior-affecting request fields,
  including return URLs.
- [x] Return the same payable resource and checkout session for an identical
  idempotent replay.
- [x] Return `409 idempotency_conflict` when a key is reused with different
  behavior-affecting input.
- [x] Define whether an expired URL is returned unchanged or reissued for an
  idempotent replay, without creating a second provider payment accidentally.
- [x] Define the explicit API behavior for starting another attempt after a
  failed, cancelled, or expired checkout.

### Polling

- [x] Keep subscription transitions pollable through
  `GET /v1/subscription-transitions/{id}`.
- [x] Provide an equally provider-neutral pollable resource for credit-pack
  purchases instead of requiring payment-provider interpretation.
- [x] Return stable final states and failure codes from polling endpoints.
- [x] Support `ETag` and `If-None-Match` so clients can poll without repeatedly
  downloading unchanged resources.
- [x] Document recommended polling intervals, backoff, maximum foreground wait,
  and continued background recovery behavior.
- [x] Ensure a returned customer can correlate with the payable resource
  without exposing the checkout token or provider reference in the return URL.

### Tests first

- [x] Add OpenAPI tests for the exact provider-neutral checkout schema.
- [x] Add contract tests proving subscription and credit-pack responses use the
  same checkout shape.
- [x] Add negative contract tests rejecting provider fields in consumer-facing
  checkout responses.
- [x] Add idempotency replay, conflict, concurrency, expired-replay, and retry
  contract tests for both initial paid purposes.
- [x] Add polling tests for every non-final and final common state, ETags, and
  conditional requests.

### Milestone exit gate

- [x] Publish the new OpenAPI contract, error codes, consumer examples, and
  migration notice with no unresolved provider-specific consumer fields.

## 3. Persistence and database migration

### Tests first

- [x] Add migration tests for a fresh database and an upgrade from the current
  Razorpay schema.
- [x] Add constraint tests for purpose, state, expiry, amount, currency,
  ownership, provider pinning, and subject relationships.
- [x] Add uniqueness tests for idempotency identity, token hash, provider event
  identity, and active session rules.
- [x] Add transaction tests proving payable-resource and checkout-session
  creation cannot commit partially.
- [x] Add concurrency tests proving two identical requests cannot create two
  usable sessions or two provider objects.

### Implementation

- [x] Add a `checkout_sessions` table with Billmesh identifiers, purpose,
  subject reference, account, product, application, environment, amount,
  currency, state, expiry, return URLs, branding snapshot, provider pinning,
  idempotency data, version, and audit timestamps.
- [x] Do not add separate provider-attempt storage: the approved model uses one
  Billmesh payment/provider object per checkout session.
- [x] Store token hashes rather than raw hosted-checkout tokens.
- [x] Store provider references needed for support and reconciliation without
  returning them to consumers.
- [x] Generalize database constraints that currently permit only `razorpay` so
  registered adapters can add providers without rewriting consumer tables.
- [x] Preserve strict provider-environment and merchant-account isolation.
- [x] Link existing payments to checkout sessions with validated foreign keys.
- [x] Backfill or explicitly classify in-flight legacy Razorpay checkouts before
  enabling the new contract.
- [x] Add indexes for token lookup, expiry workers, payable-resource lookup,
  provider reconciliation, support lookup, and state metrics.
- [x] Add an auditable migration rollback plan that does not discard provider or
  financial references.

### Milestone exit gate

- [x] Prove fresh, upgrade, rollback, and concurrent-creation database paths
  with retained PostgreSQL test evidence.

## 4. Provider adapter framework

### Interface and registry

- [x] Define a provider adapter interface for creating or recovering a provider
  payment object, preparing hosted-page launch data, parsing and verifying
  webhooks, fetching payment state, cancelling where supported, and refunding.
- [x] Define provider-neutral request and result types using integer minor units
  and normalized ISO currency codes.
- [x] Define normalized provider outcomes and stable failure categories.
- [x] Keep provider secrets and provider HTTP clients owned by the adapter, not
  by generic checkout handlers.
- [x] Add a provider registry keyed by configured provider name and environment.
- [x] Add selection policy that can choose by application, environment,
  merchant, product, currency, feature, or rollout cohort without consumer input.
- [x] Reject browser or consumer attempts to choose or override a provider.
- [x] Persist the selected adapter identity before making provider-side
  mutations.
- [x] Make readiness report generic payment capability plus safe per-adapter
  diagnostics for operators.

### Tests first

- [x] Add adapter conformance tests that every provider implementation must pass.
- [x] Add selection-policy tests for default, override, disabled, unsupported
  currency, unhealthy provider, and rollout-cohort cases.
- [x] Add tests proving a configuration switch does not alter existing sessions.
- [x] Add tests proving provider credentials, raw errors, and launch payloads
  never cross the consumer API boundary.
- [x] Add fault-injection tests for timeouts, rate limits, malformed responses,
  uncertain commits, authentication failure, and provider outage.

### Milestone exit gate

- [x] Run one fake adapter and two independently implemented adapter test doubles
  through the same conformance suite without changing consumer contracts.

## 5. Checkout token and redirect security

### Token design

- [x] Generate at least 256 bits of cryptographic randomness for every hosted
  checkout token.
- [x] Keep customer, account, amount, purpose, provider, and other semantic data
  out of the token.
- [x] Authenticate the random handle with a versioned HMAC or document why a
  hash-only opaque handle provides the approved equivalent controls.
- [x] Store only the token hash and compare validated values in constant time.
- [x] Bind lookup results to the exact application, environment, account,
  session, expiry, and token version.
- [x] Define token revocation and replacement behavior.
- [x] Ensure tokens never appear in application return URLs, analytics payloads,
  structured logs, support exports, or provider metadata.

### Redirect registration

- [x] Replace origin-only checkout redirect validation with registered
  application return-URL policy.
- [x] Define exact-match or explicitly constrained path/query-template rules.
- [x] Require HTTPS outside approved local-development origins.
- [x] Reject credentials, fragments, ambiguous encodings, unsupported schemes,
  protocol-relative URLs, and open-redirect chains.
- [x] Validate success and cancellation URLs during payable-resource creation and
  again before redirecting from the hosted page.
- [x] Define a safe Billmesh fallback page when a previously registered return
  URL is removed while a checkout is in flight.

### Browser security

- [x] Set `Cache-Control: no-store` on token-bearing and checkout responses.
- [x] Set `Referrer-Policy: no-referrer` so session URLs cannot leak to provider
  or third-party requests.
- [x] Deploy a restrictive CSP containing only the active adapter's approved
  script, frame, image, style, and connection origins.
- [x] Set clickjacking protections and allow framing only if an explicitly
  approved future presentation requires it.
- [x] Avoid persistent browser storage for tokens, provider results, and customer
  payment data.
- [x] Scrub token-bearing URLs from error monitoring and analytics.
- [x] Complete threat modelling for token theft, replay, enumeration, XSS,
  clickjacking, CSRF, open redirects, malicious branding, and cross-tenant access.

### Tests first

- [x] Add tampered, expired, revoked, replayed, unknown, and cross-tenant token
  tests.
- [x] Add redirect parser and allowlist tests covering normalization edge cases.
- [x] Add header and CSP tests for every hosted-page response and provider.
- [x] Add log, metric, trace, support-export, and analytics scans for token and
  credential leakage.
- [x] Add browser tests proving provider requests receive no Billmesh token in
  the `Referer` header.

### Milestone exit gate

- [x] Complete security review with no unresolved high-severity threat or secret
  exposure finding.

## 6. Billmesh-hosted checkout application

### Application foundation

- [x] Add a dedicated Go-rendered checkout surface for `checkout.billme.sh`,
  with its HTML, CSS, and minimal provider JavaScript embedded in the Billmesh
  binary.
- [x] Keep the hosted app independent from Console and Admin authentication and
  authorize it only through the opaque checkout token.
- [x] Add local and test origins, TLS routing, runtime configuration, CSP, and
  health checks for the checkout surface served by the API process.
- [x] Define the backend endpoints used by the hosted page to read the display
  model, start provider checkout, cancel safely, and refresh status.
- [x] Prevent the hosted page from receiving provider secrets or unrelated
  account, catalogue, or billing data.

### Display and accessibility

- [x] Render the snapshotted merchant brand, product, plan or pack, amount, and
  currency from Billmesh-owned session data.
- [x] Define validated branding fields, asset-host policy, fallbacks, size
  limits, and HTML/CSS sanitization rules.
- [x] Render accessible states for loading, requires payment, provider launch,
  processing, completed, failed, cancelled, and expired.
- [x] Provide clear recovery guidance without leaking provider error text.
- [x] Preserve keyboard navigation, focus management, screen-reader status
  announcements, reduced-motion behavior, and responsive layouts.
- [x] Localize money formatting without converting integer minor units through
  floating-point calculations.

### Provider launch and return

- [x] Request provider-specific launch data only after the server revalidates
  token, session state, expiry, and selected adapter.
- [x] Load provider SDKs only inside the Billmesh checkout application and only
  for the selected adapter.
- [x] Treat provider success, dismissal, and failure callbacks as UX signals and
  refresh Billmesh state before displaying an authoritative outcome.
- [x] Redirect to the registered success URL when Billmesh reports completion.
- [x] Redirect to the registered cancellation URL only under the approved
  cancellation policy.
- [x] Keep customers on a processing page or redirect to success with a pending
  indicator when payment evidence has not yet arrived, according to the approved
  UX policy.
- [x] Ensure refreshing or reopening the hosted URL cannot duplicate provider
  objects or financial fulfilment.

### Tests first

- [x] Add unit tests for display-model rendering, money formatting, state
  transitions, redirect choice, and provider launch orchestration.
- [x] Add handler and embedded-asset contract tests for the checkout page,
  visual states, and safe error boundary.
- [x] Add accessibility tests for keyboard, focus, labels, live regions,
  contrast, zoom, and reduced motion.
- [x] Add responsive browser tests for supported desktop and mobile layouts.
- [x] Add browser tests for refresh, back navigation, duplicate tabs, expired
  URLs, offline recovery, delayed webhook, and provider outage.
- [x] Add tests proving only the Billmesh-hosted embedded JavaScript loads
  provider SDK code.

### Milestone exit gate

- [ ] Complete production build, accessibility, security-header, responsive, and
  cross-browser evidence for the hosted application.

## 7. Razorpay adapter migration

### Tests first

- [x] Port existing Razorpay order, recovery, signature, webhook, reconciliation,
  refund, and fault-injection tests to the adapter conformance boundary.
- [x] Add hosted-page tests for Razorpay SDK launch data without exposing that
  data through the consumer API.
- [x] Add tests proving captured events fulfil both subscription and credit-pack
  purposes through generic payment orchestration.
- [x] Add tests proving failed, duplicate, delayed, and out-of-order Razorpay
  events converge according to the approved state table.
- [x] Add late-capture tests for expired and cancelled sessions, including
  automatic or operator-assisted refund behavior.

### Implementation

- [x] Move Razorpay configuration and HTTP behavior behind the provider adapter.
- [x] Move Razorpay order creation and deterministic recovery behind the adapter.
- [x] Move checkout launch payload creation into the hosted-page-only adapter
  path.
- [x] Move signature verification, webhook parsing, and provider-state mapping
  behind the adapter.
- [x] Preserve raw-body verification, merchant-account validation, amount and
  currency validation, event deduplication, and conflicting-payload detection.
- [x] Generalize confirmation and reconciliation so they consume normalized
  adapter evidence rather than Razorpay-specific request types.
- [x] Preserve existing provider references for support and financial audit.
- [x] Replace `razorpay_checkout` consumer-facing readiness language with generic
  hosted-checkout capability while retaining safe internal adapter diagnostics.

### Milestone exit gate

- [x] Pass all existing Razorpay financial-integrity tests plus the generic
  adapter conformance suite through the hosted checkout path.

## 8. Webhooks, reconciliation, and financial fulfilment

### Ingress and deduplication

- [x] Give each adapter an explicit provider webhook route or equally isolated
  verified dispatch mechanism.
- [x] Verify signatures over exact raw request bytes before parsing or mutation.
- [x] Resolve the expected provider environment and merchant account without
  trusting payload-supplied tenancy.
- [x] Durably record verified provider event identity, payload digest, safe
  references, and receipt time before acknowledging success.
- [x] Deduplicate by provider, environment, merchant account, and provider event
  identity while rejecting conflicting payload reuse.
- [x] Acknowledge valid unsupported events without mutating financial state.

### Normalization and application

- [x] Normalize provider events before generic payment orchestration sees them.
- [x] Lock payment and payable-resource records while applying normalized
  evidence.
- [x] Validate provider reference, amount, currency, environment, merchant,
  purpose, and ownership before fulfilment.
- [x] Make capture fulfilment idempotent across webhook, confirmation fetch, and
  reconciliation paths.
- [x] Ensure one captured subscription payment creates at most one completed
  transition, subscription mutation, and invoice.
- [x] Ensure one captured credit-pack payment creates at most one credit grant,
  ledger mutation, and invoice.
- [x] Emit provider-neutral application events after the financial transaction
  commits.

### Reconciliation

- [x] Generalize reconciliation workers and checkpoints by provider adapter.
- [x] Recover captured payments when a webhook is delayed or permanently lost.
- [x] Reconcile unknown, authorized, captured, refunded, and conflicting states
  without trusting browser evidence.
- [x] Create operator-visible issues for orphan objects, amount or currency
  mismatch, late capture, missing fulfilment, refund mismatch, and adapter error.
- [x] Add bounded retry, backoff, dead-letter or attention-required behavior, and
  documented service-level objectives.

### Milestone exit gate

- [x] Prove duplicate, delayed, reversed-order, missing-webhook, reconciliation,
  refund, and concurrent evidence paths converge without duplicate fulfilment.

## 9. Paid-purpose integration

### Subscription transitions

- [x] Replace direct Razorpay payment creation with generic checkout-session
  creation inside the subscription-transition transaction or recovery workflow.
- [x] Return only the hosted redirect contract when a transition requires
  payment.
- [x] Align checkout-session expiry exactly with transition expiry.
- [x] Keep free and period-end transitions working without a checkout session.
- [x] Complete transitions only from normalized authoritative payment evidence.
- [x] Preserve transition polling, ETags, billing revisions, snapshots, invoices,
  entitlements, and application events.
- [x] Apply the approved late-capture and cancellation policy without silently
  granting or retaining funds incorrectly.

### Credit-pack purchases

- [x] Define a provider-neutral credit-pack purchase resource if the existing
  payment-order response cannot expose a clear common lifecycle.
- [x] Replace direct Razorpay payment creation with generic checkout-session
  creation inside the credit-pack purchase transaction or recovery workflow.
- [x] Return the same hosted redirect contract used by subscription transitions.
- [x] Align checkout-session expiry with the credit-pack purchase expiry.
- [x] Grant credits only from normalized authoritative capture evidence.
- [x] Preserve idempotent grants, ledger entries, invoices, refunds, expiry, and
  purchase polling.
- [x] Apply the approved late-capture and cancellation policy without duplicate
  or stranded credits.

### Future purposes

- [x] Add a provider-adapter-independent extension test demonstrating that a
  third fake paid purpose can use the generic session and fulfilment boundary
  without changing the public checkout schema.

### Milestone exit gate

- [x] Pass equivalent lifecycle, security, idempotency, webhook, reconciliation,
  refund, and polling suites for subscriptions and credit packs.

## 10. Consumer migration

### Billmesh Console

- [x] Replace Razorpay-specific checkout models with the redirect-only checkout
  contract.
- [x] Replace subscription modal checkout with navigation to the Billmesh hosted
  URL and provider-neutral transition polling after return.
- [x] Replace credit-pack modal checkout with navigation to the Billmesh hosted
  URL and provider-neutral purchase polling after return.
- [x] Remove Razorpay callback submission and the payment confirmation API call
  from Console flows.
- [x] Remove Razorpay script loading, CSP origins, public-key handling, provider
  order handling, and provider-specific customer messages from Console.
- [x] Preserve pending, delayed, failed, cancelled, expired, offline, and retry
  UX using only Billmesh states.
- [x] Clear checkout and polling state safely when authenticated workspace
  context changes.

### Daybook and other applications

- [x] Publish a migration guide showing create, redirect, return, and poll for
  subscriptions and credit packs.
- [x] Provide provider-neutral SDK types or generated clients from OpenAPI.
- [x] Remove provider SDKs, provider CSP entries, provider callback handlers,
  public keys, order/session IDs, and confirmation requests from each consumer.
- [x] Register exact success and cancellation URLs for every application and
  environment.
- [x] Ensure return pages display pending state until Billmesh polling reaches a
  final state.
- [x] Add consumer contract tests that fail if provider-specific checkout fields
  or branching reappear.

### Milestone exit gate

- [x] Demonstrate that changing provider selection for a test cohort requires no
  Daybook, Console, or other consuming-application code or deployment change.

## 11. Observability, support, and operations

- [x] Add provider-neutral metrics for session creation, launch, processing,
  completion, failure, cancellation, expiry, token rejection, webhook delay,
  reconciliation, late capture, and refund.
- [x] Keep provider identity only on internal operational metrics where it is
  needed and control label cardinality.
- [x] Add traces linking safe Billmesh session, payment, payable-resource, event,
  and reconciliation identifiers without recording tokens or payment data.
- [x] Add dashboards for conversion, provider health, webhook latency, processing
  age, expiry, late captures, refund backlog, and fulfilment mismatches.
- [x] Add alerts for provider outage, signature failures, webhook backlog,
  processing SLO breach, reconciliation backlog, late captures, and refund
  failures.
- [x] Extend support lookup to find a checkout by safe Billmesh or provider
  reference while enforcing tenant and role authorization.
- [x] Write hosted-checkout incident, provider outage, webhook failure,
  late-capture, refund, token leak, and rollback runbooks.
- [x] Define finance, engineering, incident-response, and customer-support owners.
- [x] Define retention and deletion policy for sessions, provider payloads,
  branding snapshots, reconciliation evidence, and audit records.

### Milestone exit gate

- [x] Exercise every alert and runbook in a non-production environment and retain
  the incident simulation evidence.

## 12. End-to-end quality gates

### Automated topology

- [x] Extend the fake-provider topology to exercise the generic adapter contract.
- [x] Add a second fake provider with different identifiers and event ordering to
  prove the consumer contract is not accidentally Razorpay-shaped.
- [ ] Add hosted-checkout browser automation with realistic provider launch,
  success, failure, dismissal, processing, and expiry behavior.
- [x] Run integration tests against real PostgreSQL with API, worker, hosted app,
  fake providers, and consumer return pages.

### Required journeys

- [x] Complete a subscription checkout successfully through each fake adapter.
- [x] Complete a credit-pack checkout successfully through each fake adapter.
- [x] Cancel each paid purpose before provider launch.
- [x] Dismiss each paid purpose after provider launch without authoritative
  payment evidence.
- [x] Process a provider failure for each paid purpose.
- [x] Process a delayed webhook while the customer returns and polls.
- [x] Recover a permanently lost webhook through reconciliation.
- [x] Replay duplicate and reversed-order provider events.
- [x] Capture after cancellation and verify the approved refund or attention
  workflow.
- [x] Capture after expiry and verify the approved refund or attention workflow.
- [x] Refresh, reopen, and use duplicate tabs without duplicate payment objects
  or fulfilment.
- [x] Switch the configured provider and complete new sessions while old sessions
  remain pinned to their original provider.
- [x] Attempt tampered, expired, revoked, enumerated, and cross-tenant tokens.
- [x] Attempt unregistered, malformed, downgraded, and open-redirect return URLs.
- [x] Verify amounts, currencies, descriptions, branding, and expiry come only
  from server-owned snapshots.
- [x] Verify no provider secret, checkout token, raw payment data, or sensitive
  provider error appears in browser storage, API responses, logs, metrics,
  traces, screenshots, or test output.

### Performance and resilience

- [x] Load-test session creation, token lookup, hosted-page reads, provider
  launch, webhook bursts, polling, expiry, and reconciliation at approved peaks.
- [x] Test provider latency, rate limiting, partial outage, total outage, and
  recovery without exhausting API or worker resources.
- [x] Test database failover and transaction retry around session creation,
  webhook application, and fulfilment.
- [x] Define and verify SLOs for hosted-page availability, session creation,
  webhook acknowledgement, payment convergence, and reconciliation.

### Milestone exit gate

- [x] Pass backend, web, consumer, OpenAPI, migration, security, accessibility,
  E2E, load, resilience, and production-build gates with retained evidence.

## 13. Rollout and legacy removal

### Staged rollout

- [x] Remove temporary hosted-checkout rollout flags after the fresh-project
  rollout; checkout infrastructure is now required and always active.
- [ ] Deploy schema and dormant code before enabling hosted checkout traffic.
- [ ] Enable internal test applications and synthetic traffic first.
- [ ] Enable one non-production application for subscription checkout.
- [ ] Enable the same application for credit-pack checkout.
- [ ] Run real provider test-mode success, failure, cancellation, expiry, delayed
  webhook, reconciliation, late-capture, and refund journeys.
- [ ] Enable a small production cohort with dashboards, alerts, support coverage,
  and rollback owners active.
- [ ] Expand by application, environment, purpose, currency, and provider only
  after the previous cohort meets the approved observation window.

### Rollback

- [x] Prove new session creation can be paused without stopping webhook,
  reconciliation, refund, polling, or support processing for existing sessions.
- [x] Prove provider policy can route new sessions away from an unhealthy adapter
  while in-flight sessions remain pinned.
- [x] Prove the unified API/hosted-web image can roll back without breaking
  already issued URLs.
- [x] Document database, API, hosted-app, provider-policy, and consumer rollback
  boundaries.

### Legacy removal

- [x] Confirm all supported consumers use only the redirect contract.
- [x] Remove the public Razorpay checkout confirmation request and response
  schemas after the compatibility window.
- [x] Remove `client_config`, provider public key, provider order fields, and
  non-redirect presentation modes from the consumer checkout schema.
- [x] Remove Console Razorpay SDK code and provider-specific CSP allowances.
- [x] Remove generic API fields and readiness behavior that are named only for
  Razorpay while retaining adapter-internal operations and diagnostics.
- [x] Remove compatibility flags, fallback paths, and dead tests only after
  production rollback is no longer required.
- [x] Update consumer, API, security, operations, deployment, and support
  documentation to make hosted checkout the sole supported paid flow.

### Final acceptance

Offline prerequisite: the provider-neutral evidence template, audit runbook,
fail-closed verifier, and `TEST-022` contract ensure the final two items cannot
pass with placeholder evidence, a non-zero blocker count, or a missing owner
approval. This gate does not complete deferred browser automation or rollout.

- [x] Demonstrate subscription and credit-pack checkout from an unmodified
  consumer while switching new sessions between Razorpay and a second adapter.
- [x] Demonstrate that browser redirects and callbacks alone cannot fulfil a
  payment, subscription, invoice, ledger entry, or credit grant.
- [x] Demonstrate duplicate, delayed, out-of-order, and missing webhooks converge
  through idempotent processing and reconciliation.
- [x] Demonstrate tampered tokens and unregistered return URLs cannot cross
  application, environment, account, or product boundaries.
- [ ] Confirm no unresolved critical or high security, financial-integrity,
  reliability, accessibility, or provider-neutrality finding remains.
- [ ] Obtain engineering, security, finance/reconciliation, operations, support,
  and product sign-off.

## 14. Stripe readiness gate

Stripe implementation is not required to launch the first hosted Razorpay flow,
but the following checks prove the architecture can accept it without consumer
changes.

- [x] Implement a Stripe test adapter only after the generic adapter and hosted
  Razorpay path pass their gates.
- [x] Pass the same adapter conformance suite without adding Stripe fields to the
  public checkout contract.
- [x] Map Stripe Checkout or PaymentIntent lifecycle events into the approved
  common state transition table.
- [x] Verify Stripe webhook signatures, duplicate events, delayed delivery,
  reversed ordering, fetch reconciliation, cancellation, expiry, and refund.
- [x] Complete subscription and credit-pack journeys using the same consumer
  create, redirect, return, and poll code.
- [x] Switch a test cohort between Razorpay and Stripe using Billmesh policy only.
- [x] Record evidence that no consuming application changed or branched on
  provider identity.
