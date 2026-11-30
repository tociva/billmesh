# Provider-neutral hosted checkout architecture

Status: approved  
Decision scope: Phase 1 of the hosted checkout implementation plan  
Initial paid purposes: subscription transitions and credit-pack purchases

Approval recorded: 2026-11-30, project requester. Cross-functional release
sign-off remains part of the final acceptance gate.

This document defines the Billmesh-owned checkout boundary and lifecycle. It is
provider-neutral by design: a consuming application creates a Billmesh payable
resource, follows a Billmesh URL, returns to its own page, and polls Billmesh.
Provider objects, SDKs, callbacks, credentials, and state names do not cross the
consumer boundary.

## 1. Invariants

1. PostgreSQL is authoritative for Billmesh state.
2. A browser redirect, page close, SDK callback, or application return request
   is never authoritative payment evidence.
3. Only a verified provider webhook or a verified provider fetch performed by
   Billmesh may advance payment state.
4. Captured payment evidence is monotonic. Failure, cancellation, expiry, and
   older events cannot erase it.
5. Financial fulfilment is transactional and idempotent. A capture can produce
   at most one subscription mutation or credit grant and at most one invoice.
6. Every checkout session is permanently pinned to one provider, provider
   environment, and merchant account before a provider mutation is attempted.
7. Provider policy changes affect new sessions only.
8. Checkout expiry is the deadline for beginning payment. An already verified
   in-progress payment may use the bounded processing window defined below.

## 2. Resource model

### 2.1 Payable resource

A payable resource is a Billmesh-owned business operation that may require
money before it can be fulfilled. The initial purpose values are:

- `subscription_transition`
- `credit_pack_purchase`

Each purpose resolves an immutable subject identifier to purpose-specific
behavior through an internal registry. A purpose implementation must provide:

- the account, application, environment, and product that own the subject;
- the server-owned amount and currency;
- the display snapshot used by hosted checkout;
- its current common payable state;
- its checkout and processing deadlines;
- an idempotent capture-fulfilment operation;
- expiry and cancellation behavior; and
- refund or reversal behavior.

Adding a future invoice, one-time payment, or renewal purpose requires a new
registry implementation and purpose-specific fulfilment logic. It does not add
fields to the public checkout response and does not change provider adapters.

### 2.2 Checkout session

A checkout session is the customer-facing opportunity to pay one payable
resource. It owns the opaque hosted URL, display and return snapshots, expiry,
and selected provider routing.

One checkout session owns exactly one Billmesh payment/provider object. A
provider may allow multiple customer payment-method attempts inside that
object, but those are provider-internal attempts rather than new Billmesh
sessions. This is compatible with a Razorpay order and with a future Stripe
Checkout Session or PaymentIntent.

A retry after a terminal failed, cancelled, or expired session creates a new
checkout session and payment through an explicit Billmesh retry operation. The
new session remains linked to the same payable resource. It uses a new
idempotency key and token, revalidates price and eligibility, and cannot coexist
with another active session for that payable resource. Replaying the original
creation request remains a read of the original result; it never creates an
unrequested second charge opportunity.

### 2.3 Payment and provider evidence

The payment is the financial attempt associated with the checkout session. It
stores normalized financial state and safe provider references. Provider events
are immutable evidence records linked to the payment when resolvable.

The relationships are:

```text
payable resource 1 ----- * checkout session 1 ----- 1 payment
       |                                              |
       |                                              * provider event
       |
       +-- completed subscription transition ----- subscription + invoice
       |
       +-- completed credit-pack purchase -------- credit grant + ledger + invoice
```

Only one checkout session for a payable resource may be active at a time. Only
one payment associated with that payable resource may be accepted as its
fulfilling capture. Additional captured provider payments are conflicting
financial evidence and enter duplicate-payment refund/reconciliation handling.

### 2.4 Immutable session snapshot

The following values are snapshotted when a session is created and cannot be
changed in place:

- purpose and subject identifier;
- account, application, environment, and product identifiers;
- product name and selected plan, pack, or payable-item name and description;
- amount in integer minor units and normalized ISO 4217 currency;
- merchant display name, approved logo reference, accent color, and support
  reference under the branding schema version;
