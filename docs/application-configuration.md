# Application configuration for Billmesh

This guide is the environment handoff between an application team, the
Billmesh catalogue administrator, and the Billmesh platform operator. Daybook
is used as the worked example, but Billmesh does not contain a Daybook-specific
runtime rollout. Every application is configured as a product in the Billmesh
catalogue.

Use this guide together with the [consumer integration
guide](how-to-use-billmesh.md) and the generated client contract in
[`api/openapi.yaml`](../api/openapi.yaml).

## Configuration model

Configuration is split by ownership. Do not copy all values into one shared
environment file.

| Owner | Configuration | Storage |
| --- | --- | --- |
| Application team | Billmesh API URL, IdNest client credentials, requested return URLs, and application-side polling state | Application configuration and secret store |
| Billmesh catalogue administrator | Product policy, plans, delegated-access mappings, checkout base URL, and exact return URLs | Billmesh database, managed through the Admin UI/API or catalogue schema v4 |
| Billmesh platform operator | Billmesh deployment, database, IdNest trust, payment-provider credentials, webhook secret, DNS/TLS, and routing | Deployment configuration and secret manager |

Hosted checkout is an always-on Billmesh capability. There are no
`HOSTED_CHECKOUT_ENABLED`, UI, response-emission, consumer-rollout, signing-key,
or master-key settings, including no `HOSTED_CHECKOUT_TOKEN_KEY` or
`HOSTED_CHECKOUT_MASTER_KEY`. Checkout tokens are opaque random handles stored
by hash. Application-specific checkout URLs are catalogue data, not Billmesh
environment variables.

## Values the application team needs

For each environment, agree on this matrix before integration testing:

| Value | Example for Daybook development | Owner |
| --- | --- | --- |
| Billmesh API base URL | `https://api-local.billme.sh` | Billmesh platform |
| Billmesh IdNest resource/audience | Environment-specific registered resource | Billmesh platform / IdNest |
| Product slug (`app` claim) | `daybook` | Billmesh catalogue |
| Environment claim | `development` | Billmesh catalogue / IdNest |
| IdNest authorizer client ID | `daybook-billmesh-authorizer-dev` | Daybook / IdNest |
| IdNest actor client ID and secret | Profile-specific client; secret stays in Daybook's server-side secret store | Daybook / IdNest |
| Success URL | Exact Daybook HTTPS return URL | Daybook |
| Cancel URL | Exact Daybook HTTPS return URL | Daybook |
| Checkout base URL | Billmesh-owned origin that serves hosted checkout | Billmesh catalogue / platform |

The product slug and environment in the delegated token select the checkout
configuration. They must exactly match an active Billmesh product and one of
that product's environment records. The checkout base URL is not a Daybook URL;
it is the public Billmesh origin that serves `/session/<opaque-token>`. Products
may have different checkout origins, although products served by the same
Billmesh deployment will normally use the same origin.

Never send the application team the payment-provider secret, provider webhook
secret, database credentials, internal service tokens, or issued checkout
tokens. The browser receives only the short-lived checkout URL returned for its
own payable resource.

## Billmesh administrator setup

The examples below use the Admin API. The equivalent values can be entered in
the Billmesh Admin UI. An admin token is required; an application billing token
cannot mutate catalogue configuration.

Set local shell variables without committing their values:

```sh
export BILLMESH_API="https://api-local.billme.sh"
export BILLMESH_ADMIN_TOKEN="<admin-access-token>"
export BILLMESH_PRODUCT_ID="<product-uuid>"
export BILLMESH_ENVIRONMENT="development"
export BILLMESH_CHECKOUT_BASE_URL="https://api-local.billme.sh"
```

Replace every angle-bracket placeholder in the examples before running a
command. Keep tokens and client secrets out of shell history when using these
examples outside a disposable local environment.

Find and inspect the product:

```sh
curl -sS \
  -H "Authorization: Bearer $BILLMESH_ADMIN_TOKEN" \
  "$BILLMESH_API/v1/admin/products?status=all&query=daybook&limit=100&offset=0"

curl -sS \
  -H "Authorization: Bearer $BILLMESH_ADMIN_TOKEN" \
  "$BILLMESH_API/v1/admin/products/$BILLMESH_PRODUCT_ID"
```

