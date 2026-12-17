const ADMIN_USER_BALANCE_CACHE_TTL_MS = 60 * 1000;
const REVENUE_USER_RANKING_LIMIT = 100;
const REVENUE_TODAY_ORDERS_LIMIT = 100;
const ADMIN_REFUND_LOOKUP_TIMEOUT_MS = 15 * 1000;
const REVENUE_TIMEZONE_OFFSET_MINUTES = 480;

class XAIAdminManager {
  constructor() {
    this.currentApiKey = null;
    this.currentUser = null;
    this.currentTab = "api"; // 页面初始激活的 tab（index.html 中 data-tab="api" 默认带 active）
    this.currentUserStatusPromise = null;
    this.currentUserStatusRequestSeq = 0;
    this.editKeyModalRequestSeq = 0;
    this.lastBalanceUpdate = 0;
    this.referralEnabled = this.isReferralFeatureEnabled();
    this.logsData = null;
    this.initialConfigValues = {}; // 记录初始加载的配置值
    this.configLoadSuccess = false; // 跟踪配置是否成功加载
    this.providerLevelLookup = this.createEmptyProviderLevelLookup();
    this.addProviderFormRef = null;
    this.addProviderLevelAutofillHandler = null;
    this.xpayBaseUrl = null;
    this.hasXPayConfig = false; // 仅在明确配置了租户级 XPAY_API 时为 true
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

    // 集中管理所有API配置
    this.apiConfig = {
      baseUrl: "",
      manageUrl: "",
      endpoints: {
        // 认证相关
        status: "/dashboard/status",
        signup: "/x-sign",

        // 配置管理（PRICING 也通过 /x-config 管理）
        config: "/x-config",
        pricing: "/x-pricing",

        // Provider管理
        keys: "/x-keys",

        // 新闻管理
        news: "/x-news",

        // 日志管理
        logs: "/dashboard/logs",
      },
    };

    this.providerPresets = [
      {
        id: "openai",
        name: "OpenAI",
        provider: "https://api.openai.com",
        label: "OpenAI · https://api.openai.com",
        secretPlaceholder: "sk-...（OpenAI API Key）",
        hint: "适用于 OpenAI 官方 API，Secret Key 需以 sk- 开头。",
        match: (value) => value.includes("api.openai.com"),
      },
      {
        id: "command-code",
        name: "Command Code",
        provider: "https://api.commandcode.ai",
        label: "Command Code · https://api.commandcode.ai",
        secretPlaceholder: "CMD_API_KEY",
        hint: "适用于 Command Code Provider API，建议 Provider 使用 https://api.commandcode.ai；官方完整的 /provider/v1 地址也会自动规范化。",
        match: (value) => value.includes("api.commandcode.ai"),
      },
      {
        id: "anthropic",
        name: "Claude",
        provider: "https://api.anthropic.com",
        label: "Claude · https://api.anthropic.com",
        secretPlaceholder: "sk-ant-...（Claude API Key）",
        hint: "适用于 Anthropic Claude 官方 API，Secret Key 通常以 sk-ant- 开头。",
        match: (value) => value.includes("api.anthropic.com"),
      },
      {
        id: "cloudflare-gateway",
        name: "Cloudflare AI Gateway",
        provider:
          "https://gateway.ai.cloudflare.com/v1/ACCOUNT_ID/GATEWAY_ID/custom-aws/claude/aws",
        label: "Cloudflare AI Gateway · https://gateway.ai.cloudflare.com",
        secretPlaceholder: "Cloudflare AI Gateway Token",
        hint: "Provider 需填写完整 Gateway 路径，SecretKey 使用 Cloudflare AI Gateway Token，系统会自动设置 cf-aig-authorization。",
        match: (value) => value.includes("gateway.ai.cloudflare.com"),
      },
      {
        id: "gemini",
        name: "Google Gemini",
        provider: "https://generativelanguage.googleapis.com",
        label: "Google Gemini · https://generativelanguage.googleapis.com",
        hint: "适用于 Google Gemini API，使用 API Key 认证。",
        match: (value) => value.includes("generativelanguage.googleapis.com"),
      },
      {
        id: "gemini-api",
        name: "Gemini API",
        provider: "https://aiplatform.googleapis.com",
        label: "Gemini API · https://aiplatform.googleapis.com",
        hint: "适用于 Google Gemini API Platform，使用 API Key 认证。",
        match: (value) => value.includes("aiplatform.googleapis.com") && !value.includes("locations"),
      },
      {
        id: "xai",
        name: "xAI (Grok)",
        provider: "https://api.x.ai",
        label: "xAI (Grok) · https://api.x.ai",
        hint: "适用于 xAI 的 Grok 系列模型。",
        match: (value) => value.includes("api.x.ai"),
      },
      {
        id: "perplexity",
        name: "Perplexity",
        provider: "https://api.perplexity.ai",
        label: "Perplexity · https://api.perplexity.ai",
        hint: "适用于 Perplexity Sonar，建议确认账户已启用 API。",
        match: (value) => value.includes("api.perplexity.ai"),
      },
      {
        id: "mistral",
        name: "Mistral",
        provider: "https://api.mistral.ai",
        label: "Mistral · https://api.mistral.ai",
        hint: "适用于 Mistral 官方 API，支持 mistral/codestral 系列模型。",
        match: (value) => value.includes("api.mistral.ai"),
      },
      {
        id: "deepseek",
        name: "DeepSeek",
        provider: "https://api.deepseek.com",
        label: "DeepSeek · https://api.deepseek.com",
        hint: "适用于 DeepSeek 模型，Secret Key 通常以 sk- 开头。",
        match: (value) => value.includes("api.deepseek.com"),
      },
      {
        id: "fireworks",
        name: "Fireworks AI",
        provider: "https://api.fireworks.ai",
        label: "Fireworks AI · https://api.fireworks.ai",
        hint: "适用于 Fireworks AI 推理平台，系统会自动兼容其 inference 路径。",
        match: (value) => value.includes("api.fireworks.ai"),
      },
      {
        id: "cohere",
        name: "Cohere",
        provider: "https://api.cohere.ai",
        label: "Cohere · https://api.cohere.ai",
        hint: "适用于 Cohere Command、Embed、Rerank 系列模型。",
        match: (value) => value.includes("api.cohere.ai"),
      },
      {
        id: "moonshot",
        name: "Moonshot (Kimi)",
        provider: "https://api.moonshot.cn",
        label: "Moonshot (Kimi) · https://api.moonshot.cn",
        hint: "适用于 Moonshot Kimi，国内网络需配置可达性。",
        match: (value) => value.includes("api.moonshot.cn"),
      },
      {
        id: "kimi-for-coding",
        name: "Kimi-For-Coding",
        provider: "https://api.kimi.com/coding/",
        label: "Kimi-For-Coding · https://api.kimi.com/coding/",
        secretPlaceholder: "Kimi API Key",
        hint: "适用于 Kimi 会员计划中面向代码开发场景提供的编码增值会员权益。",
        match: (value) => value.includes("api.kimi.com/coding"),
      },
      {
        id: "openrouter",
        name: "OpenRouter",
        provider: "https://openrouter.ai/api",
        label: "OpenRouter · https://openrouter.ai",
        hint: "适用于 OpenRouter 聚合路由，可在 SecretKey 中使用 or- 前缀密钥。",
        match: (value) => value.includes("openrouter.ai"),
      },
      {
        id: "xairouter",
        name: "XAI Router",
        provider: "https://api.xairouter.com",
        label: "XAI Router · https://api.xairouter.com",
        secretPlaceholder: "sk-...（XAI Router API Key）",
        hint: "适用于 XAI Router 聚合路由，Provider 请填写统一 API Base URL，兼容 OpenAI / Anthropic 官方路径。用于 gpt-live-1.1 语音时，另建一个 Key，配置类型选 OpenAI Live 兼容上游，并放到 gpt-live-1.1 所在档位。",
        match: (value) => value.includes("api.xairouter.com"),
      },
      {
        id: "azure",
        name: "Azure OpenAI",
        provider: "https://your-resource.openai.azure.com",
        label: "Azure OpenAI · https://{resource}.openai.azure.com",
        providerType: "azure",
        secretPlaceholder: "Azure API Key",
        hint: "Provider 需替换为实际 Azure 资源域名，并填写下方部署映射与版本。",
        match: (value) => value.includes(".openai.azure.com"),
      },
      {
        id: "vertex",
        name: "Google Vertex AI",
        provider: "https://aiplatform.googleapis.com",
        label: "Google Vertex AI · aiplatform.googleapis.com",
        providerType: "vertex",
        hint: "Provider 建议填写 Vertex Base URL，需补充服务账号配置。",
        match: (value) => value.includes("aiplatform.googleapis.com"),
      },
      {
        id: "ark",
        name: "火山方舟",
        provider: "https://ark.cn-beijing.volces.com",
        label: "Ark Code · https://ark.cn-beijing.volces.com",
        secretPlaceholder: "火山引擎 API Key",
        hint: "适用于字节跳动旗下火山引擎平台提供的编码辅助模型，需携带火山 API Key。",
        match: (value) => value.includes("ark.cn-beijing.volces.com"),
      },
      {
        id: "siliconflow",
        name: "SiliconFlow",
        provider: "https://api.siliconflow.cn",
        label: "SiliconFlow · https://api.siliconflow.cn",
        hint: "适用于 SiliconFlow API，支持多种开源模型。",
        match: (value) => value.includes("siliconflow.cn"),
      },
      {
        id: "qwen",
        name: "Qwen",
        provider: "https://dashscope.aliyuncs.com",
        label: "Qwen · https://dashscope.aliyuncs.com",
        hint: "适用于阿里云百炼平台的通义千问原生 API 模式。",
        match: (value) => value === "https://dashscope.aliyuncs.com",
      },
      {
        id: "aliyun-coding-plan",
        name: "阿里云Coding Plan",
        provider: "https://coding.dashscope.aliyuncs.com",
        label: "阿里云Coding Plan · https://coding.dashscope.aliyuncs.com",
        secretPlaceholder: "sk-sp-...（Coding Plan API Key）",
        hint: "适用于阿里云百炼 Coding Plan，Provider 保持为 https://coding.dashscope.aliyuncs.com 即可。",
        match: (value) => value.includes("coding.dashscope.aliyuncs.com"),
      },
      {
        id: "tencent-coding-plan",
        name: "腾讯云Coding Plan",
        provider: "https://api.lkeap.cloud.tencent.com",
        label: "腾讯云Coding Plan · https://api.lkeap.cloud.tencent.com",
        secretPlaceholder: "sk-sp-...（Coding Plan API Key）",
        hint: "适用于腾讯云 Coding Plan，Provider 保持为 https://api.lkeap.cloud.tencent.com 即可。",
        match: (value) => value.includes("api.lkeap.cloud.tencent.com"),
      },
      {
        id: "groq",
        name: "Groq",
        provider: "https://api.groq.com",
        label: "Groq · https://api.groq.com",
        hint: "适用于 Groq 超快推理引擎，支持 Llama、Mixtral 等模型。",
        match: (value) => value.includes("api.groq.com"),
      },
      {
        id: "cerebras",
        name: "Cerebras",
        provider: "https://api.cerebras.ai",
        label: "Cerebras · https://api.cerebras.ai",
        hint: "适用于 Cerebras 高性能推理平台。",
        match: (value) => value.includes("api.cerebras.ai"),
      },
      {
        id: "deepinfra",
        name: "DeepInfra",
        provider: "https://api.deepinfra.com",
        label: "DeepInfra · https://api.deepinfra.com",
        hint: "适用于 DeepInfra 开源模型托管服务。",
        match: (value) => value.includes("api.deepinfra.com"),
      },
      {
        id: "minimax",
        name: "MiniMax",
        provider: "https://api.minimaxi.com",
        label: "MiniMax · https://api.minimaxi.com",
        secretPlaceholder: "MiniMax API Key",
        hint: "适用于 MiniMax Text Anthropic API。海外用户建议填写 https://api.minimax.io/anthropic，中国区用户建议填写 https://api.minimaxi.com/anthropic；SecretKey 使用 MiniMax 控制台生成的 API Key，并确保请求头携带 anthropic-version=bedrock-2023-05-31。",
        match: (value) =>
          value.includes("api.minimaxi.com") ||
          value.includes("api.minimax.io"),
      },
      {
        id: "glm",
        name: "智谱 GLM",
        provider: "https://open.bigmodel.cn",
        label: "智谱 GLM · https://open.bigmodel.cn",
        hint: "适用于智谱 AI 的 ChatGLM 系列模型。",
        match: (value) => value.includes("open.bigmodel.cn"),
      },
      {
        id: "qianfan",
        name: "百度千帆",
        provider: "https://qianfan.baidubce.com",
        label: "百度千帆 · https://qianfan.baidubce.com",
        hint: "适用于百度千帆大模型平台。",
        match: (value) => value.includes("qianfan.baidubce.com"),
      },
      {
        id: "github",
        name: "GitHub Models",
        provider: "https://models.github.ai",
        label: "GitHub Models · https://models.github.ai",
        hint: "适用于 GitHub 提供的模型服务（微软托管）。",
        match: (value) => value.includes("models.github.ai"),
      },
      {
        id: "huawei",
        name: "华为云",
        provider: "https://api.modelarts-maas.com",
        label: "华为云 · https://api.modelarts-maas.com",
        hint: "适用于华为云 ModelArts 大模型。",
        match: (value) => value.includes("api.modelarts-maas.com"),
      },
      {
        id: "longcat",
        name: "LongCat API",
        provider: "https://api.longcat.chat",
        label: "LongCat API · https://api.longcat.chat",
        hint: "适用于 LongCat API 开放平台，兼容 OpenAI/Anthropic 格式，支持 LongCat-Flash-Chat 和 LongCat-Flash-Thinking 模型。",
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

  // 一次性设置所有API配置, 优先使用运行时注入的 XAI_API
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

    // 设置管理URL
    if (runtimeManageUrl) {
      this.apiConfig.manageUrl = this.ensureProtocol(runtimeManageUrl);
    } else {
      // 默认使用manage子域名
      this.apiConfig.manageUrl = `${protocol}//manage.${mainDomain}`;
    }

    this.updateDOMApiLinks();
    this.setupManageLink();
    this.toggleXPaySections();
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
        console.warn("XPAY_API 必须包含 /t/{tenant_code}，已不再兼容旧 xpay 根路径。");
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
      if (!res.ok) throw new Error(`租户列表加载失败 (${res.status})`);
      const data = await res.json();
      const tenants = Array.isArray(data.tenants) ? data.tenants : [];
      const currentValue = select.value || this.getYPayTenantCode() || "official";
      select.innerHTML = `
        <option value="all">全部店铺</option>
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
      this.showNotification(error.message || "租户列表加载失败", "warning");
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
      if (!res.ok) throw new Error(`租户列表加载失败 (${res.status})`);
      const data = await res.json();
      const tenants = Array.isArray(data.tenants) ? data.tenants : [];
      const dedicatedTenants = tenants.filter(
        (tenant) => tenant && tenant.code && tenant.catalog_mode === "dedicated",
      );
      const currentValue = select.value || "shared";
      select.innerHTML = `
        <option value="shared">共享商品目录</option>
        ${dedicatedTenants
          .map(
            (tenant) =>
              `<option value="${this.escapeHTML(tenant.code)}">${this.escapeHTML(tenant.name || tenant.code)} / ${this.escapeHTML(tenant.code)}（独立）</option>`,
          )
          .join("")}
      `;
      select.value = [...select.options].some((option) => option.value === currentValue)
        ? currentValue
        : "shared";
      if (hint) {
        hint.textContent = dedicatedTenants.length
          ? `可编辑 ${dedicatedTenants.length} 个独立店铺目录；共享模式店铺请编辑共享商品目录。`
          : "暂无独立店铺目录；在 tenants.json 中配置 catalog.mode=dedicated 后会出现在这里。";
      }
      this.catalogTenantOptionsLoaded = true;
    } catch (error) {
      this.showNotification(error.message || "商品目录店铺列表加载失败", "warning");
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
      if (!res.ok) throw new Error(`租户列表加载失败 (${res.status})`);
      const data = await res.json();
      const tenants = Array.isArray(data.tenants) ? data.tenants : [];
      const currentValue = select.value || "all";
      select.innerHTML = `
        <option value="all">全部店铺</option>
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
      this.showNotification(error.message || "发票店铺列表加载失败", "warning");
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

  // 设置用户管理链接
  setupManageLink() {
    const manageLink = document.getElementById("manageUsersLink");
    if (manageLink && this.apiConfig.manageUrl) {
      manageLink.style.display = "block";
      manageLink.onclick = () => {
        window.open(this.apiConfig.manageUrl, "_blank", "noopener,noreferrer");
      };
    }
  }

  // 更新DOM中的所有API链接
  updateDOMApiLinks() {
    const { baseUrl } = this.apiConfig;
    const apiV1Url = `${baseUrl}/v1`;

    // 更新所有API基础URL显示
    document.querySelectorAll(".api-base-url").forEach((el) => {
      el.textContent = apiV1Url;
    });

    document.querySelectorAll(".api-base-url-anthropic").forEach((el) => {
      el.textContent = baseUrl;
    });
  }

  // 获取完整的API端点URL
  getApiUrl(endpoint) {
    return `${this.apiConfig.baseUrl}${this.apiConfig.endpoints[endpoint] || endpoint}`;
  }

  // ===== 统一格式化函数 =====
  // 格式化JSON为紧凑格式
  formatJSON(value) {
    if (!value || !value.trim()) return "";
    try {
      const parsed = JSON.parse(value);
      return JSON.stringify(parsed); // 紧凑格式,无换行无多余空格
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

  // 格式化Key=Value配置
  formatKeyValue(value) {
    if (!value || !value.trim()) return "";
    // 规范化: 移除多余空格,统一分隔符为逗号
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

  // 格式化逗号分隔列表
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
      throw new Error(`STICKY_LEVELS 包含非法 Level: ${invalidTokens.join(", ")}`);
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
      // 保留原始内容以避免误删用户配置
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
      throw new Error("请选择有效的计费类型");
    }
    if (!model) {
      throw new Error("请输入模型 ID");
    }
    return { category, model };
  }

  parsePricingDocument(rawValue) {
    const raw = typeof rawValue === "string" ? rawValue.trim() : "";
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      throw new Error("PRICING 必须是 JSON 对象");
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
      throw new Error(`JSON 大小超限 (${bytes} > 128k)，请精简配置`);
    }
    if (text && parsed) {
      const stats = this.getPricingStats(parsed);
      if (stats.total > 1024) {
        throw new Error(`条目数量超限 (${stats.total} > 1024)`);
      }
    }
  }

  async fetchPricingDocument() {
    const res = await fetch(this.getApiUrl("config"), {
      headers: { Authorization: `Bearer ${this.currentApiKey}` },
    });
    if (!res.ok) throw new Error(`加载失败 (${res.status})`);
    const data = await res.json();
    const rawVal =
      data && data.configs && typeof data.configs.PRICING === "string"
        ? data.configs.PRICING
        : "";
    try {
      return { raw: rawVal, pricing: this.parsePricingDocument(rawVal) };
    } catch (error) {
      throw new Error(`当前 PRICING JSON 无法解析：${error.message}`);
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
    const detail = issues.join(" / ") || body?.error || `保存失败 (${res.status})`;
    const partial = res.ok && body?.success === false;
    throw new Error(partial ? `部分配置已保存。 ${detail}` : detail);
  }

  async fetchPricingCatalog() {
    const res = await fetch(this.getApiUrl("pricing"), {
      headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
      cache: "no-store",
    });
    if (!res.ok) {
      throw new Error(`加载生效价失败 (${res.status})`);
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
        '<div class="pricing-model-preview__empty">当前生效价格中未找到该模型。请确认计费类型和模型 ID，或先保存 Owner 覆盖。</div>';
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
          <span class="pricing-model-preview__badge pricing-model-preview__badge--active">模型倍率 ${this.escapeHTML(this.formatPricingValue(modelRate))}</span>
          <span class="pricing-model-preview__badge">用户倍率 ${this.escapeHTML(this.formatPricingValue(userRate))}</span>
          <span class="pricing-model-preview__badge">Factor ${this.escapeHTML(this.formatPricingValue(factor))}</span>
          <span class="pricing-model-preview__badge pricing-model-preview__badge--active">生效倍率 ${this.escapeHTML(this.formatPricingValue(multiplier))}</span>
          ${record.override ? '<span class="pricing-model-preview__badge pricing-model-preview__badge--override">Owner 覆盖</span>' : ""}
          ${record.custom ? '<span class="pricing-model-preview__badge pricing-model-preview__badge--override">自定义模型</span>' : ""}
        </div>
      </div>
      <div class="pricing-model-preview__body">
        <table class="pricing-model-preview__table">
          <thead>
            <tr>
              <th>字段</th>
              <th>系统默认</th>
              <th>当前基数</th>
              <th>生效倍率</th>
              <th>最终价</th>
            </tr>
          </thead>
          <tbody>
            ${rows || '<tr><td colspan="5">暂无可展示的数值字段</td></tr>'}
          </tbody>
        </table>
      </div>
    `;
  }

  clearPricingModelPreview() {
    const preview = document.getElementById("pricingModelPreview");
    if (!preview) return;
    preview.innerHTML =
      '<div class="pricing-model-preview__empty">选择模型后查看系统默认、Owner 生效基数、倍率和最终展示价。</div>';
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
    this.setLoadingState(btn, true, "读取中...");
    try {
      const catalog = await this.fetchPricingCatalog();
      this.renderPricingModelPreview(
        this.findPricingCatalogRecord(catalog, selection.category, selection.model),
      );
    } catch (error) {
      this.showNotification(error.message || "加载生效价失败", "error");
      const preview = document.getElementById("pricingModelPreview");
      if (preview) {
        preview.innerHTML = `<div class="pricing-model-preview__empty">${this.escapeHTML(error.message || "加载生效价失败")}</div>`;
      }
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  validatePricingNumbers(value, path, errors) {
    if (typeof value === "number") {
      if (!Number.isFinite(value) || value < 0) {
        errors.push(`${path} 必须是有限非负数`);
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
      throw new Error("请输入该模型价格 JSON");
    }
    let entry;
    try {
      entry = JSON.parse(raw);
    } catch (error) {
      throw new Error(`模型价格 JSON 格式不合法：${error.message}`);
    }
    if (!entry || typeof entry !== "object" || Array.isArray(entry)) {
      throw new Error("模型价格必须是 JSON 对象");
    }
    if (!Object.prototype.hasOwnProperty.call(entry, "Rates")) {
      throw new Error("Rates 必填；如需免费模型请显式填写 0");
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
    this.setPricingModelHint("已填入当前计费类型模版，请按需调整后保存。", "success");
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
    this.setLoadingState(btn, true, "读取中...");
    try {
      const { pricing } = await this.fetchPricingDocument();
      const entry = pricing[selection.category]?.[selection.model];
      const textarea = document.getElementById("pricingModelJSON");
      if (entry && typeof entry === "object" && !Array.isArray(entry)) {
        textarea.value = JSON.stringify(entry, null, 2);
        this.setPricingModelHint(`已读取 ${selection.category}.${selection.model} 的 Owner 覆盖。`, "success");
      } else {
        textarea.value = JSON.stringify(this.getPricingModelTemplate(selection.category), null, 2);
        this.setPricingModelHint("当前没有 Owner 覆盖；已填入模版，保存后会新增覆盖。", "warning");
      }
      this.animatePricingFill(textarea);
      await this.refreshPricingModelPreview();
    } catch (error) {
      this.showNotification(error.message || "读取模型价格失败", "error");
      this.setPricingModelHint(error.message || "读取模型价格失败", "error");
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
    this.setLoadingState(btn, true, "保存中...");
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
      this.setPricingModelHint(`${selection.model} 覆盖已保存，后续请求立即按新价格计费。`, "success");
      await this.refreshPricingModelPreview();
      this.showNotification("模型价格已保存并生效", "success");
    } catch (error) {
      this.showNotification(error.message || "保存模型价格失败", "error");
      this.setPricingModelHint(error.message || "保存模型价格失败", "error");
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
    this.setLoadingState(btn, true, "删除中...");
    try {
      const { pricing } = await this.fetchPricingDocument();
      const categoryMap = pricing[selection.category];
      if (!categoryMap || typeof categoryMap !== "object" || Array.isArray(categoryMap) || !Object.prototype.hasOwnProperty.call(categoryMap, selection.model)) {
        this.setPricingModelHint("当前模型没有 Owner 覆盖，无需删除。", "warning");
        this.showNotification("当前模型没有覆盖配置", "warning");
        return;
      }
      delete categoryMap[selection.model];
      const text = this.stringifyPricingDocumentForSave(pricing);
      this.validatePricingPayload(text, pricing);
      await this.writePricingConfig(text);
      this.updatePricingTextareaFromDocument(pricing);
      const textarea = document.getElementById("pricingModelJSON");
      if (textarea) textarea.value = JSON.stringify(this.getPricingModelTemplate(selection.category), null, 2);
      this.setPricingModelHint(`${selection.model} 覆盖已删除，将回退系统默认定价。`, "success");
      await this.refreshPricingModelPreview();
      this.showNotification("模型覆盖已删除，已恢复默认定价", "success");
    } catch (error) {
      this.showNotification(error.message || "删除模型覆盖失败", "error");
      this.setPricingModelHint(error.message || "删除模型覆盖失败", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  // ===== Owner 定价差量（通过 /x-config: PRICING） =====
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

    // 为移动端优化：使用可换行的徽章式布局展示统计
    info.classList.add("pricing-stats");
    const chip = (label, count, cls, withDot = true) =>
      `<span class="pricing-chip ${cls}">` +
      (withDot ? '<span class="dot"></span>' : "") +
      `${label} <strong>${Number(count || 0).toLocaleString()}</strong>` +
      `</span>`;

    const parts = [];
    // 总条目放在最前
    parts.push(chip("条目", s.total, "pricing-chip--total"));
    // 仅显示有值的分类，避免冗余
    if (s.chat) parts.push(chip("Chat", s.chat, "chip--chat"));
    if (s.img) parts.push(chip("Img", s.img, "chip--img"));
    if (s.video) parts.push(chip("Video", s.video, "chip--video"));
    if (s.audio) parts.push(chip("Audio", s.audio, "chip--audio"));
    if (s.call) parts.push(chip("Call", s.call, "chip--call"));
    if (s.rerank) parts.push(chip("Rerank", s.rerank, "chip--rerank"));
    if (s.ft) parts.push(chip("FT", s.ft, "chip--ft"));
    // 按需精简：不显示字节数，仅显示有值的分类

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
        toast: "已填充模版1，可按需调整数值。",
      },
      balancedValue: {
        value: JSON.stringify(valuePack, null, 2),
        toast: "已填充模版2，可按需调整数值。",
      },
      clear: {
        value: "",
        toast: "输入已清空，保存后将恢复为系统默认。",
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
      if (!res.ok) throw new Error(`加载失败 (${res.status})`);
      const data = await res.json();
      const rawVal =
        data && data.configs && typeof data.configs.PRICING === "string"
          ? data.configs.PRICING
          : "";
      textarea.value = this.formatPricingJson(rawVal);
      this.updatePricingStats();
      this.showNotification("定价已加载", "success");
    } catch (e) {
      this.showNotification(e.message || "加载失败", "error");
    }
  }

  async savePricing() {
    const btn = document.getElementById("savePricingBtn");
    const textarea = document.getElementById("pricingJSON");
    let text = textarea.value.trim();

    // JSON 格式验证和自动格式化
    let parsed;
    try {
      if (text) {
        parsed = JSON.parse(text);
        // 自动格式化JSON，去除多余空行和空格
        text = JSON.stringify(parsed);
        textarea.value = text;
      }
    } catch {
      this.showNotification("JSON 格式不合法", "error");
      return;
    }

    try {
      this.validatePricingPayload(text, parsed);
    } catch (error) {
      this.showNotification(error.message, "error");
      return;
    }

    this.setLoadingState(btn, true, "保存中...");
    try {
      await this.writePricingConfig(text);
      this.showNotification("✅ 定价已保存并生效", "success");
    } catch (e) {
      this.showNotification(e.message || "保存失败", "error");
    } finally {
      this.setLoadingState(btn, false);
      this.updatePricingStats();
    }
  }

  async clearPricing() {
    const btn = document.getElementById("clearPricingBtn");
    const textarea = document.getElementById("pricingJSON");
    this.setLoadingState(btn, true, "清空中...");
    try {
      const res = await fetch(this.getApiUrl("config"), {
        method: "DELETE",
        headers: {
          Authorization: `Bearer ${this.currentApiKey}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({ keys: ["PRICING"] }),
      });
      if (!res.ok) throw new Error(`清空失败 (${res.status})`);
      textarea.value = "";
      this.updatePricingStats();
      this.showNotification("已恢复为系统默认", "success");
    } catch (e) {
      this.showNotification(e.message || "清空失败", "error");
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
        hint.textContent = `共 ${arr.length} 个套餐；tenant_allowlist 可选，省略表示全部租户可见`;
        return;
      }
    } catch {}
    hint.textContent = "请输入 JSON 数组；tenant_allowlist 可选，省略表示全部租户可见";
  }

  updatePaygStats() {
    const el = document.getElementById("paygProductsJSON");
    const hint = document.getElementById("paygProductsHint");
    if (!el || !hint) return;
    try {
      const arr = JSON.parse(el.value || "[]");
      if (Array.isArray(arr)) {
        hint.textContent = `共 ${arr.length} 个按量卡商品；tenant_allowlist 可选，省略表示全部租户可见`;
        return;
      }
    } catch {}
    hint.textContent = "请输入 JSON 数组；tenant_allowlist 可选，省略表示全部租户可见";
  }

  updateAddonStats() {
    const el = document.getElementById("addonProductsJSON");
    const hint = document.getElementById("addonProductsHint");
    if (!el || !hint) return;
    try {
      const arr = JSON.parse(el.value || "[]");
      if (Array.isArray(arr)) {
        hint.textContent = `共 ${arr.length} 个扩展卡商品；tenant_allowlist 可选，省略表示全部租户可见`;
        return;
      }
    } catch {}
    hint.textContent = "请输入 JSON 数组；tenant_allowlist 可选，省略表示全部租户可见";
  }

  updateServiceStats() {
    const el = document.getElementById("serviceProductsJSON");
    const hint = document.getElementById("serviceProductsHint");
    if (!el || !hint) return;
    try {
      const arr = JSON.parse(el.value || "[]");
      if (Array.isArray(arr)) {
        const digitalCount = arr.filter((item) => item?.delivery_type === "digital").length;
        hint.textContent = `共 ${arr.length} 个服务 / 数字商品${digitalCount ? `，其中数字商品 ${digitalCount} 个` : ""}；tenant_allowlist 可选，省略表示全部租户可见`;
        return;
      }
    } catch {}
    hint.textContent = "请输入 JSON 数组；tenant_allowlist 可选，省略表示全部租户可见";
  }

  async loadSubscriptionPlans() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("本站支付服务不可用，无法加载套餐", "warning");
      return;
    }
    const btn = document.getElementById("loadSubscriptionPlans");
    const textarea = document.getElementById("subscriptionPlansJSON");
    this.setLoadingState(btn, true, "加载中...");
    try {
      const url = this.buildXPayUrl("/subscriptions", { include_inactive: true });
      this.applyCatalogTenantParam(url.searchParams);
      const res = await fetch(url.toString(), {
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
        },
      });
      if (!res.ok) throw new Error(`加载失败 (${res.status})`);
      const data = await res.json();
      textarea.value = JSON.stringify(data || [], null, 2);
      this.updateSubscriptionStats();
      this.showNotification("套餐已加载", "success");
    } catch (e) {
      this.showNotification(e.message || "加载套餐失败", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  async saveSubscriptionPlans() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("本站支付服务不可用，无法保存套餐", "warning");
      return;
    }
    const btn = document.getElementById("saveSubscriptionPlans");
    const textarea = document.getElementById("subscriptionPlansJSON");
    let plans;
    try {
      plans = JSON.parse(textarea.value || "[]");
      if (!Array.isArray(plans) || plans.length === 0) {
        throw new Error("请输入至少1个套餐");
      }
    } catch (e) {
      this.showNotification(e.message || "JSON 解析失败", "error");
      return;
    }

    this.setLoadingState(btn, true, "保存中...");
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
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `保存失败 (${res.status})`));
      this.showNotification("订阅套餐已保存", "success");
    } catch (e) {
      this.showNotification(e.message || "保存失败", "error");
    } finally {
      this.setLoadingState(btn, false);
      this.updateSubscriptionStats();
    }
  }

  async loadPaygProducts() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("本站支付服务不可用，无法加载按量卡", "warning");
      return;
    }
    const btn = document.getElementById("loadPaygProducts");
    const textarea = document.getElementById("paygProductsJSON");
    this.setLoadingState(btn, true, "加载中...");
    try {
      const url = this.buildXPayUrl("/payg-products", { include_inactive: true });
      this.applyCatalogTenantParam(url.searchParams);
      const res = await fetch(url.toString(), {
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
        },
      });
      if (!res.ok) throw new Error(`加载失败 (${res.status})`);
      const data = await res.json();
      textarea.value = JSON.stringify(data || [], null, 2);
      this.updatePaygStats();
      this.showNotification("按量卡商品已加载", "success");
    } catch (e) {
      this.showNotification(e.message || "加载按量卡失败", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  async savePaygProducts() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("本站支付服务不可用，无法保存按量卡", "warning");
      return;
    }
    const btn = document.getElementById("savePaygProducts");
    const textarea = document.getElementById("paygProductsJSON");
    let products;
    try {
      products = JSON.parse(textarea.value || "[]");
      if (!Array.isArray(products)) {
        throw new Error("请输入 JSON 数组");
      }
    } catch (e) {
      this.showNotification(e.message || "JSON 解析失败", "error");
      return;
    }

    this.setLoadingState(btn, true, "保存中...");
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
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `保存失败 (${res.status})`));
      this.showNotification("按量卡商品已保存", "success");
    } catch (e) {
      this.showNotification(e.message || "保存失败", "error");
    } finally {
      this.setLoadingState(btn, false);
      this.updatePaygStats();
    }
  }

  async loadAddonProducts() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("本站支付服务不可用，无法加载扩展卡", "warning");
      return;
    }
    const btn = document.getElementById("loadAddonProducts");
    const textarea = document.getElementById("addonProductsJSON");
    this.setLoadingState(btn, true, "加载中...");
    try {
      const url = this.buildXPayUrl("/addons", { include_inactive: true });
      this.applyCatalogTenantParam(url.searchParams);
      const res = await fetch(url.toString(), {
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
        },
      });
      if (!res.ok) throw new Error(`加载失败 (${res.status})`);
      const data = await res.json();
      textarea.value = JSON.stringify(data || [], null, 2);
      this.updateAddonStats();
      this.showNotification("扩展卡商品已加载", "success");
    } catch (e) {
      this.showNotification(e.message || "加载扩展卡失败", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  async saveAddonProducts() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("本站支付服务不可用，无法保存扩展卡", "warning");
      return;
    }
    const btn = document.getElementById("saveAddonProducts");
    const textarea = document.getElementById("addonProductsJSON");
    let products;
    try {
      products = JSON.parse(textarea.value || "[]");
      if (!Array.isArray(products)) {
        throw new Error("请输入 JSON 数组");
      }
    } catch (e) {
      this.showNotification(e.message || "JSON 解析失败", "error");
      return;
    }

    this.setLoadingState(btn, true, "保存中...");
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
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `保存失败 (${res.status})`));
      this.showNotification("扩展卡商品已保存", "success");
    } catch (e) {
      this.showNotification(e.message || "保存失败", "error");
    } finally {
      this.setLoadingState(btn, false);
      this.updateAddonStats();
    }
  }

  async loadServiceProducts() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("本站支付服务不可用，无法加载服务商品", "warning");
      return;
    }
    const btn = document.getElementById("loadServiceProducts");
    const textarea = document.getElementById("serviceProductsJSON");
    this.setLoadingState(btn, true, "加载中...");
    try {
      const url = this.buildXPayUrl("/services", { include_inactive: true });
      this.applyCatalogTenantParam(url.searchParams);
      const res = await fetch(url.toString(), {
        headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
      });
      if (!res.ok) throw new Error(`加载失败 (${res.status})`);
      const data = await res.json();
      textarea.value = JSON.stringify(data || [], null, 2);
      this.updateServiceStats();
      this.showNotification("服务商品已加载", "success");
    } catch (e) {
      this.showNotification(e.message || "加载服务商品失败", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  async saveServiceProducts() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("本站支付服务不可用，无法保存服务商品", "warning");
      return;
    }
    const btn = document.getElementById("saveServiceProducts");
    const textarea = document.getElementById("serviceProductsJSON");
    let products;
    try {
      products = JSON.parse(textarea.value || "[]");
      if (!Array.isArray(products)) throw new Error("请输入 JSON 数组");
    } catch (e) {
      this.showNotification(e.message || "JSON 解析失败", "error");
      return;
    }

    this.setLoadingState(btn, true, "保存中...");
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
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `保存失败 (${res.status})`));
      this.showNotification("服务商品已保存", "success");
    } catch (e) {
      this.showNotification(e.message || "保存失败", "error");
    } finally {
      this.setLoadingState(btn, false);
      this.updateServiceStats();
    }
  }

  getServiceStatusLabel(status) {
    switch (status) {
      case "pending":
        return "待处理";
      case "completed":
        return "已完成";
      case "cancelled":
        return "已取消";
      default:
        return status || "-";
    }
  }

  async loadServiceOrders() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("本站支付服务不可用，无法加载服务订单", "warning");
      return;
    }
    const btn = document.getElementById("loadServiceOrders");
    const filter = document.getElementById("serviceOrdersFilter");
    const container = document.getElementById("serviceOrdersContainer");
    this.setLoadingState(btn, true, "加载中...");
    try {
      const params = new URLSearchParams({ limit: "100" });
      const serviceStatus = filter?.value || "";
      if (serviceStatus) params.set("service_status", serviceStatus);
      const res = await fetch(
        `${this.xpayBaseUrl}/admin/service-orders?${params.toString()}`,
        {
          headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
        },
      );
      if (!res.ok) throw new Error(`加载失败 (${res.status})`);
      const data = await res.json();
      this.renderServiceOrders(Array.isArray(data) ? data : []);
      if (container && (!Array.isArray(data) || data.length === 0)) {
        container.textContent = "暂无服务订单";
      }
      void this.loadServicePendingCount();
    } catch (e) {
      this.showNotification(e.message || "加载服务订单失败", "error");
    } finally {
      this.setLoadingState(btn, false);
    }
  }

  renderServiceOrders(orders = []) {
    const container = document.getElementById("serviceOrdersContainer");
    if (!container) return;
    if (!orders.length) {
      container.textContent = "暂无服务订单";
      return;
    }

    container.innerHTML = `
      <div class="overflow-x-auto">
        <table class="w-full text-sm">
          <thead>
            <tr class="text-left text-gray-500 border-b">
              <th class="py-2 pr-3">订单</th>
              <th class="py-2 pr-3">服务商品</th>
              <th class="py-2 pr-3">支付状态</th>
              <th class="py-2 pr-3">服务状态</th>
              <th class="py-2 pr-3">交付正文</th>
              <th class="py-2">操作</th>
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
                  ${delivered ? `<div class="mt-2 text-xs text-gray-500">已发送: ${this.escapeHTML(deliveryTime || deliveredAt)}</div>` : ""}
                </td>
                <td class="py-3 pr-3" style="min-width: 260px;">
                  ${delivered
                    ? '<div class="text-xs text-gray-500">交付邮件已发送，正文不在此处回显。</div>'
                    : `<textarea class="form-input" data-service-delivery-content rows="4" placeholder="请输入要发送给用户的完整交付正文"></textarea>
                       <div class="mt-2 text-xs text-gray-500">正文会直接进入用户邮件，请确认无误后发送。</div>`}
                </td>
                <td class="py-3">
                  <div style="display:flex; flex-direction:column; gap:8px; min-width:120px;">
                    <button class="btn-outline" data-save-service-order>保存状态</button>
                    ${delivered
                      ? ""
                      : '<button class="btn-primary" data-deliver-service-order>发送交付</button>'}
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
      badge.textContent = "待交付 ...";
      badge.title = "正在刷新待交付数字商品订单数量";
      badge.classList.remove("hidden");
      return;
    }

    if (error) {
      badge.textContent = "待交付 -";
      badge.title = "待交付数字商品订单数量加载失败";
      badge.classList.remove("hidden");
      return;
    }

    if (count === null || count === undefined) {
      badge.classList.add("hidden");
      badge.removeAttribute("title");
      return;
    }

    const display = capped ? `${count}+` : String(count);
    badge.textContent = `待交付 ${display}`;
    badge.title = capped ? `待交付数字商品订单至少 ${count} 个` : `待交付数字商品订单 ${count} 个`;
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
      if (!res.ok) throw new Error(`加载待交付数量失败 (${res.status})`);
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
    this.setLoadingState(button, true, "保存中...");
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
      if (!res.ok) throw new Error(`保存失败 (${res.status})`);
      this.showNotification("服务订单状态已更新", "success");
      void this.loadServicePendingCount();
    } catch (e) {
      this.showNotification(e.message || "保存失败", "error");
    } finally {
      this.setLoadingState(button, false);
    }
  }

  async deliverServiceOrder(orderId, deliveryContent, button) {
    const content = String(deliveryContent || "").trim();
    if (!content) {
      this.showNotification("请先填写交付正文", "warning");
      return;
    }
    if (content.length > 20000) {
      this.showNotification("交付正文过长，请控制在 20000 字符以内", "warning");
      return;
    }
    if (!confirm("交付正文将直接发送到用户邮箱，确定发送吗？")) {
      return;
    }

    this.setLoadingState(button, true, "发送中...");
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
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `发送失败 (${res.status})`));
      this.showNotification("交付邮件已发送，服务订单已完成", "success");
      await this.loadServiceOrders();
    } catch (e) {
      this.showNotification(e.message || "发送交付邮件失败", "error");
    } finally {
      this.setLoadingState(button, false);
    }
  }

  getInvoiceStatusLabel(status) {
    switch ((status || "").toLowerCase()) {
      case "pending":
        return "待开票";
      case "completed":
        return "已完成";
      default:
        return status || "-";
    }
  }

  getInvoiceTypeLabel(type) {
    return type === "special" ? "专票" : "普票";
  }

  formatInvoiceCopyValue(value) {
    const text = String(value ?? "").trim();
    return text || "-";
  }

  formatInvoiceInfoCopyText(invoice = {}) {
    const info = invoice.invoice_info || {};
    const lines = [];
    lines.push(
      ["发票类型", this.getInvoiceTypeLabel(info.type)],
      ["项目名称", "软件服务"],
      ["购买方名称", this.formatInvoiceCopyValue(info.company_name)],
      ["纳税人识别号", this.formatInvoiceCopyValue(info.tax_no)],
    );

    if (info.type === "special") {
      lines.push(
        ["注册地址", this.formatInvoiceCopyValue(info.registered_address)],
        ["注册电话", this.formatInvoiceCopyValue(info.registered_phone)],
        ["开户银行", this.formatInvoiceCopyValue(info.bank_name)],
        ["银行账号", this.formatInvoiceCopyValue(info.bank_account)],
      );
    }

    if (invoice.amount !== undefined && invoice.amount !== null) {
      lines.push(["开票金额", this.formatFenCurrency(invoice.amount || 0)]);
    }

    return lines.map(([label, value]) => `${label}：${value}`).join("\n");
  }

  async loadInvoiceRequests() {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("本站支付服务不可用，无法加载发票申请", "warning");
      return;
    }
    const btn = document.getElementById("loadInvoiceRequests");
    const filter = document.getElementById("invoiceRequestsFilter");
    const container = document.getElementById("invoiceRequestsContainer");
    this.setLoadingState(btn, true, "加载中...");
    try {
      const params = new URLSearchParams({ limit: "100" });
      const status = filter?.value || "";
      if (status) params.set("status", status);
      this.applyInvoiceTenantParam(params);
      const res = await fetch(`${this.xpayBaseUrl}/admin/invoices?${params.toString()}`, {
        headers: { Authorization: `Bearer ${this.currentApiKey || ""}` },
      });
      if (!res.ok) throw new Error(`加载失败 (${res.status})`);
      const data = await res.json();
      const invoices = Array.isArray(data?.invoices) ? data.invoices : [];
      this.renderInvoiceRequests(invoices);
      if (container && invoices.length === 0) {
        container.textContent = "暂无发票申请";
      }
      void this.loadInvoicePendingCount();
    } catch (e) {
      this.showNotification(e.message || "加载发票申请失败", "error");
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
      badge.textContent = "待开票 ...";
      badge.title = "正在刷新待开票数量";
      badge.classList.remove("hidden");
      return;
    }

    if (error) {
      badge.textContent = "待开票 -";
      badge.title = "待开票数量加载失败";
      badge.classList.remove("hidden");
      return;
    }

    if (count === null || count === undefined) {
      badge.classList.add("hidden");
      badge.removeAttribute("title");
      return;
    }

    const display = capped ? `${count}+` : String(count);
    badge.textContent = `待开票 ${display}`;
    badge.title = capped ? `待开票申请至少 ${count} 条` : `待开票申请 ${count} 条`;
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
      if (!res.ok) throw new Error(`加载待开票数量失败 (${res.status})`);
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
      container.textContent = "暂无发票申请";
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
              ${showTenant ? "<th>店铺</th>" : ""}
              <th>订单</th>
              <th>发票信息</th>
              <th>状态</th>
              <th>下载链接</th>
              <th>操作</th>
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
                  <div class="text-xs text-gray-500">订单 ID: ${this.escapeHTML(String(invoice.order_id || "-"))}</div>
                  <div class="text-xs text-gray-500">UID: ${this.escapeHTML(String(invoice.tenant_user_id || "-"))}</div>
                  <div class="text-xs text-gray-500">${this.formatFenCurrency(invoice.amount || 0)}</div>
                </td>
                <td class="invoice-info-cell">
                  <div class="invoice-info-header">
                    <div class="font-medium invoice-company-name">${this.escapeHTML(info.company_name || "-")}</div>
                    <button class="btn-outline invoice-copy-button" type="button" data-copy-invoice-info="${this.escapeHTML(copyKey)}">复制</button>
                  </div>
                  <div class="invoice-info-lines">
                    <div class="text-xs text-gray-500">税号: ${this.escapeHTML(info.tax_no || "-")}</div>
                    <div class="text-xs text-gray-500">类型: ${this.escapeHTML(this.getInvoiceTypeLabel(info.type))}</div>
                    <div class="text-xs text-gray-500">邮箱: ${this.escapeHTML(info.email || "-")}</div>
                  ${info.type === "special" ? `
                    <div class="text-xs text-gray-500">地址: ${this.escapeHTML(info.registered_address || "-")}</div>
                    <div class="text-xs text-gray-500">电话: ${this.escapeHTML(info.registered_phone || "-")}</div>
                    <div class="text-xs text-gray-500">银行: ${this.escapeHTML(info.bank_name || "-")} / ${this.escapeHTML(info.bank_account || "-")}</div>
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
                    : `<button class="btn-primary" type="button" data-complete-invoice>完成开票</button>`}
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
      this.showNotification("发票信息为空，无法复制", "warning");
      return;
    }

    await this.copyToClipboard(text, {
      successMessage: "发票信息已复制到剪贴板",
      errorMessage: "复制发票信息失败",
    });
  }

  async completeInvoiceRequest(requestId, invoiceUrl, tenantCode, button) {
    if (!requestId) {
      this.showNotification("发票申请 ID 无效", "warning");
      return;
    }
    const normalizedInvoiceUrl = this.normalizeHttpUrl(invoiceUrl);
    if (!normalizedInvoiceUrl) {
      this.showNotification("请填写有效的发票下载链接", "warning");
      return;
    }
    this.setLoadingState(button, true, "提交中...");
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
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `完成开票失败 (${res.status})`));
      this.showNotification("开票已完成，系统将通过邮件和站内信提醒用户下载", "success");
      await this.loadInvoiceRequests();
    } catch (e) {
      this.showNotification(e.message || "完成开票失败", "error");
    } finally {
      this.setLoadingState(button, false);
    }
  }

  getGroupBuyStatusLabel(status) {
    switch ((status || "").toLowerCase()) {
      case "open":
        return "待成团";
      case "formed_pending_resource":
        return "待发车";
      case "launched":
        return "已发车";
      case "expired":
        return "已过期";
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
        ? "可发车"
        : status === "launched"
          ? "已履约"
          : status === "open"
            ? "等待成团"
            : status === "expired"
              ? "可退款"
              : "";
    return `
      <div class="font-medium">${this.escapeHTML(label)}</div>
      ${hint ? `<div class="text-xs text-gray-500">${this.escapeHTML(hint)}</div>` : ""}
    `;
  }

  renderGroupBuyMembers(group) {
    const members = Array.isArray(group?.members) ? group.members : [];
    if (!members.length) return '<span class="text-gray-400">暂无</span>';
    const memberIds = members
      .map((member) => {
        const userId = this.escapeHTML(String(member.user_id || "-"));
        const leader = member.is_leader ? " 团长" : "";
        return `#${userId}${leader}`;
      })
      .join("、");
    const orderIds = members
      .map((member) => this.escapeHTML(String(member.order_id || "-")))
      .join("、");
    return `
      <div class="leading-5" title="订单 ${orderIds}">
        <div class="font-medium">${memberIds}</div>
        <div class="text-xs text-gray-500">${members.length} 人 · 订单 ${orderIds}</div>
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
    if (group.launched_at) rows.push(["发车", group.launched_at]);
    if (group.formed_at) rows.push(["成团", group.formed_at]);
    if ((group.status === "open" || group.status === "expired") && group.expires_at) {
      rows.push(["到期", group.expires_at]);
    }
    if (group.created_at) rows.push(["创建", group.created_at]);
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
      this.showNotification("本站支付服务不可用，无法加载团购", "warning");
      return;
    }
    const btn = document.getElementById("loadGroupBuys");
    const filter = document.getElementById("groupBuyStatusFilter");
    const container = document.getElementById("groupBuyContainer");
    this.setLoadingState(btn, true, "加载中...");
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
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `加载失败 (${res.status})`));
      const data = await res.json();
      this.groupBuyGroups = this.sortGroupBuys(Array.isArray(data) ? data : []);
      this.renderGroupBuys(this.groupBuyGroups);
      if (container && !this.groupBuyGroups.length) {
        container.textContent = "暂无团购数据";
      }
      void this.loadGroupBuyLaunchCount();
    } catch (e) {
      this.showNotification(e.message || "加载团购失败", "error");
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
      badge.textContent = "待发车 ...";
      badge.title = "正在刷新待发车数量";
      badge.classList.remove("hidden");
      return;
    }

    if (error) {
      badge.textContent = "待发车 -";
      badge.title = "待发车数量加载失败";
      badge.classList.remove("hidden");
      return;
    }

    if (count === null || count === undefined) {
      badge.classList.add("hidden");
      badge.removeAttribute("title");
      return;
    }

    const display = capped ? `${count}+` : String(count);
    badge.textContent = `待发车 ${display}`;
    badge.title = capped ? `待发车团购至少 ${count} 个` : `待发车团购 ${count} 个`;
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
      if (!res.ok) throw new Error(`加载待发车数量失败 (${res.status})`);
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
      container.textContent = "暂无团购数据";
      return;
    }
    container.innerHTML = `
      <div class="overflow-x-auto">
        <table class="w-full text-sm">
          <thead>
            <tr class="text-left text-gray-500 border-b">
              <th class="py-2 pr-3">商品</th>
              <th class="py-2 pr-3">进度</th>
              <th class="py-2 pr-3">团员</th>
              <th class="py-2 pr-3">团长</th>
              <th class="py-2 pr-3">金额</th>
              <th class="py-2 pr-3">状态</th>
              <th class="py-2 pr-3">操作</th>
              <th class="py-2">时间</th>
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
                        <button type="button" class="${launchButtonClass}" data-launch-group-buy ${canLaunch ? "" : "disabled"}>发车</button>
                        ${
                          canRefundExpired
                            ? '<button type="button" class="btn-outline" data-refund-expired-group-buy>退款</button>'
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
    this.setLoadingState(button, true, "发车中...");
    try {
      const res = await fetch(`${this.xpayBaseUrl}/admin/group-buys/launch`, {
        method: "POST",
        headers: {
          Authorization: `Bearer ${this.currentApiKey || ""}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({ group_id: Number(groupId) }),
      });
      if (!res.ok) throw new Error(await this.readErrorMessage(res, `发车失败 (${res.status})`));
      this.showNotification("团购已发车", "success");
      await this.loadGroupBuys();
    } catch (e) {
      this.showNotification(e.message || "发车失败", "error");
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
      this.showNotification("未找到可退款的过期团购订单", "warning");
      return;
    }

    const totalFen = members.reduce((sum, member) => sum + Number(member.amount_fen || 0), 0);
    const orderIds = members.map((member) => member.order_id).filter(Boolean);
    const confirmed = await this.confirmAction({
      title: "确认退款未成团团购",
      message:
        `团购 #${group.id}（${group.product_code || "-"}）已过期未成团，将对 ${members.length} 笔 Paid 订单发起支付渠道原路退款。\n` +
        `订单：${orderIds.join("、") || "-"}\n` +
        `合计：${this.formatFenCurrency(totalFen)}。过期团购退款由后端按全额免手续费处理。`,
      confirmText: "确认退款",
      cancelText: "取消",
      variant: "danger",
    });
    if (!confirmed) return;

    this.setLoadingState(button, true, "退款中...");
    const results = [];
    try {
      for (const member of members) {
        const orderId = Number(member.order_id || 0);
        if (!orderId) {
          results.push({ ok: false, orderId: "-", error: "订单 ID 缺失" });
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
              reason: `未成团自动过期退款（团购 #${group.id}）`,
            }),
          });
          if (!res.ok) {
            throw new Error(await this.readErrorMessage(res, `退款失败 (${res.status})`));
          }
          results.push({ ok: true, orderId, data: await res.json() });
        } catch (error) {
          results.push({ ok: false, orderId, error: error.message || "退款失败" });
        }
      }

      const succeeded = results.filter((result) => result.ok);
      const failed = results.filter((result) => !result.ok);
      const refundedFen = succeeded.reduce(
        (sum, result) => sum + Number(result.data?.refund_amount || 0),
        0,
      );
      const failedText = failed.length
        ? `，失败 ${failed.length} 笔：${failed.map((result) => `${result.orderId} ${result.error}`).join("；")}`
        : "";
      this.showNotification(
        `过期团购退款已提交：成功 ${succeeded.length}/${members.length}，实际原路退款 ${this.formatFenCurrency(refundedFen)}${failedText}`,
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
        return "已支付";
      case "pending":
        return "待支付";
      case "failed":
        return "支付失败";
      case "cancelled":
        return "已取消";
      case "expired":
        return "已过期";
      case "closed":
        return "已关闭";
      case "refunding":
        return "退款处理中";
      case "refunded":
        return "已退款";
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
      container.textContent = "请先输入订单号或订单 ID 查询订单";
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
          <div class="text-xs text-gray-500">订单号</div>
          <div class="mt-1 break-all font-medium text-gray-900">${this.escapeHTML(order.out_trade_no || "-")}</div>
          <div class="mt-3 text-xs text-gray-500">订单 ID / 用户 ID</div>
          <div class="mt-1 text-gray-900">${this.escapeHTML(String(order.id || "-"))} / ${this.escapeHTML(String(order.tenant_user_id || "-"))}</div>
          <div class="mt-3 text-xs text-gray-500">订单状态</div>
          <div class="mt-1 text-gray-900">${this.escapeHTML(this.getAdminRefundStatusLabel(orderStatus))}</div>
        </div>
        <div class="rounded-xl border border-gray-200 bg-gray-50 p-4">
          <div class="text-xs text-gray-500">商品</div>
          <div class="mt-1 text-gray-900">${this.escapeHTML(product.name || "-")}</div>
          <div class="mt-1 text-xs text-gray-500">${this.escapeHTML(product.kind || "direct_recharge")}${product.code ? ` · ${this.escapeHTML(product.code)}` : ""}</div>
          <div class="mt-3 text-xs text-gray-500">支付金额 / 到账额度</div>
          <div class="mt-1 text-gray-900">${this.formatFenCurrency(amountFen)} / ${this.formatFenCurrency(creditFen)}</div>
          <div class="mt-3 text-xs text-gray-500">支付方式</div>
          <div class="mt-1 text-gray-900">${this.escapeHTML(order.pay_method || "-")}</div>
        </div>
        <div class="rounded-xl border border-gray-200 bg-gray-50 p-4">
          <div class="text-xs text-gray-500">创建时间</div>
          <div class="mt-1 text-gray-900">${this.escapeHTML(createdAt)}</div>
          <div class="mt-3 text-xs text-gray-500">支付时间</div>
          <div class="mt-1 text-gray-900">${this.escapeHTML(paidAt)}</div>
        </div>
        <div class="rounded-xl border border-gray-200 bg-gray-50 p-4">
          <div class="text-xs text-gray-500">订单说明</div>
          <div class="mt-1 text-gray-900">${this.escapeHTML(order.description || "-")}</div>
          <div class="mt-3 text-xs text-gray-500">操作提示</div>
          <div class="mt-1 text-gray-900">${isPaid ? (isUnformedGroupBuy ? "未发车团购订单将按全额免手续费退款" : "可直接发起原路退款") : "当前状态不支持发起原路退款"}</div>
        </div>
      </div>
    `;

    actionPanel.classList.remove("hidden");
    if (amountInput) {
      amountInput.value = "";
      amountInput.placeholder = `实际退款金额（元，留空=后端按可退额度计算，订单 ${amountYuan.toFixed(2)}）`;
    }
    if (reasonInput) {
      reasonInput.value = "";
    }
    if (submitButton) {
      submitButton.disabled = !isPaid;
      submitButton.title = isPaid ? "" : "仅 Paid 状态订单可发起原路退款";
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
      container.textContent = `用户 ${this.adminRefundUserOrdersUserId} 最近 90 天没有可退款的 Paid 订单`;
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
              <button class="btn-outline" data-admin-refund-select-order data-order-id="${this.escapeHTML(String(order.id || ""))}">选择</button>
            </td>
          </tr>
        `;
      })
      .join("");

    container.innerHTML = `
      <div class="mb-2 text-sm text-gray-600">
        用户 ${this.escapeHTML(this.adminRefundUserOrdersUserId)} 最近 90 天可退款 Paid 订单：${orders.length} 笔
      </div>
      <div class="overflow-x-auto">
        <table class="w-full text-sm">
          <thead>
            <tr class="border-b text-left text-gray-500">
              <th class="py-2 pr-3">订单</th>
              <th class="py-2 pr-3">金额</th>
              <th class="py-2 pr-3">商品</th>
              <th class="py-2 pr-3">支付方式</th>
              <th class="py-2 pr-3">支付时间</th>
              <th class="py-2 pr-3">创建时间</th>
              <th class="py-2 pr-3 text-right">操作</th>
            </tr>
          </thead>
          <tbody>${rows}</tbody>
        </table>
      </div>
      ${
        this.adminRefundUserOrdersNextCursor
          ? `<div class="mt-3"><button class="btn-outline" data-admin-refund-load-more>加载更多</button></div>`
          : ""
      }
    `;
  }

  selectAdminRefundOrderFromList(orderId) {
    const order = this.adminRefundUserOrders.find(
      (item) => String(item.id || "") === String(orderId || ""),
    );
    if (!order) {
      this.showNotification("未找到选中的订单", "warning");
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
    this.showNotification("已选择订单，可继续发起退款", "success");
  }

  async loadAdminRefundUserOrders({ cursor = null, append = false, button = null } = {}) {
    if (!this.xpayBaseUrl || !this.hasXPayConfig) {
      this.showNotification("本站支付服务不可用，无法查询用户订单", "warning");
      return;
    }

    const userIdInput = document.getElementById("adminRefundUserId");
    const activeButton = button || document.getElementById("loadAdminRefundUserOrders");
    const userId = (userIdInput?.value || "").trim();
    if (!userId) {
      this.showNotification("请先输入用户 ID", "warning");
      return;
    }

    const userIdNumber = Number(userId);
    if (!Number.isInteger(userIdNumber) || userIdNumber <= 0) {
      this.showNotification("用户 ID 必须是正整数", "warning");
      return;
    }

    this.setLoadingState(activeButton, true, "查询中...");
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
        throw new Error(await this.readErrorMessage(res, `查询用户订单失败 (${res.status})`));
      }
      const data = await res.json();
      const orders = Array.isArray(data.orders) ? data.orders : [];
      this.adminRefundUserOrdersUserId = String(userIdNumber);
      this.adminRefundUserOrders = append
        ? [...this.adminRefundUserOrders, ...orders]
        : orders;
      this.adminRefundUserOrdersNextCursor = data.has_more ? data.next_cursor || null : null;
      this.renderAdminRefundUserOrders();
      this.showNotification("用户订单已加载", "success");
    } catch (error) {
      if (!append) {
        this.adminRefundUserOrders = [];
        this.adminRefundUserOrdersNextCursor = null;
        this.adminRefundUserOrdersUserId = "";
      }
      this.renderAdminRefundUserOrders();
      this.showNotification(error.message || "查询用户订单失败", "error");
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
      preview.textContent = "查单后会在这里显示退款预估与额度回收说明。";
      return;
    }

    if (this.getAdminRefundOrderStatus(order) !== "paid") {
      preview.textContent = "当前订单状态不是 Paid，不能发起原路退款。";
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
      preview.textContent = `实际退款金额需在 0 ~ ${this.formatFenCurrency(maxActualFen)} 之间。`;
      return;
    }
    const requestedFen = amountRaw
      ? this.getRequestedRefundFenForActual(actualRefundFen, totalFen, feeBps)
      : totalFen;
    if (!requestedFen) {
      preview.textContent = "当前费率下无法精确匹配该实际退款金额。";
      return;
    }
    const feeFen = requestedFen - actualRefundFen;
    if (this.isUnformedGroupBuyOrder(order) && requestedFen !== totalFen) {
      preview.textContent = "未发车团购只支持全额免手续费退款。";
      return;
    }
    const estimatedReclaimFen = totalFen
      ? Math.round(
          (Math.round(Number(order.credit_amount || 0) * 100) * requestedFen) / totalFen,
        )
      : 0;
    const backendNote = this.isUnformedGroupBuyOrder(order)
      ? "未发车团购退款由后端按免手续费全额退款处理。"
      : amountRaw
        ? "手填金额表示实际原路退款；余额不足以回收对应额度时，后端会拒绝而不是改小金额。"
        : "留空会请求最大可退金额；订阅或额度不足时，后端会按当前可回收额度折算。";

    preview.textContent =
      `退款基数 ${this.formatFenCurrency(requestedFen)} · 预计手续费 ${this.formatFenCurrency(feeFen)} · ` +
      `预计实际退款 ${this.formatFenCurrency(actualRefundFen)} · 预计回收额度 ${this.formatFenCurrency(estimatedReclaimFen)}。` +
      `${backendNote}最终以后端返回为准。`;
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
      this.showNotification("本站支付服务不可用，无法查询退款订单", "warning");
      return;
    }

    const outTradeNoInput = document.getElementById("adminRefundOutTradeNo");
    const orderIdInput = document.getElementById("adminRefundOrderId");
    const button = document.getElementById("loadAdminRefundOrder");
    const outTradeNo = (outTradeNoInput?.value || "").trim();
    const orderId = (orderIdInput?.value || "").trim();
    if (!outTradeNo && !orderId) {
      this.showNotification("请先输入订单号或订单 ID", "warning");
      return;
    }

    const lookupSeq = ++this.adminRefundLookupSeq;
    const isStale = () => lookupSeq !== this.adminRefundLookupSeq;
    this.adminRefundLookupButtonSeq = lookupSeq;
    this.adminRefundLookupInFlight = true;
    this.setLoadingState(button, true, "查询中...");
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
        throw new Error(await this.readErrorMessage(res, `查单失败 (${res.status})`));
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
        this.showNotification("订单信息已加载", "success");
      }
    } catch (rawError) {
      if (isStale()) return;
      const error =
        rawError?.name === "AbortError" ? new Error("查单超时，请重试") : rawError;
      this.adminRefundOrder = null;
      this.stopAdminRefundPolling();
      this.renderAdminRefundOrder(null);
      this.updateAdminRefundPreview();
      if (!quiet) {
        this.showNotification(error.message || "查单失败", "error");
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
      this.showNotification("本站支付服务不可用，无法发起退款", "warning");
      return;
    }
    // 快照当前订单：确认框等待期间，迟到的查单响应可能替换 adminRefundOrder，
    // 而网关只按 order_id 退款，不会校验管理员确认的是哪一单。
    const order = this.adminRefundOrder;
    if (!order) {
      this.showNotification("请先查单后再发起退款", "warning");
      return;
    }
    if (this.getAdminRefundOrderStatus(order) !== "paid") {
      this.showNotification("当前订单状态不支持发起原路退款", "warning");
      return;
    }

    const amountInput = document.getElementById("adminRefundAmount");
    const reasonInput = document.getElementById("adminRefundReason");
    const preview = document.getElementById("adminRefundPreview");
    const button = document.getElementById("submitAdminRefund");
    const amountRaw = (amountInput?.value || "").trim();
    const reason = (reasonInput?.value || "").trim() || "管理员发起原路退款";
    if (amountRaw) {
      const actualRefundFen = this.parseYuanInputToFen(amountRaw);
      const totalFen = Number(order.amount || 0);
      const feeBps = this.getAdminRefundFeeBps(order);
      const requestedFen = actualRefundFen
        ? this.getRequestedRefundFenForActual(actualRefundFen, totalFen, feeBps)
        : null;
      if (!actualRefundFen || !requestedFen) {
        this.showNotification("实际退款金额无效或超过最大可退金额", "warning");
        return;
      }
      if (this.isUnformedGroupBuyOrder(order) && requestedFen !== totalFen) {
        this.showNotification("未发车团购只支持全额免手续费退款", "warning");
        return;
      }
    }

    const confirmed = await this.confirmAction({
      title: "确认发起原路退款",
      message:
        `订单 ${order.out_trade_no} 将发起支付渠道原路退款。` +
        `${preview?.textContent ? `\n${preview.textContent}` : ""}`,
      confirmText: "确认退款",
      cancelText: "取消",
      variant: "danger",
    });
    if (!confirmed) return;
    if (this.adminRefundOrder !== order) {
      this.showNotification("订单信息已变化，请核对后重新发起退款", "warning");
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

    this.setLoadingState(button, true, "退款中...");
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
        throw new Error(await this.readErrorMessage(res, `退款失败 (${res.status})`));
      }
      const data = await res.json();
      const noticeType = data.status === "SUCCESS" ? "success" : "info";
      const requestedAmount =
        data.requested_refund_amount == null
          ? "未知"
          : this.formatFenCurrency(data.requested_refund_amount);
      this.showNotification(
        `退款已提交：退款基数 ${requestedAmount}，实际退款 ${this.formatFenCurrency(data.refund_amount)}，手续费 ${this.formatFenCurrency(data.fee_amount)}，状态 ${data.status}`,
        noticeType,
      );
      this.adminRefundPollUntil = Date.now() + 10 * 60 * 1000;
      await this.loadAdminRefundOrder({ quiet: true });
    } catch (error) {
      this.showNotification(error.message || "退款失败", "error");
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
          throw new Error(`刷新余额失败 (${response.status})`);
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

    // 显示注册表单
    showSignupLink.addEventListener("click", (e) => {
      e.preventDefault();
      this.showSignupForm();
    });

    // 返回登录表单
    showLoginLink.addEventListener("click", (e) => {
      e.preventDefault();
      this.showLoginForm();
    });

    // 返回登录按钮
    backToLoginBtn.addEventListener("click", () => {
      this.showLoginForm();
    });

    // 处理注册表单提交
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
        toast: "已填充 gpt-6.2-sol 模型限额模版，可按需调整数值。",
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
        toast: "已填充 gpt-6.2-sol + gpt-6-luna 双模型限额。",
      },
      clear: {
        value: "*",
        toast: '将提交 "*"，系统配置会清空模型限额。',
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

  // 显示注册表单
  showSignupForm() {
    const loginForm = document.getElementById("loginForm");
    const signupForm = document.getElementById("signupForm");
    const loginSwitch = document.querySelector(".auth-switch");
    const signupSwitch = document.getElementById("showLoginLink");
    const successDiv = document.getElementById("signupSuccess");

    // 隐藏成功消息
    successDiv.classList.add("hidden");

    // 切换表单
    loginForm.classList.add("hidden");
    signupForm.classList.remove("hidden");
    signupForm.classList.add("auth-form-transition");
    this.prefillSignupReferralCode();

    // 切换链接
    loginSwitch.style.display = "none";
    signupSwitch.style.display = "block";
  }

  // 显示登录表单
  showLoginForm() {
    const loginForm = document.getElementById("loginForm");
    const signupForm = document.getElementById("signupForm");
    const loginSwitch = document.querySelector(".auth-switch");
    const signupSwitch = document.getElementById("showLoginLink");
    const loginHeader = document.querySelector(".login-header p");
    const successDiv = document.getElementById("signupSuccess");

    // 隐藏成功消息
    successDiv.classList.add("hidden");

    // 切换表单
    signupForm.classList.add("hidden");
    loginForm.classList.remove("hidden");
    loginForm.classList.add("auth-form-transition");

    // 切换链接
    signupSwitch.style.display = "none";
    loginSwitch.style.display = "block";

    // 更新标题
    if (loginHeader) {
      loginHeader.textContent = "管理控制台";
    }
  }

  // 处理注册
  async handleSignup(e) {
    e.preventDefault();
    const form = e.target;
    const submitButton = form.querySelector('button[type="submit"]');
    const email = form.signupEmail.value.trim();
    const referralCode = this.referralEnabled
      ? String(form.signupReferralCode?.value || "").trim()
      : "";

    // 验证邮箱格式
    if (!this.isValidEmail(email)) {
      this.showNotification("请输入有效的邮箱地址", "error");
      return;
    }

    this.setLoadingState(submitButton, true, "发送中...");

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
        // 显示成功消息
        this.showSignupSuccess();
        form.reset();

        this.showNotification("激活邮件已发送到您的邮箱", "success");
      } else {
        // 处理具体错误
        let errorMessage = data.message;
        if (errorMessage === "Email already registered") {
          errorMessage = "该邮箱已被注册，请使用其他邮箱或直接登录";
        } else if (errorMessage === "invalid referral code") {
          errorMessage = "推荐码无效";
        } else if (
          errorMessage === "Please wait before requesting another verification code"
        ) {
          errorMessage = "验证码发送过于频繁，两次发送需间隔至少 2 分钟";
        }

        this.showNotification(errorMessage || "发送失败，请稍后重试", "error");
      }
    } catch {
      this.showNotification("网络错误，请检查您的连接", "error");
    } finally {
      this.setLoadingState(submitButton, false);
    }
  }

  // 显示注册成功消息
  showSignupSuccess() {
    const signupForm = document.getElementById("signupForm");
    const successDiv = document.getElementById("signupSuccess");
    const signupSwitch = document.getElementById("showLoginLink");

    signupForm.classList.add("hidden");
    successDiv.classList.remove("hidden");
    successDiv.classList.add("auth-form-transition");
    signupSwitch.style.display = "none";
  }

  // 添加邮箱验证方法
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

  updateLevelAutofillHint(form, suggestion) {
    if (!form) return;
    const hintEl = form.querySelector('[data-level-autofill-hint]');
    if (!hintEl) return;

    const defaultText =
      hintEl.dataset.defaultHint ||
      "同服务商保持一致 Level，可便于轮询/切换。系统会在检测到重复 Provider 时自动填入。";
    hintEl.dataset.defaultHint = defaultText;

    if (!suggestion) {
      hintEl.textContent = defaultText;
      return;
    }

    let targetLabel = suggestion.match || "现有 Provider";
    if (suggestion.source === "provider-host") {
      targetLabel = suggestion.match ? `域名 ${suggestion.match}` : "同域名 Provider";
    } else if (suggestion.source === "name") {
      targetLabel = suggestion.match ? `名称 ${suggestion.match}` : "同名 Provider";
    }

    hintEl.textContent = `已基于 ${targetLabel} 自动填入 Level ${suggestion.level}，如需调整可直接修改。`;
  }

  toggleProviderConfig(providerType) {
    const azureConfig = document.getElementById("azureConfig");
    const vertexConfig = document.getElementById("vertexConfig");

    // Hide all configs first
    azureConfig.classList.add("hidden");
    vertexConfig.classList.add("hidden");

    // Show the selected config
    if (providerType === "azure") {
      azureConfig.classList.remove("hidden");
    } else if (providerType === "vertex") {
      vertexConfig.classList.remove("hidden");
    }
  }

  toggleEditProviderConfig(providerType) {
    const editAzureConfig = document.getElementById("editAzureConfig");
    const editVertexConfig = document.getElementById("editVertexConfig");

    // Hide all configs first
    if (editAzureConfig) editAzureConfig.classList.add("hidden");
    if (editVertexConfig) editVertexConfig.classList.add("hidden");

    // Show the selected config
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

    // 定价差量事件绑定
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
      this.showNotification("XAI API Key 格式不正确", "error");
      return;
    }

    this.setLoadingState(submitButton, true, "验证中...");

    try {
      const isValid = await this.validateApiKey(apiKey);
      if (isValid) {
        this.setStoredApiKey(apiKey);
        this.setCachedUserInfo(this.currentUser);
        this.showMainApp();
      } else {
        throw new Error("XAI API KEY 非主账号,无系统配置权限");
      }
    } catch (error) {
      this.showNotification(error.message || "登录失败", "error");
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
            this.showNotification("加载 Provider 数据失败", "error");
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
          // 静默失败，避免轮询期间反复弹通知影响操作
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
      { successMessage: "已复制，贴给你的 Agent 即可", errorMessage: "复制失败" },
    );
  }

  async copyCode(type) {
    const codeElement = document.getElementById(`${type}-code`);
    if (!codeElement) {
      this.showNotification("代码块未找到", "error");
      return;
    }

    const code = codeElement.textContent || codeElement.innerText || "";
    await this.copyToClipboard(code, {
      successMessage: "代码已复制到剪贴板",
      errorMessage: "复制失败",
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
      parts.push(`新增映射：${added.join(", ")}`);
    }
    if (Array.isArray(removed) && removed.length > 0) {
      parts.push(`自动清理：${removed.join(", ")}`);
    }
    return parts.join("；");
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

  // 通用的键值对解析器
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

  // 检测 MODEL_MAPPER 冲突（重复映射和循环引用）
  detectModelMapperConflicts(rawValue) {
    const pairs = this.parseKeyValuePairs(rawValue);
    if (pairs.length === 0) return { duplicates: [], cycles: [] };

    // 检测重复映射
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

    // 检测循环引用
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
          // 找到循环 - 收集循环中的所有节点
          const cycle = [current];
          let next = mapping.get(current);
          while (next !== current) {
            cycle.push(next);
            next = mapping.get(next);
          }

          // 标准化循环：找到字典序最小的节点作为起点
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

          // 标记循环中的所有节点为已处理
          cycle.forEach((node) => processedNodes.add(node));
          break;
        }
        visited.add(current);
        current = mapping.get(current);
      }
    });

    // 去重循环引用（按标准化后的链路去重）
    const uniqueCycles = Array.from(
      new Map(cycles.map((c) => [c.canonical, c.canonical])).values(),
    );

    return { duplicates, cycles: uniqueCycles };
  }

  // 检测 SWITCH_OVER 冲突（重复映射、自引用和循环引用）
  detectSwitchOverConflicts(rawValue) {
    const pairs = this.parseKeyValuePairs(rawValue);
    if (pairs.length === 0)
      return { duplicates: [], selfReferences: [], cycles: [] };

    // 检测重复映射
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

    // 检测自引用
    const selfReferences = pairs
      .filter((pair) => pair.key === pair.value)
      .map((pair) => ({ group: pair.key }));

    // 检测循环引用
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
          // 找到循环 - 收集循环中的所有节点
          const cycle = [current];
          let next = mapping.get(current);
          while (next !== current) {
            cycle.push(next);
            next = mapping.get(next);
          }

          // 标准化循环：找到字典序最小的节点作为起点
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

          // 标记循环中的所有节点为已处理
          cycle.forEach((node) => processedNodes.add(node));
          break;
        }
        visited.add(current);
        current = mapping.get(current);
      }
    });

    // 去重循环引用（按标准化后的链路去重）
    const uniqueCycles = Array.from(
      new Map(cycles.map((c) => [c.canonical, c.canonical])).values(),
    );

    return { duplicates, selfReferences, cycles: uniqueCycles };
  }

  // 检测 MODEL_FAILOVER 冲突（重复映射和循环引用）
  detectModelFailoverConflicts(rawValue) {
    // MODEL_FAILOVER 和 MODEL_MAPPER 的验证逻辑相同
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

    // 重置加载状态
    this.configLoadSuccess = false;
    this.initialConfigValues = {};

    try {
      const response = await fetch(this.getApiUrl("config"), {
        headers: { Authorization: `Bearer ${this.currentApiKey}` },
      });

      if (!response.ok) {
        throw new Error(`加载配置失败 (${response.status})`);
      }

      const data = await response.json();

      if (data.success && data.configs) {
        // 需要跟踪初始值的配置字段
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

            // 记录初始值（用于对比变化）
            if (trackEmptyFields.includes(key)) {
              this.initialConfigValues[key] = formattedValue;
            }
          }
        });

        this.applyStickySchedulingSettings(data.configs, { refreshProviderList: true });

        if (form.elements["EMAIL_PASS"]) {
          form.elements["EMAIL_PASS"].value = "";
        }

        this.configLoadSuccess = true; // 标记加载成功
        this.showNotification("配置加载成功", "success");
      }
    } catch (error) {
      this.showNotification(error.message || "加载配置失败", "error");
      this.configLoadSuccess = false; // 确保加载失败时状态为 false
    } finally {
      // 只有加载成功才启用表单
      if (this.configLoadSuccess) {
        form.querySelectorAll("input, textarea, select").forEach((field) => {
          field.disabled = false;
        });
        this.toggleXPaySections();
        this.updateStickyLevelsVisibility(form);
      } else {
        // 加载失败时，禁用提交按钮并更新文案
        if (submitButton) {
          submitButton.disabled = true;
          const originalText = submitButton.querySelector('.btn-text');
          if (originalText) {
            originalText.textContent = "配置加载失败，无法保存";
          }
        }
        // 其他字段保持禁用状态
      }
    }
  }

  async handleSaveConfig(e) {
    e.preventDefault();
    const form = e.target;
    const submitButton = form.querySelector('button[type="submit"]');

    // 安全检查：如果配置没有成功加载过，拒绝提交
    if (!this.configLoadSuccess) {
      this.showNotification("请先成功加载配置后再保存", "error");
      return;
    }

    const configs = {};
    const emptyKeys = []; // 记录被清空的字段
    const formData = new FormData(form);

    // 需要跟踪空值的配置字段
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
            // 从有值变为空 → 需要删除
            emptyKeys.push(key);
          }
          // 如果 initialValue 也是空，说明本来就没设置，不需要删除
        } else {
          // 有值 → 需要更新
          configs[key] = trimmedValue;
        }
      } else {
        // 其他字段：只要非空就更新
        if (trimmedValue !== "") {
          configs[key] = trimmedValue;
        }
      }
    }

    if (Object.keys(configs).length === 0 && emptyKeys.length === 0) {
      this.showNotification("没有任何配置变更", "info");
      return;
    }

    // 应用统一格式化
    try {
      // JSON字段格式化
      if (configs["MODEL_LIMITS"]) {
        configs["MODEL_LIMITS"] = this.formatModelLimitsInput(
          configs["MODEL_LIMITS"],
        );
      }
      // Key=Value字段格式化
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

      // 逗号分隔列表格式化
      if (configs["RESOURCES"]) {
        configs["RESOURCES"] = this.formatCommaSeparated(configs["RESOURCES"]);
      }
    } catch (e) {
      this.showNotification("配置格式错误: " + e.message, "error");
      return;
    }

    // 验证 LEVEL_MAPPER（系统模型分组）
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
          title: "模型分组存在冲突",
          message: `【系统模型分组】检测到以下模型模式重复映射到不同 Level（后出现的设置将生效）：\n\n${details}\n\n仍要保存吗？`,
          confirmText: "继续保存",
          cancelText: "取消",
        });
        if (!confirmed) {
          this.showNotification("已取消保存", "info");
          return;
        }
      }
    }

    // 验证 MODEL_MAPPER（系统模型映射）
    if (configs["MODEL_MAPPER"]) {
      const result = this.detectModelMapperConflicts(configs["MODEL_MAPPER"]);
      const issues = [];

      if (result.duplicates.length > 0) {
        const details = result.duplicates
          .map((d) => `  • ${d.model}: ${d.previous} → ${d.current}`)
          .join("\n");
        issues.push(`【重复映射】后出现的设置将生效：\n${details}`);
      }

      if (result.cycles.length > 0) {
        const details = result.cycles
          .map((c) => `  • ${c}`)
          .join("\n");
        issues.push(`【循环引用】可能导致无限映射：\n${details}`);
      }

      if (issues.length > 0) {
        const confirmed = await this.confirmAction({
          title: "系统模型映射存在风险",
          message: `【系统模型映射】检测到以下问题：\n\n${issues.join("\n\n")}\n\n${
            result.cycles.length > 0
              ? "⚠️ 循环引用可能导致系统异常！\n\n"
              : ""
          }仍要保存吗？`,
          confirmText: "仍要保存",
          cancelText: "取消",
          variant: result.cycles.length > 0 ? "danger" : "primary",
        });
        if (!confirmed) {
          this.showNotification("已取消保存", "info");
          return;
        }
      }
    }

    // 验证 SWITCH_OVER（模型分组切换）
    if (configs["SWITCH_OVER"]) {
      const result = this.detectSwitchOverConflicts(configs["SWITCH_OVER"]);
      const issues = [];

      if (result.duplicates.length > 0) {
        const details = result.duplicates
          .map((d) => `  • 分组 ${d.group}: ${d.previous} → ${d.current}`)
          .join("\n");
        issues.push(`【重复映射】后出现的设置将生效：\n${details}`);
      }

      if (result.selfReferences.length > 0) {
        const details = result.selfReferences
          .map((s) => `  • 分组 ${s.group} 切换到自己`)
          .join("\n");
        issues.push(`【自引用】分组不能切换到自己：\n${details}`);
      }

      if (result.cycles.length > 0) {
        const details = result.cycles
          .map((c) => `  • ${c}`)
          .join("\n");
        issues.push(`【循环引用】可能导致无限切换：\n${details}`);
      }

      if (issues.length > 0) {
        const confirmed = await this.confirmAction({
          title: "模型分组切换存在风险",
          message: `【模型分组切换】检测到以下问题：\n\n${issues.join("\n\n")}\n\n${
            result.selfReferences.length > 0 || result.cycles.length > 0
              ? "⚠️ 自引用/循环引用将导致切换失败！\n\n"
              : ""
          }仍要保存吗？`,
          confirmText: "仍要保存",
          cancelText: "取消",
          variant:
            result.selfReferences.length > 0 || result.cycles.length > 0
              ? "danger"
              : "primary",
        });
        if (!confirmed) {
          this.showNotification("已取消保存", "info");
          return;
        }
      }
    }

    // 验证 MODEL_FAILOVER（模型映射切换）
    if (configs["MODEL_FAILOVER"]) {
      const result = this.detectModelFailoverConflicts(configs["MODEL_FAILOVER"]);
      const issues = [];

      if (result.duplicates.length > 0) {
        const details = result.duplicates
          .map((d) => `  • ${d.model}: ${d.previous} → ${d.current}`)
          .join("\n");
        issues.push(`【重复映射】后出现的设置将生效：\n${details}`);
      }

      if (result.cycles.length > 0) {
        const details = result.cycles
          .map((c) => `  • ${c}`)
          .join("\n");
        issues.push(`【循环引用】可能导致无限切换：\n${details}`);
      }

      if (issues.length > 0) {
        const confirmed = await this.confirmAction({
          title: "模型映射切换存在风险",
          message: `【模型映射切换】检测到以下问题：\n\n${issues.join("\n\n")}\n\n${
            result.cycles.length > 0
              ? "⚠️ 循环引用可能导致系统异常！\n\n"
              : ""
          }仍要保存吗？`,
          confirmText: "仍要保存",
          cancelText: "取消",
          variant: result.cycles.length > 0 ? "danger" : "primary",
        });
        if (!confirmed) {
          this.showNotification("已取消保存", "info");
          return;
        }
      }
    }

    this.setLoadingState(submitButton, true, "保存中...");

    let cleared = [];
    try {
      // 1. 先删除被清空的字段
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

      // 2. 保存非空配置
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

      // 3. 重新加载配置
      await this.loadConfig();

      // 4. 显示成功消息
      const actions = [];
      if (emptyKeys.length > 0) actions.push(`清空了 ${emptyKeys.length} 项`);
      if (Object.keys(configs).length > 0) actions.push(`保存了 ${Object.keys(configs).length} 项`);
      this.showNotification(`配置更新成功 (${actions.join(", ")})`, "success");
    } catch (error) {
      const prefix = cleared.length ? `已清空 ${cleared.join("、")}。` : "";
      this.showNotification(prefix + (error.message || "保存配置失败"), "error");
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
      // 静默失败：不阻断 Provider 列表加载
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
        if (el) el.textContent = "错误";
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
				<p class="text-gray-500">加载失败，请重试</p>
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
				<p class="text-gray-500">暂无 Provider 数据</p>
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
				<h3 class="level-title">Level ${group.level}${group.sticky ? '<span class="level-sticky-tag">粘性调度</span>' : ''}</h3>
				<p class="level-primary">${this.escapeHTML(group.primaryName)}</p>
				</div>
				<div class="level-stats">
				<span class="stat-badge">${group.keys.length} Keys</span>
				<span class="stat-badge">${group.providers.size} Providers</span>
	        ${group.sticky ? '<span class="stat-badge sticky-badge">粘性</span>' : ''}
			${showRuntimeStats ? `<span class="stat-badge active-badge">
				<svg class="w-4 h-4 inline-block mr-1" fill="none" stroke="currentColor" viewBox="0 0 24 24">
				<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 13l4 4L19 7"></path>
			</svg>
			活跃 ${group.activeCount}
		</span>
		<span class="stat-badge sleeping-badge">
				<svg class="w-4 h-4 inline-block mr-1" fill="none" stroke="currentColor" viewBox="0 0 24 24">
				<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 8v4l3 3m6-3a9 9 0 11-18 0 9 9 0 0118 0z"></path>
			</svg>
			休眠 ${group.sleepingCount}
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
        ${group.sticky ? '<span class="sticky-inline-hint">当前 Level 启用粘性调度</span>' : ''}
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
			<th>状态</th>
			<th>操作</th>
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
        ? "长休"
        : "休眠中"
      : active
        ? "启用"
        : "禁用";
    const title = sleeping
      ? sleepMode === "manual"
        ? "长休"
        : "自动休眠中"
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

    const label = sleeping ? "唤醒" : "长休";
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
			<span class="key-flag-badge key-flag-nosleep" title="该 Key 不会自动休眠" aria-label="免休眠">
			免休眠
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
				<button type="button" class="btn-duplicate-key key-action-button" data-key-id="${key.ID}" title="克隆" aria-label="克隆">
				<svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
				<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8 7H7a2 2 0 00-2 2v8a2 2 0 002 2h8a2 2 0 002-2v-1M8 7V5a2 2 0 012-2h7a2 2 0 012 2v7a2 2 0 01-2 2h-2M8 7h7a2 2 0 012 2v7m-9-2h7"></path>
				</svg>
				<span class="key-action-label">克隆</span>
				</button>
				</span>
				<span class="key-action-slot">
				<button type="button" class="btn-edit-key key-action-button" data-key-id="${key.ID}" title="编辑" aria-label="编辑">
				<svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
				<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M11 5H6a2 2 0 00-2 2v11a2 2 0 002 2h11a2 2 0 002-2v-5m-1.414-9.414a2 2 0 112.828 2.828L11.828 15H9v-2.828l8.586-8.586z"></path>
				</svg>
				<span class="key-action-label">编辑</span>
				</button>
				</span>
				<span class="key-action-slot">
				<button type="button" class="btn-delete-key key-action-button" data-key-id="${key.ID}" title="删除" aria-label="删除">
				<svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
				<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 7l-.867 12.142A2 2 0 0116.138 21H7.862a2 2 0 01-1.995-1.858L5 7m5 4v6m4-6v6m1-10V4a1 1 0 00-1-1h-4a1 1 0 00-1 1v3M4 7h16"></path>
				</svg>
				<span class="key-action-label">删除</span>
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
      ) || null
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
      throw new Error("无效的 Key ID");
    }

    if (!forceReload) {
      const cachedKey = this.findProviderKeyById(normalizedKeyId);
      if (this.hasFullProviderKeyData(cachedKey)) {
        return cachedKey;
      }
    }

    const keyData = await this.fetchProviderKeyDetail(normalizedKeyId);

    if (!keyData) {
      throw new Error("未找到该 Key");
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
    if (keyData && typeof keyData.PartialKey === "string" && keyData.PartialKey) {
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
    const value = field && typeof field.value === "string" ? field.value.trim() : "";
    if (!value) {
      return null;
    }

    try {
      return JSON.parse(this.formatJSON(value));
    } catch {
      throw new Error(`${label} 必须是有效的 JSON 格式`);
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
          "Provider 应该是 Azure endpoint，如: https://your-resource.openai.azure.com",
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
        throw new Error("Vertex AI 配置的所有字段都是必填项");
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
      throw new Error("Level 必须为数字");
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
      throw new Error("Provider 不能为空");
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
      throw new Error("SecretKey 至少需要 20 个字符");
    }

    if (requireSecretKey) {
      if (!secretKey) {
        throw new Error("SecretKey 不能为空");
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
      this.showNotification(error.message || "添加失败", "error");
      return;
    }

    this.setLoadingState(submitButton, true, "添加中...");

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
        throw new Error(await this.extractResponseError(response, "添加失败"));
      }

      const result = await response.json();
      const mappingMessage = this.formatAutoMappingMessage(result.AutoMapping);
      const successMessage = mappingMessage
        ? `Provider Key 添加成功：${mappingMessage}`
        : "Provider Key 添加成功";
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
        this.showNotification("加载 Provider 数据失败", "error");
      }
      this.triggerAddProviderLevelAutofill();
    } catch (error) {
      this.showNotification(error.message || "添加失败", "error");
    } finally {
      this.setLoadingState(submitButton, false);
    }
  }

  async handleDeleteKey(keyId) {
    const confirmed = await this.confirmAction({
      title: "删除 Provider Key",
      message: "确定要删除这个 Key 吗？此操作不可撤销。",
      confirmText: "确认删除",
      cancelText: "取消",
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
        throw new Error(await this.extractResponseError(response, "删除失败"));
      }

      this.showNotification("Key 删除成功", "success");
      try {
        await this.refreshProviderData();
      } catch {
        this.showNotification("加载 Provider 数据失败", "error");
      }
    } catch (error) {
      this.showNotification(error.message || "删除失败", "error");
    }
  }

  async handleToggleKeySleep(keyId) {
    const keyData = this.findProviderKeyById(keyId);
    if (!keyData) {
      this.showNotification("未找到该 Key", "error");
      return;
    }

    if (keyData.Sleeping === true) {
      await this.handleWakeKey(keyData);
      return;
    }

    if (keyData.Status !== true) {
      this.showNotification("禁用 Key 不支持长休", "info");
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
        throw new Error(await this.extractResponseError(response, "长休眠失败"));
      }

      await response.json();
      this.showNotification("Key 已进入长休", "success");
      await this.refreshProviderData();
    } catch (error) {
      this.showNotification(error.message || "长休眠失败", "error");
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
        throw new Error(await this.extractResponseError(response, "唤醒失败"));
      }

      this.showNotification("Key 已唤醒", "success");
      await this.refreshProviderData();
    } catch (error) {
      this.showNotification(error.message || "唤醒失败", "error");
    }
  }

  renderKeyForm(keyData, { mode = "edit", configData = {}, providerType = "standard" } = {}) {
    const isCopy = mode === "copy";
    const originalProviderType = providerType ?? "";
    const knownProviderTypes = new Set(["standard", "azure", "vertex", "openai-live"]);
    const selectedProviderType = originalProviderType || "standard";
    const preservedProviderTypeOption =
      !knownProviderTypes.has(selectedProviderType)
        ? `<option value="${this.escapeHTML(selectedProviderType)}" selected>${this.escapeHTML(selectedProviderType)}（保留现有类型）</option>`
        : "";
    const originalConfigJson = this.escapeHTML(
      JSON.stringify(configData && typeof configData === "object" ? configData : {}),
    );
    const partialKey = this.escapeHTML(this.getProviderKeyPartial(keyData));
    const keyId = this.escapeHTML(keyData?.ID);
    const keyLevel = this.escapeHTML(keyData?.Level);
    const hasSecretKey =
      keyData && typeof keyData.SecretKey === "string" && keyData.SecretKey.length > 0;
    const secretKeyValue = isCopy && hasSecretKey
      ? this.escapeHTML(keyData.SecretKey)
      : "";
    const secretKeyPlaceholder = isCopy
      ? "默认沿用源 Key，可直接创建克隆或修改后再创建"
      : "输入新的 API Key（留空保持不变）";
    const secretKeyHint = isCopy
      ? hasSecretKey
        ? `已带入源 Key：<span class="text-primary">${partialKey}</span>`
        : "未能读取源 Key 的 SecretKey，请手动填写后再创建克隆。"
      : `当前: <span class="text-primary">${partialKey}</span>`;
    const submitLabel = isCopy ? "创建克隆" : "保存修改";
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
					<p class="text-sm text-amber-700">将基于当前 Key 创建一个新的克隆，默认继承 Level、Provider、SecretKey 和配置。</p>
					<p class="text-xs text-amber-600 mt-1">源 Key ID: ${keyId}。可直接创建同 Level 克隆以增加轮询权重，也可调整 Level 或 Name 后再创建。</p>
					</div>`
          : ""}

				<div class="form-group">
				<label class="form-label">Name</label>
				<input name="name" type="text" class="form-input" placeholder="可选，用于标识" value="${this.escapeHTML(keyData.Name || "")}">
				</div>

				<div class="form-group">
				<label class="form-label required">Level</label>
				<input name="level" type="number" required class="form-input" placeholder="数字等级" value="${keyLevel}">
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
				<label class="form-label">配置类型</label>
				<select name="providerType" class="form-input" data-edit-provider-config>
					<option value="standard" ${selectedProviderType === "standard" ? "selected" : ""}>标准配置</option>
					<option value="azure" ${selectedProviderType === "azure" ? "selected" : ""}>Azure OpenAI 配置</option>
					<option value="vertex" ${selectedProviderType === "vertex" ? "selected" : ""}>Google Vertex AI 配置</option>
					<option value="openai-live" ${selectedProviderType === "openai-live" ? "selected" : ""}>OpenAI Live 兼容上游（如 XAI 的 Codex 套餐）</option>
					${preservedProviderTypeOption}
				</select>
				</div>

				<div id="editAzureConfig" class="${selectedProviderType === "azure" ? "" : "hidden"}">
					<div class="border-l-4 border-blue-500 bg-blue-50 p-4 mb-4">
						<p class="text-sm text-blue-700">Azure OpenAI 配置</p>
						<p class="text-xs text-blue-600 mt-1">Provider 应填写 Azure endpoint，如: https://your-resource.openai.azure.com</p>
					</div>
					<div class="form-group">
						<label class="form-label">Model → Deployment 映射</label>
						<textarea name="azureModelMapping" class="form-input" rows="5"
							placeholder='{"gpt-6.2-sol": "my-sol", "gpt-6.2-astra": "my-astra", "gpt-6*": "gpt6", "*": "default-deployment"}'>${this.escapeHTML(configData.model_mapping ? JSON.stringify(configData.model_mapping, null, 2) : "")}</textarea>
						<small class="form-hint">Model 到 deployment 的映射，支持通配符如 gpt-6*（JSON 格式，可选）</small>
					</div>
					<div class="form-group">
						<label class="form-label">API Version 映射</label>
						<textarea name="azureApiVersions" class="form-input" rows="3"
							placeholder='{"chat": "2025-01-01-preview", "embeddings": "2024-02-01", "responses": "2025-04-01-preview", "audio": "2025-03-01-preview", "images": "2025-04-01-preview"}'>${this.escapeHTML(configData.api_versions ? JSON.stringify(configData.api_versions, null, 2) : "")}</textarea>
						<small class="form-hint">不同端点的 API 版本映射（JSON 格式，可选，留空使用系统环境变量配置）</small>
					</div>
				</div>

				<div id="editVertexConfig" class="${selectedProviderType === "vertex" ? "" : "hidden"}">
					<div class="border-l-4 border-green-500 bg-green-50 p-4 mb-4">
						<p class="text-sm text-green-700">Google Vertex AI 配置</p>
						<p class="text-xs text-green-600 mt-1">使用 Google Cloud Service Account 进行认证</p>
					</div>
					<div class="form-group">
						<label class="form-label required">Base URL</label>
						<input name="vertexBaseUrl" type="text" class="form-input"
							placeholder="https://aiplatform.googleapis.com/v1/projects/{project}/locations/{location}"
							value="${this.escapeHTML(configData.base_url || "")}" required>
						<small class="form-hint">Vertex AI 端点 URL，包含项目和区域信息</small>
					</div>
					<div class="form-group">
						<label class="form-label required">Project ID</label>
						<input name="vertexProjectId" type="text" class="form-input"
							placeholder="your-project-id"
							value="${this.escapeHTML(configData.project_id || "")}" required>
						<small class="form-hint">Google Cloud 项目 ID</small>
					</div>
					<div class="form-group">
						<label class="form-label required">Client Email</label>
						<input name="vertexClientEmail" type="email" class="form-input"
							placeholder="service-account@project.iam.gserviceaccount.com"
							value="${this.escapeHTML(configData.client_email || "")}" required>
						<small class="form-hint">Service Account 邮箱地址</small>
					</div>
					<div class="form-group">
						<label class="form-label required">Private Key</label>
						<textarea name="vertexPrivateKey" class="form-input" rows="5"
							placeholder="-----BEGIN PRIVATE KEY-----\n...\n-----END PRIVATE KEY-----" required>${this.escapeHTML(configData.private_key || "")}</textarea>
						<small class="form-hint">Service Account 的私钥（PEM 格式）</small>
					</div>
				</div>

				<div class="form-group">
				<label class="form-label">状态</label>
				<div class="status-toggle">
				<label class="toggle-switch">
				<input type="checkbox" name="status" ${keyData.Status ? "checked" : ""}>
				<span class="toggle-slider"></span>
				<span class="toggle-label">
				<span class="toggle-on">启用</span>
				<span class="toggle-off">禁用</span>
				</span>
				</label>
				</div>
				</div>

				<div class="form-group">
				<label class="form-label">休眠策略</label>
				<div class="status-toggle">
				<label class="toggle-switch">
				<input type="checkbox" name="noSleep" ${keyData.NoSleep ? "checked" : ""}>
				<span class="toggle-slider"></span>
				<span class="toggle-label">
				<span class="toggle-on">免休眠</span>
				<span class="toggle-off">可休眠</span>
				</span>
				</label>
				</div>
				<p class="form-hint">开启后，命中自动休眠条件时该 Key 也不会被移出轮询池。</p>
				</div>

				<div class="form-actions">
				<button type="submit" class="btn-primary">
				<svg class="w-5 h-5 mr-2" fill="none" stroke="currentColor" viewBox="0 0 24 24">
				${submitIcon}
				</svg>
				${submitLabel}
				</button>
				<button type="button" class="btn-outline" data-close-edit-key>
				取消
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
      title.textContent = mode === "copy" ? "克隆 Provider Key" : "编辑 Provider Key";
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
				<p class="mt-2">加载中...</p>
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
					关闭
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
      title.textContent = "编辑 Provider Key";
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
      this.showNotification(error.message || (isCopy ? "创建克隆失败" : "更新失败"), "error");
      return;
    }

    this.setLoadingState(submitButton, true, isCopy ? "克隆中..." : "保存中...");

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
            isCopy ? "创建克隆失败" : "更新失败",
          ),
        );
      }

      const result = await response.json();
      const mappingMessage = this.formatAutoMappingMessage(result.AutoMapping);
      const successPrefix = isCopy ? "Key 克隆成功" : "Key 更新成功";
      const successMessage = mappingMessage
        ? `${successPrefix}：${mappingMessage}`
        : successPrefix;
      this.showNotification(successMessage, "success");
      this.closeEditKeyModal();
      try {
        await this.refreshProviderData();
      } catch {
        this.showNotification("加载 Provider 数据失败", "error");
      }
    } catch (error) {
      this.showNotification(
        error.message || (isCopy ? "创建克隆失败" : "更新失败"),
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
      this.showNotification("目标ID必须为数字", "error");
      return;
    }

    this.setLoadingState(submitButton, true, "发送中...");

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
        throw new Error(error || "发送失败");
      }

      this.showNotification("通知发送成功", "success");
      this.saveNewsHistory({
        title: data.title,
        content: data.content,
        targetId,
        createdAt: Date.now(),
      });
      this.renderNewsHistory();
      form.reset();
    } catch (error) {
      this.showNotification(error.message || "发送失败", "error");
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
    return date.toLocaleString("zh-CN", {
      year: "numeric",
      month: "2-digit",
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
      container.innerHTML = '<div class="news-history-empty">暂无本地记录</div>';
      return;
    }
    container.innerHTML = history
      .map((entry) => {
        const title = entry.title || "通知";
        const targetLabel = entry.targetId
          ? `目标ID: ${this.escapeHTML(entry.targetId)}`
          : "族群广播";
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
        throw new Error(`获取日志失败 (${response.status})`);
      }

      const data = await response.json();

      // 保存全部日志，后续根据筛选条件过滤，避免丢失关键信息
      this.logsData = data.logs || [];

      if (this.logsData.length > 0) {
        this.displayLogs(this.logsData);
        tableContainer.classList.remove("hidden");
      } else {
        noLogsDiv.classList.remove("hidden");
      }
    } catch (error) {
      this.showNotification(error.message || "加载日志失败", "error");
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
      detailsHTML = `<span class="log-details-json" title="${this.escapeHTML(log.details)}">查看详情</span>`;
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

      title.textContent = `操作详情 - ${this.formatAction(log.action)}`;
      content.textContent = formattedDetails;

      this.showResultModal(modal);
    } catch {
      this.showNotification("无法解析详情数据", "error");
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
      add_user: "创建用户",
      update_user: "更新用户",
      get_users: "查看用户",
      delete_user: "删除用户",
      create_news: "族群广播",
      rotate_self: "认证轮转",
      rotate_root: "认证轮转",
      add_key: "添加密钥",
      update_key: "更新密钥",
      delete_key: "删除密钥",
      sleep_key: "休眠密钥",
      wake_key: "唤醒密钥",
      update_config: "更新配置",
      auto_config: "自动配置",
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
      successMessage = "已复制到剪贴板",
      errorMessage = "复制失败",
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
    title = "确认操作",
    message = "",
    confirmText = "确认",
    cancelText = "取消",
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
    return `¥${value.toLocaleString("zh-CN", {
      minimumFractionDigits: 2,
      maximumFractionDigits: 2,
    })}`;
  }

  formatInteger(value) {
    return Number(value || 0).toLocaleString("zh-CN");
  }

  getRevenueKindLabel(kind) {
    switch (kind) {
      case "subscription":
        return "订阅";
      case "addon":
        return "扩展卡";
      case "payg_card":
        return "按量卡";
      case "service":
        return "服务";
      case "direct_recharge":
        return "直接充值";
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
        return "已支付";
      case "partial_refunded":
        return "部分退款";
      case "refunding":
        return "退款处理中";
      case "refunded":
        return "已退款";
      case "pending":
        return "待支付";
      case "failed":
        return "支付失败";
      case "cancelled":
        return "已取消";
      case "closed":
        return "已关闭";
      case "expired":
        return "已过期";
      default:
        return status || "-";
    }
  }

  describeRevenueRange() {
    if (this.revenueCurrentRange?.preset === "yesterday") {
      return `昨日 ${this.revenueCurrentRange.startDate}`;
    }
    if (this.revenueCurrentRange?.preset === "previous-month") {
      return `上一个自然月 ${this.revenueCurrentRange.startDate} ~ ${this.revenueCurrentRange.endDate}`;
    }
    if (this.revenueCurrentRange?.preset === "current-month") {
      return `本月 ${this.revenueCurrentRange.startDate} ~ ${this.revenueCurrentRange.endDate}`;
    }
    if (this.revenueCurrentRange?.days) {
      return `最近 ${this.revenueCurrentRange.days} 天`;
    }
    if (
      this.revenueCurrentRange?.startDate &&
      this.revenueCurrentRange?.endDate
    ) {
      return `${this.revenueCurrentRange.startDate} ~ ${this.revenueCurrentRange.endDate}`;
    }
    const currentMonth = this.getCurrentNaturalMonthRange();
    return `本月 ${currentMonth.startDate} ~ ${currentMonth.endDate}`;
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
      this.showNotification("请选择开始日期和结束日期", "warning");
      return;
    }
    if (endDate < startDate) {
      this.showNotification("结束日期不能早于开始日期", "warning");
      return;
    }

    const diffDays =
      Math.floor(
        (new Date(`${endDate}T00:00:00Z`) - new Date(`${startDate}T00:00:00Z`)) /
          (24 * 60 * 60 * 1000),
      ) + 1;
    if (diffDays > 1096) {
      this.showNotification("最长仅支持统计 3 年（1096 天）", "warning");
      return;
    }

    this.revenueCurrentRange = { startDate, endDate };
    this.syncRevenuePresetButtons();
    this.setLoadingState(applyButton, true, "加载中...");
    try {
      await this.loadRevenueStats();
    } finally {
      this.setLoadingState(applyButton, false);
    }
  }

  async loadRevenueStats({ quiet = false } = {}) {
    if (!this.xpayBaseUrl || !this.hasXPayConfig || !this.isRootUser) {
      if (!quiet) {
        this.showNotification("查看收入统计需要站点已开通支付，并使用 root 账号登录。", "warning");
      }
      return;
    }

    const refreshButton = document.getElementById("refreshRevenueStats");
    this.setLoadingState(refreshButton, true, "刷新中...");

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
        throw new Error(`收入统计加载失败 (${response.status})`);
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
        this.showNotification(error.message || "收入统计加载失败", "error");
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
          ? "全部店铺"
          : data.tenant_name
            ? data.tenant_name
            : this.getYPayTenantCode() || "指定店铺";
      meta.textContent = [
        scopeLabel,
        `统计区间：${data.start_date} ~ ${data.end_date}`,
        `统计时区：${offsetLabel}`,
        `今日：${data.today_date}`,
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
      breakdownSummary.textContent = `共 ${this.formatInteger(
        data.product_breakdown?.length,
      )} 个商品维度 · ${this.describeRevenueRange()}`;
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
      isPreviousMonth ? "上月月结" : isCurrentMonth ? "本月收入摘要" : "区间收入摘要",
    );
    setText("revenueSettlementRange", `统计区间：${startDate} ~ ${endDate}`);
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
          label: "收款",
          color: "#2563eb",
          isCurrency: true,
          type: "line",
        };
      case "refund":
        return {
          key: "refunded_fen",
          label: "退款",
          color: "#ea580c",
          isCurrency: true,
          type: "bar",
        };
      case "orders":
        return {
          key: "paid_orders",
          label: "支付订单",
          color: "#8b5cf6",
          isCurrency: false,
          type: "bar",
        };
      case "net":
      default:
        return {
          key: "net_paid_fen",
          label: "净收入",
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
          <td colspan="8" class="text-center text-gray-500 py-6">今天暂无支付订单</td>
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
            <td data-label="支付时间">${this.escapeHTML(paidAtText)}</td>
            <td data-label="用户">#${this.escapeHTML(userId)}</td>
            <td data-label="店铺">${this.escapeHTML(tenantLabel)}</td>
            <td data-label="订单号">
              <div class="font-medium">${this.escapeHTML(item.out_trade_no || "-")}</div>
              <div class="text-xs text-gray-500">ID: ${this.escapeHTML(item.id ?? "-")}</div>
            </td>
            <td data-label="商品">
              <div class="font-medium">${this.escapeHTML(productName)}</div>
              <div class="text-xs text-gray-500">${this.escapeHTML(productMeta || "-")}</div>
            </td>
            <td data-label="金额">${this.formatFenCurrency(amountFen)}</td>
            <td data-label="支付方式">${this.escapeHTML(this.getRevenuePayMethodLabel(item.pay_method))}</td>
            <td data-label="状态">${this.escapeHTML(this.getRevenueOrderStatusLabel(item.status))}</td>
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
          <td colspan="8" class="text-center text-gray-500 py-6">所选时间暂无支付排行数据</td>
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
            <td data-label="排名">${this.formatInteger(index + 1)}</td>
            <td data-label="用户">#${this.escapeHTML(item.user_id ?? "-")}</td>
            <td data-label="店铺">${this.escapeHTML(tenantLabel)}</td>
            <td data-label="支付总额">${this.formatFenCurrency(item.gross_paid_fen)}</td>
            <td data-label="退款">${this.formatFenCurrency(item.refunded_fen)}</td>
            <td data-label="净支付额">${this.formatFenCurrency(item.net_paid_fen)}</td>
            <td data-label="支付订单">${this.formatInteger(item.paid_orders)}</td>
            <td data-label="客单价">${this.formatFenCurrency(item.average_order_value_fen)}</td>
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
          <td colspan="6" class="text-center text-gray-500 py-6">所选时间暂无收入数据</td>
        </tr>
      `;
      return;
    }

    tableBody.innerHTML = rows
      .map(
        (item) => `
          <tr class="table-row">
            <td data-label="日期">${this.escapeHTML(item.date || "-")}</td>
            <td data-label="收款">${this.formatFenCurrency(item.gross_paid_fen)}</td>
            <td data-label="退款">${this.formatFenCurrency(item.refunded_fen)}</td>
            <td data-label="净收入">${this.formatFenCurrency(item.net_paid_fen)}</td>
            <td data-label="支付订单">${this.formatInteger(item.paid_orders)}</td>
            <td data-label="退款订单">${this.formatInteger(item.refunded_orders)}</td>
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
          <td colspan="7" class="text-center text-gray-500 py-6">暂无商品收入数据</td>
        </tr>
      `;
      return;
    }

    tableBody.innerHTML = rows
      .map(
        (item) => `
          <tr class="table-row">
            <td data-label="商品类型">${this.escapeHTML(this.getRevenueKindLabel(item.kind))}</td>
            <td data-label="商品">
              <div class="font-medium">${this.escapeHTML(item.name || item.code || "-")}</div>
              <div class="text-xs text-gray-500">${this.escapeHTML(item.code || "-")}</div>
            </td>
            <td data-label="收款">${this.formatFenCurrency(item.gross_paid_fen)}</td>
            <td data-label="退款">${this.formatFenCurrency(item.refunded_fen)}</td>
            <td data-label="净收入">${this.formatFenCurrency(item.net_paid_fen)}</td>
            <td data-label="支付订单">${this.formatInteger(item.paid_orders)}</td>
            <td data-label="退款订单">${this.formatInteger(item.refunded_orders)}</td>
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
