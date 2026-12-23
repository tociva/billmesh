#!/usr/bin/env node

import { mkdir, readFile, writeFile } from "node:fs/promises";
import { resolve } from "node:path";

const fail = (message) => {
  throw new Error(`Admin UI build preparation failed: ${message}`);
};
const required = (name) => {
  const value = process.env[name]?.trim();
  if (!value) fail(`${name} is not configured`);
  return value;
};
const [environment, target, releaseTag, revision] = process.argv.slice(2);
if (
  !["dev", "prod"].includes(environment) ||
  !target ||
  !releaseTag ||
  !revision
) {
  fail("usage: prepare-ui-build.mjs dev|prod DIST TAG REVISION");
}
if (!/^[a-f0-9]{40}$/.test(revision)) fail("revision must be a full Git SHA");
const version = JSON.parse(
  await readFile("web/apps/admin/package.json", "utf8"),
).version;
if (releaseTag !== `web-admin-${version}`)
  fail(`release tag must be web-admin-${version}`);
const authBffBaseUrl = required("AUTH_BFF_BASE_URL");
const apiBaseUrl = required("API_BASE_URL");
for (const [name, value] of Object.entries({
  AUTH_BFF_BASE_URL: authBffBaseUrl,
  API_BASE_URL: apiBaseUrl,
})) {
  const url = new URL(value);
  if (url.protocol !== "https:" && url.hostname !== "localhost")
    fail(`${name} must use HTTPS outside localhost`);
}
const directory = resolve(target);
for (const relativePath of ["config/config.json", "release.json", "_headers"]) {
  try {
    await readFile(resolve(directory, relativePath));
    fail(`refusing to overwrite finalized file: ${relativePath}`);
  } catch (error) {
    if (error?.code !== "ENOENT") throw error;
  }
}
await mkdir(resolve(directory, "config"), { recursive: true });
await writeFile(
  resolve(directory, "config/config.json"),
  `${JSON.stringify({ auth: { bffBaseUrl: authBffBaseUrl }, apiBaseUrl }, null, 2)}\n`,
);
const worker =
  environment === "dev" ? "admin-billmesh-ui-dev" : "admin-billmesh-ui-prod";
await writeFile(
  resolve(directory, "release.json"),
  `${JSON.stringify(
    {
      schemaVersion: 1,
      application: "admin",
      environment: environment === "dev" ? "development" : "production",
      version,
      releaseTag,
      revision,
      cloudflareVersionTag: `${releaseTag}-${revision.slice(0, 7)}`,
      worker,
    },
    null,
    2,
  )}\n`,
);
const apiOrigin = new URL(apiBaseUrl).origin;
const headers = [
  "/*",
  `  Content-Security-Policy: default-src 'self'; base-uri 'self'; object-src 'none'; frame-ancestors 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; font-src 'self' data:; connect-src 'self' ${apiOrigin}; form-action 'self'; trusted-types angular angular#bundler angular#unsafe-bypass; require-trusted-types-for 'script'; upgrade-insecure-requests`,
  "  Strict-Transport-Security: max-age=31536000; includeSubDomains",
  "  X-Content-Type-Options: nosniff",
  "  X-Frame-Options: DENY",
  "  Referrer-Policy: strict-origin-when-cross-origin",
  "  Permissions-Policy: camera=(), geolocation=(), microphone=(), payment=(), usb=()",
  "",
  "/release.json",
  "  Cache-Control: no-store",
  "",
  "/config/config.json",
  "  Cache-Control: no-store",
];
await writeFile(resolve(directory, "_headers"), `${headers.join("\n")}\n`);
console.log(`Finalized admin/${environment} Worker static assets.`);
