(() => {
  const tiles = document.getElementById("tiles");
  const fallback = tiles.querySelector(".empty");
  const filters = document.getElementById("filters");
  const buttons = filters.querySelectorAll("button[data-status]");
  const search = document.getElementById("search");
  const groups = { active: [], expired: [] };
  let selected = "active";

  function element(tag, className, text) {
    const node = document.createElement(tag);
    node.className = className;
    node.textContent = text;
    return node;
  }

  function card(record) {
    const link = document.createElement("a");
    link.className = "tile";
    link.href = "https://v.xabclabs.com/supporters/" + record.id;
    const initial = element("span", "emblem", Array.from(record.display_name.trim())[0]);
    initial.setAttribute("aria-hidden", "true");
    const body = document.createElement("span");
    const title = element("strong", "name", record.display_name);
    if (record.founding) title.append(element("span", "early", tiles.dataset.founding));
    body.append(title, element("small", "number", record.id));
    const arrow = element("span", "arrow", "↗");
    arrow.setAttribute("aria-hidden", "true");
    link.append(initial, body, arrow);
    return link;
  }

  function render() {
    const query = search.value.trim().toLowerCase();
    for (const button of buttons) {
      const status = button.dataset.status;
      button.setAttribute("aria-pressed", String(status === selected));
      button.querySelector("span").textContent = groups[status].length;
    }
    const content = document.createDocumentFragment();
    for (const record of groups[selected]) {
      if (!query || record.id.toLowerCase().includes(query) || record.display_name.toLowerCase().includes(query)) {
        content.append(card(record));
      }
    }
    if (!content.hasChildNodes()) {
      content.append(element("div", "empty", query ? tiles.dataset.noMatches : tiles.dataset.empty));
    }
    tiles.replaceChildren(content);
  }

  async function load() {
    filters.hidden = true;
    tiles.replaceChildren(element("div", "empty", tiles.dataset.loading));
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 7000);
    try {
      const response = await fetch("https://v.xabclabs.com/api/supporters", {
        credentials: "omit", cache: "no-store", referrerPolicy: "no-referrer", signal: controller.signal,
      });
      if (!response.ok) throw new Error("Directory unavailable");
      const records = await response.json();
      if (!Array.isArray(records)) throw new Error("Invalid directory");
      groups.active = [];
      groups.expired = [];
      for (const record of records) {
        if ((record?.status === "active" || record?.status === "expired") &&
            typeof record.id === "string" && /^XABC-\d{4}-\d{4,10}$/.test(record.id) &&
            typeof record.display_name === "string" && record.display_name.trim() &&
            typeof record.founding === "boolean") {
          groups[record.status].push(record);
        }
      }
      filters.hidden = false;
      render();
    } catch {
      tiles.replaceChildren(fallback);
    } finally {
      clearTimeout(timer);
    }
  }

  for (const button of buttons) {
    button.addEventListener("click", () => {
      selected = button.dataset.status;
      render();
    });
  }
  search.addEventListener("input", render);
  // Refresh opt-in records when restoring a page from the browser's back/forward cache.
  window.addEventListener("pageshow", (event) => {
    if (event.persisted) load();
  });
  load();
})();