- success and cancellation URLs after registration and validation;
- checkout creation time, expiry, and processing deadline policy;
- provider, provider environment, merchant account, and adapter contract
  version; and
- checkout-session schema version.

Mutable operational fields such as state, provider references, timestamps,
failure category, and optimistic-concurrency version are not presentation
inputs and may change only through the state machine.

### 2.5 Versioning

`checkout_sessions.schema_version` begins at `1` and identifies the persisted
snapshot shape. Readers must continue to understand every version retained by
the data-retention policy; migrations may add a new version but must not
reinterpret an old snapshot.

The internal adapter contract begins at `v1`. A session persists the adapter
contract version used to create its provider object. Breaking adapter changes
require a parallel version until every in-flight session on the old contract is
terminal. Public HTTP compatibility remains under `/v1`; additive diagnostic
metadata cannot change consumer behavior, and provider-specific fields are
forbidden from the public checkout contract.

## 3. Distinct state machines

Billmesh deliberately does not collapse checkout UX, financial evidence, and
business fulfilment into one status.

### 3.1 Payable-resource states

| State | Final | Meaning |
| --- | --- | --- |
| `requires_payment` | No | The resource is eligible for payment and has no verified in-progress payment. |
| `processing` | No | Verified provider evidence says payment is authorized or otherwise in progress. |
| `completed` | Yes | Capture was verified and purpose-specific fulfilment committed. |
| `failed` | Yes | A non-retryable failure ended this attempt; a new session requires an explicit retry operation. |
| `cancelled` | Yes | Billmesh accepted cancellation before capture or verified processing. |
| `expired` | Yes | The payment-start deadline, or the processing deadline where applicable, passed without an accepted capture. |

Refunds do not rewrite the historical fact that a payable resource completed.
They update payment/refund records and apply purpose-specific compensating
behavior.

### 3.2 Checkout-session states

| State | Final | Meaning |
| --- | --- | --- |
| `open` | No | The hosted URL is valid and no provider UI is currently known to be active. |
| `launched` | No | Billmesh issued launch data for the pinned provider object. This is UX state, not payment evidence. |
| `abandoned` | No | The customer dismissed or left the hosted flow. The session may be reopened until expiry. |
| `processing` | No | Verified provider evidence says payment is authorized or pending settlement. |
| `completed` | Yes | Capture was verified and payable-resource fulfilment committed. |
| `failed` | Yes | The session cannot continue because of a non-retryable provider or Billmesh failure. |
| `cancelled` | Yes | Billmesh accepted cancellation under the cancellation rules. |
| `expired` | Yes | No acceptable capture arrived by the applicable deadline. |

`launched` and `abandoned` may be derived from safe hosted-page signals, but
they cannot advance the payable resource or payment. A page close by itself
never produces `cancelled`.

### 3.3 Normalized payment states

The generic payment layer uses `created`, `pending`, `authorized`, `captured`,
`failed`, `cancelled`, `expired`, `partially_refunded`, and `refunded`.
`unknown` is a reconciliation outcome, not a financial assertion. Dispute and
chargeback evidence is recorded separately until its business lifecycle is
approved.

## 4. State transition table

### 4.1 Checkout and payable transitions

| Current session | Trigger | Required evidence | Next session | Next payable |
| --- | --- | --- | --- | --- |
| none | Create eligible paid resource | Billmesh transaction and idempotency checks | `open` | `requires_payment` |
| `open` or `abandoned` | Launch provider UI | Valid token, unexpired session, recovered or created provider object | `launched` | unchanged |
| `launched` | Hosted page is dismissed or left | Hosted-page UX signal | `abandoned` | unchanged |
| `open`, `launched`, or `abandoned` | Provider reports retryable customer-attempt failure | Verified webhook or fetch; provider object remains payable | `open` | `requires_payment` |
| `open`, `launched`, or `abandoned` | Provider reports authorized/pending | Verified webhook or fetch with matching merchant, amount, and currency | `processing` | `processing` |
| `processing` | Provider remains pending | Verified fetch or newer verified event | `processing` | `processing` |
| any non-final state | Provider reports capture | Verified matching capture plus idempotent fulfilment transaction | `completed` | `completed` |
| `open`, `launched`, or `abandoned` | Application requests cancellation | Row lock, no capture, no verified processing, provider cancellation where required | `cancelled` | `cancelled` |
| `processing` | Application requests cancellation | Cancellation is rejected; reconciliation continues | `processing` | `processing` |
| `open`, `launched`, or `abandoned` | Checkout deadline passes | Worker lock and no verified pending/authorized/captured evidence | `expired` | `expired` |
| `processing` | Processing deadline passes | Final provider fetch remains non-captured or unknown | `expired` | `expired` |
| any non-final state | Non-retryable creation, validation, or provider failure | Local validation or verified provider evidence | `failed` | `failed` |
| any final state | Browser callback or redirect | Browser signal only | unchanged | unchanged |

