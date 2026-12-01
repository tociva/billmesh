# Hosted checkout consumer migration

Billmesh applications use one provider-neutral browser flow for subscriptions,
credit packs, and future paid resources. Applications create a payable resource,
redirect to the returned Billmesh URL, and poll that resource after the customer
returns. A redirect is never evidence that payment succeeded.

## Required application flow

1. Create the payable resource with an `Idempotency-Key` and the application's
   registered success and cancellation URLs.
2. Persist only the Billmesh resource ID and local application context needed
   after navigation. Do not persist the opaque checkout URL or provider data.
3. Navigate the top-level browser window to `checkout.url` when
   `checkout.presentation` is `redirect`.
4. On either return page, recover the Billmesh resource ID and poll its Billmesh
   endpoint until the state is final.
5. Treat `requires_payment` and `processing` as pending. Treat only `completed`,
   `failed`, `cancelled`, or `expired` as final.
6. Refresh application billing data after Billmesh reports `completed`.

The application must not load a payment-provider SDK, receive provider browser
callbacks, call a payment-confirmation endpoint, inspect provider identity, or
infer payment success from the success URL.

## Subscription transition

Create a transition:

```http
POST /v1/subscription-transitions
Idempotency-Key: <application-generated UUID>
Content-Type: application/json

{
  "plan_id": "plan_pro_monthly",
  "success_url": "https://app.example/billing/checkout-return",
  "cancel_url": "https://app.example/billing/checkout-return"
}
```

Redirect using only the common checkout fields:

```ts
type HostedCheckout = {
  presentation: 'redirect';
  url: string;
  expires_at: string;
  success_url: string;
  cancel_url: string;
};

sessionStorage.setItem(
  'pending-billmesh-checkout',
  JSON.stringify({ kind: 'subscription_transition', resourceId: transition.id }),
);
window.location.assign(transition.checkout.url);
```

After return, poll:

```http
GET /v1/subscription-transitions/{transition_id}
If-None-Match: "<last-etag>"
```

## Credit-pack purchase

Create a purchase:

```http
POST /v1/credit-pack-purchases
Idempotency-Key: <application-generated UUID>
Content-Type: application/json

{
  "credit_pack_id": "pack_10000",
  "success_url": "https://app.example/billing/checkout-return",
  "cancel_url": "https://app.example/billing/checkout-return"
}
```

Persist `{ kind: 'credit_pack_purchase', resourceId: purchase.id }`, redirect to
`purchase.checkout.url`, and poll:

```http
GET /v1/credit-pack-purchases/{purchase_id}
If-None-Match: "<last-etag>"
```

## Return-page behavior

The success and cancellation URLs are navigation hints, not payment outcomes.
Both pages should immediately show a neutral message such as “Checking payment
status” and poll Billmesh. Recommended foreground polling starts at two seconds,
uses capped backoff, and stops after the application's foreground time budget.
If Billmesh still reports `requires_payment` or `processing`, keep the result
pending and allow the customer to check again later.

Do not put checkout tokens, provider references, or payment credentials in
return URLs. Correlate the return with the locally persisted Billmesh resource
ID. Scope stored context to the authenticated application workspace or tenant,
and discard it when that context changes.

## Return URL registration

Every exact URL must be registered for its Billmesh application and environment
before rollout. Wildcard origins and arbitrary client-supplied URLs are not
accepted.

The reviewed runtime registries are maintained in
`deploy/hosted-checkout/return-urls.development.json` and
`deploy/hosted-checkout/return-urls.production.json`. Deploy the applicable
document as the single-line `HOSTED_CHECKOUT_RETURN_URLS` value. Billmesh fails
startup when hosted checkout is enabled without a non-empty registry, rejects
unregistered URLs at resource creation, and revalidates snapshotted URLs before
returning them to the hosted browser.

Registry keys use the authenticated Billmesh application and environment—not
the browser application's name. Consequently, Daybook and Billmesh Console
return URLs used to manage the Daybook product are registered together under
the `daybook` application key.

| Application | Environment | Success URL | Cancellation URL | Owner | Verified |
|---|---|---|---|---|---|
| Billmesh Console subscriptions | local | `http://localhost:4200/app?checkout_return=subscription_transition&checkout_result=success` | `http://localhost:4200/app?checkout_return=subscription_transition&checkout_result=cancel` | Console | [ ] |
| Billmesh Console credit packs | local | `http://localhost:4200/app?checkout_return=credit_pack_purchase&checkout_result=success` | `http://localhost:4200/app?checkout_return=credit_pack_purchase&checkout_result=cancel` | Console | [ ] |
| Billmesh Console subscriptions | production | `https://console.billme.sh/app?checkout_return=subscription_transition&checkout_result=success` | `https://console.billme.sh/app?checkout_return=subscription_transition&checkout_result=cancel` | Console | [ ] |
| Billmesh Console credit packs | production | `https://console.billme.sh/app?checkout_return=credit_pack_purchase&checkout_result=success` | `https://console.billme.sh/app?checkout_return=credit_pack_purchase&checkout_result=cancel` | Console | [ ] |
| Daybook | local | `https://app-local.daybook.cloud/app/management/subscription/payment-success` | `https://app-local.daybook.cloud/app/management/subscription/payment-success` | Daybook | [ ] |
| Daybook | production | `https://app.daybook.cloud/app/management/subscription/payment-success` | `https://app.daybook.cloud/app/management/subscription/payment-success` | Daybook | [ ] |

Replace or extend this table with the deployed URLs for staging and every other
consumer. Registration is complete only after creation succeeds with the exact
URL and a changed path, host, scheme, port, query, or fragment is rejected.

## Migration removal checklist

- [ ] Delete provider SDK loading and provider-specific CSP entries.
- [ ] Delete public provider keys, order IDs, session IDs, and provider callback
  types from browser code.
- [ ] Delete browser-triggered payment-confirmation calls.
- [ ] Replace provider-specific copy and branching with common Billmesh states.
- [ ] Add a contract test that rejects `provider`, `client_config`,
  `checkout_url`, provider order/session IDs, and provider callback fields.
- [ ] Verify delayed, duplicate, and out-of-order provider events affect the
  application only through Billmesh polling results.

The canonical schemas and endpoints are published in `api/openapi.yaml`. Generate
client types from that document or use an application-local type that exactly
matches `HostedCheckout`; do not extend it with provider launch fields.
