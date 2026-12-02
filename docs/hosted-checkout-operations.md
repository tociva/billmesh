# Hosted checkout operations and ownership

Provider-neutral hosted checkout is jointly operated by engineering, finance,
incident response, and customer support. A production environment must bind each
role below to a monitored rotation or team in its restricted operational
inventory. A blank, personal, or unmonitored owner blocks checkout activation.

## Ownership matrix

| Capability | Accountable owner | Responsibilities |
| --- | --- | --- |
| Checkout API, adapter orchestration, webhook processing, reconciliation, dashboards, and code rollback | Payments Engineering on-call | Service health, provider integration, safe replay, exactly-once fulfilment, deployment and configuration repair |
| Captures, refunds, invoices, credit notes, ledger discrepancies, settlement, and monetary approval | Finance Operations on-call | Monetary decisions, refund authorization, financial evidence, reconciliation sign-off, legal-hold coordination |
| Incident command, token exposure, secret rotation, break-glass database access, and evidence handling | Security/Incident Response on-call | Severity, containment, access approval, communications coordination, secret/token response, post-incident review |
| Customer impact, case correlation, approved messaging, and closure confirmation | Customer Support escalation owner | Audited lookup, case tracking, customer communication, escalation, and confirmation after engineering/finance approval |
| Provider account configuration and commercial escalation | Payments Operations owner | Merchant environment inventory, provider dashboard access, webhook registration, provider case escalation |
| Release cohort, acceptance criteria, and rollback decision | Hosted Checkout release owner | Go/no-go, cohort policy, dependency confirmation, rollback coordination, retained exercise evidence |

Finance is the final authority for refunds and financial corrections. Payments
Engineering is the final authority for technical replay and fulfilment safety.
Incident Response may contain or disable traffic during a security or severity-1
incident. Customer Support never changes payment state or promises a refund
before finance approval.

## Operational objectives

- A hosted session is created idempotently and reaches provider launch without
  exposing provider configuration to the application.
- Verified webhook evidence is normally applied within five minutes; processing
  age above fifteen minutes pages the on-call owner.
- Reconciliation restores missing webhook outcomes without double fulfilment and
  pages after the bounded retry policy or on permanent mismatch.
- Any late capture, captured-but-unfulfilled payment, or refund mismatch is an
  immediate finance and engineering escalation.
- Every production alert has a monitored destination, primary owner, secondary
  owner, and tested runbook before a provider cohort is enabled.

The provider-neutral dashboard and alerts live in
`deploy/observability/hosted-checkout-dashboard.json` and
`deploy/observability/hosted-checkout-alerts.yaml`. Incident procedures are in
`docs/runbooks/hosted-checkout-operations.md`, and retention/access controls are
in `docs/hosted-checkout-data-governance.md`.

