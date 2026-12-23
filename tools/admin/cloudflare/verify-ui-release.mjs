#!/usr/bin/env node

import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { resolve } from "node:path";

const fail = (message) => {
  throw new Error(`Admin UI Worker verification failed: ${message}`);
};
const required = (name) => {
  const value = process.env[name]?.trim();
  if (!value) fail(`${name} is not configured`);
  return value;
};
const [mode, environment, target, releaseTag, revision] = process.argv.slice(2);
if (
  !["local", "live"].includes(mode) ||
  !["dev", "prod"].includes(environment) ||
  !target ||
  !releaseTag ||
  !revision
) {
  fail(
    "usage: verify-ui-release.mjs local|live dev|prod DIST|URL TAG REVISION",
  );
}
const version = JSON.parse(
  await readFile("web/apps/admin/package.json", "utf8"),
).version;
const expectedConfig = {
  auth: { bffBaseUrl: required("AUTH_BFF_BASE_URL") },
  apiBaseUrl: required("API_BASE_URL"),
};
const expectedRelease = {
  schemaVersion: 1,
  application: "admin",
  environment: environment === "dev" ? "development" : "production",
  version,
  releaseTag,
  revision,
  cloudflareVersionTag: `${releaseTag}-${revision.slice(0, 7)}`,
  worker:
    environment === "dev" ? "admin-billmesh-ui-dev" : "admin-billmesh-ui-prod",
};
const parseJson = (contents, source) => {
  try {
    return JSON.parse(contents);
  } catch {
    fail(`${source} is not valid JSON`);
  }
};
const verifyContents = (index, config, release, source) => {
  if (!index.toLowerCase().includes("<!doctype html"))
    fail(`${source}/index.html is not the application shell`);
  assert.deepEqual(
    parseJson(config, `${source}/config/config.json`),
    expectedConfig,
  );
  assert.deepEqual(
    parseJson(release, `${source}/release.json`),
    expectedRelease,
  );
};
if (mode === "local") {
  const directory = resolve(target);
  verifyContents(
    await readFile(resolve(directory, "index.html"), "utf8"),
    await readFile(resolve(directory, "config/config.json"), "utf8"),
    await readFile(resolve(directory, "release.json"), "utf8"),
    directory,
  );
  const headers = await readFile(resolve(directory, "_headers"), "utf8");
  if (!headers.includes(new URL(expectedConfig.apiBaseUrl).origin))
    fail("_headers does not allow the configured API origin");
  console.log(`Verified exact admin Worker artifact ${directory}.`);
  process.exit(0);
}
const baseUrl = new URL(target);
const fetchResponse = (path) =>
  fetch(new URL(path, baseUrl), {
    cache: "no-store",
    headers: { "cache-control": "no-cache" },
    redirect: "follow",
    signal: AbortSignal.timeout(10_000),
  });
let lastError;
for (let attempt = 1; attempt <= 12; attempt += 1) {
  try {
    const [indexResponse, configResponse, releaseResponse, deepResponse] =
      await Promise.all([
        fetchResponse("/"),
        fetchResponse("/config/config.json"),
        fetchResponse("/release.json"),
        fetchResponse("/__release-verification/deep-route"),
      ]);
    for (const [path, response] of [
      ["/", indexResponse],
      ["/config/config.json", configResponse],
      ["/release.json", releaseResponse],
      ["/__release-verification/deep-route", deepResponse],
    ]) {
      if (!response.ok) fail(`${path} returned HTTP ${response.status}`);
    }
    const index = await indexResponse.text();
    verifyContents(
      index,
      await configResponse.text(),
      await releaseResponse.text(),
      baseUrl.origin,
    );
    if (!(await deepResponse.text()).toLowerCase().includes("<!doctype html"))
      fail("deep navigation did not return the SPA shell");
    const csp = indexResponse.headers.get("content-security-policy") ?? "";
    if (!csp.includes(new URL(expectedConfig.apiBaseUrl).origin))
      fail("live CSP does not allow the configured API origin");
    if (indexResponse.headers.get("x-content-type-options") !== "nosniff")
      fail("live response is missing X-Content-Type-Options");
    console.log(`Verified live admin Worker release at ${baseUrl.origin}.`);
    process.exit(0);
  } catch (error) {
    lastError = error;
    if (attempt < 12) await new Promise((done) => setTimeout(done, 5_000));
  }
}
throw lastError;
