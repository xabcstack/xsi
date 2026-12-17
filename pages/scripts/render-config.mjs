import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";

import { stampAssets } from "./stamp-assets.mjs";

const args = process.argv.slice(2);

if (args.length === 0) {
  console.error(
    "Usage: node scripts/render-config.mjs <targetDir> [moreDirs...]\n" +
      "Example: node scripts/render-config.mjs admin manage",
  );
  process.exit(1);
}

const repoRoot = process.cwd();
const templatePath = resolve(repoRoot, "config.js.template");

if (!existsSync(templatePath)) {
  console.error(`Missing template: ${templatePath}`);
  process.exit(1);
}

const template = readFileSync(templatePath, "utf8");

function escapeForJsString(value) {
  return String(value)
    .replace(/\\/g, "\\\\")
    .replace(/\r/g, "\\r")
    .replace(/\n/g, "\\n")
    .replace(/\t/g, "\\t")
    .replace(/"/g, "\\\"");
}

function renderTemplate(source) {
  return source.replace(/\$\{([A-Z0-9_]+)\}/g, (_, name) => {
    const raw = process.env[name];
    if (raw === undefined || raw === null) return "";
    return escapeForJsString(raw);
  });
}

function extractTemplateEntries(source) {
  const entries = [];
  const pattern = /^\s*([A-Z0-9_]+)\s*:\s*"\$\{([A-Z0-9_]+)\}"\s*,?\s*$/gm;
  let match;
  while ((match = pattern.exec(source)) !== null) {
    entries.push({ key: match[1], env: match[2] });
  }
  return entries;
}

function buildCompactConfig(source) {
  const entries = extractTemplateEntries(source);
  if (entries.length === 0) {
    return renderTemplate(source);
  }

  const lines = [];
  for (const { key, env } of entries) {
    const raw = process.env[env];
    if (raw === undefined || raw === null) continue;
    const trimmed = String(raw).trim();
    if (!trimmed) continue;
    lines.push(`  ${key}: "${escapeForJsString(trimmed)}"`);
  }

  if (lines.length === 0) {
    return "window.RUNTIME_CONFIG = {};\n";
  }

  return `window.RUNTIME_CONFIG = {\n${lines.join(",\n")}\n};\n`;
}

const rendered = buildCompactConfig(template);

function writeConfig(targetDir) {
  const absoluteTarget = resolve(repoRoot, targetDir);
  if (!existsSync(absoluteTarget)) {
    console.error(`Target directory not found: ${absoluteTarget}`);
    process.exit(1);
  }

  const configPath = resolve(absoluteTarget, "config.js");
  writeFileSync(configPath, rendered, "utf8");

  const enDir = resolve(absoluteTarget, "en");
  if (existsSync(enDir)) {
    const enConfigPath = resolve(enDir, "config.js");
    writeFileSync(enConfigPath, rendered, "utf8");
  }
}

for (const targetDir of args) {
  writeConfig(targetDir);
  // The deployment serves js/css as immutable, so each ?v= has to follow the
  // content of this build, whatever the committed pages say.
  stampAssets(resolve(repoRoot, targetDir));
}
