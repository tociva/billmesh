# Hosted checkout provider adapter contract

Status: implemented for adapter-framework phase  
Contract version: `1`

Billmesh owns provider choice and all provider communication. Applications
continue to receive only the hosted redirect contract; they cannot provide a
provider, provider environment, merchant account, SDK configuration, or
provider object reference.

## Adapter boundary

Every adapter implements `checkout.ProviderAdapter` and owns its credentials,
HTTP client, provider SDK, raw responses, and raw errors. The generic checkout
layer supplies only Billmesh identifiers, purpose, deterministic operation
reference, and integer minor-unit money. The adapter supports:

1. create-or-recover of the provider payment object;
2. provider launch data for the Billmesh-hosted page;
3. webhook signature verification and normalization;
4. authoritative provider-state fetch and normalization;
5. cancellation when advertised by its capabilities; and
6. idempotent refund when advertised by its capabilities.

The normalized outcomes are `created`, `pending`, `authorized`, `captured`,
`failed`, `cancelled`, `expired`, `partially_refunded`, `refunded`, and
`unknown`. An observation is not eligible for state mutation until generic
orchestration verifies its persisted adapter identity, amount, currency,
verification method, and occurrence time.

## Failure boundary

Adapters classify failures as timeout, rate limit, malformed response,
uncertain commit, authentication failure, provider outage, unsupported
currency, disabled provider, invalid webhook, or provider conflict. The
application-facing mapping remains one of the stable Billmesh failure codes.
`AdapterError.Error` never includes the provider's raw error; the cause remains
available only for controlled internal diagnostics.

## Registry and selection

The registry is keyed by normalized provider name and environment. Its adapter
identity additionally contains merchant account and adapter contract version,
which are persisted as the immutable session pin.

Selection is evaluated only for new sessions. Ordered server rules can match:

- application and Billmesh environment;
- merchant account and product;
- normalized currency and required feature; and
- a deterministic 10,000-bucket rollout cohort.

The selected adapter must be enabled, support the requested currency and
features, and report healthy. Any untrusted provider or provider-environment
override is rejected. Existing sessions resolve the exact persisted identity
without reevaluating current rules, so configuration changes affect only new
sessions.

`MutationCoordinator` persists the adapter identity through
`ProviderPinPersister` before calling `CreateOrRecover`. If persistence fails,
no provider mutation is attempted.

## Readiness and diagnostics

Generic readiness reports the `payments` capability and safe per-adapter
diagnostics: provider, environment, contract version, enabled/healthy flags,
stable failure category, supported currencies, and features. It deliberately
omits merchant identity, credentials, endpoints, provider error text, and
launch payloads.

## Conformance gate

The shared conformance suite exercises create/recover idempotency, hosted-page
launch preparation, signed webhook normalization, authoritative fetch,
cancellation, and refund. The initial gate runs a fake adapter and two
independent adapter doubles through that suite. Separate policy tests cover
default and rule selection, disabled and unhealthy adapters, unsupported
currency, rollout cohorts, immutable existing-session pins, and rejected
consumer overrides. Fault injection covers timeout, rate limit, malformed
response, uncertain commit, authentication failure, and provider outage.

Run the framework evidence with:

```bash
go test ./internal/checkout/...
```

## Consumer-independent cohort switch evidence

`TestProviderCohortSwitchDoesNotChangeConsumerCheckoutContract` routes two
Daybook production cohort keys through different registered adapters while
serializing the same application-facing response. The test asserts that the
internal provider pins differ, the public response remains byte-for-byte
identical, and neither provider name appears in the response. Consumer requests
contain no provider selector, so changing the server-side rollout rule requires
no Daybook or Console code, configuration, or deployment.

Run the focused evidence with:

```bash
go test -count=1 ./internal/checkout -run TestProviderCohortSwitchDoesNotChangeConsumerCheckoutContract
```
