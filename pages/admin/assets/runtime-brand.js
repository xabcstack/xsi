(() => {
  const runtime = window.RUNTIME_CONFIG || {};
  const titleElement = document.querySelector("[data-brand-title-template]");
  const configuredBrand = String(runtime.BRAND_NAME || "").trim();

  function getDefaultBrand() {
    const visibleBrand = document.querySelector("[data-brand-name]")?.textContent;
    if (visibleBrand && visibleBrand.trim()) return visibleBrand.trim();

    const template = titleElement?.getAttribute("data-brand-title-template") || "";
    if (template.includes("{brand}")) {
      const [prefix, suffix = ""] = template.split("{brand}");
      const currentTitle = document.title.trim();
      if (
        currentTitle.startsWith(prefix) &&
        (!suffix || currentTitle.endsWith(suffix))
      ) {
        return currentTitle
          .slice(prefix.length, suffix ? -suffix.length : undefined)
          .trim();
      }
    }

    return (document.title || "XSI").trim();
  }

  const defaultBrand = getDefaultBrand();
  const brandName = configuredBrand || defaultBrand;

  document.querySelectorAll("[data-brand-name]").forEach((element) => {
    element.textContent = brandName;
    element.setAttribute("title", brandName);
  });

  document.querySelectorAll("[data-brand-alt]").forEach((element) => {
    element.setAttribute("alt", brandName);
  });

  document.querySelectorAll("[data-brand-default-only]").forEach((element) => {
    element.hidden = Boolean(configuredBrand);
  });

  if (titleElement) {
    const template = titleElement.getAttribute("data-brand-title-template") || "{brand}";
    document.title = template.replace("{brand}", brandName);
  }

  if (String(runtime.XAI_CARD_API || "").trim()) {
    document.querySelectorAll("[data-brand-logo-link]").forEach((link) => {
      link.href = "/";
    });
  }

  // Official consoles link to the directory independently of certificate numbering.
  const badge = document.getElementById("supporterBadge");
  const id = String(runtime.XABC_SUPPORTER_ID || "").trim();
  const hasId = /^XABC-\d{4}-\d{4,10}$/.test(id);
  const official = ["m.xsirouter.com", "a.xsirouter.com"].includes(window.location.hostname);
  if (badge && (official || hasId)) {
    const text = badge.querySelector(".supporter-badge__text");
    if (official) {
      const en = document.documentElement.lang === "en";
      text.hidden = true;
      badge.href = en ? "https://xsirouter.com/en/supporters/" : "https://xsirouter.com/supporters/";
      badge.title = en ? "View the XSI annual license directory" : "查看 XSI 年度授权名录";
    } else {
      badge.href = `https://v.xabclabs.com/supporters/${id}`;
      text.textContent = id;
      badge.title += ` · ${id}`;
    }
    badge.setAttribute("aria-label", badge.title);
    badge.hidden = false;
  }

  // Both placements default to enabled, independently of the optional annual license badge.
  const promotions = String(runtime.XABC_PROMOTIONS_ENABLED ?? "").trim().toLowerCase();
  if (["0", "false", "no", "off"].includes(promotions)) return;

  const slot = document.querySelector("[data-broadcast-url]");
  if (slot) {
    // Self-hosted feeds also serve their own embed script.
    const feed = String(runtime.XAI_BROADCAST || "").trim() || slot.dataset.broadcastUrl;
    let embed;
    try {
      embed = new URL("/embed.js", feed);
    } catch {
      // An invalid optional feed should not prevent the console from loading.
    }
    if (embed && ["http:", "https:"].includes(embed.protocol)) {
      slot.dataset.broadcastUrl = feed;
      const script = document.createElement("script");
      script.src = embed.href;
      script.referrerPolicy = "no-referrer";
      document.head.append(script);
    }
  }

  const hideCard = ["1", "true", "yes", "on"].includes(
    String(runtime.XAI_HIDE_CARD || "").trim().toLowerCase(),
  );
  if (!hideCard && !document.getElementById("xai-card-embed")) {
    const card = document.createElement("script");
    card.id = "xai-card-embed";
    card.async = true;
    card.referrerPolicy = "no-referrer";
    card.dataset.feed = "feed_d949561dd4914f6e94179f4f7c1f206a";
    card.dataset.mode = "mini";
    card.dataset.position = "right";
    card.dataset.interval = "3000";
    card.src = "https://card.xairouter.com/embed.js";
    document.body.append(card);
  }
})();
