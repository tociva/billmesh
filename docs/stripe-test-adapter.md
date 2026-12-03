# Stripe test adapter

The Stripe adapter is a readiness implementation for the provider-neutral
hosted-checkout architecture. It is not wired into a production rollout
profile. Applications continue to receive only Billmesh's hosted redirect URL
and poll the Billmesh payable resource; they never receive a PaymentIntent,
client secret, publishable key, Stripe event, or Stripe status.

## Boundary

- Billmesh creates a PaymentIntent from server-owned amount, currency, purpose,
  account, product, subject, session, and payment snapshots.
- The adapter owns the Stripe secret key, publishable key, webhook secret, API
  version, HTTP authentication, form encoding, idempotency key, and response
  validation.
- The publishable key and PaymentIntent client secret are returned only by the
  authenticated hosted-checkout launch boundary. They are not part of the
  application-facing `checkout` resource.
- The deterministic Stripe `Idempotency-Key` is derived from the Billmesh
  environment and persisted operation reference. Identical Billmesh retries
  therefore recover the same PaymentIntent.
- Provider object, event, refund, and idempotency references remain internal
  reconciliation and support evidence.

## PaymentIntent normalization

| Stripe status or event | Adapter outcome | Billmesh payable interpretation |
| --- | --- | --- |
| `requires_payment_method` | `created` | `requires_payment` |
| `requires_payment_method` after `payment_intent.payment_failed` | `failed`, retryable | remains recoverable until Billmesh policy closes it |
| `requires_confirmation` | `pending` | `processing` |
| `requires_action` | `pending` | `processing` |
| `processing` | `pending` | `processing` |
| `requires_capture` / `payment_intent.amount_capturable_updated` | `authorized` | `processing` |
| `succeeded` / `payment_intent.succeeded` | `captured` | eligible for authoritative fulfilment |
| `canceled` / `payment_intent.canceled` | `cancelled` | `cancelled` |
| unknown future state | `unknown` or rejected as contradictory | no financial mutation |

The adapter verifies that a succeeded PaymentIntent received the expected full
amount. Amount and currency are normalized to Billmesh integer minor units and
uppercase currency codes only after Stripe's lowercase response is validated.

## Webhook verification

The adapter computes the Stripe `v1` HMAC over the exact raw body and the
timestamp in `Stripe-Signature`. It accepts multiple `v1` candidates for secret
rotation, rejects duplicate HTTP signature headers, and enforces a five-minute
delivery-signature tolerance. The event's own creation time may be old; delayed
events remain valid when Stripe signs the actual delivery with a current
timestamp.

Signature verification authenticates evidence but does not directly fulfil a
purchase. The normalized observation still passes Billmesh's persisted adapter
identity, expected-money, deduplication, transition-ordering, and reconciliation
guards.

## Convergence and reconciliation

The adapter implements the same bounded reconciliation inventory interface as
the Razorpay adapter. PaymentIntent and refund listings use Stripe cursor
pagination, validate every object before normalization, and fail the scan rather
than silently truncate it if the configured page bound is exhausted.

Provider-neutral evidence reduction supplies the ordering rules. A retryable
payment failure cannot defeat a later capture; processing evidence received
after capture is stale; identical event IDs are duplicates; conflicting reuse
of an event ID is rejected; and a provider fetch can recover a capture whose
webhook was lost. A capture found after local cancellation or expiry remains a
financial fact but cannot reopen or fulfil the payable resource. It enters the
existing deterministic late-capture refund workflow instead.

The real Razorpay and Stripe adapters are registered together in the policy
contract test. Billmesh can select Stripe for a cohort while leaving the default
on Razorpay, reject a client-requested provider override, and continue resolving
an existing session by its exact persisted Razorpay identity after the default
changes to Stripe. The serialized consumer checkout resource is identical for
both selections.

## Readiness limitation

The adapter is deliberately package-local to the readiness gate. The readiness
suite completes both paid-purpose flows through a provider-blind consumer
harness and retains the provider-neutrality audit in
`docs/stripe-provider-neutrality-evidence.md`. This is architecture evidence,
not authorization to enable a production Stripe cohort; production enablement
still requires an approved hosted Stripe browser experience and the normal
release, security, finance, and operations gates.

Stripe behavior implemented here follows the official
[PaymentIntent status model](https://docs.stripe.com/api/payment_intents/object),
[idempotent request contract](https://docs.stripe.com/api/idempotent_requests),
and [webhook signature guidance](https://docs.stripe.com/webhooks/signature).
