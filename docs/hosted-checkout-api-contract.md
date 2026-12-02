# Hosted checkout public API contract

Status: approved target contract; runtime migration is tracked separately  
API family: Billmesh `/v1`  
Contract version: hosted checkout v1

This document defines the application-facing contract for every paid Billmesh
purpose. It applies equally to subscription transitions, credit-pack purchases,
and future payable resources.

## Checkout response

An active payable resource returns exactly this checkout shape:

```json
{
  "checkout": {
    "presentation": "redirect",
    "url": "https://checkout.billme.sh/session/<opaque-token>",
    "expires_at": "2026-11-30T12:00:00Z",
    "success_url": "https://app.example/billing/success?billmesh_resource_id=<id>",
    "cancel_url": "https://app.example/billing/cancel?billmesh_resource_id=<id>"
  }
}
```

The five fields above are the complete public checkout contract.

- `presentation` is always `redirect`.
- `url` is an absolute Billmesh-hosted URL. Applications must use it unchanged.
- `expires_at` is a UTC RFC3339 timestamp and is identical to the authoritative
  checkout deadline stored on the session and payable resource.
- `success_url` and `cancel_url` are the validated, snapshotted application URLs
  to which Billmesh may redirect the browser.
- Billmesh appends the non-secret `billmesh_resource_id` while creating the
  session and returns the exact final URLs. The application uses that Billmesh
  resource ID to resume polling after return.

The checkout object contains no provider name, public key, provider order or
session ID, SDK configuration, callback value, or provider error. Provider
identity is available only through authorized support/admin diagnostics,
internal observability, and reconciliation records. Consumer behavior must
never branch on it.

## When checkout is null

`checkout` is non-null only while the payable resource is
`requires_payment`, its session is active, and its hosted URL has not expired.
It is null for:

- a free transition or another operation that requires no payment;
- `processing`, because consumers must poll rather than launch another payment;
- `completed`, `failed`, `cancelled`, or `expired`;
- an expired session returned by an idempotent replay; and
- a resource for which no active checkout session can be safely recovered.

An expired URL is never silently replaced by replaying the original creation
request. Replays return the current representation of the original resource,
with `checkout: null` when terminal. Starting another payment opportunity after
a terminal state requires a new creation request and a new idempotency key.

## Common resource fields

Every paid-purpose response contains:

```json
{
  "id": "<Billmesh resource UUID>",
  "status": "requires_payment",
  "failure_code": null,
  "revision": 1,
  "checkout": {}
}
```

Purpose-specific fields may be added alongside these fields. The common status
values are `requires_payment`, `processing`, `completed`, `failed`, `cancelled`,
and `expired`.

Stable resource `failure_code` values are:

| Code | Meaning |
| --- | --- |
| `checkout_unavailable` | Billmesh could not create or recover a usable hosted checkout. |
| `checkout_expired` | The checkout deadline passed without verified processing. |
| `checkout_cancelled` | Billmesh accepted cancellation before verified processing. |
| `payment_failed` | Verified provider evidence ended the payment unsuccessfully. |
| `payment_processing_timeout` | The bounded processing window ended without verified capture. |
| `payment_verification_failed` | Provider evidence could not be bound safely to the expected payment. |
| `provider_unavailable` | A provider dependency remained unavailable beyond the allowed recovery policy. |
| `provider_invalid_response` | A provider response violated the adapter contract. |

Applications may branch on these codes for copy and recovery UX. They must not
display raw provider errors or infer a provider from a code.

## Resource-oriented operations

The target operations are:

| Purpose | Create or start another terminal attempt | Poll |
| --- | --- | --- |
| Subscription transition | `POST /v1/subscription-transitions` | `GET /v1/subscription-transitions/{id}` |
| Credit-pack purchase | `POST /v1/credit-pack-purchases` | `GET /v1/credit-pack-purchases/{id}` |

Creation requires `Idempotency-Key`. Retrying the same HTTP operation with the
same key and input is a transport retry: it returns the original payable
resource and its current checkout representation without creating another
provider payment. Once that resource is `failed`, `cancelled`, or `expired`, an
eligible customer starts another payment attempt by repeating the creation
operation with a new key. Billmesh creates a new payable resource only after
revalidating the server-owned amount, currency, product, and policy; the prior
resource remains pollable as an immutable record of the terminal attempt.

The legacy `POST /v1/payments/orders` response and
`POST /v1/payments/{id}/confirm` callback are not part of the hosted checkout
contract. They remain temporarily available only for the coordinated migration
of existing first-party consumers and are removed after the compatibility
window described below.

## Idempotency

The client key is scoped by the trusted:

- application;
- environment;
- billing account;
- product;
- operation (`create`);
- paid purpose; and
- behavior-affecting target input.

Billmesh hashes a canonical representation of every behavior-affecting field,
including the plan or credit-pack ID, effective intent, and expanded success and
cancel URLs. The same key, scope, and canonical request returns the same payable
resource and current representation of its session. The same scoped key with a
different canonical request returns `409 idempotency_conflict`.

Billmesh never creates a new payment merely because an idempotent response's URL
expired. A new payment opportunity requires a new creation request with a new
idempotency key after the original resource reaches a terminal state.

## Polling and return correlation

Poll responses return an `ETag` derived from resource identity and revision.
Clients send `If-None-Match`; Billmesh returns `304 Not Modified` when the
resource has not changed.

Recommended foreground polling delays are 1, 2, 3, 5, 8, 13, and 21 seconds.
After that sequence, the application shows a durable processing message and may
poll in the background no more frequently than every 30 seconds. It must stop
foreground polling at 60 seconds and stop all polling when a final state is
observed. Provider webhooks and Billmesh reconciliation continue independently
of browser polling.

Billmesh includes only `billmesh_resource_id` in the exact snapshotted return
URLs. It never includes the checkout token or a provider reference. The return
page treats the URL as navigation context, fetches the resource under its normal
application authorization, and trusts only the polled Billmesh state.

## Compatibility and versioning

Hosted checkout is the only supported checkout shape for newly migrated
consumers. Billmesh does not serve a response whose fields change according to
provider. The current Razorpay-shaped contract is a pre-publication legacy
surface for coordinated first-party migration, not an alternative v1 checkout
mode.

During the compatibility window:

1. New hosted-checkout operations and response types are introduced.
2. Console, Daybook, and other first-party consumers migrate to create,
   redirect, return, and poll.
3. Legacy payment-order creation and browser confirmation are marked deprecated
   and excluded from newly generated consumer SDKs.
4. After every supported consumer migrates and rollback observation completes,
   legacy operations and schemas are removed.

Additive purpose-specific fields may be introduced under `/v1`. Removing or
changing a common checkout field, status, or failure-code meaning requires a
new incompatible API version. Adapter changes never require a public API
version because provider details are outside this contract.

