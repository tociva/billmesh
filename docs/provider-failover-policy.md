# Hosted checkout provider failover policy

Billmesh may route only new checkout sessions to a configured healthy fallback
adapter. Provider failover is explicit policy, not an automatic retry against a
different gateway after provider mutation.

## Selection boundary

`NewSelectionPolicyWithFailovers` accepts the normal default and cohort rules
plus an ordered list of allowed fallback adapter keys. For a new session,
Billmesh evaluates the selected target first and then each distinct configured
fallback until one satisfies all of the following:

- the adapter is registered and enabled;
- the requested server-owned currency and features are supported;
- adapter readiness is structurally valid; and
- the adapter reports healthy.

If no configured adapter qualifies, selection fails with the primary target's
stable failure classification. Billmesh does not attempt a provider mutation.
Unregistered or unconfigured providers are never discovered dynamically.

## Persisted pin

Selection precedes `MutationCoordinator.CreateOrRecover`. The coordinator
persists the exact provider, environment, merchant account, and adapter contract
version before invoking the provider. After that point:

- retry, launch, webhook, reconciliation, cancellation, and refund operations
  resolve the persisted identity;
- changes to defaults, cohorts, readiness, or fallback order cannot repin the
  session; and
- an unhealthy pinned provider is handled through retry, reconciliation, or
  operator recovery—not by creating a second payment with another provider.

## Consumer boundary

Failover changes only the internal adapter identity selected for a new session.
Subscription transitions and credit-pack purchases continue to expose the same
five-field hosted redirect object. Consumers create the payable resource,
redirect to Billmesh, return, and poll Billmesh without receiving or selecting
the fallback provider.

## Operational use

An operator may add or reorder fallbacks only through reviewed Billmesh policy.
Before changing policy, confirm the fallback's currency, feature, merchant,
webhook, reconciliation, refund, dashboard, alert, and support readiness. Keep
the original adapter configured while any non-final session remains pinned to
it.
