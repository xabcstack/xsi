// Offline checks for repository guides and the two Zola documentation trees.
import { existsSync, readFileSync, readdirSync } from "node:fs";
import { dirname, join, normalize } from "node:path";
import { fileURLToPath } from "node:url";

process.chdir(fileURLToPath(new URL("../", import.meta.url)));
const read = file => readFileSync(file, "utf8");
const errors = [];
const guides = [".", "docs"].flatMap(dir =>
  readdirSync(dir).filter(name => name.endsWith(".md")).map(name => join(dir, name))
);

function checkAnchor(file, id) {
  const body = read(file);
  if (body.includes('id="' + id + '"') || body.includes('name="' + id + '"')) return true;
  return [...body.matchAll(/^#{1,6} +(.+)$/gm)].some(([, title]) =>
    title.trim().toLowerCase().replace(/[^\p{L}\p{N}_ -]/gu, "").replaceAll(" ", "-") === id
  );
}

function checkLink(file, raw) {
  if (/^https?:/.test(raw)) {
    // Resolve our documentation URLs against source, even in an unpublished branch.
    const url = new URL(raw);
    const path = url.pathname.match(/^\/(en\/)?docs\/(.*)$/);
    const site = { "xsirouter.com": "xsi-docs", "xsicontrol.com": "xsicontrol-docs" }[url.hostname];
    if (!site || !path) return;
    const suffix = path[1] ? ".en.md" : ".md";
    const page = join(site, "content/docs", path[2]).replace(/\/$/, "");
    if (!existsSync(page + suffix) && !existsSync(join(page, "_index" + suffix))) {
      errors.push(file + " → " + raw);
    }
    return;
  }
  if (raw.startsWith("mailto:")) return;
  const [relative, anchor] = raw.split("#");
  const target = relative ? normalize(join(dirname(file), decodeURIComponent(relative))) : file;
  if (!existsSync(target) || (anchor && target.endsWith(".md") && !checkAnchor(target, decodeURIComponent(anchor)))) {
    errors.push(file + " → " + raw);
  }
}

for (const guide of guides) {
  const body = read(guide).replace(/^```[^\n]*\n[\s\S]*?^```\s*$/gm, "");
  for (const [, href] of body.matchAll(/\]\(([^\s)]+)\)/g)) checkLink(guide, href);
  for (const [, src] of body.matchAll(/<img\b[^>]*\bsrc="([^"]+)"/g)) checkLink(guide, src);
}

// The license pages link to files on main, including localized anchors.
for (const site of ["xsi-docs", "xsicontrol-docs"]) {
  for (const page of ["_index.md", "_index.en.md"]) {
    const file = join(site, "content/license", page);
    const links = read(file).matchAll(/\]\(https:\/\/github\.com\/xabcstack\/xsi\/blob\/main\/([^\s)]+)\)/g);
    for (const [, target] of links) checkLink(file, "../../../" + target);
  }
}

// Both images ship the license and the guides it references.
const allowed = new Set(read(".dockerignore").split(/\r?\n/));
for (const image of ["api", "pages"]) {
  const copies = read(image + "/Dockerfile").split(/\r?\n/)
    .filter(line => line.startsWith("COPY ") && line.endsWith(" /usr/share/licenses/xsi/"))
    .flatMap(line => line.split(/\s+/).slice(1, -1));
  for (const file of ["LICENSE", "NOTICE", "COPYRIGHT", "SUPPORTERS.md", "TRADEMARKS.md",
    "DISTRIBUTION.md", "OPEN-SOURCE-CHARTER.md", "THIRD-PARTY-NOTICES.md"]) {
    if (!existsSync(file) || !allowed.has("!" + file) || !copies.includes(file)) {
      errors.push(image + " image missing " + file);
    }
  }
}

// Both translations ship the same runnable examples.
for (const name of ["README", "CONTRIBUTING"]) {
  const blocks = path => [...read(path).matchAll(/^```(?:bash|sh|python)\n([\s\S]*?)^```/gm)].map(m => m[1]);
  const zh = blocks(name + ".md");
  const en = blocks(name + ".en.md");
  if (!zh.length || zh.length !== en.length || zh.some((code, i) => code !== en[i])) {
    errors.push("Check bilingual examples in " + name + ".md and " + name + ".en.md");
  }
}

for (const site of ["xsi-docs", "xsicontrol-docs"]) {
  const root = join(site, "content/docs");
  const files = readdirSync(root, { recursive: true }).filter(name => name.endsWith(".md"));
  for (const file of files) {
    const other = file.endsWith(".en.md") ? file.replace(/\.en\.md$/, ".md") : file.replace(/\.md$/, ".en.md");
    if (!files.includes(other)) errors.push("Missing translation: " + join(root, other));
  }
  console.log(site + ": " + files.length + " localized source pages");
}

if (errors.length) {
  console.error(errors.join("\n"));
  process.exitCode = 1;
} else {
  console.log("Checked links in " + guides.length + " guides and matched bilingual examples.");
}
