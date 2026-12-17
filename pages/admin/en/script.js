const ADMIN_USER_BALANCE_CACHE_TTL_MS = 60 * 1000;
const REVENUE_USER_RANKING_LIMIT = 100;
const REVENUE_TODAY_ORDERS_LIMIT = 100;
const ADMIN_REFUND_LOOKUP_TIMEOUT_MS = 15 * 1000;
const REVENUE_TIMEZONE_OFFSET_MINUTES = 480;

class XAIAdminManager {
  constructor() {
    this.currentApiKey = null;
    this.currentUser = null;
    this.currentTab = "api"; // Initially active tab (data-tab="api" has "active" in index.html)
    this.currentUserStatusPromise = null;
    this.currentUserStatusRequestSeq = 0;
    this.editKeyModalRequestSeq = 0;
    this.lastBalanceUpdate = 0;
    this.referralEnabled = this.isReferralFeatureEnabled();
    this.logsData = null;
    this.initialConfigValues = {}; // Track initial config values
    this.configLoadSuccess = false; // Track if config was loaded successfully
    this.providerLevelLookup = this.createEmptyProviderLevelLookup();
    this.addProviderFormRef = null;
    this.addProviderLevelAutofillHandler = null;
    this.xpayBaseUrl = null;
    this.hasXPayConfig = false;
    this.isRootUser = false;
    this.providerRefreshTimer = null;
    this.providerRefreshInFlight = false;
    this.providerRefreshIntervalMs = 30000;
    this.globalStickyScheduler = false;
    this.stickyLevels = new Set();
    this.stickyConfigReady = false;
    this.lastProviderKeys = [];
    this.providerLevelGroups = [];
    this.providerKeyCounts = new Map();
    this.expandedProviderLevels = new Set();
    this.revenueTrendChart = null;
    this.revenueKindChart = null;
    this.revenuePayMethodChart = null;
    this.revenueStatsData = null;
    this.revenueTrendMetric = "net";
    this.revenueCurrentRange = this.getDefaultRevenueRange();
    this.revenueHasLoaded = false;
    this.revenueTenantOptionsLoaded = false;
    this.catalogTenantOptionsLoaded = false;
    this.invoiceTenantOptionsLoaded = false;
    this.adminRefundOrder = null;
    this.adminRefundLookupSeq = 0;
    this.adminRefundLookupButtonSeq = 0;
    this.adminRefundLookupInFlight = false;
    this.adminRefundUserOrders = [];
    this.adminRefundUserOrdersNextCursor = null;
    this.adminRefundUserOrdersUserId = "";
    this.adminRefundPreviewFeeBps = 1500;
    this.adminRefundPollTimer = null;
    this.adminRefundPollUntil = 0;
    this.adminRefundPollIntervalMs = 30 * 1000;
    this.groupBuyGroups = [];
    this.invoiceRequestCopyTexts = new Map();
    this.servicePendingCountRequestSeq = 0;
    this.invoicePendingCountRequestSeq = 0;
    this.groupBuyLaunchCountRequestSeq = 0;

    this.apiConfig = {
      baseUrl: "",
      manageUrl: "",
      endpoints: {
        status: "/dashboard/status",
        signup: "/x-sign",
        // Config management (PRICING is also managed via /x-config)
        config: "/x-config",
        pricing: "/x-pricing",
        keys: "/x-keys",
        news: "/x-news",
        logs: "/dashboard/logs",
      },
    };

    this.providerPresets = [
      {
        id: "openai",
        name: "OpenAI",
        provider: "https://api.openai.com",
        label: "OpenAI · https://api.openai.com",
        secretPlaceholder: "sk-... (OpenAI API Key)",
        hint: "Ideal for OpenAI official API. Secret key should start with sk-.",
        match: (value) => value.includes("api.openai.com"),
      },
      {
        id: "command-code",
        name: "Command Code",
        provider: "https://api.commandcode.ai",
        label: "Command Code · https://api.commandcode.ai",
        secretPlaceholder: "CMD_API_KEY",
        hint: "Use the Command Code Provider API. We recommend https://api.commandcode.ai; the official /provider/v1 base is normalized automatically.",
        match: (value) => value.includes("api.commandcode.ai"),
      },
      {
        id: "anthropic",
        name: "Claude",
        provider: "https://api.anthropic.com",
        label: "Claude · https://api.anthropic.com",
        secretPlaceholder: "sk-ant-... (Claude API Key)",
        hint: "Use Anthropic's official Claude API. Secret key usually starts with sk-ant-.",
        match: (value) => value.includes("api.anthropic.com"),
      },
      {
        id: "cloudflare-gateway",
        name: "Cloudflare AI Gateway",
        provider:
          "https://gateway.ai.cloudflare.com/v1/ACCOUNT_ID/GATEWAY_ID/custom-aws/claude/aws",
        label: "Cloudflare AI Gateway · https://gateway.ai.cloudflare.com",
        secretPlaceholder: "Cloudflare AI Gateway Token",
        hint: "Use full Gateway path in Provider. SecretKey is the Cloudflare AI Gateway Token; we will set cf-aig-authorization automatically.",
        match: (value) => value.includes("gateway.ai.cloudflare.com"),
      },
      {
        id: "gemini",
        name: "Google Gemini",
        provider: "https://generativelanguage.googleapis.com",
        label: "Google Gemini · https://generativelanguage.googleapis.com",
        hint: "Use for Google Gemini API with API Key authentication.",
        match: (value) => value.includes("generativelanguage.googleapis.com"),
      },
      {
        id: "gemini-api",
        name: "Gemini API",
        provider: "https://aiplatform.googleapis.com",
        label: "Gemini API · https://aiplatform.googleapis.com",
        hint: "Use for Google Gemini API Platform with API Key authentication.",
        match: (value) => value.includes("aiplatform.googleapis.com") && !value.includes("locations"),
      },
      {
        id: "xai",
        name: "xAI (Grok)",
        provider: "https://api.x.ai",
        label: "xAI (Grok) · https://api.x.ai",
        hint: "Use for xAI's Grok series models.",
        match: (value) => value.includes("api.x.ai"),
      },
      {
        id: "perplexity",
        name: "Perplexity",
        provider: "https://api.perplexity.ai",
        label: "Perplexity · https://api.perplexity.ai",
        hint: "Use for Perplexity Sonar. Make sure API access is enabled for the account.",
        match: (value) => value.includes("api.perplexity.ai"),
      },
      {
        id: "mistral",
        name: "Mistral",
        provider: "https://api.mistral.ai",
        label: "Mistral · https://api.mistral.ai",
        hint: "Use for Mistral official API covering mistral and codestral models.",
        match: (value) => value.includes("api.mistral.ai"),
      },
      {
        id: "deepseek",
        name: "DeepSeek",
        provider: "https://api.deepseek.com",
        label: "DeepSeek · https://api.deepseek.com",
        hint: "Use for DeepSeek models. Keys typically start with sk-.",
        match: (value) => value.includes("api.deepseek.com"),
      },
      {
        id: "fireworks",
        name: "Fireworks AI",
        provider: "https://api.fireworks.ai",
        label: "Fireworks AI · https://api.fireworks.ai",
        hint: "Use for Fireworks AI inference endpoints. The system will adapt inference paths automatically.",
        match: (value) => value.includes("api.fireworks.ai"),
      },
      {
        id: "cohere",
        name: "Cohere",
        provider: "https://api.cohere.ai",
        label: "Cohere · https://api.cohere.ai",
        hint: "Use for Cohere Command, Embed, and Rerank APIs.",
        match: (value) => value.includes("api.cohere.ai"),
      },
      {
        id: "moonshot",
        name: "Moonshot (Kimi)",
        provider: "https://api.moonshot.cn",
        label: "Moonshot (Kimi) · https://api.moonshot.cn",
        hint: "Use for Moonshot Kimi. Ensure connectivity from Mainland China if required.",
        match: (value) => value.includes("api.moonshot.cn"),
      },
      {
        id: "kimi-for-coding",
        name: "Kimi-For-Coding",
        provider: "https://api.kimi.com/coding/",
        label: "Kimi-For-Coding · https://api.kimi.com/coding/",
        secretPlaceholder: "Kimi API Key",
        hint: "Use for Kimi member plan's coding-focused premium feature for development scenarios.",
        match: (value) => value.includes("api.kimi.com/coding"),
      },
      {
        id: "openrouter",
        name: "OpenRouter",
        provider: "https://openrouter.ai/api",
        label: "OpenRouter · https://openrouter.ai",
        hint: "Use for the OpenRouter aggregator. Secret key usually starts with or-.",
        match: (value) => value.includes("openrouter.ai"),
      },
      {
        id: "xairouter",
        name: "XAI Router",
        provider: "https://api.xairouter.com",
        label: "XAI Router · https://api.xairouter.com",
        secretPlaceholder: "sk-... (XAI Router API Key)",
        hint: "Use for the XAI Router aggregator. Provider should use the unified API base URL and supports official OpenAI / Anthropic paths. For gpt-live-1.1 voice, add a separate key with the OpenAI Live-compatible upstream type in the gpt-live-1.1 level.",
        match: (value) => value.includes("api.xairouter.com"),
      },
      {
        id: "azure",
        name: "Azure OpenAI",
        provider: "https://your-resource.openai.azure.com",
        label: "Azure OpenAI · https://{resource}.openai.azure.com",
        providerType: "azure",
        secretPlaceholder: "Azure API Key",
        hint: "Replace the Provider with your Azure resource domain and fill deployment/API version mappings below.",
        match: (value) => value.includes(".openai.azure.com"),
      },
      {
        id: "vertex",
        name: "Google Vertex AI",
        provider: "https://aiplatform.googleapis.com",
        label: "Google Vertex AI · aiplatform.googleapis.com",
        providerType: "vertex",
        hint: "Provide your Vertex base URL and complete the service account configuration below.",
        match: (value) => value.includes("aiplatform.googleapis.com"),
      },
      {
        id: "ark",
        name: "Ark Code",
        provider: "https://ark.cn-beijing.volces.com",
        label: "Ark Code · https://ark.cn-beijing.volces.com",
        secretPlaceholder: "Volcengine API Key",
        hint: "Use for ByteDance Volcengine's coding assistant models. Requires Volcengine API Key.",
        match: (value) => value.includes("ark.cn-beijing.volces.com"),
      },
      {
        id: "siliconflow",
        name: "SiliconFlow",
        provider: "https://api.siliconflow.cn",
        label: "SiliconFlow · https://api.siliconflow.cn",
        hint: "Use for SiliconFlow API supporting various open-source models.",
        match: (value) => value.includes("siliconflow.cn"),
      },
      {
        id: "qwen",
        name: "Qwen",
        provider: "https://dashscope.aliyuncs.com",
        label: "Qwen Native · https://dashscope.aliyuncs.com",
        hint: "Use for Alibaba Cloud Qwen models via DashScope native API mode.",
        match: (value) => value === "https://dashscope.aliyuncs.com",
      },
      {
        id: "aliyun-coding-plan",
        name: "Alibaba Cloud Coding Plan",
        provider: "https://coding.dashscope.aliyuncs.com",
        label:
          "Alibaba Cloud Coding Plan · https://coding.dashscope.aliyuncs.com",
        secretPlaceholder: "sk-sp-... (Coding Plan API Key)",
        hint: "Use for Alibaba Cloud Coding Plan. Keep Provider as https://coding.dashscope.aliyuncs.com.",
        match: (value) => value.includes("coding.dashscope.aliyuncs.com"),
      },
      {
        id: "tencent-coding-plan",
        name: "Tencent Cloud Coding Plan",
        provider: "https://api.lkeap.cloud.tencent.com",
        label:
          "Tencent Cloud Coding Plan · https://api.lkeap.cloud.tencent.com",
        secretPlaceholder: "sk-sp-... (Coding Plan API Key)",
        hint: "Use for Tencent Cloud Coding Plan. Keep Provider as https://api.lkeap.cloud.tencent.com.",
        match: (value) => value.includes("api.lkeap.cloud.tencent.com"),
      },
      {
        id: "groq",
        name: "Groq",
        provider: "https://api.groq.com",
        label: "Groq · https://api.groq.com",
        hint: "Use for Groq's ultra-fast inference engine, supporting Llama, Mixtral and more.",
        match: (value) => value.includes("api.groq.com"),
      },
      {
        id: "cerebras",
        name: "Cerebras",
        provider: "https://api.cerebras.ai",
        label: "Cerebras · https://api.cerebras.ai",
        hint: "Use for Cerebras high-performance inference platform.",
        match: (value) => value.includes("api.cerebras.ai"),
      },
      {
        id: "deepinfra",
        name: "DeepInfra",
        provider: "https://api.deepinfra.com",
        label: "DeepInfra · https://api.deepinfra.com",
        hint: "Use for DeepInfra's open-source model hosting service.",
        match: (value) => value.includes("api.deepinfra.com"),
      },
      {
        id: "minimax",
        name: "MiniMax",
        provider: "https://api.minimax.io",
        label: "MiniMax · https://api.minimax.io",
        secretPlaceholder: "MiniMax API Key",
        hint: "Use for MiniMax Text Anthropic API. For international users, use https://api.minimax.io/anthropic; for users in China, use https://api.minimaxi.com/anthropic. Supply a MiniMax console API key and include anthropic-version=bedrock-2023-05-31 in requests.",
        match: (value) =>
          value.includes("api.minimaxi.com") ||
          value.includes("api.minimax.io"),
      },
      {
        id: "glm",
        name: "Zhipu GLM",
        provider: "https://open.bigmodel.cn",
        label: "Zhipu GLM · https://open.bigmodel.cn",
        hint: "Use for Zhipu AI's ChatGLM series models.",
        match: (value) => value.includes("open.bigmodel.cn"),
      },
      {
        id: "qianfan",
        name: "Baidu Qianfan",
        provider: "https://qianfan.baidubce.com",
        label: "Baidu Qianfan · https://qianfan.baidubce.com",
        hint: "Use for Baidu Qianfan large model platform.",
        match: (value) => value.includes("qianfan.baidubce.com"),
      },
      {
        id: "github",
        name: "GitHub Models",
        provider: "https://models.github.ai",
        label: "GitHub Models · https://models.github.ai",
        hint: "Use for GitHub's model service (hosted by Microsoft).",
        match: (value) => value.includes("models.github.ai"),
      },
      {
        id: "huawei",
        name: "Huawei Pangu",
        provider: "https://api.modelarts-maas.com",
        label: "Huawei Pangu · https://api.modelarts-maas.com",
        hint: "Use for Huawei Cloud ModelArts Pangu large models.",
        match: (value) => value.includes("api.modelarts-maas.com"),
      },
      {
        id: "longcat",
        name: "LongCat API",
        provider: "https://api.longcat.chat",
        label: "LongCat API · https://api.longcat.chat",
        hint: "Use for LongCat API Platform, compatible with OpenAI/Anthropic formats. Supports LongCat-Flash-Chat and LongCat-Flash-Thinking models.",
        match: (value) => value.includes("api.longcat.chat"),
      },
    ];

    this.init();
  }

  async init() {
    this.setupAPIConfig();
    this.setupXPayBase();
    this.applyReferralFeatureVisibility();
    let quickCheckResult = "not-logged-in";
    try {
      quickCheckResult = await this.quickAuthCheck();
    } catch (error) {
      console.error(error);
    }

    if (quickCheckResult === "logged-in") {
      this.showMainApp();
      this.removeLoader();
      this.completeInitialization();
    } else if (quickCheckResult === "not-logged-in") {
      this.showLoginPage();
      this.removeLoader();
      this.completeInitialization();
    } else {
      this.completeInitialization();
    }
  }

  getReferralRewardRate() {
    const raw = window.RUNTIME_CONFIG?.XAI_REFERRAL_REWARD_RATE;
    if (raw === undefined || raw === null || String(raw).trim() === "") {
      return 0.05;
    }
    const rate = Number(raw);
    if (!Number.isFinite(rate)) {
      return 0.05;
    }
    return Math.min(Math.max(rate, 0), 1);
  }

  formatReferralRewardPercent() {
    const percent = Math.round(this.getReferralRewardRate() * 10000) / 100;
    return `${Number.isInteger(percent) ? percent.toFixed(0) : String(percent)}%`;
  }

  isReferralFeatureEnabled() {
    return this.getReferralRewardRate() > 0;
  }

  getReferralCodeFromLocation() {
    try {
      const params = new URLSearchParams(window.location.search);
      return String(params.get("ref") || params.get("referral_code") || "").trim();
    } catch {
      return "";
    }
  }

  prefillSignupReferralCode() {
    if (!this.referralEnabled) return;
    const input = document.getElementById("signupReferralCode");
    if (!input || input.value.trim()) return;
    const referralCode = this.getReferralCodeFromLocation();
    if (referralCode) {
      input.value = referralCode;
    }
  }

  applyReferralFeatureVisibility() {
    this.referralEnabled = this.isReferralFeatureEnabled();
    document.querySelectorAll("[data-referral-reward-percent]").forEach((element) => {
      element.textContent = this.formatReferralRewardPercent();
    });
    document.querySelectorAll("[data-referral-feature]").forEach((element) => {
      element.classList.toggle("hidden", !this.referralEnabled);
    });
    if (this.referralEnabled) {
      this.prefillSignupReferralCode();
    }
  }

  ensureProtocol(url) {
    const protocol = window.location.protocol;
    return url.startsWith("http") ? url : `${protocol}//${url}`;
  }

  getMainDomain(requireAtLeastTwo = false) {
    const domainParts = window.location.hostname.split(".");
    if (requireAtLeastTwo && domainParts.length < 2) {
      return null;
    }
    return domainParts.slice(-2).join(".");
  }

  setupXPayBase() {
    const runtimeXPay = window.RUNTIME_CONFIG && window.RUNTIME_CONFIG.XPAY_API;
    this.hasXPayConfig = false;
    this.xpayBaseUrl = null;

    if (runtimeXPay) {
      const normalized = this.normalizeXPayTenantBaseUrl(runtimeXPay);
      if (normalized) {
        this.hasXPayConfig = true;
        this.xpayBaseUrl = normalized;
      } else {
        console.warn("XPAY_API must include /t/{tenant_code}; legacy xpay root URLs are no longer supported.");
      }
    }

    this.toggleXPaySections();
  }

