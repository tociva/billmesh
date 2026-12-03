# Hosted checkout database migration

Billmesh is a pre-launch project. The database is rebuilt from migrations and
hosted checkout is the only supported checkout contract; there is no legacy
browser checkout or compatibility window.

Migration `00027_hosted_checkout_sessions.sql` introduces the provider-neutral
checkout persistence boundary. Migration `00030_remove_legacy_checkout.sql`
then removes the temporary Razorpay-shaped schema used while hosted checkout
was being developed.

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

Migration 30 refuses to run if any payment still has a non-hosted checkout
contract. For local development, recreate the database instead of converting
those temporary rows.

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

Migration 30 is intentionally irreversible. Reintroducing the deleted columns
would also reintroduce an unsupported checkout contract. Before production,
rollback means restoring a database snapshot and deploying the corresponding
application build. After production launch, checkout evidence must be retained
and a corrected build rolled forward.

## Verification

Run the focused Go and PostgreSQL migration suites from the implementation
handoff. A deployment rehearsal must start from an empty database, apply every
migration, verify the hosted-only constraints, and exercise both paid purposes
before traffic is enabled.