### 1. Register delegated access

Create the IdNest clients first, then configure the product/environment mapping
in Billmesh. Each actor is assigned one Billmesh-controlled profile; Billmesh
derives its scope. Daybook's development client setup is documented in
[IdNest delegated access](idnest-auth-development.md).

Verify the saved mapping:

```sh
curl -sS \
  -H "Authorization: Bearer $BILLMESH_ADMIN_TOKEN" \
  "$BILLMESH_API/v1/admin/products/$BILLMESH_PRODUCT_ID/delegated-access"
```

The token used by Daybook must resolve to:

- `app: daybook`;
- `environment: development` for this example;
- the configured authorizer/actor pair; and
- the `billing` profile and its derived `billmesh.billing` scope for
  subscription transitions.

See [IdNest delegated access](idnest-auth-development.md) for grant creation,
exchange, token claims, and the exact actor profiles.

### 2. Allow the application return origin in product policy

Billmesh applies an origin-level gate before looking up the environment's exact
return URLs. Add every approved application origin to
`billing_policy.checkout.allowed_redirect_origins`.

An origin contains only the scheme, hostname, and optional port:

```json
{
  "checkout": {
    "allowed_redirect_origins": [
      "https://app.daybook.cloud"
    ],
    "presentation": "redirect",
    "recurring_mandate": false,
    "confirmation": "webhook"
  }
}
```

Do not put a path, query, fragment, wildcard, or credentials in this list.
HTTPS is required except for `http://localhost` and `http://127.0.0.1` during
local development.

The billing policy is product-wide within one Billmesh instance. If that
instance holds multiple application environments, its origin list must contain
the approved origins for all of them. The exact URL gate in the next step is
still isolated by product and environment.

Update the product with:

```http
PATCH /v1/admin/products/{product_id}
Authorization: Bearer <admin-access-token>
Content-Type: application/json

{
  "version": <current-product-version>,
  "billing_policy": <complete-current-policy-with-the-origin-added>
}
```

`PATCH` uses optimistic concurrency. Read the current product first, preserve
the complete billing policy, change only the origin list, and send the current
product `version`. Do not reconstruct the rest of the policy from this example.

### 3. Register the checkout origin and exact return URLs

Configure the product/environment checkout record:

```sh
curl -sS -X PUT \
  -H "Authorization: Bearer $BILLMESH_ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  "$BILLMESH_API/v1/admin/products/$BILLMESH_PRODUCT_ID/checkout-configurations/$BILLMESH_ENVIRONMENT" \
  --data '{
    "environment": "development",
    "base_url": "https://api-local.billme.sh",
    "return_urls": [
      "https://<daybook-development-origin>/billing/checkout-return"
    ],
    "expected_version": 0
  }'
```

Use `expected_version: 0` only when creating the record. For an update, first
read the current record and send its `version` as `expected_version`. `PUT`
replaces the complete return URL list, so retain every URL that must continue
to work.

```sh
curl -sS \
  -H "Authorization: Bearer $BILLMESH_ADMIN_TOKEN" \
  "$BILLMESH_API/v1/admin/products/$BILLMESH_PRODUCT_ID/checkout-configurations"
```

The `base_url` must be a normalized origin with no path, query, fragment, or
trailing slash. It must route to the same Billmesh deployment handling the API
and must serve the hosted-checkout routes. HTTPS is required outside loopback
local development.

Return URLs match exactly, including scheme, host, port, path, and query. A
registration may use a constrained placeholder as an entire query value, for
example:

```text
https://app.daybook.cloud/billing/checkout-return?billmesh_resource_id={billmesh_resource_id}
```

The actual request must replace the placeholder with a URL-safe value. Paths,
origins, query keys, and static query values still match exactly. Wildcards,
fragments, duplicate query keys, nested redirect targets, and arbitrary URLs
are rejected. An application can instead use one exact return URL and keep the
resource ID in tenant-scoped session storage.

### 4. Verify routing and readiness

Check that the API is ready and the configured checkout origin reaches the
Billmesh deployment:

```sh
curl -sS "$BILLMESH_API/readyz"
curl -sS "$BILLMESH_CHECKOUT_BASE_URL/healthz"
```