### 4.2 Processing deadline

`expires_at` is both the hosted session's payment-start deadline and the
associated payable resource's checkout deadline. It is identical on both
records.

Verified provider evidence received before `expires_at` may move a session to
`processing`. That session no longer accepts new launches, but reconciliation
continues until `processing_deadline_at`, initially defined as 24 hours after
`expires_at`. The duration is server configuration snapshotted on the session,
not consumer input.

A capture may complete during the processing window only when verified
provider data binds it to the existing object and shows the payment was started
no later than `expires_at`. At `processing_deadline_at`, Billmesh performs a
final provider fetch. If capture is still not verified, the session and payable
resource expire and an unresolved or contradictory provider result creates a
reconciliation issue.

## 5. Provider normalization contract

Every adapter must return a normalized observation containing:

- adapter name and contract version;
- provider environment and merchant account;
- provider object, payment, event, refund, and dispute references when present;
- normalized payment outcome;
- whether the provider object is still customer-retryable;
- amount, currency, and provider occurrence time;
- signature/fetch verification method;
- provider idempotency reference; and
- a stable Billmesh failure category without raw provider text.

An observation cannot mutate state until generic orchestration validates the
stored provider pin, ownership, expected amount and currency, and monotonic
precedence. Adapter-specific state names never reach purpose fulfilment or a
consumer response.

### 5.1 Razorpay mapping

| Razorpay evidence | Normalized result | Checkout/payable effect |
| --- | --- | --- |
| Order created and payable | `created` | Session remains `open`; payable remains `requires_payment`. |
| `payment.authorized` with matching order | `authorized` | Both move to `processing`. |
| `payment.captured` | `captured` | Complete once through generic fulfilment. |
| `order.paid` with a matching captured payment | `captured` | Redundant recovery evidence; converges with `payment.captured`. |
| `payment.failed` while the order remains payable | Retryable attempt failure | Session returns to `open`; payable returns to or remains `requires_payment`. |
| Terminal provider/order failure | `failed` | Both become `failed` when no safe retry remains in the object. |
| Provider object expires before verified processing | `expired` | Both become `expired`. |
| `refund.processed` below captured total | `partially_refunded` | Checkout/payable completion remains historical; apply purpose refund policy. |
| `refund.processed` reaching captured total | `refunded` | Checkout/payable completion remains historical; apply purpose refund policy. |
| Signed unsupported event | No normalized mutation | Record and acknowledge; state is unchanged. |
| Browser dismissal or callback | No financial result | Update UX state only and refresh Billmesh status. |

Razorpay does not provide an authoritative customer cancellation event for a
browser dismissal. Therefore dismissal is `abandoned`, not `cancelled`.

### 5.2 Stripe adapter requirement

A future Stripe adapter must satisfy the same normalized observation contract
and conformance suite. It may use Checkout Sessions, PaymentIntents, or another
approved Stripe object internally. Its event names, client secret, publishable
key, session ID, PaymentIntent ID, and SDK result are forbidden from the public
Billmesh checkout contract.

Stripe implementation must explicitly map creation, requires-action, pending,
authorization, capture, failure, cancellation, expiry, partial refund, full
refund, dispute, and chargeback evidence. Any state without an approved common
mapping is recorded for diagnostics and cannot fulfil a payable resource.

## 6. Race precedence and recovery

