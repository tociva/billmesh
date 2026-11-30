# Hosted checkout token, redirect, and browser security

Status: security design implemented; release review evidence is retained by the
Phase 5 test suite. No unresolved high-severity finding was identified in this
review.

## Token design

Every hosted checkout URL carries a bearer token with this wire shape:

```text
v1.<256-bit random handle>.<HMAC-SHA-256 authenticator>
```

The token contains no customer, account, session, product, purpose, amount,
currency, provider, or merchant data. The HMAC key is server-only and contains
at least 256 bits. PostgreSQL stores only `SHA-256(token)` plus the trusted
application, environment, account, session, expiry, and token version binding.
Presented and stored hashes are compared in constant time after authentication.

An active URL may be reopened until checkout expiry because page refresh is an
approved checkout behavior. Explicit replacement issues a new independent
handle and permanently rejects the previous handle as a replay. Revocation
rejects the handle without replacement. Expiry is exact at `expires_at`.

Raw tokens are prohibited from application return URLs, provider metadata,
logs, metrics, traces, analytics, support exports, and error-monitoring payloads.
Telemetry must pass through `RedactCheckoutTelemetry`; correlation uses
Billmesh session and payment IDs instead.

## Registered return URLs

Hosted checkout uses an application-and-environment-scoped return URL registry,
not an origin allowlist. Registrations are either exact URLs or exact paths with
whole-value query placeholders such as:

```text
https://app.example/checkout/complete?resource_id={resource_id}
```

The candidate must have the same normalized HTTPS scheme, host, path, query
keys, and static query values. Placeholder values use a small unreserved
character set and have a length limit. Extra, duplicate, or missing query keys
are rejected. Plain HTTP is permitted only for loopback development hosts.

Credentials, fragments, protocol-relative URLs, Unicode or punycode hosts,
uppercase/ambiguous hosts, path traversal, encoded path/query ambiguity,
backslashes, unsupported schemes, and redirect-like query keys or values are
rejected. Success and cancellation URLs are checked when the payable resource
is created and checked again immediately before redirect. If a registration was
removed while checkout was in flight, the customer is sent to the Billmesh
`/return-unavailable` page rather than to the stale destination.

## Browser controls

Every hosted checkout HTML, JSON, redirect, and error response uses:

- `Cache-Control: no-store` and `Pragma: no-cache`;
- `Referrer-Policy: no-referrer`;
- `Content-Security-Policy` with `default-src 'none'`, no base/object/form,
  `frame-ancestors 'none'`, and only the active adapter's reviewed origins;
- `X-Frame-Options: DENY` and `X-Content-Type-Options: nosniff`;
- restrictive Permissions, Opener, and Resource policies; and
- `Clear-Site-Data` on terminal pages.

Checkout browser code must keep transient state in memory. It must not use
cookies, local storage, session storage, IndexedDB, service workers, or cached
responses for tokens, provider results, or payment data. A future framed mode
requires a new security decision and cannot weaken the default headers.

## Threat model

| Threat | Control | Residual risk |
|---|---|---|
| Token theft through entropy failure | OS cryptographic randomness; 256-bit handle; issuance fails closed | Low |
| Token tampering or enumeration | Versioned HMAC, fixed parser, hash lookup, generic invalid response | Low |
| Token replay | Exact binding, expiry, revocation, replacement generation, no persistent storage | Low; active URLs intentionally reopen until expiry |
| Cross-account or cross-environment use | Exact application/environment/account/session/version/expiry binding | Low |
| Token leakage in navigation or telemetry | No-referrer, return-URL check, metadata allowlist, telemetry redaction scans | Low |
| Open redirect | Exact registered URL templates, strict normalization, redirect-key rejection, pre-redirect revalidation | Low |
| XSS or malicious branding | Default-deny CSP; no inline/eval; branding sanitization remains a Phase 6 gate | Medium until Phase 6 review; no high-severity release blocker in this phase |
| Clickjacking | `frame-ancestors 'none'` and `X-Frame-Options: DENY` | Low |
| CSRF | Opaque bearer authorization, no cookie authority, state-changing endpoints require the bound session and server checks | Low |
| Provider-origin compromise | Per-adapter minimal CSP, no Billmesh Referer, provider cannot authoritatively mutate Billmesh without verified evidence | Medium, contained by webhook/fetch verification |

## Verification

The Phase 5 suite covers tampered, expired, revoked, replaced/replayed, unknown,
and cross-tenant tokens; redirect normalization and registration edges; all
hosted response headers and per-adapter CSPs; leakage scans for log, metric,
trace, support, analytics, return URL, and provider metadata surfaces; and the
absence of a Billmesh checkout Referer on provider launch requests.

Run:

```bash
go test ./internal/checkout/...
```