  normalizeXPayTenantBaseUrl(value) {
    const raw = String(value || "").trim();
    if (!raw) return "";
    const normalized = this.ensureProtocol(raw).replace(/\/+$/, "");
    return /\/t\/[^/?#]+(?:$|[/?#])/.test(normalized) ? normalized : "";
  }

  setupAPIConfig() {
    const runtimeBaseUrl =
      window.RUNTIME_CONFIG && window.RUNTIME_CONFIG.XAI_API;
    const runtimeManageUrl =
      window.RUNTIME_CONFIG && window.RUNTIME_CONFIG.XAI_MANAGE;
    const protocol = window.location.protocol;
    const mainDomain = this.getMainDomain();

    if (runtimeBaseUrl) {
      this.apiConfig.baseUrl = this.ensureProtocol(runtimeBaseUrl);
    } else {
      this.apiConfig.baseUrl = `${protocol}//api.${mainDomain}`;
    }

    // Set manage URL
    if (runtimeManageUrl) {
      this.apiConfig.manageUrl = this.ensureProtocol(runtimeManageUrl);
    } else {
      // Default to manage subdomain
      this.apiConfig.manageUrl = `${protocol}//manage.${mainDomain}`;
    }
    this.updateDOMApiLinks();
    this.setupManageLink();
  }

  setupManageLink() {
    const manageLink = document.getElementById("manageUsersLink");
    if (manageLink && this.apiConfig.manageUrl) {
      manageLink.style.display = "block";
      manageLink.onclick = () => {
        window.open(this.apiConfig.manageUrl, "_blank", "noopener,noreferrer");
      };
    }
  }

  isYPayTenantMode() {
    return !!this.getYPayTenantCode();
  }

  getYPayTenantCode() {
    const match = String(this.xpayBaseUrl || "").match(/\/t\/([^/?#]+)/);
    return match ? decodeURIComponent(match[1]) : "";
  }

  isOfficialYPayTenantMode() {
    return this.isYPayTenantMode() && this.getYPayTenantCode() === "official";
  }

  async loadRevenueTenantOptions({ force = false } = {}) {
    const field = document.getElementById("revenueTenantField");
    const select = document.getElementById("revenueTenantScope");
    if (!field || !select) return;

    if (!this.hasXPayConfig || !this.currentApiKey || !this.isRootUser) {
      field.classList.add("hidden");
      return;
    }

    if (!this.isOfficialYPayTenantMode()) {
      field.classList.add("hidden");
      select.value = this.getYPayTenantCode() || "";
      return;
    }

    field.classList.remove("hidden");
    if (this.revenueTenantOptionsLoaded && !force) return;

    try {
      const res = await fetch(`${this.xpayBaseUrl}/admin/tenants`, {
        headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
        cache: "no-store",
      });
      if (!res.ok) throw new Error(`Failed to load tenants (${res.status})`);
      const data = await res.json();
      const tenants = Array.isArray(data.tenants) ? data.tenants : [];
      const currentValue = select.value || this.getYPayTenantCode() || "official";
      select.innerHTML = `
        <option value="all">All Stores</option>
        ${tenants
          .filter((tenant) => tenant && tenant.code)
          .map(
            (tenant) =>
              `<option value="${this.escapeHTML(tenant.code)}">${this.escapeHTML(tenant.name || tenant.code)}</option>`,
          )
          .join("")}
      `;
      select.value = [...select.options].some((option) => option.value === currentValue)
        ? currentValue
        : this.getYPayTenantCode() || "official";
      this.revenueTenantOptionsLoaded = true;
    } catch (error) {
      this.showNotification(error.message || "Failed to load tenants", "warning");
    }
  }

  async loadCatalogTenantOptions({ force = false } = {}) {
    const section = document.getElementById("catalogTenantSection");
    const select = document.getElementById("catalogTenantScope");
    const hint = document.getElementById("catalogTenantHint");
    if (!section || !select) return;

    if (!this.hasXPayConfig || !this.currentApiKey || !this.isRootUser || !this.isOfficialYPayTenantMode()) {
      section.classList.add("hidden");
      select.value = "shared";
      this.catalogTenantOptionsLoaded = false;
      return;
    }

    section.classList.remove("hidden");
    if (this.catalogTenantOptionsLoaded && !force) return;

    try {
      const res = await fetch(`${this.xpayBaseUrl}/admin/tenants`, {
        headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
        cache: "no-store",
      });
      if (!res.ok) throw new Error(`Failed to load tenants (${res.status})`);
      const data = await res.json();
      const tenants = Array.isArray(data.tenants) ? data.tenants : [];
      const dedicatedTenants = tenants.filter(
        (tenant) => tenant && tenant.code && tenant.catalog_mode === "dedicated",
      );
      const currentValue = select.value || "shared";
      select.innerHTML = `
        <option value="shared">Shared Catalog</option>
        ${dedicatedTenants
          .map(
            (tenant) =>
              `<option value="${this.escapeHTML(tenant.code)}">${this.escapeHTML(tenant.name || tenant.code)} / ${this.escapeHTML(tenant.code)} (Dedicated)</option>`,
          )
          .join("")}
      `;
      select.value = [...select.options].some((option) => option.value === currentValue)
        ? currentValue
        : "shared";
      if (hint) {
        hint.textContent = dedicatedTenants.length
          ? `${dedicatedTenants.length} dedicated tenant catalog(s) can be edited here. Shared-mode tenants use the shared catalog.`
          : "No dedicated tenant catalogs yet; tenants with catalog.mode=dedicated in tenants.json will appear here.";
      }
      this.catalogTenantOptionsLoaded = true;
    } catch (error) {
      this.showNotification(error.message || "Failed to load catalog tenants", "warning");
    }
  }

  async loadInvoiceTenantOptions({ force = false } = {}) {
    const field = document.getElementById("invoiceTenantField");
    const select = document.getElementById("invoiceTenantScope");
    if (!field || !select) return;

    if (!this.hasXPayConfig || !this.currentApiKey || !this.isRootUser || !this.isOfficialYPayTenantMode()) {
      field.classList.add("hidden");
      select.value = "all";
      this.invoiceTenantOptionsLoaded = false;
      return;
    }

    field.classList.remove("hidden");
    if (this.invoiceTenantOptionsLoaded && !force) return;

    try {
      const res = await fetch(`${this.xpayBaseUrl}/admin/tenants`, {
        headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
        cache: "no-store",
      });
      if (!res.ok) throw new Error(`Tenant list failed (${res.status})`);
      const data = await res.json();
      const tenants = Array.isArray(data.tenants) ? data.tenants : [];
      const currentValue = select.value || "all";
      select.innerHTML = `
        <option value="all">All stores</option>
        ${tenants
          .filter((tenant) => tenant && tenant.code)
          .map(
            (tenant) =>
              `<option value="${this.escapeHTML(tenant.code)}">${this.escapeHTML(tenant.name || tenant.code)}</option>`,
          )
          .join("")}
      `;
      select.value = [...select.options].some((option) => option.value === currentValue)
        ? currentValue
        : "all";
      this.invoiceTenantOptionsLoaded = true;
    } catch (error) {
      this.showNotification(error.message || "Failed to load invoice store list", "warning");
    }
  }

  applyCatalogTenantParam(params) {
    const tenantScope = document.getElementById("catalogTenantScope")?.value || "";
    if (this.isOfficialYPayTenantMode() && tenantScope) {
      params.set("tenant", tenantScope);
    }
  }

  applyInvoiceTenantParam(params) {
    if (!this.isOfficialYPayTenantMode()) return;
    params.set("tenant", document.getElementById("invoiceTenantScope")?.value || "all");
  }

  buildXPayUrl(path, params = {}) {
    const url = new URL(`${this.xpayBaseUrl}${path}`);
    Object.entries(params).forEach(([key, value]) => {
      if (value !== undefined && value !== null && value !== "") {
        url.searchParams.set(key, String(value));
      }
    });
    return url;
  }

  toggleXPaySections() {
    const hasRevenueAccess = this.hasXPayConfig && this.isRootUser;
    const visibleSectionIds = [
      "catalogTenantSection",
      "subscriptionSection",
      "paygSection",
      "addonSection",
      "serviceSection",
      "serviceOrdersSection",
      "invoiceRequestsSection",
      "groupBuySection",
      "refundOpsSection",
      "revenueSection",
    ];

    [
      "catalogTenantSection",
      "subscriptionSection",
      "paygSection",
      "addonSection",
      "serviceSection",
      "serviceOrdersSection",
      "invoiceRequestsSection",
      "groupBuySection",
      "refundOpsSection",
      "revenueSection",
    ].forEach((id) => {
      const section = document.getElementById(id);
      if (!section) return;
      if (hasRevenueAccess && visibleSectionIds.includes(id)) {
        section.classList.remove("hidden");
      } else {
        section.classList.add("hidden");
      }
    });

    const revenueTabButton = document.getElementById("revenueTabButton");
    if (revenueTabButton) {
      revenueTabButton.classList.toggle("hidden", !hasRevenueAccess);
    }
    if (!hasRevenueAccess && document.getElementById("revenueTab")?.classList.contains("hidden") === false) {
      this.switchTab("api");
    }
    this.toggleRootOnlyConfigSections();
    void this.loadRevenueTenantOptions();
    void this.loadCatalogTenantOptions();
    void this.loadInvoiceTenantOptions();
    if (!hasRevenueAccess) {
      this.servicePendingCountRequestSeq += 1;
      this.invoicePendingCountRequestSeq += 1;
      this.groupBuyLaunchCountRequestSeq += 1;
      this.setServicePendingBadge(null);
      this.setInvoicePendingBadge(null);
      this.setGroupBuyLaunchBadge(null);
    } else if (this.currentTab === "config") {
      // The badges sit in the config tab. This runs on every balance refresh,
      // and the other tabs do not need the three list queries behind them.
      void this.loadServicePendingCount();
      void this.loadInvoicePendingCount();
      void this.loadGroupBuyLaunchCount();
    }
  }

  toggleRootOnlyConfigSections() {
    document.querySelectorAll("[data-root-only-config]").forEach((section) => {
      const visible = this.isRootUser;
      section.classList.toggle("hidden", !visible);
      section.querySelectorAll("input, textarea, select, button").forEach((field) => {
        field.disabled = !visible;
      });
    });
  }

  updateDOMApiLinks() {
    const { baseUrl } = this.apiConfig;
    const apiV1Url = `${baseUrl}/v1`;
    document.querySelectorAll(".api-base-url").forEach((el) => {
      el.textContent = apiV1Url;
    });
    document.querySelectorAll(".api-base-url-anthropic").forEach((el) => {
      el.textContent = baseUrl;
    });
  }

  getApiUrl(endpoint) {
    return `${this.apiConfig.baseUrl}${this.apiConfig.endpoints[endpoint] || endpoint}`;
  }

  // ===== Unified formatting functions =====
  // Format JSON to compact format
  formatJSON(value) {
    if (!value || !value.trim()) return "";
    try {
      const parsed = JSON.parse(value);
      return JSON.stringify(parsed); // Compact format, no newlines or extra spaces
    } catch {
      throw new Error("Invalid JSON format");
    }
  }

  formatModelLimits(value) {
    if (!value) return "";
    if (typeof value === "string") return value;
    if (typeof value !== "object") return "";
    if (Object.keys(value).length === 0) return "";
    return JSON.stringify(value, null, 2);
  }

  formatModelLimitsInput(value) {
    if (!value || !value.trim()) return "";
    const trimmed = value.trim();
    if (trimmed === "*" || trimmed === "=" || trimmed.startsWith("-")) {
      return trimmed;
    }
    return this.formatJSON(trimmed);
  }

  // Format Key=Value configuration
  formatKeyValue(value) {
    if (!value || !value.trim()) return "";
    // Normalize: remove extra spaces, use comma as separator
    return value
      .split(/[,;，]+/)
      .map(pair => {
        const parts = pair.split('=');
        if (parts.length !== 2) return null;
        const k = parts[0].trim();
        const v = parts[1].trim();
        return k && v ? `${k}=${v}` : null;
      })
      .filter(Boolean)
      .join(',');
  }

  // Format comma-separated list
  formatCommaSeparated(value) {
    if (!value || !value.trim()) return "";
    return value
      .split(/[,;，\s]+/)
      .map(s => s.trim())
      .filter(Boolean)
      .join(',');
  }

  formatStickyLevelsInput(value) {
    if (!value || !value.trim()) return "";
    const trimmed = value.trim();
    if (trimmed === "*" || trimmed === "=") {
      return "";
    }

    const levels = new Set();
    const invalidTokens = [];
    trimmed
      .split(/[,;，\s]+/)
      .map((token) => token.trim())
      .filter(Boolean)
      .forEach((token) => {
        if (!/^-?\d+$/.test(token)) {
          invalidTokens.push(token);
          return;
        }
        const level = Number.parseInt(token, 10);
        if (Number.isNaN(level) || level < 0) {
          invalidTokens.push(token);
          return;
        }
        levels.add(level);
      });

    if (invalidTokens.length > 0) {
      throw new Error(`STICKY_LEVELS contains invalid levels: ${invalidTokens.join(", ")}`);
    }

    return Array.from(levels).sort((a, b) => a - b).join(",");
  }

  parseStickyLevels(value) {
    const levels = new Set();
    if (value === null || value === undefined) return levels;

    const pushLevel = (candidate) => {
      const level = Number.parseInt(String(candidate).trim(), 10);
      if (Number.isNaN(level) || level < 0) return;
      levels.add(level);
    };

    if (typeof value === "string") {
      value
        .split(/[,;，\s]+/)
        .map((token) => token.trim())
        .filter(Boolean)
        .forEach(pushLevel);
      return levels;
    }

    if (Array.isArray(value)) {
      value.forEach(pushLevel);
      return levels;
    }

    if (typeof value === "object") {
      Object.keys(value).forEach(pushLevel);
    }
    return levels;
  }

  formatStickyLevelsDisplay(value) {
    return Array.from(this.parseStickyLevels(value))
      .sort((a, b) => a - b)
      .join(",");
  }

  updateStickyLevelsVisibility(form) {
    if (!form) return;
    const group = form.querySelector("[data-sticky-levels-group]");
    const field = form.elements["STICKY_LEVELS"];
    if (!group || !field) return;

    const shouldHide = this.globalStickyScheduler === true;
    group.classList.toggle("hidden", shouldHide);
    field.disabled = shouldHide;
  }

  applyStickySchedulingSettings(configs, options = {}) {
    const { refreshProviderList = false } = options;
    const schedulerFlag = configs ? configs.STICKY_SCHEDULER : false;
    this.globalStickyScheduler = schedulerFlag === true || schedulerFlag === "true";
    this.stickyLevels = this.parseStickyLevels(configs ? configs.STICKY_LEVELS : "");
    this.stickyConfigReady = true;

    const form = document.getElementById("configForm");
    if (form) {
      this.updateStickyLevelsVisibility(form);
    }

    if (refreshProviderList && Array.isArray(this.lastProviderKeys) && this.lastProviderKeys.length > 0) {
      this.updateProviderList(this.lastProviderKeys);
    }
  }

  isStickyLevel(level) {
    const normalized = Number.parseInt(level, 10);
    if (Number.isNaN(normalized)) return false;
    if (this.globalStickyScheduler) return true;
    return this.stickyLevels.has(normalized);
  }

  isProviderKeyActive(key) {
    return key && key.Status === true && key.Sleeping !== true;
  }

  formatPricingJson(value) {
    if (value === undefined || value === null || value === "") return "";
    try {
      const parsed = typeof value === "string" ? JSON.parse(value) : value;
      return JSON.stringify(parsed, null, 2);
    } catch {
      return typeof value === "string" ? value : "";
    }
  }

  getPricingCategoryKeys() {
    return [
      "ChatPricing",
      "ImgPricing",
      "VideoPricing",
      "AudioPricing",
      "RerankPricing",
      "CallPricing",
      "FineTuningPricing",
    ];
  }

  isValidPricingCategory(category) {
    return this.getPricingCategoryKeys().includes(category);
  }

  getPricingModelTemplate(category) {
    const templates = {
      ChatPricing: { InputText: 2.5, CachedText: 0.25, OutputText: 15, Rates: 1 },
      FineTuningPricing: { InputText: 3.75, CachedText: 1.875, OutputText: 15, Rates: 1 },
      ImgPricing: { InputImage: 0, Call: 0.2, Rates: 1, Sizes: {} },
      VideoPricing: { InputImage: 0, Call: 0, Rates: 1, Resolutions: { "480p": 0.05 } },
      AudioPricing: { Input: 3, Call: 0, Rates: 1 },
      RerankPricing: { Input: 0.5, InputText: 0.5, Call: 0, Rates: 1 },
      CallPricing: { Call: 0.002, Rates: 1 },
    };
    const template = templates[category] || templates.ChatPricing;
    return JSON.parse(JSON.stringify(template));
  }

  updatePricingModelPlaceholder() {
    const category = document.getElementById("pricingModelCategory")?.value || "ChatPricing";
    const textarea = document.getElementById("pricingModelJSON");
    if (!textarea) return;
    textarea.placeholder = JSON.stringify(this.getPricingModelTemplate(category), null, 2);
  }

  setPricingModelHint(message, tone = "") {
    const hint = document.getElementById("pricingModelHint");
    if (!hint) return;
    hint.classList.remove(
      "pricing-model-hint--success",
      "pricing-model-hint--warning",
      "pricing-model-hint--error",
    );
    if (tone) hint.classList.add(`pricing-model-hint--${tone}`);
    hint.textContent = message;
  }

  getPricingModelSelection() {
    const category = document.getElementById("pricingModelCategory")?.value || "";
    const model = (document.getElementById("pricingModelName")?.value || "").trim();
    if (!this.isValidPricingCategory(category)) {
      throw new Error("Select a valid billing type");
    }
    if (!model) {
      throw new Error("Enter a model ID");
    }
    return { category, model };
  }

  parsePricingDocument(rawValue) {
    const raw = typeof rawValue === "string" ? rawValue.trim() : "";
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      throw new Error("PRICING must be a JSON object");
    }
    return parsed;
  }

  compactPricingDocument(pricing) {
    if (!pricing || typeof pricing !== "object" || Array.isArray(pricing)) return {};
    this.getPricingCategoryKeys().forEach((category) => {
      const value = pricing[category];
      if (!value || typeof value !== "object" || Array.isArray(value)) {
        delete pricing[category];
        return;
      }
      if (Object.keys(value).length === 0) {
        delete pricing[category];
      }
    });
    return pricing;
  }

  stringifyPricingDocumentForSave(pricing) {
    const compacted = this.compactPricingDocument(pricing || {});
    const stats = this.getPricingStats(compacted);
    return stats.total > 0 ? JSON.stringify(compacted) : "";
  }

  updatePricingTextareaFromDocument(pricing) {
    const textarea = document.getElementById("pricingJSON");
    if (!textarea) return;
    const text = this.stringifyPricingDocumentForSave(pricing);
    textarea.value = text ? JSON.stringify(JSON.parse(text), null, 2) : "";
    this.updatePricingStats();
  }

  validatePricingPayload(text, parsed) {
    const bytes = new Blob([text || ""]).size;
    if (bytes > 131072) {
      throw new Error(`JSON size exceeds limit (${bytes} > 128k), please reduce`);
    }
    if (text && parsed) {
      const stats = this.getPricingStats(parsed);
      if (stats.total > 1024) {
        throw new Error(`Entry count exceeds limit (${stats.total} > 1024)`);
      }
    }
  }

  async fetchPricingDocument() {
    const res = await fetch(this.getApiUrl("config"), {
      headers: { Authorization: `Bearer ${this.currentApiKey}` },
    });
    if (!res.ok) throw new Error(`Load failed (${res.status})`);
    const data = await res.json();
    const rawVal =
      data && data.configs && typeof data.configs.PRICING === "string"
        ? data.configs.PRICING
        : "";
    try {
      return { raw: rawVal, pricing: this.parsePricingDocument(rawVal) };
    } catch (error) {
      throw new Error(`Current PRICING JSON cannot be parsed: ${error.message}`);
    }
  }

  async writePricingConfig(text) {
    const res = await fetch(this.getApiUrl("config"), {
      method: "PUT",
      headers: {
        Authorization: `Bearer ${this.currentApiKey}`,
        "Content-Type": "application/json",
      },
      body: JSON.stringify({ PRICING: text || "" }),
    });
    return this.checkConfigResponse(res);
  }

  async checkConfigResponse(res, onApplied) {
    const body = await res.json().catch(() => null);
    // A 200 response can include applied changes alongside validation errors.
    if (res.ok && typeof body?.success === "boolean") onApplied?.(body);
    if (res.ok && body?.success === true) return body;

    const issues = Object.entries(body?.errors || {}).map(([key, message]) => `${key} · ${message}`);
    const detail = issues.join(" / ") || body?.error || `Save failed (${res.status})`;
    const partial = res.ok && body?.success === false;
    throw new Error(partial ? `Some changes were saved. ${detail}` : detail);
  }

  async fetchPricingCatalog() {
    const res = await fetch(this.getApiUrl("pricing"), {
      headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
      cache: "no-store",
    });
    if (!res.ok) {
      throw new Error(`Failed to load effective pricing (${res.status})`);
    }
    return res.json();
  }

  findPricingCatalogRecord(catalog, category, model) {
    const items = Array.isArray(catalog?.data) ? catalog.data : [];
    return items.find((item) => item.category === category && item.id === model) || null;
  }

  flattenPricingNumbers(value, prefix = "", out = {}) {
    if (typeof value === "number" && Number.isFinite(value)) {
      out[prefix] = value;
      return out;
    }
    if (Array.isArray(value)) {
      value.forEach((item, index) =>
        this.flattenPricingNumbers(item, `${prefix}[${index}]`, out),
      );
      return out;
    }
    if (value && typeof value === "object") {
      Object.entries(value).forEach(([key, item]) => {
        if (key === "Rates") return;
        const path = prefix ? `${prefix}.${key}` : key;
        this.flattenPricingNumbers(item, path, out);
      });
    }
    return out;
  }

  formatPricingValue(value) {
    if (value === undefined || value === null || Number.isNaN(Number(value))) return "—";
    const numeric = Number(value);
    if (!Number.isFinite(numeric)) return "—";
    if (numeric === 0) return "0";
    if (Math.abs(numeric) >= 100) return numeric.toLocaleString("en-US", { maximumFractionDigits: 6 });
    if (Math.abs(numeric) >= 1) return numeric.toLocaleString("en-US", { maximumFractionDigits: 8 });
    return numeric.toLocaleString("en-US", { maximumFractionDigits: 12 });
  }

  formatPricingMultiplier(base, finalValue) {
    const b = Number(base);
    const f = Number(finalValue);
    if (!Number.isFinite(b) || !Number.isFinite(f)) return "—";
    if (b === 0) return f === 0 ? "×0" : "—";
    return `×${this.formatPricingValue(f / b)}`;
  }

  renderPricingModelPreview(record) {
    const preview = document.getElementById("pricingModelPreview");
    if (!preview) return;

    if (!record) {
      preview.innerHTML =
        '<div class="pricing-model-preview__empty">This model was not found in the effective pricing catalog. Check the category and model ID, or save an Owner override first.</div>';
      return;
    }

    const systemBase = this.flattenPricingNumbers(record.base || {});
    const activeBase = this.flattenPricingNumbers(record.effective || {});
    const finalPrice = this.flattenPricingNumbers(record.final || {});
    const fields = Object.keys({ ...activeBase, ...finalPrice }).filter(Boolean).sort();
    const rows = fields
      .filter((field) => field !== "InputThreshold" && !field.endsWith(".InputThreshold"))
      .slice(0, 80)
      .map((field) => {
        const active = activeBase[field];
        const finalValue = finalPrice[field];
        return `
          <tr>
            <td>${this.escapeHTML(field)}</td>
            <td>${this.escapeHTML(this.formatPricingValue(systemBase[field]))}</td>
            <td>${this.escapeHTML(this.formatPricingValue(active))}</td>
            <td>${this.escapeHTML(this.formatPricingMultiplier(active, finalValue))}</td>
            <td class="pricing-model-preview__final">${this.escapeHTML(this.formatPricingValue(finalValue))}</td>
          </tr>
        `;
      })
      .join("");

    const multiplier = record.rates?.effective ?? 1;
    const modelRate = record.rates?.model ?? 1;
    const userRate = record.rates?.user ?? 1;
    const factor = record.rates?.factor ?? 1;
    preview.innerHTML = `
      <div class="pricing-model-preview__header">
        <div>
          <h5 class="pricing-model-preview__title">${this.escapeHTML(record.id)}</h5>
          <div class="pricing-model-preview__meta">
            ${this.escapeHTML(record.category)} · ${this.escapeHTML(record.unit || "per_1m_tokens")}
          </div>
        </div>
        <div class="pricing-model-preview__badges">
          <span class="pricing-model-preview__badge pricing-model-preview__badge--active">Model rate ${this.escapeHTML(this.formatPricingValue(modelRate))}</span>
          <span class="pricing-model-preview__badge">User rate ${this.escapeHTML(this.formatPricingValue(userRate))}</span>
          <span class="pricing-model-preview__badge">Factor ${this.escapeHTML(this.formatPricingValue(factor))}</span>
          <span class="pricing-model-preview__badge pricing-model-preview__badge--active">Effective ${this.escapeHTML(this.formatPricingValue(multiplier))}</span>
          ${record.override ? '<span class="pricing-model-preview__badge pricing-model-preview__badge--override">Owner Override</span>' : ""}
          ${record.custom ? '<span class="pricing-model-preview__badge pricing-model-preview__badge--override">Custom Model</span>' : ""}
        </div>
      </div>
      <div class="pricing-model-preview__body">
        <table class="pricing-model-preview__table">
          <thead>
            <tr>
              <th>Field</th>
              <th>System Base</th>
              <th>Active Base</th>
              <th>Multiplier</th>
              <th>Final</th>
            </tr>
          </thead>
          <tbody>
            ${rows || '<tr><td colspan="5">No numeric pricing fields to display</td></tr>'}
          </tbody>
        </table>
      </div>
    `;
  }

  clearPricingModelPreview() {
    const preview = document.getElementById("pricingModelPreview");
    if (!preview) return;
    preview.innerHTML =
      '<div class="pricing-model-preview__empty">Select a model to view system defaults, active Owner base prices, multipliers, and final display prices.</div>';
  }

  async refreshPricingModelPreview(button = null) {
    let selection;
    try {
      selection = this.getPricingModelSelection();
    } catch (error) {
      this.showNotification(error.message, "warning");
      return;
    }
    const btn = button || document.getElementById("previewModelPricingBtn");
    this.setLoadingState(btn, true, "Loading...");
    try {
      const catalog = await this.fetchPricingCatalog();
      this.renderPricingModelPreview(
        this.findPricingCatalogRecord(catalog, selection.category, selection.model),
      );
    } catch (error) {
      this.showNotification(error.message || "Failed to load effective pricing", "error");
      const preview = document.getElementById("pricingModelPreview");
      if (preview) {
        preview.innerHTML = `<div class="pricing-model-preview__empty">${this.escapeHTML(error.message || "Failed to load effective pricing")}</div>`;
      }
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  validatePricingNumbers(value, path, errors) {
    if (typeof value === "number") {
      if (!Number.isFinite(value) || value < 0) {
        errors.push(`${path} must be a finite non-negative number`);
      }
      return;
    }
    if (Array.isArray(value)) {
      value.forEach((item, index) => this.validatePricingNumbers(item, `${path}[${index}]`, errors));
      return;
    }
    if (value && typeof value === "object") {
      Object.entries(value).forEach(([key, item]) =>
        this.validatePricingNumbers(item, `${path}.${key}`, errors),
      );
    }
  }

  parsePricingModelEntry() {
    const textarea = document.getElementById("pricingModelJSON");
    const raw = (textarea?.value || "").trim();
    if (!raw) {
      throw new Error("Enter the model pricing JSON");
    }
    let entry;
    try {
      entry = JSON.parse(raw);
    } catch (error) {
      throw new Error(`Invalid model pricing JSON: ${error.message}`);
    }
    if (!entry || typeof entry !== "object" || Array.isArray(entry)) {
      throw new Error("Model pricing must be a JSON object");
    }
    if (!Object.prototype.hasOwnProperty.call(entry, "Rates")) {
      throw new Error("Rates is required; use 0 explicitly for a free model");
    }
    const errors = [];
    this.validatePricingNumbers(entry, "model", errors);
    if (errors.length > 0) {
      throw new Error(errors.join("; "));
    }
    return entry;
  }

  fillPricingModelTemplate() {
    const category = document.getElementById("pricingModelCategory")?.value || "ChatPricing";
    const textarea = document.getElementById("pricingModelJSON");
    if (!textarea) return;
    textarea.value = JSON.stringify(this.getPricingModelTemplate(category), null, 2);
    textarea.focus();
    this.animatePricingFill(textarea);
    this.setPricingModelHint("Template filled for the selected billing type. Adjust values before saving.", "success");
  }

  async loadSingleModelPricing(button = null) {
    let selection;
    try {
      selection = this.getPricingModelSelection();
    } catch (error) {
      this.showNotification(error.message, "warning");
      return;
    }
    const btn = button || document.getElementById("loadModelPricingBtn");
    this.setLoadingState(btn, true, "Loading...");
    try {
      const { pricing } = await this.fetchPricingDocument();
      const entry = pricing[selection.category]?.[selection.model];
      const textarea = document.getElementById("pricingModelJSON");
      if (entry && typeof entry === "object" && !Array.isArray(entry)) {
        textarea.value = JSON.stringify(entry, null, 2);
        this.setPricingModelHint(`Loaded Owner override for ${selection.category}.${selection.model}.`, "success");
      } else {
        textarea.value = JSON.stringify(this.getPricingModelTemplate(selection.category), null, 2);
        this.setPricingModelHint("No Owner override exists. A template was filled; saving will add an override.", "warning");
      }
      this.animatePricingFill(textarea);
      await this.refreshPricingModelPreview();
    } catch (error) {
      this.showNotification(error.message || "Failed to load model pricing", "error");
      this.setPricingModelHint(error.message || "Failed to load model pricing", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  async saveSingleModelPricing(button = null) {
    let selection;
    let entry;
    try {
      selection = this.getPricingModelSelection();
      entry = this.parsePricingModelEntry();
    } catch (error) {
      this.showNotification(error.message, "error");
      this.setPricingModelHint(error.message, "error");
      return;
    }
    const btn = button || document.getElementById("saveModelPricingBtn");
    this.setLoadingState(btn, true, "Saving...");
    try {
      const { pricing } = await this.fetchPricingDocument();
      if (!pricing[selection.category] || typeof pricing[selection.category] !== "object" || Array.isArray(pricing[selection.category])) {
        pricing[selection.category] = {};
      }
      pricing[selection.category][selection.model] = entry;
      const text = this.stringifyPricingDocumentForSave(pricing);
      this.validatePricingPayload(text, pricing);
      await this.writePricingConfig(text);
      this.updatePricingTextareaFromDocument(pricing);
      const textarea = document.getElementById("pricingModelJSON");
      if (textarea) textarea.value = JSON.stringify(entry, null, 2);
      this.setPricingModelHint(`${selection.model} override saved. New requests will bill with the updated price.`, "success");
      await this.refreshPricingModelPreview();
      this.showNotification("Model pricing saved and applied", "success");
    } catch (error) {
      this.showNotification(error.message || "Failed to save model pricing", "error");
      this.setPricingModelHint(error.message || "Failed to save model pricing", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  async deleteSingleModelPricing(button = null) {
    let selection;
    try {
      selection = this.getPricingModelSelection();
    } catch (error) {
      this.showNotification(error.message, "warning");
      return;
    }
    const btn = button || document.getElementById("deleteModelPricingBtn");
    this.setLoadingState(btn, true, "Deleting...");
    try {
      const { pricing } = await this.fetchPricingDocument();
      const categoryMap = pricing[selection.category];
      if (!categoryMap || typeof categoryMap !== "object" || Array.isArray(categoryMap) || !Object.prototype.hasOwnProperty.call(categoryMap, selection.model)) {
        this.setPricingModelHint("This model has no Owner override to delete.", "warning");
        this.showNotification("No override exists for this model", "warning");
        return;
      }
      delete categoryMap[selection.model];
      const text = this.stringifyPricingDocumentForSave(pricing);
      this.validatePricingPayload(text, pricing);
      await this.writePricingConfig(text);
      this.updatePricingTextareaFromDocument(pricing);
      const textarea = document.getElementById("pricingModelJSON");
      if (textarea) textarea.value = JSON.stringify(this.getPricingModelTemplate(selection.category), null, 2);
      this.setPricingModelHint(`${selection.model} override deleted. It will fall back to system default pricing.`, "success");
      await this.refreshPricingModelPreview();
      this.showNotification("Model override deleted; default pricing restored", "success");
    } catch (error) {
      this.showNotification(error.message || "Failed to delete model override", "error");
      this.setPricingModelHint(error.message || "Failed to delete model override", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  // ===== Owner Pricing (delta overlay) =====
  getPricingStats(obj) {
    try {
      let total = 0,
        chat = 0,
        img = 0,
        video = 0,
        audio = 0,
        call = 0,
        ft = 0,
        rerank = 0;
      if (obj.ChatPricing && typeof obj.ChatPricing === "object")
        chat = Object.keys(obj.ChatPricing).length;
      if (obj.ImgPricing && typeof obj.ImgPricing === "object")
        img = Object.keys(obj.ImgPricing).length;
      if (obj.VideoPricing && typeof obj.VideoPricing === "object")
        video = Object.keys(obj.VideoPricing).length;
      if (obj.AudioPricing && typeof obj.AudioPricing === "object")
        audio = Object.keys(obj.AudioPricing).length;
      if (obj.CallPricing && typeof obj.CallPricing === "object")
        call = Object.keys(obj.CallPricing).length;
      if (obj.RerankPricing && typeof obj.RerankPricing === "object")
        rerank = Object.keys(obj.RerankPricing).length;
      if (obj.FineTuningPricing && typeof obj.FineTuningPricing === "object")
        ft = Object.keys(obj.FineTuningPricing).length;
      total = chat + img + video + audio + call + rerank + ft;
      return { total, chat, img, video, audio, call, rerank, ft };
    } catch {
      return { total: 0, chat: 0, img: 0, video: 0, audio: 0, call: 0, rerank: 0, ft: 0 };
    }
  }

  updatePricingStats() {
    const el = document.getElementById("pricingJSON");
    const info = document.getElementById("pricingStats");
    if (!el || !info) return;
    const text = el.value || "";
    let s = { total: 0, chat: 0, img: 0, video: 0, audio: 0, call: 0, rerank: 0, ft: 0 };
    try {
      s = this.getPricingStats(JSON.parse(text));
    } catch {}
    // Mobile-friendly: badge-style chips, only show categories > 0, no bytes
    info.classList.add("pricing-stats");
    const chip = (label, count, cls, withDot = true) =>
      `<span class="pricing-chip ${cls}">` +
      (withDot ? '<span class="dot"></span>' : "") +
      `${label} <strong>${Number(count || 0).toLocaleString()}</strong>` +
      `</span>`;

    const parts = [];
    parts.push(chip("Entries", s.total, "pricing-chip--total"));
    if (s.chat) parts.push(chip("Chat", s.chat, "chip--chat"));
    if (s.img) parts.push(chip("Img", s.img, "chip--img"));
    if (s.video) parts.push(chip("Video", s.video, "chip--video"));
    if (s.audio) parts.push(chip("Audio", s.audio, "chip--audio"));
    if (s.call) parts.push(chip("Call", s.call, "chip--call"));
    if (s.rerank) parts.push(chip("Rerank", s.rerank, "chip--rerank"));
    if (s.ft) parts.push(chip("FT", s.ft, "chip--ft"));
    info.innerHTML = parts.join("");
  }

  bindPricingPresets() {
    const container = document.getElementById("pricingPresets");
    const textarea = document.getElementById("pricingJSON");
    if (!container || !textarea) return;

    container.addEventListener("click", (e) => {
      const btn = e.target.closest("[data-pricing-preset]");
      if (!btn) return;

      const preset = this.getPricingPreset(btn.dataset.pricingPreset);
      if (!preset) return;

      textarea.value = preset.value;
      this.updatePricingStats();

      textarea.focus();
      textarea.setSelectionRange(textarea.value.length, textarea.value.length);
      this.animatePricingFill(textarea);

      if (preset.toast) this.showNotification(preset.toast, "success");
    });
  }

  getPricingPreset(key) {
    const openaiCombo = {
      ChatPricing: {
        "gpt-5": { InputText: 2.5, OutputText: 10, CachedText: 1.25, Rates: 1 },
        "gpt-5-nano": {
          InputText: 0.15,
          OutputText: 0.6,
          CachedText: 0.075,
          Rates: 1,
        },
        "o3-mini": { InputText: 1.1, OutputText: 4.4, CachedText: 0.55, Rates: 1 },
      },
      ImgPricing: {
        "dall-e-3": {
          Call: 0.04,
          Rates: 1,
        },
      },
    };

    const valuePack = {
      ChatPricing: {
        "gpt-5-nano": {
          InputText: 0.12,
          OutputText: 0.45,
          CachedText: 0.06,
          Rates: 0.9,
        },
        "deepseek-v3": { InputText: 0.3, OutputText: 1.2, Rates: 0.85 },
        "qwen-plus": { InputText: 0.8, OutputText: 2, Rates: 0.6 },
      },
      AudioPricing: {
        "qwen3-tts-flash": { Input: 2, Output: 2, Call: 0.0004, Rates: 1 },
      },
    };

    const presets = {
      openaiPopular: {
        value: JSON.stringify(openaiCombo, null, 2),
        toast: "Filled with template. Tweak values as needed.",
      },
      balancedValue: {
        value: JSON.stringify(valuePack, null, 2),
        toast: "Filled with template. Tweak values as needed.",
      },
      clear: {
        value: "",
        toast: "Input cleared. Save to fall back to system defaults.",
      },
    };

    return presets[key];
  }

  animatePricingFill(target) {
    target.classList.remove("input-just-filled");
    void target.offsetWidth;
    target.classList.add("input-just-filled");
    setTimeout(() => target.classList.remove("input-just-filled"), 600);
  }

  async loadPricing() {
    const textarea = document.getElementById("pricingJSON");
    try {
      const res = await fetch(this.getApiUrl("config"), {
        headers: { Authorization: `Bearer ${this.currentApiKey}` },
      });
      if (!res.ok) throw new Error(`Load failed (${res.status})`);
      const data = await res.json();
      const rawVal =
        data && data.configs && typeof data.configs.PRICING === "string"
          ? data.configs.PRICING
          : "";
      textarea.value = this.formatPricingJson(rawVal);
      this.updatePricingStats();
      this.showNotification("Pricing loaded", "success");
    } catch (e) {
      this.showNotification(e.message || "Load failed", "error");
    }
  }

  async savePricing() {
    const btn = document.getElementById("savePricingBtn");
    const textarea = document.getElementById("pricingJSON");
    let text = textarea.value.trim();

    // JSON format validation and auto-formatting
    let parsed;
    try {
      if (text) {
        parsed = JSON.parse(text);
        // Auto-format JSON to remove extra spaces and newlines
        text = JSON.stringify(parsed);
        textarea.value = text;
      }
    } catch {
      this.showNotification("Invalid JSON", "error");
      return;
    }

    try {
      this.validatePricingPayload(text, parsed);
    } catch (error) {
      this.showNotification(error.message, "error");
      return;
    }

    this.setLoadingState(btn, true, "Saving...");
    try {
      await this.writePricingConfig(text);
      this.showNotification("✅ Pricing saved and applied", "success");
    } catch (e) {
      this.showNotification(e.message || "Save failed", "error");
    } finally {
      this.setLoadingState(btn, false);
      this.updatePricingStats();
    }
  }

  async clearPricing() {
    const btn = document.getElementById("clearPricingBtn");
    const textarea = document.getElementById("pricingJSON");
    this.setLoadingState(btn, true, "Clearing...");
    try {
      const res = await fetch(this.getApiUrl("config"), {
        method: "DELETE",
        headers: {
          Authorization: `Bearer ${this.currentApiKey}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({ keys: ["PRICING"] }),
      });
      if (!res.ok) throw new Error(`Clear failed (${res.status})`);
      textarea.value = "";
      this.updatePricingStats();
      this.showNotification("Cleared: back to defaults", "success");
    } catch (e) {
      this.showNotification(e.message || "Clear failed", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  updateSubscriptionStats() {
    const el = document.getElementById("subscriptionPlansJSON");
    const hint = document.getElementById("subscriptionPlansHint");
    if (!el || !hint) return;
    try {
      const arr = JSON.parse(el.value || "[]");
      if (Array.isArray(arr)) {
        hint.textContent = `Total ${arr.length} plans; tenant_allowlist is optional (omit it for all tenants)`;
        return;
      }
    } catch {}
    hint.textContent = "Please enter a JSON array; tenant_allowlist is optional (omit it for all tenants)";
  }

  updatePaygStats() {
    const el = document.getElementById("paygProductsJSON");
    const hint = document.getElementById("paygProductsHint");
    if (!el || !hint) return;
    try {
      const arr = JSON.parse(el.value || "[]");
      if (Array.isArray(arr)) {
        hint.textContent = `${arr.length} PAYG card products; tenant_allowlist is optional (omit it for all tenants)`;
        return;
      }
    } catch {}
    hint.textContent = "Enter a JSON array; tenant_allowlist is optional (omit it for all tenants)";
  }

  async loadSubscriptionPlans() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("Cannot load plans because payments are unavailable on this site.", "warning");
      return;
    }
    const btn = document.getElementById("loadSubscriptionPlans");
    const textarea = document.getElementById("subscriptionPlansJSON");
    this.setLoadingState(btn, true, "Loading...");
    try {
      const url = this.buildXPayUrl("/subscriptions", { include_inactive: true });
      this.applyCatalogTenantParam(url.searchParams);
      const res = await fetch(url.toString(), {
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
        },
      });
      if (!res.ok) throw new Error(`Load failed (${res.status})`);
      const data = await res.json();
      textarea.value = JSON.stringify(data || [], null, 2);
      this.updateSubscriptionStats();
      this.showNotification("Plans loaded", "success");
    } catch (e) {
      this.showNotification(e.message || "Failed to load plans", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  updateAddonStats() {
    const el = document.getElementById("addonProductsJSON");
    const hint = document.getElementById("addonProductsHint");
    if (!el || !hint) return;
    try {
      const arr = JSON.parse(el.value || "[]");
      if (Array.isArray(arr)) {
        hint.textContent = `${arr.length} extra usage products; tenant_allowlist is optional (omit it for all tenants)`;
        return;
      }
    } catch {}
    hint.textContent = "Enter a JSON array; tenant_allowlist is optional (omit it for all tenants)";
  }

  updateServiceStats() {
    const el = document.getElementById("serviceProductsJSON");
    const hint = document.getElementById("serviceProductsHint");
    if (!el || !hint) return;
    try {
      const arr = JSON.parse(el.value || "[]");
      if (Array.isArray(arr)) {
        const digitalCount = arr.filter((item) => item?.delivery_type === "digital").length;
        hint.textContent = `${arr.length} service/digital products${digitalCount ? `, ${digitalCount} digital` : ""}; tenant_allowlist is optional (omit it for all tenants)`;
        return;
      }
    } catch {}
    hint.textContent = "Enter a JSON array; tenant_allowlist is optional (omit it for all tenants)";
  }

  async saveSubscriptionPlans() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("Cannot save plans because payments are unavailable on this site.", "warning");
      return;
    }
    const btn = document.getElementById("saveSubscriptionPlans");
    const textarea = document.getElementById("subscriptionPlansJSON");
    let plans;
    try {
      plans = JSON.parse(textarea.value || "[]");
      if (!Array.isArray(plans) || plans.length === 0) {
        throw new Error("Enter at least 1 plan");
      }
    } catch (e) {
      this.showNotification(e.message || "JSON parse failed", "error");
      return;
    }

    this.setLoadingState(btn, true, "Saving...");
    try {
      const url = this.buildXPayUrl("/subscriptions");
      this.applyCatalogTenantParam(url.searchParams);
      const res = await fetch(url.toString(), {
        method: "POST",
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({ plans }),
      });
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `Save failed (${res.status})`));
      this.showNotification("Subscription plans saved", "success");
    } catch (e) {
      this.showNotification(e.message || "Save failed", "error");
    } finally {
      this.setLoadingState(btn, false);
      this.updateSubscriptionStats();
    }
  }

  async loadPaygProducts() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("Cannot load PAYG cards because payments are unavailable on this site.", "warning");
      return;
    }
    const btn = document.getElementById("loadPaygProducts");
    const textarea = document.getElementById("paygProductsJSON");
    this.setLoadingState(btn, true, "Loading...");
    try {
      const url = this.buildXPayUrl("/payg-products", { include_inactive: true });
      this.applyCatalogTenantParam(url.searchParams);
      const res = await fetch(url.toString(), {
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
        },
      });
      if (!res.ok) throw new Error(`Load failed (${res.status})`);
      const data = await res.json();
      textarea.value = JSON.stringify(data || [], null, 2);
      this.updatePaygStats();
      this.showNotification("PAYG card products loaded", "success");
    } catch (e) {
      this.showNotification(e.message || "Failed to load PAYG cards", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  async savePaygProducts() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("Cannot save PAYG cards because payments are unavailable on this site.", "warning");
      return;
    }
    const btn = document.getElementById("savePaygProducts");
    const textarea = document.getElementById("paygProductsJSON");
    let products;
    try {
      products = JSON.parse(textarea.value || "[]");
      if (!Array.isArray(products)) {
        throw new Error("Enter a JSON array");
      }
    } catch (e) {
      this.showNotification(e.message || "JSON parse failed", "error");
      return;
    }

    this.setLoadingState(btn, true, "Saving...");
    try {
      const url = this.buildXPayUrl("/payg-products");
      this.applyCatalogTenantParam(url.searchParams);
      const res = await fetch(url.toString(), {
        method: "POST",
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({ products }),
      });
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `Save failed (${res.status})`));
      this.showNotification("PAYG card products saved", "success");
    } catch (e) {
      this.showNotification(e.message || "Save failed", "error");
    } finally {
      this.setLoadingState(btn, false);
      this.updatePaygStats();
    }
  }

  async loadAddonProducts() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification(
        "Cannot load extra usage products because payments are unavailable on this site.",
        "warning",
      );
      return;
    }
    const btn = document.getElementById("loadAddonProducts");
    const textarea = document.getElementById("addonProductsJSON");
    this.setLoadingState(btn, true, "Loading...");
    try {
      const url = this.buildXPayUrl("/addons", { include_inactive: true });
      this.applyCatalogTenantParam(url.searchParams);
      const res = await fetch(url.toString(), {
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
        },
      });
      if (!res.ok) throw new Error(`Load failed (${res.status})`);
      const data = await res.json();
      textarea.value = JSON.stringify(data || [], null, 2);
      this.updateAddonStats();
      this.showNotification("Extra usage products loaded", "success");
    } catch (e) {
      this.showNotification(e.message || "Failed to load extra usage products", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  async saveAddonProducts() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification(
        "Cannot save extra usage products because payments are unavailable on this site.",
        "warning",
      );
      return;
    }
    const btn = document.getElementById("saveAddonProducts");
    const textarea = document.getElementById("addonProductsJSON");
    let products;
    try {
      products = JSON.parse(textarea.value || "[]");
      if (!Array.isArray(products)) {
        throw new Error("Enter a JSON array");
      }
    } catch (e) {
      this.showNotification(e.message || "JSON parse failed", "error");
      return;
    }

    this.setLoadingState(btn, true, "Saving...");
    try {
      const url = this.buildXPayUrl("/addons");
      this.applyCatalogTenantParam(url.searchParams);
      const res = await fetch(url.toString(), {
        method: "POST",
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({ products }),
      });
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `Save failed (${res.status})`));
      this.showNotification("Extra usage products saved", "success");
    } catch (e) {
      this.showNotification(e.message || "Save failed", "error");
    } finally {
      this.setLoadingState(btn, false);
      this.updateAddonStats();
    }
  }

  async loadServiceProducts() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("Cannot load services/digital goods because payments are unavailable on this site.", "warning");
      return;
    }
    const btn = document.getElementById("loadServiceProducts");
    const textarea = document.getElementById("serviceProductsJSON");
    this.setLoadingState(btn, true, "Loading...");
    try {
      const url = this.buildXPayUrl("/services", { include_inactive: true });
      this.applyCatalogTenantParam(url.searchParams);
      const res = await fetch(url.toString(), {
        headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
      });
      if (!res.ok) throw new Error(`Load failed (${res.status})`);
      const data = await res.json();
      textarea.value = JSON.stringify(data || [], null, 2);
      this.updateServiceStats();
      this.showNotification("Service/digital products loaded", "success");
    } catch (e) {
      this.showNotification(e.message || "Failed to load services/digital goods", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  async saveServiceProducts() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("Cannot save services/digital goods because payments are unavailable on this site.", "warning");
      return;
    }
    const btn = document.getElementById("saveServiceProducts");
    const textarea = document.getElementById("serviceProductsJSON");
    let products;
    try {
      products = JSON.parse(textarea.value || "[]");
      if (!Array.isArray(products)) throw new Error("Enter a JSON array");
    } catch (e) {
      this.showNotification(e.message || "JSON parse failed", "error");
      return;
    }

    this.setLoadingState(btn, true, "Saving...");
    try {
      const url = this.buildXPayUrl("/services");
      this.applyCatalogTenantParam(url.searchParams);
      const res = await fetch(url.toString(), {
        method: "POST",
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({ products }),
      });
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `Save failed (${res.status})`));
      this.showNotification("Service/digital products saved", "success");
    } catch (e) {
      this.showNotification(e.message || "Save failed", "error");
    } finally {
      this.setLoadingState(btn, false);
      this.updateServiceStats();
    }
  }

  escapeHTML(value) {
    return String(value ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");
  }

  normalizeHttpUrl(value) {
    const raw = String(value ?? "").trim();
    if (!raw) return "";
    try {
      const url = new URL(raw);
      if (!["http:", "https:"].includes(url.protocol)) return "";
      if (url.username || url.password) return "";
      return url.href;
    } catch {
      return "";
    }
  }

  getServiceStatusLabel(status) {
    switch (status) {
      case "pending":
        return "Pending";
      case "completed":
        return "Completed";
      case "cancelled":
        return "Cancelled";
      default:
        return status || "-";
    }
  }

  async loadServiceOrders() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("Cannot load service/digital goods orders because payments are unavailable on this site.", "warning");
      return;
    }
    const btn = document.getElementById("loadServiceOrders");
    const filter = document.getElementById("serviceOrdersFilter");
    const container = document.getElementById("serviceOrdersContainer");
    this.setLoadingState(btn, true, "Loading...");
    try {
      const params = new URLSearchParams({ limit: "100" });
      const serviceStatus = filter?.value || "";
      if (serviceStatus) params.set("service_status", serviceStatus);
      const res = await fetch(
        `${this.xpayBaseUrl}/admin/service-orders?${params.toString()}`,
        { headers: { Authorization: `Bearer ${this.currentApiKey || ""}` } },
      );
      if (!res.ok) throw new Error(`Load failed (${res.status})`);
      const data = await res.json();
      this.renderServiceOrders(Array.isArray(data) ? data : []);
      if (container && (!Array.isArray(data) || data.length === 0)) {
        container.textContent = "No service/digital goods orders";
      }
      void this.loadServicePendingCount();
    } catch (e) {
      this.showNotification(e.message || "Failed to load service/digital goods orders", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  renderServiceOrders(orders = []) {
    const container = document.getElementById("serviceOrdersContainer");
    if (!container) return;
    if (!orders.length) {
      container.textContent = "No service/digital goods orders";
      return;
    }

    container.innerHTML = `
      <div class="overflow-x-auto">
        <table class="w-full text-sm">
          <thead>
            <tr class="text-left text-gray-500 border-b">
              <th class="py-2 pr-3">Order</th>
              <th class="py-2 pr-3">Product</th>
              <th class="py-2 pr-3">Payment</th>
              <th class="py-2 pr-3">Service</th>
              <th class="py-2 pr-3">Delivery Body</th>
              <th class="py-2">Action</th>
            </tr>
          </thead>
          <tbody>
            ${orders
              .map((order) => {
                const deliveredAt = order.delivery_sent_at || order.metadata?.delivery_sent_at || "";
                const delivered = Boolean(deliveredAt);
                const serviceStatus = delivered ? "completed" : order.service_status || "pending";
                const deliveryTime = deliveredAt
                  ? this.formatDateTime(new Date(deliveredAt))
                  : "";
                return `
              <tr class="border-b align-top" data-service-order="${this.escapeHTML(String(order.order_id || ""))}">
                <td class="py-3 pr-3">
                  <div class="font-medium break-all">${this.escapeHTML(order.out_trade_no || "-")}</div>
                  <div class="text-xs text-gray-500">UID: ${this.escapeHTML(String(order.user_id || "-"))}</div>
                  <div class="text-xs text-gray-500">¥${((order.amount || 0) / 100).toFixed(2)}</div>
                </td>
                <td class="py-3 pr-3">
                  <div class="font-medium">${this.escapeHTML(order.product_name || "-")}</div>
                  <div class="text-xs text-gray-500">${this.escapeHTML(order.product_code || "-")}</div>
                </td>
                <td class="py-3 pr-3">${this.escapeHTML(order.order_status || "-")}</td>
                <td class="py-3 pr-3">
                  <select class="form-input" data-service-status style="min-width: 140px;">
                    ${["pending", "completed", "cancelled"]
                      .map(
                        (status) =>
                          `<option value="${status}" ${status === serviceStatus ? "selected" : ""}>${this.getServiceStatusLabel(status)}</option>`,
                      )
                      .join("")}
                  </select>
                  ${delivered ? `<div class="mt-2 text-xs text-gray-500">Sent: ${this.escapeHTML(deliveryTime || deliveredAt)}</div>` : ""}
                </td>
                <td class="py-3 pr-3" style="min-width: 260px;">
                  ${delivered
                    ? '<div class="text-xs text-gray-500">Delivery email has been sent. The body is not shown here.</div>'
                    : `<textarea class="form-input" data-service-delivery-content rows="4" placeholder="Enter the full delivery body to email to the user"></textarea>
                       <div class="mt-2 text-xs text-gray-500">This body goes directly into the user email. Review it before sending.</div>`}
                </td>
                <td class="py-3">
                  <div style="display:flex; flex-direction:column; gap:8px; min-width:120px;">
                    <button class="btn-outline" data-save-service-order>Save Status</button>
                    ${delivered
                      ? ""
                      : '<button class="btn-primary" data-deliver-service-order>Send Delivery</button>'}
                  </div>
                </td>
              </tr>`;
              })
              .join("")}
          </tbody>
        </table>
      </div>
    `;
  }

  isDigitalServiceOrder(order = {}) {
    const deliveryType =
      order.product_delivery_type ||
      order.productDeliveryType ||
      order.delivery_type ||
      order.deliveryType ||
      order.metadata?.product_delivery_type ||
      order.metadata?.delivery_type ||
      "";
    return String(deliveryType).trim() === "digital";
  }

  isPaidServiceOrder(order = {}) {
    const status =
      order.order_status ||
      order.orderStatus ||
      order.pay_status ||
      order.payStatus ||
      "";
    return String(status).trim().toLowerCase() === "paid";
  }

  isPendingServiceOrder(order = {}) {
    const deliveredAt = order.delivery_sent_at || order.metadata?.delivery_sent_at || "";
    const status = order.service_status || order.serviceStatus || "pending";
    return !deliveredAt && status === "pending";
  }

  setServicePendingBadge(count, { capped = false, loading = false, error = false } = {}) {
    const badge = document.getElementById("servicePendingBadge");
    if (!badge) return;

    badge.classList.toggle("is-empty", count === 0 && !loading && !error);
    badge.classList.toggle("is-error", error);

    if (loading) {
      badge.textContent = "Pending Delivery ...";
      badge.title = "Refreshing pending digital goods delivery count";
      badge.classList.remove("hidden");
      return;
    }

    if (error) {
      badge.textContent = "Pending Delivery -";
      badge.title = "Failed to load pending digital goods delivery count";
      badge.classList.remove("hidden");
      return;
    }

    if (count === null || count === undefined) {
      badge.classList.add("hidden");
      badge.removeAttribute("title");
      return;
    }

    const display = capped ? `${count}+` : String(count);
    badge.textContent = `Pending Delivery ${display}`;
    badge.title = capped
      ? `At least ${count} pending digital goods deliveries`
      : `${count} pending digital goods deliveries`;
    badge.classList.remove("hidden");
  }

  async loadServicePendingCount() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig || !this.currentApiKey || !this.isRootUser) {
      this.servicePendingCountRequestSeq += 1;
      this.setServicePendingBadge(null);
      return;
    }

    const requestSeq = ++this.servicePendingCountRequestSeq;
    this.setServicePendingBadge(null, { loading: true });
    try {
      const params = new URLSearchParams({
        limit: "200",
        service_status: "pending",
        delivery_type: "digital",
      });
      const res = await fetch(
        `${this.xpayBaseUrl}/admin/service-orders?${params.toString()}`,
        {
          headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
          cache: "no-store",
        },
      );
      if (!res.ok) throw new Error(`Failed to load pending delivery count (${res.status})`);
      const data = await res.json();
      if (requestSeq !== this.servicePendingCountRequestSeq) return;
      const orders = Array.isArray(data) ? data : [];
      const pendingDigitalOrders = orders.filter(
        (order) =>
          this.isPaidServiceOrder(order) &&
          this.isDigitalServiceOrder(order) &&
          this.isPendingServiceOrder(order),
      );
      this.setServicePendingBadge(pendingDigitalOrders.length, {
        capped: pendingDigitalOrders.length >= 200,
      });
    } catch (e) {
      if (requestSeq === this.servicePendingCountRequestSeq) {
        this.setServicePendingBadge(null, { error: true });
      }
    }
  }

  async updateServiceOrderStatus(orderId, serviceStatus, button) {
    this.setLoadingState(button, true, "Saving...");
    try {
      const res = await fetch(`${this.xpayBaseUrl}/admin/service-orders/status`, {
        method: "POST",
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({
          order_id: Number(orderId),
          service_status: serviceStatus,
        }),
      });
      if (!res.ok) throw new Error(`Save failed (${res.status})`);
      this.showNotification("Service order updated", "success");
      void this.loadServicePendingCount();
    } catch (e) {
      this.showNotification(e.message || "Save failed", "error");
    } finally {
      this.setLoadingState(button, false);
    }
  }

  async deliverServiceOrder(orderId, deliveryContent, button) {
    const content = String(deliveryContent || "").trim();
    if (!content) {
      this.showNotification("Enter the delivery body first", "warning");
      return;
    }
    if (content.length > 20000) {
      this.showNotification("Delivery body is too long; keep it within 20000 characters", "warning");
      return;
    }
    if (!confirm("The delivery body will be sent directly to the user's email. Send now?")) {
      return;
    }

    this.setLoadingState(button, true, "Sending...");
    try {
      const res = await fetch(`${this.xpayBaseUrl}/admin/service-orders/deliver`, {
        method: "POST",
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({
          order_id: Number(orderId),
          delivery_content: content,
        }),
      });
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `Send failed (${res.status})`));
      this.showNotification("Delivery email sent and service order completed", "success");
      await this.loadServiceOrders();
    } catch (e) {
      this.showNotification(e.message || "Failed to send delivery email", "error");
    } finally {
      this.setLoadingState(button, false);
    }
  }

  getInvoiceStatusLabel(status) {
    switch ((status || "").toLowerCase()) {
      case "pending":
        return "Pending";
      case "completed":
        return "Completed";
      default:
        return status || "-";
    }
  }

  getInvoiceTypeLabel(type) {
    return type === "special" ? "Special VAT" : "General VAT";
  }

  formatInvoiceCopyValue(value) {
    const text = String(value ?? "").trim();
    return text || "-";
  }

  formatInvoiceInfoCopyText(invoice = {}) {
    const info = invoice.invoice_info || {};
    const lines = [];
    lines.push(
      ["Invoice Type", this.getInvoiceTypeLabel(info.type)],
      ["Project Name", "Software Service"],
      ["Buyer Name", this.formatInvoiceCopyValue(info.company_name)],
      ["Tax ID", this.formatInvoiceCopyValue(info.tax_no)],
    );

    if (info.type === "special") {
      lines.push(
        ["Registered Address", this.formatInvoiceCopyValue(info.registered_address)],
        ["Registered Phone", this.formatInvoiceCopyValue(info.registered_phone)],
        ["Bank Name", this.formatInvoiceCopyValue(info.bank_name)],
        ["Bank Account", this.formatInvoiceCopyValue(info.bank_account)],
      );
    }

    if (invoice.amount !== undefined && invoice.amount !== null) {
      lines.push(["Invoice Amount", this.formatFenCurrency(invoice.amount || 0)]);
    }

    return lines.map(([label, value]) => `${label}: ${value}`).join("\n");
  }

  async loadInvoiceRequests() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("Cannot load invoice requests because payments are unavailable on this site.", "warning");
      return;
    }
    const btn = document.getElementById("loadInvoiceRequests");
    const filter = document.getElementById("invoiceRequestsFilter");
    const container = document.getElementById("invoiceRequestsContainer");
    this.setLoadingState(btn, true, "Loading...");
    try {
      const params = new URLSearchParams({ limit: "100" });
      const status = filter?.value || "";
      if (status) params.set("status", status);
      this.applyInvoiceTenantParam(params);
      const res = await fetch(`${this.xpayBaseUrl}/admin/invoices?${params.toString()}`, {
        headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
      });
      if (!res.ok) throw new Error(`Load failed (${res.status})`);
      const data = await res.json();
      const invoices = Array.isArray(data?.invoices) ? data.invoices : [];
      this.renderInvoiceRequests(invoices);
      if (container && invoices.length === 0) {
        container.textContent = "No invoice requests";
      }
      void this.loadInvoicePendingCount();
    } catch (e) {
      this.showNotification(e.message || "Failed to load invoice requests", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  setInvoicePendingBadge(count, { capped = false, loading = false, error = false } = {}) {
    const badge = document.getElementById("invoicePendingBadge");
    if (!badge) return;

    badge.classList.toggle("is-empty", count === 0 && !loading && !error);
    badge.classList.toggle("is-error", error);

    if (loading) {
      badge.textContent = "Pending ...";
      badge.title = "Refreshing pending invoice count";
      badge.classList.remove("hidden");
      return;
    }

    if (error) {
      badge.textContent = "Pending -";
      badge.title = "Failed to load pending invoice count";
      badge.classList.remove("hidden");
      return;
    }

    if (count === null || count === undefined) {
      badge.classList.add("hidden");
      badge.removeAttribute("title");
      return;
    }

    const display = capped ? `${count}+` : String(count);
    badge.textContent = `Pending ${display}`;
    badge.title = capped ? `At least ${count} pending invoice requests` : `${count} pending invoice requests`;
    badge.classList.remove("hidden");
  }

  async loadInvoicePendingCount() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig || !this.currentApiKey || !this.isRootUser) {
      this.invoicePendingCountRequestSeq += 1;
      this.setInvoicePendingBadge(null);
      return;
    }

    const requestSeq = ++this.invoicePendingCountRequestSeq;
    this.setInvoicePendingBadge(null, { loading: true });
    try {
      const params = new URLSearchParams({ limit: "200", status: "pending" });
      this.applyInvoiceTenantParam(params);
      const res = await fetch(`${this.xpayBaseUrl}/admin/invoices?${params.toString()}`, {
        headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
        cache: "no-store",
      });
      if (!res.ok) throw new Error(`Failed to load pending invoice count (${res.status})`);
      const data = await res.json();
      if (requestSeq !== this.invoicePendingCountRequestSeq) return;
      const invoices = Array.isArray(data?.invoices) ? data.invoices : [];
      this.setInvoicePendingBadge(invoices.length, { capped: invoices.length >= 200 });
    } catch (e) {
      if (requestSeq === this.invoicePendingCountRequestSeq) {
        this.setInvoicePendingBadge(null, { error: true });
      }
    }
  }

  renderInvoiceRequests(invoices = []) {
    const container = document.getElementById("invoiceRequestsContainer");
    if (!container) return;
    if (!invoices.length) {
      container.textContent = "No invoice requests";
      this.invoiceRequestCopyTexts = new Map();
      return;
    }

    const invoiceCopyTexts = new Map();
    const showTenant = this.isOfficialYPayTenantMode();

    container.innerHTML = `
      <div class="invoice-requests-table-wrap">
        <table class="invoice-requests-table${showTenant ? " has-tenant-column" : ""}">
          <colgroup>
            ${showTenant ? '<col class="invoice-col-tenant" />' : ""}
            <col class="invoice-col-order" />
            <col class="invoice-col-info" />
            <col class="invoice-col-status" />
            <col class="invoice-col-url" />
            <col class="invoice-col-action" />
          </colgroup>
          <thead>
            <tr>
              ${showTenant ? "<th>Store</th>" : ""}
              <th>Order</th>
              <th>Invoice Info</th>
              <th>Status</th>
              <th>Download URL</th>
              <th>Action</th>
            </tr>
          </thead>
          <tbody>
            ${invoices
              .map((invoice, index) => {
                const info = invoice.invoice_info || {};
                const completed = invoice.status === "completed";
                const invoiceUrl = this.normalizeHttpUrl(invoice.invoice_url);
                const copyKey = String(index);
                invoiceCopyTexts.set(copyKey, this.formatInvoiceInfoCopyText(invoice));
                return `
              <tr data-invoice-request="${this.escapeHTML(String(invoice.id || ""))}" data-invoice-tenant="${this.escapeHTML(invoice.tenant_code || "")}">
                ${showTenant ? `
                <td class="invoice-tenant-cell">
                  <div class="font-medium">${this.escapeHTML(invoice.tenant_name || invoice.tenant_code || "-")}</div>
                  <div class="text-xs text-gray-500">${this.escapeHTML(invoice.tenant_code || "-")}</div>
                </td>` : ""}
                <td class="invoice-order-cell">
                  <div class="font-medium break-all">${this.escapeHTML(invoice.out_trade_no || "-")}</div>
                  <div class="text-xs text-gray-500">Order ID: ${this.escapeHTML(String(invoice.order_id || "-"))}</div>
                  <div class="text-xs text-gray-500">UID: ${this.escapeHTML(String(invoice.tenant_user_id || "-"))}</div>
                  <div class="text-xs text-gray-500">${this.formatFenCurrency(invoice.amount || 0)}</div>
                </td>
                <td class="invoice-info-cell">
                  <div class="invoice-info-header">
                    <div class="font-medium invoice-company-name">${this.escapeHTML(info.company_name || "-")}</div>
                    <button class="btn-outline invoice-copy-button" type="button" data-copy-invoice-info="${this.escapeHTML(copyKey)}">Copy</button>
                  </div>
                  <div class="invoice-info-lines">
                    <div class="text-xs text-gray-500">Tax ID: ${this.escapeHTML(info.tax_no || "-")}</div>
                    <div class="text-xs text-gray-500">Type: ${this.escapeHTML(this.getInvoiceTypeLabel(info.type))}</div>
                    <div class="text-xs text-gray-500">Email: ${this.escapeHTML(info.email || "-")}</div>
                  ${info.type === "special" ? `
                    <div class="text-xs text-gray-500">Address: ${this.escapeHTML(info.registered_address || "-")}</div>
                    <div class="text-xs text-gray-500">Phone: ${this.escapeHTML(info.registered_phone || "-")}</div>
                    <div class="text-xs text-gray-500">Bank: ${this.escapeHTML(info.bank_name || "-")} / ${this.escapeHTML(info.bank_account || "-")}</div>
                  ` : ""}
                  </div>
                </td>
                <td class="invoice-status-cell">${this.escapeHTML(this.getInvoiceStatusLabel(invoice.status))}</td>
                <td class="invoice-url-cell">
                  ${completed
                    ? invoiceUrl
                      ? `<a class="invoice-url-link" href="${this.escapeHTML(invoiceUrl)}" target="_blank" rel="noopener noreferrer">${this.escapeHTML(invoiceUrl)}</a>`
                      : "-"
                    : `<input class="form-input invoice-url-input" data-invoice-url placeholder="https://..." value="${this.escapeHTML(invoice.invoice_url || "")}" />`}
                </td>
                <td class="invoice-action-cell">
                  ${completed
                    ? "-"
                    : `<button class="btn-primary" type="button" data-complete-invoice>Complete</button>`}
                </td>
              </tr>`;
              })
              .join("")}
          </tbody>
        </table>
      </div>
    `;
    this.invoiceRequestCopyTexts = invoiceCopyTexts;
  }

  async copyInvoiceRequestInfo(copyKey) {
    const text = this.invoiceRequestCopyTexts?.get(String(copyKey ?? ""));
    if (!text) {
      this.showNotification("Invoice info is empty; nothing to copy", "warning");
      return;
    }

    await this.copyToClipboard(text, {
      successMessage: "Invoice info copied to clipboard",
      errorMessage: "Failed to copy invoice info",
    });
  }

  async completeInvoiceRequest(requestId, invoiceUrl, tenantCode, button) {
    if (!requestId) {
      this.showNotification("Invalid invoice request ID", "warning");
      return;
    }
    const normalizedInvoiceUrl = this.normalizeHttpUrl(invoiceUrl);
    if (!normalizedInvoiceUrl) {
      this.showNotification("Please enter a valid invoice download URL", "warning");
      return;
    }
    this.setLoadingState(button, true, "Submitting...");
    try {
      const payload = {
        request_id: Number(requestId),
        invoice_url: normalizedInvoiceUrl,
      };
      if (this.isOfficialYPayTenantMode() && tenantCode) {
        payload.tenant = tenantCode;
      }
      const res = await fetch(`${this.xpayBaseUrl}/admin/invoices/complete`, {
        method: "POST",
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify(payload),
      });
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `Failed to complete invoice (${res.status})`));
      this.showNotification("Invoice completed; the user will receive email and in-app reminders", "success");
      await this.loadInvoiceRequests();
    } catch (e) {
      this.showNotification(e.message || "Failed to complete invoice", "error");
    } finally {
      this.setLoadingState(button, false);
    }
  }

  getGroupBuyStatusLabel(status) {
    switch ((status || "").toLowerCase()) {
      case "open":
        return "Waiting for group";
      case "formed_pending_resource":
        return "Ready to launch";
      case "launched":
        return "Launched";
      case "expired":
        return "Expired";
      default:
        return status || "-";
    }
  }

  formatGroupBuyDateTime(value) {
    if (!value) return "-";
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return "-";
    return this.formatDateTime(date).slice(0, 16);
  }

  renderGroupBuyProgress(group) {
    const paid = Number(group.paid_count || 0);
    const target = Number(group.target_count || 0);
    return `
      <div class="font-medium">${paid}/${target}</div>
    `;
  }

  renderGroupBuyStatus(group) {
    const status = (group?.status || "").toLowerCase();
    const label = this.getGroupBuyStatusLabel(status);
    const hint =
      status === "formed_pending_resource"
        ? "Ready"
        : status === "launched"
          ? "Fulfilled"
          : status === "open"
            ? "Waiting"
            : status === "expired"
              ? "Refundable"
              : "";
    return `
      <div class="font-medium">${this.escapeHTML(label)}</div>
      ${hint ? `<div class="text-xs text-gray-500">${this.escapeHTML(hint)}</div>` : ""}
    `;
  }

  renderGroupBuyMembers(group) {
    const members = Array.isArray(group?.members) ? group.members : [];
    if (!members.length) return '<span class="text-gray-400">None</span>';
    const memberIds = members
      .map((member) => {
        const userId = this.escapeHTML(String(member.user_id || "-"));
        const leader = member.is_leader ? " Leader" : "";
        return `#${userId}${leader}`;
      })
      .join(", ");
    const orderIds = members
      .map((member) => this.escapeHTML(String(member.order_id || "-")))
      .join(", ");
    return `
      <div class="leading-5" title="Orders ${orderIds}">
        <div class="font-medium">${memberIds}</div>
        <div class="text-xs text-gray-500">${members.length} members · Orders ${orderIds}</div>
      </div>
    `;
  }

  renderGroupBuyAmount(group) {
    return `
      <div class="font-medium">¥${((group.total_price_fen || 0) / 100).toFixed(2)}</div>
    `;
  }

  renderGroupBuyTimes(group) {
    const rows = [];
    if (group.launched_at) rows.push(["Launched", group.launched_at]);
    if (group.formed_at) rows.push(["Formed", group.formed_at]);
    if ((group.status === "open" || group.status === "expired") && group.expires_at) {
      rows.push(["Expires", group.expires_at]);
    }
    if (group.created_at) rows.push(["Created", group.created_at]);
    if (!rows.length) return '<span class="text-gray-400">-</span>';
    return rows
      .slice(0, 3)
      .map(
        ([label, value], index) => `
          <div class="${index === 0 ? "font-medium" : "text-xs text-gray-500"}">
            ${label} ${this.escapeHTML(this.formatGroupBuyDateTime(value))}
          </div>`,
      )
      .join("");
  }

  getGroupBuyStatusSortRank(status) {
    switch ((status || "").toLowerCase()) {
      case "open":
        return 0;
      case "formed_pending_resource":
        return 1;
      case "launched":
        return 2;
      case "expired":
        return 3;
      default:
        return 4;
    }
  }

  sortGroupBuys(groups = []) {
    return [...groups].sort((a, b) => {
      const rankDiff =
        this.getGroupBuyStatusSortRank(a?.status) - this.getGroupBuyStatusSortRank(b?.status);
      if (rankDiff !== 0) return rankDiff;

      const aUpdatedAt = Date.parse(a?.updated_at || "") || 0;
      const bUpdatedAt = Date.parse(b?.updated_at || "") || 0;
      if (aUpdatedAt !== bUpdatedAt) return bUpdatedAt - aUpdatedAt;

      return (Number(b?.id) || 0) - (Number(a?.id) || 0);
    });
  }

  async loadGroupBuys() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("Cannot load group buys because payments are unavailable on this site.", "warning");
      return;
    }
    const btn = document.getElementById("loadGroupBuys");
    const filter = document.getElementById("groupBuyStatusFilter");
    const container = document.getElementById("groupBuyContainer");
    this.setLoadingState(btn, true, "Loading...");
    try {
      const params = new URLSearchParams({ limit: "100" });
      const status = filter?.value || "";
      if (status) params.set("status", status);
      const res = await fetch(
        `${this.xpayBaseUrl}/admin/group-buys/list?${params.toString()}`,
        {
          headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
        },
      );
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `Load failed (${res.status})`));
      const data = await res.json();
      this.groupBuyGroups = this.sortGroupBuys(Array.isArray(data) ? data : []);
      this.renderGroupBuys(this.groupBuyGroups);
      if (container && !this.groupBuyGroups.length) {
        container.textContent = "No group buy data yet";
      }
      void this.loadGroupBuyLaunchCount();
    } catch (e) {
      this.showNotification(e.message || "Failed to load group buys", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  setGroupBuyLaunchBadge(count, { capped = false, loading = false, error = false } = {}) {
    const badge = document.getElementById("groupBuyLaunchBadge");
    if (!badge) return;

    badge.classList.toggle("is-empty", count === 0 && !loading && !error);
    badge.classList.toggle("is-error", error);

    if (loading) {
      badge.textContent = "Ready ...";
      badge.title = "Refreshing ready-to-launch count";
      badge.classList.remove("hidden");
      return;
    }

    if (error) {
      badge.textContent = "Ready -";
      badge.title = "Failed to load ready-to-launch count";
      badge.classList.remove("hidden");
      return;
    }

    if (count === null || count === undefined) {
      badge.classList.add("hidden");
      badge.removeAttribute("title");
      return;
    }

    const display = capped ? `${count}+` : String(count);
    badge.textContent = `Ready ${display}`;
    badge.title = capped ? `At least ${count} groups are ready to launch` : `${count} groups ready to launch`;
    badge.classList.remove("hidden");
  }

  async loadGroupBuyLaunchCount() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig || !this.currentApiKey || !this.isRootUser) {
      this.groupBuyLaunchCountRequestSeq += 1;
      this.setGroupBuyLaunchBadge(null);
      return;
    }

    const requestSeq = ++this.groupBuyLaunchCountRequestSeq;
    this.setGroupBuyLaunchBadge(null, { loading: true });
    try {
      const params = new URLSearchParams({
        limit: "500",
        status: "formed_pending_resource",
      });
      const res = await fetch(
        `${this.xpayBaseUrl}/admin/group-buys/list?${params.toString()}`,
        {
          headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
          cache: "no-store",
        },
      );
      if (!res.ok) throw new Error(`Failed to load ready-to-launch count (${res.status})`);
      const data = await res.json();
      if (requestSeq !== this.groupBuyLaunchCountRequestSeq) return;
      const groups = Array.isArray(data) ? data : [];
      this.setGroupBuyLaunchBadge(groups.length, { capped: groups.length >= 500 });
    } catch (e) {
      if (requestSeq === this.groupBuyLaunchCountRequestSeq) {
        this.setGroupBuyLaunchBadge(null, { error: true });
      }
    }
  }

  renderGroupBuys(groups = []) {
    const container = document.getElementById("groupBuyContainer");
    if (!container) return;
    if (!groups.length) {
      container.textContent = "No group buy data yet";
      return;
    }
    container.innerHTML = `
      <div class="overflow-x-auto">
        <table class="w-full text-sm">
          <thead>
            <tr class="text-left text-gray-500 border-b">
              <th class="py-2 pr-3">Product</th>
              <th class="py-2 pr-3">Progress</th>
              <th class="py-2 pr-3">Members</th>
              <th class="py-2 pr-3">Leader</th>
              <th class="py-2 pr-3">Amount</th>
              <th class="py-2 pr-3">Status</th>
              <th class="py-2 pr-3">Action</th>
              <th class="py-2">Time</th>
            </tr>
          </thead>
          <tbody>
            ${groups
              .map((group) => {
                const canLaunch = group.status === "formed_pending_resource";
                const launchButtonClass = canLaunch ? "btn-primary" : "btn-outline";
                const memberCount = Array.isArray(group.members) ? group.members.length : 0;
                const canRefundExpired = group.status === "expired" && memberCount > 0;
                const groupId = this.escapeHTML(String(group.id ?? ""));
                const leaderUserId = this.escapeHTML(
                  String(group.leader_user_id ?? "-"),
                );
                return `
                  <tr class="border-b align-top" data-group-buy="${groupId}">
                    <td class="py-3 pr-3">
                      <div class="font-medium">${this.escapeHTML(group.product_code || "-")}</div>
                      <div class="text-xs text-gray-500">${this.escapeHTML(group.product_kind || "-")} · #${groupId}</div>
                    </td>
                    <td class="py-3 pr-3">${this.renderGroupBuyProgress(group)}</td>
                    <td class="py-3 pr-3">${this.renderGroupBuyMembers(group)}</td>
                    <td class="py-3 pr-3">
                      <div class="font-medium">#${leaderUserId}</div>
                    </td>
                    <td class="py-3 pr-3">${this.renderGroupBuyAmount(group)}</td>
                    <td class="py-3 pr-3">${this.renderGroupBuyStatus(group)}</td>
                    <td class="py-3 pr-3">
                      <div class="flex flex-wrap gap-2">
                        <button type="button" class="${launchButtonClass}" data-launch-group-buy ${canLaunch ? "" : "disabled"}>Launch</button>
                        ${
                          canRefundExpired
                            ? '<button type="button" class="btn-outline" data-refund-expired-group-buy>Refund</button>'
                            : ""
                        }
                      </div>
                    </td>
                    <td class="py-3 whitespace-nowrap">${this.renderGroupBuyTimes(group)}</td>
                  </tr>`;
              })
              .join("")}
          </tbody>
        </table>
      </div>
    `;
  }

  async launchGroupBuy(groupId, button) {
    this.setLoadingState(button, true, "Launching...");
    try {
      const res = await fetch(`${this.xpayBaseUrl}/admin/group-buys/launch`, {
        method: "POST",
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({ group_id: Number(groupId) }),
      });
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `Launch failed (${res.status})`));
      this.showNotification("Group buy launched", "success");
      await this.loadGroupBuys();
    } catch (e) {
      this.showNotification(e.message || "Failed to launch group buy", "error");
    } finally {
      this.setLoadingState(button, false);
    }
  }

  getGroupBuyById(groupId) {
    return this.groupBuyGroups.find((group) => String(group.id) === String(groupId));
  }

  async refundExpiredGroupBuy(groupId, button) {
    const group = this.getGroupBuyById(groupId);
    const members = Array.isArray(group?.members) ? group.members : [];
    if (!group || group.status !== "expired" || !members.length) {
      this.showNotification("No refundable expired group-buy orders found", "warning");
      return;
    }

    const totalFen = members.reduce((sum, member) => sum + Number(member.amount_fen || 0), 0);
    const orderIds = members.map((member) => member.order_id).filter(Boolean);
    const confirmed = await this.confirmAction({
      title: "Confirm Expired Group Refund",
      message:
        `Group #${group.id} (${group.product_code || "-"}) expired before forming. This will trigger original-route refunds for ${members.length} Paid orders.\n` +
        `Orders: ${orderIds.join(", ") || "-"}\n` +
        `Total: ${this.formatFenCurrency(totalFen)}. The backend treats expired group-buy refunds as full refunds with no fee.`,
      confirmText: "Confirm Refund",
      cancelText: "Cancel",
      variant: "danger",
    });
    if (!confirmed) return;

    this.setLoadingState(button, true, "Refunding...");
    const results = [];
    try {
      for (const member of members) {
        const orderId = Number(member.order_id || 0);
        if (!orderId) {
          results.push({ ok: false, orderId: "-", error: "Missing order ID" });
          continue;
        }
        try {
          const res = await fetch(`${this.xpayBaseUrl}/admin/orders/refund`, {
            method: "POST",
            headers: {
              Authorization: `Bearer ${this.currentApiKey || ""}`,
              "Content-Type": "application/json",
            },
            body: JSON.stringify({
              order_id: orderId,
              reason: `Unformed group expired refund (group #${group.id})`,
            }),
          });
          if (!res.ok) {
            throw new Error(await this.readErrorMessage(res, `Refund failed (${res.status})`));
          }
          results.push({ ok: true, orderId, data: await res.json() });
        } catch (error) {
          results.push({ ok: false, orderId, error: error.message || "Refund failed" });
        }
      }

      const succeeded = results.filter((result) => result.ok);
      const failed = results.filter((result) => !result.ok);
      const refundedFen = succeeded.reduce(
        (sum, result) => sum + Number(result.data?.refund_amount || 0),
        0,
      );
      const failedText = failed.length
        ? `, failed ${failed.length}: ${failed.map((result) => `${result.orderId} ${result.error}`).join("; ")}`
        : "";
      this.showNotification(
        `Expired group refunds submitted: ${succeeded.length}/${members.length} succeeded, gateway refund ${this.formatFenCurrency(refundedFen)}${failedText}`,
        failed.length ? "warning" : "success",
      );
      await this.loadGroupBuys();
    } finally {
      this.setLoadingState(button, false);
    }
  }

  getAdminRefundStatusLabel(status) {
    switch ((status || "").toLowerCase()) {
      case "paid":
        return "Paid";
      case "pending":
        return "Pending";
      case "failed":
        return "Payment Failed";
      case "cancelled":
        return "Cancelled";
      case "expired":
        return "Expired";
      case "closed":
        return "Closed";
      case "refunding":
        return "Refunding";
      case "refunded":
        return "Refunded";
      default:
        return status || "-";
    }
  }

  getAdminRefundOrderStatus(order = {}) {
    const source = order || {};
    return String(source.pay_status || "").toLowerCase();
  }

  getOrderGroupBuyMetadata(order = {}) {
    return order?.metadata?.group_buy || {};
  }

  isUnformedGroupBuyOrder(order = {}) {
    const groupBuy = this.getOrderGroupBuyMetadata(order);
    return ["waiting_group", "expired"].includes(
      String(groupBuy.status || groupBuy.group_status || "").toLowerCase(),
    );
  }

  getAdminRefundFeeBps(order = {}) {
    return this.isUnformedGroupBuyOrder(order) ? 0 : this.adminRefundPreviewFeeBps;
  }

  getRequestedRefundFenForActual(actualRefundFen, maxRequestedFen, feeBps) {
    if (!actualRefundFen || actualRefundFen <= 0 || !maxRequestedFen || maxRequestedFen <= 0) {
      return null;
    }
    const actualForRequested = (requestedFen) =>
      requestedFen - Math.round((requestedFen * feeBps) / 10000);
    const maxActualFen = actualForRequested(maxRequestedFen);
    if (actualRefundFen > maxActualFen) {
      return null;
    }
    let low = actualRefundFen;
    let high = maxRequestedFen;
    let candidate = null;
    while (low <= high) {
      const mid = Math.floor((low + high) / 2);
      const midActual = actualForRequested(mid);
      if (midActual >= actualRefundFen) {
        candidate = { requestedFen: mid, actualFen: midActual };
        high = mid - 1;
      } else {
        low = mid + 1;
      }
    }
    return candidate && candidate.actualFen === actualRefundFen
      ? candidate.requestedFen
      : null;
  }

  getXPayOrderProductSummary(order = {}) {
    const snapshot = order.product_snapshot || {};
    return {
      kind: snapshot.kind || "",
      code: snapshot.code || "",
      name: snapshot.name || order.description || "",
    };
  }

  parseYuanInputToFen(value) {
    const raw = String(value ?? "").trim();
    if (!raw) return null;
    const amount = Number.parseFloat(raw);
    if (!Number.isFinite(amount) || amount <= 0) return null;
    return Math.round(amount * 100);
  }

  async readErrorMessage(response, fallbackMessage) {
    try {
      const data = await response.json();
      return data?.message || fallbackMessage;
    } catch {
      return fallbackMessage;
    }
  }

  renderAdminRefundOrder(order) {
    const container = document.getElementById("adminRefundOrderContainer");
    const actionPanel = document.getElementById("adminRefundActionPanel");
    const amountInput = document.getElementById("adminRefundAmount");
    const reasonInput = document.getElementById("adminRefundReason");
    const submitButton = document.getElementById("submitAdminRefund");
    if (!container || !actionPanel) return;

    if (!order) {
      container.textContent = "Enter an order number or order ID to load refund details";
      actionPanel.classList.add("hidden");
      if (amountInput) amountInput.value = "";
      if (reasonInput) reasonInput.value = "";
      return;
    }

    const product = this.getXPayOrderProductSummary(order);
    const orderStatus = this.getAdminRefundOrderStatus(order);
    const isPaid = orderStatus === "paid";
    const isUnformedGroupBuy = this.isUnformedGroupBuyOrder(order);
    const amountFen = Number(order.amount || 0);
    const amountYuan = amountFen / 100;
    const creditFen = Math.round(Number(order.credit_amount || 0) * 100);
    const createdAt = order.created_at
      ? this.formatDateTime(new Date(order.created_at))
      : "-";
    const paidAt = order.paid_at ? this.formatDateTime(new Date(order.paid_at)) : "-";

    container.innerHTML = `
      <div class="grid gap-3 md:grid-cols-2">
        <div class="rounded-xl border border-gray-200 bg-gray-50 p-4">
          <div class="text-xs text-gray-500">Order Number</div>
          <div class="mt-1 break-all font-medium text-gray-900">${this.escapeHTML(order.out_trade_no || "-")}</div>
          <div class="mt-3 text-xs text-gray-500">Order ID / User ID</div>
          <div class="mt-1 text-gray-900">${this.escapeHTML(String(order.id || "-"))} / ${this.escapeHTML(String(order.tenant_user_id || "-"))}</div>
          <div class="mt-3 text-xs text-gray-500">Order Status</div>
          <div class="mt-1 text-gray-900">${this.escapeHTML(this.getAdminRefundStatusLabel(orderStatus))}</div>
        </div>
        <div class="rounded-xl border border-gray-200 bg-gray-50 p-4">
          <div class="text-xs text-gray-500">Product</div>
          <div class="mt-1 text-gray-900">${this.escapeHTML(product.name || "-")}</div>
          <div class="mt-1 text-xs text-gray-500">${this.escapeHTML(product.kind || "direct_recharge")}${product.code ? ` · ${this.escapeHTML(product.code)}` : ""}</div>
          <div class="mt-3 text-xs text-gray-500">Paid Amount / Granted Credits</div>
          <div class="mt-1 text-gray-900">${this.formatFenCurrency(amountFen)} / ${this.formatFenCurrency(creditFen)}</div>
          <div class="mt-3 text-xs text-gray-500">Payment Method</div>
          <div class="mt-1 text-gray-900">${this.escapeHTML(order.pay_method || "-")}</div>
        </div>
        <div class="rounded-xl border border-gray-200 bg-gray-50 p-4">
          <div class="text-xs text-gray-500">Created At</div>
          <div class="mt-1 text-gray-900">${this.escapeHTML(createdAt)}</div>
          <div class="mt-3 text-xs text-gray-500">Paid At</div>
          <div class="mt-1 text-gray-900">${this.escapeHTML(paidAt)}</div>
        </div>
        <div class="rounded-xl border border-gray-200 bg-gray-50 p-4">
          <div class="text-xs text-gray-500">Description</div>
          <div class="mt-1 text-gray-900">${this.escapeHTML(order.description || "-")}</div>
          <div class="mt-3 text-xs text-gray-500">Action Hint</div>
          <div class="mt-1 text-gray-900">${isPaid ? (isUnformedGroupBuy ? "Unlaunched group-buy orders refund in full with no fee" : "The order can trigger a gateway refund") : "The current status cannot trigger a gateway refund"}</div>
        </div>
      </div>
    `;

    actionPanel.classList.remove("hidden");
    if (amountInput) {
      amountInput.value = "";
      amountInput.placeholder = `Actual refund in CNY (blank = backend max refundable, order ${amountYuan.toFixed(2)})`;
    }
    if (reasonInput) {
      reasonInput.value = "";
    }
    if (submitButton) {
      submitButton.disabled = !isPaid;
      submitButton.title = isPaid ? "" : "Only Paid orders can trigger a gateway refund";
    }
  }

  renderAdminRefundUserOrders() {
    const container = document.getElementById("adminRefundUserOrdersContainer");
    if (!container) return;

    if (!this.adminRefundUserOrdersUserId) {
      container.textContent = "";
      return;
    }

    const orders = this.adminRefundUserOrders.filter(
      (order) => this.getAdminRefundOrderStatus(order) === "paid",
    );
    if (!orders.length) {
      container.textContent = `User ${this.adminRefundUserOrdersUserId} has no refundable Paid orders in the last 90 days`;
      return;
    }

    const rows = orders
      .map((order) => {
        const product = this.getXPayOrderProductSummary(order);
        const paidAt = order.paid_at ? this.formatDateTime(new Date(order.paid_at)) : "-";
        const createdAt = order.created_at
          ? this.formatDateTime(new Date(order.created_at))
          : "-";
        return `
          <tr class="border-b align-top">
            <td class="py-3 pr-3">
              <div class="break-all font-medium text-gray-900">${this.escapeHTML(order.out_trade_no || "-")}</div>
              <div class="text-xs text-gray-500">ID: ${this.escapeHTML(String(order.id || "-"))}</div>
            </td>
            <td class="py-3 pr-3">${this.formatFenCurrency(order.amount || 0)}</td>
            <td class="py-3 pr-3">${this.escapeHTML(product.name || order.description || "-")}</td>
            <td class="py-3 pr-3">${this.escapeHTML(order.pay_method || "-")}</td>
            <td class="py-3 pr-3">${this.escapeHTML(paidAt)}</td>
            <td class="py-3 pr-3">${this.escapeHTML(createdAt)}</td>
            <td class="py-3 pr-3 text-right">
              <button class="btn-outline" data-admin-refund-select-order data-order-id="${this.escapeHTML(String(order.id || ""))}">Select</button>
            </td>
          </tr>
        `;
      })
      .join("");

    container.innerHTML = `
      <div class="mb-2 text-sm text-gray-600">
        Refundable Paid orders for user ${this.escapeHTML(this.adminRefundUserOrdersUserId)} in the last 90 days: ${orders.length}
      </div>
      <div class="overflow-x-auto">
        <table class="w-full text-sm">
          <thead>
            <tr class="border-b text-left text-gray-500">
              <th class="py-2 pr-3">Order</th>
              <th class="py-2 pr-3">Amount</th>
              <th class="py-2 pr-3">Product</th>
              <th class="py-2 pr-3">Pay Method</th>
              <th class="py-2 pr-3">Paid At</th>
              <th class="py-2 pr-3">Created At</th>
              <th class="py-2 pr-3 text-right">Action</th>
            </tr>
          </thead>
          <tbody>${rows}</tbody>
        </table>
      </div>
      ${
        this.adminRefundUserOrdersNextCursor
          ? `<div class="mt-3"><button class="btn-outline" data-admin-refund-load-more>Load More</button></div>`
          : ""
      }
    `;
  }

  selectAdminRefundOrderFromList(orderId) {
    const order = this.adminRefundUserOrders.find(
      (item) => String(item.id || "") === String(orderId || ""),
    );
    if (!order) {
      this.showNotification("Selected order was not found", "warning");
      return;
    }

    this.adminRefundLookupSeq += 1;
    this.adminRefundOrder = order;
    const outTradeNoInput = document.getElementById("adminRefundOutTradeNo");
    const orderIdInput = document.getElementById("adminRefundOrderId");
    if (outTradeNoInput) outTradeNoInput.value = order.out_trade_no || "";
    if (orderIdInput) orderIdInput.value = String(order.id || "");
    this.renderAdminRefundOrder(order);
    this.updateAdminRefundPreview();
    this.stopAdminRefundPolling();
    this.showNotification("Order selected; you can continue with refund", "success");
  }

  async loadAdminRefundUserOrders({ cursor = null, append = false, button = null } = {}) {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("Cannot look up user orders because payments are unavailable on this site.", "warning");
      return;
    }

    const userIdInput = document.getElementById("adminRefundUserId");
    const activeButton = button || document.getElementById("loadAdminRefundUserOrders");
    const userId = (userIdInput?.value || "").trim();
    if (!userId) {
      this.showNotification("Enter a user ID first", "warning");
      return;
    }

    const userIdNumber = Number(userId);
    if (!Number.isInteger(userIdNumber) || userIdNumber <= 0) {
      this.showNotification("User ID must be a positive integer", "warning");
      return;
    }

    this.setLoadingState(activeButton, true, "Loading...");
    try {
      const params = new URLSearchParams({
        user_id: String(userIdNumber),
        days: "90",
        limit: "100",
      });
      if (cursor) params.set("cursor", String(cursor));
      const res = await fetch(`${this.xpayBaseUrl}/admin/orders/list?${params.toString()}`, {
        headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
      });
      if (!res.ok) {
        throw new Error(await this.readErrorMessage(res, `User order lookup failed (${res.status})`));
      }
      const data = await res.json();
      const orders = Array.isArray(data.orders) ? data.orders : [];
      this.adminRefundUserOrdersUserId = String(userIdNumber);
      this.adminRefundUserOrders = append
        ? [...this.adminRefundUserOrders, ...orders]
        : orders;
      this.adminRefundUserOrdersNextCursor = data.has_more ? data.next_cursor || null : null;
      this.renderAdminRefundUserOrders();
      this.showNotification("User orders loaded", "success");
    } catch (error) {
      if (!append) {
        this.adminRefundUserOrders = [];
        this.adminRefundUserOrdersNextCursor = null;
        this.adminRefundUserOrdersUserId = "";
      }
      this.renderAdminRefundUserOrders();
      this.showNotification(error.message || "User order lookup failed", "error");
    } finally {
      this.setLoadingState(activeButton, false);
    }
  }

  updateAdminRefundPreview() {
    const preview = document.getElementById("adminRefundPreview");
    const amountInput = document.getElementById("adminRefundAmount");
    const order = this.adminRefundOrder;
    if (!preview) return;

    if (!order) {
      preview.textContent = "The refund estimate and reclaim summary will appear here after order lookup.";
      return;
    }

    if (this.getAdminRefundOrderStatus(order) !== "paid") {
      preview.textContent = "The current order status is not Paid, so a gateway refund cannot be triggered.";
      return;
    }

    const totalFen = Number(order.amount || 0);
    const feeBps = this.getAdminRefundFeeBps(order);
    const maxActualFen = totalFen - Math.round((totalFen * feeBps) / 10000);
    const amountRaw = amountInput?.value?.trim() || "";
    const actualRefundFen = amountRaw
      ? this.parseYuanInputToFen(amountInput.value)
      : maxActualFen;
    if (!actualRefundFen || actualRefundFen <= 0 || actualRefundFen > maxActualFen) {
      preview.textContent = `Actual refund must be within 0 ~ ${this.formatFenCurrency(maxActualFen)}.`;
      return;
    }
    const requestedFen = amountRaw
      ? this.getRequestedRefundFenForActual(actualRefundFen, totalFen, feeBps)
      : totalFen;
    if (!requestedFen) {
      preview.textContent = "This actual refund cannot be matched exactly with the current fee rate.";
      return;
    }
    const feeFen = requestedFen - actualRefundFen;
    if (this.isUnformedGroupBuyOrder(order) && requestedFen !== totalFen) {
      preview.textContent = "Unlaunched group buys only support full no-fee refunds.";
      return;
    }
    const estimatedReclaimFen = totalFen
      ? Math.round(
          (Math.round(Number(order.credit_amount || 0) * 100) * requestedFen) / totalFen,
        )
      : 0;
    const backendNote = this.isUnformedGroupBuyOrder(order)
      ? "Unlaunched group-buy refunds are handled by the backend as full no-fee refunds. "
      : amountRaw
        ? "A manual amount means actual gateway refund; if credit is insufficient for the corresponding reclaim, the backend rejects it instead of lowering the amount. "
        : "Blank requests the maximum refundable amount; for subscriptions or insufficient credit, the backend prorates by currently reclaimable credit. ";

    preview.textContent =
      `Refund base ${this.formatFenCurrency(requestedFen)} · Estimated fee ${this.formatFenCurrency(feeFen)} · ` +
      `Estimated actual refund ${this.formatFenCurrency(actualRefundFen)} · Estimated credit reclaim ${this.formatFenCurrency(estimatedReclaimFen)}. ` +
      `${backendNote}The backend remains the source of truth.`;
  }

  stopAdminRefundPolling() {
    if (this.adminRefundPollTimer) {
      clearInterval(this.adminRefundPollTimer);
      this.adminRefundPollTimer = null;
    }
    this.adminRefundPollUntil = 0;
  }

  startAdminRefundPolling(durationMs = 10 * 60 * 1000) {
    this.stopAdminRefundPolling();
    if (this.currentTab !== "config") return;
    this.adminRefundPollUntil = Date.now() + durationMs;
    this.adminRefundPollTimer = setInterval(() => {
      const status = this.getAdminRefundOrderStatus(this.adminRefundOrder);
      if (
        this.currentTab !== "config" ||
        Date.now() >= this.adminRefundPollUntil ||
        status !== "refunding"
      ) {
        this.stopAdminRefundPolling();
        return;
      }
      if (this.adminRefundLookupInFlight) return;
      void this.loadAdminRefundOrder({ quiet: true });
    }, this.adminRefundPollIntervalMs);
  }

  async loadAdminRefundOrder({ quiet = false } = {}) {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("Cannot look up refund orders because payments are unavailable on this site.", "warning");
      return;
    }

    const outTradeNoInput = document.getElementById("adminRefundOutTradeNo");
    const orderIdInput = document.getElementById("adminRefundOrderId");
    const button = document.getElementById("loadAdminRefundOrder");
    const outTradeNo = (outTradeNoInput?.value || "").trim();
    const orderId = (orderIdInput?.value || "").trim();
    if (!outTradeNo && !orderId) {
      this.showNotification("Enter an order number or order ID first", "warning");
      return;
    }

    const lookupSeq = ++this.adminRefundLookupSeq;
    const isStale = () => lookupSeq !== this.adminRefundLookupSeq;
    this.adminRefundLookupButtonSeq = lookupSeq;
    this.adminRefundLookupInFlight = true;
    this.setLoadingState(button, true, "Loading...");
    const controller = new AbortController();
    const timeoutId = setTimeout(() => controller.abort(), ADMIN_REFUND_LOOKUP_TIMEOUT_MS);
    try {
      const previousStatus = this.getAdminRefundOrderStatus(this.adminRefundOrder);
      const params = new URLSearchParams();
      if (outTradeNo) {
        params.set("out_trade_no", outTradeNo);
      } else {
        params.set("order_id", orderId);
      }
      const res = await fetch(`${this.xpayBaseUrl}/admin/orders/get?${params.toString()}`, {
        headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
        signal: controller.signal,
      });
      if (!res.ok) {
        throw new Error(await this.readErrorMessage(res, `Lookup failed (${res.status})`));
      }
      const order = await res.json();
      if (isStale()) return;
      this.adminRefundOrder = order;
      const nextStatus = this.getAdminRefundOrderStatus(order);
      if (outTradeNoInput) outTradeNoInput.value = order.out_trade_no || outTradeNo;
      if (orderIdInput) orderIdInput.value = String(order.id || orderId || "");
      this.renderAdminRefundOrder(order);
      this.updateAdminRefundPreview();
      if (nextStatus === "refunding" && Date.now() < this.adminRefundPollUntil) {
        this.startAdminRefundPolling(this.adminRefundPollUntil - Date.now());
      } else {
        this.stopAdminRefundPolling();
        if (
          nextStatus === "refunded" &&
          this.revenueHasLoaded &&
          previousStatus !== "refunded"
        ) {
          void this.loadRevenueStats({ quiet: true });
        }
      }
      if (!quiet) {
        this.showNotification("Order details loaded", "success");
      }
    } catch (rawError) {
      if (isStale()) return;
      const error =
        rawError?.name === "AbortError" ? new Error("Lookup timed out, please try again") : rawError;
      this.adminRefundOrder = null;
      this.stopAdminRefundPolling();
      this.renderAdminRefundOrder(null);
      this.updateAdminRefundPreview();
      if (!quiet) {
        this.showNotification(error.message || "Lookup failed", "error");
      }
    } finally {
      clearTimeout(timeoutId);
      if (this.adminRefundLookupButtonSeq === lookupSeq) {
        this.adminRefundLookupInFlight = false;
        this.setLoadingState(button, false);
      }
    }
  }

  async submitAdminRefund() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("Cannot trigger refunds because payments are unavailable on this site.", "warning");
      return;
    }
    // Snapshot the order: a late lookup response may replace adminRefundOrder while the
    // confirm dialog is open, and the gateway refunds purely by order_id.
    const order = this.adminRefundOrder;
    if (!order) {
      this.showNotification("Load an order before triggering a refund", "warning");
      return;
    }
    if (this.getAdminRefundOrderStatus(order) !== "paid") {
      this.showNotification("The current order status cannot trigger a gateway refund", "warning");
      return;
    }

    const amountInput = document.getElementById("adminRefundAmount");
    const reasonInput = document.getElementById("adminRefundReason");
    const preview = document.getElementById("adminRefundPreview");
    const button = document.getElementById("submitAdminRefund");
    const amountRaw = (amountInput?.value || "").trim();
    const reason = (reasonInput?.value || "").trim() || "Admin initiated gateway refund";
    if (amountRaw) {
      const actualRefundFen = this.parseYuanInputToFen(amountRaw);
      const totalFen = Number(order.amount || 0);
      const feeBps = this.getAdminRefundFeeBps(order);
      const requestedFen = actualRefundFen
        ? this.getRequestedRefundFenForActual(actualRefundFen, totalFen, feeBps)
        : null;
      if (!actualRefundFen || !requestedFen) {
        this.showNotification("Actual refund is invalid or exceeds the maximum refundable amount", "warning");
        return;
      }
      if (this.isUnformedGroupBuyOrder(order) && requestedFen !== totalFen) {
        this.showNotification("Unlaunched group buys only support full no-fee refunds", "warning");
        return;
      }
    }

    const confirmed = await this.confirmAction({
      title: "Confirm Gateway Refund",
      message:
        `Order ${order.out_trade_no} will trigger an original-route refund.` +
        `${preview?.textContent ? `\n${preview.textContent}` : ""}`,
      confirmText: "Refund Now",
      cancelText: "Cancel",
      variant: "danger",
    });
    if (!confirmed) return;
    if (this.adminRefundOrder !== order) {
      this.showNotification("The order changed; review it and start the refund again", "warning");
      return;
    }

    const payload = {
      order_id: Number(order.id),
      reason,
    };
    if (amountRaw) {
      payload.actual_refund_amount = Number.parseFloat(amountRaw);
      payload.actual_refund_amount_input = amountRaw;
    }

    this.setLoadingState(button, true, "Refunding...");
    try {
      const res = await fetch(`${this.xpayBaseUrl}/admin/orders/refund`, {
        method: "POST",
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify(payload),
      });
      if (!res.ok) {
        throw new Error(await this.readErrorMessage(res, `Refund failed (${res.status})`));
      }
      const data = await res.json();
      const noticeType = data.status === "SUCCESS" ? "success" : "info";
      const requestedAmount =
        data.requested_refund_amount == null
          ? "unknown"
          : this.formatFenCurrency(data.requested_refund_amount);
      this.showNotification(
        `Refund submitted: refund base ${requestedAmount}, actual refund ${this.formatFenCurrency(data.refund_amount)}, fee ${this.formatFenCurrency(data.fee_amount)}, status ${data.status}`,
        noticeType,
      );
      this.adminRefundPollUntil = Date.now() + 10 * 60 * 1000;
      await this.loadAdminRefundOrder({ quiet: true });
    } catch (error) {
      this.showNotification(error.message || "Refund failed", "error");
    } finally {
      this.setLoadingState(button, false);
    }
  }

  async quickAuthCheck() {
    const savedKey = this.getStoredApiKey();
    if (!savedKey || !savedKey.startsWith("sk-Xvs") || savedKey.length !== 51) {
      return "not-logged-in";
    }
    const cachedUser = this.getCachedUserInfo();
    if (cachedUser && this.isCacheValid(cachedUser.timestamp)) {
      this.currentApiKey = savedKey;
      const balanceUpdatedAt = this.getCachedBalanceUpdatedAt(cachedUser);
      this.applyCurrentUser(cachedUser.user, {
        cache: false,
        balanceFresh: this.isBalanceCacheFresh(balanceUpdatedAt),
        balanceFreshAt: balanceUpdatedAt,
      });
      return "logged-in";
    }
    return "need-verify";
  }

  getCachedUserInfo() {
    try {
      const cached = sessionStorage.getItem("xai-admin-user-cache");
      if (cached) {
        return JSON.parse(cached);
      }
    } catch {}
    return null;
  }

  setCachedUserInfo(user) {
    try {
      sessionStorage.setItem(
        "xai-admin-user-cache",
        JSON.stringify({
          user,
          timestamp: Date.now(),
          balanceUpdatedAt: this.lastBalanceUpdate || 0,
        }),
      );
    } catch {}
  }

  isCacheValid(timestamp) {
    return Date.now() - timestamp < 24 * 60 * 60 * 1000;
  }

  getCachedBalanceUpdatedAt(cachedUser) {
    const updatedAt = Number(cachedUser?.balanceUpdatedAt);
    return Number.isFinite(updatedAt) ? updatedAt : 0;
  }

  isBalanceCacheFresh(timestamp) {
    const updatedAt = Number(timestamp) || 0;
    return (
      updatedAt > 0 &&
      Date.now() - updatedAt < ADMIN_USER_BALANCE_CACHE_TTL_MS
    );
  }

  isCurrentUserBalanceFresh() {
    return this.isBalanceCacheFresh(this.lastBalanceUpdate);
  }

  normalizeOptionalNumber(value) {
    const number = Number(value);
    return Number.isFinite(number) ? number : null;
  }

  buildCurrentUserFromStatus(data) {
    return {
      id: data.id,
      dna: data.dna,
      name: data.name,
      email: data.email,
      alias: data.alias,
      balance: data.balance,
      factor: data.factor,
      manage: data.manage === true,
      owner: data.owner === true,
    };
  }

  getCurrentUserCacheKey(user = this.currentUser) {
    if (!user || user.id === undefined || user.id === null) return "";
    return String(user.id);
  }

  applyCurrentUser(
    user,
    { cache = true, balanceFresh = true, balanceFreshAt = Date.now() } = {},
  ) {
    const previousUserKey = this.getCurrentUserCacheKey();
    const nextUserKey = this.getCurrentUserCacheKey(user);
    if (previousUserKey && nextUserKey && previousUserKey !== nextUserKey) {
      this.currentUserStatusPromise = null;
      this.currentUserStatusRequestSeq += 1;
      this.lastBalanceUpdate = 0;
    }

    this.currentUser = user;
    this.isRootUser = user?.dna === ".";
    if (balanceFresh && this.normalizeOptionalNumber(user?.balance) !== null) {
      this.lastBalanceUpdate = balanceFreshAt || Date.now();
    }
    if (cache) {
      this.setCachedUserInfo(user);
    }
    this.updateUserInfo();
    this.toggleXPaySections();
  }

  async refreshUserBalanceIfStale() {
    if (!this.currentApiKey || !this.currentUser) return null;
    if (this.isCurrentUserBalanceFresh()) return this.currentUser;
    return this.refreshUserBalance();
  }

  async refreshUserBalance({ force = false } = {}) {
    if (!this.currentApiKey) return null;
    if (!force && this.isCurrentUserBalanceFresh()) return this.currentUser;
    if (!force && this.currentUserStatusPromise) {
      return this.currentUserStatusPromise;
    }

    const requestSeq = this.currentUserStatusRequestSeq + 1;
    this.currentUserStatusRequestSeq = requestSeq;
    const request = fetch(this.getApiUrl("status"), {
      headers: { Authorization: `Bearer ${this.currentApiKey}` },
      cache: "no-store",
    })
      .then((response) => {
        if (!response.ok) {
          throw new Error(`Failed to refresh balance (${response.status})`);
        }
        return response.json();
      })
      .then((data) => {
        if (requestSeq !== this.currentUserStatusRequestSeq) {
          return this.currentUser;
        }
        if (data.owner !== true && data.manage !== true) {
          return this.currentUser;
        }
        this.applyCurrentUser(this.buildCurrentUserFromStatus(data), {
          cache: true,
          balanceFresh: true,
          balanceFreshAt: Date.now(),
        });
        return this.currentUser;
      })
      .catch((error) => {
        if (requestSeq === this.currentUserStatusRequestSeq) {
          console.warn("Failed to refresh admin user balance:", error);
        }
        return this.currentUser;
      })
      .finally(() => {
        if (this.currentUserStatusPromise === request) {
          this.currentUserStatusPromise = null;
        }
      });
    this.currentUserStatusPromise = request;
    return request;
  }

  removeLoader() {
    const loader = document.getElementById("initialLoader");
    if (loader) {
      loader.classList.add("fade-out");
      setTimeout(() => {
        loader.remove();
      }, 300);
    }
  }

  // Loads a script the first time something needs it. The page names each one
  // in a <meta data-lazy-script> tag, where its ?v= is stamped with the rest
  // of the assets. A failed load is forgotten, so the next caller tries again.
  loadLazyScript(name) {
    this.lazyScripts ||= new Map();
    let pending = this.lazyScripts.get(name);
    if (!pending) {
      pending = new Promise((resolve, reject) => {
        const src = document.querySelector(
          `meta[data-lazy-script="${name}"]`,
        )?.dataset.src;
        if (!src) {
          reject(new Error(`No lazy script named ${name}`));
          return;
        }
        const script = document.createElement("script");
        script.src = src;
        script.onload = () => resolve();
        script.onerror = () => {
          this.lazyScripts.delete(name);
          script.remove();
          reject(new Error(`Failed to load ${src}`));
        };
        document.head.append(script);
      });
      this.lazyScripts.set(name, pending);
    }
    return pending;
  }

  // Chart.js, drawing text in the page's typeface and ink rather than its own
  // Helvetica and #666.
  async loadChartLibrary() {
    await this.loadLazyScript("chart");
    if (this.chartDefaultsApplied) return;
    this.chartDefaultsApplied = true;
    const rootStyle = getComputedStyle(document.documentElement);
    Chart.defaults.font.family = getComputedStyle(document.body).fontFamily;
    Chart.defaults.color = rootStyle.getPropertyValue("--gray-500").trim() || "#64748b";
    Chart.defaults.borderColor = rootStyle.getPropertyValue("--gray-200").trim() || "#e2e8f0";
  }

  completeInitialization() {
    this.bindEvents();
    if (!this.currentApiKey) {
      this.autoLogin();
    }
  }

  async autoLogin() {
    const savedKey = this.getStoredApiKey();
    if (savedKey && savedKey.startsWith("sk-Xvs") && savedKey.length === 51) {
      try {
        const isValid = await this.validateApiKey(savedKey);
        if (isValid) {
          this.setCachedUserInfo(this.currentUser);
          this.showMainApp();
          this.removeLoader();
          return;
        }
      } catch (error) {
        console.error("Auto login failed:", error);
      }
    }
    this.showLoginPage();
    this.removeLoader();
  }

  bindEvents() {
    document
      .getElementById("loginForm")
      .addEventListener("submit", (e) => this.handleLogin(e));
    document
      .getElementById("logoutButton")
      .addEventListener("click", () => this.handleLogout({ reloadPage: true }));
    document.querySelectorAll(".tab-button").forEach((button) => {
      button.addEventListener("click", () =>
        this.switchTab(button.dataset.tab),
      );
    });
    this.bindModalEvents();
    this.bindNewsEvents();
    this.bindProviderEvents();
    this.bindConfigEvents();
    this.bindRevenueEvents();
    this.bindSignupEvents();
    this.bindModelLimitPresets();
    this.bindBalanceRefreshEvents();
  }

  bindBalanceRefreshEvents() {
    const refreshIfVisible = () => {
      if (document.hidden) return;
      void this.refreshUserBalanceIfStale();
    };
    window.addEventListener("focus", refreshIfVisible);
    document.addEventListener("visibilitychange", () => {
      if (document.hidden) return;
      refreshIfVisible();
      // The provider poll skipped its turns while the page was hidden.
      if (this.currentTab === "provider" && !this.providerRefreshInFlight) {
        this.providerRefreshInFlight = true;
        this.refreshProviderData()
          .catch(() => {})
          .finally(() => {
            this.providerRefreshInFlight = false;
          });
      }
    });
  }

  // sidebar is fixed collapsed; no toggle bindings needed

  bindSignupEvents() {
    const showSignupLink = document.getElementById("showSignup");
    const showLoginLink = document.getElementById("showLogin");
    const signupForm = document.getElementById("signupForm");
    const backToLoginBtn = document.getElementById("backToLogin");
    showSignupLink.addEventListener("click", (e) => {
      e.preventDefault();
      this.showSignupForm();
    });
    showLoginLink.addEventListener("click", (e) => {
      e.preventDefault();
      this.showLoginForm();
    });
    backToLoginBtn.addEventListener("click", () => {
      this.showLoginForm();
    });
    signupForm.addEventListener("submit", (e) => this.handleSignup(e));
    this.applyReferralFeatureVisibility();
  }

  bindRevenueEvents() {
    document.querySelectorAll("[data-revenue-days]").forEach((button) => {
      button.addEventListener("click", () => {
        const days = Number.parseInt(button.dataset.revenueDays || "", 10);
        if (!Number.isFinite(days) || days <= 0) return;
        this.revenueCurrentRange = { days };
        this.syncRevenuePresetButtons();
        this.syncRevenueDateInputs();
        this.loadRevenueStats();
      });
    });

    document.querySelectorAll("[data-revenue-preset]").forEach((button) => {
      button.addEventListener("click", () => {
        switch (button.dataset.revenuePreset) {
          case "yesterday":
            this.revenueCurrentRange = {
              ...this.getYesterdayRange(),
              preset: "yesterday",
            };
            break;
          case "current-month":
            this.revenueCurrentRange = this.getDefaultRevenueRange();
            break;
          case "previous-month":
            this.revenueCurrentRange = {
              ...this.getPreviousNaturalMonthRange(),
              preset: "previous-month",
            };
            break;
          default:
            return;
        }
        this.syncRevenuePresetButtons();
        this.syncRevenueDateInputs();
        this.loadRevenueStats();
      });
    });

    document
      .getElementById("refreshRevenueStats")
      ?.addEventListener("click", () => this.loadRevenueStats());

    document
      .getElementById("applyRevenueDateRange")
      ?.addEventListener("click", () => this.applyRevenueDateRange());

    document.getElementById("revenueTenantScope")?.addEventListener("change", () => {
      this.revenueHasLoaded = false;
      this.loadRevenueStats();
    });

    document
      .querySelectorAll("[data-revenue-metric]")
      .forEach((button) => {
        button.addEventListener("click", () => {
          const metric = button.dataset.revenueMetric || "net";
          this.revenueTrendMetric = metric;
          this.syncRevenueTrendMetricButtons();
          this.renderRevenueTrendChart();
        });
      });
  }

  bindModelLimitPresets() {
    const container = document.getElementById("modelLimitPresets");
    const textarea = document.querySelector('textarea[name="MODEL_LIMITS"]');

    if (!container || !textarea) return;

    container.addEventListener("click", (e) => {
      const btn = e.target.closest("[data-model-preset]");
      if (!btn) return;

      const preset = this.getModelLimitPreset(btn.dataset.modelPreset);
      if (!preset) return;

      textarea.value = preset.value;
      textarea.focus();
      textarea.setSelectionRange(textarea.value.length, textarea.value.length);
      this.animateModelLimitFill(textarea);

      if (preset.toast) {
        this.showNotification(preset.toast, "success");
      }
    });
  }

  getModelLimitPreset(key) {
    const base4o = {
      rpm: 500,
      rph: 10000,
      rpd: 100000,
      tpm: 50000,
      tph: 1000000,
      tpd: 10000000,
    };

    const mini = {
      rpm: 800,
      rph: 16000,
      rpd: 160000,
      tpm: 80000,
      tph: 1600000,
      tpd: 16000000,
    };

    const presets = {
      gpt4o: {
        value: JSON.stringify({ "gpt-6.2-sol": base4o }, null, 2),
        toast: "Filled gpt-6.2-sol model limits template.",
      },
      gpt4oMiniCombo: {
        value: JSON.stringify(
          {
            "gpt-6.2-sol": base4o,
            "gpt-6-luna": mini,
          },
          null,
          2,
        ),
        toast: "Filled gpt-6.2-sol + gpt-6-luna model limits.",
      },
      clear: {
        value: "*",
        toast: 'Will submit "*" to clear model limits.',
      },
    };

    return presets[key];
  }

  animateModelLimitFill(target) {
    target.classList.remove("input-just-filled");
    void target.offsetWidth;
    target.classList.add("input-just-filled");
    setTimeout(() => target.classList.remove("input-just-filled"), 600);
  }

  showSignupForm() {
    const loginForm = document.getElementById("loginForm");
    const signupForm = document.getElementById("signupForm");
    const loginSwitch = document.querySelector(".auth-switch");
    const signupSwitch = document.getElementById("showLoginLink");
    const successDiv = document.getElementById("signupSuccess");
    successDiv.classList.add("hidden");
    loginForm.classList.add("hidden");
    signupForm.classList.remove("hidden");
    signupForm.classList.add("auth-form-transition");
    this.prefillSignupReferralCode();
    loginSwitch.style.display = "none";
    signupSwitch.style.display = "block";
  }

  showLoginForm() {
    const loginForm = document.getElementById("loginForm");
    const signupForm = document.getElementById("signupForm");
    const loginSwitch = document.querySelector(".auth-switch");
    const signupSwitch = document.getElementById("showLoginLink");
    const loginHeader = document.querySelector(".login-header p");
    const successDiv = document.getElementById("signupSuccess");
    successDiv.classList.add("hidden");
    signupForm.classList.add("hidden");
    loginForm.classList.remove("hidden");
    loginForm.classList.add("auth-form-transition");
    signupSwitch.style.display = "none";
    loginSwitch.style.display = "block";
    if (loginHeader) {
      loginHeader.textContent = "Admin Console";
    }
  }

  async handleSignup(e) {
    e.preventDefault();
    const form = e.target;
    const submitButton = form.querySelector('button[type="submit"]');
    const email = form.signupEmail.value.trim();
    const referralCode = this.referralEnabled
      ? String(form.signupReferralCode?.value || "").trim()
      : "";
    if (!this.isValidEmail(email)) {
      this.showNotification("Please enter a valid email address", "error");
      return;
    }
    this.setLoadingState(submitButton, true, "Sending...");
    try {
      const payload = { email };
      if (referralCode) {
        payload.referral_code = referralCode;
      }
      const response = await fetch(this.getApiUrl("signup"), {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
        },
        body: JSON.stringify(payload),
      });
      const data = await response.json();
      if (data.success) {
        this.showSignupSuccess();
        form.reset();
        this.showNotification(
          "Verification code has been sent to your email",
          "success",
        );
      } else {
        let errorMessage = data.message;
        if (errorMessage === "Email already registered") {
          errorMessage =
            "This email is already registered, please use another email or log in directly";
        } else if (errorMessage === "invalid referral code") {
          errorMessage = "Invalid referral code";
        } else if (
          errorMessage === "Please wait before requesting another verification code"
        ) {
          errorMessage = "Please wait at least 2 minutes between verification emails";
        }
        this.showNotification(
          errorMessage || "Failed to send, please try again later",
          "error",
        );
      }
    } catch {
      this.showNotification(
        "Network error, please check your connection",
        "error",
      );
    } finally {
      this.setLoadingState(submitButton, false);
    }
  }

  showSignupSuccess() {
    const signupForm = document.getElementById("signupForm");
    const successDiv = document.getElementById("signupSuccess");
    const signupSwitch = document.getElementById("showLoginLink");
    signupForm.classList.add("hidden");
    successDiv.classList.remove("hidden");
    successDiv.classList.add("auth-form-transition");
    signupSwitch.style.display = "none";
  }

  isValidEmail(email) {
    const emailRegex = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
    return emailRegex.test(email);
  }

  bindProviderEvents() {
    const addProviderForm = document.getElementById("addProviderForm");
    if (addProviderForm) {
      this.addProviderFormRef = addProviderForm;
      addProviderForm.addEventListener("submit", (e) =>
        this.handleAddProvider(e),
      );
      this.setupProviderPresetSelector(addProviderForm);
      this.setupProviderLevelAutoFill(addProviderForm);
    }
    this.bindProviderListEvents();
  }

  setupProviderPresetSelector(form) {
    const presetSelect = form.querySelector('[name="providerPreset"]');
    const providerInput = form.provider;
    const nameInput = form.name;
    const secretInput = form.secretKey;
    const providerTypeSelect = form.providerType;
    const hintEl = form.querySelector("[data-provider-preset-hint]");

    if (
      !presetSelect ||
      !providerInput ||
      !secretInput ||
      !providerTypeSelect
    ) {
      return;
    }

    const defaultHint = hintEl ? hintEl.textContent.trim() : "";
    const defaultSecretPlaceholder =
      secretInput.getAttribute("placeholder") || "";

    const setHint = (text) => {
      if (!hintEl) return;
      hintEl.textContent = text || defaultHint;
    };

    const renderOptions = () => {
      presetSelect
        .querySelectorAll("option[data-dynamic='true']")
        .forEach((option) => option.remove());

      const fragment = document.createDocumentFragment();
      this.providerPresets.forEach((preset) => {
        const option = document.createElement("option");
        option.value = preset.id;
        option.textContent = preset.label;
        option.dataset.dynamic = "true";
        fragment.appendChild(option);
      });
      presetSelect.appendChild(fragment);
    };

    const findPresetById = (id) =>
      this.providerPresets.find((preset) => preset.id === id);

    const findPresetByValue = (value) => {
      const raw = value.trim();
      if (!raw) return null;
      const normalized = raw.toLowerCase();
      return (
        this.providerPresets.find((preset) => {
          if (typeof preset.match === "function") {
            try {
              return (
                preset.match(normalized) ||
                (preset.provider &&
                  normalized === preset.provider.toLowerCase())
              );
            } catch {
              return (
                preset.provider &&
                normalized === preset.provider.toLowerCase()
              );
            }
          }
          if (preset.provider) {
            return normalized === preset.provider.toLowerCase();
          }
          return false;
        }) || null
      );
    };

    const applyPreset = (preset, { overrideProviderValue = true } = {}) => {
      if (!preset) {
        secretInput.placeholder = defaultSecretPlaceholder;
        setHint("");
        return;
      }

      if (preset.provider && overrideProviderValue) {
        providerInput.value = preset.provider;
      }

      if (preset.name && !nameInput.value) {
        nameInput.value = preset.name;
      }

      if (preset.secretPlaceholder) {
        secretInput.placeholder = preset.secretPlaceholder;
      } else {
        secretInput.placeholder = defaultSecretPlaceholder;
      }

      const targetType = preset.providerType || "standard";
      if (providerTypeSelect.value !== targetType) {
        providerTypeSelect.value = targetType;
      }
      this.toggleProviderConfig(targetType);

      setHint(preset.hint || "");
      if (overrideProviderValue) {
        window.requestAnimationFrame(() => {
          providerInput.focus();
        });
      }
    };

    renderOptions();
    setHint("");

    presetSelect.addEventListener("change", () => {
      const preset = findPresetById(presetSelect.value);
      applyPreset(preset);
    });

    providerTypeSelect.addEventListener("change", () => {
      const selectedPreset = findPresetById(presetSelect.value);
      if (
        selectedPreset &&
        (selectedPreset.providerType || "standard") !== providerTypeSelect.value
      ) {
        // A manually changed type supersedes the preset; do not leave a stale
        // preset label attached to a different configuration type.
        presetSelect.value = "";
        secretInput.placeholder = defaultSecretPlaceholder;
        setHint("");
      }
    });

    providerInput.addEventListener("input", () => {
      const preset = findPresetByValue(providerInput.value);
      if (preset) {
        if (presetSelect.value !== preset.id) {
          presetSelect.value = preset.id;
        }
        applyPreset(preset, { overrideProviderValue: false });
      } else if (presetSelect.value !== "") {
        presetSelect.value = "";
        secretInput.placeholder = defaultSecretPlaceholder;
        setHint("");
      }
    });
  }

  setupProviderLevelAutoFill(form) {
    if (!form) return;
    const providerInput = form.provider;
    const nameInput = form.name;
    const levelInput = form.level;
    const presetSelect = form.querySelector('[name="providerPreset"]');
    if (!providerInput || !levelInput) return;

    const hintEl = form.querySelector('[data-level-autofill-hint]');
    if (hintEl && !hintEl.dataset.defaultHint) {
      hintEl.dataset.defaultHint = hintEl.textContent.trim();
    }

    const handleProviderRelatedChange = () => {
      if (levelInput.dataset.levelManual === "true") {
        const fingerprint = this.getCurrentProviderFingerprint(form);
        if (
          !fingerprint ||
          levelInput.dataset.levelManualFingerprint !== fingerprint
        ) {
          delete levelInput.dataset.levelManual;
          delete levelInput.dataset.levelManualFingerprint;
        }
      }
      this.tryAutoFillLevel(form);
    };

    providerInput.addEventListener("input", handleProviderRelatedChange);
    providerInput.addEventListener("change", handleProviderRelatedChange);
    if (nameInput) {
      nameInput.addEventListener("input", handleProviderRelatedChange);
      nameInput.addEventListener("change", handleProviderRelatedChange);
    }
    if (presetSelect) {
      presetSelect.addEventListener("change", handleProviderRelatedChange);
    }

    levelInput.addEventListener("input", () => {
      if (levelInput.dataset.autofill === "true") {
        delete levelInput.dataset.autofill;
        delete levelInput.dataset.autofillSource;
        delete levelInput.dataset.autofillFingerprint;
        this.updateLevelAutofillHint(form, null);
      }

      if (levelInput.value.trim() === "") {
        delete levelInput.dataset.levelManual;
        delete levelInput.dataset.levelManualFingerprint;
      } else {
        levelInput.dataset.levelManual = "true";
        levelInput.dataset.levelManualFingerprint =
          this.getCurrentProviderFingerprint(form) || "manual";
      }
    });

    form.addEventListener("reset", () => {
      delete levelInput.dataset.autofill;
      delete levelInput.dataset.autofillSource;
      delete levelInput.dataset.autofillFingerprint;
      delete levelInput.dataset.levelManual;
      delete levelInput.dataset.levelManualFingerprint;
      this.updateLevelAutofillHint(form, null);
      window.requestAnimationFrame(() => this.tryAutoFillLevel(form));
    });

    this.addProviderLevelAutofillHandler = () => this.tryAutoFillLevel(form);
    this.tryAutoFillLevel(form);
  }

  getCurrentProviderFingerprint(form) {
    if (!form) return "";
    const providerValue = form.provider ? form.provider.value : "";
    const nameValue = form.name ? form.name.value : "";
    const normalized = this.normalizeProviderValue(providerValue);
    if (normalized.exact) {
      return `provider:${normalized.exact}`;
    }
    const normalizedName = this.normalizeNameValue(nameValue);
    if (normalizedName) {
      return `name:${normalizedName}`;
    }
    return "";
  }

  tryAutoFillLevel(form) {
    if (!form || !this.providerLevelLookup) return;
    const levelInput = form.level;
    const providerInput = form.provider;
    if (!levelInput || !providerInput) return;

    const manualLocked =
      levelInput.dataset.levelManual === "true" &&
      levelInput.value.trim() !== "";
    if (manualLocked) {
      return;
    }

    const suggestion = this.getProviderLevelSuggestion({
      provider: providerInput.value,
      name: form.name ? form.name.value : "",
    });

    if (!suggestion) {
      if (levelInput.dataset.autofill === "true") {
        levelInput.value = "";
        delete levelInput.dataset.autofill;
        delete levelInput.dataset.autofillSource;
        delete levelInput.dataset.autofillFingerprint;
        this.updateLevelAutofillHint(form, null);
      }
      return;
    }

    const shouldApply =
      levelInput.value.trim() === "" ||
      levelInput.dataset.autofill === "true";

    if (!shouldApply) {
      return;
    }

    const newValue = String(suggestion.level);
    if (levelInput.value !== newValue) {
      levelInput.value = newValue;
    }

    levelInput.dataset.autofill = "true";
    levelInput.dataset.autofillSource = suggestion.source;
    levelInput.dataset.autofillFingerprint = suggestion.fingerprint || "";
    delete levelInput.dataset.levelManual;
    delete levelInput.dataset.levelManualFingerprint;
    this.updateLevelAutofillHint(form, suggestion);
  }

  triggerAddProviderLevelAutofill() {
    if (typeof this.addProviderLevelAutofillHandler === "function") {
      this.addProviderLevelAutofillHandler();
    } else if (this.addProviderFormRef) {
      this.tryAutoFillLevel(this.addProviderFormRef);
    }
  }

  getProviderLevelSuggestion({ provider, name }) {
    if (!this.providerLevelLookup) return null;
    const lookup = this.providerLevelLookup;
    const normalized = this.normalizeProviderValue(provider);

    if (normalized.exact && lookup.exact.has(normalized.exact)) {
      const record = lookup.exact.get(normalized.exact);
      return {
        ...record,
        source: "provider",
        fingerprint: `provider:${normalized.exact}`,
      };
    }

    if (normalized.host && lookup.host.has(normalized.host)) {
      const record = lookup.host.get(normalized.host);
      return {
        ...record,
        source: "provider-host",
        fingerprint: `host:${normalized.host}`,
      };
    }

    const normalizedName = this.normalizeNameValue(name);
    if (normalizedName && lookup.name.has(normalizedName)) {
      const record = lookup.name.get(normalizedName);
      return {
        ...record,
        source: "name",
        fingerprint: `name:${normalizedName}`,
      };
    }

    return null;
  }

  buildProviderLevelLookup(keys) {
    const lookup = this.createEmptyProviderLevelLookup();
    if (!Array.isArray(keys)) return lookup;

    keys.forEach((key) => {
      const levelValue = parseInt(key.Level, 10);
      if (Number.isNaN(levelValue)) {
        return;
      }

      if (key.Provider) {
        const normalized = this.normalizeProviderValue(key.Provider);
        if (normalized.exact) {
          const existing = lookup.exact.get(normalized.exact);
          if (!existing || levelValue < existing.level) {
            lookup.exact.set(normalized.exact, {
              level: levelValue,
              match: key.Provider,
            });
          }
        }

        if (normalized.host) {
          const existingHost = lookup.host.get(normalized.host);
          if (!existingHost || levelValue < existingHost.level) {
            lookup.host.set(normalized.host, {
              level: levelValue,
              match: normalized.host,
            });
          }
        }
      }

      if (key.Name) {
        const normalizedName = this.normalizeNameValue(key.Name);
        if (normalizedName) {
          const existingName = lookup.name.get(normalizedName);
          if (!existingName || levelValue < existingName.level) {
            lookup.name.set(normalizedName, {
              level: levelValue,
              match: key.Name,
            });
          }
        }
      }
    });

    return lookup;
  }

  createEmptyProviderLevelLookup() {
    return {
      exact: new Map(),
      host: new Map(),
      name: new Map(),
    };
  }

  normalizeProviderValue(value) {
    if (!value || typeof value !== "string") {
      return { exact: "", host: "" };
    }
    const trimmed = value.trim();
    if (!trimmed) {
      return { exact: "", host: "" };
    }
    const withoutTrailingSlash = trimmed.replace(/\/+$/, "");

    const parseUrl = (input) => {
      try {
        return new URL(input);
      } catch {
        return null;
      }
    };

    let parsed = parseUrl(withoutTrailingSlash);
    if (!parsed && !/^https?:\/\//i.test(withoutTrailingSlash)) {
      parsed = parseUrl(`https://${withoutTrailingSlash}`);
    }

    let exact = withoutTrailingSlash.toLowerCase();
    let host = "";

    if (parsed) {
      const pathname = parsed.pathname ? parsed.pathname.replace(/\/+$/, "") : "";
      exact = `${parsed.protocol}//${parsed.host}${pathname}`.toLowerCase();
      host = (parsed.host || "").toLowerCase();
    } else {
      const fallback = withoutTrailingSlash.replace(/^https?:\/\//i, "").toLowerCase();
      host = fallback.split(/[/?#]/)[0];
      exact = withoutTrailingSlash.toLowerCase();
    }

    return { exact, host };
  }

  normalizeNameValue(value) {
    if (!value || typeof value !== "string") return "";
    return value.trim().toLowerCase();
  }

  updateLevelAutofillHint(form, suggestion) {
    if (!form) return;
    const hintEl = form.querySelector('[data-level-autofill-hint]');
    if (!hintEl) return;

    const defaultText =
      hintEl.dataset.defaultHint ||
      "Keep the same Level across identical providers to rotate/switch smoothly. We'll auto-fill when a matching provider is detected.";
    hintEl.dataset.defaultHint = defaultText;

    if (!suggestion) {
      hintEl.textContent = defaultText;
      return;
    }

    let targetLabel = suggestion.match || "existing provider";
    if (suggestion.source === "provider-host") {
      targetLabel = suggestion.match ? `domain ${suggestion.match}` : "matching domain";
    } else if (suggestion.source === "name") {
      targetLabel = suggestion.match ? `name ${suggestion.match}` : "matching name";
    }

    hintEl.textContent = `Level ${suggestion.level} auto-filled based on ${targetLabel}. Feel free to adjust.`;
  }

  toggleProviderConfig(providerType) {
    const azureConfig = document.getElementById("azureConfig");
    const vertexConfig = document.getElementById("vertexConfig");

    azureConfig.classList.add("hidden");
    vertexConfig.classList.add("hidden");

    if (providerType === "azure") {
      azureConfig.classList.remove("hidden");
    } else if (providerType === "vertex") {
      vertexConfig.classList.remove("hidden");
    }
  }

  toggleEditProviderConfig(providerType) {
    const editAzureConfig = document.getElementById("editAzureConfig");
    const editVertexConfig = document.getElementById("editVertexConfig");

    if (editAzureConfig) editAzureConfig.classList.add("hidden");
    if (editVertexConfig) editVertexConfig.classList.add("hidden");

    if (providerType === "azure") {
      if (editAzureConfig) editAzureConfig.classList.remove("hidden");
    } else if (providerType === "vertex") {
      if (editVertexConfig) editVertexConfig.classList.remove("hidden");
    }
  }

  bindNewsEvents() {
    const newsForm = document.getElementById("newsForm");
    if (newsForm) {
      newsForm.addEventListener("submit", (e) => this.handleCreateNews(e));
    }
    const clearBtn = document.getElementById("newsHistoryClear");
    if (clearBtn) {
      clearBtn.addEventListener("click", () => this.clearNewsHistory());
    }
    this.renderNewsHistory();
  }

  bindConfigEvents() {
    const configForm = document.getElementById("configForm");
    if (configForm) {
      configForm.addEventListener("submit", (e) => this.handleSaveConfig(e));
    }
    // Pricing events
    const loadPricingBtn = document.getElementById("loadPricingBtn");
    const savePricingBtn = document.getElementById("savePricingBtn");
    const clearPricingBtn = document.getElementById("clearPricingBtn");
    const pricingJSON = document.getElementById("pricingJSON");
    const pricingModelCategory = document.getElementById("pricingModelCategory");
    const pricingModelName = document.getElementById("pricingModelName");
    const loadModelPricingBtn = document.getElementById("loadModelPricingBtn");
    const previewModelPricingBtn = document.getElementById("previewModelPricingBtn");
    const fillModelPricingTemplateBtn = document.getElementById("fillModelPricingTemplateBtn");
    const saveModelPricingBtn = document.getElementById("saveModelPricingBtn");
    const deleteModelPricingBtn = document.getElementById("deleteModelPricingBtn");
    const loadSubBtn = document.getElementById("loadSubscriptionPlans");
    const saveSubBtn = document.getElementById("saveSubscriptionPlans");
    const catalogTenantScope = document.getElementById("catalogTenantScope");
    const subTextarea = document.getElementById("subscriptionPlansJSON");
    const loadPaygBtn = document.getElementById("loadPaygProducts");
    const savePaygBtn = document.getElementById("savePaygProducts");
    const paygTextarea = document.getElementById("paygProductsJSON");
    const loadAddonBtn = document.getElementById("loadAddonProducts");
    const saveAddonBtn = document.getElementById("saveAddonProducts");
    const addonTextarea = document.getElementById("addonProductsJSON");
    const loadServiceBtn = document.getElementById("loadServiceProducts");
    const saveServiceBtn = document.getElementById("saveServiceProducts");
    const serviceTextarea = document.getElementById("serviceProductsJSON");
    const loadServiceOrdersBtn = document.getElementById("loadServiceOrders");
    const serviceOrdersContainer = document.getElementById("serviceOrdersContainer");
    const loadInvoiceRequestsBtn = document.getElementById("loadInvoiceRequests");
    const invoiceTenantScope = document.getElementById("invoiceTenantScope");
    const invoiceRequestsContainer = document.getElementById("invoiceRequestsContainer");
    const loadGroupBuysBtn = document.getElementById("loadGroupBuys");
    const groupBuyContainer = document.getElementById("groupBuyContainer");
    const loadAdminRefundOrderBtn = document.getElementById("loadAdminRefundOrder");
    const loadAdminRefundUserOrdersBtn = document.getElementById("loadAdminRefundUserOrders");
    const adminRefundUserOrdersContainer = document.getElementById("adminRefundUserOrdersContainer");
    const submitAdminRefundBtn = document.getElementById("submitAdminRefund");
    const adminRefundAmountInput = document.getElementById("adminRefundAmount");
    if (loadPricingBtn)
      loadPricingBtn.addEventListener("click", () => this.loadPricing());
    if (savePricingBtn)
      savePricingBtn.addEventListener("click", () => this.savePricing());
    if (clearPricingBtn)
      clearPricingBtn.addEventListener("click", () => this.clearPricing());
    if (pricingJSON)
      pricingJSON.addEventListener("input", () => this.updatePricingStats());
    if (pricingModelCategory)
      pricingModelCategory.addEventListener("change", () => {
        this.updatePricingModelPlaceholder();
        this.clearPricingModelPreview();
      });
    if (pricingModelName)
      pricingModelName.addEventListener("input", () => this.clearPricingModelPreview());
    if (loadModelPricingBtn)
      loadModelPricingBtn.addEventListener("click", () =>
        this.loadSingleModelPricing(loadModelPricingBtn),
      );
    if (previewModelPricingBtn)
      previewModelPricingBtn.addEventListener("click", () =>
        this.refreshPricingModelPreview(previewModelPricingBtn),
      );
    if (fillModelPricingTemplateBtn)
      fillModelPricingTemplateBtn.addEventListener("click", () => this.fillPricingModelTemplate());
    if (saveModelPricingBtn)
      saveModelPricingBtn.addEventListener("click", () =>
        this.saveSingleModelPricing(saveModelPricingBtn),
      );
    if (deleteModelPricingBtn)
      deleteModelPricingBtn.addEventListener("click", () =>
        this.deleteSingleModelPricing(deleteModelPricingBtn),
      );
    if (catalogTenantScope)
      catalogTenantScope.addEventListener("change", () => {
        void this.loadSubscriptionPlans();
        void this.loadPaygProducts();
        void this.loadAddonProducts();
        void this.loadServiceProducts();
      });
    if (loadSubBtn)
      loadSubBtn.addEventListener("click", () => this.loadSubscriptionPlans());
    if (saveSubBtn)
      saveSubBtn.addEventListener("click", () => this.saveSubscriptionPlans());
    if (subTextarea)
      subTextarea.addEventListener("input", () => this.updateSubscriptionStats());
    if (loadPaygBtn)
      loadPaygBtn.addEventListener("click", () => this.loadPaygProducts());
    if (savePaygBtn)
      savePaygBtn.addEventListener("click", () => this.savePaygProducts());
    if (paygTextarea)
      paygTextarea.addEventListener("input", () => this.updatePaygStats());
    if (loadAddonBtn)
      loadAddonBtn.addEventListener("click", () => this.loadAddonProducts());
    if (saveAddonBtn)
      saveAddonBtn.addEventListener("click", () => this.saveAddonProducts());
    if (addonTextarea)
      addonTextarea.addEventListener("input", () => this.updateAddonStats());
    if (loadServiceBtn)
      loadServiceBtn.addEventListener("click", () => this.loadServiceProducts());
    if (saveServiceBtn)
      saveServiceBtn.addEventListener("click", () => this.saveServiceProducts());
    if (serviceTextarea)
      serviceTextarea.addEventListener("input", () => this.updateServiceStats());
    if (loadServiceOrdersBtn)
      loadServiceOrdersBtn.addEventListener("click", () => this.loadServiceOrders());
    if (loadInvoiceRequestsBtn)
      loadInvoiceRequestsBtn.addEventListener("click", () => this.loadInvoiceRequests());
    if (invoiceTenantScope)
      invoiceTenantScope.addEventListener("change", () => {
        void this.loadInvoiceRequests();
        void this.loadInvoicePendingCount();
      });
    if (loadGroupBuysBtn)
      loadGroupBuysBtn.addEventListener("click", () => this.loadGroupBuys());
    if (loadAdminRefundOrderBtn)
      loadAdminRefundOrderBtn.addEventListener("click", () => this.loadAdminRefundOrder());
    if (loadAdminRefundUserOrdersBtn)
      loadAdminRefundUserOrdersBtn.addEventListener("click", () =>
        this.loadAdminRefundUserOrders(),
      );
    if (submitAdminRefundBtn)
      submitAdminRefundBtn.addEventListener("click", () => this.submitAdminRefund());
    if (adminRefundAmountInput)
      adminRefundAmountInput.addEventListener("input", () => this.updateAdminRefundPreview());
    if (serviceOrdersContainer) {
      serviceOrdersContainer.addEventListener("click", (event) => {
        const deliverButton = event.target.closest("[data-deliver-service-order]");
        if (deliverButton) {
          const row = deliverButton.closest("[data-service-order]");
          if (!row) return;
          const orderId = row.dataset.serviceOrder;
          const deliveryContent = row.querySelector("[data-service-delivery-content]")?.value || "";
          this.deliverServiceOrder(orderId, deliveryContent, deliverButton);
          return;
        }

        const button = event.target.closest("[data-save-service-order]");
        if (!button) return;
        const row = button.closest("[data-service-order]");
        if (!row) return;
        const orderId = row.dataset.serviceOrder;
        const serviceStatus = row.querySelector("[data-service-status]")?.value || "";
        this.updateServiceOrderStatus(orderId, serviceStatus, button);
      });
    }
    if (invoiceRequestsContainer) {
      invoiceRequestsContainer.addEventListener("click", (event) => {
        const copyButton = event.target.closest("[data-copy-invoice-info]");
        if (copyButton) {
          this.copyInvoiceRequestInfo(copyButton.dataset.copyInvoiceInfo);
          return;
        }
        const button = event.target.closest("[data-complete-invoice]");
        if (!button) return;
        const row = button.closest("[data-invoice-request]");
        if (!row) return;
        const requestId = row.dataset.invoiceRequest;
        const tenantCode = row.dataset.invoiceTenant || "";
        const invoiceUrl = row.querySelector("[data-invoice-url]")?.value || "";
        this.completeInvoiceRequest(requestId, invoiceUrl, tenantCode, button);
      });
    }
    if (groupBuyContainer) {
      groupBuyContainer.addEventListener("click", (event) => {
        const refundButton = event.target.closest("[data-refund-expired-group-buy]");
        if (refundButton && !refundButton.disabled) {
          const row = refundButton.closest("[data-group-buy]");
          if (!row) return;
          this.refundExpiredGroupBuy(row.dataset.groupBuy, refundButton);
          return;
        }

        const button = event.target.closest("[data-launch-group-buy]");
        if (!button || button.disabled) return;
        const row = button.closest("[data-group-buy]");
        if (!row) return;
        this.launchGroupBuy(row.dataset.groupBuy, button);
      });
    }
    if (adminRefundUserOrdersContainer) {
      adminRefundUserOrdersContainer.addEventListener("click", (event) => {
        const selectButton = event.target.closest("[data-admin-refund-select-order]");
        if (selectButton) {
          this.selectAdminRefundOrderFromList(selectButton.dataset.orderId);
          return;
        }

        const loadMoreButton = event.target.closest("[data-admin-refund-load-more]");
        if (loadMoreButton) {
          this.loadAdminRefundUserOrders({
            cursor: this.adminRefundUserOrdersNextCursor,
            append: true,
            button: loadMoreButton,
          });
        }
      });
    }
    this.bindPricingPresets();
    this.updatePricingModelPlaceholder();
    this.updateSubscriptionStats();
    this.updatePaygStats();
    this.updateAddonStats();
    this.updateServiceStats();
  }

  getStoredApiKey() {
    return (
      sessionStorage.getItem("xai-admin-api-key") ||
      localStorage.getItem("xai-admin-api-key")
    );
  }

  setStoredApiKey(apiKey) {
    sessionStorage.setItem("xai-admin-api-key", apiKey);
    localStorage.setItem("xai-admin-api-key", apiKey);
  }

  getLogoutStorageKeys() {
    return [
      "xai-admin-api-key",
      "xai-admin-user-cache",
    ];
  }

  clearLogoutStorage() {
    const keys = this.getLogoutStorageKeys();
    [sessionStorage, localStorage].forEach((storage) => {
      keys.forEach((key) => {
        try {
          storage.removeItem(key);
        } catch {}
      });
    });
  }

  resetLoginForm() {
    const loginForm = document.getElementById("loginForm");
    if (loginForm) {
      loginForm.reset();
    }
  }

  bindModalEvents() {
    const closeModal = document.getElementById("closeModal");
    const modal = document.getElementById("resultModal");
    closeModal.addEventListener("click", () => this.hideModal());
    modal.addEventListener("click", (e) => {
      if (e.target === modal) this.hideModal();
    });
    const editModal = document.getElementById("editKeyModal");
    if (editModal) {
      editModal.addEventListener("click", (e) => {
        if (
          e.target === editModal ||
          e.target.closest?.("[data-close-edit-key]")
        ) {
          this.closeEditKeyModal();
        }
      });
      editModal.addEventListener("change", (e) => {
        const select = e.target.closest?.("[data-edit-provider-config]");
        if (select) {
          this.toggleEditProviderConfig(select.value);
        }
      });
      const editModalCloseBtn = editModal.querySelector(".modal-close");
      if (editModalCloseBtn) {
        editModalCloseBtn.addEventListener("click", () =>
          this.closeEditKeyModal(),
        );
      }
    }
    document.addEventListener("keydown", (e) => {
      const confirmModal = document.getElementById("confirmModal");
      if (confirmModal && !confirmModal.classList.contains("hidden")) {
        return;
      }
      if (e.key === "Tab") {
        if (editModal && !editModal.classList.contains("hidden")) {
          this.trapDialogFocus(e, editModal);
        } else if (!modal.classList.contains("hidden")) {
          this.trapDialogFocus(e, modal);
        }
      }
      if (e.key === "Escape") {
        if (!modal.classList.contains("hidden")) {
          this.hideModal();
        }
        if (editModal && !editModal.classList.contains("hidden")) {
          this.closeEditKeyModal();
        }
      }
    });
  }

  async validateApiKey(apiKey) {
    try {
      const response = await fetch(this.getApiUrl("status"), {
        headers: { Authorization: `Bearer ${apiKey}` },
        cache: "no-store",
      });
      if (response.ok) {
        const data = await response.json();
        if (data.owner === true || data.manage === true) {
          this.currentApiKey = apiKey;
          this.applyCurrentUser(this.buildCurrentUserFromStatus(data), {
            cache: false,
          });
          return true;
        } else {
          console.warn("Access denied");
          return false;
        }
      }
    } catch (error) {
      console.error("XAI API Key validation error:", error);
    }
    return false;
  }

  async handleLogin(e) {
    e.preventDefault();
    const form = e.target;
    const submitButton = form.querySelector('button[type="submit"]');
    const apiKey = form.loginKey.value.trim();
    if (!apiKey.startsWith("sk-Xvs") || apiKey.length !== 51) {
      this.showNotification("XAI API Key format is incorrect", "error");
      return;
    }
    this.setLoadingState(submitButton, true, "Verifying...");
    try {
      const isValid = await this.validateApiKey(apiKey);
      if (isValid) {
        this.setStoredApiKey(apiKey);
        this.setCachedUserInfo(this.currentUser);
        this.showMainApp();
      } else {
        throw new Error("XAI API Key has no system configuration permission");
      }
    } catch (error) {
      this.showNotification(error.message || "Login failed", "error");
    } finally {
      this.setLoadingState(submitButton, false);
    }
  }

  handleLogout({ reloadPage = false } = {}) {
    this.stopProviderAutoRefresh();
    this.stopAdminRefundPolling();
    this.adminRefundLookupSeq += 1;
    this.destroyRevenueCharts();
    this.clearLogoutStorage();
    this.clearNewsHistory();
    if (reloadPage) {
      window.location.reload();
      return;
    }
    this.currentApiKey = null;
    this.currentUser = null;
    this.currentUserStatusPromise = null;
    this.currentUserStatusRequestSeq += 1;
    this.lastBalanceUpdate = 0;
    this.isRootUser = false;
    this.globalStickyScheduler = false;
    this.stickyLevels = new Set();
    this.stickyConfigReady = false;
    this.lastProviderKeys = [];
    this.providerLevelGroups = [];
    this.providerKeyCounts = new Map();
    this.expandedProviderLevels = new Set();
    this.revenueStatsData = null;
    this.revenueCurrentRange = this.getDefaultRevenueRange();
    this.revenueTrendMetric = "net";
    this.revenueHasLoaded = false;
    this.adminRefundOrder = null;
    this.toggleXPaySections();
    this.resetLoginForm();
    this.showLoginPage();
  }

  showLoginPage() {
    document.getElementById("loginPage").classList.remove("hidden");
    document.getElementById("mainApp").classList.add("hidden");
    document.getElementById("loginKey").focus();
  }

  showMainApp() {
    document.getElementById("loginPage").classList.add("hidden");
    document.getElementById("mainApp").classList.remove("hidden");
    void this.refreshUserBalanceIfStale();
  }

  updateUserInfo() {
    const userInfoElement = document.getElementById("userInfo");
    if (!userInfoElement) return;
    if (this.currentUser) {
      const displayName = String(
        this.currentUser.alias || this.currentUser.name || "",
      );
      const badgeText = this.isRootUser ? "R" : "A";
      const userId =
        this.currentUser.id !== undefined && this.currentUser.id !== null
          ? String(this.currentUser.id).trim()
          : "";
      userInfoElement.innerHTML = `
			<div class="user-info-card">
			<span class="root-badge">${badgeText}</span>
			<div class="user-info-content">
			<div class="user-name-row">
			${userId ? `<span class="user-id-text">${this.escapeHTML(userId)}</span>` : ""}
			<div class="user-name">${this.escapeHTML(displayName)}</div>
			</div>
			<div class="user-balance">${this.formatNumber(this.currentUser.balance, "currency")}</div>
			</div>
				</div>
				`;
    }
  }

  switchTab(tabName) {
    this.currentTab = tabName;
    document.querySelectorAll(".tab-button").forEach((button) => {
      button.classList.toggle("active", button.dataset.tab === tabName);
    });
    document.querySelectorAll(".tab-content").forEach((content) => {
      content.classList.add("hidden");
    });
    document.getElementById(`${tabName}Tab`).classList.remove("hidden");
    if (tabName !== "provider") {
      this.stopProviderAutoRefresh();
    }
    if (tabName !== "config") {
      this.stopAdminRefundPolling();
    }
    switch (tabName) {
      case "api":
        break;
      case "revenue":
        this.syncRevenuePresetButtons();
        this.syncRevenueDateInputs();
        if (!this.revenueHasLoaded) {
          this.loadRevenueStats();
        } else {
          this.renderRevenueStats(this.revenueStatsData);
        }
        break;
      case "logs":
        if (!this.logsData) {
          setTimeout(() => this.loadLogs(), 100);
        }
        break;
      case "news":
        this.renderNewsHistory();
        break;
      case "provider":
        this.startProviderAutoRefresh();
        this.refreshProviderData()
          .catch(() => {
            this.showNotification("Failed to load Provider data", "error");
          });
        break;
      case "config":
        this.loadConfig();
        break;
    }
    void this.refreshUserBalanceIfStale();
  }

  startProviderAutoRefresh() {
    this.stopProviderAutoRefresh();
    this.providerRefreshTimer = setInterval(() => {
      // Nobody is looking at a hidden page; it refreshes when it is shown again.
      if (document.hidden || this.providerRefreshInFlight) {
        return;
      }
      this.providerRefreshInFlight = true;
      this.refreshProviderData()
        .catch(() => {
          // Silent fail to avoid noisy notifications during polling
        })
        .finally(() => {
          this.providerRefreshInFlight = false;
        });
    }, this.providerRefreshIntervalMs);
  }

  stopProviderAutoRefresh() {
    if (this.providerRefreshTimer) {
      clearInterval(this.providerRefreshTimer);
      this.providerRefreshTimer = null;
    }
    this.providerRefreshInFlight = false;
  }

  normalizeProviderLevelValue(level) {
    const parsed = Number.parseInt(level, 10);
    if (Number.isFinite(parsed)) {
      return String(parsed);
    }
    return String(level ?? "");
  }

  setProviderLevelExpanded(level, expanded) {
    const normalizedLevel = this.normalizeProviderLevelValue(level);
    if (!normalizedLevel) {
      return;
    }
    if (expanded) {
      this.expandedProviderLevels.add(normalizedLevel);
    } else {
      this.expandedProviderLevels.delete(normalizedLevel);
    }
  }

  isProviderLevelExpanded(level) {
    return this.expandedProviderLevels.has(
      this.normalizeProviderLevelValue(level),
    );
  }

  pruneExpandedProviderLevels(keys) {
    const availableLevels = new Set(
      (Array.isArray(keys) ? keys : []).map((key) =>
        this.normalizeProviderLevelValue(key.Level),
      ),
    );
    this.expandedProviderLevels.forEach((level) => {
      if (!availableLevels.has(level)) {
        this.expandedProviderLevels.delete(level);
      }
    });
  }

  // The text an agent is handed: the address, the key signed in with, and where to read.
  async copyAgentPrompt() {
    const prompt = document.getElementById("agentPrompt").textContent;
    await this.copyToClipboard(
      prompt.replace("sk-Xvs...", this.currentApiKey || "sk-Xvs..."),
      { successMessage: "Copied. Paste it to your agent", errorMessage: "Copy failed" },
    );
  }

  async copyCode(type) {
    const codeElement = document.getElementById(`${type}-code`);
    if (!codeElement) {
      this.showNotification("Code block not found", "error");
      return;
    }

    const code = codeElement.textContent || codeElement.innerText || "";
    await this.copyToClipboard(code, {
      successMessage: "Code copied to clipboard",
      errorMessage: "Copy failed",
    });
  }

  formatObjectToString(obj, separator = "=", sortType = "none") {
    if (!obj || typeof obj !== "object") return "";
    let entries = Object.entries(obj);
    switch (sortType) {
      case "alphabetical":
        entries.sort((a, b) => a[0].localeCompare(b[0]));
        break;
      case "byValue":
        entries.sort((a, b) => {
          if (typeof a[1] === "number" && typeof b[1] === "number") {
            return a[1] - b[1];
          }
          return String(a[1]).localeCompare(String(b[1]));
        });
        break;
      default:
        break;
    }
    return entries
      .map(([key, value]) => `${key}${separator}${value}`)
      .join(",");
  }

  formatAutoMappingMessage(autoMapping) {
    if (!autoMapping) return "";
    const added = autoMapping.added || [];
    const removed = autoMapping.removed || [];
    const parts = [];
    if (Array.isArray(added) && added.length > 0) {
      parts.push(`Added patterns: ${added.join(", ")}`);
    }
    if (Array.isArray(removed) && removed.length > 0) {
      parts.push(`Cleaned up: ${removed.join(", ")}`);
    }
    return parts.join(" | ");
  }

  formatSetToString(set) {
    if (!set || typeof set !== "object") return "";
    if (Array.isArray(set)) {
      return set.join(",");
    }
    return Object.keys(set).join(",");
  }

  detectLevelMapperConflicts(rawValue) {
    if (!rawValue || typeof rawValue !== "string") return [];

    const pairs = rawValue
      .split(/[,，;]+/)
      .map((pair) => pair.trim())
      .filter(Boolean);

    const seen = new Map();
    const conflicts = [];

    pairs.forEach((pair, index) => {
      const [model, level] = pair.split("=");
      if (!model || !level) return;

      const modelKey = model.trim();
      const levelValue = level.trim();
      if (!modelKey || !levelValue) return;

      const previous = seen.get(modelKey);
      if (previous && previous.level !== levelValue) {
        conflicts.push({
          model: modelKey,
          previous: previous.level,
          current: levelValue,
          order: index,
        });
      }

      seen.set(modelKey, { level: levelValue, order: index });
    });

    return conflicts;
  }

  // Generic key-value pair parser
  parseKeyValuePairs(rawValue) {
    if (!rawValue || typeof rawValue !== "string") return [];

    return rawValue
      .split(/[,，;]+/)
      .map((pair) => pair.trim())
      .filter(Boolean)
      .map((pair) => {
        const [key, value] = pair.split("=").map((s) => s.trim());
        return key && value ? { key, value } : null;
      })
      .filter(Boolean);
  }

  // Detect MODEL_MAPPER conflicts (duplicate mappings and circular references)
  detectModelMapperConflicts(rawValue) {
    const pairs = this.parseKeyValuePairs(rawValue);
    if (pairs.length === 0) return { duplicates: [], cycles: [] };

    // Detect duplicate mappings
    const seen = new Map();
    const duplicates = [];

    pairs.forEach((pair) => {
      const previous = seen.get(pair.key);
      if (previous && previous !== pair.value) {
        duplicates.push({
          model: pair.key,
          previous: previous,
          current: pair.value,
        });
      }
      seen.set(pair.key, pair.value);
    });

    // Detect circular references
    const cycles = [];
    const mapping = new Map(pairs.map((p) => [p.key, p.value]));
    const processedNodes = new Set();

    pairs.forEach((pair) => {
      if (processedNodes.has(pair.key)) {
        return;
      }

      const visited = new Set();
      let current = pair.key;

      while (mapping.has(current)) {
        if (visited.has(current)) {
          // Found a cycle - collect all nodes in the cycle
          const cycle = [current];
          let next = mapping.get(current);
          while (next !== current) {
            cycle.push(next);
            next = mapping.get(next);
          }

          // Canonicalize cycle: find the lexicographically smallest node as the start
          const minNode = cycle.reduce((min, node) =>
            node.localeCompare(min) < 0 ? node : min
          );
          const minIndex = cycle.indexOf(minNode);
          const canonicalCycle = [
            ...cycle.slice(minIndex),
            ...cycle.slice(0, minIndex),
          ];

          cycles.push({
            canonical: canonicalCycle.join(" → ") + ` → ${minNode}`,
            nodes: new Set(cycle),
          });

          // Mark all nodes in the cycle as processed
          cycle.forEach((node) => processedNodes.add(node));
          break;
        }
        visited.add(current);
        current = mapping.get(current);
      }
    });

    // Deduplicate cycles using canonical representation
    const uniqueCycles = Array.from(
      new Map(cycles.map((c) => [c.canonical, c.canonical])).values(),
    );

    return { duplicates, cycles: uniqueCycles };
  }

  // Detect SWITCH_OVER conflicts (duplicate mappings, self-references and circular references)
  detectSwitchOverConflicts(rawValue) {
    const pairs = this.parseKeyValuePairs(rawValue);
    if (pairs.length === 0)
      return { duplicates: [], selfReferences: [], cycles: [] };

    // Detect duplicate mappings
    const seen = new Map();
    const duplicates = [];

    pairs.forEach((pair) => {
      const previous = seen.get(pair.key);
      if (previous && previous !== pair.value) {
        duplicates.push({
          group: pair.key,
          previous: previous,
          current: pair.value,
        });
      }
      seen.set(pair.key, pair.value);
    });

    // Detect self-references
    const selfReferences = pairs
      .filter((pair) => pair.key === pair.value)
      .map((pair) => ({ group: pair.key }));

    // Detect circular references
    const cycles = [];
    const mapping = new Map(pairs.map((p) => [p.key, p.value]));
    const processedNodes = new Set();

    pairs.forEach((pair) => {
      if (processedNodes.has(pair.key)) {
        return;
      }

      const visited = new Set();
      let current = pair.key;

      while (mapping.has(current)) {
        if (visited.has(current)) {
          // Found a cycle - collect all nodes in the cycle
          const cycle = [current];
          let next = mapping.get(current);
          while (next !== current) {
            cycle.push(next);
            next = mapping.get(next);
          }

          // Canonicalize cycle: find the lexicographically smallest node as the start
          const minNode = cycle.reduce((min, node) =>
            node.localeCompare(min) < 0 ? node : min
          );
          const minIndex = cycle.indexOf(minNode);
          const canonicalCycle = [
            ...cycle.slice(minIndex),
            ...cycle.slice(0, minIndex),
          ];

          cycles.push({
            canonical: canonicalCycle.join(" → ") + ` → ${minNode}`,
            nodes: new Set(cycle),
          });

          // Mark all nodes in the cycle as processed
          cycle.forEach((node) => processedNodes.add(node));
          break;
        }
        visited.add(current);
        current = mapping.get(current);
      }
    });

    // Deduplicate cycles using canonical representation
    const uniqueCycles = Array.from(
      new Map(cycles.map((c) => [c.canonical, c.canonical])).values(),
    );

    return { duplicates, selfReferences, cycles: uniqueCycles };
  }

  // Detect MODEL_FAILOVER conflicts (duplicate mappings and circular references)
  detectModelFailoverConflicts(rawValue) {
    // MODEL_FAILOVER has same validation logic as MODEL_MAPPER
    return this.detectModelMapperConflicts(rawValue);
  }

  async loadConfig() {
    const form = document.getElementById("configForm");
    const submitButton = form.querySelector('button[type="submit"]');

    form.querySelectorAll("input, textarea, select").forEach((field) => {
      if (field.name) {
        field.value = "";
      }
      field.disabled = true;
    });

    // Reset load state
    this.configLoadSuccess = false;
    this.initialConfigValues = {};

    try {
      const response = await fetch(this.getApiUrl("config"), {
        headers: { Authorization: `Bearer ${this.currentApiKey}` },
      });
      if (!response.ok) {
        throw new Error(`Failed to load config (${response.status})`);
      }
      const data = await response.json();
      if (data.success && data.configs) {
        // Config fields that need initial value tracking
        const trackEmptyFields = [
          "MODEL_MAPPER",
          "MODEL_FAILOVER",
          "LEVEL_MAPPER",
          "SWITCH_OVER",
          "STICKY_LEVELS",
          "RESOURCES",
          "MODEL_LIMITS",
          "EMAIL_SENDER",
          "SIGNUP_ALLOW_DOMAINS",
          "SIGNUP_DENY_DOMAINS",
        ];

        Object.entries(data.configs).forEach(([key, value]) => {
          const field = form.elements[key];
          if (field) {
            let formattedValue = "";

            switch (key) {
              case "MODEL_MAPPER":
              case "MODEL_FAILOVER":
                formattedValue = this.formatObjectToString(
                  value,
                  "=",
                  "alphabetical",
                );
                field.value = formattedValue;
                break;
              case "LEVEL_MAPPER":
                formattedValue = this.formatObjectToString(value, "=", "byValue");
                field.value = formattedValue;
                break;
              case "SWITCH_OVER":
                formattedValue = this.formatObjectToString(value);
                field.value = formattedValue;
                break;
              case "STICKY_LEVELS":
                formattedValue = this.formatStickyLevelsDisplay(value);
                field.value = formattedValue;
                break;
              case "RESOURCES":
                formattedValue = this.formatSetToString(value);
                field.value = formattedValue;
                break;
              case "MODEL_LIMITS":
                formattedValue = this.formatModelLimits(value);
                field.value = formattedValue;
                break;
              default:
                formattedValue = value || "";
                field.value = formattedValue;
            }

            // Record initial value (for change comparison)
            if (trackEmptyFields.includes(key)) {
              this.initialConfigValues[key] = formattedValue;
            }
          }
        });

        this.applyStickySchedulingSettings(data.configs, { refreshProviderList: true });

        if (form.elements["EMAIL_PASS"]) {
          form.elements["EMAIL_PASS"].value = "";
        }

        this.configLoadSuccess = true; // Mark load as successful
        this.showNotification("Config loaded successfully", "success");
      }
    } catch (error) {
      this.showNotification(error.message || "Failed to load config", "error");
      this.configLoadSuccess = false; // Ensure state is false on failure
    } finally {
      // Only enable form if load was successful
      if (this.configLoadSuccess) {
        form.querySelectorAll("input, textarea, select").forEach((field) => {
          field.disabled = false;
        });
        this.toggleXPaySections();
        this.updateStickyLevelsVisibility(form);
      } else {
        // On load failure, disable submit button and update text
        if (submitButton) {
          submitButton.disabled = true;
          const originalText = submitButton.querySelector('.btn-text');
          if (originalText) {
            originalText.textContent = "Config load failed, cannot save";
          }
        }
        // Keep other fields disabled
      }
    }
  }

  async handleSaveConfig(e) {
    e.preventDefault();
    const form = e.target;
    const submitButton = form.querySelector('button[type="submit"]');

    // Safety check: Reject submission if config was never successfully loaded
    if (!this.configLoadSuccess) {
      this.showNotification("Please load config successfully before saving", "error");
      return;
    }

    const configs = {};
    const emptyKeys = []; // Track fields that were cleared
    const formData = new FormData(form);

    // Config fields that need to track empty values
    const trackEmptyFields = [
      "MODEL_MAPPER",
      "MODEL_FAILOVER",
      "LEVEL_MAPPER",
      "SWITCH_OVER",
      "STICKY_LEVELS",
      "RESOURCES",
      "MODEL_LIMITS",
      "EMAIL_SENDER",
      "SIGNUP_ALLOW_DOMAINS",
      "SIGNUP_DENY_DOMAINS",
    ];

    for (const [key, value] of formData.entries()) {
      const trimmedValue = value.trim();

      if (trackEmptyFields.includes(key)) {
        const initialValue = this.initialConfigValues[key] || "";

        if (trimmedValue === "") {
          if (initialValue !== "") {
            // Changed from value to empty → needs deletion
            emptyKeys.push(key);
          }
          // If initialValue is also empty, it was never set, no need to delete
        } else {
          // Has value → needs update
          configs[key] = trimmedValue;
        }
      } else {
        // Other fields: update if not empty
        if (trimmedValue !== "") {
          configs[key] = trimmedValue;
        }
      }
    }

    if (Object.keys(configs).length === 0 && emptyKeys.length === 0) {
      this.showNotification("No config changes detected", "info");
      return;
    }

    // Apply unified formatting
    try {
      // JSON field formatting
      if (configs["MODEL_LIMITS"]) {
        configs["MODEL_LIMITS"] = this.formatModelLimitsInput(
          configs["MODEL_LIMITS"],
        );
      }
      // Key=Value field formatting
      if (configs["MODEL_MAPPER"]) {
        configs["MODEL_MAPPER"] = this.formatKeyValue(configs["MODEL_MAPPER"]);
      }
      if (configs["SWITCH_OVER"]) {
        configs["SWITCH_OVER"] = this.formatKeyValue(configs["SWITCH_OVER"]);
      }
      if (configs["MODEL_FAILOVER"]) {
        configs["MODEL_FAILOVER"] = this.formatKeyValue(configs["MODEL_FAILOVER"]);
      }
      if (configs["LEVEL_MAPPER"]) {
        configs["LEVEL_MAPPER"] = this.formatKeyValue(configs["LEVEL_MAPPER"]);
      }
      if (configs["STICKY_LEVELS"]) {
        configs["STICKY_LEVELS"] = this.formatStickyLevelsInput(configs["STICKY_LEVELS"]);
      }

      // Comma-separated list formatting
      if (configs["RESOURCES"]) {
        configs["RESOURCES"] = this.formatCommaSeparated(configs["RESOURCES"]);
      }
    } catch (e) {
      this.showNotification("Configuration format error: " + e.message, "error");
      return;
    }

    // Validate LEVEL_MAPPER (Model Level Grouping)
    if (configs["LEVEL_MAPPER"]) {
      const conflicts = this.detectLevelMapperConflicts(configs["LEVEL_MAPPER"]);
      if (conflicts.length > 0) {
        const details = conflicts
          .map(
            (conflict) =>
              `${conflict.model}: ${conflict.previous} → ${conflict.current}`,
          )
          .join("\n");
        const confirmed = await this.confirmAction({
          title: "Level Mapping Conflict",
          message: `[Model Level Grouping] Detected duplicate model pattern mappings to different Levels (later entry takes effect):\n\n${details}\n\nContinue saving?`,
          confirmText: "Save Anyway",
          cancelText: "Cancel",
        });
        if (!confirmed) {
          this.showNotification("Save cancelled", "info");
          return;
        }
      }
    }

    // Validate MODEL_MAPPER (Model Mapping)
    if (configs["MODEL_MAPPER"]) {
      const result = this.detectModelMapperConflicts(configs["MODEL_MAPPER"]);
      const issues = [];

      if (result.duplicates.length > 0) {
        const details = result.duplicates
          .map((d) => `  • ${d.model}: ${d.previous} → ${d.current}`)
          .join("\n");
        issues.push(`[Duplicate Mapping] Later entry takes effect:\n${details}`);
      }

      if (result.cycles.length > 0) {
        const details = result.cycles
          .map((c) => `  • ${c}`)
          .join("\n");
        issues.push(`[Circular Reference] May cause infinite mapping:\n${details}`);
      }

      if (issues.length > 0) {
        const confirmed = await this.confirmAction({
          title: "Model Mapping Issues",
          message: `[Model Mapping] Detected the following issues:\n\n${issues.join(
            "\n\n",
          )}\n\n${
            result.cycles.length > 0
              ? "⚠️ Circular reference may cause system errors!\n\n"
              : ""
          }Continue saving?`,
          confirmText: "Save Anyway",
          cancelText: "Cancel",
          variant: result.cycles.length > 0 ? "danger" : "primary",
        });
        if (!confirmed) {
          this.showNotification("Save cancelled", "info");
          return;
        }
      }
    }

    // Validate SWITCH_OVER (Model Group Switching)
    if (configs["SWITCH_OVER"]) {
      const result = this.detectSwitchOverConflicts(configs["SWITCH_OVER"]);
      const issues = [];

      if (result.duplicates.length > 0) {
        const details = result.duplicates
          .map((d) => `  • Group ${d.group}: ${d.previous} → ${d.current}`)
          .join("\n");
        issues.push(`[Duplicate Mapping] Later entry takes effect:\n${details}`);
      }

      if (result.selfReferences.length > 0) {
        const details = result.selfReferences
          .map((s) => `  • Group ${s.group} switches to itself`)
          .join("\n");
        issues.push(`[Self-Reference] Group cannot switch to itself:\n${details}`);
      }

      if (result.cycles.length > 0) {
        const details = result.cycles
          .map((c) => `  • ${c}`)
          .join("\n");
        issues.push(`[Circular Reference] May cause infinite switching:\n${details}`);
      }

      if (issues.length > 0) {
        const confirmed = await this.confirmAction({
          title: "Group Switching Issues",
          message: `[Model Group Switching] Detected the following issues:\n\n${issues.join(
            "\n\n",
          )}\n\n${
            result.selfReferences.length > 0 || result.cycles.length > 0
              ? "⚠️ Self-reference/circular reference will cause switching failure!\n\n"
              : ""
          }Continue saving?`,
          confirmText: "Save Anyway",
          cancelText: "Cancel",
          variant:
            result.selfReferences.length > 0 || result.cycles.length > 0
              ? "danger"
              : "primary",
        });
        if (!confirmed) {
          this.showNotification("Save cancelled", "info");
          return;
        }
      }
    }

    // Validate MODEL_FAILOVER (Model Failover Switching)
    if (configs["MODEL_FAILOVER"]) {
      const result = this.detectModelFailoverConflicts(configs["MODEL_FAILOVER"]);
      const issues = [];

      if (result.duplicates.length > 0) {
        const details = result.duplicates
          .map((d) => `  • ${d.model}: ${d.previous} → ${d.current}`)
          .join("\n");
        issues.push(`[Duplicate Mapping] Later entry takes effect:\n${details}`);
      }

      if (result.cycles.length > 0) {
        const details = result.cycles
          .map((c) => `  • ${c}`)
          .join("\n");
        issues.push(`[Circular Reference] May cause infinite switching:\n${details}`);
      }

      if (issues.length > 0) {
        const confirmed = await this.confirmAction({
          title: "Model Failover Issues",
          message: `[Model Failover Switching] Detected the following issues:\n\n${issues.join(
            "\n\n",
          )}\n\n${
            result.cycles.length > 0
              ? "⚠️ Circular reference may cause system errors!\n\n"
              : ""
          }Continue saving?`,
          confirmText: "Save Anyway",
          cancelText: "Cancel",
          variant: result.cycles.length > 0 ? "danger" : "primary",
        });
        if (!confirmed) {
          this.showNotification("Save cancelled", "info");
          return;
        }
      }
    }

    this.setLoadingState(submitButton, true, "Saving...");

    let cleared = [];
    try {
      // 1. Delete cleared fields first
      if (emptyKeys.length > 0) {
        const deleteResponse = await fetch(this.getApiUrl("config"), {
          method: "DELETE",
          headers: {
            Authorization: `Bearer ${this.currentApiKey}`,
            "Content-Type": "application/json",
          },
          body: JSON.stringify({ keys: emptyKeys }),
        });
        await this.checkConfigResponse(deleteResponse, ({ success, deleted }) => {
          cleared = success ? emptyKeys : emptyKeys.filter((key) => Array.isArray(deleted) && deleted.includes(key));
          for (const key of cleared) this.initialConfigValues[key] = "";
        });
      }

      // 2. Save non-empty configs
      if (Object.keys(configs).length > 0) {
        const response = await fetch(this.getApiUrl("config"), {
          method: "PUT",
          headers: {
            Authorization: `Bearer ${this.currentApiKey}`,
            "Content-Type": "application/json",
          },
          body: JSON.stringify(configs),
        });
        await this.checkConfigResponse(response, ({ updated }) => {
          for (const key of trackEmptyFields) {
            if (typeof updated?.[key] === "string") this.initialConfigValues[key] = updated[key];
          }
        });
      }

      // 3. Reload config
      await this.loadConfig();

      // 4. Show success message
      const actions = [];
      if (emptyKeys.length > 0) actions.push(`cleared ${emptyKeys.length} item(s)`);
      if (Object.keys(configs).length > 0) actions.push(`saved ${Object.keys(configs).length} item(s)`);
      this.showNotification(`Config updated successfully (${actions.join(", ")})`, "success");
    } catch (error) {
      const prefix = cleared.length ? `Cleared ${cleared.join(", ")}. ` : "";
      this.showNotification(prefix + (error.message || "Failed to save config"), "error");
    } finally {
      this.setLoadingState(submitButton, false);
    }
  }

  buildProviderKeysUrl({ keyId = null, fields = "summary" } = {}) {
    const url = new URL(this.getApiUrl("keys"), window.location.origin);
    if (keyId !== null && keyId !== undefined) {
      const normalizedKeyId = String(keyId).trim();
      if (normalizedKeyId) {
        url.searchParams.set("id", normalizedKeyId);
      }
    }
    if (fields) {
      url.searchParams.set("fields", fields);
    }
    return url.toString();
  }

  async fetchProviderKeys() {
    await this.ensureStickySchedulingState();
    try {
      const response = await fetch(this.buildProviderKeysUrl(), {
        headers: { Authorization: `Bearer ${this.currentApiKey}` },
      });
      if (!response.ok) {
        throw new Error(`HTTP ${response.status}: ${response.statusText}`);
      }
      const data = await response.json();
      const keys = Array.isArray(data) ? data : [];
      this.lastProviderKeys = keys;
      this.providerLevelLookup = this.buildProviderLevelLookup(keys);
      this.triggerAddProviderLevelAutofill();
      return keys;
    } catch (error) {
      console.error("Error loading provider data:", error);
      throw error;
    }
  }

  async loadProvider() {
    return this.fetchProviderKeys();
  }

  async refreshProviderData() {
    const data = await this.loadProvider();
    // The poll mostly returns what the page already shows. Rebuilding the list
    // anyway costs a full render every 30 seconds and takes the keyboard focus
    // away from whatever the operator was using.
    const snapshot = JSON.stringify([data, this.stickyConfigReady, [...this.stickyLevels]]);
    const list = document.getElementById("providerListContent");
    if (snapshot !== this.providerRenderedSnapshot || !list?.childElementCount) {
      this.providerRenderedSnapshot = snapshot;
      this.updateProviderStats(data);
      this.updateProviderList(data);
    }
    return data;
  }

  async ensureStickySchedulingState() {
    if (this.stickyConfigReady || !this.currentApiKey) {
      return;
    }
    try {
      const response = await fetch(this.getApiUrl("config"), {
        headers: { Authorization: `Bearer ${this.currentApiKey}` },
      });
      if (!response.ok) {
        return;
      }
      const data = await response.json();
      if (data && data.success && data.configs) {
        this.applyStickySchedulingSettings(data.configs);
      }
    } catch {
      // Silent fail: do not block Provider list loading
    }
  }

  updateProviderStats(keys) {
    try {
      if (keys.length === 0) {
        document.getElementById("totalLevels").textContent = "0";
        document.getElementById("totalKeys").textContent = "0";
        document.getElementById("activeKeys").textContent = "0";
        document.getElementById("sleepingKeys").textContent = "0";
        return;
      }
      const levels = new Set();
      let activeKeys = 0;
      let sleepingKeys = 0;
      keys.forEach((key) => {
        levels.add(key.Level || 0);
        if (this.isProviderKeyActive(key)) {
          activeKeys += 1;
        }
        if (key.Sleeping === true) {
          sleepingKeys += 1;
        }
      });
      const totalLevelsEl = document.getElementById("totalLevels");
      const totalKeysEl = document.getElementById("totalKeys");
      const activeKeysEl = document.getElementById("activeKeys");
      const sleepingKeysEl = document.getElementById("sleepingKeys");
      if (totalLevelsEl) totalLevelsEl.textContent = levels.size;
      if (totalKeysEl) totalKeysEl.textContent = keys.length;
      if (activeKeysEl) activeKeysEl.textContent = activeKeys;
      if (sleepingKeysEl) sleepingKeysEl.textContent = sleepingKeys;
    } catch (error) {
      console.error("Error updating provider stats:", error);
      const elements = ["totalLevels", "totalKeys", "activeKeys", "sleepingKeys"];
      elements.forEach((id) => {
        const el = document.getElementById(id);
        if (el) el.textContent = "Error";
      });
    }
  }

  updateProviderList(keys) {
    const container = document.getElementById("providerListContent");
    try {
      this.lastProviderKeys = Array.isArray(keys) ? keys : [];
      this.pruneExpandedProviderLevels(this.lastProviderKeys);
      this.providerKeyCounts = this.countKeysByProvider(this.lastProviderKeys);
      this.providerLevelGroups = this.groupKeysByLevel(this.lastProviderKeys);
      container.innerHTML = this.generateProviderListHTML(this.providerLevelGroups);
    } catch {
      container.innerHTML = `
				<div class="empty-state">
				<svg class="w-16 h-16 mx-auto mb-4 text-gray-400" fill="none" stroke="currentColor" viewBox="0 0 24 24">
				<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 8v4m0 4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z"></path>
				</svg>
				<p class="text-gray-500">Failed to load, please try again</p>
				</div>
				`;
    }
  }

  groupKeysByLevel(keys) {
    const groups = {};
    keys.forEach((key) => {
      if (!groups[key.Level]) {
        groups[key.Level] = {
          level: key.Level,
          keys: [],
          providers: new Set(),
          primaryProvider: key.Provider,
          primaryName: key.Name || key.Provider,
          activeCount: 0,
          sleepingCount: 0,
          sticky: this.isStickyLevel(key.Level),
        };
      }
      groups[key.Level].keys.push(key);
      groups[key.Level].providers.add(key.Provider);
      if (this.isProviderKeyActive(key)) {
        groups[key.Level].activeCount++;
      }
      if (key.Sleeping === true) {
        groups[key.Level].sleepingCount++;
      }
    });
    return Object.values(groups).sort((a, b) => a.level - b.level);
  }

  // How many keys, across every level, are attached to each provider address.
  // Addresses are compared the way the Level autofill compares them: case,
  // trailing slashes and query strings do not make an address different.
  countKeysByProvider(keys) {
    const counts = new Map();
    keys.forEach((key) => {
      const address = this.normalizeProviderValue(key.Provider).exact;
      counts.set(address, (counts.get(address) || 0) + 1);
    });
    return counts;
  }

  renderProviderKeyCount(provider) {
    const address = this.normalizeProviderValue(provider).exact;
    return `<span class="provider-count">${this.providerKeyCounts.get(address) || 0}</span>`;
  }

  generateProviderListHTML(levelGroups) {
    if (levelGroups.length === 0) {
      return `
				<div class="empty-state">
				<svg class="w-16 h-16 mx-auto mb-4 text-gray-400" fill="none" stroke="currentColor" viewBox="0 0 24 24">
				<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M20 13V6a2 2 0 00-2-2H6a2 2 0 00-2 2v7m16 0v5a2 2 0 01-2 2H6a2 2 0 01-2-2v-5m16 0h-2.586a1 1 0 00-.707.293l-2.414 2.414a1 1 0 01-.707.293h-3.172a1 1 0 01-.707-.293l-2.414-2.414A1 1 0 006.586 13H4"></path>
				</svg>
				<p class="text-gray-500">No Provider data</p>
				</div>
				`;
    }
    return levelGroups
      .map((group) => {
        const isExpanded = this.isProviderLevelExpanded(group.level);
        const showRuntimeStats = group.sleepingCount > 0;
        return `
				<div class="provider-level-card${group.sticky ? " sticky-level" : ""}" data-level="${group.level}">
				<div class="level-header">
				<div class="level-info">
				<h3 class="level-title">Level ${group.level}${group.sticky ? '<span class="level-sticky-tag">Sticky</span>' : ''}</h3>
				<p class="level-primary">${this.escapeHTML(group.primaryName)}</p>
				</div>
				<div class="level-stats">
				<span class="stat-badge">${group.keys.length} Keys</span>
				<span class="stat-badge">${group.providers.size} Providers</span>
        ${group.sticky ? '<span class="stat-badge sticky-badge">Sticky</span>' : ''}
			${showRuntimeStats ? `<span class="stat-badge active-badge">
				<svg class="w-4 h-4 inline-block mr-1" fill="none" stroke="currentColor" viewBox="0 0 24 24">
				<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 13l4 4L19 7"></path>
			</svg>
			Active ${group.activeCount}
		</span>
		<span class="stat-badge sleeping-badge">
				<svg class="w-4 h-4 inline-block mr-1" fill="none" stroke="currentColor" viewBox="0 0 24 24">
				<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 8v4l3 3m6-3a9 9 0 11-18 0 9 9 0 0118 0z"></path>
			</svg>
			Sleeping ${group.sleepingCount}
		</span>` : ''}
			<button class="btn-toggle-keys" data-level="${group.level}" aria-expanded="${isExpanded}" aria-controls="keys-level-${group.level}">
			<svg class="w-5 h-5 transform transition-transform${isExpanded ? " rotate-180" : ""}" fill="none" stroke="currentColor" viewBox="0 0 24 24">
			<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 9l-7 7-7-7"></path>
			</svg>
			</button>
			</div>
			</div>
				<div class="level-providers">
				<p class="providers-label">Providers:</p>
        ${group.sticky ? '<span class="sticky-inline-hint">Sticky scheduling enabled for this level</span>' : ''}
				<div class="providers-list">
				${Array.from(group.providers)
        .map(
          (provider) => `
				<span class="provider-tag">${this.renderProviderKeyCount(provider)}${this.escapeHTML(provider)}</span>
				`,
        )
        .join("")}
			</div>
			</div>
			<div class="level-keys${isExpanded ? "" : " hidden"}" id="keys-level-${group.level}">
      ${isExpanded ? this.generateProviderLevelRowsHTML(group) : ""}
			</div>
			</div>
			`;
      })
      .join("");
  }

  generateProviderLevelRowsHTML(group) {
    if (!group) {
      return "";
    }
    return `
			<table class="keys-table">
			<thead class="table-header">
			<tr>
			<th>ID</th>
			<th>Name</th>
			<th>Provider</th>
			<th>Key</th>
			<th>Status</th>
			<th>Actions</th>
			</tr>
			</thead>
			<tbody>
			${group.keys.map((key) => this.generateKeyRow(key)).join("")}
			</tbody>
			</table>
			`;
  }

  getProviderGroupByLevel(level) {
    const normalizedLevel = this.normalizeProviderLevelValue(level);
    if (!normalizedLevel || !Array.isArray(this.providerLevelGroups)) {
      return null;
    }
    return (
      this.providerLevelGroups.find(
        (group) => this.normalizeProviderLevelValue(group.level) === normalizedLevel,
      ) || null
    );
  }

  renderProviderLevelRows(level) {
    const group = this.getProviderGroupByLevel(level);
    const keysContainer = document.getElementById(`keys-level-${level}`);
    if (!group || !keysContainer) {
      return;
    }
    keysContainer.innerHTML = this.generateProviderLevelRowsHTML(group);
  }

  clearProviderLevelRows(level) {
    const keysContainer = document.getElementById(`keys-level-${level}`);
    if (!keysContainer) {
      return;
    }
    keysContainer.innerHTML = "";
  }

  formatProviderKeyPreview(key) {
    const previewSource = String(key?.PartialKey || key?.SecretKey || "").trim();
    return previewSource ? `*${previewSource.slice(-6)}` : "*";
  }

  getProviderType(key) {
    // ProviderType is the backend's canonical, persisted marker. Config and
    // legacy lowercase fields are intentionally not consulted here.
    return key?.ProviderType ?? "";
  }

  renderProviderKeyStatus(key) {
    const sleeping = key && key.Sleeping === true;
    const sleepMode = sleeping ? String(key.SleepMode || "").toLowerCase() : "";
    const active = !sleeping && Boolean(key && key.Status);
    const label = sleeping
      ? sleepMode === "manual"
        ? "Sleep"
        : "Sleeping"
      : active
        ? "Enabled"
        : "Disabled";
    const title = sleeping
      ? sleepMode === "manual"
        ? "Sleep"
        : "Automatic sleep"
      : label;
    const statusClass = sleeping
      ? "status-badge status-sleeping"
      : `status-badge ${active ? "status-active" : "status-inactive"}`;
    const iconPath = sleeping
      ? '<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 8v4l3 3m6-3a9 9 0 11-18 0 9 9 0 0118 0z"></path>'
      : active
        ? '<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 13l4 4L19 7"></path>'
        : '<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M6 18L18 6M6 6l12 12"></path>';

    return `
			<span class="${statusClass}" title="${title}" aria-label="${label}">
			<svg class="status-badge__icon" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-hidden="true">
			${iconPath}
			</svg>
			<span class="status-badge__label">${label}</span>
			</span>
			`;
  }

  renderProviderKeySleepAction(key) {
    const sleeping = key && key.Sleeping === true;
    const active = Boolean(key && key.Status);

    if (!active) {
      return "";
    }

    const label = sleeping ? "Wake" : "Sleep";
    const buttonClass = sleeping ? "btn-wake-key" : "btn-sleep-key";
    const iconPath = sleeping
      ? '<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 13l4 4L19 7"></path>'
      : '<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M21 12.79A9 9 0 1111.21 3 7 7 0 0021 12.79z"></path>';

    return `
				<button type="button" class="btn-toggle-sleep-key key-action-button ${buttonClass}" data-key-id="${key.ID}" title="${label}" aria-label="${label}">
			<svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
			${iconPath}
			</svg>
			<span class="key-action-label">${label}</span>
			</button>
			`;
  }

  renderProviderKeyFlags(key) {
    if (!key || key.NoSleep !== true) {
      return "";
    }

    return `
			<span class="key-flag-badge key-flag-nosleep" title="This key is excluded from automatic sleep" aria-label="No Sleep">
			No Sleep
			</span>
			`;
  }

  generateKeyRow(key) {
    const providerType = this.getProviderType(key);
    const isAzure = providerType === "azure";
    const isVertex = providerType === "vertex";
    const sleepAction = this.renderProviderKeySleepAction(key);

    return `
							<tr class="key-row" data-key-id="${key.ID}">
						<td class="key-id">${key.ID}</td>
						<td class="key-name">
						<div class="key-name-content">
						<span class="key-name-text">${this.escapeHTML(key.Name || "-")}</span>
						${this.renderProviderKeyFlags(key)}
						</div>
						</td>
							<td class="key-provider">
							${this.renderProviderKeyCount(key.Provider)}<span class="secret-key-text">${this.escapeHTML(key.Provider)}</span>
							${isAzure ? '<span class="ml-2 text-xs bg-gradient-to-r from-blue-500 to-blue-600 text-white px-2 py-1 rounded-full font-medium">Azure</span>' : ""}
							${isVertex ? '<span class="ml-2 text-xs bg-gradient-to-r from-green-500 to-green-600 text-white px-2 py-1 rounded-full font-medium">Vertex</span>' : ""}
							</td>
							<td class="key-secret">
							<span class="secret-key-text">${this.escapeHTML(this.formatProviderKeyPreview(key))}</span>
								</td>
					<td class="key-status">
			${this.renderProviderKeyStatus(key)}
					</td>
						<td class="key-actions">
						<div class="key-actions-list">
							<span class="key-action-slot">
							<button type="button" class="btn-duplicate-key key-action-button" data-key-id="${key.ID}" title="Clone" aria-label="Clone">
							<svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
							<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8 7H7a2 2 0 00-2 2v8a2 2 0 002 2h8a2 2 0 002-2v-1M8 7V5a2 2 0 012-2h7a2 2 0 012 2v7a2 2 0 01-2 2h-2M8 7h7a2 2 0 012 2v7m-9-2h7"></path>
							</svg>
							<span class="key-action-label">Clone</span>
							</button>
							</span>
							<span class="key-action-slot">
								<button type="button" class="btn-edit-key key-action-button" data-key-id="${key.ID}" title="Edit" aria-label="Edit">
						<svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
						<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M11 5H6a2 2 0 00-2 2v11a2 2 0 002 2h11a2 2 0 002-2v-5m-1.414-9.414a2 2 0 112.828 2.828L11.828 15H9v-2.828l8.586-8.586z"></path>
					</svg>
						<span class="key-action-label">Edit</span>
						</button>
						</span>
						<span class="key-action-slot">
						<button type="button" class="btn-delete-key key-action-button" data-key-id="${key.ID}" title="Delete" aria-label="Delete">
					<svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
					<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 7l-.867 12.142A2 2 0 0116.138 21H7.862a2 2 0 01-1.995-1.858L5 7m5 4v6m4-6v6m1-10V4a1 1 0 00-1-1h-4a1 1 0 00-1 1v3M4 7h16"></path>
					</svg>
						<span class="key-action-label">Delete</span>
						</button>
						</span>
						<span class="key-action-slot${sleepAction ? "" : " key-action-slot-empty"}"${sleepAction ? "" : ' aria-hidden="true"'}>
						${sleepAction}
						</span>
						</div>
						</td>
					</tr>
					`;
  }

  bindProviderListEvents() {
    const container = document.getElementById("providerListContent");
    if (!container || container.dataset.bound === "true") {
      return;
    }

    container.dataset.bound = "true";
    container.addEventListener("click", async (event) => {
      const toggleButton = event.target.closest(".btn-toggle-keys");
      if (toggleButton) {
        const level = toggleButton.dataset.level;
        const keysContainer = document.getElementById(`keys-level-${level}`);
        const icon = toggleButton.querySelector("svg");
        if (!keysContainer || !icon) {
          return;
        }

        const isExpanded = !keysContainer.classList.toggle("hidden");
        icon.classList.toggle("rotate-180", isExpanded);
        toggleButton.setAttribute("aria-expanded", String(isExpanded));
        this.setProviderLevelExpanded(level, isExpanded);
        if (isExpanded) {
          this.renderProviderLevelRows(level);
        } else {
          this.clearProviderLevelRows(level);
        }
        return;
      }

      const sleepButton = event.target.closest(".btn-toggle-sleep-key");
      if (sleepButton) {
        this.handleToggleKeySleep(sleepButton.dataset.keyId);
        return;
      }

      const duplicateButton = event.target.closest(".btn-duplicate-key");
      if (duplicateButton) {
        this.showCopyKeyModal(duplicateButton.dataset.keyId);
        return;
      }

      const editButton = event.target.closest(".btn-edit-key");
      if (editButton) {
        this.showEditKeyModal(editButton.dataset.keyId);
        return;
      }

      const deleteButton = event.target.closest(".btn-delete-key");
      if (deleteButton) {
        this.handleDeleteKey(deleteButton.dataset.keyId);
      }
    });
  }

  findProviderKeyById(keyId) {
    const normalizedKeyId = Number.parseInt(String(keyId), 10);
    if (Number.isNaN(normalizedKeyId) || !Array.isArray(this.lastProviderKeys)) {
      return null;
    }
    return (
      this.lastProviderKeys.find(
        (key) => key && Number.parseInt(String(key.ID), 10) === normalizedKeyId,
      ) ||
      null
    );
  }

  hasFullProviderKeyData(keyData) {
    return Boolean(
      keyData &&
      typeof keyData.SecretKey === "string" &&
      Object.prototype.hasOwnProperty.call(keyData, "Config"),
    );
  }

  mergeProviderKeyDetail(keyData) {
    if (!keyData || !Array.isArray(this.lastProviderKeys)) {
      return;
    }

    const normalizedKeyId = Number.parseInt(String(keyData.ID), 10);
    if (Number.isNaN(normalizedKeyId)) {
      return;
    }

    const index = this.lastProviderKeys.findIndex(
      (key) => key && key.ID === normalizedKeyId,
    );
    if (index === -1) {
      return;
    }

    this.lastProviderKeys[index] = {
      ...this.lastProviderKeys[index],
      ...keyData,
    };
  }

  async fetchProviderKeyDetail(keyId) {
    const response = await fetch(
      this.buildProviderKeysUrl({ keyId, fields: "full" }),
      {
        headers: { Authorization: `Bearer ${this.currentApiKey}` },
      },
    );

    if (!response.ok) {
      throw new Error(`HTTP ${response.status}: ${response.statusText}`);
    }

    const data = await response.json();
    if (Array.isArray(data)) {
      return data[0] || null;
    }
    return data || null;
  }

  async getProviderKeyById(keyId, { forceReload = false } = {}) {
    const normalizedKeyId = Number.parseInt(String(keyId), 10);
    if (Number.isNaN(normalizedKeyId)) {
      throw new Error("Invalid Key ID");
    }

    if (!forceReload) {
      const cachedKey = this.findProviderKeyById(normalizedKeyId);
      if (this.hasFullProviderKeyData(cachedKey)) {
        return cachedKey;
      }
    }

    const keyData = await this.fetchProviderKeyDetail(normalizedKeyId);

    if (!keyData) {
      throw new Error("Key not found");
    }

    this.mergeProviderKeyDetail(keyData);
    return keyData;
  }

  parseProviderKeyConfig(keyData) {
    let configData = {};
    const providerType = keyData?.ProviderType ?? "standard";

    if (keyData && keyData.Config != null) {
      try {
        const rawConfig =
          typeof keyData.Config === "string"
            ? JSON.parse(keyData.Config)
            : keyData.Config;
        configData =
          rawConfig && typeof rawConfig === "object" ? { ...rawConfig } : {};
      } catch (error) {
        console.error("Error parsing key config:", error);
      }
    }

    return { configData, providerType };
  }

  getProviderKeyPartial(keyData) {
    if (
      keyData &&
      typeof keyData.PartialKey === "string" &&
      keyData.PartialKey
    ) {
      return keyData.PartialKey;
    }

    const secretKey =
      keyData && typeof keyData.SecretKey === "string"
        ? keyData.SecretKey.trim()
        : "";
    if (secretKey.length >= 20) {
      return secretKey.slice(-20);
    }

    return "***";
  }

  parseConfigJsonField(field, label) {
    const value =
      field && typeof field.value === "string" ? field.value.trim() : "";
    if (!value) {
      return null;
    }

    try {
      return JSON.parse(this.formatJSON(value));
    } catch {
      throw new Error(`${label} must be valid JSON format`);
    }
  }

  parseStoredConfigField(form) {
    const raw = form.originalConfigJson ? String(form.originalConfigJson.value || "") : "";
    if (!raw) {
      return null;
    }

    try {
      const parsed = JSON.parse(raw);
      return parsed && typeof parsed === "object" ? parsed : null;
    } catch {
      return null;
    }
  }

  resolveKeyConfigPayload(form, providerType) {
    const originalProviderType = form.originalProviderType?.value || "";
    const originalConfig = this.parseStoredConfigField(form);
    let configPayload;

    if (providerType === "azure" || providerType === "vertex") {
      configPayload = this.buildProviderConfigPayload(form, providerType);
    } else {
      const originalUsesStructuredConfig =
        originalProviderType === "azure" || originalProviderType === "vertex";
      configPayload =
        !originalUsesStructuredConfig && originalConfig && typeof originalConfig === "object"
          ? { ...originalConfig }
          : {};

      if (providerType && providerType !== "standard") {
        configPayload.provider_type = providerType;
      } else {
        delete configPayload.provider_type;
      }
    }

    return configPayload;
  }

  buildProviderConfigPayload(form, providerType) {
    if (providerType === "azure") {
      if (
        !form.provider.value.includes(".azure.com") &&
        !form.provider.value.includes("aiplatform.")
      ) {
        this.showNotification(
          "Provider should be your Azure endpoint, e.g.: https://your-resource.openai.azure.com",
          "warning",
        );
      }

      const config = {
        provider_type: "azure",
      };

      const modelMapping = this.parseConfigJsonField(
        form.azureModelMapping,
        "Model Mapping",
      );
      if (modelMapping) {
        config.model_mapping = modelMapping;
      }

      const apiVersions = this.parseConfigJsonField(
        form.azureApiVersions,
        "API Version Mappings",
      );
      if (apiVersions) {
        config.api_versions = apiVersions;
      }

      return config;
    }

    if (providerType === "vertex") {
      const config = {
        provider_type: "vertex",
        base_url: form.vertexBaseUrl ? form.vertexBaseUrl.value.trim() : "",
        project_id: form.vertexProjectId
          ? form.vertexProjectId.value.trim()
          : "",
        client_email: form.vertexClientEmail
          ? form.vertexClientEmail.value.trim()
          : "",
        private_key: form.vertexPrivateKey
          ? form.vertexPrivateKey.value.trim()
          : "",
      };

      if (
        !config.base_url ||
        !config.project_id ||
        !config.client_email ||
        !config.private_key
      ) {
        throw new Error("All Vertex AI configuration fields are required");
      }

      return config;
    }

    return {};
  }

  buildKeyPayloadFromForm(
    form,
    {
      defaultStatus,
      includeStatus = false,
      requireSecretKey = false,
      generateVertexPlaceholderWhenMissing = false,
      normalizeVertexProviderWhenBlank = false,
    } = {},
  ) {
    const level = Number.parseInt(form.level?.value ?? "", 10);
    if (Number.isNaN(level)) {
      throw new Error("Level must be a number");
    }

    const providerType = form.providerType ? form.providerType.value : "standard";
    const payload = {
      Name: form.name ? form.name.value.trim() : "",
      Level: level,
      Provider: form.provider ? form.provider.value.trim() : "",
      NoSleep: Boolean(form.noSleep?.checked),
    };
    const configPayload = this.resolveKeyConfigPayload(form, providerType);
    if (configPayload !== undefined) {
      payload.config = configPayload;
    }

    if (
      providerType === "vertex" &&
      normalizeVertexProviderWhenBlank &&
      (!payload.Provider || payload.Provider === "https://api.openai.com")
    ) {
      payload.Provider = "https://aiplatform.googleapis.com";
    }

    if (!payload.Provider) {
      throw new Error("Provider is required");
    }

    if (includeStatus) {
      payload.Status = Boolean(form.status?.checked);
    } else if (typeof defaultStatus === "boolean") {
      payload.Status = defaultStatus;
    }

    let secretKey = form.secretKey ? form.secretKey.value.trim() : "";
    if (
      providerType === "vertex" &&
      generateVertexPlaceholderWhenMissing &&
      !secretKey
    ) {
      secretKey = `vertex-ai-service-account-${Date.now()}`;
    }

    if (secretKey && secretKey.length < 20) {
      throw new Error("SecretKey must be at least 20 characters long");
    }

    if (requireSecretKey) {
      if (!secretKey) {
        throw new Error("SecretKey is required");
      }
      payload.SecretKey = secretKey;
    } else if (secretKey) {
      payload.SecretKey = secretKey;
    }

    return payload;
  }

  async extractResponseError(response, fallbackMessage) {
    if (!response) {
      return fallbackMessage;
    }

    try {
      const text = await response.text();
      return text.trim() || fallbackMessage;
    } catch {
      return fallbackMessage;
    }
  }

  async handleAddProvider(e) {
    e.preventDefault();
    const form = e.target;
    const submitButton = form.querySelector('button[type="submit"]');
    let data;
    try {
      data = this.buildKeyPayloadFromForm(form, {
        defaultStatus: true,
        requireSecretKey: true,
        generateVertexPlaceholderWhenMissing: true,
        normalizeVertexProviderWhenBlank: true,
      });
    } catch (error) {
      this.showNotification(error.message || "Add failed", "error");
      return;
    }

    this.setLoadingState(submitButton, true, "Adding...");
    try {
      const response = await fetch(this.getApiUrl("keys"), {
        method: "POST",
        headers: {
          Authorization: `Bearer ${this.currentApiKey}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify(data),
      });
      if (!response.ok) {
        throw new Error(await this.extractResponseError(response, "Add failed"));
      }
      const result = await response.json();
      const mappingMessage = this.formatAutoMappingMessage(result.AutoMapping);
      const successMessage = mappingMessage
        ? `Provider Key added successfully. ${mappingMessage}`
        : "Provider Key added successfully";
      this.showNotification(successMessage, "success");
      form.reset();
      if (form.level) {
        delete form.level.dataset.autofill;
        delete form.level.dataset.autofillSource;
        delete form.level.dataset.autofillFingerprint;
        delete form.level.dataset.levelManual;
        delete form.level.dataset.levelManualFingerprint;
      }
      this.toggleProviderConfig(
        form.providerType ? form.providerType.value : "standard",
      );
      this.updateLevelAutofillHint(form, null);
      try {
        await this.refreshProviderData();
      } catch {
        this.showNotification("Failed to load Provider data", "error");
      }
      this.triggerAddProviderLevelAutofill();
    } catch (error) {
      this.showNotification(error.message || "Add failed", "error");
    } finally {
      this.setLoadingState(submitButton, false);
    }
  }

  async handleDeleteKey(keyId) {
    const confirmed = await this.confirmAction({
      title: "Delete Provider Key",
      message:
        "Are you sure you want to delete this Key? This action cannot be undone.",
      confirmText: "Delete",
      cancelText: "Cancel",
      variant: "danger",
    });
    if (!confirmed) {
      return;
    }
    try {
      const response = await fetch(`${this.getApiUrl("keys")}/${keyId}`, {
        method: "DELETE",
        headers: {
          Authorization: `Bearer ${this.currentApiKey}`,
        },
      });
      if (!response.ok) {
        throw new Error(await this.extractResponseError(response, "Delete failed"));
      }
      this.showNotification("Key deleted successfully", "success");
      try {
        await this.refreshProviderData();
      } catch {
        this.showNotification("Failed to load Provider data", "error");
      }
    } catch (error) {
      this.showNotification(error.message || "Delete failed", "error");
    }
  }

  async handleToggleKeySleep(keyId) {
    const keyData = this.findProviderKeyById(keyId);
    if (!keyData) {
      this.showNotification("Key not found", "error");
      return;
    }

    if (keyData.Sleeping === true) {
      await this.handleWakeKey(keyData);
      return;
    }

    if (keyData.Status !== true) {
      this.showNotification("Disabled keys cannot enter sleep mode", "info");
      return;
    }

    await this.handleSleepKey(keyData);
  }

  async handleSleepKey(keyData) {
    try {
      const response = await fetch(`${this.getApiUrl("keys")}/${keyData.ID}/sleep`, {
        method: "POST",
        headers: {
          Authorization: `Bearer ${this.currentApiKey}`,
        },
      });

      if (!response.ok) {
        throw new Error(await this.extractResponseError(response, "Long sleep failed"));
      }

      await response.json();
      this.showNotification("Key entered sleep", "success");
      await this.refreshProviderData();
    } catch (error) {
      this.showNotification(error.message || "Long sleep failed", "error");
    }
  }

  async handleWakeKey(keyData) {
    try {
      const response = await fetch(`${this.getApiUrl("keys")}/${keyData.ID}/wake`, {
        method: "POST",
        headers: {
          Authorization: `Bearer ${this.currentApiKey}`,
        },
      });

      if (!response.ok) {
        throw new Error(await this.extractResponseError(response, "Wake failed"));
      }

      this.showNotification("Key woke successfully", "success");
      await this.refreshProviderData();
    } catch (error) {
      this.showNotification(error.message || "Wake failed", "error");
    }
  }

  renderKeyForm(
    keyData,
    { mode = "edit", configData = {}, providerType = "standard" } = {},
  ) {
    const isCopy = mode === "copy";
    const originalProviderType = providerType ?? "";
    const knownProviderTypes = new Set(["standard", "azure", "vertex", "openai-live"]);
    const selectedProviderType = originalProviderType || "standard";
    const preservedProviderTypeOption =
      !knownProviderTypes.has(selectedProviderType)
        ? `<option value="${this.escapeHTML(selectedProviderType)}" selected>${this.escapeHTML(selectedProviderType)} (preserve current type)</option>`
        : "";
    const originalConfigJson = this.escapeHTML(
      JSON.stringify(configData && typeof configData === "object" ? configData : {}),
    );
    const partialKey = this.escapeHTML(this.getProviderKeyPartial(keyData));
    const keyId = this.escapeHTML(keyData?.ID);
    const keyLevel = this.escapeHTML(keyData?.Level);
    const hasSecretKey =
      keyData &&
      typeof keyData.SecretKey === "string" &&
      keyData.SecretKey.length > 0;
    const secretKeyValue =
      isCopy && hasSecretKey ? this.escapeHTML(keyData.SecretKey) : "";
    const secretKeyPlaceholder = isCopy
      ? "The source SecretKey is pre-filled. You can create a clone directly or adjust it first."
      : "Enter a new API Key (leave blank to keep unchanged)";
    const secretKeyHint = isCopy
      ? hasSecretKey
        ? `Source Key loaded: <span class="text-primary">${partialKey}</span>`
        : "The source SecretKey could not be loaded. Enter one manually before creating the clone."
      : `Current: <span class="text-primary">${partialKey}</span>`;
    const submitLabel = isCopy ? "Create Clone" : "Save Changes";
    const submitIcon = isCopy
      ? '<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8 7H7a2 2 0 00-2 2v8a2 2 0 002 2h8a2 2 0 002-2v-1M8 7V5a2 2 0 012-2h7a2 2 0 012 2v7a2 2 0 01-2 2h-2M8 7h7a2 2 0 012 2v7m-9-2h7"></path>'
      : '<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 13l4 4L19 7"></path>';

    return `
				<input type="hidden" name="formMode" value="${isCopy ? "copy" : "edit"}">
				<input type="hidden" name="keyId" value="${keyId}">
				<input type="hidden" name="originalProviderType" value="${this.escapeHTML(originalProviderType)}">
				<input type="hidden" name="originalConfigJson" value="${originalConfigJson}">

				${isCopy
          ? `<div class="border-l-4 border-amber-500 bg-amber-50 p-4 mb-4">
					<p class="text-sm text-amber-700">Create a new Provider Key based on this source item. Level, Provider, SecretKey, status, and configuration are pre-filled.</p>
					<p class="text-xs text-amber-600 mt-1">Source Key ID: ${keyId}. Keep the same Level to increase rotation weight, or change Level / Name before creating the clone.</p>
					</div>`
          : ""}

				<div class="form-group">
				<label class="form-label">Name</label>
				<input name="name" type="text" class="form-input" placeholder="Optional, for identification" value="${this.escapeHTML(keyData.Name || "")}">
				</div>

				<div class="form-group">
				<label class="form-label required">Level</label>
				<input name="level" type="number" required class="form-input" placeholder="Numeric level" value="${keyLevel}">
				</div>

				<div class="form-group">
				<label class="form-label required">Provider</label>
				<input name="provider" type="url" required class="form-input" placeholder="https://api.example.com" value="${this.escapeHTML(keyData.Provider || "")}">
				</div>

				<div class="form-group">
				<label class="form-label">SecretKey</label>
				<div class="secret-key-edit-container">
				<input name="secretKey" type="text" class="form-input" placeholder="${secretKeyPlaceholder}" value="${secretKeyValue}" ${isCopy ? "required" : ""}>
				<p class="form-hint">${secretKeyHint}</p>
				</div>
				</div>

				<div class="form-group">
				<label class="form-label">Configuration Type</label>
				<select name="providerType" class="form-input" data-edit-provider-config>
					<option value="standard" ${selectedProviderType === "standard" ? "selected" : ""}>Standard Configuration</option>
					<option value="azure" ${selectedProviderType === "azure" ? "selected" : ""}>Azure OpenAI Configuration</option>
					<option value="vertex" ${selectedProviderType === "vertex" ? "selected" : ""}>Google Vertex AI</option>
					<option value="openai-live" ${selectedProviderType === "openai-live" ? "selected" : ""}>OpenAI Live-compatible upstream (e.g. an XAI Codex plan)</option>
					${preservedProviderTypeOption}
				</select>
				</div>

				<div id="editAzureConfig" class="${selectedProviderType === "azure" ? "" : "hidden"}">
					<div class="border-l-4 border-blue-500 bg-blue-50 p-4 mb-4">
						<p class="text-sm text-blue-700">Azure OpenAI Configuration</p>
						<p class="text-xs text-blue-600 mt-1">Provider should be your Azure endpoint, e.g.: https://your-resource.openai.azure.com</p>
					</div>
					<div class="form-group">
						<label class="form-label">Model → Deployment Mapping</label>
						<textarea name="azureModelMapping" class="form-input" rows="5"
							placeholder='{"gpt-6.2-sol": "my-sol", "gpt-6.2-astra": "my-astra", "gpt-6*": "gpt6", "*": "default-deployment"}'>${this.escapeHTML(configData.model_mapping ? JSON.stringify(configData.model_mapping, null, 2) : "")}</textarea>
						<small class="form-hint">Model to deployment mapping, supports wildcards like gpt-6* (JSON format, optional)</small>
					</div>
					<div class="form-group">
						<label class="form-label">API Version Mapping</label>
						<textarea name="azureApiVersions" class="form-input" rows="3"
							placeholder='{"chat": "2025-01-01-preview", "embeddings": "2024-02-01", "responses": "2025-04-01-preview", "audio": "2025-03-01-preview", "images": "2025-04-01-preview"}'>${this.escapeHTML(configData.api_versions ? JSON.stringify(configData.api_versions, null, 2) : "")}</textarea>
						<small class="form-hint">API version mapping for different endpoints (JSON format, optional, leave empty to use system defaults)</small>
					</div>
				</div>

				<div id="editVertexConfig" class="${selectedProviderType === "vertex" ? "" : "hidden"}">
					<div class="border-l-4 border-green-500 bg-green-50 p-4 mb-4">
						<p class="text-sm text-green-700">Google Vertex AI Configuration</p>
						<p class="text-xs text-green-600 mt-1">Use Google Cloud Service Account for authentication</p>
					</div>
					<div class="form-group">
						<label class="form-label required">Base URL</label>
						<input name="vertexBaseUrl" type="text" class="form-input"
							placeholder="https://aiplatform.googleapis.com/v1/projects/{project}/locations/{location}"
							value="${this.escapeHTML(configData.base_url || "")}" required>
						<small class="form-hint">Vertex AI endpoint URL including project and location information</small>
					</div>
					<div class="form-group">
						<label class="form-label required">Project ID</label>
						<input name="vertexProjectId" type="text" class="form-input"
							placeholder="your-project-id"
							value="${this.escapeHTML(configData.project_id || "")}" required>
						<small class="form-hint">Google Cloud Project ID</small>
					</div>
					<div class="form-group">
						<label class="form-label required">Client Email</label>
						<input name="vertexClientEmail" type="email" class="form-input"
							placeholder="service-account@project.iam.gserviceaccount.com"
							value="${this.escapeHTML(configData.client_email || "")}" required>
						<small class="form-hint">Service account email address</small>
					</div>
					<div class="form-group">
						<label class="form-label required">Private Key</label>
						<textarea name="vertexPrivateKey" class="form-input" rows="5"
							placeholder="-----BEGIN PRIVATE KEY-----\n...\n-----END PRIVATE KEY-----" required>${this.escapeHTML(configData.private_key || "")}</textarea>
						<small class="form-hint">Service account private key (PEM format)</small>
					</div>
				</div>

				<div class="form-group">
				<label class="form-label">Status</label>
				<div class="status-toggle">
				<label class="toggle-switch">
				<input type="checkbox" name="status" ${keyData.Status ? "checked" : ""}>
				<span class="toggle-slider"></span>
				<span class="toggle-label">
				<span class="toggle-on">Enabled</span>
				<span class="toggle-off">Disabled</span>
				</span>
				</label>
				</div>
				</div>

				<div class="form-group">
				<label class="form-label">Sleep Policy</label>
				<div class="status-toggle">
				<label class="toggle-switch">
				<input type="checkbox" name="noSleep" ${keyData.NoSleep ? "checked" : ""}>
				<span class="toggle-slider"></span>
				<span class="toggle-label">
				<span class="toggle-on">No Sleep</span>
				<span class="toggle-off">Can Sleep</span>
				</span>
				</label>
				</div>
				<p class="form-hint">When enabled, this key stays in rotation even when automatic sleep conditions are met.</p>
				</div>

				<div class="form-actions">
				<button type="submit" class="btn-primary">
				<svg class="w-5 h-5 mr-2" fill="none" stroke="currentColor" viewBox="0 0 24 24">
				${submitIcon}
				</svg>
				${submitLabel}
				</button>
				<button type="button" class="btn-outline" data-close-edit-key>
				Cancel
				</button>
				</div>
				`;
  }

  async showKeyFormModal(keyId, mode = "edit") {
    const modal = document.getElementById("editKeyModal");
    const form = document.getElementById("editKeyForm");
    const title = modal ? modal.querySelector(".modal-title") : null;

    if (!modal || !form) {
      return;
    }
    const requestSeq = ++this.editKeyModalRequestSeq;

    if (title) {
      title.textContent =
        mode === "copy" ? "Clone Provider Key" : "Edit Provider Key";
    }

    if (modal.classList.contains("hidden")) {
      this.editKeyModalReturnFocus = document.activeElement;
    }
    modal.classList.remove("hidden");
    requestAnimationFrame(() => {
      if (!modal.classList.contains("hidden")) {
        modal.querySelector(".modal-close")?.focus({ preventScroll: true });
      }
    });
    form.onsubmit = null;
    form.innerHTML = `
				<div class="loading-state">
				<div class="loading-spinner">
				<svg class="spinner-icon w-8 h-8" viewBox="0 0 50 50">
			<circle class="spinner-circle" cx="25" cy="25" r="20" fill="none" stroke-width="5"></circle>
			</svg>
			</div>
				<p class="mt-2">Loading...</p>
				</div>
				`;
    try {
      const keyData = await this.getProviderKeyById(keyId, {
        forceReload: true,
      });
      if (
        requestSeq !== this.editKeyModalRequestSeq ||
        modal.classList.contains("hidden")
      ) {
        return;
      }
      const { configData, providerType } = this.parseProviderKeyConfig(keyData);
      form.innerHTML = this.renderKeyForm(keyData, {
        mode,
        configData,
        providerType,
      });
      form.onsubmit = (event) => this.handleKeyFormSubmit(event);
      requestAnimationFrame(() => {
        if (!modal.classList.contains("hidden")) {
          form
            .querySelector('input:not([type="hidden"]), select, textarea, button')
            ?.focus({ preventScroll: true });
        }
      });
    } catch (error) {
      if (
        requestSeq !== this.editKeyModalRequestSeq ||
        modal.classList.contains("hidden")
      ) {
        return;
      }
      form.innerHTML = `
					<div class="empty-state">
					<svg class="w-16 h-16 mx-auto mb-4 text-gray-400" fill="none" stroke="currentColor" viewBox="0 0 24 24">
					<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 8v4m0 4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z"></path>
					</svg>
					<p class="text-gray-500">${this.escapeHTML(error.message)}</p>
					<button type="button" class="btn-primary mt-4" data-close-edit-key>
					Close
					</button>
				</div>
				`;
    }
  }

  async showEditKeyModal(keyId) {
    return this.showKeyFormModal(keyId, "edit");
  }

  async showCopyKeyModal(keyId) {
    return this.showKeyFormModal(keyId, "copy");
  }

  closeEditKeyModal() {
    this.editKeyModalRequestSeq += 1;
    const modal = document.getElementById("editKeyModal");
    const form = document.getElementById("editKeyForm");
    const title = modal ? modal.querySelector(".modal-title") : null;

    if (form) {
      form.onsubmit = null;
      form.innerHTML = "";
    }
    if (title) {
      title.textContent = "Edit Provider Key";
    }
    if (modal) {
      modal.classList.add("hidden");
    }
    const returnFocus = this.editKeyModalReturnFocus;
    this.editKeyModalReturnFocus = null;
    if (returnFocus?.isConnected && typeof returnFocus.focus === "function") {
      returnFocus.focus({ preventScroll: true });
    }
  }

  async handleKeyFormSubmit(e) {
    e.preventDefault();
    const form = e.target;
    const submitButton = form.querySelector('button[type="submit"]');
    const mode = form.formMode ? form.formMode.value : "edit";
    const isCopy = mode === "copy";
    const keyId = form.keyId ? form.keyId.value : "";

    let payload;
    try {
      payload = this.buildKeyPayloadFromForm(form, {
        includeStatus: true,
        requireSecretKey: isCopy,
        generateVertexPlaceholderWhenMissing: isCopy,
        normalizeVertexProviderWhenBlank: isCopy,
      });
    } catch (error) {
      this.showNotification(
        error.message || (isCopy ? "Clone failed" : "Update failed"),
        "error",
      );
      return;
    }

    this.setLoadingState(submitButton, true, isCopy ? "Cloning..." : "Saving...");

    try {
      const requestUrl = isCopy
        ? this.getApiUrl("keys")
        : `${this.getApiUrl("keys")}/${keyId}`;
      const response = await fetch(requestUrl, {
        method: isCopy ? "POST" : "PUT",
        headers: {
          Authorization: `Bearer ${this.currentApiKey}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify(payload),
      });
      if (!response.ok) {
        throw new Error(
          await this.extractResponseError(
            response,
            isCopy ? "Clone failed" : "Update failed",
          ),
        );
      }
      const result = await response.json();
      const mappingMessage = this.formatAutoMappingMessage(result.AutoMapping);
      const successPrefix = isCopy
        ? "Key cloned successfully"
        : "Key updated successfully";
      const successMessage = mappingMessage
        ? `${successPrefix}. ${mappingMessage}`
        : successPrefix;
      this.showNotification(successMessage, "success");
      this.closeEditKeyModal();
      try {
        await this.refreshProviderData();
      } catch {
        this.showNotification("Failed to load Provider data", "error");
      }
    } catch (error) {
      this.showNotification(
        error.message || (isCopy ? "Clone failed" : "Update failed"),
        "error",
      );
    } finally {
      this.setLoadingState(submitButton, false);
    }
  }

  async handleCreateNews(e) {
    e.preventDefault();
    const form = e.target;
    const submitButton = form.querySelector('button[type="submit"]');
    const targetId = (form.target_id?.value || "").trim();
    const data = {
      title: form.title.value.trim(),
      content: form.content.value.trim(),
      days: 32,
    };
    if (targetId && !/^\d+$/.test(targetId)) {
      this.showNotification("Target ID must be numeric", "error");
      return;
    }
    this.setLoadingState(submitButton, true, "Sending...");
    try {
      const dnaIdentifier = this.currentUser.dna + this.currentUser.id + ".";
      const identifier = targetId || dnaIdentifier;
      const response = await fetch(
        `${this.getApiUrl("news")}/${identifier}`,
        {
          method: "POST",
          headers: {
            Authorization: `Bearer ${this.currentApiKey}`,
            "Content-Type": "application/json",
          },
          body: JSON.stringify(data),
        },
      );
      if (!response.ok) {
        const error = await response.text();
        throw new Error(error || "Send failed");
      }
      this.showNotification("Notification sent successfully", "success");
      this.saveNewsHistory({
        title: data.title,
        content: data.content,
        targetId,
        createdAt: Date.now(),
      });
      this.renderNewsHistory();
      form.reset();
    } catch (error) {
      this.showNotification(error.message || "Send failed", "error");
    } finally {
      this.setLoadingState(submitButton, false);
    }
  }

  getNewsHistoryKey() {
    return "xai-admin-news-history";
  }

  getNewsHistory() {
    try {
      const raw = sessionStorage.getItem(this.getNewsHistoryKey());
      const parsed = raw ? JSON.parse(raw) : [];
      return Array.isArray(parsed) ? parsed : [];
    } catch {
      return [];
    }
  }

  saveNewsHistory(entry) {
    if (!entry || !entry.content) return;
    const cleaned = {
      title: String(entry.title || "").trim(),
      content: String(entry.content || "").trim(),
      targetId: String(entry.targetId || "").trim(),
      createdAt: entry.createdAt || Date.now(),
    };
    const history = this.getNewsHistory();
    history.unshift(cleaned);
    const limited = history.slice(0, 3);
    try {
      sessionStorage.setItem(this.getNewsHistoryKey(), JSON.stringify(limited));
    } catch {}
  }

  clearNewsHistory() {
    try {
      sessionStorage.removeItem(this.getNewsHistoryKey());
    } catch {}
    this.renderNewsHistory();
  }

  formatNewsHistoryTime(timestamp) {
    const date = new Date(timestamp);
    if (Number.isNaN(date.getTime())) return "-";
    return date.toLocaleString("en-US", {
      year: "numeric",
      month: "short",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
    });
  }

  renderNewsHistory() {
    const container = document.getElementById("newsHistoryList");
    if (!container) return;
    const history = this.getNewsHistory();
    if (!history.length) {
      container.innerHTML = '<div class="news-history-empty">No local records</div>';
      return;
    }
    container.innerHTML = history
      .map((entry) => {
        const title = entry.title || "Broadcast";
        const targetLabel = entry.targetId
          ? `Target: ${this.escapeHTML(entry.targetId)}`
          : "Target: Group";
        return `
          <div class="news-history-item">
            <div class="news-history-item-header">
              <span class="news-history-item-title">${this.escapeHTML(title)}</span>
              <span class="news-history-time">${this.formatNewsHistoryTime(entry.createdAt)}</span>
            </div>
            <div class="news-history-content">${this.escapeHTML(entry.content)}</div>
            <div class="news-history-meta">${targetLabel}</div>
          </div>
        `;
      })
      .join("");
  }

  async loadLogs() {
    const loadingDiv = document.getElementById("logsLoading");
    const tableContainer = document.querySelector(".logs-table-container");
    const noLogsDiv = document.getElementById("noLogs");
    loadingDiv.classList.remove("hidden");
    tableContainer.classList.add("hidden");
    noLogsDiv.classList.add("hidden");
    try {
      const response = await fetch(this.getApiUrl("logs"), {
        headers: { Authorization: `Bearer ${this.currentApiKey}` },
      });
      if (!response.ok) {
        throw new Error(`Failed to get logs (${response.status})`);
      }
      const data = await response.json();
      // Keep all logs so filters/search can work without losing data
      this.logsData = data.logs || [];
      if (this.logsData.length > 0) {
        this.displayLogs(this.logsData);
        tableContainer.classList.remove("hidden");
      } else {
        noLogsDiv.classList.remove("hidden");
      }
    } catch (error) {
      this.showNotification(error.message || "Failed to load logs", "error");
      noLogsDiv.classList.remove("hidden");
    } finally {
      loadingDiv.classList.add("hidden");
    }
  }

  displayLogs(logs) {
    const tbody = document.querySelector("#logsTable tbody");
    tbody.innerHTML = "";
    logs.forEach((log) => {
      const row = this.createLogRow(log);
      tbody.appendChild(row);
    });
  }

  createLogRow(log) {
    const row = document.createElement("tr");
    row.className = "table-row log-row";
    const timestamp = new Date(log.timestamp);
    const formattedTime = this.formatDateTime(timestamp);
    const actionText = this.formatAction(log.action);
    const actionClass = this.getActionClass(log.action);
    let detailsHTML = "";
    try {
      JSON.parse(log.details);
      detailsHTML = `<span class="log-details-json" title="${this.escapeHTML(log.details)}">View Details</span>`;
    } catch {
      detailsHTML = `<span class="log-details-text">${this.escapeHTML(log.details)}</span>`;
    }
    row.innerHTML = `
			<td class="log-time">${this.escapeHTML(formattedTime)}</td>
			<td><span class="log-action ${actionClass}">${this.escapeHTML(actionText)}</span></td>
			<td class="log-target">
			${
        log.user_name
          ? `
					<div class="target-info">
					<span class="target-name">${this.escapeHTML(log.user_name)}</span>
					<span class="target-id">#${this.escapeHTML(log.user_id || "-")}</span>
					</div>
					`
          : "-"
      }
			</td>
			<td class="log-details">${detailsHTML}</td>
			<td class="log-ip" title="${this.escapeHTML(log.user_agent || "")}">${this.escapeHTML(log.ip || "-")}</td>
			`;
    const jsonDetails = row.querySelector(".log-details-json");
    if (jsonDetails) {
      jsonDetails.addEventListener("click", () => this.showLogDetails(log));
    }
    return row;
  }

  showLogDetails(log) {
    try {
      const details = JSON.parse(log.details);
      const formattedDetails = JSON.stringify(details, null, 2);
      const modal = document.getElementById("resultModal");
      const content = document.getElementById("resultContent");
      const title = modal?.querySelector(".modal-title");
      title.textContent = `Operation Details - ${this.formatAction(log.action)}`;
      content.textContent = formattedDetails;
      this.showResultModal(modal);
    } catch {
      this.showNotification("Unable to parse details data", "error");
    }
  }

  formatDateTime(date) {
    const year = date.getFullYear();
    const month = String(date.getMonth() + 1).padStart(2, "0");
    const day = String(date.getDate()).padStart(2, "0");
    const hours = String(date.getHours()).padStart(2, "0");
    const minutes = String(date.getMinutes()).padStart(2, "0");
    const seconds = String(date.getSeconds()).padStart(2, "0");
    return `${year}-${month}-${day} ${hours}:${minutes}:${seconds}`;
  }

  formatAction(action) {
    const actionMap = {
      add_user: "Create User",
      update_user: "Update User",
      get_users: "View Users",
      delete_user: "Delete User",
      create_news: "Tribe Broadcast",
      rotate_self: "Auth Rotation",
      rotate_root: "Auth Rotation",
      add_key: "Add Key",
      update_key: "Update Key",
      delete_key: "Delete Key",
      sleep_key: "Sleep Key",
      wake_key: "Wake Key",
      update_config: "Update Config",
      auto_config: "Auto Config",
    };
    return actionMap[action] || action;
  }

  getActionClass(action) {
    const classMap = {
      add_user: "action-create",
      update_user: "action-update",
      get_users: "action-view",
      delete_user: "action-delete",
      create_news: "action-news",
      rotate_self: "action-rotate",
      rotate_root: "action-rotate",
      add_key: "action-create",
      update_key: "action-update",
      delete_key: "action-delete",
      sleep_key: "action-update",
      wake_key: "action-update",
      update_config: "action-update",
      auto_config: "action-update",
    };
    return classMap[action] || "action-default";
  }

  async copyToClipboard(
    text,
    {
      successMessage = "Copied to clipboard",
      errorMessage = "Copy failed",
    } = {},
  ) {
    const normalizedText = String(text ?? "");
    try {
      await navigator.clipboard.writeText(normalizedText);
      this.showNotification(successMessage, "success");
    } catch {
      this.showNotification(errorMessage, "error");
    }
  }

  showResultModal(modal = document.getElementById("resultModal")) {
    if (!modal) return;
    if (modal.classList.contains("hidden")) {
      this.resultModalReturnFocus = document.activeElement;
    }
    modal.classList.remove("hidden");
    requestAnimationFrame(() => {
      if (!modal.classList.contains("hidden")) {
        modal.querySelector("#closeModal")?.focus({ preventScroll: true });
      }
    });
  }

  hideModal() {
    const modal = document.getElementById("resultModal");
    if (!modal) return;
    modal.classList.add("hidden");
    const returnFocus = this.resultModalReturnFocus;
    this.resultModalReturnFocus = null;
    if (returnFocus?.isConnected && typeof returnFocus.focus === "function") {
      returnFocus.focus({ preventScroll: true });
    }
  }

  showNotification(message, type = "info") {
    const container = document.getElementById("notificationContainer");
    if (!container) return;

    const safeType = ["success", "error", "warning", "info"].includes(type)
      ? type
      : "info";
    const notification = document.createElement("div");
    notification.className = `notification notification-${safeType}`;
    notification.setAttribute("role", safeType === "error" ? "alert" : "status");
    notification.setAttribute("aria-atomic", "true");

    const content = document.createElement("div");
    content.className = "notification-content";
    content.insertAdjacentHTML("beforeend", this.getNotificationIcon(safeType));
    content.querySelector(".notification-icon")?.setAttribute("aria-hidden", "true");

    const messageElement = document.createElement("span");
    messageElement.textContent = String(message ?? "");
    content.appendChild(messageElement);
    notification.appendChild(content);

    container.appendChild(notification);
    requestAnimationFrame(() => {
      notification.classList.add("show");
    });
    setTimeout(() => {
      notification.classList.remove("show");
      setTimeout(() => notification.remove(), 300);
    }, 5000);
  }

  getNotificationIcon(type) {
    const icons = {
      success:
        '<svg class="notification-icon" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 13l4 4L19 7"></path></svg>',
      error:
        '<svg class="notification-icon" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M6 18L18 6M6 6l12 12"></path></svg>',
      warning:
        '<svg class="notification-icon" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 9v2m0 4h.01m-6.938 4h13.856c1.54 0 2.502-1.667 1.732-3L13.732 4c-.77-1.333-2.694-1.333-3.464 0L3.34 16c-.77 1.333.192 3 1.732 3z"></path></svg>',
      info: '<svg class="notification-icon" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z"></path></svg>',
    };
    return icons[type] || icons.info;
  }

  trapDialogFocus(event, dialog) {
    if (event.key !== "Tab" || !dialog || dialog.classList.contains("hidden")) {
      return;
    }
    const focusable = Array.from(
      dialog.querySelectorAll(
        'a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
      ),
    ).filter((element) => !element.closest(".hidden"));
    if (focusable.length === 0) return;

    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    const active = document.activeElement;
    if (event.shiftKey && (active === first || !dialog.contains(active))) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && (active === last || !dialog.contains(active))) {
      event.preventDefault();
      first.focus();
    }
  }

  confirmAction({
    title = "Confirm Action",
    message = "",
    confirmText = "Confirm",
    cancelText = "Cancel",
    variant = "primary",
  } = {}) {
    const modal = document.getElementById("confirmModal");
    const titleEl = document.getElementById("confirmTitle");
    const messageEl = document.getElementById("confirmMessage");
    const confirmBtn = document.getElementById("confirmOkButton");
    const cancelBtn = document.getElementById("confirmCancelButton");
    const closeBtn = document.getElementById("confirmCloseButton");

    if (typeof this.activeConfirmCancel === "function") {
      this.activeConfirmCancel();
    }

    if (!modal || !confirmBtn || !cancelBtn) {
      return Promise.resolve(window.confirm(message));
    }

    const previouslyFocused = document.activeElement;

    titleEl.textContent = title;
    messageEl.textContent = message;
    confirmBtn.textContent = confirmText;
    cancelBtn.textContent = cancelText;

    confirmBtn.classList.remove("btn-primary", "btn-danger", "btn-outline");
    confirmBtn.classList.add(variant === "danger" ? "btn-danger" : "btn-primary");

    modal.classList.remove("hidden");

    return new Promise((resolve) => {
      let settled = false;
      const cleanup = () => {
        modal.classList.add("hidden");
        confirmBtn.removeEventListener("click", onConfirm);
        cancelBtn.removeEventListener("click", onCancel);
        if (closeBtn) {
          closeBtn.removeEventListener("click", onCancel);
        }
        modal.removeEventListener("click", onBackdrop);
        document.removeEventListener("keydown", onKeydown);
        if (this.activeConfirmCancel === cancelActive) {
          this.activeConfirmCancel = null;
        }
        if (
          previouslyFocused?.isConnected &&
          typeof previouslyFocused.focus === "function"
        ) {
          previouslyFocused.focus();
        }
      };

      const finish = (confirmed) => {
        if (settled) return;
        settled = true;
        cleanup();
        resolve(confirmed);
      };
      const cancelActive = () => finish(false);
      const onConfirm = () => finish(true);
      const onCancel = cancelActive;

      const onBackdrop = (event) => {
        if (event.target === modal) {
          onCancel();
        }
      };

      const onKeydown = (event) => {
        this.trapDialogFocus(event, modal);
        if (event.key === "Escape") {
          event.preventDefault();
          onCancel();
        }
      };

      this.activeConfirmCancel = cancelActive;

      confirmBtn.addEventListener("click", onConfirm);
      cancelBtn.addEventListener("click", onCancel);
      if (closeBtn) {
        closeBtn.addEventListener("click", onCancel);
      }
      modal.addEventListener("click", onBackdrop);
      document.addEventListener("keydown", onKeydown);

      try {
        confirmBtn.focus({ preventScroll: true });
      } catch {
        confirmBtn.focus();
      }
    });
  }

  setLoadingState(button, isLoading, text = "") {
    if (!button) return;

    if (isLoading) {
      if (!button.dataset.originalHtml) {
        button.dataset.originalHtml = button.innerHTML;
      }

      const loadingLabel =
        text || button.dataset.loadingLabel || button.textContent.trim();

      const labelMarkup = loadingLabel
        ? `<span class="btn-spinner-text">${this.escapeHTML(loadingLabel)}</span>`
        : "";

      button.disabled = true;
      button.classList.add("is-loading");
      button.setAttribute("aria-busy", "true");
      button.innerHTML = `
				<span class="btn-spinner-wrapper" aria-hidden="true">
					<svg class="btn-spinner" viewBox="0 0 20 20">
						<circle class="spinner" cx="10" cy="10" r="8" fill="none" stroke-width="3"></circle>
					</svg>
				</span>
				${labelMarkup}
			`;
    } else {
      button.disabled = false;
      button.classList.remove("is-loading");
      button.removeAttribute("aria-busy");

      if (button.dataset.originalHtml) {
        button.innerHTML = button.dataset.originalHtml;
        delete button.dataset.originalHtml;
      }
    }
  }

  getRevenueTimezoneOffsetMinutes() {
    return REVENUE_TIMEZONE_OFFSET_MINUTES;
  }

  getRevenueDateParts(date = new Date()) {
    const shifted = new Date(
      date.getTime() + REVENUE_TIMEZONE_OFFSET_MINUTES * 60 * 1000,
    );
    return {
      year: shifted.getUTCFullYear(),
      month: shifted.getUTCMonth() + 1,
      day: shifted.getUTCDate(),
    };
  }

  formatRevenueDate(year, month, day) {
    return [
      String(year).padStart(4, "0"),
      String(month).padStart(2, "0"),
      String(day).padStart(2, "0"),
    ].join("-");
  }

  getTodayRevenueDateString(referenceDate = new Date()) {
    const { year, month, day } = this.getRevenueDateParts(referenceDate);
    return this.formatRevenueDate(year, month, day);
  }

  getDefaultRevenueRange() {
    return {
      ...this.getCurrentNaturalMonthRange(),
      preset: "current-month",
    };
  }

  getCurrentNaturalMonthRange(referenceDate = new Date()) {
    const { year, month } = this.getRevenueDateParts(referenceDate);
    return {
      startDate: this.formatRevenueDate(year, month, 1),
      endDate: this.getTodayRevenueDateString(referenceDate),
    };
  }

  getPreviousNaturalMonthRange(referenceDate = new Date()) {
    const { year, month } = this.getRevenueDateParts(referenceDate);
    const previousMonthStart = new Date(Date.UTC(year, month - 2, 1));
    const previousMonthEnd = new Date(Date.UTC(year, month - 1, 0));
    return {
      startDate: this.toRevenueDateString(previousMonthStart),
      endDate: this.toRevenueDateString(previousMonthEnd),
    };
  }

  getYesterdayRange(referenceDate = new Date()) {
    const date = this.addDays(this.getTodayRevenueDateString(referenceDate), -1);
    return {
      startDate: date,
      endDate: date,
    };
  }

  isPreviousNaturalMonthRange(range) {
    if (!range?.startDate || !range?.endDate) return false;
    const previousMonth = this.getPreviousNaturalMonthRange();
    return (
      range.startDate === previousMonth.startDate &&
      range.endDate === previousMonth.endDate
    );
  }

  isCurrentNaturalMonthRange(range) {
    if (!range?.startDate || !range?.endDate) return false;
    const currentMonth = this.getCurrentNaturalMonthRange();
    return (
      range.startDate === currentMonth.startDate &&
      range.endDate === currentMonth.endDate
    );
  }

  isYesterdayRange(range) {
    if (!range?.startDate || !range?.endDate) return false;
    const yesterday = this.getYesterdayRange();
    return (
      range.startDate === yesterday.startDate &&
      range.endDate === yesterday.endDate
    );
  }

  addDays(dateString, dayDelta) {
    const date = new Date(`${dateString}T00:00:00Z`);
    date.setUTCDate(date.getUTCDate() + dayDelta);
    return this.toRevenueDateString(date);
  }

  toRevenueDateString(date) {
    return date.toISOString().slice(0, 10);
  }

  formatRevenueDateTime(date) {
    const shifted = new Date(
      date.getTime() + REVENUE_TIMEZONE_OFFSET_MINUTES * 60 * 1000,
    );
    const datePart = this.formatRevenueDate(
      shifted.getUTCFullYear(),
      shifted.getUTCMonth() + 1,
      shifted.getUTCDate(),
    );
    const hours = String(shifted.getUTCHours()).padStart(2, "0");
    const minutes = String(shifted.getUTCMinutes()).padStart(2, "0");
    const seconds = String(shifted.getUTCSeconds()).padStart(2, "0");
    return `${datePart} ${hours}:${minutes}:${seconds}`;
  }

  formatFenCurrency(fen) {
    const value = Number(fen || 0) / 100;
    return `¥${value.toLocaleString("en-US", {
      minimumFractionDigits: 2,
      maximumFractionDigits: 2,
    })}`;
  }

  formatInteger(value) {
    return Number(value || 0).toLocaleString("en-US");
  }

  getRevenueKindLabel(kind) {
    switch (kind) {
      case "subscription":
        return "Subscription";
      case "addon":
        return "Addon";
      case "payg_card":
        return "PAYG Card";
      case "service":
        return "Service";
      case "direct_recharge":
        return "Direct Recharge";
      default:
        return kind || "-";
    }
  }

  getRevenuePayMethodLabel(method) {
    switch (method) {
      case "native":
        return "Native";
      case "jsapi":
        return "JSAPI";
      case "h5":
        return "H5";
      case "app":
        return "APP";
      default:
        return method || "-";
    }
  }

  getRevenueOrderStatusLabel(status) {
    switch ((status || "").toLowerCase()) {
      case "paid":
        return "Paid";
      case "partial_refunded":
        return "Partial Refund";
      case "refunding":
        return "Refunding";
      case "refunded":
        return "Refunded";
      case "pending":
        return "Pending";
      case "failed":
        return "Failed";
      case "cancelled":
        return "Cancelled";
      case "closed":
        return "Closed";
      case "expired":
        return "Expired";
      default:
        return status || "-";
    }
  }

  describeRevenueRange() {
    if (this.revenueCurrentRange?.preset === "yesterday") {
      return `Yesterday ${this.revenueCurrentRange.startDate}`;
    }
    if (this.revenueCurrentRange?.preset === "previous-month") {
      return `Previous calendar month ${this.revenueCurrentRange.startDate} ~ ${this.revenueCurrentRange.endDate}`;
    }
    if (this.revenueCurrentRange?.preset === "current-month") {
      return `This month ${this.revenueCurrentRange.startDate} ~ ${this.revenueCurrentRange.endDate}`;
    }
    if (this.revenueCurrentRange?.days) {
      return `Last ${this.revenueCurrentRange.days} days`;
    }
    if (
      this.revenueCurrentRange?.startDate &&
      this.revenueCurrentRange?.endDate
    ) {
      return `${this.revenueCurrentRange.startDate} ~ ${this.revenueCurrentRange.endDate}`;
    }
    const currentMonth = this.getCurrentNaturalMonthRange();
    return `This month ${currentMonth.startDate} ~ ${currentMonth.endDate}`;
  }

  syncRevenuePresetButtons() {
    document.querySelectorAll("[data-revenue-days]").forEach((button) => {
      const days = Number.parseInt(button.dataset.revenueDays || "", 10);
      const active =
        !!this.revenueCurrentRange?.days && days === this.revenueCurrentRange.days;
      button.classList.toggle("active", active);
    });

    document.querySelectorAll("[data-revenue-preset]").forEach((button) => {
      button.classList.toggle(
        "active",
        button.dataset.revenuePreset === this.revenueCurrentRange?.preset,
      );
    });
  }

  syncRevenueTrendMetricButtons() {
    document.querySelectorAll("[data-revenue-metric]").forEach((button) => {
      button.classList.toggle(
        "active",
        button.dataset.revenueMetric === this.revenueTrendMetric,
      );
    });
  }

  syncRevenueDateInputs() {
    const startInput = document.getElementById("revenueStartDate");
    const endInput = document.getElementById("revenueEndDate");
    if (!startInput || !endInput) return;

    if (this.revenueCurrentRange?.startDate && this.revenueCurrentRange?.endDate) {
      startInput.value = this.revenueCurrentRange.startDate;
      endInput.value = this.revenueCurrentRange.endDate;
      return;
    }

    if (this.revenueCurrentRange?.days) {
      const days = this.revenueCurrentRange.days;
      const endDate = this.getTodayRevenueDateString();
      const startDate = this.addDays(endDate, -(days - 1));
      startInput.value = startDate;
      endInput.value = endDate;
      return;
    }

    const defaultRange = this.getDefaultRevenueRange();
    startInput.value = defaultRange.startDate;
    endInput.value = defaultRange.endDate;
  }

  async applyRevenueDateRange() {
    const startInput = document.getElementById("revenueStartDate");
    const endInput = document.getElementById("revenueEndDate");
    const applyButton = document.getElementById("applyRevenueDateRange");
    const startDate = startInput?.value || "";
    const endDate = endInput?.value || "";

    if (!startDate || !endDate) {
      this.showNotification("Please select both start and end dates", "warning");
      return;
    }
    if (endDate < startDate) {
      this.showNotification("End date cannot be earlier than start date", "warning");
      return;
    }

    const diffDays =
      Math.floor(
        (new Date(`${endDate}T00:00:00Z`) - new Date(`${startDate}T00:00:00Z`)) /
          (24 * 60 * 60 * 1000),
      ) + 1;
    if (diffDays > 1096) {
      this.showNotification("The maximum revenue range is 3 years (1096 days)", "warning");
      return;
    }

    this.revenueCurrentRange = { startDate, endDate };
    this.syncRevenuePresetButtons();
    this.setLoadingState(applyButton, true, "Loading...");
    try {
      await this.loadRevenueStats();
    } finally {
      this.setLoadingState(applyButton, false);
    }
  }

  async loadRevenueStats({ quiet = false } = {}) {
    if (!this.xpayBaseUrl || !this.hasXPayConfig || !this.isRootUser) {
      if (!quiet) {
        this.showNotification(
          "Revenue analytics require an active payment service and a root account.",
          "warning",
        );
      }
      return;
    }

    const refreshButton = document.getElementById("refreshRevenueStats");
    this.setLoadingState(refreshButton, true, "Refreshing...");

    try {
      await this.loadRevenueTenantOptions({ force: true });
      const params = new URLSearchParams({
        tz_offset_minutes: String(this.getRevenueTimezoneOffsetMinutes()),
      });

      if (this.revenueCurrentRange?.days) {
        params.set("days", String(this.revenueCurrentRange.days));
      } else if (
        this.revenueCurrentRange?.startDate &&
        this.revenueCurrentRange?.endDate
      ) {
        params.set("start_date", this.revenueCurrentRange.startDate);
        params.set("end_date", this.revenueCurrentRange.endDate);
      } else {
        const defaultRange = this.getDefaultRevenueRange();
        params.set("start_date", defaultRange.startDate);
        params.set("end_date", defaultRange.endDate);
      }

      const tenantScope =
        document.getElementById("revenueTenantScope")?.value ||
        this.getYPayTenantCode() ||
        "";
      if (this.isOfficialYPayTenantMode() && tenantScope) {
        params.set("tenant", tenantScope);
      }

      const response = await fetch(
        `${this.xpayBaseUrl}/admin/revenue/stats?${params.toString()}`,
        {
          headers: {
            Authorization: `Bearer ${this.currentApiKey || ""}`,
          },
        },
      );

      if (!response.ok) {
        throw new Error(`Failed to load revenue analytics (${response.status})`);
      }

      const currentPreset = this.revenueCurrentRange?.preset || null;
      const data = await response.json();
      this.revenueStatsData = data;
      this.revenueHasLoaded = true;
      if (this.revenueCurrentRange?.days) {
        this.revenueCurrentRange = { days: Number(data.day_count) || 30 };
      } else if (data?.start_date && data?.end_date) {
        const nextRange = {
          startDate: data.start_date,
          endDate: data.end_date,
        };
        if (
          currentPreset === "current-month" &&
          this.isCurrentNaturalMonthRange(nextRange)
        ) {
          nextRange.preset = "current-month";
        } else if (
          currentPreset === "previous-month" &&
          this.isPreviousNaturalMonthRange(nextRange)
        ) {
          nextRange.preset = "previous-month";
        } else if (
          currentPreset === "yesterday" &&
          this.isYesterdayRange(nextRange)
        ) {
          nextRange.preset = "yesterday";
        }
        this.revenueCurrentRange = nextRange;
      }
      this.syncRevenuePresetButtons();
      this.syncRevenueDateInputs();
      this.renderRevenueStats(data);
    } catch (error) {
      if (!quiet) {
        this.showNotification(error.message || "Failed to load revenue analytics", "error");
      }
    } finally {
      this.setLoadingState(refreshButton, false);
    }
  }

  renderRevenueStats(data) {
    if (!data) return;

    const offsetHours = Number(data.timezone_offset_minutes || 0) / 60;
    const offsetLabel = `UTC${offsetHours >= 0 ? "+" : ""}${Number.isInteger(offsetHours) ? offsetHours : offsetHours.toFixed(1)}`;
    const meta = document.getElementById("revenueMeta");
    if (meta) {
      const scopeLabel =
        data.revenue_scope === "all"
          ? "All Stores"
          : data.tenant_name
            ? data.tenant_name
            : this.getYPayTenantCode() || "Selected Store";
      meta.textContent = [
        scopeLabel,
        `Range: ${data.start_date} ~ ${data.end_date}`,
        `Reporting timezone: ${offsetLabel}`,
        `Today: ${data.today_date}`,
      ].join(" · ");
    }

    const setText = (id, value) => {
      const element = document.getElementById(id);
      if (element) {
        element.textContent = value;
      }
    };

    setText("revenueTodayNet", this.formatFenCurrency(data.today?.net_paid_fen));
    setText("revenueRangeGross", this.formatFenCurrency(data.summary?.gross_paid_fen));
    setText("revenueRangeRefund", this.formatFenCurrency(data.summary?.refunded_fen));
    setText("revenueRangeNet", this.formatFenCurrency(data.summary?.net_paid_fen));
    setText("revenuePaidOrders", this.formatInteger(data.summary?.paid_orders));
    setText(
      "revenueAverageOrder",
      this.formatFenCurrency(data.summary?.average_order_value_fen),
    );

    this.applyRevenueKpiTone("revenueTodayNet", data.today?.net_paid_fen);
    this.applyRevenueKpiTone("revenueRangeNet", data.summary?.net_paid_fen);
    this.applyRevenueKpiTone("revenueRangeRefund", -(data.summary?.refunded_fen || 0));
    this.renderRevenueSettlementSummary(data);

    const breakdownSummary = document.getElementById("revenueBreakdownSummary");
    if (breakdownSummary) {
      breakdownSummary.textContent = `${this.formatInteger(
        data.product_breakdown?.length,
      )} product dimensions · ${this.describeRevenueRange()}`;
    }

    void this.renderRevenueCharts(data);
    this.renderRevenueTodayOrderTable();
    this.renderRevenueUserTable();
    this.renderRevenueDailyTable();
    this.renderRevenueProductTable();
  }

  // The charts wait for Chart.js, which only this tab uses; the tables do not.
  async renderRevenueCharts(data) {
    try {
      await this.loadChartLibrary();
    } catch (error) {
      console.error(error);
      return;
    }
    // Newer statistics have been rendered while the script was loading.
    if (this.revenueStatsData !== data) return;

    this.renderRevenueTrendChart();
    this.renderRevenueKindChart();
    this.renderRevenuePayMethodChart();
  }

  renderRevenueSettlementSummary(data) {
    const summary = data?.summary || {};
    const startDate = data?.start_date || this.revenueCurrentRange?.startDate || "-";
    const endDate = data?.end_date || this.revenueCurrentRange?.endDate || "-";
    const isPreviousMonth = this.revenueCurrentRange?.preset === "previous-month";
    const isCurrentMonth = this.revenueCurrentRange?.preset === "current-month";
    const setText = (id, value) => {
      const element = document.getElementById(id);
      if (element) {
        element.textContent = value;
      }
    };

    setText(
      "revenueSettlementTitle",
      isPreviousMonth
        ? "Last Month Close"
        : isCurrentMonth
          ? "This Month Summary"
          : "Range Revenue Summary",
    );
    setText("revenueSettlementRange", `Range: ${startDate} ~ ${endDate}`);
    setText("revenueSettlementNet", this.formatFenCurrency(summary.net_paid_fen));
    setText("revenueSettlementGross", this.formatFenCurrency(summary.gross_paid_fen));
    setText("revenueSettlementRefund", this.formatFenCurrency(summary.refunded_fen));
    setText("revenueSettlementOrders", this.formatInteger(summary.paid_orders));
    this.applyRevenueKpiTone("revenueSettlementNet", summary.net_paid_fen);
    this.applyRevenueKpiTone("revenueSettlementRefund", -(summary.refunded_fen || 0));
  }

  applyRevenueKpiTone(id, fenValue) {
    const element = document.getElementById(id);
    if (!element) return;
    element.classList.remove("revenue-kpi-positive", "revenue-kpi-negative");
    if (Number(fenValue || 0) > 0) {
      element.classList.add("revenue-kpi-positive");
    } else if (Number(fenValue || 0) < 0) {
      element.classList.add("revenue-kpi-negative");
    }
  }

  getRevenueTrendConfig() {
    switch (this.revenueTrendMetric) {
      case "gross":
        return {
          key: "gross_paid_fen",
          label: "Gross",
          color: "#2563eb",
          isCurrency: true,
          type: "line",
        };
      case "refund":
        return {
          key: "refunded_fen",
          label: "Refunds",
          color: "#ea580c",
          isCurrency: true,
          type: "bar",
        };
      case "orders":
        return {
          key: "paid_orders",
          label: "Paid Orders",
          color: "#8b5cf6",
          isCurrency: false,
          type: "bar",
        };
      case "net":
      default:
        return {
          key: "net_paid_fen",
          label: "Net Revenue",
          color: "#059669",
          isCurrency: true,
          type: "line",
        };
    }
  }

  renderRevenueTrendChart() {
    const canvas = document.getElementById("revenueTrendChart");
    if (!canvas || typeof Chart === "undefined" || !this.revenueStatsData) return;

    const daily = Array.isArray(this.revenueStatsData.daily)
      ? this.revenueStatsData.daily
      : [];
    const trendConfig = this.getRevenueTrendConfig();
    const labels = daily.map((item) => item.date.slice(5));
    const values = daily.map((item) => Number(item[trendConfig.key] || 0));

    if (this.revenueTrendChart) {
      this.revenueTrendChart.destroy();
      this.revenueTrendChart = null;
    }

    this.revenueTrendChart = new Chart(canvas, {
      type: trendConfig.type,
      data: {
        labels,
        datasets: [
          {
            label: trendConfig.label,
            data: values,
            borderColor: trendConfig.color,
            backgroundColor:
              trendConfig.type === "line"
                ? `${trendConfig.color}20`
                : `${trendConfig.color}CC`,
            fill: trendConfig.type === "line",
            tension: 0.3,
            borderWidth: 2,
            pointRadius: trendConfig.type === "line" ? 3 : 0,
            pointHoverRadius: trendConfig.type === "line" ? 5 : 0,
            borderRadius: trendConfig.type === "bar" ? 8 : 0,
            maxBarThickness: trendConfig.type === "bar" ? 28 : undefined,
          },
        ],
      },
      options: {
        responsive: true,
        maintainAspectRatio: false,
        interaction: {
          mode: "index",
          intersect: false,
        },
        plugins: {
          legend: {
            display: false,
          },
          tooltip: {
            callbacks: {
              label: (context) => {
                const value = Number(context.parsed.y || 0);
                return trendConfig.isCurrency
                  ? `${trendConfig.label}: ${this.formatFenCurrency(value)}`
                  : `${trendConfig.label}: ${this.formatInteger(value)}`;
              },
            },
          },
        },
        scales: {
          x: {
            grid: {
              display: false,
            },
            ticks: {
              color: "#6b7280",
            },
          },
          y: {
            beginAtZero: true,
            ticks: {
              color: "#6b7280",
              callback: (value) =>
                trendConfig.isCurrency
                  ? this.formatFenCurrency(Number(value))
                  : this.formatInteger(value),
            },
          },
        },
      },
    });
  }

  renderRevenueKindChart() {
    const canvas = document.getElementById("revenueKindChart");
    if (!canvas || typeof Chart === "undefined" || !this.revenueStatsData) return;

    const rows = Array.isArray(this.revenueStatsData.kind_breakdown)
      ? this.revenueStatsData.kind_breakdown
      : [];
    const labels = rows.map((item) => this.getRevenueKindLabel(item.kind));
    const values = rows.map((item) => Number(item.gross_paid_fen || 0));

    if (this.revenueKindChart) {
      this.revenueKindChart.destroy();
      this.revenueKindChart = null;
    }

    this.revenueKindChart = new Chart(canvas, {
      type: "doughnut",
      data: {
        labels,
        datasets: [
          {
            data: values,
            backgroundColor: [
              "#2563eb",
              "#10b981",
              "#8b5cf6",
              "#f59e0b",
              "#ec4899",
              "#06b6d4",
            ],
            borderWidth: 2,
            borderColor: "#ffffff",
          },
        ],
      },
      options: {
        responsive: true,
        maintainAspectRatio: false,
        cutout: "58%",
        plugins: {
          legend: {
            position: "bottom",
            labels: {
              padding: 14,
              usePointStyle: true,
            },
          },
          tooltip: {
            callbacks: {
              label: (context) =>
                `${context.label}: ${this.formatFenCurrency(context.parsed)}`,
            },
          },
        },
      },
    });
  }

  renderRevenuePayMethodChart() {
    const canvas = document.getElementById("revenuePayMethodChart");
    if (!canvas || typeof Chart === "undefined" || !this.revenueStatsData) return;

    const rows = Array.isArray(this.revenueStatsData.payment_method_breakdown)
      ? this.revenueStatsData.payment_method_breakdown
      : [];
    const labels = rows.map((item) => this.getRevenuePayMethodLabel(item.pay_method));
    const values = rows.map((item) => Number(item.gross_paid_fen || 0));

    if (this.revenuePayMethodChart) {
      this.revenuePayMethodChart.destroy();
      this.revenuePayMethodChart = null;
    }

    this.revenuePayMethodChart = new Chart(canvas, {
      type: "doughnut",
      data: {
        labels,
        datasets: [
          {
            data: values,
            backgroundColor: ["#0ea5e9", "#2563eb", "#7c3aed", "#16a34a"],
            borderWidth: 2,
            borderColor: "#ffffff",
          },
        ],
      },
      options: {
        responsive: true,
        maintainAspectRatio: false,
        cutout: "58%",
        plugins: {
          legend: {
            position: "bottom",
            labels: {
              padding: 14,
              usePointStyle: true,
            },
          },
          tooltip: {
            callbacks: {
              label: (context) =>
                `${context.label}: ${this.formatFenCurrency(context.parsed)}`,
            },
          },
        },
      },
    });
  }

  renderRevenueTodayOrderTable() {
    const tableBody = document.querySelector("#revenueTodayOrderTable tbody");
    if (!tableBody) return;

    const rows = (
      Array.isArray(this.revenueStatsData?.today_orders)
        ? this.revenueStatsData.today_orders
        : []
    ).slice(0, REVENUE_TODAY_ORDERS_LIMIT);
    if (!rows.length) {
      tableBody.innerHTML = `
        <tr class="table-row">
          <td colspan="8" class="text-center text-gray-500 py-6">No paid orders today</td>
        </tr>
      `;
      return;
    }

    tableBody.innerHTML = rows
      .map((item) => {
        const userId = item.user_id ?? "-";
        const tenantLabel =
          item.tenant_name || item.tenant_code
            ? [item.tenant_name, item.tenant_code].filter(Boolean).join(" / ")
            : this.getYPayTenantCode() || "-";
        const productName = item.product_name || item.name || item.description || "-";
        const productCode = item.product_code || item.code || "";
        const productKind = this.getRevenueKindLabel(item.product_kind || item.kind);
        const productMeta = [productKind, productCode].filter(Boolean).join(" / ");
        const amountFen = item.amount_fen ?? item.amount ?? 0;
        const paidAt = item.paid_at ? new Date(item.paid_at) : null;
        const paidAtText =
          paidAt && !Number.isNaN(paidAt.getTime())
            ? this.formatRevenueDateTime(paidAt)
            : "-";

        return `
          <tr class="table-row">
            <td data-label="Paid At">${this.escapeHTML(paidAtText)}</td>
            <td data-label="User">#${this.escapeHTML(userId)}</td>
            <td data-label="Tenant">${this.escapeHTML(tenantLabel)}</td>
            <td data-label="Order No.">
              <div class="font-medium">${this.escapeHTML(item.out_trade_no || "-")}</div>
              <div class="text-xs text-gray-500">ID: ${this.escapeHTML(item.id ?? "-")}</div>
            </td>
            <td data-label="Product">
              <div class="font-medium">${this.escapeHTML(productName)}</div>
              <div class="text-xs text-gray-500">${this.escapeHTML(productMeta || "-")}</div>
            </td>
            <td data-label="Amount">${this.formatFenCurrency(amountFen)}</td>
            <td data-label="Method">${this.escapeHTML(this.getRevenuePayMethodLabel(item.pay_method))}</td>
            <td data-label="Status">${this.escapeHTML(this.getRevenueOrderStatusLabel(item.status))}</td>
          </tr>
        `;
      })
      .join("");
  }

  renderRevenueUserTable() {
    const tableBody = document.querySelector("#revenueUserTable tbody");
    if (!tableBody) return;

    const rows = (
      Array.isArray(this.revenueStatsData?.user_breakdown)
        ? this.revenueStatsData.user_breakdown
        : []
    ).slice(0, REVENUE_USER_RANKING_LIMIT);
    if (!rows.length) {
      tableBody.innerHTML = `
        <tr class="table-row">
          <td colspan="8" class="text-center text-gray-500 py-6">No payment ranking data for the selected range</td>
        </tr>
      `;
      return;
    }

    tableBody.innerHTML = rows
      .map((item, index) => {
        const tenantLabel =
          item.tenant_name || item.tenant_code
            ? [item.tenant_name, item.tenant_code].filter(Boolean).join(" / ")
            : "-";

        return `
          <tr class="table-row">
            <td data-label="Rank">${this.formatInteger(index + 1)}</td>
            <td data-label="User">#${this.escapeHTML(item.user_id ?? "-")}</td>
            <td data-label="Tenant">${this.escapeHTML(tenantLabel)}</td>
            <td data-label="Gross Paid">${this.formatFenCurrency(item.gross_paid_fen)}</td>
            <td data-label="Refund">${this.formatFenCurrency(item.refunded_fen)}</td>
            <td data-label="Net Paid">${this.formatFenCurrency(item.net_paid_fen)}</td>
            <td data-label="Orders">${this.formatInteger(item.paid_orders)}</td>
            <td data-label="AOV">${this.formatFenCurrency(item.average_order_value_fen)}</td>
          </tr>
        `;
      })
      .join("");
  }

  renderRevenueDailyTable() {
    const tableBody = document.querySelector("#revenueDailyTable tbody");
    if (!tableBody) return;

    const rows = Array.isArray(this.revenueStatsData?.daily)
      ? [...this.revenueStatsData.daily]
          .filter((item) => Number(item.net_paid_fen || 0) !== 0)
          .reverse()
      : [];
    if (!rows.length) {
      tableBody.innerHTML = `
        <tr class="table-row">
          <td colspan="6" class="text-center text-gray-500 py-6">No revenue data for this range</td>
        </tr>
      `;
      return;
    }

    tableBody.innerHTML = rows
      .map(
        (item) => `
          <tr class="table-row">
            <td data-label="Date">${this.escapeHTML(item.date || "-")}</td>
            <td data-label="Gross">${this.formatFenCurrency(item.gross_paid_fen)}</td>
            <td data-label="Refunds">${this.formatFenCurrency(item.refunded_fen)}</td>
            <td data-label="Net">${this.formatFenCurrency(item.net_paid_fen)}</td>
            <td data-label="Paid Orders">${this.formatInteger(item.paid_orders)}</td>
            <td data-label="Refunded Orders">${this.formatInteger(item.refunded_orders)}</td>
          </tr>
        `,
      )
      .join("");
  }

  renderRevenueProductTable() {
    const tableBody = document.querySelector("#revenueProductTable tbody");
    if (!tableBody) return;

    const rows = Array.isArray(this.revenueStatsData?.product_breakdown)
      ? this.revenueStatsData.product_breakdown
      : [];
    if (!rows.length) {
      tableBody.innerHTML = `
        <tr class="table-row">
          <td colspan="7" class="text-center text-gray-500 py-6">No product revenue data</td>
        </tr>
      `;
      return;
    }

    tableBody.innerHTML = rows
      .map(
        (item) => `
          <tr class="table-row">
            <td data-label="Type">${this.escapeHTML(this.getRevenueKindLabel(item.kind))}</td>
            <td data-label="Product">
              <div class="font-medium">${this.escapeHTML(item.name || item.code || "-")}</div>
              <div class="text-xs text-gray-500">${this.escapeHTML(item.code || "-")}</div>
            </td>
            <td data-label="Gross">${this.formatFenCurrency(item.gross_paid_fen)}</td>
            <td data-label="Refunds">${this.formatFenCurrency(item.refunded_fen)}</td>
            <td data-label="Net">${this.formatFenCurrency(item.net_paid_fen)}</td>
            <td data-label="Paid Orders">${this.formatInteger(item.paid_orders)}</td>
            <td data-label="Refunded Orders">${this.formatInteger(item.refunded_orders)}</td>
          </tr>
        `,
      )
      .join("");
  }

  destroyRevenueCharts() {
    ["revenueTrendChart", "revenueKindChart", "revenuePayMethodChart"].forEach((key) => {
      if (this[key]) {
        this[key].destroy();
        this[key] = null;
      }
    });
  }

  prefixCurrency(value) {
    return `¥${value}`;
  }

  formatNumber(num, type = "currency") {
    if (typeof num !== "number") {
      return type === "currency" ? this.prefixCurrency("0.00") : "0";
    }
    if (Math.abs(num) >= 100000000) {
      return type === "currency" ? this.prefixCurrency(num.toExponential(2)) : num.toExponential(2);
    }
    if (type === "currency") {
      return this.prefixCurrency(num.toFixed(2));
    } else if (type === "limit") {
      return Math.round(num).toLocaleString();
    }
    return num.toFixed(2);
  }

}

window.xaiAdmin = new XAIAdminManager();
