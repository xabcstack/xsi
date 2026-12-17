// Run with node pages/scripts/check-pages.mjs. Read the files as shipped,
// with each console served from its own origin and /en/ sharing /assets/.
import assert from "node:assert/strict";
import { readFileSync, readdirSync, statSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { Script } from "node:vm";
import { stampAssets } from "./stamp-assets.mjs";

const root = fileURLToPath(new URL("../", import.meta.url));
const dockerfile = readFileSync(join(root, "Dockerfile"), "utf8");
// XSI builds from the repository root, YAI from pages/ itself.
const context = dockerfile.includes("COPY pages/") ? "pages/" : "";

function checkImage(name, entries) {
  const image = dockerfile.split(`WORKDIR /usr/share/nginx/html/${name}\n`)[1]?.split("WORKDIR")[0];
  const copies = new Set(image?.split("\n"));
  for (const path of [...entries, "script.js", "assets", "en"]) {
    const target = path === "assets" || path === "en" ? "./" + path : ".";
    const line = `COPY ${context}${name}/${path} ${target}`;
    assert(copies.has(line), `Dockerfile: missing ${line} under ${name}`);
  }
}

function pages(dir) {
  return readdirSync(dir).filter((name) => name.endsWith(".html")).sort();
}

function checkPage(dir, page, en) {
  const prefix = en ? "/en/" : "/";
  const file = join(dir, prefix, page);
  const html = readFileSync(file, "utf8").replace(/<!--[\s\S]*?-->/g, "");
  assert(html.includes(`<html lang="${en ? "en" : "zh-CN"}"`), `${file}: wrong language`);

  const ids = [...html.matchAll(/\sid="([^"]+)"/g)].map((match) => match[1]).sort();
  assert.equal(new Set(ids).size, ids.length, `${file}: duplicate ID`);

  const config = prefix + "config.js";
  const scripts = [];
  const assets = [];
  for (const [tag, kind] of html.matchAll(/<(script|img|link|meta)\b[^>]*>/g)) {
    const url = tag.match(/\s(?:src|data-src|href)="([^"]+)"/)?.[1];
    if (!url || /^(?:https?:|data:|\/\/)/.test(url)) continue;
    const path = url.split(/[?#]/)[0];
    assert(path.startsWith("/") && !path.includes(".."), `${file}: expected a site-absolute path for ${url}`);
    if (kind === "script") scripts.push(path);
    if (path === config) continue; // generated at deployment
    if (path.endsWith(".js") && !path.startsWith("/assets/")) {
      assert.equal(path, prefix + "script.js", `${file}: wrong script locale`);
    }
    assert(statSync(join(dir, path), { throwIfNoEntry: false })?.isFile(), `${file}: missing ${path}`);
    if (path.startsWith("/assets/")) assets.push(path);
  }
  const required = [config, "/assets/runtime-brand.js"];
  if (page === "index.html") {
    required.push(prefix + "script.js");
    assert.match(html, /<a\s+id="supporterBadge"[^>]*\shidden\s*>/, `${file}: badge must start hidden`);
    assert(!html.includes("/embed.js"), `${file}: only runtime-brand.js should load promotions`);
    for (const id of ["loginForm", "loginKey", "mainApp", "logoutButton"]) {
      assert(ids.includes(id), `${file}: missing #${id}`);
    }
  } else if (page === "pricing.html") {
    required.push("/assets/pricing.js");
    assert(html.includes(`data-pricing-locale="${en ? "en" : "zh"}"`), `${file}: wrong pricing locale`);
  }
  assert.deepEqual(scripts.filter((src) => required.includes(src)), required, `${file}: wrong script order or locale`);
  return { ids, assets };
}

// Exercise the shipped runtime without network access or a browser dependency.
function checkBrandRuntime(dir) {
  const file = join(dir, "assets/runtime-brand.js");
  const script = new Script(readFileSync(file, "utf8"), { filename: file });
  function render(config, hostname = "self.example.org", lang = "zh-CN") {
    const scripts = [];
    const target = { append: (node) => scripts.push(node.src) };
    const text = { textContent: "", hidden: false };
    const badge = {
      hidden: true, title: "Annual license", querySelector: () => text,
      setAttribute(name, value) { this[name] = value; },
    };
    const slot = { dataset: { broadcastUrl: "https://feed.example.org/main" } };
    const document = {
      head: target, body: target, documentElement: { lang },
      getElementById: (id) => id === "supporterBadge" ? badge : null,
      querySelector: (selector) => selector === "[data-broadcast-url]" ? slot : null,
      querySelectorAll: () => [],
      createElement: () => ({ dataset: {} }),
    };
    script.runInNewContext({ window: { RUNTIME_CONFIG: config, location: { hostname } }, document, URL });
    return { badge, text, scripts };
  }

  const defaults = render();
  assert(defaults.badge.hidden);
  const broadcast = "https://feed.example.org/embed.js";
  const card = "https://card.xairouter.com/embed.js";
  assert.deepEqual(defaults.scripts, [broadcast, card]);
  for (const flag of ["", "true", true]) {
    assert.deepEqual(render({ XABC_PROMOTIONS_ENABLED: flag }).scripts, [broadcast, card]);
  }
  for (const flag of ["false", false, " OFF ", "no", 0]) {
    assert.deepEqual(render({ XABC_PROMOTIONS_ENABLED: flag }).scripts, []);
  }
  assert.deepEqual(render({ XAI_HIDE_CARD: "true" }).scripts, [broadcast]);
  const id = "XABC-2026-0001";
  const supporter = render({ XABC_SUPPORTER_ID: id, XAI_BROADCAST: "https://custom.example.org" });
  assert(!supporter.badge.hidden);
  assert.equal(supporter.text.textContent, id);
  assert.equal(supporter.badge.href, `https://v.xabclabs.com/supporters/${id}`);
  assert.deepEqual(supporter.scripts, ["https://custom.example.org/embed.js", card]);
  const invalid = id + "/extra";
  for (const host of ["m.xsirouter.com", "a.xsirouter.com"]) {
    for (const [lang, label, url] of [
      ["zh-CN", "查看 XSI 年度授权名录", "https://xsirouter.com/supporters/"],
      ["en", "View the XSI annual license directory", "https://xsirouter.com/en/supporters/"],
    ]) {
      for (const config of [
        undefined,
        { XABC_SUPPORTER_ID: invalid, XABC_PROMOTIONS_ENABLED: false },
        { XABC_SUPPORTER_ID: id, XABC_PROMOTIONS_ENABLED: false },
      ]) {
        const { badge, text, scripts } = render(config, host, lang);
        assert(!badge.hidden && text.hidden);
        assert.equal(text.textContent, "");
        assert.equal(badge.href, url);
        assert.equal(badge.title, label);
        assert.equal(badge["aria-label"], label);
        assert.deepEqual(scripts, config ? [] : [broadcast, card]);
      }
    }
  }
  for (const host of ["self.example.org", "xsirouter.com", "m.xsirouter.com.example.org", "fakea.xsirouter.com", "sub.m.xsirouter.com"]) {
    for (const config of [undefined, { XABC_SUPPORTER_ID: invalid }]) {
      const { badge } = render(config, host);
      assert(badge.hidden && !badge.href, `${host}: unexpected directory link`);
    }
    const configured = render({ XABC_SUPPORTER_ID: id }, host);
    assert.equal(configured.badge.href, supporter.badge.href);
    assert.equal(configured.badge["aria-label"], `Annual license · ${id}`);
  }
  const disabled = render({ XABC_SUPPORTER_ID: id, XABC_PROMOTIONS_ENABLED: "false" });
  assert(!disabled.badge.hidden);
  assert.deepEqual(disabled.scripts, []);
  const custom = render({
    XABC_PROMOTIONS_ENABLED: "true", XAI_BROADCAST: "https://custom.example.org/news", XAI_HIDE_CARD: "1",
  });
  assert.deepEqual(custom.scripts, ["https://custom.example.org/embed.js"]);
}

function methods(file) {
  const source = readFileSync(file, "utf8");
  new Script(source, { filename: file }); // syntax only, never instantiate the console
  // Both entry scripts declare their manager's methods at one level of indentation.
  const names = [...source.matchAll(/^  (?:async )?(\w+)\(/gm)].map((match) => match[1]);
  assert(names.includes("bindEvents"), `${file}: missing console event bindings`);
  return names.sort();
}

// Exercise the config form and response parser without a DOM or a network.
async function checkConfigResponse(file) {
  const source = readFileSync(file, "utf8");
  const manager = source.split("window.xaiAdmin = new XAIAdminManager();")[0];
  const calls = [];
  const replies = [];
  const prototype = new Script(manager + "\nXAIAdminManager.prototype", { filename: file })
    .runInNewContext({
      FormData: class { constructor(form) { return new Map(Object.entries(form.values)); } },
      fetch: async (_url, { method, body }) => {
        calls.push([method, JSON.parse(body)]);
        return replies.shift();
      },
    });
  const check = prototype.checkConfigResponse;
  const response = (status, body) => ({ ok: status === 200, status, json: async () => body });
  const saved = { success: true, updated: { EMAIL_PORT: "465" } };
  assert.equal(await check(response(200, saved)), saved);
  const failed = { success: false, errors: { MODEL_MAPPER: "Circular reference" } };
  await assert.rejects(check(response(200, { ...saved, ...failed })), /MODEL_MAPPER.*Circular reference/);
  await assert.rejects(check(response(400, failed)), /MODEL_MAPPER.*Circular reference/);
  await assert.rejects(check(response(200, {})));

  const form = { values: { MODEL_FAILOVER: "", EMAIL_SENDER: "invalid" }, querySelector: () => null };
  let reloads = 0;
  const messages = [];
  const admin = Object.assign(Object.create(prototype), {
    configLoadSuccess: true,
    initialConfigValues: { MODEL_FAILOVER: "old=new" },
    getApiUrl: () => "/x-config",
    setLoadingState() {},
    showNotification(message, type) { messages.push({ message, type }); },
    async loadConfig() { reloads++; },
  });
  const save = () => admin.handleSaveConfig({ target: form, preventDefault() {} });
  const cleared = (key) => response(200, { success: true, deleted: [key] });
  const invalid = { success: false, errors: { EMAIL_SENDER: "Invalid sender address" } };
  replies.push(cleared("MODEL_FAILOVER"), response(400, invalid));
  await save();
  assert.equal(reloads, 0);
  assert.equal(form.values.EMAIL_SENDER, "invalid");
  assert.equal(messages.at(-1).type, "error");
  assert.match(messages.at(-1).message, /MODEL_FAILOVER.*EMAIL_SENDER.*Invalid sender address/);

  form.values.EMAIL_SENDER = "ops@example.org";
  replies.push(response(200, { success: true, updated: { EMAIL_SENDER: form.values.EMAIL_SENDER } }));
  await save();
  assert.deepEqual(calls.splice(0), [
    ["DELETE", { keys: ["MODEL_FAILOVER"] }],
    ["PUT", { EMAIL_SENDER: "invalid" }],
    ["PUT", { EMAIL_SENDER: "ops@example.org" }],
  ]);
  assert.equal(reloads, 1);

  // Only retry deletions that the API did not acknowledge.
  admin.initialConfigValues = { MODEL_FAILOVER: "old=new", EMAIL_SENDER: "ops@example.org" };
  form.values.EMAIL_SENDER = "";
  replies.push(response(200, { ...invalid, deleted: ["MODEL_FAILOVER"] }), cleared("EMAIL_SENDER"));
  await save();
  assert.equal(reloads, 1);
  await save();
  assert.deepEqual(calls.splice(0), [
    ["DELETE", { keys: ["MODEL_FAILOVER", "EMAIL_SENDER"] }],
    ["DELETE", { keys: ["EMAIL_SENDER"] }],
  ]);
  assert.equal(reloads, 2);

  // A newly saved field in a partial PUT can be cleared before retrying.
  admin.initialConfigValues = {};
  form.values = { SIGNUP_ALLOW_DOMAINS: "example.org", EMAIL_SENDER: "invalid" };
  replies.push(response(200, { ...invalid, updated: { SIGNUP_ALLOW_DOMAINS: "example.org" } }));
  await save();
  assert.equal(reloads, 2);
  form.values.SIGNUP_ALLOW_DOMAINS = "";
  form.values.EMAIL_SENDER = "";
  replies.push(cleared("SIGNUP_ALLOW_DOMAINS"));
  await save();
  assert.deepEqual(calls, [
    ["PUT", { SIGNUP_ALLOW_DOMAINS: "example.org", EMAIL_SENDER: "invalid" }],
    ["DELETE", { keys: ["SIGNUP_ALLOW_DOMAINS"] }],
  ]);
  assert.equal(reloads, 3);
}

for (const name of ["admin", "manage"]) {
  const dir = join(root, name);
  const entries = pages(dir);
  assert(entries.includes("index.html"), `${name}: missing index.html`);
  assert.deepEqual(pages(join(dir, "en")), entries, `${name}: unmatched English pages`);
  checkImage(name, entries);
  checkBrandRuntime(dir);
  if (name === "admin") {
    await checkConfigResponse(join(dir, "script.js"));
    await checkConfigResponse(join(dir, "en/script.js"));
  }
  for (const page of entries) {
    assert.deepEqual(checkPage(dir, page, true), checkPage(dir, page, false), `${name}/${page}: IDs or assets differ`);
  }
  assert.deepEqual(methods(join(dir, "en/script.js")), methods(join(dir, "script.js")), `${name}: methods differ`);
  const stale = stampAssets(dir, { check: true });
  assert(!stale.length, `Run bash pages/scripts/bump-assets.sh to update:\n${stale.join("\n")}`);
  console.log(`${name}: checked ${entries.join(", ")} in Chinese and English`);
}
