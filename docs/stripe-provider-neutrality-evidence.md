# Stripe provider-neutrality readiness evidence

Date: 2026-12-03  
Scope: Stripe readiness gate; non-production evidence only

## Outcome

Billmesh can exercise subscription-transition and credit-pack-purchase Stripe
test journeys without changing the application-facing create, redirect, return,
or poll flow. Provider selection, launch material, webhook verification,
PaymentIntent state mapping, reconciliation, cancellation, and refunds remain
inside Billmesh.

This evidence does not enable a production Stripe cohort. It proves that the
provider boundary accepts a second real adapter while leaving the consumer
contract unchanged.

## Retained evidence

| Evidence | Assertion |
| --- | --- |
| `api/hosted_checkout_contract_test.go` | The OpenAPI `Checkout` object has exactly `presentation`, `url`, `expires_at`, `success_url`, and `cancel_url`; provider fields and provider names are rejected. |
| `internal/providers/stripe/policy_test.go` | Billmesh policy selects the real Stripe adapter for a cohort, keeps the default on Razorpay, rejects a client provider override, and resolves an existing session by its persisted Razorpay identity after a policy change. |
| `internal/checkout/stripe_readiness_journey_test.go` | One provider-blind consumer harness completes both paid purposes with the exact trace `create → redirect → return → poll:processing → poll:completed`. Browser return alone does not complete payment; only verified webhook evidence enables completion. |
| `internal/providers/stripe/convergence_test.go` | Duplicate, delayed, reversed, missing-webhook, cancellation, expiry, late-capture, and idempotent refund behavior converges through common Billmesh evidence rules. |
| `internal/providers/stripe/reconciliation_test.go` | PaymentIntent and refund inventory use validated, bounded cursor pagination and reject unsafe or non-advancing scans. |

## Consumer change audit

The Stripe readiness implementation changes only Billmesh provider-adapter,
provider-neutral contract-test, and evidence documentation files. It introduces
no Stripe SDK, key, PaymentIntent type, webhook callback, confirmation call,
provider branch, CSP origin, or provider response field in Daybook, Billmesh
Console, or another consuming application.

The test consumer accepts only:

1. a Billmesh payable-resource handle;
2. the common Billmesh resource containing the hosted redirect contract;
3. a top-level navigation function; and
4. a Billmesh polling function.

It never receives the selected adapter identity or hosted launch payload. The
same compiled function handles both paid purposes. The internal hosted callback
may use adapter launch data, but that callback is outside the consuming
application boundary.

## Verification

Run:

```bash
go test -count=1 ./internal/providers/stripe ./internal/checkout ./api
git diff --check
```

Expected evidence:

- both Stripe paid-purpose readiness journeys pass;
- the provider-policy switch and persisted-pin checks pass;
- Stripe event convergence and reconciliation checks pass;
- the exact provider-neutral OpenAPI contract remains unchanged; and
- the working tree contains no whitespace errors.
