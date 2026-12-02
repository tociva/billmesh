# Hosted checkout service-level objectives

These provider-neutral objectives apply to every paid purpose and provider.
They are measured over a rolling 30-day window in production and verified in
development before rollout. Planned maintenance is not excluded unless the
customer-facing checkout capability is explicitly disabled before session
creation.

| Service indicator | Objective | Measurement and verification |
|---|---:|---|
| Hosted-page availability | 99.95% | Successful HTTPS probes of the checkout application divided by all probes. Verify the token-free health endpoint and a synthetic token-bearing session path from at least two regions. |
| Checkout-session creation availability | 99.9% | Successful idempotent subscription-transition and credit-pack session creations divided by all valid attempts. Provider-neutral `checkout_unavailable` responses count against the objective. |
| Checkout-session creation latency | p95 <= 1 second, p99 <= 2.5 seconds | Measure end-to-end API latency for both paid purposes at the approved peak rate; separate provider-object launch latency because provider mutation is lazy. |
| Webhook acknowledgement | 99.9% within 2 seconds, p99 <= 5 seconds | Use `billmesh_razorpay_webhook_acknowledgement_duration_seconds` while Razorpay is active and the equivalent adapter-neutral receiver measurement for every later provider. Invalid signatures are excluded from latency success but tracked separately. |
| Payment convergence | 99% within 10 minutes of verified provider evidence | Compare provider event time with terminal payable-resource time. Monitor `billmesh_payment_webhook_delay_seconds`, `billmesh_checkout_processing_age_seconds`, and captured-but-unfulfilled gauges. |
| Reconciliation recovery | 99% within 15 minutes after its scheduled reconciliation time | Measure from `reconciliation_next_attempt_at` to a recovered or attention-required durable result. Monitor `billmesh_payment_reconciliation_total`, backlog, and open issue gauges. |

## Error budgets and alerts

- Hosted-page availability has a monthly error budget of 21 minutes 54 seconds.
- Session creation has a monthly error budget of 43 minutes 49 seconds.
- Page immediately when a 1-hour fast-burn consumes at least 2% of a monthly
  budget, or a 6-hour slow-burn consumes at least 5%.
- Page when provider failures exceed 10% for 10 minutes, processing age exceeds
  15 minutes for 5 minutes, or captured-but-unfulfilled is non-zero for 5
  minutes. The provider-neutral alert rules own these signals.
- Provider outage time is not removed from customer-facing availability. It may
  be annotated separately when evaluating provider performance.

## Release verification

Before rollout, retain:

1. A load report covering both paid purposes at the approved peak and showing
   session-creation latency percentiles and error ratios.
2. Synthetic hosted-page availability results from the target environment.
3. A signed-webhook burst report showing acknowledgement percentiles, durable
   deduplication, and no backlog growth after the burst.
4. A lost-webhook reconciliation exercise showing convergence within 15
   minutes of the scheduled attempt.
5. Dashboard and alert screenshots or exported query results for every SLI.

An SLO is not considered verified when its metric is absent, the query has no
traffic, or the retained evidence does not name the environment and test window.
