# Hosted checkout final acceptance audit

This audit is the provider-neutral final gate for hosted checkout. It validates
retained evidence references, zero unresolved blocker counts, and independent
owner approvals. It does not deploy software, run browser automation, contact a
payment provider, approve its own evidence, or turn a deferred rollout into a
completed rollout.

## Required evidence

Create a secured copy of
`docs/hosted-checkout-final-acceptance-evidence.example.env`. Populate it only
with references to retained records and the immutable release commit. Never put
API or webhook secrets, signatures, raw provider payloads, checkout tokens,
payment-instrument data, passwords, or credentials in this file.

The referenced records must cover:

- the complete automated backend, web, integration, E2E, performance, contract,
  and build gates;
- consumer and OpenAPI provider-neutrality plus adapter-switching evidence;
- security review and vulnerability/secret scan results;
- payment, subscription, invoice, ledger, refund, and reconciliation integrity;
- outage, retry, replay, delayed-event, reconciliation, and SLO evidence; and
- the accessibility evidence applicable to the approved release scope.

Every unresolved count must be exactly zero. Risk acceptance cannot turn a
known critical, high, financial-integrity, reliability, accessibility, or
provider-neutrality blocker into a passing result.

## Independent approvals

Retain separate engineering, security, finance/reconciliation, product,
operations, and support approval references. A placeholder, missing reference,
or self-generated marker fails the audit. Browser automation and real rollout
remain separately tracked and cannot be inferred from this audit.

The evidence keys are `ENGINEERING_SIGNOFF_REFERENCE`,
`SECURITY_SIGNOFF_REFERENCE`, `FINANCE_SIGNOFF_REFERENCE`,
`PRODUCT_SIGNOFF_REFERENCE`, `OPERATIONS_SIGNOFF_REFERENCE`, and
`SUPPORT_SIGNOFF_REFERENCE`.

## Run the audit

Run the mocked contract suite first:

```sh
make hosted-checkout-final-acceptance-contracts
```

After reviewers populate the restricted evidence file, run:

```sh
tools/api/ci/verify-hosted-checkout-final-acceptance.sh \
  tmp/hosted-checkout-final-acceptance.env
```

Share only the final pass/fail line. A pass allows reviewers to mark the two
remaining final-acceptance checklist items; it does not complete any staged
deployment or browser-automation item.
