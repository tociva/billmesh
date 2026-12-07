# Catalogue import and export

Billmesh catalogue transfers are portable administrative documents. They contain
product policy, entitlement schemas, plans, credit packs, delegated-access
client mappings, and hosted-checkout origins and return URLs, but never contain database
IDs, row versions, audit timestamps, OAuth client secrets, payment-provider
credentials, or other secrets.

## Versioning

The current export format is schema version 4. The importer also accepts
versions 1, 2, and 3 and treats missing newer collections as empty. Version 4
requires `plans`, `credit_packs`, `delegated_access`, and
`checkout_configurations` arrays on every product. Exports always use version 4.

## Administrative operations

- `GET /v1/admin/catalogue/export` reads the complete catalogue in a repeatable
  read transaction and returns a lossless version 4 document.
- `POST /v1/admin/catalogue/import/validate` validates a document and reports
  issues using JSON Pointer paths. It makes no changes.
- `POST /v1/admin/catalogue/import` performs the same validation and then creates
  every product, delegated-access mapping, checkout configuration, plan, and
  credit pack in one database transaction.

Import is intentionally create-only. If any product slug already exists, active
or archived, the entire import is rejected. Billmesh never silently overwrites
catalogue history. Any validation error or database failure rolls back the whole
operation.

Schema-version 3 products include `delegated_access`. Each entry
contains one environment, one IdNest grant-authorizer client ID, and the actor
bindings required by that product implementation. Each actor selects a
Billmesh-controlled profile (`catalogue`, `billing`, or `runtime`) and an
allowed actor type; Billmesh derives the scope and atomically materializes the
runtime profiles. Import configuration is create-only and therefore does not
contain `operation` or `expected_version` fields. Products already in Billmesh
must be changed through the normal product edit API.

Schema-version 4 products also include `checkout_configurations`. Each entry
contains an environment, the HTTPS base URL that serves checkout for that
product, and the exact HTTPS return URLs accepted for that product. These
records are application data and move with the catalogue; they are not
deployment environment variables.

For example, a product that needs only catalogue reads and runtime reporting
can use this fragment; it does not need billing actors:

```json
{
  "delegated_access": [
    {
      "environment": "development",
      "enabled": true,
      "authorizer_client_id": "example-billmesh-authorizer-dev",
      "actors": [
        {
          "client_id": "example-billmesh-catalogue-dev",
          "profile": "catalogue",
          "actor_type": "service",
          "enabled": true
        },
        {
          "client_id": "example-billmesh-runtime-dev",
          "profile": "runtime",
          "actor_type": "service",
          "enabled": true
        }
      ]
    }
  ]
}
```

## Environment-specific policy

`billing_policy.checkout.allowed_redirect_origins` is configuration, not a
secret, and is preserved by export. Use a separate reviewed catalogue document
per environment when development, staging, and production origins differ.
Origins must use HTTPS, except for `http://localhost` and
`http://127.0.0.1` during local development.

An empty origin list is valid. It requires consumers to omit `success_url` and
`cancel_url`, which is suitable for modal checkout flows that confirm payment by
polling and provider webhooks.

## Safe workflow

1. Validate the transfer.
2. Review every returned issue and the product, plan, credit-pack,
   delegated-access, and checkout-configuration counts.
3. Import only after validation succeeds.
4. Fetch the customer catalogue and run the consuming application's staging
   acceptance journey.
5. Export the resulting catalogue and retain the reviewed document as the
   portable configuration record.

Legacy schema-version 3 catalogue documents remain importable. Export a product
after configuring its checkout origin and return URLs to obtain the canonical
schema-version 4 document.
