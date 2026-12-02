# Hosted checkout data governance

This policy covers hosted sessions and their operational evidence regardless of
payment provider. Statutory, contractual, tax, dispute, and legal-hold rules may
require longer retention. Legal and Finance must approve the production schedule
for every operating country before deletion is enabled.

## Retention and deletion schedule

| Data | Default retention | Deletion or redaction control |
| --- | --- | --- |
| Raw checkout token | Never stored after issuance | Exists only in the short-lived hosted URL/browser context; prohibited from logs, traces, metrics, analytics, screenshots, and support exports |
| Checkout token hash and binding | Session lifetime plus 400 days after final state | Delete with the checkout session after legal-hold and evidence checks; never expose through an API |
| Checkout session state and provider pin | 400 days after final state | Delete only after payment, payable resource, webhook, reconciliation, refund, and audit references are durable and no dispute or legal hold is open |
| Success/cancel URLs and branding snapshot | 400 days after final state | Delete with the session; support exports must omit them and incident screenshots must not capture them |
| Exact raw provider webhook body | 30 days | Hourly worker removes raw content after the configured retention interval while preserving digest and normalized references |
| Normalized provider event and deduplication evidence | 400 days minimum | Delete only after replay/dispute windows close; evidence linked to a financial dispute follows the longer financial schedule |
| Payments, refunds, invoices, credit notes, and credit ledger | 7 years or longer statutory period | Finance-controlled deletion with Legal approval; immutable or append-only records are never edited to simulate deletion |
| Reconciliation attempts, issues, resolutions, and financial evidence | 7 years | Finance and Payments Engineering approval; legal hold overrides deletion |
| Admin support lookup and operator audit records | 7 years | Append-only audit controls; Security/Compliance approval required |
| Hosted checkout metrics | 90 days high resolution and 13 months recording rules | Bounded labels only; no Billmesh/provider references, account IDs, request IDs, tokens, URLs, or customer data |
| Correlation traces and application logs | 30 days searchable and 1 year restricted archive | Safe identifiers only; no token, payment instrument, raw body, signature, secret, URL, branding, amount, or currency |

The 400-day session and normalized-event period covers ordinary support,
chargeback, and replay investigation. A deletion job must first select only final
sessions older than the approved cutoff, exclude open reconciliation/refund/legal
hold cases, write aggregate deletion evidence without identifiers, and delete in
foreign-key-safe order. Until that job is reviewed and deployed, these records
are retained; manual bulk deletion is prohibited.

## Access policy

- Customer Support uses only the audited Admin lookup and is restricted to its
  authorized tenant unless operating under an approved global support role.
- Finance may access payments, refunds, invoices, credit notes, settlement, and
  reconciliation evidence, but not provider secrets, webhook signatures, raw
  checkout tokens, or payment instruments.
- Payments Engineering may access normalized provider and session evidence.
  Raw payload or production database access requires approved, time-bound,
  audited break-glass access.
- Incident Response may restrict access, preserve a legal/incident hold, and
  authorize emergency token or secret containment.
- Metrics and dashboards may contain only documented bounded labels. Traces,
  logs, exports, screenshots, and tickets follow the same redaction rules.

## Verification

Quarterly, Security and Finance jointly verify raw-payload purge age, session
retention eligibility, legal holds, audit immutability, support-access grants,
metric label cardinality, trace/log redaction, and a sample deletion dry run.
Any failed check creates an owned reconciliation or compliance action and pauses
automated deletion until resolved.