Precedence is evaluated under database locks and uniqueness constraints:

1. A matching verified capture has the highest financial precedence.
2. A refund can change refund state but cannot erase the capture record.
3. Pending or authorized evidence outranks retryable attempt failure.
4. Retryable failure, abandonment, and browser signals do not close a provider
   object that remains payable.
5. Terminal cancellation, expiry, or failure closes the Billmesh session, but a
   later verified capture is retained as late financial evidence.
6. Older or lower-precedence evidence is recorded idempotently and performs no
   state downgrade.

### 6.1 Failure followed by capture

A failed customer attempt on a still-payable provider object is retryable and
does not make the session terminal. A later matching capture before the
applicable deadline completes normally. A capture received after the Billmesh
session is terminal follows late-capture handling instead.

### 6.2 Duplicate capture

The same provider event or the same provider payment ID is an idempotent no-op
after the first successful transaction. A different captured payment ID for the
same checkout session is a duplicate charge: retain both evidence records,
fulfil only once, and refund or raise a reconciliation issue for the additional
capture.

### 6.3 Capture after expiry or cancellation

Billmesh records the payment as captured but does not reopen or fulfil a
terminal payable resource. It creates a `late_capture` reconciliation issue.
Where the pinned adapter supports idempotent server-side refunds, Billmesh
requests a full refund using a deterministic refund idempotency key. Until the
refund is verified, the issue remains open. Where automatic refund is not
supported, or its result is uncertain, the issue requires the audited
operator-assisted refund workflow.

### 6.4 Cancellation while processing

Billmesh rejects application cancellation with `409` once verified payment
state is pending or authorized. It continues reconciliation. If cancellation
and capture race, both paths lock the same session and payment; verified capture
and fulfilment win when the payable resource was still eligible. A browser
cancel action only changes hosted-page UX and redirects according to policy.

### 6.5 Lost provider-create response

Provider creation uses a deterministic provider idempotency reference derived
from the Billmesh payment operation. Billmesh persists the session, payment,
provider pin, expected financial values, and operation reference before the
network call. After a timeout or connection loss, it recovers or fetches the
provider object through the adapter. It must not create another object until
the first operation is proven absent or terminal.

### 6.6 Permanently lost webhook

Reconciliation fetches the pinned provider object and normalizes the response
through the same validation and state-application path as webhooks. A verified
fetch has equal authority to a verified webhook. Therefore a permanently lost
webhook cannot strand a captured payment or require browser confirmation.

### 6.7 Out-of-order events

Provider occurrence time and monotonic precedence determine application order;
HTTP receipt order does not. Events are always retained idempotently. A failure
received after capture cannot downgrade the payment. An earlier authorization
received after capture is diagnostic only.

## 7. Refunds, disputes, and chargebacks

A partial refund leaves the checkout session and payable resource completed,
updates the payment to `partially_refunded`, creates the appropriate credit note
or accounting record, and applies the snapshotted purpose policy. A full refund
updates the payment to `refunded` and applies the purpose's full-refund policy.

For credit packs, refund processing reverses only safely reversible credits and
raises an issue for consumed or otherwise unrecoverable value. For
subscriptions, the snapshotted product policy determines whether entitlements
are revoked or retained. Neither policy rewrites the original checkout as if it
never completed.

Disputes and chargebacks are recorded as verified financial evidence but do not
automatically change entitlements, credits, invoices, or common payable state
until a separately approved lifecycle covers opened, won, lost, reversed,
duplicate, and out-of-order cases. Each unsupported case creates or updates an
operator-visible reconciliation issue.

## 8. Approval record

Approval of this document closes the Phase 1 decisions for:

- the resource model and one-session/one-provider-object retry boundary;
- the three distinct state machines and transition table;
- normalized Razorpay behavior and the future adapter contract;
- processing expiry and reconciliation timing;
- race precedence, duplicate and late-capture handling;
- automatic versus operator-assisted refunds; and
- versioning and provider pinning.

The approval record should include the date and approvers for engineering,
security, finance/reconciliation, operations, support, and product. Any later
change to a financial or terminal-state rule requires an amended decision,
updated conformance tests, and a migration/rollout assessment.
