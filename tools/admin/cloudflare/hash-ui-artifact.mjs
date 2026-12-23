#!/usr/bin/env node

import { createHash } from "node:crypto";
import { readdir, readFile } from "node:fs/promises";
import { relative, resolve } from "node:path";

const input = process.argv[2];
if (!input) throw new Error("usage: hash-ui-artifact.mjs DIST");
const directory = resolve(input);
const files = [];
const visit = async (current) => {
  for (const entry of await readdir(current, { withFileTypes: true })) {
    const path = resolve(current, entry.name);
    if (entry.isDirectory()) await visit(path);
    else if (entry.isFile()) files.push(path);
    else throw new Error(`Unsupported artifact entry: ${path}`);
  }
};
await visit(directory);
files.sort((left, right) => left.localeCompare(right));
const hash = createHash("sha256");
for (const file of files) {
  hash.update(`${relative(directory, file).split("\\").join("/")}\0`);
  hash.update(await readFile(file));
  hash.update("\0");
}
process.stdout.write(`${hash.digest("hex")}\n`);
