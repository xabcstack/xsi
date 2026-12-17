// Gives every js/css reference in the console pages a ?v= made from the content
// of the file it points to: a changed file gets a new URL, an unchanged one
// keeps the copy browsers already have.
//
// Deployments serve these files as immutable for a year (pages/nginx.conf and
// each console's _headers), which is safe only while the version follows the
// content. render-config.mjs therefore stamps the pages on every Cloudflare
// Pages build, and scripts/bump-assets.sh stamps the committed ones.
//
// Usage: node scripts/stamp-assets.mjs [--check] <consoleDir> [moreDirs...]
//   --check  change nothing; exit 1 if a page references a stale version

import { createHash } from "node:crypto";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const PAGES = ["index.html", "en/index.html"];

// A site-absolute .js/.css URL in href, src or data-src, with or without a
// version. config.js is rendered per deployment and is never cached.
const REFERENCE = /((?:href|src|data-src)=")(\/(?!\/)[^"?#]+\.(?:css|js))(\?v=[^"]*)?(")/g;
const UNVERSIONED = new Set(["/config.js", "/en/config.js"]);

function contentVersion(file) {
  return createHash("sha256").update(readFileSync(file)).digest("hex").slice(0, 10);
}

// Stamps the pages of one console directory. Returns the references whose
// version did not match the file, as "page: url".
export function stampAssets(consoleDir, { check = false } = {}) {
  const versions = new Map();
  const stale = [];

  for (const page of PAGES) {
    const pagePath = join(consoleDir, page);
    if (!existsSync(pagePath)) continue;

    const html = readFileSync(pagePath, "utf8");
    const stamped = html.replace(REFERENCE, (reference, open, url, version, close) => {
      if (UNVERSIONED.has(url)) return reference;

      if (!versions.has(url)) {
        const file = join(consoleDir, url);
        if (!existsSync(file)) {
          throw new Error(`${pagePath} references ${url}, which does not exist`);
        }
        versions.set(url, contentVersion(file));
      }
      const current = `?v=${versions.get(url)}`;
      if (version !== current) stale.push(`${pagePath}: ${url}`);
      return `${open}${url}${current}${close}`;
    });

    if (!check && stamped !== html) writeFileSync(pagePath, stamped, "utf8");
  }
  return stale;
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const args = process.argv.slice(2);
  const check = args.includes("--check");
  const consoleDirs = args.filter((arg) => arg !== "--check");
  if (consoleDirs.length === 0) {
    console.error("Usage: node scripts/stamp-assets.mjs [--check] <consoleDir> [moreDirs...]");
    process.exit(1);
  }

  const stale = consoleDirs.flatMap((dir) => stampAssets(resolve(dir), { check }));
  for (const reference of stale) {
    console.log(`${check ? "stale" : "stamped"}  ${reference}`);
  }
  if (stale.length === 0) console.log("Every js/css reference already carries its content version.");
  if (check && stale.length > 0) {
    console.error("Run scripts/bump-assets.sh in pages/ and commit the result.");
    process.exit(1);
  }
}
