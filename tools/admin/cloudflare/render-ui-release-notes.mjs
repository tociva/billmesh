#!/usr/bin/env node

import { readFile } from "node:fs/promises";

const [mode, existingPath] = process.argv.slice(2);
if (!["development", "production"].includes(mode) || !existingPath) {
  throw new Error(
    "usage: render-ui-release-notes.mjs development|production EXISTING_BODY",
  );
}
const required = (name) => {
  const value = process.env[name]?.trim();
  if (!value) throw new Error(`${name} is not configured`);
  return value;
};
const existingBody = await readFile(existingPath, "utf8");
const existing =
  mode === "production"
    ? existingBody.replace(
        "- Production state: `not deployed`",
        "- Production state: `deployed`",
      )
    : existingBody;
const marker =
  mode === "development"
    ? "billmesh-admin-staged"
    : "billmesh-admin-production";
const start = `<!-- ${marker}:start -->`;
const end = `<!-- ${marker}:end -->`;
const lines =
  mode === "development"
    ? [
        start,
        "## Cloudflare admin UI release",
        "",
        `- Revision: \`${required("RELEASE_REVISION")}\``,
        `- Reason: ${required("RELEASE_REASON")}`,
        `- Requested by: \`${required("RELEASE_ACTOR")}\``,
        `- Base artifact SHA-256: \`${required("BASE_ARTIFACT_SHA256")}\``,
        `- Development Worker: \`${required("DEV_WORKER_NAME")}\``,
        `- Development configured artifact SHA-256: \`${required("DEV_ARTIFACT_SHA256")}\``,
        `- Development Version ID: \`${required("DEV_VERSION_ID")}\``,
        `- Development deployment ID: \`${required("DEV_DEPLOYMENT_ID")}\``,
        `- Development URL: ${required("DEV_VERIFIED_URL")}`,
        "- Production state: `not deployed`",
        end,
      ]
    : [
        start,
        "## Production deployment",
        "",
        `- Base artifact SHA-256: \`${required("BASE_ARTIFACT_SHA256")}\``,
        `- Production configured artifact SHA-256: \`${required("PROD_ARTIFACT_SHA256")}\``,
        `- Worker: \`${required("PROD_WORKER_NAME")}\``,
        `- Version ID: \`${required("PROD_VERSION_ID")}\``,
        `- Deployment ID: \`${required("PROD_DEPLOYMENT_ID")}\``,
        `- URL: ${required("PROD_VERIFIED_URL")}`,
        `- Reason: ${required("RELEASE_REASON")}`,
        `- Promoted by: \`${required("RELEASE_ACTOR")}\``,
        `- Promoted at: ${new Date().toISOString()}`,
        end,
      ];
const block = lines.join("\n");
const escape = (value) => value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
const pattern = new RegExp(`${escape(start)}[\\s\\S]*?${escape(end)}`);
process.stdout.write(
  pattern.test(existing)
    ? existing.replace(pattern, block)
    : `${existing.trim()}\n\n${block}\n`,
);
