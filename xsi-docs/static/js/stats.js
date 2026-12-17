(() => {
  if (
    !["http:", "https:"].includes(window.location.protocol)
    || ["localhost", "127.0.0.1", "0.0.0.0", "[::1]"].includes(window.location.hostname)
  ) return;
  if (window.__statsTrackerInstalled) return;
  window.__statsTrackerInstalled = true;

  const statsTrackUrl = (() => {
    try {
      const url = new URL(document.body?.dataset.statsTrackUrl || "");
      return url.protocol === "https:" && !url.username && !url.password ? url.href : "";
    } catch (_) {
      return "";
    }
  })();
  if (!statsTrackUrl) return;

  const canonicalize = (value) => {
    if (!value) return "";
    const url = new URL(value, window.location.href);
    url.search = "";
    url.hash = "";
    return url.href;
  };

  const hideViews = () => {
    const widget = document.querySelector(".footer-page-views");
    if (!widget) return;
    widget.hidden = true;
    widget.removeAttribute("aria-label");
    const value = widget.querySelector("[data-page-views-value]");
    if (value) value.textContent = "";
  };

  const showViews = (views) => {
    if (!Number.isSafeInteger(views) || views <= 0) {
      hideViews();
      return;
    }

    const widget = document.querySelector(".footer-page-views");
    const value = widget?.querySelector("[data-page-views-value]");
    if (!widget || !value) return;

    const formatted = views.toLocaleString();
    const isChinese = document.documentElement.lang.toLowerCase().startsWith("zh");
    value.textContent = formatted;
    widget.setAttribute("aria-label", isChinese
      ? `页面访问量：${formatted}，查看统计`
      : `Page views: ${formatted}; view statistics`);
    widget.hidden = false;
  };

  let previousUrl = canonicalize(document.referrer);
  let currentUrl = "";
  let generation = 0;

  const track = () => {
    const url = canonicalize(window.location.href);
    if (url === currentUrl) return;

    const referer = currentUrl || previousUrl;
    currentUrl = url;
    previousUrl = url;
    const requestGeneration = ++generation;
    hideViews();

    const isCurrent = () => (
      requestGeneration === generation
      && url === currentUrl
      && url === canonicalize(window.location.href)
    );

    void fetch(statsTrackUrl, {
      method: "POST",
      credentials: "omit",
      keepalive: true,
      referrerPolicy: "no-referrer",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ url, referer })
    })
      .then((response) => {
        if (!response.ok) throw new Error("Tracking failed");
        return response.json();
      })
      .then(({ views }) => {
        if (isCurrent()) showViews(views);
      })
      .catch(() => {
        if (isCurrent()) hideViews();
      });
  };

  ["pushState", "replaceState"].forEach((method) => {
    const original = history[method];
    history[method] = function (...args) {
      const result = original.apply(this, args);
      track();
      return result;
    };
  });

  window.addEventListener("popstate", track);
  window.addEventListener("pagehide", () => {
    if (!currentUrl) track();
  }, { once: true });

  const scheduleInitialTrack = () => {
    if (document.visibilityState === "hidden") {
      track();
    } else if (typeof window.requestIdleCallback === "function") {
      window.requestIdleCallback(track, { timeout: 1500 });
    } else {
      window.addEventListener("load", track, { once: true });
    }
  };

  scheduleInitialTrack();
})();
