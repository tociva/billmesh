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
