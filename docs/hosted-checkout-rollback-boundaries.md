# Hosted checkout rollback boundaries

Hosted checkout is split into persistence, API orchestration, provider policy,
the independently deployed hosted web application, and consumer navigation.
A rollback changes only the failing boundary. Issued sessions and financial
evidence remain authoritative in Billmesh throughout every rollback.

| Boundary | Safe rollback action | Must remain active | Prohibited action |
| --- | --- | --- | --- |
| Database | Leave migration 27 applied and roll the application forward after repair. | Session, purchase, payment, provider-event, reconciliation, refund, invoice, grant, ledger, and audit evidence. | Running `migrate down` while hosted traffic or retained evidence exists. |
| API session emission | Set only `HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED=false` to stop selection for new sessions. | Hosted UI APIs, generic orchestration, webhooks, worker reconciliation, refunds, polling, and support lookup for issued sessions. | Disabling the UI, orchestration, webhook, or worker paths while non-final sessions exist. |
| Hosted web application | Restore a previous successful production Cloudflare Pages deployment by deployment UUID. | The API, worker, database schema, provider policy, consumer return pages, stable `/session/<opaque-token>` route, and runtime API origin. | Rebuilding an old commit with new dependencies, placing checkout tokens in workflow inputs/logs, or coupling the Pages rollback to an API rollback. |
| Provider policy | Stop expansion and route only newly created sessions to a healthy configured adapter. | Persisted provider, environment, merchant account, adapter contract version, webhooks, fetch reconciliation, and refunds for every in-flight session. | Rebinding an issued session to another provider or disabling the unhealthy adapter's inbound/reconciliation processing before its sessions are final. |
| Consumer | Restore a consumer release that still performs create, redirect, return, and poll using the provider-neutral contract. | Registered return URLs and polling for every payable resource already created. | Reintroducing provider SDKs, callbacks, public keys, order interpretation, or browser-authoritative fulfilment. |

Provider failover is configured as an explicit ordered Billmesh policy. It is
evaluated only for new sessions before their adapter identity is persisted.
See `docs/provider-failover-policy.md`; never use failover to repin an existing
session or to retry a possibly committed mutation through another provider.

## Ordered incident response

1. Pause cohort expansion and record the affected release and rollback owner.
2. If creation is unsafe, pause response emission before changing another
   boundary. Do not invalidate issued tokens.
3. Roll back only the failing component. The checkout Pages workflow and API
   Helm workflow use separate environments, credentials, and concurrency
   groups.
4. Verify issued-session read/launch, payable polling, webhook acknowledgement,
   reconciliation, refund processing, and support lookup as applicable.
5. Continue monitoring until every issued session is final and finance confirms
   convergence.

## Evidence gates

```sh
make test-hosted-checkout-emission-pause
make test-hosted-checkout-web-rollback
```

The first gate proves the API emission boundary. The second records an issued
URL, replaces only the checkout service, asserts the API service identity did
not change, and proves the same URL and token still read, launch, and poll after
the replacement. Provider-policy rerouting remains a separate gate and cannot
be accepted until two adapters are configured so new-session selection can be
observed moving between them.