Readiness must report the configured payment adapter as enabled and healthy.
Do not attempt to probe a real `/session/<token>` route with an invented token.

## Daybook request flow

Daybook obtains an IdNest delegated access token for the correct product and
environment, then creates a transition using an opaque plan ID returned by
Billmesh:

```http
POST /v1/subscription-transitions
Authorization: Bearer <delegated-billing-token>
Idempotency-Key: <application-generated-uuid>
Content-Type: application/json

{
  "plan_id": "<billmesh-plan-uuid>",
  "success_url": "https://<daybook-development-origin>/billing/checkout-return",
  "cancel_url": "https://<daybook-development-origin>/billing/checkout-return"
}
```

For a transition that requires payment, Daybook must:

1. persist the returned transition ID with tenant-scoped local context;
2. navigate the top-level browser to `checkout.url` unchanged;
3. treat the return URL only as navigation, not proof of payment;
4. poll `GET /v1/subscription-transitions/{id}` until the state is final; and
5. refresh the billing snapshot only after Billmesh reports `completed`.

`requires_payment` and `processing` are pending. `completed`, `failed`,
`cancelled`, and `expired` are final. Use the same idempotency key only for an
identical transport retry. A new customer intent requires a new key.

## The two redirect gates

Both gates must accept both `success_url` and `cancel_url`:

| Gate | Scope | Match | Failure message |
| --- | --- | --- | --- |
| Product billing policy | Product-wide | URL origin is in `checkout.allowed_redirect_origins` | `checkout redirect URL is not allowed by the product billing policy` |
| Checkout configuration | Product + token environment | Complete URL matches a registered exact URL or constrained query template | `checkout redirect URL is not registered for the product and environment` |

Both failures use HTTP `400` and code `checkout_redirect_not_allowed`. Use the
message to identify which configuration needs correction.

## Troubleshooting

| Response | Meaning | Action |
| --- | --- | --- |
| `400 checkout_redirect_not_allowed` / “not allowed by the product billing policy” | The return URL's origin failed the product-wide gate | Add the normalized application origin to the complete billing policy and retry |
| `400 checkout_redirect_not_allowed` / “not registered for the product and environment” | The token selected no matching checkout record, or the complete URL did not match | Check token `app`/`environment`, then register the exact URL or approved template |
| `400 checkout_redirect_required` | A paid transition omitted a success or cancel URL | Send both registered URLs |
| `503 checkout_not_configured` | The hosted-checkout runtime or payment provider is not healthy | Billmesh platform operator checks `/readyz`, provider configuration, and deployment health |
| `409 checkout configuration changed; reload and retry` | `expected_version` is stale | Read the current checkout configuration and repeat the complete `PUT` with its version |
| `409 idempotency_conflict` | The same idempotency key was reused with different input | Reuse a key only for an identical retry; generate a new key for new intent |
| `412` stale billing revision | The supplied billing `If-Match` no longer matches | Refresh the billing snapshot and reconsider the transition |
| Checkout URL opens the wrong host or returns 404 | The catalogue `base_url` does not route to the Billmesh API that issued the token | Correct product/environment `base_url`, DNS/TLS, or reverse-proxy routing |

## Acceptance checklist

- [ ] The product slug equals the delegated token's `app` claim.
- [ ] The delegated-access record matches the token environment and actor pair.
- [ ] The application origin is in the product billing policy.
- [ ] The product/environment checkout record exists.
- [ ] The exact success and cancel URLs are registered.
- [ ] The checkout base URL is Billmesh-owned, HTTPS, and correctly routed.
- [ ] `/readyz` reports the payment adapter enabled and healthy.
- [ ] A paid transition returns `requires_payment` and a Billmesh-hosted URL.
- [ ] The application redirects only to the returned URL and polls afterward.
- [ ] The application does not activate access from the browser redirect.
- [ ] A deliberately changed origin, path, port, or query is rejected.
- [ ] No Billmesh or payment-provider secret is present in application browser code.

Catalogue schema v4 exports delegated access and checkout configurations with
the product. See [Catalogue import and export](catalogue-transfer.md) for the
reviewed promotion workflow.
