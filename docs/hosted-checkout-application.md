# Billmesh hosted checkout application

The `checkout` Nx application is deployed independently at
`https://checkout.billme.sh`. It does not import Console/Admin authentication,
create a cookie session, or read account/catalogue APIs. The opaque token from
`/session/<token>` is sent only as `Authorization: Checkout <token>` with
credentials omitted and cache disabled.

The backend contract is deliberately narrow:

| Method | Endpoint                             | Purpose                                                                          |
| ------ | ------------------------------------ | -------------------------------------------------------------------------------- |
| GET    | `/v1/hosted-checkout/session`        | Read the allowlisted display and authoritative state model                       |
| POST   | `/v1/hosted-checkout/session/launch` | Revalidate token/state/expiry/pin and idempotently create or recover launch data |
| POST   | `/v1/hosted-checkout/session/cancel` | Request cancellation; the returned state remains authoritative                   |
| GET    | `/v1/hosted-checkout/session/status` | Refresh authoritative state after callbacks and while processing                 |

The display response contains only snapshotted merchant branding, product,
plan/pack, integer minor units, currency, state, expiry, and registered return
URLs. Provider launch configuration is parsed on a separate hosted-only path;
secret-like keys and non-primitive values are rejected.

Provider success, dismissal, and failure callbacks all perform the same status
refresh. Only a Billmesh `completed` response redirects to success, and only a
Billmesh `cancelled` response redirects to cancellation. Processing remains on
the accessible processing page. Launch requests are deduplicated in a tab and
must be idempotently recovered by the server across refreshes or duplicate tabs.

Brand names and descriptions are rendered as Angular text. Names, descriptions,
logo URLs, and accent colors are bounded; remote logos require HTTPS and an
explicit runtime asset origin. Money formatting uses `BigInt` minor units and
never converts the amount through floating point.

The app uses native controls, visible focus, a polite atomic live region,
programmatic status focus, high-contrast support, 500% zoom-safe wrapping,
mobile layouts, and reduced-motion rules. It listens for `online` and
`pageshow` to recover from offline and back-navigation states.

Local development:

```bash
pnpm start:checkout
```

Verification:

```bash
pnpm test:checkout
pnpm exec nx build checkout --configuration production
pnpm run lint
pnpm run format:check
```

## Independent rollback

Production deployments include an immutable `releaseId` in
`/config/config.json`. The `development-checkout` environment has a dedicated
`rollback-checkout-development.yml` workflow that accepts only the UUID of a
previous successful production Pages deployment, calls the Cloudflare Pages
rollback API, and verifies the restored release ID, API origin, application
shell, and security headers. It shares a concurrency group with checkout
deployment but does not invoke the Billmesh API, worker, database, or consumer
deployment workflows.

Do not place an issued checkout token in a workflow input, log, deployment
summary, or health-check URL. Issued-session continuity is exercised locally
from the Billmesh repository by `make test-hosted-checkout-web-rollback`.
