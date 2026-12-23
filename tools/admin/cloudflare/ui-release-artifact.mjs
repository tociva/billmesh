#!/usr/bin/env node

import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import { basename, relative, resolve } from "node:path";
import { readdir, readFile, writeFile } from "node:fs/promises";

const fail = (message) => {
  throw new Error(`Admin UI release artifact failed: ${message}`);
};
const sha256File = async (path) =>
  createHash("sha256")
    .update(await readFile(path))
    .digest("hex");
const hashDirectory = (directory) =>
  execFileSync(
    process.execPath,
    ["tools/admin/cloudflare/hash-ui-artifact.mjs", directory],
    { encoding: "utf8" },
  ).trim();
const packageVersion = async () =>
  JSON.parse(await readFile("web/apps/admin/package.json", "utf8")).version;
const validateIdentity = async (releaseTag, revision) => {
  if (!/^[a-f0-9]{40}$/.test(revision)) fail("revision must be a full Git SHA");
  const version = await packageVersion();
  if (releaseTag !== `web-admin-${version}`)
    fail(`release tag must be web-admin-${version}`);
  return version;
};
const forbidden = new Set([
  "_headers",
  "_redirects",
  "config/config.json",
  "config/config.tpl.json",
  "release.json",
]);
const verifyNeutral = async (directory) => {
  const root = resolve(directory);
  const files = [];
  const visit = async (current) => {
    for (const entry of await readdir(current, { withFileTypes: true })) {
      const path = resolve(current, entry.name);
      if (entry.isDirectory()) await visit(path);
      else if (entry.isFile())
        files.push(relative(root, path).split("\\").join("/"));
      else fail(`unsupported artifact entry: ${path}`);
    }
  };
  await visit(root);
  if (!files.includes("index.html")) fail("neutral artifact has no index.html");
  for (const path of files)
    if (forbidden.has(path)) fail(`neutral artifact contains ${path}`);
  return hashDirectory(root);
};
const parseManifest = async (path) => {
  try {
    return JSON.parse(await readFile(path, "utf8"));
  } catch {
    fail(`${path} is not a valid manifest`);
  }
};

const [command, ...args] = process.argv.slice(2);
if (command === "verify-neutral") {
  if (args.length !== 1)
    fail("usage: ui-release-artifact.mjs verify-neutral DIST");
  console.log(
    `Verified neutral admin artifact ${await verifyNeutral(args[0])}.`,
  );
} else if (command === "create") {
  if (args.length !== 6)
    fail(
      "usage: ui-release-artifact.mjs create TAG REVISION DIST ARCHIVE MANIFEST CHECKSUM",
    );
  const [releaseTag, revision, directory, archive, manifestPath, checksumPath] =
    args;
  const version = await validateIdentity(releaseTag, revision);
  const baseArtifactSha256 = await verifyNeutral(directory);
  const archiveSha256 = await sha256File(archive);
  const artifact = basename(archive);
  await writeFile(
    manifestPath,
    `${JSON.stringify({ schemaVersion: 1, application: "admin", version, releaseTag, revision, artifact, baseArtifactSha256, archiveSha256 }, null, 2)}\n`,
  );
  await writeFile(checksumPath, `${archiveSha256}  ${artifact}\n`);
} else if (command === "verify") {
  if (args.length !== 5)
    fail(
      "usage: ui-release-artifact.mjs verify TAG REVISION ARCHIVE MANIFEST CHECKSUM",
    );
  const [releaseTag, revision, archive, manifestPath, checksumPath] = args;
  const version = await validateIdentity(releaseTag, revision);
  const manifest = await parseManifest(manifestPath);
  const expectedKeys = [
    "application",
    "archiveSha256",
    "artifact",
    "baseArtifactSha256",
    "releaseTag",
    "revision",
    "schemaVersion",
    "version",
  ];
  if (
    JSON.stringify(Object.keys(manifest).sort()) !==
    JSON.stringify(expectedKeys.sort())
  )
    fail("manifest has an unexpected shape");
  const expected = {
    schemaVersion: 1,
    application: "admin",
    version,
    releaseTag,
    revision,
    artifact: basename(archive),
  };
  for (const [name, value] of Object.entries(expected))
    if (manifest[name] !== value) fail(`manifest ${name} is invalid`);
  for (const name of ["baseArtifactSha256", "archiveSha256"])
    if (!/^[a-f0-9]{64}$/.test(manifest[name] ?? ""))
      fail(`manifest ${name} is invalid`);
  const archiveSha256 = await sha256File(archive);
  if (archiveSha256 !== manifest.archiveSha256)
    fail("archive SHA-256 does not match manifest");
  if (
    (await readFile(checksumPath, "utf8")).trim() !==
    `${archiveSha256}  ${basename(archive)}`
  )
    fail("checksum file does not match archive");
  process.stdout.write(`${manifest.baseArtifactSha256}\n`);
} else if (command === "verify-extracted") {
  if (args.length !== 4)
    fail(
      "usage: ui-release-artifact.mjs verify-extracted TAG REVISION DIST MANIFEST",
    );
  const [releaseTag, revision, directory, manifestPath] = args;
  await validateIdentity(releaseTag, revision);
  const manifest = await parseManifest(manifestPath);
  if ((await verifyNeutral(directory)) !== manifest.baseArtifactSha256)
    fail("extracted artifact SHA-256 does not match manifest");
} else {
  fail(
    "usage: ui-release-artifact.mjs verify-neutral|create|verify|verify-extracted ...",
  );
}
