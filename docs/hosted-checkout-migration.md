# Hosted checkout database migration and rollback

Migration `00027_hosted_checkout_sessions.sql` introduces the provider-neutral
checkout persistence boundary. It is additive for existing financial records
and explicitly classifies all pre-migration payments as
`checkout_contract = 'legacy_provider'`.

## Upgrade behavior

- Existing `credit_pack` payment purposes become `credit_pack_purchase`.
- Existing `subscription` payment purposes become `subscription_transition`.
- Existing provider order IDs are copied to the generic `provider_object_id`.
- Existing payments retain every provider order, payment, receipt, event,
  reconciliation, invoice, refund, grant, and ledger reference.
- Existing payments use the merchant marker `legacy-unscoped`; they are not
  eligible to be attached to a new hosted checkout session.
- New hosted payments must use `checkout_contract = 'hosted_v1'` and supply an
  explicit provider environment and merchant account.
- Provider environment is no longer coupled to Razorpay's optional receipt;
  hosted adapters may pin an environment before creating their provider object.
- Legacy Razorpay checkout continues through its compatibility path while new
  hosted sessions are enabled by a later feature gate.

## Transaction boundary

A hosted checkout creation transaction writes, in order:

1. The payable resource, when it does not already exist.
2. The Billmesh payment with its provider pin and `hosted_v1` contract marker.
3. The checkout session with a 32-byte token hash and the same financial
   snapshot and expiry as the payable resource.

Foreign keys and the financial-snapshot trigger reject account, product,
purpose, provider pin, amount, currency, expiry, or subject mismatches. Any
failure rolls back all three records.

## Application rollback

Application rollback is the normal production response:

1. Pause creation of new hosted sessions.
2. Keep webhook, reconciliation, refund, polling, and support processing active.
3. Route only new eligible traffic back to the legacy compatibility path when
   that path is still inside its approved window.
4. Leave migration 27 applied so issued tokens, provider references, and
   financial evidence remain queryable.
5. Roll forward with a corrected application build.

Do not run `migrate down` as an application rollback.

## Schema rollback

The down migration refuses to run while either `checkout_sessions` or
`credit_pack_purchases` contains rows. This guard prevents a routine rollback
from deleting checkout security evidence or payable-resource history.

A schema rollback is allowed only before hosted traffic is enabled, or after an
approved archival procedure has:

- paused all creation and workers that can write hosted checkout data;
- verified that no payment is open, processing, captured without fulfilment, or
  awaiting refund/reconciliation;
- exported session and purchase rows to the controlled financial evidence
  archive with row counts and digests;
- retained all `payments`, `provider_events`, invoices, refunds, credit notes,
  grants, ledger entries, reconciliation records, and audit records; and
- removed checkout-session and credit-purchase rows through a separately
  reviewed, audited procedure.

The operator records the migration version, export location and digest, row
counts, approvers, start/end timestamps, and the result of the post-rollback
financial reconciliation.

## Verification commands

The focused unit and PostgreSQL integration commands are recorded in the
implementation handoff. A production migration additionally requires a copy of
the database, an upgrade rehearsal, an application rollback rehearsal, and a
fresh reconciliation report before traffic is enabled.

## Automated migration evidence

The integration suite rehearses the schema lifecycle rather than checking only
the final table shape:

- `TestHostedCheckoutMigrationFromFreshDatabase` creates an isolated empty
  PostgreSQL database, applies every migration through version 27, and verifies
  the hosted-checkout tables and migration version.
- `TestHostedCheckoutMigrationUpgradeAndRollback` starts at version 27, proves
  that hosted payment evidence blocks a destructive rollback, rolls back to the
  version 26 Razorpay schema, inserts a legacy payment, upgrades it to version
  27, verifies its classification and provider references, rolls back without
  losing those references, and reapplies version 27 for the remaining suite.
- `TestConcurrentHostedCheckoutCreationProducesOneUsableSession` retains the
  concurrent-creation evidence for the milestone gate.

Run the complete database evidence with `make test-integration`. The migration
tests restore the shared integration database to version 27 before returning,
including through test cleanup after an assertion failure.

