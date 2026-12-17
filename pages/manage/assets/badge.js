(() => {
  "use strict";

  const API_TIMEOUT_MS = 10 * 1000;
  const IDENTITY_TIMEOUT_MS = 8 * 1000;
  const CORES = Object.freeze({
    carbon: { label: "CARBON", a: "#cbd5e1", b: "#64748b", c: "#1f2937", rgb: "100, 116, 139" },
    cobalt: { label: "COBALT", a: "#22d3ee", b: "#2563eb", c: "#172554", rgb: "37, 99, 235" },
    violet: { label: "VIOLET", a: "#e879f9", b: "#8b5cf6", c: "#4c1d95", rgb: "139, 92, 246" },
    aurora: { label: "AURORA", a: "#5eead4", b: "#22d3ee", c: "#7c3aed", rgb: "20, 184, 166" },
    solar: { label: "SOLAR", a: "#fef3c7", b: "#fbbf24", c: "#b45309", rgb: "245, 158, 11" },
    prism: { label: "PRISM", a: "#22d3ee", b: "#a855f7", c: "#fb7185", rgb: "168, 85, 247" },
  });
  const CORE_RANKS = Object.freeze({ carbon: 1, cobalt: 2, violet: 3, aurora: 4, solar: 5, prism: 6 });
  const ROMANS = Object.freeze(["", "I", "II", "III", "IV", "V", "VI", "VII", "VIII"]);
  const GUARDIANS = Object.freeze([
    null,
    Object.freeze({ src: "/assets/guardians/orbit-01.webp", width: 864, height: 1152, position: "54% 48%", mobilePosition: "53% 45%", focusX: 0.54, focusY: 0.48 }),
    Object.freeze({ src: "/assets/guardians/orbit-02.webp", width: 864, height: 1152, position: "54% 48%", mobilePosition: "53% 45%", focusX: 0.54, focusY: 0.48 }),
    Object.freeze({ src: "/assets/guardians/orbit-03.webp", width: 864, height: 1152, position: "54% 47%", mobilePosition: "53% 44%", focusX: 0.54, focusY: 0.47 }),
    Object.freeze({ src: "/assets/guardians/orbit-04.webp", width: 864, height: 1152, position: "54% 47%", mobilePosition: "53% 44%", focusX: 0.54, focusY: 0.47 }),
    Object.freeze({ src: "/assets/guardians/orbit-05.webp", width: 864, height: 1152, position: "54% 46%", mobilePosition: "53% 43%", focusX: 0.54, focusY: 0.46 }),
    Object.freeze({ src: "/assets/guardians/orbit-06.webp", width: 912, height: 1136, position: "55% 43%", mobilePosition: "54% 41%", focusX: 0.55, focusY: 0.43 }),
    Object.freeze({ src: "/assets/guardians/orbit-07.webp", width: 864, height: 1152, position: "55% 44%", mobilePosition: "54% 42%", focusX: 0.55, focusY: 0.44 }),
    Object.freeze({ src: "/assets/guardians/orbit-08.webp", width: 832, height: 1248, position: "54% 40%", mobilePosition: "53% 38%", focusX: 0.54, focusY: 0.4 }),
  ]);
  const GUARDIAN_LOAD_TIMEOUT_MS = 8 * 1000;
  const LANGUAGE = String(document.documentElement.lang || "zh-CN").toLowerCase().startsWith("en")
    ? "en"
    : "zh";
  const COPY = Object.freeze({
    zh: {
      levelNames: ["", "初粒", "微芒", "星火", "铸环", "星轨", "日冕", "奇点", "王冕"],
      accountLabel: "我的会员徽章",
      walletLabel: "会员徽章进度",
      verified: "VERIFIED MEMBER ARTIFACT",
      board: "王之棋盘",
      grid: (square) => `第 ${square} 棋格`,
      description: (square, core) => `第 ${square} 棋格已点亮。你的累计贡献已被铸入 ${core} Core。`,
      next: (name) => `距离下一轨道 · ${name}`,
      max: "已抵达最高公开轨道",
      active: "近 90 天活跃",
      archived: "历史成就",
      share: "分享徽章",
      download: "下载分享卡",
      preparingShare: "正在同步身份…",
      identityRetry: "身份刷新失败，请重试",
      hiddenKicker: "LEGENDARY HIDDEN TITLE",
      sandReckoner: "数沙者",
      openBadge: "查看徽章",
      walletCurrent: (name) => `当前 · ${name}`,
      walletNext: (name, progress) => `${name}轨道已蓄能 ${progress}%`,
      walletMax: "最高公开轨道已点亮",
      issuerAria: (host) => `签发站点：${host}`,
      ownerAria: (name, id) => `徽章持有人：${name}，用户 ID ${id}`,
      progressAria: (name, progress) => `距离${name}，当前进度 ${progress}%`,
      maxProgressAria: "已抵达最高公开轨道",
    },
    en: {
      levelNames: ["", "First Grain", "Glimmer", "Spark", "Forged Ring", "Starpath", "Corona", "Singularity", "Crown"],
      accountLabel: "My member badge",
      walletLabel: "Member badge progress",
      verified: "VERIFIED MEMBER ARTIFACT",
      board: "King's Board",
      grid: (square) => `Chess square ${square}`,
      description: (square, core) => `Chess square ${square} is lit. Your cumulative contribution has been forged into the ${core} Core.`,
      next: (name) => `Next orbit · ${name}`,
      max: "Highest public orbit reached",
      active: "Active in the last 90 days",
      archived: "Historic achievement",
      share: "Share badge",
      download: "Download share card",
      preparingShare: "Syncing identity…",
      identityRetry: "Identity refresh failed. Retry",
      hiddenKicker: "LEGENDARY HIDDEN TITLE",
      sandReckoner: "Sand Reckoner",
      openBadge: "View badge",
      walletCurrent: (name) => `Current · ${name}`,
      walletNext: (name, progress) => `${name} orbit charged to ${progress}%`,
      walletMax: "Highest public orbit unlocked",
      issuerAria: (host) => `Issuing site: ${host}`,
      ownerAria: (name, id) => `Badge owner: ${name}, user ID ${id}`,
      progressAria: (name, progress) => `${progress}% progress toward ${name}`,
      maxProgressAria: "Highest public orbit reached",
    },
  });

  const text = COPY[LANGUAGE];
  let badgeState = null;
  let requestPromise = null;
  let requestController = null;
  let requestSequence = 0;
  let motionTimer = null;
  const guardianImagePromises = new Map();

  function escapeHtml(value) {
    return String(value)
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#039;");
  }

  function clamp(value, min, max) {
    const number = Number(value);
    if (!Number.isFinite(number)) return min;
    return Math.min(max, Math.max(min, number));
  }

  function guardianMarkup(state) {
    const guardian = state?.guardian;
    if (!guardian) return "";
    const legendary = state.hiddenTitle ? " is-legendary" : "";
    return `
      <figure class="xai-badge-guardian${legendary}" aria-hidden="true">
        <img
          src="${escapeHtml(guardian.src)}"
          width="${guardian.width}"
          height="${guardian.height}"
          alt=""
          loading="lazy"
          decoding="async"
        />
      </figure>`;
  }

  function loadGuardianImage(guardian) {
    if (!guardian || !guardian.src || typeof Image !== "function") {
      return Promise.resolve(null);
    }
    if (guardianImagePromises.has(guardian.src)) {
      return guardianImagePromises.get(guardian.src);
    }
    const promise = new Promise((resolve) => {
      const image = new Image();
      let settled = false;
      const finish = (value) => {
        if (settled) return;
        settled = true;
        window.clearTimeout(timeoutId);
        image.onload = null;
        image.onerror = null;
        resolve(value);
      };
      const timeoutId = window.setTimeout(() => finish(null), GUARDIAN_LOAD_TIMEOUT_MS);
      image.decoding = "async";
      image.onload = () => finish(image);
      image.onerror = () => finish(null);
      image.src = guardian.src;
      if (image.complete && image.naturalWidth > 0) finish(image);
    });
    guardianImagePromises.set(guardian.src, promise);
    promise.then((image) => {
      if (!image && guardianImagePromises.get(guardian.src) === promise) {
        guardianImagePromises.delete(guardian.src);
      }
    });
    return promise;
  }

  function safeHttpUrl(value) {
    if (!value) return "";
    try {
      const url = new URL(String(value), window.location.origin);
      return ["http:", "https:"].includes(url.protocol) ? url.toString() : "";
    } catch {
      return "";
    }
  }

  function issuerHostname() {
    return String(window.location.hostname || "")
      .trim()
      .toLowerCase()
      .replace(/\.$/, "");
  }

  function normalizeTenantBaseUrl(value) {
    const raw = String(value || "").trim();
    if (!raw) return "";
    const withProtocol = /^[a-z][a-z0-9+.-]*:\/\//i.test(raw)
      ? raw
      : `${window.location.protocol || "https:"}//${raw.replace(/^\/\//, "")}`;
    try {
      const url = new URL(withProtocol);
      if (!["http:", "https:"].includes(url.protocol)) return "";
      const path = url.pathname.replace(/\/+$/, "");
      if (!/\/t\/[^/]+$/.test(path)) return "";
      url.pathname = path;
      url.search = "";
      url.hash = "";
      return url.toString().replace(/\/+$/, "");
    } catch {
      return "";
    }
  }

  function getRequestContext() {
    const manager = window.xaiManager;
    const apiKey = String(manager?.currentApiKey || "").trim();
    const configuredBase = manager?.xpayConfig?.enabled
      ? manager.xpayConfig.baseUrl
      : window.RUNTIME_CONFIG?.XPAY_API;
    const baseUrl = normalizeTenantBaseUrl(configuredBase);
    if (!apiKey || !baseUrl) return null;
    return { apiKey, baseUrl };
  }

  function normalizeUserIdentity(raw) {
    if (!raw || typeof raw !== "object") return null;
    const id = String(raw.id ?? raw.ID ?? "").trim();
    if (!/^\d{1,32}$/.test(id)) return null;
    const alias = String(raw.alias ?? raw.Alias ?? "").trim();
    const name = String(raw.name ?? raw.Name ?? "").trim();
    const nickname = Array.from(alias || name).slice(0, 64).join("");
    if (!nickname) return null;
    return { id, nickname };
  }

  function requestedUserIdentity() {
    const manager = window.xaiManager;
    const loadedAt = Number(manager?.currentUserStatusLoadedAt);
    if (!Number.isFinite(loadedAt) || loadedAt <= 0) return null;
    return normalizeUserIdentity(manager.currentUser);
  }

  async function fetchLatestIdentity() {
    const manager = window.xaiManager;
    if (typeof manager?.refreshUserBalance !== "function") return null;
    let timeoutId = null;
    try {
      const timeout = new Promise((resolve) => {
        timeoutId = window.setTimeout(() => resolve(null), IDENTITY_TIMEOUT_MS);
      });
      const response = await Promise.race([
        manager.refreshUserBalance({ force: true }),
        timeout,
      ]);
      return normalizeUserIdentity(response);
    } catch {
      return null;
    } finally {
      if (timeoutId) window.clearTimeout(timeoutId);
    }
  }

  function currentReferralLink(identity) {
    const manager = window.xaiManager;
    if (!manager || !identity) return "";
    try {
      if (
        typeof manager.isReferralFeatureEnabled === "function" &&
        !manager.isReferralFeatureEnabled()
      ) return "";

      const currentUserId = String(manager.currentUser?.id ?? manager.currentUser?.ID ?? "").trim();
      if (!currentUserId || currentUserId !== identity.id) return "";
      const code = String(
        typeof manager.getCurrentReferralCode === "function"
          ? manager.getCurrentReferralCode()
          : manager.currentUser?.publicKey ?? manager.currentUser?.public_key ?? "",
      ).trim();
      if (!code || code.length > 256) return "";

      const url = new URL(window.location.pathname || "/", window.location.origin);
      if (!["http:", "https:"].includes(url.protocol)) return "";
      url.search = "";
      url.hash = "";
      url.searchParams.set("ref", code);
      return url.toString();
    } catch {
      return "";
    }
  }

  function createReferralQrCanvas(link) {
    if (!link || typeof window.QRCode !== "function") return null;
    try {
      const wrapper = document.createElement("div");
      new window.QRCode(wrapper, {
        text: link,
        width: 160,
        height: 160,
        colorDark: "#070a13",
        colorLight: "#ffffff",
        correctLevel: window.QRCode.CorrectLevel.M,
      });
      const canvas = wrapper.querySelector("canvas");
      return canvas && canvas.width > 0 && canvas.height > 0 ? canvas : null;
    } catch (error) {
      console.warn("Referral QR code is temporarily unavailable.", error);
      return null;
    }
  }

  function coreFromBadge(raw) {
    const direct = String(raw.core || "").trim().toLowerCase();
    return CORES[direct] ? direct : "";
  }

  function normalizeNextOrbit(raw) {
    if (!raw || typeof raw !== "object") return null;
    const orbit = Math.trunc(Number(raw.orbit));
    if (orbit < 1 || orbit > 8) return null;
    return {
      orbit,
      roman: ROMANS[orbit],
      name: text.levelNames[orbit],
    };
  }

  function normalizeBadgePayload(payload) {
    if (
      !payload ||
      typeof payload !== "object" ||
      Number(payload.schema_version) !== 1 ||
      payload.badge == null
    ) return null;
    const raw = payload.badge;
    if (!raw || typeof raw !== "object") return null;

    const orbit = Math.trunc(Number(raw.orbit));
    const core = coreFromBadge(raw);
    if (orbit < 1 || orbit > 8 || !core) return null;

    const chessSquare = Math.max(1, Math.trunc(Number(raw.chess_square) || orbit));
    return {
      core,
      coreTheme: CORES[core],
      orbit,
      roman: ROMANS[orbit],
      name: text.levelNames[orbit],
      guardian: GUARDIANS[orbit],
      chessSquare,
      progress: Math.round(clamp(raw.progress_percent, 0, 100)),
      active: raw.active_glow === true,
      next: normalizeNextOrbit(raw.next_orbit),
      genesisYear: Math.trunc(clamp(raw.genesis_year || new Date().getFullYear(), 2020, 9999)),
      shareUrl: safeHttpUrl(raw.share_url),
      hiddenTitle: raw.hidden_title === "sand_reckoner" ? text.sandReckoner : "",
      identity: null,
      energizing: false,
      upgrading: false,
    };
  }

  function applyTheme(element, state) {
    if (!element || !state) return;
    element.style.setProperty("--xai-badge-a", state.coreTheme.a);
    element.style.setProperty("--xai-badge-b", state.coreTheme.b);
    element.style.setProperty("--xai-badge-c", state.coreTheme.c);
    element.style.setProperty("--xai-badge-rgb", state.coreTheme.rgb);
    element.style.setProperty("--xai-badge-progress", `${state.progress}%`);
    if (state.guardian) {
      element.style.setProperty("--xai-guardian-position", state.guardian.position);
      element.style.setProperty("--xai-guardian-mobile-position", state.guardian.mobilePosition);
    }
  }

  function orbitNodes(state) {
    return Array.from({ length: 8 }, (_, index) => {
      const orbit = index + 1;
      const lit = orbit <= state.orbit ? " is-lit" : "";
      return `<i class="xai-badge-node${lit}" style="--xai-badge-node:${orbit}" aria-hidden="true"></i>`;
    }).join("");
  }

  function roundedRectangle(context, x, y, width, height, radius) {
    const safeRadius = Math.min(radius, width / 2, height / 2);
    context.beginPath();
    context.moveTo(x + safeRadius, y);
    context.lineTo(x + width - safeRadius, y);
    context.quadraticCurveTo(x + width, y, x + width, y + safeRadius);
    context.lineTo(x + width, y + height - safeRadius);
    context.quadraticCurveTo(x + width, y + height, x + width - safeRadius, y + height);
    context.lineTo(x + safeRadius, y + height);
    context.quadraticCurveTo(x, y + height, x, y + height - safeRadius);
    context.lineTo(x, y + safeRadius);
    context.quadraticCurveTo(x, y, x + safeRadius, y);
    context.closePath();
  }

  function regularHexagon(context, centerX, centerY, radius) {
    context.beginPath();
    for (let index = 0; index < 6; index += 1) {
      const angle = -Math.PI / 2 + index * (Math.PI / 3);
      const x = centerX + Math.cos(angle) * radius;
      const y = centerY + Math.sin(angle) * radius;
      if (index === 0) context.moveTo(x, y);
      else context.lineTo(x, y);
    }
    context.closePath();
  }

  function drawImageCover(context, source, x, y, width, height, focusX = 0.5, focusY = 0.5) {
    if (!source || source.naturalWidth <= 0 || source.naturalHeight <= 0) return;
    const scale = Math.max(width / source.naturalWidth, height / source.naturalHeight);
    const sourceWidth = width / scale;
    const sourceHeight = height / scale;
    const sourceX = clamp(source.naturalWidth * focusX - sourceWidth / 2, 0, source.naturalWidth - sourceWidth);
    const sourceY = clamp(source.naturalHeight * focusY - sourceHeight / 2, 0, source.naturalHeight - sourceHeight);
    context.drawImage(source, sourceX, sourceY, sourceWidth, sourceHeight, x, y, width, height);
  }

  function trackedCanvasText(context, value, centerX, y, tracking) {
    const characters = Array.from(String(value));
    const widths = characters.map((character) => context.measureText(character).width);
    const totalWidth = widths.reduce((sum, width) => sum + width, 0) +
      Math.max(0, characters.length - 1) * tracking;
    let cursor = centerX - totalWidth / 2;
    context.textAlign = "left";
    characters.forEach((character, index) => {
      context.fillText(character, cursor, y);
      cursor += widths[index] + tracking;
    });
    context.textAlign = "center";
  }

  function setFittedCanvasFont(
    context,
    value,
    maxWidth,
    { maxSize = 19, minSize = 11, weight = 700, family = "ui-monospace, SFMono-Regular, Menlo, monospace" } = {},
  ) {
    for (let size = maxSize; size >= minSize; size -= 1) {
      context.font = `${weight} ${size}px ${family}`;
      if (context.measureText(value).width <= maxWidth || size === minSize) break;
    }
  }

  function shareCardBrand() {
    const runtimeBrand = String(window.RUNTIME_CONFIG?.BRAND_NAME || "").trim();
    const pageBrand = String(document.querySelector("[data-brand-name]")?.textContent || "").trim();
    return (runtimeBrand || pageBrand || "XSI").slice(0, 40);
  }

  function createShareCard(state, guardianImage = null, referralQrCanvas = null) {
    const canvas = document.createElement("canvas");
    canvas.width = 1080;
    canvas.height = 1440;
    const context = canvas.getContext("2d");
    if (!context) return null;

    const width = canvas.width;
    const height = canvas.height;
    const centerX = width / 2;
    const emblemX = guardianImage ? 350 : centerX;
    const emblemY = 485;
    const theme = state.coreTheme;
    const issuer = issuerHostname();

    const backdrop = context.createLinearGradient(0, 0, width, height);
    backdrop.addColorStop(0, "#070a13");
    backdrop.addColorStop(0.5, "#11172a");
    backdrop.addColorStop(1, "#080b16");
    context.fillStyle = backdrop;
    context.fillRect(0, 0, width, height);

    context.save();
    context.globalAlpha = 0.12;
    context.strokeStyle = "#94a3b8";
    context.lineWidth = 1;
    for (let x = 0; x <= width; x += 72) {
      context.beginPath();
      context.moveTo(x, 0);
      context.lineTo(x, height);
      context.stroke();
    }
    for (let y = 0; y <= height; y += 72) {
      context.beginPath();
      context.moveTo(0, y);
      context.lineTo(width, y);
      context.stroke();
    }
    context.restore();

    if (guardianImage && state.guardian) {
      context.save();
      context.globalAlpha = 0.88;
      drawImageCover(
        context,
        guardianImage,
        470,
        64,
        610,
        875,
        state.guardian.focusX,
        state.guardian.focusY,
      );
      context.restore();
      const guardianFade = context.createLinearGradient(420, 0, 850, 0);
      guardianFade.addColorStop(0, "#090d19");
      guardianFade.addColorStop(0.42, "rgba(9, 13, 25, 0.78)");
      guardianFade.addColorStop(1, "rgba(9, 13, 25, 0)");
      context.fillStyle = guardianFade;
      context.fillRect(390, 45, 540, 930);
      const guardianFloor = context.createLinearGradient(0, 700, 0, 990);
      guardianFloor.addColorStop(0, "rgba(8, 11, 22, 0)");
      guardianFloor.addColorStop(1, "#090d19");
      context.fillStyle = guardianFloor;
      context.fillRect(420, 690, 660, 320);
    }

    const aura = context.createRadialGradient(emblemX, emblemY, 20, emblemX, emblemY, 360);
    aura.addColorStop(0, `rgba(${theme.rgb}, 0.34)`);
    aura.addColorStop(0.45, `rgba(${theme.rgb}, 0.12)`);
    aura.addColorStop(1, `rgba(${theme.rgb}, 0)`);
    context.fillStyle = aura;
    context.fillRect(0, 55, 800, 850);

    context.textAlign = "left";
    context.fillStyle = "#f8fafc";
    context.font = "800 31px system-ui, -apple-system, sans-serif";
    context.fillText(shareCardBrand(), 82, 91);
    context.fillStyle = "#8f9ab0";
    context.font = "700 17px ui-monospace, SFMono-Regular, Menlo, monospace";
    context.fillText("MEMBER ARTIFACT SYSTEM", 82, 124);
    context.textAlign = "right";
    context.fillText(`GENESIS ${state.genesisYear}`, width - 82, 102);

    [278, 238, 198].forEach((radius, index) => {
      context.beginPath();
      context.arc(emblemX, emblemY, radius, 0, Math.PI * 2);
      context.strokeStyle = index === 0
        ? `rgba(${theme.rgb}, 0.52)`
        : "rgba(148, 163, 184, 0.18)";
      context.lineWidth = index === 0 ? 2 : 1;
      context.stroke();
    });

    for (let index = 0; index < 8; index += 1) {
      const angle = -Math.PI / 2 + index * (Math.PI / 4);
      const x = emblemX + Math.cos(angle) * 278;
      const y = emblemY + Math.sin(angle) * 278;
      const lit = index < state.orbit;
      context.beginPath();
      context.arc(x, y, lit ? 8 : 6, 0, Math.PI * 2);
      context.fillStyle = lit ? theme.a : "#172033";
      context.fill();
      context.strokeStyle = lit ? theme.a : "#64748b";
      context.lineWidth = 2;
      context.stroke();
    }

    context.save();
    context.shadowColor = `rgba(${theme.rgb}, 0.72)`;
    context.shadowBlur = 42;
    regularHexagon(context, emblemX, emblemY, 178);
    const coreGradient = context.createLinearGradient(emblemX - 150, emblemY - 170, emblemX + 150, emblemY + 170);
    coreGradient.addColorStop(0, theme.a);
    coreGradient.addColorStop(0.52, theme.b);
    coreGradient.addColorStop(1, theme.c);
    context.fillStyle = coreGradient;
    context.fill();
    context.restore();

    regularHexagon(context, emblemX, emblemY, 166);
    const coreShade = context.createLinearGradient(emblemX - 120, emblemY - 140, emblemX + 120, emblemY + 140);
    coreShade.addColorStop(0, "rgba(255,255,255,0.24)");
    coreShade.addColorStop(0.42, "rgba(10,14,28,0.18)");
    coreShade.addColorStop(1, "rgba(5,8,18,0.72)");
    context.fillStyle = coreShade;
    context.fill();
    context.strokeStyle = "rgba(255,255,255,0.36)";
    context.lineWidth = 2;
    context.stroke();

    context.textAlign = "center";
    context.fillStyle = "#ffffff";
    context.font = "900 92px system-ui, -apple-system, sans-serif";
    context.fillText("X", emblemX, emblemY + 6);
    context.font = "800 30px ui-monospace, SFMono-Regular, Menlo, monospace";
    trackedCanvasText(context, state.roman, emblemX, emblemY + 69, 5);

    context.fillStyle = theme.a;
    context.font = "750 22px ui-monospace, SFMono-Regular, Menlo, monospace";
    trackedCanvasText(context, `${theme.label} CORE`, emblemX, 838, 6);
    context.fillStyle = "#ffffff";
    context.font = "800 50px system-ui, -apple-system, sans-serif";
    context.fillText(`ORBIT ${state.roman} · ${state.name}`, emblemX, 914);
    context.fillStyle = "#aeb8cb";
    context.font = "600 25px system-ui, -apple-system, sans-serif";
    context.fillText(`${text.board} · ${text.grid(state.chessSquare)}`, emblemX, 960);

    let detailY = 1048;
    if (state.hiddenTitle) {
      const pillWidth = 600;
      const pillHeight = 110;
      roundedRectangle(context, centerX - pillWidth / 2, 1002, pillWidth, pillHeight, 24);
      context.fillStyle = `rgba(${theme.rgb}, 0.13)`;
      context.fill();
      context.strokeStyle = `rgba(${theme.rgb}, 0.55)`;
      context.lineWidth = 2;
      context.stroke();
      context.fillStyle = theme.a;
      context.font = "750 16px ui-monospace, SFMono-Regular, Menlo, monospace";
      trackedCanvasText(context, text.hiddenKicker, centerX, 1042, 3);
      context.fillStyle = "#ffffff";
      context.font = "800 34px system-ui, -apple-system, sans-serif";
      context.fillText(state.hiddenTitle, centerX, 1090);
      detailY = 1182;
    }

    context.beginPath();
    context.moveTo(238, detailY);
    context.lineTo(width - 238, detailY);
    context.strokeStyle = "rgba(148, 163, 184, 0.25)";
    context.lineWidth = 1;
    context.stroke();
    if (state.identity) {
      context.textAlign = "left";
      context.fillStyle = "#667188";
      context.font = "700 14px ui-monospace, SFMono-Regular, Menlo, monospace";
      context.fillText("OWNER", 238, detailY + 42);
      context.fillStyle = "#f8fafc";
      const ownerWidth = referralQrCanvas ? 185 : 250;
      setFittedCanvasFont(context, state.identity.nickname, ownerWidth, {
        maxSize: 29,
        minSize: 13,
        weight: 780,
        family: "system-ui, -apple-system, sans-serif",
      });
      context.fillText(state.identity.nickname, 238, detailY + 82, ownerWidth);
      context.textAlign = "right";
      context.fillStyle = "#667188";
      context.font = "700 14px ui-monospace, SFMono-Regular, Menlo, monospace";
      context.fillText("MEMBER ID", width - 238, detailY + 42);
      context.fillStyle = "#f8fafc";
      setFittedCanvasFont(context, `#${state.identity.id}`, 250, {
        maxSize: 25,
        minSize: 13,
        weight: 750,
      });
      context.fillText(`#${state.identity.id}`, width - 238, detailY + 82, 250);
    } else {
      context.fillStyle = "#8f9ab0";
      context.font = "700 18px ui-monospace, SFMono-Regular, Menlo, monospace";
      trackedCanvasText(context, "VERIFIED MEMBER ARTIFACT", centerX, detailY + 55, 4);
    }

    if (referralQrCanvas) {
      const qrBoxSize = 192;
      const qrSize = 160;
      const qrX = centerX - qrBoxSize / 2;
      const qrY = 1202;
      context.save();
      context.shadowColor = `rgba(${theme.rgb}, 0.32)`;
      context.shadowBlur = 24;
      roundedRectangle(context, qrX, qrY, qrBoxSize, qrBoxSize, 18);
      context.fillStyle = "#ffffff";
      context.fill();
      context.shadowBlur = 0;
      context.strokeStyle = `rgba(${theme.rgb}, 0.72)`;
      context.lineWidth = 3;
      context.stroke();
      context.imageSmoothingEnabled = false;
      context.drawImage(
        referralQrCanvas,
        qrX + (qrBoxSize - qrSize) / 2,
        qrY + (qrBoxSize - qrSize) / 2,
        qrSize,
        qrSize,
      );
      context.restore();
    }

    context.textAlign = "left";
    context.fillStyle = "#59657c";
    context.font = "700 13px ui-monospace, SFMono-Regular, Menlo, monospace";
    context.fillText("ISSUED BY", 82, height - 110);
    context.fillStyle = "#9aa5ba";
    setFittedCanvasFont(context, issuer || shareCardBrand(), 610);
    context.fillText(issuer || shareCardBrand(), 82, height - 78);
    context.textAlign = "right";
    context.fillStyle = "#59657c";
    context.font = "700 13px ui-monospace, SFMono-Regular, Menlo, monospace";
    context.fillText("ARTIFACT", width - 82, height - 110);
    context.fillStyle = "#9aa5ba";
    context.font = "700 18px ui-monospace, SFMono-Regular, Menlo, monospace";
    context.fillText(`${theme.label} · ${state.roman}`, width - 82, height - 78);

    return canvas;
  }

  async function downloadShareCard(state) {
    const [identity, guardianImage] = await Promise.all([
      fetchLatestIdentity(),
      loadGuardianImage(state.guardian),
      // The card carries a referral QR code. The console loads that library on
      // first use; without it the card is drawn without the code.
      window.xaiManager?.loadLazyScript?.("qrcode").catch(() => {}),
    ]);
    if (
      !identity ||
      badgeState !== state ||
      (state.identity?.id && state.identity.id !== identity.id)
    ) return false;
    const shareState = { ...state, identity };
    if (badgeState === state) badgeState.identity = identity;
    const referralQrCanvas = createReferralQrCanvas(currentReferralLink(identity));
    const canvas = createShareCard(shareState, guardianImage, referralQrCanvas);
    if (!canvas) return false;
    const filename = `xai-${state.core}-orbit-${state.roman.toLowerCase()}.png`;
    const triggerDownload = (href, revoke = false) => {
      const link = document.createElement("a");
      link.href = href;
      link.download = filename;
      link.rel = "noopener";
      document.body.appendChild(link);
      link.click();
      link.remove();
      if (revoke) window.setTimeout(() => URL.revokeObjectURL(href), 1000);
    };

    if (typeof canvas.toBlob === "function") {
      canvas.toBlob((blob) => {
        if (!blob) return;
        triggerDownload(URL.createObjectURL(blob), true);
      }, "image/png");
    } else {
      triggerDownload(canvas.toDataURL("image/png"));
    }
    return true;
  }

  function renderAccount(state) {
    const mount = document.getElementById("xaiBadgeAccount");
    if (!mount) return;
    applyTheme(mount, state);

    const progressLabel = state.next ? text.next(state.next.name) : text.max;
    const progress = state.next ? state.progress : 100;
    const progressAria = state.next
      ? text.progressAria(state.next.name, progress)
      : text.maxProgressAria;
    const shareAction = state.shareUrl
      ? `<a class="xai-badge-share-link" href="${escapeHtml(state.shareUrl)}" target="_blank" rel="noopener noreferrer">${escapeHtml(text.share)}</a>`
      : `<button type="button" class="xai-badge-share-link" data-xai-badge-download>${escapeHtml(text.download)}</button>`;
    const hiddenTitle = state.hiddenTitle
      ? `<div class="xai-badge-hidden-title"><span>${escapeHtml(text.hiddenKicker)}</span><strong>${escapeHtml(state.hiddenTitle)}</strong></div>`
      : "";
    const issuer = issuerHostname();
    const issuerMark = issuer
      ? `<div class="xai-badge-issuer" aria-label="${escapeHtml(text.issuerAria(issuer))}"><span>ISSUED BY</span><bdi dir="ltr" title="${escapeHtml(issuer)}">${escapeHtml(issuer)}</bdi></div>`
      : "";
    const owner = state.identity
      ? `<div class="xai-badge-owner" aria-label="${escapeHtml(text.ownerAria(state.identity.nickname, state.identity.id))}"><span>OWNER</span><strong title="${escapeHtml(state.identity.nickname)}">${escapeHtml(state.identity.nickname)}</strong><bdi dir="ltr">MEMBER #${escapeHtml(state.identity.id)}</bdi></div>`
      : "";
    const accountClasses = [
      "xai-badge-account",
      state.active ? "is-active" : "",
      state.energizing ? "is-energizing" : "",
      state.upgrading ? "is-upgrading" : "",
      state.guardian ? "has-guardian" : "",
    ].filter(Boolean).join(" ");

    mount.innerHTML = `
      <article class="${accountClasses}">
        <div class="xai-badge-visual-stack">
          <div class="xai-badge-visual" aria-hidden="true">
            <span class="xai-badge-halo"></span>
            <span class="xai-badge-ring"></span>
            ${orbitNodes(state)}
            <span class="xai-badge-core">
              <img src="/assets/icon.svg" alt="" />
              <strong>${state.roman}</strong>
            </span>
          </div>
          ${issuerMark}
        </div>
        <div class="xai-badge-copy">
          <span class="xai-badge-eyebrow">${escapeHtml(text.verified)} · GENESIS ${state.genesisYear}</span>
          <span class="xai-badge-overline">${state.coreTheme.label} CORE · ORBIT ${state.roman}</span>
          <h3>${escapeHtml(text.board)} · ${escapeHtml(state.name)}</h3>
          ${owner}
          ${hiddenTitle}
          <p class="xai-badge-description">${escapeHtml(text.description(state.chessSquare, state.coreTheme.label[0] + state.coreTheme.label.slice(1).toLowerCase()))}</p>
          <div class="xai-badge-progress-head">
            <span>${escapeHtml(progressLabel)}</span>
            <strong>${progress}%</strong>
          </div>
          <div class="xai-badge-progress-track" role="progressbar" aria-label="${escapeHtml(progressAria)}" aria-valuemin="0" aria-valuemax="100" aria-valuenow="${progress}">
            <span style="width:${progress}%"></span>
          </div>
          <div class="xai-badge-meta">
            <span class="xai-badge-meta-item"><i aria-hidden="true"></i>${escapeHtml(state.active ? text.active : text.archived)}</span>
            <span class="xai-badge-meta-item">${escapeHtml(text.grid(state.chessSquare))}</span>
            ${shareAction}
          </div>
        </div>
        ${guardianMarkup(state)}
      </article>`;
    mount.hidden = false;
    const guardianImage = mount.querySelector(".xai-badge-guardian img");
    if (guardianImage) {
      const removeFailedGuardian = () => {
        const account = guardianImage.closest(".xai-badge-account");
        guardianImage.closest(".xai-badge-guardian")?.remove();
        account?.classList.remove("has-guardian");
      };
      guardianImage.addEventListener("error", removeFailedGuardian, { once: true });
      if (guardianImage.complete && guardianImage.naturalWidth === 0) {
        removeFailedGuardian();
      }
    }
    mount.querySelector("[data-xai-badge-download]")?.addEventListener("click", async (event) => {
      const button = event.currentTarget;
      if (!(button instanceof HTMLButtonElement) || button.disabled) return;
      button.disabled = true;
      button.textContent = text.preparingShare;
      const downloaded = await downloadShareCard(state);
      if (downloaded) {
        if (button.isConnected) {
          button.disabled = false;
          button.textContent = text.download;
        }
        return;
      }
      button.textContent = text.identityRetry;
      window.setTimeout(() => {
        if (!button.isConnected) return;
        button.disabled = false;
        button.textContent = text.download;
      }, 1800);
    });

  }

  function renderWallet(state) {
    const mount = document.getElementById("xaiBadgeWallet");
    if (!mount) return;
    applyTheme(mount, state);

    const progress = state.next ? state.progress : 100;
    const status = state.next
      ? text.walletNext(state.next.name, progress)
      : text.walletMax;
    const progressAria = state.next
      ? text.progressAria(state.next.name, progress)
      : text.maxProgressAria;

    mount.innerHTML = `
      <div class="xai-badge-wallet${state.energizing ? " is-energizing" : ""}">
        <span class="xai-badge-wallet-core" aria-hidden="true">${state.roman}</span>
        <div class="xai-badge-wallet-copy">
          <div class="xai-badge-wallet-title-row">
            <strong class="xai-badge-wallet-title">${escapeHtml(text.walletCurrent(state.name))} · ${state.coreTheme.label} CORE</strong>
            <span class="xai-badge-wallet-percent">${progress}%</span>
          </div>
          <div class="xai-badge-progress-track" role="progressbar" aria-label="${escapeHtml(progressAria)}" aria-valuemin="0" aria-valuemax="100" aria-valuenow="${progress}">
            <span style="width:${progress}%"></span>
          </div>
          <span class="xai-badge-wallet-subtitle">${escapeHtml(status)}</span>
        </div>
        <button type="button" class="xai-badge-wallet-button">${escapeHtml(text.openBadge)}</button>
      </div>`;
    mount.hidden = false;
    mount.querySelector(".xai-badge-wallet-button")?.addEventListener("click", openAccountBadge);
  }

  function openAccountBadge() {
    const accountTabButton = document.querySelector('.tab-button[data-tab="query"]');
    if (accountTabButton instanceof HTMLElement) accountTabButton.click();
    window.setTimeout(() => {
      document.getElementById("xaiBadgeAccount")?.scrollIntoView({ behavior: "smooth", block: "start" });
    }, 120);
  }

  function render(state) {
    if (!state) {
      hideAll();
      return;
    }
    renderAccount(state);
    renderWallet(state);
    if (motionTimer) window.clearTimeout(motionTimer);
    if (state.energizing || state.upgrading) {
      motionTimer = window.setTimeout(() => {
        document.querySelector(".xai-badge-account")?.classList.remove("is-energizing", "is-upgrading");
        document.querySelector(".xai-badge-wallet")?.classList.remove("is-energizing");
        if (badgeState === state) {
          badgeState.energizing = false;
          badgeState.upgrading = false;
        }
        motionTimer = null;
      }, 1600);
    }
  }

  function hideAll() {
    if (motionTimer) window.clearTimeout(motionTimer);
    motionTimer = null;
    ["xaiBadgeAccount", "xaiBadgeWallet"].forEach((id) => {
      const mount = document.getElementById(id);
      if (!mount) return;
      mount.hidden = true;
      mount.replaceChildren();
    });
  }

  function clear() {
    badgeState = null;
    requestSequence += 1;
    if (requestController) requestController.abort();
    requestController = null;
    requestPromise = null;
    hideAll();
  }

  async function refresh(options = {}) {
    const force = options.force === true;
    const energize = options.energize === true;
    const context = getRequestContext();
    if (!context) {
      clear();
      return null;
    }

    if (requestPromise && !force) return requestPromise;
    if (requestController) requestController.abort();

    const controller = new AbortController();
    const sequence = ++requestSequence;
    requestController = controller;

    requestPromise = (async () => {
      const timeout = window.setTimeout(() => controller.abort(), API_TIMEOUT_MS);
      try {
        const response = await fetch(`${context.baseUrl}/badges/me`, {
          method: "GET",
          headers: {
            Accept: "application/json",
            Authorization: `Bearer ${context.apiKey}`,
          },
          cache: "no-store",
          credentials: "omit",
          signal: controller.signal,
        });

        if (sequence !== requestSequence) return badgeState;
        if (response.status === 404 || response.status === 204) {
          badgeState = null;
          hideAll();
          return null;
        }
        if (!response.ok) {
          badgeState = null;
          hideAll();
          return null;
        }

        const payload = await response.json();
        if (sequence !== requestSequence) return badgeState;
        const previousBadge = badgeState;
        const nextBadge = normalizeBadgePayload(payload);
        if (nextBadge) {
          const upgraded = previousBadge && (
            nextBadge.orbit > previousBadge.orbit ||
            CORE_RANKS[nextBadge.core] > CORE_RANKS[previousBadge.core] ||
            (!previousBadge.hiddenTitle && Boolean(nextBadge.hiddenTitle))
          );
          nextBadge.identity = requestedUserIdentity() || previousBadge?.identity || null;
          nextBadge.energizing = energize;
          nextBadge.upgrading = Boolean(upgraded || (energize && !previousBadge));
        }
        badgeState = nextBadge;
        render(badgeState);
        return badgeState;
      } catch (error) {
        if (sequence === requestSequence) {
          badgeState = null;
          hideAll();
        }
        if (error?.name !== "AbortError") {
          console.warn("Member badge is temporarily unavailable.");
        }
        return null;
      } finally {
        window.clearTimeout(timeout);
        if (sequence === requestSequence) {
          requestController = null;
          requestPromise = null;
        }
      }
    })();

    return requestPromise;
  }

  function init() {
    document.addEventListener("xai:authenticated", () => void refresh());
    document.addEventListener("xai:user-refreshed", () => {
      const identity = requestedUserIdentity();
      if (!badgeState || !identity) return;
      badgeState.identity = identity;
      renderAccount(badgeState);
    });
    document.addEventListener("xai:badge-refresh", (event) => {
      const detail = event?.detail && typeof event.detail === "object" ? event.detail : {};
      void refresh({
        force: true,
        energize: detail.reason === "fulfillment" && detail.badgeEligible === true,
      });
    });
    document.addEventListener("xai:logout", clear);
    window.XAIBadge = Object.freeze({
      refresh,
      clear,
      downloadShareCard: () => badgeState ? downloadShareCard(badgeState) : false,
    });
    void refresh();
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init, { once: true });
  } else {
    init();
  }
})();
