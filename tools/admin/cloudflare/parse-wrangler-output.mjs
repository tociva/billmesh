#!/usr/bin/env node

import { readFile } from "node:fs/promises";

const [mode, file, expectedWorker, expectedTag, expectedRevision] =
  process.argv.slice(2);
if (!["list", "upload", "deploy"].includes(mode) || !file || !expectedWorker) {
  throw new Error(
    "usage: parse-wrangler-output.mjs list|upload|deploy FILE WORKER [TAG] [REVISION]",
  );
}
const text = await readFile(file, "utf8");
let value;
try {
  value = JSON.parse(text);
} catch {
  value = text
    .split("\n")
    .filter(Boolean)
    .map((line) => JSON.parse(line));
}
const objects = [];
const collect = (item) => {
  if (!item || typeof item !== "object") return;
  objects.push(item);
  for (const child of Array.isArray(item) ? item : Object.values(item))
    collect(child);
};
collect(value);
const versionOf = (item) => item.version_id ?? item.versionId ?? item.id;
const tagOf = (item) =>
  item.tag ?? item.version_tag ?? item.annotations?.["workers/tag"];
const messageOf = (item) =>
  item.message ?? item.annotations?.["workers/message"] ?? "";
let record;
if (mode === "list") {
  record = objects.find((item) => tagOf(item) === expectedTag);
  if (!record) process.exit(3);
  if (expectedRevision && !String(messageOf(record)).includes(expectedRevision))
    throw new Error(
      `Cloudflare tag ${expectedTag} belongs to a different revision`,
    );
} else if (mode === "upload") {
  record =
    objects.find((item) => item.type === "version-upload") ??
    objects.find((item) => versionOf(item));
} else {
  record =
    objects.find((item) => item.type === "deployment") ??
    objects.find((item) => item.deployment_id ?? item.deploymentId);
}
if (!record)
  throw new Error(
    `Wrangler ${mode} output does not contain the expected record`,
  );
if (mode === "deploy") {
  process.stdout.write(
    `${record.deployment_id ?? record.deploymentId ?? record.id ?? ""}\n`,
  );
} else {
  const version = versionOf(record);
  if (!/^[0-9a-f-]{16,}$/i.test(String(version)))
    throw new Error("Wrangler returned an invalid Version ID");
  process.stdout.write(`${version}\n`);
}
