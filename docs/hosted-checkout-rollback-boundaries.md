# Hosted checkout rollback boundaries

Hosted checkout is split into persistence, the unified API/hosted-web runtime,
provider policy, and consumer navigation. Issued sessions and financial
evidence remain authoritative in Billmesh throughout every rollback.

| Boundary | Safe rollback action | Must remain active | Prohibited action |
| --- | --- | --- | --- |
| Database | Leave migration 27 applied and roll the application forward after repair. | Session, purchase, payment, provider-event, reconciliation, refund, invoice, grant, ledger, and audit evidence. | Running `migrate down` while hosted traffic or retained evidence exists. |
| API session emission | Set only `HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED=false` to stop selection for new sessions. | Hosted UI APIs, generic orchestration, webhooks, worker reconciliation, refunds, polling, and support lookup for issued sessions. | Disabling the UI, orchestration, webhook, or worker paths while non-final sessions exist. |
| API and hosted web runtime | Restore a previous verified image digest containing the compatible API binary and checkout assets. | The worker, database schema, provider policy, consumer return pages, stable `/session/<opaque-token>` route, and issued-session data. | Rebuilding an old commit with new dependencies, placing checkout tokens in workflow inputs/logs, or rolling back across an incompatible migration. |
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
3. Roll back the unified API/checkout image to a previously verified digest.
   Console and Admin retain separate release and rollback workflows.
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
URL, replaces the unified API/checkout runtime, and proves the same URL and
token still read, launch, and poll after the replacement. Provider-policy
rerouting remains a separate gate and cannot
be accepted until two adapters are configured so new-session selection can be
observed moving between them.
