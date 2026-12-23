#!/usr/bin/env node

const environment = process.argv[2];
const expectedByEnvironment = {
  dev: {
    worker: "admin-billmesh-ui-dev",
    publicUrl: "https://admin-dev.billme.sh",
    apiBaseUrl: "https://api-dev.billme.sh/api/v1",
    authBffBaseUrl: "https://api-dev.billme.sh/api/v1/auth/admin",
  },
  prod: {
    worker: "admin-billmesh-ui-prod",
    publicUrl: "https://admin.billme.sh",
    apiBaseUrl: "https://api.billme.sh/api/v1",
    authBffBaseUrl: "https://api.billme.sh/api/v1/auth/admin",
  },
};
const expected = expectedByEnvironment[environment];
if (!expected)
  throw new Error("usage: validate-ui-worker-environment.mjs dev|prod");
const required = (name) => {
  const value = process.env[name]?.trim();
  if (!value) throw new Error(`${name} is not configured`);
  return value;
};
const actual = {
  worker: required("CF_WORKER_NAME"),
  publicUrl: required("ADMIN_PUBLIC_URL"),
  apiBaseUrl: required("API_BASE_URL"),
  authBffBaseUrl: required("AUTH_BFF_BASE_URL"),
};
for (const [name, expectedValue] of Object.entries(expected)) {
  if (actual[name] !== expectedValue)
    throw new Error(`admin/${environment} ${name} must be ${expectedValue}`);
}
if (!/^[a-f0-9]{32}$/i.test(required("CLOUDFLARE_ACCOUNT_ID"))) {
  throw new Error(
    "CLOUDFLARE_ACCOUNT_ID must contain 32 hexadecimal characters",
  );
}
required("CLOUDFLARE_API_TOKEN");
console.log(`Validated admin/${environment} Worker environment.`);
