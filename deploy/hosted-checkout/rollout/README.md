# Hosted checkout rollout profiles

Apply exactly one profile to the API runtime Secret together with the hosted
checkout origin, token key, return URL registry, and provider credentials. These
files contain no secrets and must not be applied directly as a complete Secret.

Promote in numeric order:

1. `00-dormant.env` loads schema and code without serving or emitting checkout.
2. `10-internal-synthetic.env` enables both paid purposes only for the internal
   synthetic application in development.
3. `20-daybook-development-subscriptions.env` enables only Daybook subscription
   transitions in development.
4. `30-daybook-development-all-paid.env` adds Daybook credit-pack purchases.

Each promotion requires the preceding stage's observation window, dashboards,
alerts, and rollback owner to be accepted. To pause new sessions, set
`HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED=false` while leaving the UI and
generic orchestration enabled until every issued session is final.

Before promoting the dormant profile, run:

```sh
make test-hosted-checkout-dormant
```

This gate validates the deployment environment contract, boots the migrated API
and worker with `00-dormant.env` semantics, proves checkout creation fails
closed, proves the browser API does not advertise CORS access, and confirms the
checkout schema is present without an emitted session.

Before promoting the internal synthetic profile, run:

```sh
make test-hosted-checkout-synthetic
```

This gate uses `10-internal-synthetic.env`, launches the selected adapter for a
subscription transition and credit-pack purchase, and proves an ordinary
application cannot enter the synthetic cohort.

Before promoting Daybook subscription checkout in non-production, run:

```sh
make test-hosted-checkout-daybook-subscriptions
```

This gate uses `20-daybook-development-subscriptions.env`, launches a Daybook
subscription checkout, and proves credit-pack checkout remains outside the
same application's rollout cohort.

Before adding Daybook credit-pack checkout in non-production, run:

```sh
make test-hosted-checkout-daybook-all-paid
```

This gate uses `30-daybook-development-all-paid.env`, launches both Daybook
paid purposes through the configured adapter, and proves the development
cohort does not include Daybook staging.

Before accepting the response-emission rollback boundary, run:

```sh
make test-hosted-checkout-emission-pause
```

This two-stage gate creates an unlaunched session with the all-paid profile,
recreates only the API with `rollback-pause.env`, and then proves that new
session creation is blocked while the issued session can still launch,
reconcile a capture, be polled, receive a refund webhook, and be found through
the audited support lookup. The gate keeps its short-lived checkout token in a
named Docker volume and removes that volume during cleanup.

Before accepting the independent hosted-web rollback boundary, run:

```sh
make test-hosted-checkout-web-rollback
```

This gate records an issued URL against a candidate checkout release, replaces
only the checkout service with a previous release marker, verifies the API
service identity did not change, and proves the same URL and token can still
read, launch, and poll afterward.
