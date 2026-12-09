# Hosted checkout database migration

Billmesh is a pre-launch project. A new database is created directly from
`00001_billmesh_baseline.sql`, and hosted checkout is the only supported
checkout contract. There is no legacy browser checkout or compatibility
window.

The baseline defines the provider-neutral checkout persistence boundary in its
final form. Historical development migrations and their data backfills were
removed before launch because all Billmesh databases were disposable.

## Final schema

- Every payment uses `checkout_contract = 'hosted_v1'`.
- Every payment is pinned to a provider, environment, merchant account, and
  adapter contract version through its checkout session.
- Provider-created resources use `provider_object_id`; no public or database
  contract exposes a Razorpay order ID.
- Provider creation idempotency uses `provider_idempotency_reference` instead
  of a receipt-shaped field.
- Browser checkout confirmation hashes and timestamps do not exist. Provider
  webhooks and reconciliation are the only authoritative payment inputs.
- Provider events, reconciliation attempts, issues, and support lookup use the
  same provider-neutral object reference.

The baseline contains no temporary Razorpay-shaped columns or non-hosted
checkout contracts. Recreate any experimental database that predates the
baseline instead of attempting to convert its temporary rows.

## Transaction boundary

A hosted checkout creation transaction writes, in order:

1. The payable subscription transition or credit-pack purchase.
2. The Billmesh payment with its provider pin and `hosted_v1` marker.
3. The checkout session with a 32-byte token hash and the same financial
   snapshot and expiry as the payable resource.

Foreign keys and the financial-snapshot trigger reject account, product,
purpose, provider pin, amount, currency, expiry, or subject mismatches. Any
failure rolls back all three records.

## Rollback

The baseline down migration is destructive and is only for disposable empty
environments. Before production, rollback means restoring a database snapshot
and deploying the corresponding application build. After production launch,
checkout evidence must be retained and a corrected build rolled forward.

## Verification

Run the focused Go and PostgreSQL migration suites from the implementation
handoff. A deployment rehearsal must start from an empty database, apply the
baseline, verify migration version 1 and the hosted-only constraints, and
exercise both paid purposes before traffic is enabled.
