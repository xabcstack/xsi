const BILLING_RANGE_MAX_YEARS = 3;
const BILLING_RANGE_MAX_DAYS = BILLING_RANGE_MAX_YEARS * 365;
const RECHARGE_MAX_DAYS = 365;
const RECHARGE_DEFAULT_DAYS = 31;
const MANAGE_ONLY_TABS = Object.freeze([
  "create",
  "recharge",
  "view",
  "update",
  "subusers",
  "delete",
  "insight",
  "logs",
]);
const SUB_ACCOUNT_TPD_THRESHOLD = 800000000;
const WALLET_HISTORY_CACHE_TTL_MS = 30 * 1000;
const LIVE_QUOTA_CACHE_TTL_MS = 30 * 1000;
const NEWS_RELOAD_MIN_INTERVAL_MS = 5 * 1000;
const BOOT_STATUS_REUSE_MS = 5 * 1000;
const CURRENT_USER_BALANCE_CACHE_TTL_MS = 60 * 1000;
const XPAY_REQUEST_TIMEOUT_MS = 10 * 1000;
const XPAY_ORDER_CREATE_TIMEOUT_MS = 30 * 1000;
const LEGACY_RECHARGE_HISTORY_KEY = "xai-recharge-history";
const RECHARGE_HISTORY_KEY_PREFIX = "xai-recharge-history:";
const RECHARGE_HISTORY_DISPLAY_LIMIT = 8;
const RECHARGE_HISTORY_REMOTE_LIMIT = 32;
const REQUEST_LIMIT_THRESHOLD = 1000000000000;
const TOKEN_LIMIT_THRESHOLD = 9000000000000;
const BILLING_USER_TABLE_LIMIT = 1024;
const USER_CACHE_SCHEMA_VERSION = 3;
const XAI_API_KEY_PREFIX = "sk-Xvs";
const XAI_API_KEY_LENGTH = 51;
const QUERY_HISTORY_STORAGE_KEY = "xai-query-keys";
const LOGOUT_NOTICE_STORAGE_KEY = "xai-logout-notice";
const QUERY_HISTORY_LIMIT = 50;

class XAIManager {
  constructor() {
    this.currentApiKey = null;
    this.currentUser = null;
    this.fullUserInfo = null;
    this.selfProfileInfo = null;
    this.selfProfileInfoRequestSeq = 0;
    this.creditBalanceRefreshPromise = null;
    this.usageChart = null;
    this.usageDistributionCharts = { cost: null, requests: null };
    // The categorical palette is defined once, in style.css (--chart-1 to
    // --chart-8), and shared with insight-charts.js.
    const rootStyle = getComputedStyle(document.documentElement);
    this.usageChartColors = Array.from({ length: 8 }, (_, slot) =>
      rootStyle.getPropertyValue(`--chart-${slot + 1}`).trim(),
    ).filter(Boolean);
    this.usageChartOverflowColor =
      rootStyle.getPropertyValue("--chart-other").trim() || "#94a3b8";
    this.currentMetric = "cost";
    this.usageData = null;
    this.isOwnerUser = false;
    this.isFundingOwner = false;
    this.referralEnabled = this.isReferralFeatureEnabled();
    this.logsData = null;
    this.billingData = null;
    this.billingRange = null;
    this.insightCharts = null;
    this.platformMode = this.getRuntimePlatformMode();
    this.xpayConfig = { enabled: false, baseUrl: null };
    this.groupBuyProgress = [];
    this.invoiceRequests = [];
    this.invoiceApiAvailable = true;
    this.selfRechargeOrder = null;
    this.selfRechargeTimers = { poll: null };
    this.selfRechargeSubmitTimer = null;
    this.selfRechargeCreating = false;
    this.selfRechargeQuerySeq = 0;
    this.walletPlans = [];
    this.walletHistoryLoadedAt = 0;
    this.walletHistoryUserKey = "";
    this.walletHistoryPromise = null;
    this.liveQuotaData = null;
    this.liveQuotaLoadedAt = 0;
    this.liveQuotaPromise = null;
    this.liveQuotaRequestSeq = 0;
    this.currentUserStatusLoadedAt = 0;
    this.currentUserStatusPromise = null;
    this.currentUserStatusRequestSeq = 0;
    this.billingQueryRequestSeq = 0;
    this.billingQueryRejectedKeys = new Set();
    this.lastBalanceUpdate = 0;
    this.subUsers = [];
    this.subUsersAll = [];
    this.subUsersPage = 1;
    this.subUsersPageSize = 48;
    this.subUsersTotalPages = 1;
    this.subUsersTotalCount = 0;
    this.subUsersLoaded = false;
    this.subUsersLoading = false;
    this.subUsersSearchCacheLoaded = false;
    this.subUsersQuery = "";
    this.subUsersEmptyCopy = null;
    this.subUserEditingId = null;
    this.subUserDrawerGeneration = 0;
    this.subUserDrawerBusy = false;
    this.subUserDrawerHideTimer = null;
    this.init();
  }

  getRuntimePlatformMode() {
    const mode = String(window.RUNTIME_CONFIG?.XAI_PLATFORM_MODE || "other")
      .trim()
      .toLowerCase();
    return mode === "api" ? "api" : "other";
  }

  isApiPlatformMode() {
    return this.platformMode === "api";
  }

  applyPlatformMode() {
    document.body.classList.toggle("platform-mode-api", this.isApiPlatformMode());
    document.body.classList.toggle("platform-mode-other", !this.isApiPlatformMode());
  }

  isRuntimeFlagEnabled(value) {
    return ["1", "true", "yes", "on"].includes(String(value || "").trim().toLowerCase());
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

  getCurrentReferralCode() {
    return String(this.currentUser?.publicKey || this.currentUser?.public_key || "").trim();
  }

  buildReferralLink(code) {
    const url = new URL(window.location.href);
    url.searchParams.set("ref", code);
    url.hash = "";
    return url.toString();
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
      this.updateReferralDisplay();
    }
  }

  updateReferralDisplay() {
    const codeEl = document.getElementById("selfReferralCode");
    const linkEl = document.getElementById("selfReferralLink");
    const copyBtn = document.getElementById("copyReferralLink");
    if (!codeEl && !linkEl && !copyBtn) return;

    const code = this.getCurrentReferralCode();
    const link = code ? this.buildReferralLink(code) : "";
    if (codeEl) {
      codeEl.textContent = code || "-";
    }
    if (linkEl) {
      linkEl.textContent = link;
    }
    if (copyBtn) {
      copyBtn.disabled = !code;
    }
  }

  async copyReferralLink() {
    const code = this.getCurrentReferralCode();
    if (!code) {
      this.showNotification("Referral code is not available yet", "warning");
      return;
    }
    await this.copyToClipboard(this.buildReferralLink(code), {
      successMessage: "Referral link copied",
      errorMessage: "Copy failed. Please copy it manually.",
    });
  }

  shouldHideModelPricingLink() {
    return this.isRuntimeFlagEnabled(window.RUNTIME_CONFIG?.XAI_HIDE_MODEL_PRICING);
  }

  applyModelPricingLinkVisibility() {
    const row = document.getElementById("modelPricingLinkRow");
    if (!row) return;
    row.style.display = this.shouldHideModelPricingLink() ? "none" : "";
    // Prices and call examples live on the site's model square.
    row.querySelector("a").href = `${window.location.protocol}//${this.getMainDomain()}/en/models/`;
  }

  isElementMostlyVisible(element, ratio = 0.55) {
    if (!element) return false;
    const rect = element.getBoundingClientRect();
    const viewportHeight = window.innerHeight || document.documentElement.clientHeight;
    const visibleTop = Math.max(rect.top, 0);
    const visibleBottom = Math.min(rect.bottom, viewportHeight);
    const visibleHeight = Math.max(0, visibleBottom - visibleTop);
    return visibleHeight >= rect.height * ratio;
  }

  focusRechargeQRCode() {
    const qrCard = document.querySelector(".wallet-card.qr-card");
    if (!qrCard) return;

    const isMobile = window.matchMedia("(max-width: 768px)").matches;
    if (isMobile || !this.isElementMostlyVisible(qrCard)) {
      qrCard.scrollIntoView({ behavior: "smooth", block: "start" });
    }

    qrCard.classList.remove("wallet-card-attention");
    void qrCard.offsetWidth;
    qrCard.classList.add("wallet-card-attention");
    setTimeout(() => {
      qrCard.classList.remove("wallet-card-attention");
    }, 1400);
  }

  async readXPayErrorMessage(response, fallback) {
    if (response.status === 429) return "Too many requests, please try again later";
    let detail = "";
    try {
      const text = (await response.text()).trim();
      try {
        const body = JSON.parse(text);
        detail = typeof body?.message === "string" ? body.message.trim() : "";
      } catch {
        detail = text.startsWith("<") ? "" : text.slice(0, 200);
      }
    } catch {}
    detail = detail.replace(/^(Bad request|Forbidden|Unauthorized|Too many requests):\s*/i, "");
    return detail ? `${fallback}: ${detail}` : fallback;
  }

  async fetchXPayJson(
    path,
    { requestInit = undefined, authorize = false, timeoutMs = XPAY_REQUEST_TIMEOUT_MS } = {},
  ) {
    const controller = new AbortController();
    const timeoutId = setTimeout(() => controller.abort(), timeoutMs);
    const headers = {
      ...((requestInit && requestInit.headers) || {}),
      ...(authorize && this.currentApiKey
        ? { Authorization: `Bearer ${this.currentApiKey}` }
        : {}),
    };

    try {
      const response = await fetch(`${this.xpayConfig.baseUrl}${path}`, {
        ...(requestInit || {}),
        ...(Object.keys(headers).length > 0 ? { headers } : {}),
        signal: controller.signal,
      });

      if (!response.ok) {
        const message = await this.readXPayErrorMessage(
          response,
          `Request failed (${response.status})`,
        );
        const error = new Error(message);
        error.status = response.status;
        throw error;
      }

      return await response.json();
    } catch (error) {
      if (error?.name === "AbortError") {
        const timeoutError = new Error(`Request timed out (${Math.round(timeoutMs / 1000)}s)`);
        timeoutError.code = "timeout";
        throw timeoutError;
      }
      throw error;
    } finally {
      clearTimeout(timeoutId);
    }
  }

  normalizeInvoiceInfo(raw = {}) {
    const source = raw && typeof raw === "object" ? raw : {};
    const type = String(source.type || source.invoice_type || "general")
      .trim()
      .toLowerCase();
    return {
      type: type === "special" ? "special" : "general",
      company_name: String(source.company_name || source.companyName || "").trim(),
      tax_no: String(source.tax_no || source.taxNo || "").trim(),
      registered_address: String(
        source.registered_address || source.registeredAddress || "",
      ).trim(),
      registered_phone: String(
        source.registered_phone || source.registeredPhone || "",
      ).trim(),
      bank_name: String(source.bank_name || source.bankName || "").trim(),
      bank_account: String(source.bank_account || source.bankAccount || "").trim(),
      email: String(source.email || "").trim(),
    };
  }

  invoiceInfoHasValue(info) {
    const normalized = this.normalizeInvoiceInfo(info);
    return [
      normalized.company_name,
      normalized.tax_no,
      normalized.registered_address,
      normalized.registered_phone,
      normalized.bank_name,
      normalized.bank_account,
      normalized.email,
    ].some(Boolean);
  }

  invoiceInfoEquals(left, right) {
    return (
      JSON.stringify(this.normalizeInvoiceInfo(left)) ===
      JSON.stringify(this.normalizeInvoiceInfo(right))
    );
  }

  buildInvoiceInfoFromFormData(formData) {
    return this.normalizeInvoiceInfo({
      type: formData.get("invoiceType"),
      company_name: formData.get("invoiceCompanyName"),
      tax_no: formData.get("invoiceTaxNo"),
      registered_address: formData.get("invoiceRegisteredAddress"),
      registered_phone: formData.get("invoiceRegisteredPhone"),
      bank_name: formData.get("invoiceBankName"),
      bank_account: formData.get("invoiceBankAccount"),
      email: formData.get("invoiceEmail"),
    });
  }

  validateInvoiceInfo(info, { allowEmpty = true } = {}) {
    const normalized = this.normalizeInvoiceInfo(info);
    const hasValue = this.invoiceInfoHasValue(normalized);
    if (!hasValue && allowEmpty) {
      return true;
    }
    if (!normalized.company_name || !normalized.tax_no) {
      this.showNotification("Please enter company name and tax ID", "warning");
      return false;
    }
    if (
      normalized.type === "special" &&
      (!normalized.registered_address ||
        !normalized.registered_phone ||
        !normalized.bank_name ||
        !normalized.bank_account)
    ) {
      this.showNotification(
        "Special VAT invoices require registered address, phone, bank name, and bank account",
        "warning",
      );
      return false;
    }
    if (normalized.email && !this.isValidEmailList(normalized.email)) {
      this.showNotification(
        "Please enter up to 3 valid invoice email addresses separated by commas",
        "warning",
      );
      return false;
    }
    return true;
  }

  populateInvoiceFields(root, info) {
    if (!root) return;
    const normalized = this.normalizeInvoiceInfo(info);
    const setValue = (name, value) => {
      const field = root.querySelector(`[name="${name}"]`);
      if (field) field.value = value || "";
    };
    setValue("invoiceType", normalized.type);
    setValue("invoiceCompanyName", normalized.company_name);
    setValue("invoiceTaxNo", normalized.tax_no);
    setValue("invoiceRegisteredAddress", normalized.registered_address);
    setValue("invoiceRegisteredPhone", normalized.registered_phone);
    setValue("invoiceBankName", normalized.bank_name);
    setValue("invoiceBankAccount", normalized.bank_account);
    setValue("invoiceEmail", normalized.email);
    this.syncInvoiceSpecialFields(root);
  }

  syncInvoiceSpecialFields(root = document) {
    const type = root.querySelector?.('[name="invoiceType"]')?.value || "general";
    const isSpecial = this.xpayConfig.enabled && type === "special";
    root.querySelectorAll?.(".invoice-special-field").forEach((field) => {
      field.classList.toggle("hidden", !isSpecial);
    });
  }

  normalizeGroupBuyProgressList(data = []) {
    if (!Array.isArray(data)) return [];
    return data
      .map((item) => {
        const productKind = String(item.product_kind || "").trim();
        const productCode = String(item.product_code || "").trim();
        if (!productKind || !productCode) return null;
        return {
          groupId: Number(item.group_id ?? 0),
          productKind,
          productCode,
          status: String(item.status || ""),
          targetCount: Number(item.target_count ?? 0),
          paidCount: Number(item.paid_count ?? 0),
          totalPriceFen: Number(item.total_price_fen ?? 0),
          perMemberPriceFen: Number(item.per_member_price_fen ?? 0),
          totalCreditAmount: Number(item.total_credit_amount ?? 0),
          perMemberCreditAmount: Number(
            item.per_member_credit_amount ?? 0,
          ),
          updatedAt: item.updated_at ?? "",
        };
      })
      .filter(Boolean);
  }

  isGroupBuyProgressCompatible(groupBuy, progress) {
    if (!groupBuy || !progress) return false;
    if (Number(groupBuy.groupId) > 0 && Number(progress.groupId) > 0) {
      return Number(groupBuy.groupId) === Number(progress.groupId);
    }
    const sameTarget = Number(progress.targetCount) === Number(groupBuy.targetCount);
    const sameTotalPrice = Number(progress.totalPriceFen) === Number(groupBuy.totalPriceFen);
    const progressCredit = Number(progress.perMemberCreditAmount || 0);
    const groupCredit = Number(groupBuy.perMemberCreditAmount || 0);
    const sameCredit =
      progressCredit <= 0 || groupCredit <= 0 || Math.abs(progressCredit - groupCredit) < 0.0001;
    return sameTarget && sameTotalPrice && sameCredit;
  }

  groupBuyProgressPriority(progress) {
    const status = String(progress?.status || "");
    if (status === "open") return 0;
    if (status === "formed_pending_resource") return 1;
    return 2;
  }

  selectPreferredGroupBuyProgress(current, candidate) {
    if (!current) return candidate || null;
    if (!candidate) return current;
    const currentPriority = this.groupBuyProgressPriority(current);
    const candidatePriority = this.groupBuyProgressPriority(candidate);
    if (currentPriority !== candidatePriority) {
      return candidatePriority < currentPriority ? candidate : current;
    }
    const currentTime = new Date(current.updatedAt || 0).getTime() || 0;
    const candidateTime = new Date(candidate.updatedAt || 0).getTime() || 0;
    if (currentTime !== candidateTime) {
      return candidateTime > currentTime ? candidate : current;
    }
    return (Number(candidate.paidCount) || 0) > (Number(current.paidCount) || 0)
      ? candidate
      : current;
  }

  applyGroupBuyProgressToOrder(groupBuy, progressList = this.groupBuyProgress) {
    if (!groupBuy || !Array.isArray(progressList) || !progressList.length) return groupBuy;
    const progress = progressList.reduce((selected, item) => {
      if (
        item.productKind !== groupBuy.productKind ||
        item.productCode !== groupBuy.productCode ||
        !this.isGroupBuyProgressCompatible(groupBuy, item)
      ) {
        return selected;
      }
      return this.selectPreferredGroupBuyProgress(selected, item);
    }, null);
    if (!progress) return groupBuy;
    return {
      ...groupBuy,
      status:
        progress.status === "formed_pending_resource"
          ? "formed_pending_resource"
          : groupBuy.status,
      targetCount: progress.targetCount || groupBuy.targetCount,
      paidCount: Math.max(Number(groupBuy.paidCount) || 0, Number(progress.paidCount) || 0),
    };
  }

  async fetchGroupBuyProgress(requestInit = undefined) {
    try {
      const data = await this.fetchXPayJson("/group-buys/active", {
        requestInit,
        authorize: false,
      });
      const progress = this.normalizeGroupBuyProgressList(data);
      this.groupBuyProgress = progress;
      return progress;
    } catch (error) {
      console.warn("Failed to load group buy progress", error);
      return [];
    }
  }

  getWalletCreditBalanceEntries() {
    let credits =
      this.liveQuotaData?.credit_balance ??
      this.selfProfileInfo?.credit_balance ??
      this.selfProfileInfo?.CreditBalance ??
      this.selfProfileInfo?.creditBalance ??
      this.fullUserInfo?.credit_balance ??
      this.fullUserInfo?.CreditBalance ??
      this.fullUserInfo?.creditBalance ??
      [];
    if (typeof credits === "string") {
      try {
        credits = JSON.parse(credits);
      } catch {
        return [];
      }
    }
    return Array.isArray(credits) ? credits : [];
  }

  normalizeRechargeDaysForInput(days) {
    const value = Number(days);
    if (!Number.isFinite(value) || value <= 0) return RECHARGE_DEFAULT_DAYS;
    return Math.min(RECHARGE_MAX_DAYS, Math.max(0.01, Math.ceil(value * 100) / 100));
  }

  formatRechargeDaysLabel(days) {
    const value = Number(days);
    if (!Number.isFinite(value) || value <= 0) return "";
    if (value >= RECHARGE_MAX_DAYS) return `${RECHARGE_MAX_DAYS}+ days`;
    const display = value >= 10 ? Math.ceil(value) : Math.ceil(value * 10) / 10;
    return `${String(display)} days`;
  }

  getAssignableCreditWindow() {
    const credits = this.getWalletCreditBalanceEntries();
    if (!credits.length) {
      return { hasCredit: false, defaultDays: RECHARGE_DEFAULT_DAYS, label: "" };
    }

    const now = Date.now();
    let latestExpiry = 0;
    let hasLongTermCredit = false;

    credits.forEach((credit) => {
      if (!credit || typeof credit !== "object") return;

      const balance = Number(credit.Balance ?? credit.balance ?? 0);
      if (!Number.isFinite(balance) || balance <= 0) return;

      const expiresAtRaw =
        credit.ExpiresAt ?? credit.expires_at ?? credit.expiresAt ?? "";
      if (!expiresAtRaw) {
        hasLongTermCredit = true;
        return;
      }

      const expiresAt = new Date(expiresAtRaw);
      if (Number.isNaN(expiresAt.getTime()) || expiresAt.getFullYear() <= 1) {
        hasLongTermCredit = true;
        return;
      }
      if (expiresAt.getTime() <= now) return;

      latestExpiry = Math.max(latestExpiry, expiresAt.getTime());
    });

    if (hasLongTermCredit) {
      return {
        hasCredit: true,
        defaultDays: RECHARGE_MAX_DAYS,
        label: `${RECHARGE_MAX_DAYS}+ days`,
      };
    }

    if (latestExpiry <= now) {
      return { hasCredit: false, defaultDays: RECHARGE_DEFAULT_DAYS, label: "" };
    }

    const remainingDays = (latestExpiry - now) / (24 * 60 * 60 * 1000);
    return {
      hasCredit: true,
      defaultDays: this.normalizeRechargeDaysForInput(remainingDays),
      label: this.formatRechargeDaysLabel(remainingDays),
    };
  }

  getNormalizedSubscriptionUpgradeSummary(summary) {
    if (!summary || typeof summary !== "object") {
      return null;
    }

    const effectiveGrantAmount = Number(summary.effective_grant_amount);
    if (!Number.isFinite(effectiveGrantAmount) || effectiveGrantAmount <= 0) {
      return null;
    }

    const sourcePlanName =
      typeof summary.source_plan_name === "string"
        ? summary.source_plan_name
        : "";

    return {
      sourcePlanName,
      effectiveGrantAmount,
    };
  }

  getSelfRechargeCreditSummary() {
    const order = this.selfRechargeOrder || {};
    const productType = order.productType || "";

    if (productType === "service") {
      return {
        label: "Delivery",
        value: order.productDeliveryType === "digital" ? "Email delivery" : "Manual service",
      };
    }

    if (order.subscriptionUpgrade) {
      const displayAmount = Number(order.subscriptionUpgrade.effectiveGrantAmount);
      return {
        label: "Credit Delta",
        value: `${(Number.isFinite(displayAmount) ? displayAmount : 0).toFixed(2)} CNY`,
      };
    }

    const creditAmount = Number(order.creditAmount ?? 0);
    return {
      label: "Credit",
      value: `${(Number.isFinite(creditAmount) ? creditAmount : 0).toFixed(2)} CNY`,
    };
  }

  getRechargeHistoryCreditSummary(item) {
    if (!item || typeof item !== "object" || item.productType === "service") {
      return null;
    }

    if (item.subscriptionUpgrade) {
      const displayAmount = Number(item.subscriptionUpgrade.effectiveGrantAmount);
      return {
        label: "Credit Delta",
        value: `¥${(Number.isFinite(displayAmount) ? displayAmount : 0).toFixed(2)}`,
      };
    }

    const creditAmount = Number(item.creditAmount ?? 0);
    return {
      label: "Credit",
      value: `¥${(Number.isFinite(creditAmount) ? creditAmount : 0).toFixed(2)}`,
    };
  }

  async init() {
    this.applyPlatformMode();
    this.applyModelPricingLinkVisibility();
    this.setupDomain();
    this.setupXPayConfig();
    this.setupSupportContact();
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
      this.showPendingLogoutNotice();
      this.completeInitialization();
    } else {
      this.completeInitialization();
    }
  }

  async quickAuthCheck() {
    const savedKey = this.getStoredApiKey();
    if (!this.isValidXaiApiKey(savedKey)) {
      return "not-logged-in";
    }
    const cachedUser = this.getCachedUserInfo();
    if (cachedUser && this.isCacheValid(cachedUser.timestamp)) {
      if (!this.isCurrentUserCacheComplete(cachedUser.user)) {
        return "need-verify";
      }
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

  isNewsDismissedToday() {
    try {
      const dismissedDate = localStorage.getItem("xai-news-dismissed-date");
      if (dismissedDate) {
        const today = new Date().toDateString();
        return dismissedDate === today;
      }
    } catch {}
    return false;
  }

  dismissNewsToday() {
    try {
      const today = new Date().toDateString();
      localStorage.setItem("xai-news-dismissed-date", today);
      document.getElementById("newsBanner").classList.add("hidden");
    } catch {}
  }

  async loadNews() {
    if (this.isNewsDismissedToday()) {
      return;
    }
    const cachedNews = this.getCachedNews();
    if (cachedNews) {
      this.displayNews(cachedNews);
    }

    // Boot asks beside the first usage query, which asks again when it returns.
    if (Date.now() - (this.newsRequestedAt || 0) < NEWS_RELOAD_MIN_INTERVAL_MS) {
      return;
    }
    this.newsRequestedAt = Date.now();

    try {
      const response = await fetch(`${this.BASE_URL}/dashboard/news`, {
        headers: { Authorization: `Bearer ${this.currentApiKey}` },
      });
      if (!response.ok) {
        throw new Error("Failed to load news");
      }
      const data = await response.json();
      const processedNews = this.processNewsData(data);
      if (processedNews.length > 0) {
        this.cacheNews(processedNews);
        this.displayNews(processedNews);
      } else {
        this.clearNewsCache();
        this.displayNews([]);
      }
    } catch (error) {
      console.error("Failed to load notifications:", error);
    }
  }

  displayNews(newsItems) {
    const banner = document.getElementById("newsBanner");
    if (!newsItems || newsItems.length === 0) {
      banner.classList.add("hidden");
      return;
    }
    banner.innerHTML = `
			<div class="news-header">
			<div class="news-title-wrapper">
			<svg class="news-icon" fill="none" stroke="currentColor" viewBox="0 0 24 24">
			<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z"></path>
			</svg>
			<span class="news-title">Information Notice</span>
			<span class="news-badge">${newsItems.length}</span>
			</div>
			<div class="news-actions">
			<span class="news-close-hint">Do not show again today</span>
			<button type="button" class="news-close" title="Do not show again today" aria-label="Do not show again today">
			<svg fill="none" stroke="currentColor" viewBox="0 0 24 24">
			<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M6 18L18 6M6 6l12 12"></path>
			</svg>
			</button>
			</div>
			</div>
			<div class="news-content">
			<div class="news-list">
			${newsItems.map((item) => this.createNewsItem(item)).join("")}
			</div>
			</div>
			`;
    banner
      .querySelector(".news-close")
      ?.addEventListener("click", () => this.dismissNewsToday());
    banner.className = "news-banner";
    banner.classList.remove("hidden");
  }

  createNewsItem(item) {
    const type = ["system", "user", "dna"].includes(item.type) ? item.type : "system";
    const title = this.escapeHtml(item.title || "");
    const typeLabel = this.escapeHtml(item.typeLabel || "");
    const content = this.escapeHtml(item.content || "");
    return `
			<div class="news-item ${type}">
			<div class="news-item-header">
			<h4 class="news-item-title">${title}</h4>
			<span class="news-type-badge ${type}">${typeLabel}</span>
			</div>
			<p class="news-item-content">${content}</p>
			</div>
			`;
  }

  processNewsData(data) {
    const news = [];
    const systemNews = data.sys_news;
    if (systemNews && systemNews.length > 0) {
      const latest = systemNews[0];
      news.push({
        title: latest.title,
        content: latest.content,
        type: "system",
        typeLabel: "System",
      });
    }
    if (data.user_news && data.user_news.length > 0) {
      data.user_news.forEach((item) => {
        news.push({
          title: item.title,
          content: item.content,
          type: "user",
          typeLabel: "User",
        });
      });
    }
    if (data.dna_news && data.dna_news.length > 0) {
      const latest = data.dna_news[0];
      news.push({
        title: latest.title,
        content: latest.content,
        type: "dna",
        typeLabel: "Group",
      });
    }
    return news;
  }

  getCachedNews() {
    try {
      const cached = localStorage.getItem("xai-news-cache");
      const cacheTime = localStorage.getItem("xai-news-cache-time");
      if (cached && cacheTime) {
        const now = Date.now();
        const cachedTime = parseInt(cacheTime);
        if (now - cachedTime < 60 * 60 * 1000) {
          const newsItems = JSON.parse(cached);
          const cacheableNews = this.getCacheableNews(newsItems);
          return cacheableNews.length > 0 ? cacheableNews : null;
        }
      }
    } catch {}
    return null;
  }

  cacheNews(newsItems) {
    try {
      const cacheableNews = this.getCacheableNews(newsItems);
      if (cacheableNews.length === 0) {
        this.clearNewsCache();
        return;
      }
      localStorage.setItem("xai-news-cache", JSON.stringify(cacheableNews));
      localStorage.setItem("xai-news-cache-time", Date.now().toString());
    } catch {}
  }

  clearNewsCache() {
    try {
      localStorage.removeItem("xai-news-cache");
      localStorage.removeItem("xai-news-cache-time");
    } catch {}
  }

  getCacheableNews(newsItems) {
    return Array.isArray(newsItems)
      ? newsItems.filter((item) => item && item.type !== "user")
      : [];
  }

  getCachedUserInfo() {
    try {
      const cached = sessionStorage.getItem("xai-user-cache");
      if (cached) {
        const parsed = JSON.parse(cached);
        if (parsed?.cacheVersion !== USER_CACHE_SCHEMA_VERSION) {
          return null;
        }
        return parsed;
      }
    } catch {}
    return null;
  }

  setCachedUserInfo(user) {
    try {
      sessionStorage.setItem(
        "xai-user-cache",
        JSON.stringify({
          cacheVersion: USER_CACHE_SCHEMA_VERSION,
          user: user,
          timestamp: Date.now(),
          balanceUpdatedAt: this.lastBalanceUpdate || 0,
        }),
      );
    } catch {}
  }

  isCurrentUserCacheComplete(user) {
    return (
      !!user &&
      typeof user.role === "number" &&
      typeof user.manage === "boolean" &&
      typeof user.owner === "boolean" &&
      typeof user.suspended === "boolean" &&
      typeof user.supportQrUrl === "string" &&
      typeof user.dna === "string" &&
      (!this.isReferralFeatureEnabled() || typeof user.publicKey === "string")
    );
  }

  normalizeUserRole(value) {
    if (value === undefined || value === null || value === "") return null;
    const role = Number(value);
    return Number.isFinite(role) ? role : null;
  }

  normalizeOptionalNumber(value) {
    if (value === undefined || value === null || value === "") return null;
    const number = Number(value);
    return Number.isFinite(number) ? number : null;
  }

  getCachedBalanceUpdatedAt(cachedUser) {
    const updatedAt = Number(cachedUser?.balanceUpdatedAt);
    return Number.isFinite(updatedAt) ? updatedAt : 0;
  }

  isBalanceCacheFresh(timestamp) {
    const updatedAt = Number(timestamp) || 0;
    return (
      updatedAt > 0 &&
      Date.now() - updatedAt < CURRENT_USER_BALANCE_CACHE_TTL_MS
    );
  }

  isCurrentUserBalanceFresh() {
    return this.isBalanceCacheFresh(this.lastBalanceUpdate);
  }

  getSnapshotUserRole(data) {
    if (!data || typeof data !== "object") return null;
    const candidates = [];
    if (Object.prototype.hasOwnProperty.call(data, "role")) {
      candidates.push(data.role);
    }
    if (Object.prototype.hasOwnProperty.call(data, "Role")) {
      candidates.push(data.Role);
    }
    for (const candidate of candidates) {
      const role = this.normalizeUserRole(candidate);
      if (role !== null) return role;
    }
    return null;
  }

  getSnapshotUserBalance(data) {
    if (!data || typeof data !== "object") return null;
    const candidates = [];
    if (Object.prototype.hasOwnProperty.call(data, "balance")) {
      candidates.push(data.balance);
    }
    if (Object.prototype.hasOwnProperty.call(data, "Balance")) {
      candidates.push(data.Balance);
    }
    if (Object.prototype.hasOwnProperty.call(data, "user_balance")) {
      candidates.push(data.user_balance);
    }
    for (const candidate of candidates) {
      const balance = this.normalizeOptionalNumber(candidate);
      if (balance !== null) return balance;
    }
    return null;
  }

  getSnapshotValue(data, keys) {
    if (!data || typeof data !== "object") return undefined;
    for (const key of keys) {
      if (Object.prototype.hasOwnProperty.call(data, key)) {
        return data[key];
      }
    }
    return undefined;
  }

  syncCurrentUserFromSnapshot(
    data,
    { balanceFresh = true, balanceFreshAt = Date.now() } = {},
  ) {
    const role = this.getSnapshotUserRole(data);
    const balance = this.getSnapshotUserBalance(data);
    const result = {
      changed: false,
      roleAvailable: role !== null,
      balanceAvailable: balance !== null,
    };
    if (!this.currentUser || (role === null && balance === null)) {
      return result;
    }

    const nextUser = { ...this.currentUser };
    if (role !== null && this.normalizeUserRole(nextUser.role) !== role) {
      nextUser.role = role;
      result.changed = true;
    }
    if (balance !== null && this.normalizeOptionalNumber(nextUser.balance) !== balance) {
      nextUser.balance = balance;
      result.changed = true;
    }
    const email = this.getSnapshotValue(data, ["email", "Email"]);
    if (email !== undefined && nextUser.email !== email) {
      nextUser.email = email;
      result.changed = true;
    }
    const alias = this.getSnapshotValue(data, ["alias", "Alias"]);
    if (alias !== undefined && nextUser.alias !== alias) {
      nextUser.alias = alias;
      result.changed = true;
    }
    const billingEmail = this.getSnapshotValue(data, [
      "billing_email",
      "BillingEmail",
      "billingEmail",
    ]);
    if (billingEmail !== undefined && nextUser.billingEmail !== billingEmail) {
      nextUser.billingEmail = billingEmail || "";
      result.changed = true;
    }
    const invoiceInfo = this.getSnapshotValue(data, [
      "invoice_info",
      "InvoiceInfo",
      "invoiceInfo",
    ]);
    if (invoiceInfo !== undefined) {
      const normalizedInvoiceInfo = this.normalizeInvoiceInfo(invoiceInfo || {});
      if (!this.invoiceInfoEquals(nextUser.invoiceInfo || {}, normalizedInvoiceInfo)) {
        nextUser.invoiceInfo = normalizedInvoiceInfo;
        result.changed = true;
      }
    }
    if (balance !== null && balanceFresh) {
      this.lastBalanceUpdate = balanceFreshAt || Date.now();
    }

    if (result.changed) {
      this.currentUser = nextUser;
      this.setCachedUserInfo(this.currentUser);
      this.updateUserInfo();
      this.updateRoleBasedVisibility(data);
    } else if (balance !== null && balanceFresh) {
      this.setCachedUserInfo(this.currentUser);
    }
    return result;
  }

  getCurrentUserRole(data = null) {
    const liveRole =
      data && Object.prototype.hasOwnProperty.call(data, "role")
        ? this.normalizeUserRole(data.role)
        : null;
    if (liveRole !== null) return liveRole;
    return this.normalizeUserRole(this.currentUser?.role);
  }

  shouldHideQuotaDetailsForRole(role) {
    const normalizedRole = this.normalizeUserRole(role);
    return normalizedRole === 0 || normalizedRole === 1;
  }

  shouldHideQuotaDetailsForCurrentRole(data = null) {
    return this.shouldHideQuotaDetailsForRole(this.getCurrentUserRole(data));
  }

  syncCurrentUserRole(role) {
    const normalizedRole = this.normalizeUserRole(role);
    if (normalizedRole === null || !this.currentUser) return false;

    const currentRole = this.normalizeUserRole(this.currentUser.role);
    if (currentRole === normalizedRole) return false;

    this.currentUser = {
      ...this.currentUser,
      role: normalizedRole,
    };
    this.setCachedUserInfo(this.currentUser);
    return true;
  }

  getOrderUserRole(order) {
    const metadata =
      order && order.metadata && typeof order.metadata === "object"
        ? order.metadata
        : null;
    const candidates = [order?.role, order?.user_role, metadata?.user_role];
    for (const candidate of candidates) {
      const role = this.normalizeUserRole(candidate);
      if (role !== null) return role;
    }
    return null;
  }

  getOrderUserBalance(order) {
    const metadata =
      order && order.metadata && typeof order.metadata === "object"
        ? order.metadata
        : null;
    const candidates = [
      order?.balance,
      order?.user_balance,
      metadata?.user_balance,
    ];
    for (const candidate of candidates) {
      const balance = this.normalizeOptionalNumber(candidate);
      if (balance !== null) return balance;
    }
    return null;
  }

  isSelfRechargeOrderFinalized() {
    const productType = this.selfRechargeOrder?.productType || "";
    const payStatus = String(
      this.selfRechargeOrder?.payStatus ||
        this.selfRechargeOrder?.status ||
        "",
    ).toLowerCase();
    const fulfillStatus = String(
      this.selfRechargeOrder?.fulfillStatus || "",
    ).toLowerCase();

    if (payStatus !== "paid") return false;
    const groupBuy = this.selfRechargeOrder?.groupBuy;
    if (groupBuy && groupBuy.status !== "launched") return false;
    if (productType === "service") return true;
    if (!fulfillStatus) return true;
    return fulfillStatus === "succeeded";
  }

  syncCurrentUserFromOrder(order) {
    const role = this.getOrderUserRole(order);
    const balance = this.getOrderUserBalance(order);
    const result = {
      changed: false,
      roleAvailable: role !== null,
      balanceAvailable: balance !== null,
    };
    if (!this.currentUser || (role === null && balance === null)) {
      return result;
    }

    const nextUser = { ...this.currentUser };
    if (role !== null && this.normalizeUserRole(nextUser.role) !== role) {
      nextUser.role = role;
      result.changed = true;
    }
    if (balance !== null && this.normalizeOptionalNumber(nextUser.balance) !== balance) {
      nextUser.balance = balance;
      result.changed = true;
    }
    if (balance !== null) {
      this.lastBalanceUpdate = Date.now();
    }

    if (result.changed) {
      this.currentUser = nextUser;
      this.setCachedUserInfo(this.currentUser);
      this.updateUserInfo();
      this.updateRoleBasedVisibility();
    } else if (balance !== null) {
      this.setCachedUserInfo(this.currentUser);
    }
    return result;
  }

  updateQuotaOverviewVisibility(data = null) {
    const panel = document.getElementById("quotaOverview");
    if (!panel) return false;

    const shouldHide = this.shouldHideQuotaDetailsForCurrentRole(data);
    panel.classList.toggle("hidden", shouldHide);
    return shouldHide;
  }

  updateRoleBasedVisibility(data = null) {
    const quotaOverviewHidden = this.updateQuotaOverviewVisibility(data);
    return quotaOverviewHidden;
  }

  buildCurrentUserFromStatus(data) {
    if (!data || typeof data !== "object") return null;
    const current = this.currentUser || {};
    const billingEmail = this.getSnapshotValue(data, [
      "billing_email",
      "BillingEmail",
      "billingEmail",
    ]);
    const invoiceInfo = this.getSnapshotValue(data, [
      "invoice_info",
      "InvoiceInfo",
      "invoiceInfo",
    ]);
    return {
      id: data.id,
      name: data.name,
      dna: typeof data.dna === "string" ? data.dna : "",
      email: data.email,
      alias: data.alias,
      billingEmail:
        billingEmail !== undefined ? billingEmail || "" : current.billingEmail || "",
      invoiceInfo: this.normalizeInvoiceInfo(
        invoiceInfo !== undefined ? invoiceInfo || {} : current.invoiceInfo || {},
      ),
      balance: data.balance,
      role: this.normalizeUserRole(data.role),
      factor: data.factor,
      manage: !!data.manage,
      owner: !!data.owner,
      planFollowsParent: !!data.plan_follows_parent,
      suspended: !!data.suspended,
      publicKey:
        typeof data.public_key === "string" ? data.public_key : current.publicKey || "",
      userApiBalance: data.user_api_balance,
      supportQrUrl:
        typeof data.support_qr_url === "string" ? data.support_qr_url : "",
    };
  }

  applyCurrentUser(
    user,
    { cache = true, balanceFresh = true, balanceFreshAt = Date.now() } = {},
  ) {
    const previousUserKey = this.getCurrentUserCacheKey();
    const nextUserKey = this.getCurrentUserCacheKey(user);
    const userChanged = previousUserKey && nextUserKey && previousUserKey !== nextUserKey;

    if (userChanged) {
      this.invalidateRechargeHistoryCache({ clearData: true });
      this.invalidateCreditBalanceSnapshots();
      this.resetQuotaOverview();
      this.resetSelfRecharge(true);
      this.currentUserStatusLoadedAt = 0;
      this.currentUserStatusPromise = null;
      this.currentUserStatusRequestSeq += 1;
      this.lastBalanceUpdate = 0;
    }

    this.currentUser = user;
    this.isOwnerUser = !!(user && user.owner);
    this.isFundingOwner = this.checkIsFundingOwner(user);
    this.updateUserInfo();
    this.updateUserPermissions();
    this.setupSupportContact();
    this.populateSelfProfileForm();
    this.updateReferralDisplay();
    this.updateRoleBasedVisibility();
    if (balanceFresh && this.normalizeOptionalNumber(user?.balance) !== null) {
      this.lastBalanceUpdate = balanceFreshAt || Date.now();
    }
    if (cache) {
      this.setCachedUserInfo(user);
    }
  }

  notifyUserRefreshed(source) {
    document.dispatchEvent(
      new CustomEvent("xai:user-refreshed", {
        detail: { source: String(source || "") },
      }),
    );
  }

  isCacheValid(timestamp) {
    return Date.now() - timestamp < 24 * 60 * 60 * 1000;
  }

  getCurrentUserCacheKey(user = this.currentUser) {
    if (!user || user.id === undefined || user.id === null) {
      return "";
    }
    return String(user.id).trim();
  }

  clearStorageKeysByPrefix(storage, prefix) {
    try {
      const keysToRemove = [];
      for (let i = 0; i < storage.length; i += 1) {
        const key = storage.key(i);
        if (key && key.startsWith(prefix)) {
          keysToRemove.push(key);
        }
      }
      keysToRemove.forEach((key) => storage.removeItem(key));
    } catch {}
  }

  invalidateRechargeHistoryCache({ clearData = false } = {}) {
    this.walletHistoryLoadedAt = 0;
    this.walletHistoryUserKey = "";
    this.walletHistoryPromise = null;
    if (clearData) {
      this.displayRechargeHistory([]);
    }
  }

  invalidateLiveQuotaCache() {
    this.liveQuotaData = null;
    this.liveQuotaLoadedAt = 0;
    this.liveQuotaPromise = null;
    this.liveQuotaRequestSeq += 1;
  }

  invalidateCreditBalanceSnapshots() {
    this.invalidateLiveQuotaCache();
    this.selfProfileInfo = null;
    this.fullUserInfo = null;
    this.selfProfileInfoRequestSeq += 1;
    this.creditBalanceRefreshPromise = null;
  }

  refreshCreditBalanceSnapshots() {
    if (this.creditBalanceRefreshPromise) {
      return this.creditBalanceRefreshPromise;
    }

    this.invalidateCreditBalanceSnapshots();
    const request = this.loadSelfProfileInfo({ force: true }).finally(() => {
      if (this.creditBalanceRefreshPromise === request) {
        this.creditBalanceRefreshPromise = null;
      }
    });
    this.creditBalanceRefreshPromise = request;
    return request;
  }

  resetQuotaOverview() {
    const badge = document.getElementById("quotaOverviewBadge");
    const hint = document.getElementById("quotaOverviewHint");
    const updatedAt = document.getElementById("quotaOverviewUpdatedAt");
    const cardsList = document.getElementById("quotaCardsList");
    const cardsSummary = document.getElementById("quotaCardsSummary");

    if (badge) {
      badge.className = "quota-overview-badge offline";
      badge.textContent = "Not loaded";
    }
    if (hint) {
      hint.textContent =
        "Sign in to sync today's request limits, token limits, and card usage progress.";
    }
    if (updatedAt) {
      updatedAt.textContent = "--";
    }
    if (cardsSummary) {
      cardsSummary.textContent = "--";
    }
    if (cardsList) {
      delete cardsList.dataset.loaded;
      cardsList.innerHTML =
        '<div class="quota-card-empty">Waiting for card usage progress…</div>';
    }

    ["Rpd", "Tpd", "Daily"].forEach((key) => {
      const percent = document.getElementById(`quota${key}Percent`);
      const value = document.getElementById(`quota${key}Value`);
      const state = document.getElementById(`quota${key}State`);
      const bar = document.getElementById(`quota${key}Bar`);
      if (percent) percent.textContent = "--";
      if (value) value.textContent = "--";
      if (state) state.textContent = "--";
      if (bar) {
        bar.style.width = "0%";
        bar.classList.remove("warning", "danger", "auto");
      }
    });
  }

  getRechargeHistoryStorageKey(userKey = this.getCurrentUserCacheKey()) {
    return userKey ? `${RECHARGE_HISTORY_KEY_PREFIX}${userKey}` : null;
  }

  getRechargeHistoryStore() {
    const storageKey = this.getRechargeHistoryStorageKey();
    if (!storageKey) {
      return { updatedAt: 0, items: [] };
    }

    try {
      const historyJson = localStorage.getItem(storageKey);
      if (!historyJson) {
        return { updatedAt: 0, items: [] };
      }

      const parsed = JSON.parse(historyJson);
      if (Array.isArray(parsed)) {
        return { updatedAt: 0, items: parsed };
      }
      if (parsed && Array.isArray(parsed.items)) {
        return {
          updatedAt: Number(parsed.updatedAt) || 0,
          items: parsed.items,
        };
      }
    } catch (e) {
      console.error("Failed to load recharge history:", e);
    }

    return { updatedAt: 0, items: [] };
  }

  persistRechargeHistory(items, updatedAt = Date.now()) {
    const storageKey = this.getRechargeHistoryStorageKey();
    if (!storageKey) return;

    try {
      const limitedHistory = items.slice(0, RECHARGE_HISTORY_DISPLAY_LIMIT);
      localStorage.setItem(
        storageKey,
        JSON.stringify({ updatedAt, items: limitedHistory }),
      );
      this.walletHistoryLoadedAt = updatedAt;
      this.walletHistoryUserKey = this.getCurrentUserCacheKey();
    } catch (e) {
      console.error("Failed to save recharge history:", e);
    }
  }

  isRechargeHistoryCacheFresh(userKey = this.getCurrentUserCacheKey()) {
    if (!userKey) return false;

    const historyStore = this.getRechargeHistoryStore();
    const updatedAt =
      this.walletHistoryUserKey === userKey && this.walletHistoryLoadedAt > 0
        ? this.walletHistoryLoadedAt
        : historyStore.updatedAt;

    return (
      updatedAt > 0 &&
      Date.now() - updatedAt < WALLET_HISTORY_CACHE_TTL_MS
    );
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
    this.setupDateInputs();
    this.updateBillingRangeHint();

    if (!this.currentApiKey) {
      this.autoLogin();
    } else {
      this.autoActions();
    }
  }

  async autoLogin() {
    const savedKey = this.getStoredApiKey();
    if (this.isValidXaiApiKey(savedKey)) {
      try {
        const isValid = await this.validateApiKey(savedKey);
        if (isValid) {
          this.showMainApp();
          this.removeLoader();
          this.autoActions();
          return;
        }
      } catch (error) {
        console.error("Auto login failed:", error);
      }
    }
    this.showLoginPage();
    this.removeLoader();
  }

  ensureProtocol(url) {
    if (url === undefined || url === null) return null;
    const trimmed = String(url).trim();
    if (!trimmed) return null;

    if (/^[a-z][a-z0-9+\-.]*:\/\//i.test(trimmed)) {
      return trimmed;
    }

    const protocol = window.location.protocol || "https:";
    if (trimmed.startsWith("//")) {
      return `${protocol}${trimmed}`;
    }

    return `${protocol}//${trimmed}`;
  }

  normalizeSupportQrUrl(url) {
    if (url === undefined || url === null) return null;
    const trimmed = String(url).trim();
    if (!trimmed) return null;
    return this.ensureProtocol(trimmed);
  }

  getSupportQrUrl() {
    const runtime = window.RUNTIME_CONFIG || {};
    const candidates = [
      this.currentUser && this.currentUser.supportQrUrl,
      runtime.SUPPORT_QR_URL,
    ];

    for (const candidate of candidates) {
      const normalized = this.normalizeSupportQrUrl(candidate);
      if (normalized) return normalized;
    }

    return null;
  }

  getMainDomain() {
    return window.location.hostname.split(".").slice(-2).join(".");
  }

  setupDomain() {
    const runtimeBaseUrl =
      window.RUNTIME_CONFIG && window.RUNTIME_CONFIG.XAI_API;

    if (runtimeBaseUrl) {
      this.BASE_URL = this.ensureProtocol(runtimeBaseUrl);
    } else {
      const mainDomain = this.getMainDomain();
      const protocol = window.location.protocol;
      this.BASE_URL = `${protocol}//api.${mainDomain}`;
    }
    this.updateApiDocLinks();
  }

  setupXPayConfig() {
    const runtimeXPay = window.RUNTIME_CONFIG && window.RUNTIME_CONFIG.XPAY_API;
    this.xpayConfig = { enabled: false, baseUrl: null };
    this.invoiceApiAvailable = true;

    if (runtimeXPay) {
      const normalized = this.normalizeXPayTenantBaseUrl(runtimeXPay);
      if (normalized) {
        this.xpayConfig = {
          enabled: true,
          baseUrl: normalized,
        };
      } else {
        console.warn("XPAY_API must include /t/{tenant_code}; legacy xpay root URLs are no longer supported.");
      }
    }

    const walletButton = document.getElementById("walletTabButton");
    if (walletButton) {
      if (this.xpayConfig.enabled) {
        walletButton.classList.remove("hidden");
      } else {
        walletButton.classList.add("hidden");
      }
    }
    this.toggleInvoiceProfileFields();

    if (!this.xpayConfig.enabled) {
      this.resetSelfRecharge(true);
    }
  }

  normalizeXPayTenantBaseUrl(value) {
    const raw = String(value || "").trim();
    if (!raw) return "";
    const normalized = this.ensureProtocol(raw).replace(/\/+$/, "");
    return /\/t\/[^/?#]+(?:$|[/?#])/.test(normalized) ? normalized : "";
  }

  toggleInvoiceProfileFields() {
    const form = document.getElementById("selfProfileForm");
    if (!form) return;
    form.querySelectorAll(".invoice-profile-field").forEach((field) => {
      field.classList.toggle("hidden", !this.xpayConfig.enabled);
    });
    this.syncInvoiceSpecialFields(form);
  }

  setupSupportContact() {
    const cards = Array.from(document.querySelectorAll("[data-support-qr-card]"));
    if (!cards.length) return;

    const url = this.getSupportQrUrl();

    const resetPlaceholder = (placeholder) => {
      if (!placeholder) return;
      const text = placeholder.querySelector("p");
      if (text) {
        if (!text.dataset.defaultText) text.dataset.defaultText = text.textContent;
        text.textContent = text.dataset.defaultText;
      }
    };

    const showErrorState = (card) => {
      const img = card.querySelector("[data-support-qr-image]");
      const placeholder = card.querySelector("[data-support-qr-placeholder]");
      if (img) {
        img.classList.add("hidden");
        img.removeAttribute("src");
      }
      if (!placeholder) return;
      placeholder.classList.remove("hidden");
      const text = placeholder.querySelector("p");
      if (text) text.textContent = "QR code failed to load, please try again";
    };

    if (!url) {
      cards.forEach((card) => card.classList.add("hidden"));
      return;
    }

    const readyCards = cards.filter((card) => {
      const img = card.querySelector("[data-support-qr-image]");
      const placeholder = card.querySelector("[data-support-qr-placeholder]");

      if (!img) {
        card.classList.add("hidden");
        return false;
      }

      resetPlaceholder(placeholder);
      card.classList.remove("hidden");
      img.classList.add("hidden");
      img.removeAttribute("src");
      if (placeholder) placeholder.classList.add("hidden");
      return true;
    });

    if (!readyCards.length) return;

    const preloader = new Image();
    preloader.referrerPolicy = "no-referrer";
    preloader.onload = () => {
      readyCards.forEach((card) => {
        const img = card.querySelector("[data-support-qr-image]");
        if (!img) return;
        img.src = url;
        img.classList.remove("hidden");
      });
    };
    preloader.onerror = () => {
      readyCards.forEach((card) => showErrorState(card));
    };
    preloader.src = url;
  }

  updateApiDocLinks() {
    document.querySelectorAll(".api-base-url").forEach((el) => {
      el.textContent = this.BASE_URL;
    });

    document.querySelectorAll(".api-base-url-anthropic").forEach((el) => {
      el.textContent = this.BASE_URL;
    });

    this.updateGuideApiKeyPlaceholders();
  }

  updateGuideApiKeyPlaceholders() {
    const apiKey = this.getCurrentApiKeyForGuide() || "sk-Xvs...";
    const safeApiKey = this.escapeHtml(apiKey);
    document.querySelectorAll(".code-block code").forEach((codeElement) => {
      if (!codeElement.dataset.apiKeyTemplate) {
        const template = codeElement.innerHTML || "";
        if (!template.includes("sk-Xvs...")) return;
        codeElement.dataset.apiKeyTemplate = template;
      }

      codeElement.innerHTML = codeElement.dataset.apiKeyTemplate.replace(
        /sk-Xvs\.\.\./g,
        safeApiKey,
      );
    });
  }

  setupDateInputs() {
    const today = new Date().toISOString().split("T")[0];
    document.querySelectorAll('input[type="date"]').forEach((input) => {
      input.max = today;
    });
    document.getElementById("usageDate").value = today;
    document.getElementById("endDate").value = today;
    const sevenDaysAgo = new Date();
    sevenDaysAgo.setDate(sevenDaysAgo.getDate() - 7);
    document.getElementById("startDate").value = sevenDaysAgo
      .toISOString()
      .split("T")[0];
  }

  bindEvents() {
    document
      .getElementById("loginForm")
      .addEventListener("submit", (e) => this.handleLogin(e));
    document
      .getElementById("logoutButton")
      .addEventListener("click", () => this.handleLogout());
    document.querySelectorAll(".tab-button").forEach((button) => {
      button.addEventListener("click", () =>
        this.switchTab(button.dataset.tab),
      );
    });
    this.bindFormEvents();
    this.bindModalEvents();
    this.bindUsageEvents();
    this.bindBillingEvents();
    this.bindApiKeyInputEvents();
    this.bindSelfRechargeEvents();
    this.bindInvoiceEvents();
    this.bindSignupEvents();
    this.bindModelLimitPresets();
    this.bindSubUsersEvents();
    this.bindBalanceRefreshEvents();
    this.bindSelfKeyRotationEvents();
  }

  bindBalanceRefreshEvents() {
    const refreshIfVisible = () => {
      if (document.hidden) return;
      void this.refreshUserBalanceIfStale();
    };
    window.addEventListener("focus", refreshIfVisible);
    document.addEventListener("visibilitychange", () => {
      if (!document.hidden) refreshIfVisible();
    });
  }


  bindSignupEvents() {
    const showSignupLink = document.getElementById("showSignup");
    const showLoginLink = document.getElementById("showLogin");
    const signupForm = document.getElementById("signupForm");
    const backToLoginBtn = document.getElementById("backToLogin");
    const copyReferralLinkBtn = document.getElementById("copyReferralLink");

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
    if (copyReferralLinkBtn) {
      copyReferralLinkBtn.addEventListener("click", () => this.copyReferralLink());
    }
    this.applyReferralFeatureVisibility();
  }

  bindModelLimitPresets() {
    const container = document.getElementById("modelLimitPresets");
    const textarea = document.querySelector('textarea[name="modelLimits"]');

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

  bindSubUsersEvents() {
    const refreshBtn = document.getElementById("subUsersRefresh");
    const batchCreditBtn = document.getElementById("subUsersBatchCredit");
    const prevBtn = document.getElementById("subUsersPrev");
    const nextBtn = document.getElementById("subUsersNext");
    const searchInput = document.getElementById("subUsersSearchInput");
    const searchBtn = document.getElementById("subUsersSearchBtn");
    const jumpInput = document.getElementById("subUsersJumpInput");
    const jumpBtn = document.getElementById("subUsersJumpBtn");
    const grid = document.getElementById("subUsersGrid");

    if (refreshBtn) {
      refreshBtn.addEventListener("click", () => {
        this.loadSubUsersPage(1, true);
      });
    }

    if (batchCreditBtn) {
      batchCreditBtn.addEventListener("click", () => {
        this.openBatchSubUserCreditModal();
      });
    }

    if (prevBtn) {
      prevBtn.addEventListener("click", () => {
        if (this.subUsersPage > 1) {
          this.loadSubUsersPage(this.subUsersPage - 1);
        }
      });
    }

    if (nextBtn) {
      nextBtn.addEventListener("click", () => {
        if (this.subUsersPage < this.subUsersTotalPages) {
          this.loadSubUsersPage(this.subUsersPage + 1);
        }
      });
    }

    const applySearch = () => {
      const value = String(searchInput?.value || "").trim();
      this.applySubUsersSearch(value);
    };

    if (searchBtn) {
      searchBtn.addEventListener("click", applySearch);
    }

    if (searchInput) {
      searchInput.addEventListener("keydown", (event) => {
        if (event.key === "Enter") {
          event.preventDefault();
          applySearch();
        }
      });
    }

    const jumpToPage = () => {
      const raw = Number(jumpInput?.value);
      if (!Number.isFinite(raw)) {
        this.showNotification("Please enter a valid page number.", "warning");
        return;
      }
      const totalPages = Math.max(1, Number(this.subUsersTotalPages) || 1);
      const target = Math.min(Math.max(1, Math.floor(raw)), totalPages);
      this.loadSubUsersPage(target);
    };

    if (jumpBtn) {
      jumpBtn.addEventListener("click", jumpToPage);
    }

    if (jumpInput) {
      jumpInput.addEventListener("keydown", (event) => {
        if (event.key === "Enter") {
          event.preventDefault();
          jumpToPage();
        }
      });
    }

    if (grid) {
      grid.addEventListener("click", (event) => {
        const button = event.target.closest("[data-action]");
        if (!button) return;
        const { action, subuserId } = button.dataset;

        if (action === "filter-dna") {
          this.applySubUsersDnaFilter(button.textContent);
          return;
        }

        if (!subuserId) return;

        if (action === "edit") {
          this.openSubUserDrawer(subuserId);
          return;
        }

        if (action === "credit-increase" || action === "credit-decrease") {
          this.adjustSubUserCreditFromList(
            subuserId,
            action === "credit-decrease" ? "decrease" : "increase",
            button,
          );
          return;
        }

        if (action === "delete") {
          this.deleteSubUserFromList(subuserId, button);
        }
      });
    }

    this.bindSubUserDrawerEvents();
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
        toast: "Inserted gpt-6.2-sol limit template. Adjust numbers if needed.",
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
        toast: "Inserted gpt-6.2-sol + gpt-6-luna limits.",
      },
      clear: {
        value: "*",
        toast: 'Will send "*" to clear custom limits and inherit parent/default limits.',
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
      loginHeader.textContent = "𝐻𝑜𝑙𝑜𝑔𝑟𝑎𝑝ℎ𝑖𝑐 · 𝑆𝑢𝑏-𝑖𝑛𝑓𝑜𝑟𝑚𝑎𝑡𝑖𝑜𝑛 𝐶𝑜𝑛𝑐𝑒𝑝𝑡 𝐷𝑒𝑠𝑖𝑔𝑛";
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
      const signupUrl = new URL("/x-sign", this.BASE_URL).toString();
      const payload = { email };
      if (referralCode) {
        payload.referral_code = referralCode;
      }
      const response = await fetch(signupUrl, {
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

        this.showNotification("Verification code has been sent to your email", "success");
      } else {
        let errorMessage = data.message;
        if (errorMessage === "Email already registered") {
          errorMessage = "This email has already been registered. Please use another email or log in directly";
        } else if (errorMessage === "invalid referral code") {
          errorMessage = "Invalid referral code";
        } else if (
          errorMessage === "Please wait before requesting another verification code"
        ) {
          errorMessage = "Please wait at least 2 minutes between verification emails";
        }

        this.showNotification(errorMessage || "Failed to send, please try again later", "error");
      }
    } catch {
      this.showNotification("Network error, please check your connection", "error");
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

  bindFormEvents() {
    const forms = {
      create: this.handleCreate,
      recharge: this.handleRecharge,
      selfRecharge: this.handleSelfRecharge,
      selfProfile: this.handleSelfProfileUpdate,
      view: this.handleView,
      update: this.handleUpdate,
      delete: this.handleDelete,
    };
    Object.entries(forms).forEach(([formId, handler]) => {
      const form = document.getElementById(`${formId}Form`);
      if (form) {
        form.addEventListener("submit", (e) => handler.call(this, e));
      }
    });

    ["create", "recharge"].forEach((formId) => {
      const select = document.querySelector(
        `#${formId}Form select[name="fundingType"]`,
      );
      if (select) {
        select.addEventListener("change", () => this.updateApiExample(formId));
      }
    });
  }

  bindSelfKeyRotationEvents() {
    const button = document.getElementById("regenerateApiKeyButton");
    if (!button) return;

    button.addEventListener("click", () => this.handleSelfKeyRotation());
    this.updateSelfApiKeyPreview();
  }

  bindModalEvents() {
    const closeModal = document.getElementById("closeModal");
    const copyButton = document.getElementById("copySecretKeyButton");
    const modal = document.getElementById("resultModal");
    closeModal.addEventListener("click", () => this.hideModal());
    modal.addEventListener("click", (e) => {
      if (e.target === modal) this.hideModal();
    });
    if (copyButton) {
      copyButton.addEventListener("click", () => this.copySecretKey());
    }

    document.addEventListener("keydown", (e) => {
      this.trapDialogFocus(e, modal);
      if (e.key === "Escape" && !modal.classList.contains("hidden")) {
        this.hideModal();
      }
    });
  }

  bindUsageEvents() {
    document.querySelectorAll(".usage-type-btn").forEach((btn) => {
      btn.addEventListener("click", () =>
        this.switchUsageType(btn.dataset.type),
      );
    });
    document
      .getElementById("queryToday")
      .addEventListener("click", () => this.queryUsage("today"));
    document
      .getElementById("queryDate")
      .addEventListener("click", () => this.queryUsage("date"));
    document
      .getElementById("queryRange")
      .addEventListener("click", () => this.queryUsage("range"));
    document
      .getElementById("sortBy")
      .addEventListener("change", (e) => this.sortUsageTable(e.target.value));
    document.querySelectorAll("#dailyStats .chart-type-btn").forEach((btn) => {
      btn.addEventListener("click", () =>
        this.switchChartType(btn.dataset.metric),
      );
    });
    const startDate = document.getElementById("startDate");
    const endDate = document.getElementById("endDate");
    startDate.addEventListener("change", (e) => {
      if (endDate.value && e.target.value > endDate.value) {
        endDate.value = e.target.value;
      }
    });
    endDate.addEventListener("change", (e) => {
      if (startDate.value && e.target.value < startDate.value) {
        startDate.value = e.target.value;
      }
    });
  }

  setQuotaOverviewLoading() {
    if (this.updateRoleBasedVisibility()) {
      return;
    }

    const badge = document.getElementById("quotaOverviewBadge");
    const hint = document.getElementById("quotaOverviewHint");
    const updatedAt = document.getElementById("quotaOverviewUpdatedAt");
    const cardsList = document.getElementById("quotaCardsList");
    const cardsSummary = document.getElementById("quotaCardsSummary");

    if (badge) {
      badge.className = "quota-overview-badge offline";
      badge.textContent = "Loading";
    }
    if (hint) {
      hint.textContent =
        "Syncing today's request limits, token limits, and card usage progress.";
    }
    if (updatedAt) {
      updatedAt.textContent = "Syncing";
    }
    if (cardsSummary) {
      cardsSummary.textContent = "--";
    }
    if (cardsList && !cardsList.dataset.loaded) {
      cardsList.innerHTML =
        '<div class="quota-card-empty">Loading card usage progress…</div>';
    }
  }

  async loadLiveQuotaOverview({ force = false } = {}) {
    const panel = document.getElementById("quotaOverview");
    if (!panel || !this.currentApiKey) {
      return null;
    }
    if (!force && this.updateRoleBasedVisibility()) {
      return null;
    }

    if (
      !force &&
      this.liveQuotaData &&
      Date.now() - this.liveQuotaLoadedAt < LIVE_QUOTA_CACHE_TTL_MS
    ) {
      this.syncCurrentUserFromSnapshot(this.liveQuotaData, {
        balanceFreshAt: this.liveQuotaLoadedAt,
      });
      this.renderLiveQuotaOverview(this.liveQuotaData);
      return this.liveQuotaData;
    }

    if (this.liveQuotaPromise && !force) {
      return this.liveQuotaPromise;
    }

    this.setQuotaOverviewLoading();

    const requestSeq = this.liveQuotaRequestSeq + 1;
    this.liveQuotaRequestSeq = requestSeq;
    const request = fetch(`${this.BASE_URL}/dashboard/live`, {
      headers: { Authorization: `Bearer ${this.currentApiKey}` },
      cache: "no-store",
    })
      .then(async (response) => {
        if (!response.ok) {
          throw new Error(`Quota status failed to load (${response.status})`);
        }
        return response.json();
      })
      .then((data) => {
        if (requestSeq !== this.liveQuotaRequestSeq) {
          return data;
        }
        this.liveQuotaData = data;
        this.liveQuotaLoadedAt = Date.now();
        this.syncCurrentUserFromSnapshot(data, {
          balanceFreshAt: this.liveQuotaLoadedAt,
        });
        this.renderLiveQuotaOverview(data);
        return data;
      })
      .catch((error) => {
        if (requestSeq !== this.liveQuotaRequestSeq) {
          return null;
        }
        console.warn("Failed to load live quota overview:", error);
        this.renderLiveQuotaOverviewError(
          error?.message || "Quota status is temporarily unavailable",
        );
        return null;
      })
      .finally(() => {
        if (this.liveQuotaPromise === request) {
          this.liveQuotaPromise = null;
        }
      });

    this.liveQuotaPromise = request;
    return request;
  }

  renderLiveQuotaOverviewError(message) {
    const badge = document.getElementById("quotaOverviewBadge");
    const hint = document.getElementById("quotaOverviewHint");
    const updatedAt = document.getElementById("quotaOverviewUpdatedAt");
    const cardsList = document.getElementById("quotaCardsList");
    const cardsSummary = document.getElementById("quotaCardsSummary");

    if (badge) {
      badge.className = "quota-overview-badge offline";
      badge.textContent = "Unavailable";
    }
    if (hint) {
      hint.textContent = message || "Quota status is temporarily unavailable";
    }
    if (updatedAt) {
      updatedAt.textContent = "Try again later";
    }
    if (cardsSummary) {
      cardsSummary.textContent = "--";
    }
    if (cardsList) {
      cardsList.dataset.loaded = "true";
      cardsList.innerHTML =
        '<div class="quota-card-empty">Unable to load card usage progress right now. Refresh the page and try again later.</div>';
    }

    ["Rpd", "Tpd", "Daily"].forEach((key) => {
      const percent = document.getElementById(`quota${key}Percent`);
      const value = document.getElementById(`quota${key}Value`);
      const state = document.getElementById(`quota${key}State`);
      const bar = document.getElementById(`quota${key}Bar`);
      if (percent) percent.textContent = "--";
      if (value) value.textContent = "--";
      if (state) state.textContent = "--";
      if (bar) {
        bar.style.width = "0%";
        bar.className = bar.className
          .replace(/\bwarning\b/g, "")
          .replace(/\bdanger\b/g, "")
          .replace(/\bauto\b/g, "")
          .trim();
      }
    });
  }

  renderLiveQuotaOverview(data) {
    this.syncCurrentUserRole(data?.role);
    if (this.updateRoleBasedVisibility(data)) {
      return;
    }

    const model = this.buildLiveQuotaViewModel(data);
    const badge = document.getElementById("quotaOverviewBadge");
    const hint = document.getElementById("quotaOverviewHint");
    const updatedAt = document.getElementById("quotaOverviewUpdatedAt");
    const cardsSummary = document.getElementById("quotaCardsSummary");

    if (badge) {
      badge.className = `quota-overview-badge ${model.strategy.className}`;
      badge.textContent = model.strategy.label;
    }
    if (hint) {
      hint.textContent = model.strategy.description;
    }
    if (updatedAt) {
      updatedAt.textContent = `Updated ${this.formatDateTime(new Date())}`;
    }
    if (cardsSummary) {
      cardsSummary.textContent = model.cardsSummary;
    }

    this.renderQuotaMeter("Rpd", model.meters.rpd);
    this.renderQuotaMeter("Tpd", model.meters.tpd);
    this.renderQuotaMeter("Daily", model.meters.daily);
    this.renderQuotaCards(model.cards);
  }

  buildLiveQuotaViewModel(data) {
    const role = this.toNumber(data?.role);
    const dailyUsage = data?.daily_usage || {};
    const tokenSummary = this.getTokenSummary(dailyUsage);
    const bufferLabel = this.resolveQuotaBufferLabel(role);
    const cards = this.extractQuotaCards(data?.credit_balance, bufferLabel);
    const cardTotals = this.summarizeQuotaCards(cards);

    const strategyState = this.resolveQuotaStrategyState({
      role,
      bufferBalance: cardTotals.bufferBalance,
    });
    const strategy = this.describeQuotaStrategy(strategyState, bufferLabel);

    const meters = {
      rpd: this.buildQuotaMeter({
        used: this.toNumber(dailyUsage?.Requests),
        limit: this.toNumber(data?.rpd),
        type: "requests",
        canOverflow: strategy.canOverflow,
        overflowLabel: bufferLabel,
      }),
      tpd: this.buildQuotaMeter({
        used: tokenSummary.processedTotal,
        limit: this.toNumber(data?.tpd),
        type: "tokens",
        canOverflow: strategy.canOverflow,
        overflowLabel: bufferLabel,
      }),
      daily: this.buildQuotaMeter({
        used: this.toNumber(dailyUsage?.CreditUsed),
        limit: this.toNumber(data?.daily_limit),
        type: "currency",
        canOverflow: strategy.canOverflow,
        overflowLabel: bufferLabel,
      }),
    };

    const cardsSummary = cards.length
      ? `${cards.length} active · Used ${this.formatQuotaCurrency(cardTotals.used)} / ${this.formatQuotaCurrency(cardTotals.amount)}`
      : "No active cards";

    return {
      strategy,
      meters,
      cards,
      cardsSummary,
    };
  }

  summarizeQuotaCards(cards) {
    return cards.reduce(
      (totals, item) => {
        totals.amount += item.amount;
        totals.used += item.used;
        if (item.type === "buffer") {
          totals.bufferBalance += item.balance;
        }
        return totals;
      },
      { amount: 0, used: 0, bufferBalance: 0 },
    );
  }

  resolveQuotaBufferLabel(role) {
    return role === 2 ? "Pay-as-you-go Card" : "Extra Usage";
  }

  resolveQuotaStrategyState({ role, bufferBalance }) {
    if (role <= 1) {
      return {
        code: bufferBalance > 0 ? "disabled_with_buffer" : "disabled",
        className: "flex",
        canOverflow: bufferBalance > 0,
      };
    }

    if (role === 2) {
      return {
        code: "strict",
        className: "strict",
        canOverflow: false,
      };
    }

    if (bufferBalance > 0) {
      return {
        code: "buffered",
        className: "buffered",
        canOverflow: true,
      };
    }

    return {
      code: "bufferless",
      className: "flex",
      canOverflow: false,
    };
  }

  describeQuotaStrategy(state, bufferLabel) {
    switch (state?.code) {
      case "disabled_with_buffer":
        return {
          ...state,
          label: `${bufferLabel} active`,
          description: `This account is currently backed by ${bufferLabel.toLowerCase()} credits. The top section shows today's usage state, and the card area below shows each card's used vs total progress and remaining balance.`,
        };
      case "disabled":
        return {
          ...state,
          label: "Standard Mode",
          description:
            "This account is in the standard quota mode. The top section shows today's usage state, and the card area below shows each card's used vs total progress and remaining balance.",
        };
      case "strict":
        return {
          ...state,
          label: "Strict Limits",
          description:
            "This account enforces request and credit ceilings strictly. Once the threshold is reached, requests will be blocked.",
        };
      case "buffered":
        return {
          ...state,
          label: `${bufferLabel} buffering`,
          description: `This account has ${bufferLabel.toLowerCase()} credits. Once the subscription threshold is reached, the overflow can continue on the ${bufferLabel.toLowerCase()}.`,
        };
      default:
        return {
          ...state,
          label: "No buffer balance",
          description: `There are no ${bufferLabel.toLowerCase()} credits available. Once the threshold is reached, requests will be limited immediately.`,
        };
    }
  }

  buildQuotaMeter({
    used,
    limit,
    type,
    canOverflow = false,
    overflowLabel = "buffer balance",
  }) {
    const normalizedUsed = Math.max(this.toNumber(used), 0);
    const normalizedLimit = Math.max(this.toNumber(limit), 0);

    if (this.isUnlimitedQuotaLimit(normalizedLimit, type)) {
      return {
        percentText: "Unlimited",
        valueText: `${this.formatQuotaMetric(normalizedUsed, type)} used`,
        stateText: canOverflow ? `${overflowLabel} available` : "No hard cap",
        width: 12,
        tone: "auto",
      };
    }

    if (normalizedLimit <= 0) {
      return {
        percentText: normalizedUsed > 0 ? "Exceeded" : "0%",
        valueText: `${this.formatQuotaMetric(normalizedUsed, type)} / ${this.formatQuotaMetric(normalizedLimit, type)}`,
        stateText: canOverflow ? `${overflowLabel} taking over` : "No active quota",
        width: normalizedUsed > 0 ? 100 : 0,
        tone: normalizedUsed > 0 ? "danger" : "warning",
      };
    }

    const ratio = normalizedUsed / normalizedLimit;
    let stateText = canOverflow ? `${overflowLabel} available` : "Healthy";
    let tone = "";
    if (ratio >= 1) {
      stateText = canOverflow ? `${overflowLabel} taking over` : "Limit reached";
      tone = "danger";
    } else if (ratio >= 0.85) {
      stateText = canOverflow ? "Near threshold" : "Near limit";
      tone = "warning";
    }

    return {
      percentText: this.formatQuotaPercent(ratio * 100),
      valueText: `${this.formatQuotaMetric(normalizedUsed, type)} / ${this.formatQuotaMetric(normalizedLimit, type)}`,
      stateText,
      width: Math.max(0, Math.min(ratio * 100, 100)),
      tone,
    };
  }

  renderQuotaMeter(key, meter) {
    const percent = document.getElementById(`quota${key}Percent`);
    const value = document.getElementById(`quota${key}Value`);
    const state = document.getElementById(`quota${key}State`);
    const bar = document.getElementById(`quota${key}Bar`);

    if (percent) percent.textContent = meter.percentText;
    if (value) value.textContent = meter.valueText;
    if (state) state.textContent = meter.stateText;
    if (bar) {
      bar.style.width = `${meter.width}%`;
      bar.classList.remove("warning", "danger", "auto");
      if (meter.tone) {
        bar.classList.add(meter.tone);
      }
    }
  }

  extractQuotaCards(creditBalance, bufferLabel) {
    const credits = Array.isArray(creditBalance) ? creditBalance : [];
    const now = Date.now();
    const indexMap = { subscription: 0, buffer: 0 };

    return credits
      .map((credit) => this.normalizeQuotaCard(credit, bufferLabel))
      .filter((item) => {
        if (!item || item.amount <= 0) return false;
        if (!item.expiryDate) return true;
        if (item.expiryDate.getFullYear() <= 1) return true;
        return item.expiryDate.getTime() >= now;
      })
      .sort((a, b) => {
        if (a.type !== b.type) {
          return a.type === "subscription" ? -1 : 1;
        }
        return a.expiryRank - b.expiryRank;
      })
      .map((item) => {
        indexMap[item.type] += 1;
        const index = indexMap[item.type];
        return {
          ...item,
          title: `#${index}`,
        };
      });
  }

  normalizeQuotaCard(credit, bufferLabel) {
    const amount = Math.max(
      this.toNumber(credit?.amount),
      this.toNumber(credit?.balance),
    );
    const balance = this.toNumber(credit?.balance);
    const used = Math.max(amount - balance, 0);
    const usagePercent =
      amount > 0 ? Math.max(0, Math.min((used / amount) * 100, 100)) : 0;
    const type = this.isSubscriptionQuotaReference(credit?.reference)
      ? "subscription"
      : "buffer";
    const expiryDate = this.parseQuotaDate(credit?.expires_at);
    const expiryRank =
      expiryDate && expiryDate.getFullYear() > 1
        ? expiryDate.getTime()
        : Number.MAX_SAFE_INTEGER;

    return {
      type,
      kindClass: type === "subscription" ? "subscription" : "buffer",
      kindLabel: type === "subscription" ? "Subscription" : bufferLabel,
      amount,
      balance,
      used,
      usagePercent,
      referenceText: this.trimQuotaReference(credit?.reference),
      expiryText: this.formatQuotaExpiry(expiryDate),
      expiryDate,
      expiryRank,
    };
  }

  renderQuotaCards(cards) {
    const list = document.getElementById("quotaCardsList");
    if (!list) return;

    list.dataset.loaded = "true";

    if (!cards.length) {
      list.innerHTML =
        '<div class="quota-card-empty">There are no active credit cards to display.</div>';
      return;
    }

    list.innerHTML = cards
      .map(
        (item) => `
          <div class="quota-card-row">
            <div class="quota-card-row-head">
              <div>
                <div class="quota-card-title-row">
                  <span class="quota-card-kind ${item.kindClass}">${item.kindLabel}</span>
                  <strong class="quota-card-name">${this.escapeHtml(item.title)}</strong>
                </div>
                <div class="quota-card-reference">${this.escapeHtml(item.referenceText)}</div>
              </div>
              <div class="quota-card-balance-block">
                <span class="quota-card-balance-label">Remaining</span>
                <div class="quota-card-balance">${this.escapeHtml(this.formatQuotaCurrency(item.balance))}</div>
              </div>
            </div>
            <div class="quota-card-progress">
              <div class="quota-card-progress-head">
                <span class="quota-card-progress-label">Used</span>
                <span class="quota-card-progress-percent">${this.escapeHtml(this.formatQuotaPercent(item.usagePercent))}</span>
              </div>
              <div class="quota-card-progress-track" aria-hidden="true">
                <div
                  class="quota-card-progress-fill ${item.kindClass}"
                  style="width: ${item.usagePercent.toFixed(2)}%"
                ></div>
              </div>
              <div class="quota-card-progress-foot">
                <span class="quota-card-progress-value">${this.escapeHtml(`${this.formatQuotaCurrency(item.used)} / ${this.formatQuotaCurrency(item.amount)}`)}</span>
                <span class="quota-card-progress-expiry">${this.escapeHtml(`Validity ${item.expiryText}`)}</span>
              </div>
            </div>
          </div>
        `,
      )
      .join("");
  }

  isSubscriptionQuotaReference(reference) {
    return String(reference || "").includes("[SUB]");
  }

  trimQuotaReference(reference) {
    const text = String(reference || "")
      .replace(/^\[SUB\]\s*/i, "")
      .trim();
    return text || "System credit source";
  }

  parseQuotaDate(value) {
    if (!value) return null;
    const date = new Date(value);
    return Number.isNaN(date.getTime()) ? null : date;
  }

  formatQuotaExpiry(date) {
    if (!date || date.getFullYear() <= 1) {
      return "Long-term";
    }
    return this.formatDateLabel(date);
  }

  isUnlimitedQuotaLimit(limit, type) {
    if (!Number.isFinite(limit)) return true;
    if (type === "tokens") {
      return limit >= TOKEN_LIMIT_THRESHOLD;
    }
    return limit >= REQUEST_LIMIT_THRESHOLD;
  }

  formatQuotaMetric(value, type) {
    if (type === "currency") {
      return this.formatQuotaCurrency(value);
    }
    return this.formatNumber(this.toNumber(value), "limit");
  }

  formatQuotaPercent(value) {
    const num = this.toNumber(value);
    if (num >= 1000) return `${Math.round(num)}%`;
    if (num >= 100) return `${num.toFixed(0)}%`;
    return this.formatPercentage(num);
  }

  formatQuotaCurrency(value) {
    return this.prefixCurrency(this.formatYuanDisplay(this.toNumber(value)));
  }

  bindBillingEvents() {
    const refreshBtn = document.getElementById("refreshBilling");
    if (refreshBtn) {
      refreshBtn.addEventListener("click", () => this.loadBilling(true));
    }

    const retryBtn = document.getElementById("retryBilling");
    if (retryBtn) {
      retryBtn.addEventListener("click", () => this.loadBilling(true));
    }

    const rangeForm = document.getElementById("billingRangeForm");
    if (rangeForm) {
      this.initializeBillingRangeForm();
      rangeForm.addEventListener("submit", (event) => {
        event.preventDefault();
        this.handleBillingRangeSubmit();
      });
    }
  }

  bindApiKeyInputEvents() {
    const apiKeyInput = document.getElementById("api-key-input");
    if (apiKeyInput) {
      apiKeyInput.addEventListener("input", () => this.clearBillingQueryResults());
      apiKeyInput.addEventListener("keydown", (e) => {
        if (e.ctrlKey && e.key === "Enter") {
          this.sendBillingRequest();
        }
      });
    }
  }

  bindSelfRechargeEvents() {
    const amountInput = document.getElementById("selfRechargeAmountInput");
    document.getElementById("walletAmountChoices")?.addEventListener("click", (event) => {
      const choice = event.target.closest("[data-amount]");
      if (!choice || !amountInput) return;
      amountInput.value = choice.dataset.amount;
      this.syncRechargeAmount();
    });
    document.getElementById("walletPlanList")?.addEventListener("click", (event) => {
      const button = event.target.closest("[data-plan]");
      if (button) void this.purchaseWalletPlan(button.dataset.plan);
    });
    amountInput?.addEventListener("input", () => this.syncRechargeAmount());
    const modelsLink = document.getElementById("walletModelsLink");
    if (modelsLink) {
      modelsLink.href = `${window.location.protocol}//${this.getMainDomain()}/en/models/`;
    }
    this.syncRechargeAmount();
  }

  // Marks the preset that matches the amount and puts the amount on the pay button.
  syncRechargeAmount() {
    const amount = parseFloat(document.getElementById("selfRechargeAmountInput")?.value || "");
    document.querySelectorAll("#walletAmountChoices [data-amount]").forEach((choice) => {
      choice.classList.toggle("active", Number(choice.dataset.amount) === amount);
    });
    const submitBtn = document.getElementById("selfRechargeSubmitBtn");
    if (submitBtn && !this.selfRechargeCreating) {
      submitBtn.textContent = amount > 0 ? `Pay with WeChat ¥${amount.toFixed(2)}` : "Pay with WeChat";
    }
  }

  // Packages come from the payment gateway; the account's live Level, price
  // and balance (/dashboard/info) decide which one is current and whether
  // buying another clears the balance. A sub-account follows its parent's
  // package and only tops up.
  async loadWalletPlans() {
    const [catalog] = await Promise.all([
      this.currentUser?.planFollowsParent
        ? null
        : this.fetchXPayJson("/wallet/catalogs", { authorize: true }).catch(() => null),
      this.loadSelfProfileInfo({ force: true }),
    ]);
    const plans = Array.isArray(catalog?.subscription_plans) ? catalog.subscription_plans : [];
    this.walletPlans = plans.filter(
      (plan) => plan && plan.active !== false && plan.price_fen > 0 && !plan.group_buy?.enabled,
    );
    this.renderWalletPlans();
  }

  // A package is current when the account is on its Level, price and routing.
  isCurrentWalletPlan(plan) {
    const profile = this.selfProfileInfo;
    if (!profile || profile.level !== plan.level || Number(profile.factor) !== Number(plan.factor ?? 1)) {
      return false;
    }
    const wildcard = /(?:^|,)\s*\*\s*=\s*(\d+)/.exec(plan.level_mapper || "")?.[1] ?? "";
    return String(profile.level_mapper?.["*"] ?? "") === wildcard;
  }

  getWalletBalance() {
    return Number(this.selfProfileInfo?.balance ?? this.currentUser?.balance ?? 0) || 0;
  }

  // Switching to a package on another Level clears the whole positive balance.
  walletPlanClearsBalance(plan) {
    return !!this.selfProfileInfo && plan.level !== this.selfProfileInfo.level && this.getWalletBalance() > 0;
  }

  // A paid package that is not applied yet may still clear the balance, so a
  // top-up placed meanwhile could be credited first and then cleared.
  isPlanOrderSettling() {
    const order = this.selfRechargeOrder;
    return (
      order?.productType === "subscription" &&
      String(order.payStatus || "").toLowerCase() === "paid" &&
      !this.isSelfRechargeOrderFinalized()
    );
  }

  renderWalletPlans() {
    const plans = this.walletPlans;
    const current = plans.find((plan) => this.isCurrentWalletPlan(plan));
    const factor = Number(this.selfProfileInfo?.factor ?? this.currentUser?.factor ?? 1);
    const subtitle = document.getElementById("walletTopupSubtitle");
    if (subtitle) {
      if (this.currentUser?.planFollowsParent) {
        subtitle.textContent = `Package follows the parent account · Factor ${factor}`;
      } else if (plans.length) {
        subtitle.innerHTML = `Current package <strong>${this.escapeHtml(current?.name || "Default")}</strong> · Factor ${factor}`;
      } else {
        subtitle.textContent = "What you pay is what you get, and each call is billed at your current package's live prices.";
      }
    }
    document.getElementById("walletPlans")?.classList.toggle("hidden", !plans.length);
    const list = document.getElementById("walletPlanList");
    if (!list) return;
    list.innerHTML = plans
      .map((plan) => {
        const isCurrent = plan === current;
        return `
          <div class="wallet-plan-row">
            <div>
              <div class="wallet-plan-name">${this.escapeHtml(plan.name)}${isCurrent ? '<span class="wallet-plan-current">Current</span>' : ""}</div>
              <div class="wallet-plan-meta">Factor ${Number(plan.factor ?? 1)} · ¥${plan.price_fen / 100} for ${plan.credit_amount} credit · ${plan.duration_days}&nbsp;days</div>
              ${this.walletPlanClearsBalance(plan) ? '<div class="wallet-plan-warning">Clears your balance</div>' : ""}
            </div>
            <button type="button" class="wallet-plan-buy" data-plan="${this.escapeHtml(plan.code)}">${isCurrent ? "Renew" : "Buy"}</button>
          </div>`;
      })
      .join("");
  }

  bindInvoiceEvents() {
    const profileForm = document.getElementById("selfProfileForm");
    const profileInvoiceType = profileForm?.querySelector('[name="invoiceType"]');
    if (profileInvoiceType) {
      profileInvoiceType.addEventListener("change", () =>
        this.syncInvoiceSpecialFields(profileForm),
      );
      this.syncInvoiceSpecialFields(profileForm);
    }

    const handleInvoiceClick = async (event) => {
      const button = event.target.closest("[data-invoice-action]");
      if (!button || button.disabled) return;
      const orderKey = button.dataset.invoiceOrder || "";
      const order = this.findRechargeHistoryOrder(orderKey);
      if (!order) {
        this.showNotification("Order not found", "warning");
        return;
      }
      button.disabled = true;
      try {
        await this.ensureInvoiceProfileLoadedForOrder(order);
        this.openInvoiceRequestModal(order);
      } finally {
        button.disabled = false;
      }
    };

    document.getElementById("rechargeHistoryContent")?.addEventListener("click", handleInvoiceClick);
  }


  async handleSelfRecharge(event) {
    event.preventDefault();
    if (!this.canCreateSelfRechargeOrder()) return;
    const form = event.target;
    const amountInput = (form.amount.value || "").trim();
    const amount = parseFloat(amountInput);
    const minimumAmount = Number(form.amount.min || 1);
    if (!amountInput || Number.isNaN(amount) || amount < minimumAmount) {
      this.showNotification(`Amount must be at least ${minimumAmount} CNY.`, "error");
      return;
    }
    await this.createSelfRechargeOrder({
      amount,
      amountInput,
      description: `Account top-up ${amount.toFixed(2)} CNY`,
      button: form.querySelector('button[type="submit"]'),
    });
  }

  async purchaseWalletPlan(code) {
    const plan = this.walletPlans.find((item) => item.code === code);
    if (!plan || !this.canCreateSelfRechargeOrder()) return;
    // Whether buying clears the balance depends on the live Level and balance.
    if (!(await this.loadSelfProfileInfo({ force: true }))) {
      this.showNotification("Unable to load your account details. Please try again later.", "error");
      return;
    }
    if (this.walletPlanClearsBalance(plan)) {
      const confirmed = await this.confirmAction({
        title: "Switch package?",
        message: `Switching to "${plan.name}" clears your current balance of ¥${this.getWalletBalance().toFixed(2)} (top-ups included) and cannot be undone. For a refund, ask support for a prorated refund first.`,
        confirmText: "Confirm and pay",
        variant: "danger",
      });
      if (!confirmed) return;
    }
    // The order state may have changed while waiting above.
    if (!this.canCreateSelfRechargeOrder()) return;
    const amount = plan.price_fen / 100;
    await this.createSelfRechargeOrder({
      amount,
      amountInput: amount.toFixed(2),
      product: { kind: "subscription", code: plan.code },
      description: plan.name,
      button: document.querySelector(`#walletPlanList [data-plan="${CSS.escape(plan.code)}"]`),
    });
  }

  // Checks shared by top-ups and package purchases.
  canCreateSelfRechargeOrder() {
    // The gateway does not dedupe order creation; a second submit creates a second order.
    if (this.selfRechargeCreating) return false;
    if (!this.xpayConfig.enabled || !this.xpayConfig.baseUrl) {
      this.showNotification("Self-service top-up is not configured.", "warning");
      return false;
    }
    if (!this.currentUser) {
      this.showNotification("Please sign in before creating a top-up order.", "error");
      return false;
    }
    if (this.isPlanOrderSettling()) {
      this.showNotification("Your package is being applied. Please wait before placing another order.", "warning");
      return false;
    }
    return true;
  }

  async createSelfRechargeOrder({ amount, amountInput, product, description, button }) {
    if (this.selfRechargeCreating || !this.currentUser) return;
    const payMethod = (
      document.querySelector('#selfRechargeForm [name="pay_method"]')?.value || "native"
    ).toLowerCase();
    const displayName = this.currentUser.alias || this.currentUser.name;
    const userLabel = `${displayName}${this.currentUser.id ? ` ${this.currentUser.id}` : ""}`;
    const payload = {
      user_id: this.currentUser.id,
      amount,
      amount_input: amountInput,
      pay_method: payMethod,
      ...(product && { product }),
      description,
      metadata: {
        source: "manage-self-recharge",
        requested_by: this.currentUser.email || this.currentUser.name,
        user_id: this.currentUser.id,
        user_label: userLabel,
      },
    };

    this.selfRechargeCreating = true;
    this.setLoadingState(button, true, "Generating...");
    const apiKey = this.currentApiKey;

    try {
      const data = await this.fetchXPayJson("/orders/create", {
        requestInit: {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(payload),
        },
        authorize: true,
        timeoutMs: XPAY_ORDER_CREATE_TIMEOUT_MS,
      });
      if (this.currentApiKey !== apiKey) return;
      this.displaySelfRechargeResult(data, payMethod);
      if (product) this.selfRechargeOrder.productType = product.kind;
      this.updateSelfRechargeStatus(data, { silent: true });
      this.showNotification("Top-up order created. Please complete the payment before it expires.", "success");
    } catch (error) {
      if (this.currentApiKey !== apiKey) return;
      const message =
        error?.code === "timeout"
          ? "Creating the order timed out. Please try again later; unpaid orders expire automatically and are never charged."
          : error?.message || "Failed to create the top-up order.";
      this.showNotification(message, "error");
    } finally {
      this.selfRechargeCreating = false;
      this.setLoadingState(button, false);
      this.syncRechargeAmount();
    }
  }

  displaySelfRechargeResult(order, payMethod) {
    this.clearSelfRechargeTimers();
    const subscriptionUpgrade = this.getNormalizedSubscriptionUpgradeSummary(
      order.subscription_upgrade,
    );

    this.selfRechargeOrder = {
      orderId: order.order_id,
      userId: order.tenant_user_id || this.currentUser?.id || null,
      outTradeNo: order.out_trade_no,
      amount: order.amount ? order.amount / 100 : order.credit_amount,
      creditAmount: order.credit_amount,
      status: order.pay_status || "",
      payStatus: order.pay_status || "",
      fulfillStatus: order.fulfill_status || "",
      payMethod: payMethod,
      codeUrl: order.code_url || null,
      h5Url: order.h5_url || null,
      expiresAt: order.expired_at ? new Date(order.expired_at) : null,
      groupBuy: this.getOrderGroupBuySummary(order),
      subscriptionUpgrade,
    };

    const detailsCard = document.getElementById("selfRechargeDetails");
    if (detailsCard) {
      detailsCard.style.display = "block";
    }

    const amountEl = document.getElementById("selfRechargeAmount");
    if (amountEl) {
      const payAmount = order.amount ? order.amount / 100 : order.credit_amount;
      amountEl.textContent = `${payAmount.toFixed(2)} CNY`;
    }

    const creditEl = document.getElementById("selfRechargeCredit");
    const creditLabelEl = document.getElementById("selfRechargeCreditLabel");
    const creditSummary = this.getSelfRechargeCreditSummary();
    if (creditEl) {
      if (creditLabelEl) creditLabelEl.textContent = creditSummary.label;
      creditEl.textContent = creditSummary.value;
    }

    const orderNoEl = document.getElementById("selfRechargeOutTradeNo");
    if (orderNoEl) {
      orderNoEl.textContent = order.out_trade_no;
    }

    const qrTarget = order.code_url || order.h5_url || "";
    this.renderSelfRechargeQRCode(qrTarget);
    this.focusRechargeQRCode();

    this.startSelfRechargePolling();
  }

  async renderSelfRechargeQRCode(target) {
    const container = document.getElementById("selfRechargeQRCode");
    if (!container) return;
    container.innerHTML = "";
    // Only the latest call may fill the container once the library has loaded.
    const renderSeq = (this.selfRechargeQRSeq = (this.selfRechargeQRSeq || 0) + 1);


    if (!target) {
      const placeholder = document.createElement("div");
      placeholder.className = "wallet-empty-qr";
      placeholder.innerHTML = `
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
          <rect x="5" y="5" width="14" height="14" rx="2"></rect>
          <path d="M9 9h6v6H9V9z"></path>
        </svg>
        <p>QR code unavailable, try refreshing.</p>
      `;
      container.appendChild(placeholder);
      this.updateSelfRechargePayLink("");
      return;
    }

    try {
      await this.loadLazyScript("qrcode");
      if (renderSeq !== this.selfRechargeQRSeq) return;
      container.className = "";

      const qrWrapper = document.createElement("div");
      qrWrapper.style.width = "256px";
      qrWrapper.style.height = "256px";
      container.appendChild(qrWrapper);

      new QRCode(qrWrapper, {
        text: target,
        width: 256,
        height: 256,
        colorDark: "#111827",
        colorLight: "#ffffff",
        correctLevel: QRCode.CorrectLevel.M,
      });

      const actionsEl = document.getElementById("selfRechargeQRActions");
      if (actionsEl) actionsEl.classList.remove("hidden");
      this.updateSelfRechargePayLink(target);
    } catch (error) {
      if (renderSeq !== this.selfRechargeQRSeq) return;
      console.error("QRCode generation error:", error);
      container.className = "wallet-empty-qr";
      const fallback = document.createElement("div");
      fallback.className = "text-sm text-gray-500 break-all p-4";
      fallback.textContent = target;
      container.appendChild(fallback);
      this.updateSelfRechargePayLink(target);
    }
  }

  updateSelfRechargePayLink(target) {
    const actionsEl = document.getElementById("selfRechargeQRActions");
    const linkEl = document.getElementById("selfRechargePayLink");
    const hintEl = document.getElementById("selfRechargePayHint");
    if (!actionsEl || !linkEl) return;

    const rawTarget = String(target || "").trim();
    if (!rawTarget) {
      linkEl.removeAttribute("href");
      linkEl.classList.remove("hidden");
      actionsEl.classList.add("hidden");
      return;
    }

    const normalized = this.normalizeHttpUrl(rawTarget);
    if (!normalized) {
      linkEl.removeAttribute("href");
      linkEl.classList.add("hidden");
      if (hintEl) {
        hintEl.textContent = "Scan the QR code to complete payment";
      }
      actionsEl.classList.remove("hidden");
      return;
    }

    linkEl.classList.remove("hidden");
    linkEl.href = normalized;
    linkEl.textContent = normalized.includes("checkout.stripe.com")
      ? "Open Stripe Checkout"
      : "Open payment link";
    if (hintEl) {
      hintEl.textContent = normalized.includes("checkout.stripe.com")
        ? "Scan the QR code or open Stripe Checkout"
        : "Scan the QR code or open the payment link";
    }
    actionsEl.classList.remove("hidden");
  }

  startSelfRechargePolling() {
    if (!this.selfRechargeOrder || !this.selfRechargeOrder.outTradeNo) return;
    let inFlight = false;
    const poll = async () => {
      if (inFlight) return;

      const order = this.selfRechargeOrder;
      const status = String(order?.payStatus || order?.status || "pending").toLowerCase();
      const expiresAt = order?.expiresAt ? new Date(order.expiresAt).getTime() : NaN;
      if (
        this.isSelfRechargeOrderFinalized() ||
        ["failed", "cancelled", "expired", "closed", "refunded"].includes(status)
      ) {
        this.clearSelfRechargeTimers();
        return;
      }
      if (status === "pending" && Number.isFinite(expiresAt) && expiresAt <= Date.now()) {
        this.updateSelfRechargeStatus({ pay_status: "expired" }, { silent: true });
        return;
      }

      inFlight = true;
      try {
        await this.querySelfRechargeStatus(false);
      } finally {
        inFlight = false;
      }
    };
    this.selfRechargeTimers.poll = setInterval(() => void poll(), 5000);
    void poll();
  }

  clearSelfRechargeTimers() {
    this.selfRechargeQuerySeq += 1;
    if (this.selfRechargeTimers.poll) {
      clearInterval(this.selfRechargeTimers.poll);
      this.selfRechargeTimers.poll = null;
    }
  }

  async querySelfRechargeStatus(showToast = false) {
    if (
      !this.xpayConfig.enabled ||
      !this.selfRechargeOrder ||
      !this.selfRechargeOrder.outTradeNo
    ) {
      return;
    }

    // Drop in-flight results once the order changes, timers are cleared, or the user logs out.
    const outTradeNo = this.selfRechargeOrder.outTradeNo;
    const apiKey = this.currentApiKey;
    const querySeq = ++this.selfRechargeQuerySeq;
    const isStale = () =>
      querySeq !== this.selfRechargeQuerySeq ||
      this.currentApiKey !== apiKey ||
      this.selfRechargeOrder?.outTradeNo !== outTradeNo;

    try {
      const data = await this.fetchXPayJson(
        `/orders/query?out_trade_no=${encodeURIComponent(outTradeNo)}`,
        { authorize: true },
      );
      if (isStale()) return;
      if (data?.out_trade_no && data.out_trade_no !== outTradeNo) return;
      this.updateSelfRechargeStatus(data, { silent: !showToast });
    } catch (error) {
      if (showToast && !isStale()) {
        this.showNotification(error.message || "Unable to query order status.", "error");
      }
    }
  }

  updateSelfRechargeStatus(order, options = {}) {
    if (!this.selfRechargeOrder) return;
    const { silent = false } = options;

    const previousFinalized = this.isSelfRechargeOrderFinalized();
    const previousStatus =
      this.selfRechargeOrder.payStatus || this.selfRechargeOrder.status || "pending";
    if (order.pay_status) {
      this.selfRechargeOrder.status = order.pay_status;
      this.selfRechargeOrder.payStatus = order.pay_status;
    }
    if (order.fulfill_status) {
      this.selfRechargeOrder.fulfillStatus = order.fulfill_status;
    }
    if (order.transaction_id) {
      this.selfRechargeOrder.transactionId = order.transaction_id;
    }
    if (order.paid_at) {
      this.selfRechargeOrder.paidAt = order.paid_at;
    }
    if (order.expired_at) {
      this.selfRechargeOrder.expiresAt = new Date(order.expired_at);
    }
    const userId = order.tenant_user_id;
    if (userId) {
      this.selfRechargeOrder.userId = userId;
    }
    if (typeof order.credit_amount === "number") {
      this.selfRechargeOrder.creditAmount = order.credit_amount;
    }
    const subscriptionUpgrade = this.getNormalizedSubscriptionUpgradeSummary(
      order.subscription_upgrade,
    );
    if (subscriptionUpgrade) {
      this.selfRechargeOrder.subscriptionUpgrade = subscriptionUpgrade;
    }
    const fulfillment = this.getOrderFulfillmentSummary(order);
    const groupBuy = this.applyGroupBuyProgressToOrder(this.getOrderGroupBuySummary(order));
    this.selfRechargeOrder.groupBuy = groupBuy;
    if (order.metadata && typeof order.metadata === "object") {
      const meta = order.metadata;
      this.selfRechargeOrder.productType =
        fulfillment.kind || this.selfRechargeOrder.productType;
      this.selfRechargeOrder.productCode =
        fulfillment.code || this.selfRechargeOrder.productCode;
      this.selfRechargeOrder.productName =
        fulfillment.name || this.selfRechargeOrder.productName;
      this.selfRechargeOrder.serviceStatus =
        typeof meta.service_status === "string"
          ? meta.service_status
          : this.selfRechargeOrder.serviceStatus;
    } else {
      this.selfRechargeOrder.productType =
        fulfillment.kind || this.selfRechargeOrder.productType;
      this.selfRechargeOrder.productCode =
        fulfillment.code || this.selfRechargeOrder.productCode;
      this.selfRechargeOrder.productName =
        fulfillment.name || this.selfRechargeOrder.productName;
    }
    if (typeof order.amount === "number") {
      this.selfRechargeOrder.amount = order.amount / 100;
    }

    const badgeEligible =
      ["direct_recharge", "subscription", "addon", "payg_card"].includes(
        String(fulfillment.kind || "").toLowerCase(),
      ) &&
      String(this.selfRechargeOrder.fulfillStatus || "").toLowerCase() === "succeeded" &&
      Number(this.selfRechargeOrder.amount) > 0;

    const status =
      this.selfRechargeOrder.payStatus || this.selfRechargeOrder.status || "pending";
    const finalized = this.isSelfRechargeOrderFinalized();
    const statusEl = document.getElementById("selfRechargeStatus");
    const creditEl = document.getElementById("selfRechargeCredit");
    const creditLabelEl = document.getElementById("selfRechargeCreditLabel");
    const creditSummary = this.getSelfRechargeCreditSummary();
    if (statusEl) {
      statusEl.className = "wallet-detail-value";
      const isRefundFailure = status === "failed" && !!this.selfRechargeOrder.paidAt;
      let text =
        this.selfRechargeOrder.productType === "service"
          ? this.selfRechargeOrder.productDeliveryType === "digital"
            ? "Awaiting email delivery"
            : "Pending"
          : "Awaiting payment";
      switch (status) {
        case "paid":
          if (
            this.selfRechargeOrder.groupBuy &&
            this.selfRechargeOrder.groupBuy.status !== "launched"
          ) {
            text = this.getGroupBuyStatusText(this.selfRechargeOrder.groupBuy);
            statusEl.classList.add("wallet-status-pending");
            break;
          }
          if (this.selfRechargeOrder.productType === "service") {
            switch (this.selfRechargeOrder.serviceStatus) {
              case "completed":
                text =
                  this.selfRechargeOrder.productDeliveryType === "digital"
                    ? "Email sent"
                    : "Completed";
                break;
              case "cancelled":
                text = "Cancelled";
                break;
              default:
                text =
                  this.selfRechargeOrder.productDeliveryType === "digital"
                    ? "Awaiting email delivery"
                    : "Pending";
            }
          } else if (!finalized) {
            text =
              this.selfRechargeOrder.fulfillStatus === "failed"
                ? "Benefit sync failed"
                : "Paid, syncing benefits";
            statusEl.classList.add(
              this.selfRechargeOrder.fulfillStatus === "failed"
                ? "wallet-status-failed"
                : "wallet-status-pending",
            );
            break;
          } else {
            text = "Payment successful";
          }
          statusEl.classList.add("wallet-status-success");
          break;
        case "failed":
          text = isRefundFailure ? "Refund failed" : "Payment failed";
          statusEl.classList.add("wallet-status-failed");
          break;
        case "cancelled":
          text = "Cancelled";
          statusEl.classList.add("wallet-status-failed");
          break;
        case "expired":
          text = "Expired";
          statusEl.classList.add("wallet-status-failed");
          break;
        case "closed":
          text = "Closed";
          statusEl.classList.add("wallet-status-failed");
          break;
        case "refunding":
          text = "Refund in progress";
          statusEl.classList.add("wallet-status-pending");
          break;
        case "partial_refunded":
          text = "Partially refunded";
          statusEl.classList.add("wallet-status-refunded");
          break;
        case "refunded":
          text = "Refunded";
          statusEl.classList.add("wallet-status-refunded");
          break;
        default:
          statusEl.classList.add("wallet-status-pending");
      }
      statusEl.textContent = text;
    }
    if (creditEl) {
      if (creditLabelEl) creditLabelEl.textContent = creditSummary.label;
      creditEl.textContent = creditSummary.value;
    }

    if (status === "paid" && !finalized && previousStatus !== "paid" && !silent) {
      this.showNotification(
        this.selfRechargeOrder.groupBuy
          ? this.getGroupBuyStatusText(this.selfRechargeOrder.groupBuy)
          : "Payment received. Benefits are syncing.",
        "info",
      );
    }

    if (finalized && !previousFinalized) {
      this.clearSelfRechargeTimers();
      if (!silent) {
        if (this.selfRechargeOrder.productType === "service") {
          this.showNotification(
            this.selfRechargeOrder.productDeliveryType === "digital"
              ? "Payment received. Delivery will be sent by email."
              : "Payment received. We will contact you soon.",
            "success",
          );
        } else if (this.selfRechargeOrder.subscriptionUpgrade) {
          this.showNotification("Upgrade completed. Benefits refreshed automatically.", "success");
        } else if (this.selfRechargeOrder.productType === "subscription") {
          this.showNotification("Package applied. Balance refreshed automatically.", "success");
        } else {
          this.showNotification("Payment received. Balance refreshed automatically.", "success");
        }
      }
      if (this.selfRechargeOrder.productType !== "service") {
        const userSnapshot = this.syncCurrentUserFromOrder(order);
        void this.refreshCreditBalanceSnapshots();
        if (this.selfRechargeOrder.productType === "subscription") void this.loadWalletPlans();
        if (!userSnapshot.roleAvailable || !userSnapshot.balanceAvailable) {
          void this.refreshUserBalance({ force: true });
        }
      }
      document.dispatchEvent(
        new CustomEvent("xai:badge-refresh", {
          detail: {
            reason: "fulfillment",
            badgeEligible,
            productKind: fulfillment.kind,
          },
        }),
      );
    }

    if (status === "refunding" && previousStatus !== "refunding" && !silent) {
      this.showNotification("Refund request submitted and is being processed.", "info");
    }

    if (status === "partial_refunded" && previousStatus !== "partial_refunded") {
      document.dispatchEvent(
        new CustomEvent("xai:badge-refresh", {
          detail: { reason: "refund" },
        }),
      );
    }

    if (status === "refunded" && previousStatus !== "refunded") {
      this.clearSelfRechargeTimers();
      if (!silent) {
        this.showNotification(
          this.selfRechargeOrder.productType === "service"
            ? "Order refunded."
            : "Order refunded. Credits have been reclaimed.",
          "info",
        );
      }
      if (this.selfRechargeOrder.productType !== "service") {
        void this.refreshCreditBalanceSnapshots();
        void this.refreshUserBalance({ force: true });
      }
      document.dispatchEvent(
        new CustomEvent("xai:badge-refresh", {
          detail: { reason: "refund" },
        }),
      );
    }

    if (["failed", "cancelled", "expired", "closed"].includes(status)) {
      this.clearSelfRechargeTimers();
      if (previousStatus === "pending" && !silent) {
        this.showNotification("Order not completed. Please generate a new QR code.", "warning");
      }
    }

    if (this.selfRechargeOrder.outTradeNo && status !== "pending") {
      this.saveRechargeHistory(this.selfRechargeOrder);
    }
  }

  saveRechargeHistory(order) {
    try {
      const history = this.getRechargeHistory();
      const identity = order.outTradeNo || order.orderId;
      const existingIndex = history.findIndex(
        (item) => (item.outTradeNo || item.orderId) === identity,
      );
      const existing = existingIndex >= 0 ? history[existingIndex] : null;
      const subscriptionUpgrade = this.getNormalizedSubscriptionUpgradeSummary(
        order.subscriptionUpgrade || null,
      );
      const hasGroupBuyField = Object.prototype.hasOwnProperty.call(order, "groupBuy");
      const historyItem = {
        orderId: order.orderId,
        userId: order.userId || existing?.userId || this.currentUser?.id || null,
        outTradeNo: order.outTradeNo,
        amount: order.amount,
        creditAmount: order.creditAmount,
        status: order.status || "paid",
        productType: order.productType || existing?.productType || "",
        productCode: order.productCode || existing?.productCode || "",
        productName: order.productName || existing?.productName || "",
        productDeliveryType:
          order.productDeliveryType || existing?.productDeliveryType || "",
        subscriptionUpgrade: subscriptionUpgrade || existing?.subscriptionUpgrade || null,
        groupBuy: hasGroupBuyField ? order.groupBuy : existing?.groupBuy || null,
        contactType: order.contactType || existing?.contactType || "",
        contactValue: order.contactValue || existing?.contactValue || "",
        serviceStatus: order.serviceStatus || existing?.serviceStatus || "",
        createdAt: existing?.createdAt || new Date().toISOString(),
        paidAt: order.paidAt || existing?.paidAt || new Date().toISOString(),
        updatedAt: new Date().toISOString(),
      };

      if (existingIndex >= 0) {
        history.splice(existingIndex, 1);
      }
      history.unshift(historyItem);

      const limitedHistory = history.slice(0, RECHARGE_HISTORY_DISPLAY_LIMIT);
      this.persistRechargeHistory(limitedHistory);
      this.displayRechargeHistory(limitedHistory);
    } catch (e) {
      console.error("Failed to save recharge history:", e);
    }
  }

  getRechargeHistory() {
    return this.getRechargeHistoryStore().items;
  }

  shouldShowRechargeHistoryItem(item) {
    const status = String(item?.status || "").toLowerCase();
    return !!status && status !== "pending";
  }

  getOrderFulfillmentSummary(order) {
    const fulfillment =
      order && order.product_snapshot && typeof order.product_snapshot === "object"
        ? order.product_snapshot
        : null;
    return {
      kind:
        fulfillment && typeof fulfillment.kind === "string"
          ? fulfillment.kind
          : "",
      code:
        fulfillment && typeof fulfillment.code === "string"
          ? fulfillment.code
          : "",
      name:
        fulfillment && typeof fulfillment.name === "string"
          ? fulfillment.name
          : "",
      price:
        fulfillment && typeof fulfillment.price_fen === "number"
          ? fulfillment.price_fen / 100
          : 0,
      tierRank:
        fulfillment && typeof fulfillment.tier_rank === "number"
          ? fulfillment.tier_rank
          : 0,
      policyProfile:
        fulfillment && typeof fulfillment.policy_profile === "string"
          ? fulfillment.policy_profile
          : "",
      creditAmount:
        fulfillment && typeof fulfillment.credit_amount === "number"
          ? fulfillment.credit_amount
          : 0,
      durationDays:
        fulfillment && typeof fulfillment.duration_days === "number"
          ? fulfillment.duration_days
          : 0,
      deliveryType:
        fulfillment && typeof fulfillment.delivery_type === "string"
          ? fulfillment.delivery_type
          : "",
      unitCount:
        fulfillment && typeof fulfillment.unit_count === "number"
          ? fulfillment.unit_count
          : 0,
    };
  }

  getOrderGroupBuySummary(order) {
    const meta = order && order.metadata && typeof order.metadata === "object"
      ? order.metadata.group_buy
      : null;
    if (!meta || typeof meta !== "object") return null;
    const targetCount = Number(meta.target_count ?? 0);
    const paidCount = Number(meta.paid_count ?? 0);
    return {
      status: String(meta.status || ""),
      groupId: Number(meta.group_id ?? 0),
      productKind: String(meta.product_kind ?? ""),
      productCode: String(meta.product_code ?? ""),
      targetCount,
      paidCount,
      totalPriceFen: Number(meta.total_price_fen ?? 0),
      perMemberPriceFen: Number(meta.per_member_price_fen ?? 0),
      totalCreditAmount: Number(meta.total_credit_amount ?? 0),
      perMemberCreditAmount: Number(
        meta.per_member_credit_amount ?? 0,
      ),
      leaderUserId: meta.leader_user_id ?? null,
      groupLevel: meta.group_level ?? null,
      gear: meta.gear ?? 0,
    };
  }

  getGroupBuyStatusText(groupBuy) {
    if (!groupBuy) return "";
    if (groupBuy.status === "formed_pending_resource") {
      return "Group formed, waiting for admin launch";
    }
    if (groupBuy.status === "launched") {
      return "Group launched";
    }
    if (groupBuy.status === "expired") {
      return "Group expired, refundable";
    }
    if (groupBuy.status === "pending_payment") {
      return "Awaiting payment";
    }
    const paid = Number.isFinite(groupBuy.paidCount) ? groupBuy.paidCount : 0;
    const target = Number.isFinite(groupBuy.targetCount) ? groupBuy.targetCount : 0;
    return target > 0 ? `Waiting for group ${paid}/${target}` : "Waiting for group";
  }

  mapOrderToRechargeHistoryItem(order, progressList = this.groupBuyProgress) {
    const fulfillment = this.getOrderFulfillmentSummary(order);
    const groupBuy = this.applyGroupBuyProgressToOrder(
      this.getOrderGroupBuySummary(order),
      progressList,
    );
    const subscriptionUpgrade = this.getNormalizedSubscriptionUpgradeSummary(
      order.subscription_upgrade,
    );
    return {
      orderId: order.id,
      userId: order.tenant_user_id || null,
      outTradeNo: order.out_trade_no,
      amount: typeof order.amount === "number" ? order.amount / 100 : 0,
      creditAmount:
        typeof order.credit_amount === "number" ? order.credit_amount : null,
      status: order.pay_status || "pending",
      productType: fulfillment.kind || "",
      productCode: fulfillment.code || "",
      productName: fulfillment.name || "",
      productDeliveryType: fulfillment.deliveryType || "",
      planPrice: fulfillment.price || 0,
      planTierRank: fulfillment.tierRank || 0,
      policyProfile: fulfillment.policyProfile || "",
      planCreditAmount: fulfillment.creditAmount || 0,
      planDurationDays: fulfillment.durationDays || 0,
      groupBuy,
      subscriptionUpgrade,
      serviceStatus:
        order.metadata && typeof order.metadata.service_status === "string"
          ? order.metadata.service_status
          : "",
      createdAt: order.created_at,
      paidAt: order.paid_at || null,
      updatedAt: order.updated_at || order.created_at,
      invoice: null,
    };
  }

  async fetchInvoiceRequestsFromApi() {
    try {
      const data = await this.fetchXPayJson("/invoices/list?limit=200", {
        authorize: true,
      });
      const invoices = Array.isArray(data?.invoices) ? data.invoices : [];
      this.invoiceApiAvailable = true;
      this.invoiceRequests = invoices;
      return invoices;
    } catch (error) {
      console.error("Failed to load invoice requests:", error);
      if (error?.status === 404 || error?.status === 405) {
        this.invoiceApiAvailable = false;
        this.invoiceRequests = [];
        return [];
      }
      return this.invoiceRequests || [];
    }
  }

  mergeInvoiceRequestsIntoHistory(history = [], invoices = []) {
    const byOrderId = new Map();
    const byTradeNo = new Map();
    invoices.forEach((invoice) => {
      if (!invoice || typeof invoice !== "object") return;
      if (invoice.order_id !== undefined && invoice.order_id !== null) {
        byOrderId.set(String(invoice.order_id), invoice);
      }
      if (invoice.out_trade_no) {
        byTradeNo.set(String(invoice.out_trade_no), invoice);
      }
    });
    return history.map((item) => {
      const invoice =
        byOrderId.get(String(item.orderId || "")) ||
        byTradeNo.get(String(item.outTradeNo || ""));
      return invoice ? { ...item, invoice } : item;
    });
  }

  async fetchRechargeHistoryFromApi() {
    const [response, progressList, invoices] = await Promise.all([
      fetch(`${this.xpayConfig.baseUrl}/orders/list?limit=${RECHARGE_HISTORY_REMOTE_LIMIT}`, {
        headers: { Authorization: `Bearer ${this.currentApiKey}` },
      }),
      this.fetchGroupBuyProgress(),
      this.fetchInvoiceRequestsFromApi(),
    ]);
    if (!response.ok) {
      throw new Error(`Failed to load orders (${response.status})`);
    }

    const data = await response.json();
    if (!Array.isArray(data.orders)) {
      return [];
    }

    const history = data.orders
      .map((order) => this.mapOrderToRechargeHistoryItem(order, progressList))
      .filter((item) => this.shouldShowRechargeHistoryItem(item))
      .sort((a, b) => {
        const ta = new Date(a.paidAt || a.updatedAt || a.createdAt).getTime();
        const tb = new Date(b.paidAt || b.updatedAt || b.createdAt).getTime();
        return tb - ta;
      })
      .slice(0, RECHARGE_HISTORY_DISPLAY_LIMIT);
    return this.mergeInvoiceRequestsIntoHistory(history, invoices);
  }

  findRechargeHistoryOrder(orderKey) {
    const key = String(orderKey || "");
    if (!key) return null;
    return (
      this.getRechargeHistory().find(
        (item) =>
          String(item.orderId || "") === key ||
          String(item.outTradeNo || "") === key,
      ) || null
    );
  }

  isInvoiceableOrder(item) {
    if (!item || item.productType === "service") return false;
    return String(item.status || "").toLowerCase() === "paid";
  }

  getInvoiceStatusLabel(status) {
    switch (String(status || "").toLowerCase()) {
      case "pending":
        return "Pending";
      case "completed":
        return "Ready";
      default:
        return "-";
    }
  }

  renderInvoiceHtml(item) {
    if (!this.xpayConfig.enabled || !this.invoiceApiAvailable) return "";
    const invoice = item.invoice || null;
    const orderKey = this.escapeHtml(String(item.orderId || item.outTradeNo || ""));
    if (invoice?.status === "completed") {
      const invoiceUrl = this.normalizeHttpUrl(invoice.invoice_url);
      return invoiceUrl
        ? `
        <div class="wallet-history-field">
          <span class="wallet-history-label">Invoice</span>
          <a class="wallet-history-value wallet-status-success" href="${this.escapeHtml(invoiceUrl)}" target="_blank" rel="noopener noreferrer">Download invoice (save promptly)</a>
        </div>`
        : `
        <div class="wallet-history-field">
          <span class="wallet-history-label">Invoice</span>
          <span class="wallet-history-value wallet-status-success">Ready</span>
        </div>`;
    }
    if (invoice?.status === "pending") {
      return `
        <div class="wallet-history-field">
          <span class="wallet-history-label">Invoice</span>
          <span class="wallet-history-value wallet-status-pending">${this.getInvoiceStatusLabel(invoice.status)}</span>
          <button class="btn-outline" type="button" data-invoice-action="edit" data-invoice-order="${orderKey}">Edit Invoice</button>
        </div>`;
    }
    if (!this.isInvoiceableOrder(item)) {
      return "";
    }
    return `
      <div class="wallet-history-field">
        <span class="wallet-history-label">Invoice</span>
        <button class="btn-outline" type="button" data-invoice-action="request" data-invoice-order="${orderKey}">Request Invoice</button>
      </div>`;
  }

  getInvoiceInitialInfo(order) {
    const invoiceInfo = order?.invoice?.invoice_info || {};
    if (this.invoiceInfoHasValue(invoiceInfo)) {
      return this.normalizeInvoiceInfo(invoiceInfo);
    }
    const profile = this.getSelfProfileSnapshot();
    const info = this.normalizeInvoiceInfo(profile.invoiceInfo || {});
    if (!info.email) {
      info.email = profile.billingEmail || profile.email || "";
    }
    return info;
  }

  async ensureInvoiceProfileLoadedForOrder(order) {
    const invoiceInfo = order?.invoice?.invoice_info || {};
    if (this.invoiceInfoHasValue(invoiceInfo)) return;
    if (this.selfProfileInfo || !this.currentApiKey || !this.currentUser) return;
    await this.loadSelfProfileInfo();
  }

  openInvoiceRequestModal(order) {
    if (!this.currentApiKey || !this.xpayConfig.enabled || !this.invoiceApiAvailable) {
      this.showNotification("Self-service invoicing is not enabled", "warning");
      return;
    }
    if (!this.isInvoiceableOrder(order) && order?.invoice?.status !== "pending") {
      this.showNotification("This order cannot request an invoice", "warning");
      return;
    }

    const returnFocus = document.activeElement;
    const modal = document.createElement("div");
    modal.className = "modal";
    modal.setAttribute("role", "dialog");
    modal.setAttribute("aria-modal", "true");
    modal.setAttribute("aria-labelledby", "invoice-request-modal-title");
    const title = order?.invoice?.status === "pending" ? "Edit Invoice Request" : "Request Invoice";
    const info = this.getInvoiceInitialInfo(order);
    modal.innerHTML = `
      <div class="modal-content subuser-credit-modal-content">
        <div class="modal-header">
          <h3 id="invoice-request-modal-title" class="modal-title">${title}</h3>
          <button class="modal-close" type="button" data-invoice-close aria-label="Close">
            <svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true">
              <path d="M18 6L6 18M6 6l12 12" stroke="currentColor" stroke-width="2" stroke-linecap="round"/>
            </svg>
          </button>
        </div>
        <form class="modal-body form-vertical" data-invoice-form>
          <div class="form-hint">Order ${this.escapeHtml(order.outTradeNo || order.orderId)} · Amount ¥${this.escapeHtml(String(order.amount?.toFixed ? order.amount.toFixed(2) : order.amount || "0.00"))}</div>
          <div class="form-grid">
            <div class="form-group">
              <label class="form-label">Invoice Type</label>
              <select name="invoiceType" class="form-input">
                <option value="general">General VAT invoice</option>
                <option value="special">Special VAT invoice</option>
              </select>
            </div>
            <div class="form-group">
              <label class="form-label">Invoice Email</label>
              <input name="invoiceEmail" type="text" class="form-input" placeholder="Used for invoice download reminders; separate multiple emails with commas" />
            </div>
            <div class="form-group">
              <label class="form-label">Company Name</label>
              <input name="invoiceCompanyName" type="text" class="form-input" placeholder="Invoice title" />
            </div>
            <div class="form-group">
              <label class="form-label">Tax ID</label>
              <input name="invoiceTaxNo" type="text" class="form-input" placeholder="Unified social credit code" />
            </div>
            <div class="form-group invoice-special-field hidden">
              <label class="form-label">Registered Address</label>
              <input name="invoiceRegisteredAddress" type="text" class="form-input" placeholder="Required for special VAT invoices" />
            </div>
            <div class="form-group invoice-special-field hidden">
              <label class="form-label">Registered Phone</label>
              <input name="invoiceRegisteredPhone" type="text" class="form-input" placeholder="Required for special VAT invoices" />
            </div>
            <div class="form-group invoice-special-field hidden">
              <label class="form-label">Bank Name</label>
              <input name="invoiceBankName" type="text" class="form-input" placeholder="Required for special VAT invoices" />
            </div>
            <div class="form-group invoice-special-field hidden">
              <label class="form-label">Bank Account</label>
              <input name="invoiceBankAccount" type="text" class="form-input" placeholder="Required for special VAT invoices" />
            </div>
          </div>
          <div class="modal-actions">
            <button type="button" class="btn-outline" data-invoice-close>Cancel</button>
            <button type="submit" class="btn-primary">Submit Invoice</button>
          </div>
        </form>
      </div>
    `;
    document.body.appendChild(modal);

    const form = modal.querySelector("[data-invoice-form]");
    const submitButton = form.querySelector('button[type="submit"]');
    this.populateInvoiceFields(form, info);

    let closed = false;
    const cleanup = () => {
      if (closed) return;
      closed = true;
      document.removeEventListener("keydown", onKeydown);
      modal.remove();
      if (returnFocus?.isConnected && typeof returnFocus.focus === "function") {
        returnFocus.focus();
      }
    };
    const onKeydown = (event) => {
      this.trapDialogFocus(event, modal);
      if (event.key === "Escape") {
        event.preventDefault();
        cleanup();
      }
    };
    modal.addEventListener("click", (event) => {
      if (event.target === modal || event.target.closest("[data-invoice-close]")) {
        cleanup();
      }
    });
    form.querySelector('[name="invoiceType"]').addEventListener("change", () =>
      this.syncInvoiceSpecialFields(form),
    );
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      const invoiceInfo = this.buildInvoiceInfoFromFormData(new FormData(form));
      if (!this.validateInvoiceInfo(invoiceInfo, { allowEmpty: false })) return;
      await this.submitInvoiceRequest(order, invoiceInfo, submitButton, cleanup);
    });
    document.addEventListener("keydown", onKeydown);
    requestAnimationFrame(() => {
      if (modal.isConnected) {
        form.querySelector('[name="invoiceCompanyName"]')?.focus();
      }
    });
  }

  async submitInvoiceRequest(order, invoiceInfo, button, cleanup) {
    this.setLoadingState(button, true, "Submitting...");
    try {
      await this.fetchXPayJson("/invoices/request", {
        authorize: true,
        requestInit: {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            order_id: Number(order.orderId) || undefined,
            out_trade_no: order.outTradeNo || undefined,
            invoice_info: invoiceInfo,
          }),
        },
      });
      cleanup();
      this.walletHistoryLoadedAt = 0;
      await this.renderRechargeHistory({ force: true });
      this.showNotification("Invoice request submitted", "success");
    } catch (error) {
      this.showNotification(error.message || "Failed to submit invoice request", "error");
    } finally {
      this.setLoadingState(button, false);
    }
  }

  displayRechargeHistory(history = []) {
    const rechargeContainer = document.getElementById("rechargeHistoryContent");
    if (!rechargeContainer) return;

    const visibleHistory = history.filter((item) => {
      const normalizedStatus =
        typeof item.status === "string" ? item.status.toLowerCase() : "pending";
      return normalizedStatus !== "pending";
    });

    if (visibleHistory.length === 0) {
      rechargeContainer.innerHTML = `
        <div class="wallet-empty-state">
          <p>No recharge records</p>
        </div>
      `;
      return;
    }

    const rechargeItems = visibleHistory.filter((item) => item.productType !== "service");

    const renderItem = (item) => {
      const date = new Date(item.paidAt || item.updatedAt || item.createdAt);
      const dateStr = date.toLocaleDateString('en-US', { year: 'numeric', month: '2-digit', day: '2-digit' });
      const timeStr = date.toLocaleTimeString('en-US', { hour: '2-digit', minute: '2-digit' });

      let statusText = "Paid";
      let statusClass = "wallet-status-success";
      const isRefundFailure = item.status === "failed" && !!item.paidAt;

      if (item.status === "pending") {
        statusText = "Pending";
        statusClass = "wallet-status-pending";
      } else if (item.status === "refunding") {
        statusText = "Refunding";
        statusClass = "wallet-status-pending";
      } else if (item.status === "partial_refunded") {
        statusText = "Partially refunded";
        statusClass = "wallet-status-refunded";
      } else if (item.status === "refunded") {
        statusText = "Refunded";
        statusClass = "wallet-status-refunded";
      } else if (["failed", "cancelled", "expired", "closed"].includes(item.status)) {
        statusText = item.status === "failed"
          ? (isRefundFailure ? "Refund failed" : "Payment failed")
          : item.status === "cancelled"
            ? "Cancelled"
            : item.status === "closed"
              ? "Closed"
              : "Expired";
        statusClass = "wallet-status-failed";
      } else if (item.status === "paid" && item.groupBuy && item.groupBuy.status !== "launched") {
        statusText = this.getGroupBuyStatusText(item.groupBuy);
        statusClass = "wallet-status-pending";
      }

      const productLabel =
        item.subscriptionUpgrade
          ? "Upgrade"
          : item.productType === "subscription"
          ? "Plan"
          : item.productType === "addon"
          ? "Extra Usage"
          : item.productType === "payg_card"
          ? "PAYG Card"
          : "Product";
      const productHtml = item.productName
        ? `
          <div class="wallet-history-field">
            <span class="wallet-history-label">${productLabel}</span>
            <span class="wallet-history-value">${this.escapeHtml(item.productName)}${
              item.subscriptionUpgrade?.sourcePlanName
                ? ` (from ${this.escapeHtml(item.subscriptionUpgrade.sourcePlanName)})`
                : ""
            }</span>
          </div>`
        : "";
      const userHtml = item.userId
        ? `
          <div class="wallet-history-field">
            <span class="wallet-history-label">User ID</span>
            <span class="wallet-history-value">#${this.escapeHtml(String(item.userId))}</span>
          </div>`
        : "";

      const creditSummary = this.getRechargeHistoryCreditSummary(item);
      const creditHtml = creditSummary
        ? `
          <div class="wallet-history-field">
            <span class="wallet-history-label">${creditSummary.label}</span>
            <span class="wallet-history-value amount">${creditSummary.value}</span>
          </div>`
        : "";

      return `
        <div class="wallet-history-item">
          <div class="wallet-history-field">
            <span class="wallet-history-label">Order</span>
            <span class="wallet-history-value">${this.escapeHtml(String(item.outTradeNo || item.orderId || "-"))}</span>
          </div>
          <div class="wallet-history-field">
            <span class="wallet-history-label">Payment</span>
            <span class="wallet-history-value amount">¥${item.amount.toFixed(2)}</span>
          </div>
          ${userHtml}
          ${productHtml}
          ${creditHtml}
          ${this.renderInvoiceHtml(item)}
          <div class="wallet-history-field">
            <span class="wallet-history-label">Status</span>
            <span class="wallet-history-value ${statusClass}">${statusText}</span>
          </div>
          <div class="wallet-history-field">
            <span class="wallet-history-label">Time</span>
            <span class="wallet-history-value">${dateStr}</span>
            <span class="wallet-history-time">${timeStr}</span>
          </div>
        </div>
      `;
    };

    rechargeContainer.innerHTML = rechargeItems.length
      ? `<div class="wallet-history-items">${rechargeItems.map((item) => renderItem(item)).join("")}</div>`
      : `
        <div class="wallet-empty-state">
          <p>No recharge records</p>
        </div>
      `;
  }

  async renderRechargeHistory({ force = false } = {}) {
    const rechargeContainer = document.getElementById("rechargeHistoryContent");
    if (!rechargeContainer) return [];

    const userKey = this.getCurrentUserCacheKey();
    const historyStore = this.getRechargeHistoryStore();
    const cachedHistory = Array.isArray(historyStore.items) ? historyStore.items : [];
    const hasCachedSnapshot = historyStore.updatedAt > 0 || cachedHistory.length > 0;

    if (hasCachedSnapshot) {
      this.displayRechargeHistory(cachedHistory);
    }

    const canLoadRemote = !!(
      userKey &&
      this.xpayConfig.enabled &&
      this.currentApiKey &&
      this.xpayConfig.baseUrl
    );

    if (!canLoadRemote) {
      if (!hasCachedSnapshot) {
        this.displayRechargeHistory([]);
      }
      return cachedHistory;
    }

    if (!force && this.isRechargeHistoryCacheFresh(userKey)) {
      if (!hasCachedSnapshot) {
        this.displayRechargeHistory(cachedHistory);
      }
      return cachedHistory;
    }

    if (this.walletHistoryPromise) {
      return this.walletHistoryPromise;
    }

    const requestedUserKey = userKey;
    const loadPromise = this.fetchRechargeHistoryFromApi()
      .then((history) => {
        if (requestedUserKey !== this.getCurrentUserCacheKey()) {
          return history;
        }

        this.persistRechargeHistory(history, Date.now());
        this.displayRechargeHistory(history);
        return history;
      })
      .catch((e) => {
        console.error(
          "Failed to load orders from API, falling back to local storage",
          e,
        );
        if (!hasCachedSnapshot) {
          this.displayRechargeHistory([]);
        }
        return cachedHistory;
      })
      .finally(() => {
        if (this.walletHistoryPromise === loadPromise) {
          this.walletHistoryPromise = null;
        }
      });

    this.walletHistoryPromise = loadPromise;
    return loadPromise;
  }

  resetSelfRecharge(clearUI = false) {
    this.selfRechargeOrder = null;
    // A QR code still waiting for its library belongs to the order dropped here.
    this.selfRechargeQRSeq = (this.selfRechargeQRSeq || 0) + 1;
    this.clearSelfRechargeTimers();
    clearTimeout(this.selfRechargeSubmitTimer);
    this.selfRechargeSubmitTimer = null;
    if (!clearUI) return;

    const detailsCard = document.getElementById("selfRechargeDetails");
    if (detailsCard) {
      detailsCard.style.display = "none";
    }

    const qrContainer = document.getElementById("selfRechargeQRCode");
    if (qrContainer) {
      qrContainer.className = "wallet-empty-qr";
      qrContainer.innerHTML = `
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
          <rect x="5" y="5" width="14" height="14" rx="2"></rect>
          <path d="M9 9h6v6H9V9z"></path>
        </svg>
        <p>The generated QR code will be displayed here</p>
      `;
    }

    const actionsEl = document.getElementById("selfRechargeQRActions");
    if (actionsEl) {
      actionsEl.classList.add("hidden");
    }
    const payLinkEl = document.getElementById("selfRechargePayLink");
    if (payLinkEl) {
      payLinkEl.removeAttribute("href");
    }

    const statusEl = document.getElementById("selfRechargeStatus");
    if (statusEl) {
      statusEl.textContent = "Awaiting Payment";
      statusEl.className = "wallet-detail-value wallet-status-pending";
    }

    this.syncRechargeAmount();
  }

  getStoredApiKey() {
    return (
      sessionStorage.getItem("xai-api-key") ||
      localStorage.getItem("xai-api-key")
    );
  }

  setStoredApiKey(apiKey) {
    sessionStorage.setItem("xai-api-key", apiKey);
    localStorage.setItem("xai-api-key", apiKey);
  }

  getLogoutStorageKeys() {
    return [
      "xai-api-key",
      "xai-user-cache",
      QUERY_HISTORY_STORAGE_KEY,
      "xai-news-cache",
      "xai-news-cache-time",
      "xai-news-dismissed-date",
      LEGACY_RECHARGE_HISTORY_KEY,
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
      this.clearStorageKeysByPrefix(storage, RECHARGE_HISTORY_KEY_PREFIX);
    });
  }

  resetLoginForm() {
    const loginForm = document.getElementById("loginForm");
    if (loginForm) {
      loginForm.reset();
    }
  }

  async validateApiKey(apiKey) {
    try {
      const response = await fetch(`${this.BASE_URL}/dashboard/status`, {
        headers: { Authorization: `Bearer ${apiKey}` },
        cache: "no-store",
      });
      if (response.ok) {
        const data = await response.json();
        this.currentApiKey = apiKey;
        const statusLoadedAt = Date.now();
        this.applyCurrentUser(this.buildCurrentUserFromStatus(data), {
          balanceFreshAt: statusLoadedAt,
        });
        this.currentUserStatusLoadedAt = statusLoadedAt;
        this.notifyUserRefreshed("dashboard/status");
        return true;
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
    if (!this.isValidXaiApiKey(apiKey)) {
      this.showNotification("XAI API Key format is incorrect", "error");
      return;
    }
    this.setLoadingState(submitButton, true, "Verifying...");
    try {
      const isValid = await this.validateApiKey(apiKey);
      if (isValid) {
        this.setStoredApiKey(apiKey);
        this.showMainApp();
        this.autoActions();
      } else {
        throw new Error("XAI API Key is invalid or expired");
      }
    } catch (error) {
      this.showNotification(error.message || "Login failed", "error");
    } finally {
      this.setLoadingState(submitButton, false);
    }
  }

  handleLogout({ notice = "" } = {}) {
    document.dispatchEvent(new CustomEvent("xai:logout"));
    if (this.insightCharts) {
      this.insightCharts.destroyCharts();
      this.insightCharts = null;
    }

    // Invalidate in-flight requests first so late responses cannot write cleared data back before the reload.
    this.billingQueryRequestSeq += 1;
    this.currentUserStatusRequestSeq += 1;
    this.clearSelfRechargeTimers();
    clearTimeout(this.selfRechargeSubmitTimer);
    this.currentApiKey = null;
    this.currentUser = null;
    this.invalidateCreditBalanceSnapshots();
    this.clearLogoutStorage();
    if (notice) {
      try {
        sessionStorage.setItem(LOGOUT_NOTICE_STORAGE_KEY, notice);
      } catch {}
    }
    window.location.reload();
  }

  showPendingLogoutNotice() {
    let notice = "";
    try {
      notice = sessionStorage.getItem(LOGOUT_NOTICE_STORAGE_KEY) || "";
      sessionStorage.removeItem(LOGOUT_NOTICE_STORAGE_KEY);
    } catch {}
    if (notice) this.showNotification(notice, "warning");
  }

  showLoginPage() {
    document.getElementById("loginPage").classList.remove("hidden");
    document.getElementById("mainApp").classList.add("hidden");
    document.getElementById("loginKey").focus();
  }

  showMainApp() {
    document.getElementById("loginPage").classList.add("hidden");
    document.getElementById("mainApp").classList.remove("hidden");
    this.updateApiDocLinks();
    this.updateAllApiExamples();
    document.dispatchEvent(new CustomEvent("xai:authenticated"));
  }

  updateUserInfo() {
    const userInfoElement = document.getElementById("userInfo");
    if (!userInfoElement) return;
    if (this.currentUser) {
      const displayName = String(
        this.currentUser.alias || this.currentUser.name || "",
      );
      const userId =
        this.currentUser.id !== undefined && this.currentUser.id !== null
          ? String(this.currentUser.id).trim()
          : "";
      userInfoElement.innerHTML = `
					<div class="user-info-card">
				        ${this.currentUser.manage ? `<span class="${this.currentUser.name === "root" ? "root-badge" : "manage-badge"}">M</span>` : ""}
					<div class="user-info-content">
					<div class="user-name-row">
					${userId ? `<span class="user-id-text">${this.escapeHtml(userId)}</span>` : ""}
					<div class="user-name">${this.escapeHtml(displayName)}</div>
					</div>
					<div class="user-balance">${this.formatNumber(this.currentUser.balance, "currency")}</div>
					</div>
					</div>
					`;

      this.setupConfigLink();
      this.updateManageAccess();
    }
  }

  getSelfProfileSnapshot() {
    const profile = this.selfProfileInfo || {};
    return {
      id: this.currentUser?.id ?? profile.id ?? "",
      alias: profile.alias ?? this.currentUser?.alias ?? "",
      email: profile.email ?? this.currentUser?.email ?? "",
      billingEmail:
        profile.billing_email ??
        profile.BillingEmail ??
        profile.billingEmail ??
        this.currentUser?.billingEmail ??
        "",
      invoiceInfo: this.normalizeInvoiceInfo(
        profile.invoice_info ||
          profile.InvoiceInfo ||
          profile.invoiceInfo ||
          this.currentUser?.invoiceInfo ||
          this.currentUser?.invoice_info ||
          this.currentUser?.InvoiceInfo ||
          {},
      ),
    };
  }

  populateSelfProfileForm() {
    const form = document.getElementById("selfProfileForm");
    if (!form) return;

    const snapshot = this.getSelfProfileSnapshot();
    const idField = document.getElementById("selfProfileId");
    const aliasInput = form.querySelector('input[name="alias"]');
    const emailInput = form.querySelector('input[name="email"]');
    const billingInput = form.querySelector('input[name="billingEmail"]');

    if (idField) {
      idField.textContent = snapshot.id ? `#${snapshot.id}` : "-";
    }
    if (aliasInput) {
      aliasInput.value = snapshot.alias || "";
    }
    if (emailInput) {
      emailInput.value = snapshot.email || "";
    }
    if (billingInput) {
      billingInput.value = snapshot.billingEmail || "";
    }
    this.toggleInvoiceProfileFields();
    this.populateInvoiceFields(form, snapshot.invoiceInfo);
    this.updateSelfApiKeyPreview();
  }

  formatApiKeyPreview(apiKey) {
    const key = String(apiKey || "").trim();
    if (!key) return "-";
    if (key.length <= 16) return key;
    return `${key.slice(0, 8)}...${key.slice(-6)}`;
  }

  updateSelfApiKeyPreview() {
    const preview = document.getElementById("selfApiKeyPreview");
    if (!preview) return;

    const apiKey = this.currentApiKey || this.getStoredApiKey();
    preview.textContent = this.formatApiKeyPreview(apiKey);
  }

  getSelfRotateConfirmPhrase() {
    const now = new Date();
    const year = now.getFullYear();
    const month = String(now.getMonth() + 1).padStart(2, "0");
    const day = String(now.getDate()).padStart(2, "0");
    return `${year}-${month}-${day}-ROTATE-SELF`;
  }

  async requestSelfKeyRotation(apiKey) {
    const confirm = this.getSelfRotateConfirmPhrase();
    const response = await fetch(`${this.BASE_URL}/x-self`, {
      method: "POST",
      headers: {
        Authorization: `Bearer ${apiKey}`,
        "Content-Type": "application/json",
      },
      body: JSON.stringify({ confirm }),
    });

    if (response.ok) {
      return response.json();
    }

    const errorText = await response.text();
    if (response.status === 429) {
      throw new Error("API Key was regenerated recently. Please try again later.");
    }
    throw new Error(errorText.trim() || `Request failed (${response.status})`);
  }

  async handleSelfKeyRotation() {
    const oldApiKey = this.currentApiKey || this.getStoredApiKey();
    if (!oldApiKey) {
      this.showNotification("Please sign in before regenerating your API Key", "warning");
      return;
    }

    const confirmed = await this.confirmAction({
      title: "Regenerate API Key?",
      message:
        "Your current login key will stop working immediately. The new key is shown only once, so be ready to update Codex, Claude Code, or OpenCode. Regeneration is rate-limited for a short period.",
      confirmText: "Regenerate",
      cancelText: "Cancel",
      variant: "danger",
    });
    if (!confirmed) return;

    const button = document.getElementById("regenerateApiKeyButton");
    this.setLoadingState(button, true, "Generating...");

    try {
      const result = await this.requestSelfKeyRotation(oldApiKey);
      const newApiKey = String(result?.rotate?.key || "").trim();
      if (!newApiKey) {
        throw new Error("The response did not include a new API Key");
      }

      this.currentApiKey = newApiKey;
      this.setStoredApiKey(newApiKey);
      this.currentUserStatusLoadedAt = 0;
      this.currentUserStatusPromise = null;
      this.currentUserStatusRequestSeq += 1;
      this.updateSelfApiKeyPreview();
      this.updateGuideApiKeyPlaceholders();
      this.updateAllApiExamples();
      this.replaceQueryHistoryKey(oldApiKey, newApiKey);

      const apiKeyInput = document.getElementById("api-key-input");
      const inputKeys = this.extractQueryApiKeys(apiKeyInput?.value);
      if (apiKeyInput && (inputKeys.length === 0 || inputKeys.includes(oldApiKey))) {
        apiKeyInput.value = [
          newApiKey,
          ...inputKeys.filter((key) => key !== oldApiKey && key !== newApiKey),
        ].join("\n");
        this.clearBillingQueryResults();
      }

      this.showModal(result);
      this.showNotification("API Key regenerated", "success");
      document.dispatchEvent(new CustomEvent("xai:authenticated"));
      void this.refreshUserBalance({ force: true });
    } catch (error) {
      this.showNotification(error.message || "Failed to regenerate API Key", "error");
    } finally {
      this.setLoadingState(button, false);
    }
  }

  // The addresses this key was used from (GET /dashboard/ips), on the usage page.
  async loadCallerIps() {
    const list = document.getElementById("callerIpsList");
    const state = document.getElementById("callerIpsState");
    if (!list || !state || !this.currentApiKey) return;

    const requestSeq = (this.callerIpsRequestSeq || 0) + 1;
    this.callerIpsRequestSeq = requestSeq;
    let data;
    try {
      const response = await fetch(`${this.BASE_URL}/dashboard/ips`, {
        headers: { Authorization: `Bearer ${this.currentApiKey}` },
        cache: "no-store",
      });
      if (!response.ok) throw new Error(String(response.status));
      data = await response.json();
    } catch (error) {
      if (requestSeq !== this.callerIpsRequestSeq) return;
      console.error("Could not load the addresses:", error);
      state.classList.add("hidden");
      list.replaceChildren();
      return;
    }
    if (requestSeq !== this.callerIpsRequestSeq) return;

    const notes = {
      muted: "The addresses changed several days in a row, so the emails have stopped; they are still recorded here.",
      allow_list: "This account has an IP allow-list; calls from elsewhere are refused, so nothing is announced.",
    };
    state.textContent = notes[data.notify] || "";
    state.classList.toggle("hidden", !state.textContent);

    const ips = Array.isArray(data.ips) ? data.ips : [];
    if (ips.length === 0) {
      const empty = document.createElement("p");
      empty.className = "caller-ips-empty";
      empty.textContent = "Nothing recorded yet.";
      list.replaceChildren(empty);
      return;
    }
    // An address first seen within the last week is marked as new.
    const weekAgo = new Date(Date.now() - 7 * 86400000).toISOString().slice(0, 10);
    list.replaceChildren(
      ...ips.map((entry) => {
        const row = document.createElement("div");
        row.className = "caller-ip-row";
        const ip = document.createElement("code");
        ip.textContent = entry.ip;
        const first = document.createElement("span");
        first.textContent = `First ${entry.first_seen}`;
        const last = document.createElement("span");
        last.textContent = `Last ${entry.last_seen}`;
        row.append(ip);
        if (entry.user_agent) {
          const agent = document.createElement("span");
          agent.className = "caller-ip-agent";
          agent.textContent = entry.user_agent;
          agent.title = entry.user_agent;
          row.append(agent);
        }
        row.append(first, last);
        if (data.notify !== "learning" && entry.first_seen > weekAgo) {
          const fresh = document.createElement("span");
          fresh.className = "caller-ip-new";
          fresh.textContent = "New";
          row.append(fresh);
        }
        return row;
      }),
    );
  }

  async loadSelfProfileInfo({ force = false } = {}) {
    if (!this.currentApiKey || !this.currentUser) {
      this.populateSelfProfileForm();
      return null;
    }

    if (!force && this.selfProfileInfo) {
      this.populateSelfProfileForm();
      return this.selfProfileInfo;
    }

    const requestSeq = this.selfProfileInfoRequestSeq + 1;
    this.selfProfileInfoRequestSeq = requestSeq;
    try {
      const response = await fetch(`${this.BASE_URL}/dashboard/info`, {
        headers: { Authorization: `Bearer ${this.currentApiKey}` },
        cache: "no-store",
      });

      if (!response.ok) {
        await this.handleErrorResponse(response);
        return null;
      }

      const profile = await response.json();
      if (requestSeq !== this.selfProfileInfoRequestSeq) {
        return this.selfProfileInfo;
      }
      this.selfProfileInfo = profile;
      this.syncCurrentUserFromSnapshot(this.selfProfileInfo);
      this.notifyUserRefreshed("dashboard/info");
      this.populateSelfProfileForm();
      return this.selfProfileInfo;
    } catch (error) {
      console.error("Failed to load profile info:", error);
      this.populateSelfProfileForm();
      return null;
    }
  }

  async handleSelfProfileUpdate(e) {
    e.preventDefault();

    if (!this.currentApiKey || !this.currentUser) {
      this.showNotification("Please sign in before updating your profile", "warning");
      return;
    }

    const form = e.target;
    const submitButton = document.getElementById("selfProfileSaveButton");
    const formData = new FormData(form);
    const snapshot = this.getSelfProfileSnapshot();
    const alias = String(formData.get("alias") || "").trim();
    const email = String(formData.get("email") || "").trim();
    const billingEmailRaw = String(formData.get("billingEmail") || "").trim();
    const invoiceEnabled = this.xpayConfig.enabled;
    const invoiceInfo = invoiceEnabled
      ? this.buildInvoiceInfoFromFormData(formData)
      : snapshot.invoiceInfo;
    const aliasChanged = alias !== snapshot.alias;
    const billingEmailChanged = billingEmailRaw !== snapshot.billingEmail;
    const invoiceChanged =
      invoiceEnabled && !this.invoiceInfoEquals(invoiceInfo, snapshot.invoiceInfo);

    if (!email || !this.isValidEmail(email)) {
      this.showNotification("Please enter a valid email address", "error");
      return;
    }
    if (aliasChanged && alias && !this.isValidAlias(alias)) {
      this.showNotification("Alias must be 2-32 characters, use letters, numbers, _ or -, and fit within the system length limit", "error");
      return;
    }
    if (billingEmailChanged && billingEmailRaw && !this.isValidEmailList(billingEmailRaw)) {
      this.showNotification("Please enter up to 3 valid billing email addresses separated by commas", "error");
      return;
    }
    if (invoiceChanged && !this.validateInvoiceInfo(invoiceInfo, { allowEmpty: true })) {
      return;
    }

    const updates = {};
    if (aliasChanged && alias) {
      updates.Alias = alias;
    }
    if (email !== snapshot.email) {
      updates.Email = email;
    }
    if (billingEmailChanged && billingEmailRaw) {
      updates.BillingEmail = billingEmailRaw;
    } else if (billingEmailChanged && !billingEmailRaw && snapshot.billingEmail && snapshot.billingEmail !== email) {
      updates.BillingEmail = email;
    }
    if (invoiceChanged) {
      updates.InvoiceInfo = invoiceInfo;
    }

    if (Object.keys(updates).length === 0) {
      this.showNotification("No profile changes detected", "info");
      return;
    }

    this.setLoadingState(submitButton, true, "Saving...");

    try {
      const response = await fetch(
        this.buildSubUserActionUrl("/x-users", { id: this.currentUser.id }),
        {
          method: "PUT",
          headers: {
            Authorization: this.currentApiKey,
            "Content-Type": "application/json",
          },
          body: JSON.stringify(updates),
        },
      );

      if (!response.ok) {
        await this.handleErrorResponse(response);
        return;
      }

      this.selfProfileInfo = null;
      const refreshedProfile = await this.loadSelfProfileInfo();
      if (refreshedProfile) {
        this.applyCurrentUser({
          ...this.currentUser,
          email: refreshedProfile.email || this.currentUser.email,
          alias:
            refreshedProfile.alias !== undefined
              ? refreshedProfile.alias
              : this.currentUser.alias,
        });
      }
      this.showNotification("Profile updated", "success");
    } catch (error) {
      this.showNotification(error.message || "Failed to update profile", "error");
    } finally {
      this.setLoadingState(submitButton, false);
    }
  }

  canManageSubAccounts() {
    return !!(this.currentUser && this.currentUser.manage);
  }

  checkIsFundingOwner(user = this.currentUser) {
    return !!(user && user.owner);
  }

  isManageOnlyTab(tabName) {
    return MANAGE_ONLY_TABS.includes(tabName);
  }

  updateManageAccess() {
    const notice = document.getElementById("subAccountNotice");
    const canManage = this.canManageSubAccounts();

    MANAGE_ONLY_TABS.forEach((tab) => {
      const btn = document.querySelector(`.tab-button[data-tab="${tab}"]`);
      if (btn) btn.classList.toggle("hidden", !canManage);
      const content = document.getElementById(`${tab}Tab`);
      if (!content) return;

      if (!canManage) {
        content.classList.add("hidden");
      }
    });

    if (notice) {
      notice.classList.toggle("hidden", canManage);
      if (!canManage) {
        this.updateSubAccountNotice();
      }
    }

    if (!canManage && this.currentTab && this.isManageOnlyTab(this.currentTab)) {
      this.switchTab("usage");
    }
  }

  updateSubAccountNotice() {
    const notice = document.getElementById("subAccountNotice");
    if (!notice) return;
    if (this.canManageSubAccounts()) return;

    notice.textContent =
      "Sub-account tools are disabled for this account. Purchasing a higher-tier plan will automatically enable sub-account access so you can allocate usage to team members. Contact an admin if you need help.";
  }

  setupConfigLink() {
    const configLink = document.getElementById("manageConfigLink");
    if (configLink && this.currentUser && this.currentUser.owner) {
      const protocol = window.location.protocol;
      const mainDomain = this.getMainDomain();
      const runtimeAdminUrl =
        window.RUNTIME_CONFIG && window.RUNTIME_CONFIG.XAI_ADMIN;
      let adminUrl;

      if (runtimeAdminUrl) {
        if (runtimeAdminUrl.startsWith("http")) {
          adminUrl = runtimeAdminUrl;
        } else {
          adminUrl = `${protocol}//${runtimeAdminUrl}`;
        }
      } else {
        adminUrl = `${protocol}//admin.${mainDomain}`;
      }

      configLink.style.display = "block";
      configLink.onclick = () => {
        window.open(adminUrl, "_blank", "noopener,noreferrer");
      };
    }
  }

  getInitialTabFromUrl() {
    const hash = String(window.location.hash || "")
      .replace(/^#/, "")
      .trim()
      .toLowerCase();
    const tabByHash = {
      wallet: "wallet",
      recharge: "wallet",
      config: "config",
      api: "api",
    };
    return tabByHash[hash] || "";
  }

  autoActions() {
    // Logging in has just fetched the status. A session restored from the cache
    // shows cached numbers, so it reloads them whatever their age.
    const statusJustLoaded =
      Date.now() - (this.lastBalanceUpdate || 0) < BOOT_STATUS_REUSE_MS;
    void this.refreshUserBalance({ force: !statusJustLoaded });

    const initialTab = this.getInitialTabFromUrl();
    if (initialTab) {
      this.switchTab(initialTab);
    } else {
      // Only the usage page needs charts on arrival. Fetch them alongside the bill.
      this.loadChartLibrary().catch(() => {});
      // The query loads the live quota once the bill is in; if the bill fails,
      // the quota still loads. The second call reuses the first one's result.
      void this.queryUsage("today").then(() => this.loadLiveQuotaOverview());
      void this.loadNews();
    }
    setTimeout(() => this.checkIfNeedFullInfo(), 500);
  }

  async loadFullUserInfo() {
    if (this.fullUserInfo && this.isOwnerUser !== null) {
      return this.fullUserInfo;
    }
    try {
      const response = await fetch(`${this.BASE_URL}/dashboard/status`, {
        headers: { Authorization: `Bearer ${this.currentApiKey}` },
        cache: "no-store",
      });
      if (response.ok) {
        this.fullUserInfo = await response.json();
        const statusLoadedAt = Date.now();
        this.applyCurrentUser(this.buildCurrentUserFromStatus(this.fullUserInfo), {
          balanceFreshAt: statusLoadedAt,
        });
        this.currentUserStatusLoadedAt = statusLoadedAt;
        this.notifyUserRefreshed("dashboard/status");
        this.isOwnerUser = !!this.fullUserInfo.owner;
        this.isFundingOwner = this.checkIsFundingOwner(this.fullUserInfo);
        this.updateUserPermissions();
        return this.fullUserInfo;
      }
    } catch (error) {
      console.error("Failed to load full user info:", error);
    }
    return null;
  }

  checkIfNeedFullInfo() {
    const currentTab =
      document.querySelector(".tab-button.active")?.dataset.tab;
    const needFullInfoTabs = ["create", "update", "view"];
    if (needFullInfoTabs.includes(currentTab)) {
      this.loadFullUserInfo();
    }
  }

  updateUserPermissions() {
    if (this.isOwnerUser) {
      document.body.classList.add("is-owner-user");
    } else {
      document.body.classList.remove("is-owner-user");
    }
    this.updateFundingTypeControls();
    this.updateAllApiExamples();

    if (this.subUsersLoaded) {
      this.renderSubUsersCards();
      this.updateSubUsersMeta();
    }
  }

  updateFundingTypeControls() {
    const allowManualFunding = this.isFundingOwner;
    [
      { formId: "create", groupId: "createFundingTypeGroup" },
      { formId: "recharge", groupId: "rechargeFundingTypeGroup" },
    ].forEach(({ formId, groupId }) => {
      const group = document.getElementById(groupId);
      const select = document.querySelector(
        `#${formId}Form select[name="fundingType"]`,
      );
      if (group) {
        group.classList.toggle("hidden", !allowManualFunding);
      }
      if (select) {
        select.disabled = !allowManualFunding;
        select.value = allowManualFunding
          ? String(select.value || "").trim() || "payg"
          : "payg";
      }
    });
  }

  getSelectableFundingTypeValue(formId) {
    const select = document.querySelector(
      `#${formId}Form select[name="fundingType"]`,
    );
    if (!select || select.disabled) return "";
    return String(select.value || "").trim();
  }

  switchTab(tabName) {
    if (this.isManageOnlyTab(tabName) && !this.canManageSubAccounts()) {
      const requestedTab = tabName;
      void this.refreshUserBalance({ force: true }).then(() => {
        if (this.canManageSubAccounts() && this.currentTab !== requestedTab) {
          this.switchTab(requestedTab);
        }
      });
      tabName = "usage";
    }

    if (this.currentTab === 'insight' && tabName !== 'insight') {
      if (this.insightCharts) {
        this.insightCharts.destroyCharts();
      }
    }

    if (tabName === "wallet" && !this.xpayConfig.enabled) {
      this.showNotification(
        "Self-service top-up is disabled in this environment.",
        "warning",
      );
      return;
    }

    document.querySelectorAll(".tab-button").forEach((button) => {
      button.classList.toggle("active", button.dataset.tab === tabName);
    });
    document.querySelectorAll(".tab-content").forEach((content) => {
      content.classList.add("hidden");
    });
    document.getElementById(`${tabName}Tab`).classList.remove("hidden");

    this.currentTab = tabName;
    switch (tabName) {
      case "usage":
        setTimeout(() => this.queryUsage("today"), 100);
        void this.loadLiveQuotaOverview();
        break;
      case "query":
        void this.loadSelfProfileInfo();
        const apiKeyInput = document.getElementById("api-key-input");
        if (apiKeyInput && !apiKeyInput.value.trim()) {
          apiKeyInput.value = this.getInitialBillingQueryKeys().join("\n");
        }
        if (this.extractQueryApiKeys(apiKeyInput?.value).length > 0) {
          setTimeout(() => this.sendBillingRequest(), 100);
        } else {
          this.clearBillingQueryResults();
        }
        break;
      case "wallet":
        void this.loadWalletPlans();
        void this.renderRechargeHistory();
        break;
      case "insight":
        setTimeout(() => this.loadBilling(), 100);
        break;
      case "logs":
        if (!this.logsData) {
          setTimeout(() => this.loadLogs(), 100);
        }
        break;
      case "create":
      case "update":
      case "view":
        if (!this.fullUserInfo) {
          this.loadFullUserInfo();
        }
        break;
      case "subusers":
        this.ensureSubUsersLoaded();
        break;
    }
    if (["create", "recharge", "view", "update", "delete"].includes(tabName)) {
      this.updateApiExample(tabName);
    }
    void this.refreshUserBalanceIfStale();
  }

  switchUsageType(type) {
    const controls = document.querySelector(".usage-controls");
    document.querySelectorAll(".usage-type-btn").forEach((btn) => {
      btn.classList.toggle("active", btn.dataset.type === type);
    });
    document.querySelectorAll(".control-section").forEach((section) => {
      section.classList.add("hidden");
    });
    if (controls) {
      controls.classList.toggle("hidden", type === "today");
    }
    const section = document.getElementById(`${type}Controls`);
    if (section) {
      section.classList.remove("hidden");
    }
    if (type === "today") {
      this.queryUsage("today");
    }
  }

  async queryUsage(type) {
    // Where the key is used from does not depend on the date, so only the live view refreshes it.
    if (type === "today") void this.loadCallerIps();

    let url = `${this.BASE_URL}/dashboard/bill`;
    let params = new URLSearchParams();
    if (type === "date") {
      const date = document.getElementById("usageDate").value;
      if (!date) {
        this.showNotification("Please select a date", "warning");
        return;
      }
      params.append("date", date);
    } else if (type === "range") {
      const startDate = document.getElementById("startDate").value;
      const endDate = document.getElementById("endDate").value;
      if (!startDate || !endDate) {
        this.showNotification("Please select start and end dates", "warning");
        return;
      }
      params.append("start", startDate);
      params.append("end", endDate);
    }
    if (params.toString()) {
      url += "?" + params.toString();
    }
    const queryButton = document.getElementById(
      `query${type.charAt(0).toUpperCase() + type.slice(1)}`,
    );
    this.setLoadingState(queryButton, true, "Querying...");
    try {
      const response = await fetch(url, {
        headers: { Authorization: this.currentApiKey },
      });
      if (!response.ok) {
        throw new Error(`Query failed (${response.status})`);
      }
      const data = await response.json();
      this.usageData = data;
      this.displayUsageResults(data, type);
      void this.loadLiveQuotaOverview({ force: type === "today" });
      if (type !== "today") {
        this.invalidateLiveQuotaCache();
        void this.refreshUserBalance({ force: true });
      }
      this.loadNews();
    } catch (error) {
      this.showNotification(error.message || "Query failed", "error");
    } finally {
      this.setLoadingState(queryButton, false);
    }
  }

  refreshUserBalanceIfStale() {
    if (!this.currentApiKey || !this.currentUser || this.isCurrentUserBalanceFresh()) {
      return null;
    }
    return this.refreshUserBalance();
  }

  async refreshUserBalance({ force = false } = {}) {
    if (!this.currentApiKey || !this.currentUser) {
      return null;
    }
    if (!force && this.isCurrentUserBalanceFresh()) {
      return this.currentUser;
    }
    if (this.currentUserStatusPromise && !force) {
      return this.currentUserStatusPromise;
    }

    const requestSeq = this.currentUserStatusRequestSeq + 1;
    this.currentUserStatusRequestSeq = requestSeq;
    const request = fetch(`${this.BASE_URL}/dashboard/status`, {
      headers: { Authorization: `Bearer ${this.currentApiKey}` },
      cache: "no-store",
    })
      .then(async (response) => {
        if (!response.ok) {
          throw new Error(`Failed to update balance (${response.status})`);
        }
        return response.json();
      })
      .then((data) => {
        if (requestSeq !== this.currentUserStatusRequestSeq) {
          return data;
        }
        const statusLoadedAt = Date.now();
        this.applyCurrentUser(this.buildCurrentUserFromStatus(data), {
          balanceFreshAt: statusLoadedAt,
        });
        this.currentUserStatusLoadedAt = statusLoadedAt;
        this.notifyUserRefreshed("dashboard/status");
        if (this.currentTab === "usage") {
          void this.loadLiveQuotaOverview({ force: true });
        }
        return data;
      })
      .catch((error) => {
        console.error("Failed to update balance:", error);
        return null;
      })
      .finally(() => {
        if (this.currentUserStatusPromise === request) {
          this.currentUserStatusPromise = null;
        }
      });

    this.currentUserStatusPromise = request;
    return request;
  }

  displayUsageResults(data, queryType) {
    const resultsDiv = document.getElementById("usageResults");
    resultsDiv.classList.remove("hidden");
    const tokenSummary = this.getTokenSummary(data);
    document.getElementById("totalCost").textContent = this.formatNumber(
      data.total_credit_used || 0,
      "currency",
    );
    document.getElementById("totalRequests").textContent = (
      data.total_requests || 0
    ).toLocaleString();
    const totalSearchesEl = document.getElementById("totalSearches");
    if (totalSearchesEl) {
      totalSearchesEl.textContent = this.toNumber(
        data.total_query_n,
      ).toLocaleString();
    }
    document.getElementById("totalPrompt").textContent = this.formatNumber(
      tokenSummary.inputTotal,
      "limit",
    );
    document.getElementById("totalCompletion").textContent = this.formatNumber(
      tokenSummary.outputTotal,
      "limit",
    );
    document.getElementById("totalImages").textContent = (
      data.total_image_n || 0
    ).toLocaleString();
    const cacheEl = document.getElementById("totalCacheTokens");
    if (cacheEl) cacheEl.textContent = this.formatCacheReadWrite(data);

    const totalTokensEl = document.getElementById("totalTokens");
    if (totalTokensEl) {
      totalTokensEl.textContent = this.formatNumber(
        tokenSummary.processedTotal,
        "limit",
      );
    }
    const modelUsage = this.processModelUsage(data.usage_summary || {});
    this.displayModelUsageTable(modelUsage);
    const hasDailySeries =
      queryType === "range" &&
      data.daily_costs &&
      data.daily_costs.length > 1;
    if (hasDailySeries) {
      this.displayDailyStats(data.daily_costs);
      document.getElementById("dailyStats").classList.remove("hidden");
    } else {
      document.getElementById("dailyStats").classList.add("hidden");
      this.destroyChart();
    }
    void this.renderUsageCharts(data, hasDailySeries);
  }

  // The charts wait for Chart.js; the numbers and tables above do not.
  async renderUsageCharts(data, hasDailySeries) {
    try {
      await this.loadChartLibrary();
    } catch (error) {
      console.error(error);
      return;
    }
    // A newer query has been displayed while the script was loading.
    if (this.usageData !== data) return;

    this.initUsageDistributionCharts(data.usage_summary || {});
    if (hasDailySeries) {
      this.initChart();
      this.updateChart(data.daily_costs);
    }
  }

  processModelUsage(usageSummary) {
    const models = [];
    for (const [modelName, stats] of Object.entries(usageSummary)) {
      if (stats.model_stats) {
        const tokenSummary = this.getTokenSummary(stats);
        models.push({
          name: modelName,
          requests: this.toNumber(stats.model_stats.Requests),
          searches: this.toNumber(stats.model_stats.QueryN),
          prompt: tokenSummary.inputTotal,
          completion: tokenSummary.outputTotal,
          images: this.toNumber(stats.model_stats.ImageN),
          cost: this.toNumber(stats.model_stats.CreditUsed),
          costPercentage: Math.max(
            0,
            Math.min(this.toNumber(stats.usage_analysis?.cost_percentage), 100),
          ),
          cacheDisplay: this.formatCacheReadWriteSummary(tokenSummary),
        });
      }
    }
    return models.sort((a, b) => b.cost - a.cost);
  }

  displayModelUsageTable(models) {
    const tbody = document.querySelector("#usageTable tbody");
    tbody.innerHTML = "";
    models.forEach((model) => {
      const row = document.createElement("tr");
      row.className = "table-row";
      const displayName =
        model.name.length > 40
          ? model.name.substring(0, 37) + "..."
          : model.name;
      row.innerHTML = `
				<td class="model-name-cell" title="${this.escapeHtml(model.name)}">${this.escapeHtml(displayName)}</td>
				<td>${model.requests.toLocaleString()}</td>
				<td>${model.searches.toLocaleString()}</td>
				<td>${model.prompt.toLocaleString()}</td>
				<td>${model.completion.toLocaleString()}</td>
				<td>${model.cacheDisplay || "0"}</td>
				<td>${model.images.toLocaleString()}</td>
				<td class="cost-cell">${this.formatNumber(model.cost, "currency")}</td>
				<td>
				<div class="usage-percentage">
				<div class="percentage-bar" style="width: ${model.costPercentage}%"></div>
				<span class="percentage-text">${model.costPercentage.toFixed(2)}%</span>
				</div>
				</td>
				`;
      tbody.appendChild(row);
    });
  }

  initUsageDistributionCharts(usageSummary) {
    const costCanvas = document.getElementById("usageModelDistributionChart");
    const requestCanvas = document.getElementById(
      "usageModelCallDistributionChart",
    );
    if (!costCanvas || !requestCanvas || typeof Chart === "undefined") {
      return;
    }

    this.destroyUsageDistributionCharts();

    const entries = Object.entries(usageSummary || {});
    if (entries.length === 0) {
      return;
    }

    const models = entries.map(([model, stats]) => ({
      model,
      cost: stats?.model_stats?.CreditUsed || 0,
      requests: stats?.model_stats?.Requests || 0,
    }));

    const costModels = [...models]
      .sort((a, b) => b.cost - a.cost)
      .slice(0, 8);
    const requestModels = [...models]
      .sort((a, b) => b.requests - a.requests)
      .slice(0, 8);

    // A model keeps its colour in both charts: colours follow the cost
    // ranking, and the request chart reuses them for the models it shares.
    const costColors = this.assignChartColors(costModels);
    const requestColors = this.assignChartColors(requestModels, costColors);

    this.usageDistributionCharts.cost = this.buildUsageDistributionChart(
      costCanvas,
      costModels,
      "cost",
      costColors,
    );
    this.usageDistributionCharts.requests = this.buildUsageDistributionChart(
      requestCanvas,
      requestModels,
      "requests",
      requestColors,
    );
  }

  // Colours for the models of one chart. A model already coloured in another
  // chart keeps that colour; the rest take the palette colours this chart is
  // not using, so no two of its slices look alike.
  assignChartColors(models, known = new Map()) {
    const colors = new Map();
    for (const { model } of models) {
      if (known.has(model)) colors.set(model, known.get(model));
    }
    const taken = new Set(colors.values());
    const free = this.usageChartColors.filter((color) => !taken.has(color));
    for (const { model } of models) {
      if (!colors.has(model)) {
        colors.set(model, free.shift() || this.usageChartOverflowColor);
      }
    }
    return colors;
  }

  buildUsageDistributionChart(canvas, modelData, metric, modelColors) {
    const labels = modelData.map((item) => item.model);
    const values =
      metric === "requests"
        ? modelData.map((item) => item.requests)
        : modelData.map((item) => item.cost);
    const total = values.reduce((sum, value) => sum + value, 0);
    const isMobile = window.innerWidth <= 768;

    const truncateLabel = (label, maxLength = isMobile ? 20 : 30) => {
      if (label.length <= maxLength) return label;
      return label.substring(0, maxLength - 3) + "...";
    };

    return new Chart(canvas, {
      type: "doughnut",
      data: {
        labels,
        datasets: [
          {
            data: values,
            backgroundColor: labels.map((model) => modelColors.get(model)),
            borderWidth: 2,
            borderColor: "#fff",
            hoverOffset: 6,
          },
        ],
      },
      options: {
        responsive: true,
        maintainAspectRatio: false,
        cutout: "60%",
        plugins: {
          legend: {
            position: isMobile ? "bottom" : "right",
            labels: {
              padding: isMobile ? 8 : 15,
              font: {
                size: isMobile ? 11 : 12,
              },
              boxWidth: 8,
              boxHeight: 8,
              usePointStyle: true,
              pointStyle: "circle",
              generateLabels: (chart) => {
                const dataset = chart.data.datasets[0];
                return chart.data.labels.map((label, i) => {
                  const value = dataset.data[i];
                  const percentage =
                    total > 0 ? ((value / total) * 100).toFixed(1) : "0.0";
                  const truncatedLabel = truncateLabel(label);
                  return {
                    text: `${truncatedLabel}: ${percentage}%`,
                    fillStyle: dataset.backgroundColor[i],
                    strokeStyle: dataset.backgroundColor[i],
                    pointStyle: "circle",
                    hidden: false,
                    index: i,
                  };
                });
              },
            },
          },
          tooltip: {
            callbacks: {
              label: (context) => {
                const label = context.label;
                const value = context.parsed;
                const percentage =
                  total > 0 ? ((value / total) * 100).toFixed(1) : "0.0";
                if (metric === "requests") {
                  return [
                    `${label}`,
                    `Requests: ${value.toLocaleString()}`,
                    `Share: ${percentage}%`,
                  ];
                }
                return [
                  `${label}`,
                  `Cost: ${this.formatNumber(value, "currency")}`,
                  `Share: ${percentage}%`,
                ];
              },
            },
          },
        },
      },
    });
  }

  destroyUsageDistributionCharts() {
    Object.values(this.usageDistributionCharts).forEach((chart) => {
      if (chart) {
        chart.destroy();
      }
    });
    this.usageDistributionCharts = { cost: null, requests: null };
  }

  sortUsageTable(sortBy) {
    if (!this.usageData) return;
    const models = this.processModelUsage(this.usageData.usage_summary || {});
    switch (sortBy) {
      case "requests":
        models.sort((a, b) => b.requests - a.requests);
        break;
      case "searches":
        models.sort((a, b) => b.searches - a.searches);
        break;
      case "images":
        models.sort((a, b) => b.images - a.images);
        break;
      case "name":
        models.sort((a, b) => a.name.localeCompare(b.name));
        break;
      default:
        models.sort((a, b) => b.cost - a.cost);
    }
    this.displayModelUsageTable(models);
  }

  displayDailyStats(dailyCosts) {
    const tbody = document.querySelector("#dailyTable tbody");
    tbody.innerHTML = "";
    const sortedDays = [...dailyCosts].sort(
      (a, b) => b.timestamp - a.timestamp,
    );
    sortedDays.forEach((day) => {
      const row = document.createElement("tr");
      row.className = "table-row";
      let topModel = "";
      let maxCost = 0;
      if (day.line_items && day.line_items.length > 0) {
        day.line_items.forEach((item) => {
          if (item.cost > maxCost) {
            maxCost = item.cost;
            topModel = item.name;
          }
        });
      }
      const totalTokens = this.getTokenSummary(day).processedTotal;
      const totalRequests = this.toNumber(day.total_requests);
      const totalImages = this.toNumber(day.total_image_n);
      const topModelDisplay =
        topModel.length > 30 ? topModel.substring(0, 27) + "..." : topModel;
      row.innerHTML = `
				<td>${this.escapeHtml(day.date)}</td>
				<td>${totalRequests.toLocaleString()}</td>
				<td class="cost-cell">${this.formatNumber(day.total_credit_used || 0, "currency")}</td>
                <td>${totalTokens.toLocaleString()}</td>
				<td>${totalImages.toLocaleString()}</td>
				<td class="model-name-cell" title="${this.escapeHtml(topModel)}">${this.escapeHtml(topModelDisplay)}</td>
				`;
      tbody.appendChild(row);
    });
  }

  initChart() {
    const ctx = document.getElementById("usageChart");
    if (!ctx) return;
    this.destroyChart();
    const canvas = ctx;
    const rect = canvas.getBoundingClientRect();
    const dpr = window.devicePixelRatio || 1;
    canvas.width = rect.width * dpr;
    canvas.height = rect.height * dpr;
    canvas.style.width = rect.width + "px";
    canvas.style.height = rect.height + "px";
    const context = canvas.getContext("2d");
    context.scale(dpr, dpr);
    this.usageChart = new Chart(ctx, {
      type: "line",
      data: { labels: [], datasets: [{}] },
      options: {
        responsive: true,
        maintainAspectRatio: false,
        devicePixelRatio: dpr,
        interaction: { mode: "index", intersect: false },
        plugins: {
          legend: { display: false },
          tooltip: {
            backgroundColor: "rgba(0, 0, 0, 0.8)",
            titleFont: {
              family:
                "'Inter', -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif",
            },
            bodyFont: {
              family:
                "'Inter', -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif",
            },
            callbacks: {
              label: (context) => {
                const value = context.parsed.y;
                switch (this.currentMetric) {
                  case "cost":
                    return `Cost: ${this.formatNumber(value, "currency")}`;
                  case "requests":
                    return `Requests: ${value.toLocaleString()}`;
                  case "searches":
                    return `Searches: ${value.toLocaleString()}`;
                  case "tokens":
                    return `Tokens: ${value.toLocaleString()}`;
                  case "images":
                    return `Images: ${value.toLocaleString()}`;
                  default:
                    return value.toLocaleString();
                }
              },
            },
          },
        },
        scales: {
          x: {
            grid: { display: false },
            ticks: {
              maxRotation: 45,
              minRotation: 45,
              font: {
                family:
                  "'Inter', -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif",
                size: 12,
              },
            },
          },
          y: {
            beginAtZero: true,
            ticks: {
              font: {
                family:
                  "'Inter', -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif",
                size: 12,
              },
              callback: (value) => {
                if (this.currentMetric === "cost") {
                  return this.formatNumber(value, "currency");
                }
                return value.toLocaleString();
              },
            },
          },
        },
      },
    });
  }

  updateChart(dailyCosts) {
    if (!this.usageChart) return;
    const sortedData = [...dailyCosts].sort(
      (a, b) => new Date(a.date) - new Date(b.date),
    );
    const labels = sortedData.map((day) => {
      const date = new Date(day.date);
      return `${date.getMonth() + 1}/${date.getDate()}`;
    });
    let data = [];
    let datasetConfig = {};
    switch (this.currentMetric) {
      case "cost":
        data = sortedData.map((day) => day.total_credit_used || 0);
        datasetConfig = {
          borderColor: "#6366f1",
          backgroundColor: "rgba(99, 102, 241, 0.1)",
        };
        break;
      case "requests":
        data = sortedData.map((day) => day.total_requests || 0);
        datasetConfig = {
          borderColor: "#10b981",
          backgroundColor: "rgba(16, 185, 129, 0.1)",
        };
        break;
      case "searches":
        data = sortedData.map((day) => day.total_query_n || 0);
        datasetConfig = {
          borderColor: "#0891b2",
          backgroundColor: "rgba(8, 145, 178, 0.12)",
        };
        break;
      case "tokens":
        data = sortedData.map((day) => this.getTokenSummary(day).processedTotal);
        datasetConfig = {
          borderColor: "#f59e0b",
          backgroundColor: "rgba(245, 158, 11, 0.1)",
        };
        break;
      case "images":
        data = sortedData.map((day) => day.total_image_n || 0);
        datasetConfig = {
          borderColor: "#ec4899",
          backgroundColor: "rgba(236, 72, 153, 0.1)",
        };
        break;
    }
    this.usageChart.data.labels = labels;
    this.usageChart.data.datasets[0] = {
      data,
      ...datasetConfig,
      borderWidth: 3,
      fill: true,
      tension: 0.4,
    };
    this.usageChart.update("active");
  }

  switchChartType(metric) {
    this.currentMetric = metric;
    document.querySelectorAll("#dailyStats .chart-type-btn").forEach((btn) => {
      btn.classList.toggle("active", btn.dataset.metric === metric);
    });
    if (this.usageData && this.usageData.daily_costs) {
      this.updateChart(this.usageData.daily_costs);
    }
  }

  destroyChart() {
    if (this.usageChart) {
      this.usageChart.destroy();
      this.usageChart = null;
    }
  }

  async sendBillingRequest() {
    const requestSeq = this.billingQueryRequestSeq + 1;
    this.billingQueryRequestSeq = requestSeq;
    const queryButton = document.getElementById("query-button");
    this.setLoadingState(queryButton, true, "Querying...");
    const apiKeyInput = document.getElementById("api-key-input");
    const resultsDiv = document.getElementById("query-results");
    const table = document.getElementById("result-table");
    const tableBody = table.getElementsByTagName("tbody")[0];
    tableBody.innerHTML = "";
    const queryKeys = this.extractQueryApiKeys(apiKeyInput.value);
    if (queryKeys.length === 0) {
      this.storeQueryHistory([]);
      this.showNotification("Please enter a valid XAI API Key", "warning");
      this.setLoadingState(queryButton, false);
      return;
    }
    const previouslyStoredKeys = new Set(this.loadQueryHistory());
    resultsDiv.classList.remove("hidden");
    const resultsCount = document.getElementById("results-count");
    resultsCount.textContent = `Total ${queryKeys.length} accounts`;
    try {
      const results = await Promise.all(
        queryKeys.map((apiKey) => this.checkBilling(apiKey)),
      );
      if (requestSeq !== this.billingQueryRequestSeq) return;

      const resultItems = results.map((result, index) => ({
        apiKey: queryKeys[index],
        result,
      }));

      tableBody.innerHTML = "";
      tableBody.appendChild(this.createBillingTableHeader());
      resultItems.forEach(({ apiKey, result }) => {
        const row = this.createBillingRow(apiKey, result);
        tableBody.appendChild(row);
      });

      const keysToClean = [];
      const nextHistory = [];
      resultItems.forEach(({ apiKey, result }) => {
        if (result.state === "active") {
          nextHistory.push(apiKey);
          this.billingQueryRejectedKeys.delete(apiKey);
        } else if (result.cleanup) {
          keysToClean.push(apiKey);
          this.billingQueryRejectedKeys.add(apiKey);
        } else if (previouslyStoredKeys.has(apiKey)) {
          nextHistory.push(apiKey);
        }
        this.updateCurrentUserBillingState(apiKey, result.state);
      });

      this.storeQueryHistory(nextHistory);
      if (keysToClean.length > 0) {
        const cleanedKeySet = new Set(keysToClean);
        apiKeyInput.value = queryKeys
          .filter((key) => !cleanedKeySet.has(key))
          .join("\n");
        this.showNotification(
          `Displayed and removed ${keysToClean.length} abnormal API Key(s)`,
          "warning",
        );
      }
    } catch {
      if (requestSeq === this.billingQueryRequestSeq) {
        this.showNotification("Query failed", "error");
      }
    } finally {
      if (requestSeq !== this.billingQueryRequestSeq) return;
      this.setLoadingState(queryButton, false);
    }
  }

  clearBillingQueryResults() {
    this.billingQueryRequestSeq += 1;
    const resultsDiv = document.getElementById("query-results");
    const resultsCount = document.getElementById("results-count");
    const tableBody = document.querySelector("#result-table tbody");
    const queryButton = document.getElementById("query-button");
    if (tableBody) tableBody.innerHTML = "";
    if (resultsCount) resultsCount.textContent = "";
    if (resultsDiv) resultsDiv.classList.add("hidden");
    if (queryButton) {
      this.setLoadingState(queryButton, false);
    }
  }

  isValidXaiApiKey(apiKey) {
    const key = String(apiKey || "").trim();
    return (
      key.startsWith(XAI_API_KEY_PREFIX) && key.length === XAI_API_KEY_LENGTH
    );
  }

  extractQueryApiKeys(value) {
    const keys = String(value || "")
      .split(/[\s,，;；]+/)
      .map((key) => key.trim())
      .filter((key) => this.isValidXaiApiKey(key));
    return [...new Set(keys)];
  }

  storeQueryHistory(apiKeys) {
    const history = [
      ...new Set(
        (Array.isArray(apiKeys) ? apiKeys : [])
          .map((key) => String(key || "").trim())
          .filter((key) => this.isValidXaiApiKey(key)),
      ),
    ].slice(0, QUERY_HISTORY_LIMIT);

    try {
      if (history.length === 0) {
        localStorage.removeItem(QUERY_HISTORY_STORAGE_KEY);
      } else {
        localStorage.setItem(
          QUERY_HISTORY_STORAGE_KEY,
          JSON.stringify(history),
        );
      }
    } catch (error) {
      console.error("Failed to save query history:", error);
    }
  }

  replaceQueryHistoryKey(oldApiKey, newApiKey) {
    const oldKey = String(oldApiKey || "").trim();
    const nextKey = String(newApiKey || "").trim();
    if (!this.isValidXaiApiKey(nextKey)) return;

    const history = this.loadQueryHistory().filter(
      (key) => key !== oldKey && key !== nextKey,
    );
    this.storeQueryHistory([nextKey, ...history]);
    this.billingQueryRejectedKeys.delete(oldKey);
    this.billingQueryRejectedKeys.delete(nextKey);
  }

  loadQueryHistory() {
    try {
      const history = JSON.parse(
        localStorage.getItem(QUERY_HISTORY_STORAGE_KEY) || "[]",
      );
      if (!Array.isArray(history)) return [];
      return [
        ...new Set(
          history
            .map((key) => String(key || "").trim())
            .filter((key) => this.isValidXaiApiKey(key)),
        ),
      ].slice(0, QUERY_HISTORY_LIMIT);
    } catch (error) {
      console.error("Failed to load query history:", error);
      return [];
    }
  }

  getInitialBillingQueryKeys() {
    const history = this.loadQueryHistory();
    const currentKey = String(this.currentApiKey || "").trim();
    const includeCurrentKey =
      this.isValidXaiApiKey(currentKey) &&
      !!this.currentUser &&
      !this.currentUser.suspended &&
      !this.billingQueryRejectedKeys.has(currentKey) &&
      !history.includes(currentKey);

    return includeCurrentKey
      ? [currentKey, ...history].slice(0, QUERY_HISTORY_LIMIT)
      : history;
  }

  updateCurrentUserBillingState(apiKey, state) {
    if (apiKey !== this.currentApiKey || !this.currentUser) return;
    if (state !== "active" && state !== "suspended") return;

    const suspended = state === "suspended";
    if (this.currentUser.suspended === suspended) return;
    this.applyCurrentUser(
      { ...this.currentUser, suspended },
      { balanceFresh: false },
    );
  }

  async checkBilling(apiKey) {
    try {
      const response = await fetch(`${this.BASE_URL}/dashboard/live`, {
        headers: { Authorization: "Bearer " + apiKey },
        cache: "no-store",
      });
      if (!response.ok) {
        let errorText = "";
        try {
          errorText = (await response.text()).trim();
        } catch {}

        const normalizedError = errorText.toLowerCase();
        const suspended =
          normalizedError.includes("suspend") ||
          (response.status === 401 &&
            normalizedError.includes("insufficient balance"));
        if (suspended) {
          return {
            state: "suspended",
            cleanup: true,
            message: "Account suspended",
          };
        }
        if (response.status === 401) {
          return {
            state: "invalid",
            cleanup: true,
            message: "API Key is invalid or no longer active",
          };
        }
        if (response.status === 403) {
          return {
            state: "inactive",
            cleanup: true,
            message: normalizedError.includes("inactive")
              ? "Account inactive"
              : "Account unavailable",
          };
        }
        return {
          state: "transient",
          cleanup: false,
          message: `Unable to confirm account status (${response.status})`,
        };
      }
      const user = await response.json();
      if (user.suspended === true) {
        return {
          state: "suspended",
          cleanup: true,
          message: "Account suspended",
        };
      }
      if (user.status === false) {
        return {
          state: "inactive",
          cleanup: true,
          message: "Account inactive",
        };
      }
      const createAt = new Date(user.create_at).toLocaleString();
      const name = `${this.escapeHtml(user.email)}<br>${this.escapeHtml(createAt)}`;
      let creditBalance = [];
      if (user.credit_balance && Array.isArray(user.credit_balance)) {
        creditBalance = user.credit_balance.map((credit) => {
          const ref = credit.reference || "";
          const isSub = ref.includes("[SUB]");
          return {
            type: isSub ? "Subscription" : "Extra Usage",
            amount: this.formatNumber(credit.amount),
            balance: this.formatNumber(credit.balance),
            expiresAt: new Date(credit.expires_at).toLocaleDateString(),
          };
        });
      }
      const creditUsed = `${this.formatNumber(user.credit_used)}<br><span class='balance-value'>${this.formatNumber(user.balance)}</span>`;
      const usageRatio =
        user.monthly_usage.CreditUsed > 0
          ? (
              (user.daily_usage.CreditUsed / user.monthly_usage.CreditUsed) *
              100
            ).toFixed(2)
          : "0.00";
      const usage = `${this.formatNumber(user.daily_usage.CreditUsed)}<br>${this.formatNumber(user.monthly_usage.CreditUsed)}<br><span class="usage-ratio">(${usageRatio}%)</span>`;
      const requestsRatio =
        user.monthly_usage.Requests > 0
          ? (
              (user.daily_usage.Requests / user.monthly_usage.Requests) *
              100
            ).toFixed(2)
          : "0.00";
      const requests = `${user.daily_usage.Requests.toLocaleString()}<br>${user.monthly_usage.Requests.toLocaleString()}<br><span class="usage-ratio">(${requestsRatio}%)</span>`;
      const limit = `${this.formatLimit(user.rpd)}<br>${this.formatLimit(user.tpd)}`;
      return {
        state: "active",
        cleanup: false,
        cells: [name, creditBalance, creditUsed, usage, requests, limit],
      };
    } catch {
      return {
        state: "transient",
        cleanup: false,
        message: "Query temporarily failed. Please try again later.",
      };
    }
  }

  createBillingTableHeader() {
    const headerRow = document.createElement("tr");
    headerRow.className = "table-header";
    const headers = [
      { en: "XAI API Key", cn: "" },
      {
        en: "Account Info",
        cn: "Email / Created At",
      },
      { en: "Recharge Card", cn: "Type / Amount / Balance / Expiry Date" },
      { en: "Used / Balance", cn: "Total Spent / Total Balance" },
      { en: "Usage", cn: "Today / This Month (Ratio)" },
      { en: "Requests", cn: "Today / This Month (Ratio)" },
      { en: "Limits", cn: "RPD / TPD" },
    ];
    headers.forEach((header) => {
      const th = document.createElement("th");
      th.innerHTML = `<div class="th-content">${header.en}</div>${header.cn ? `<div class="th-subtitle">${header.cn}</div>` : ""}`;
      headerRow.appendChild(th);
    });
    return headerRow;
  }

  createBillingRow(apiKey, result) {
    const row = document.createElement("tr");
    row.className = "table-row";
    const apiKeyCell = document.createElement("td");
    apiKeyCell.className = "api-key-cell";
    const maskedKey = apiKey.slice(0, 8) + "***" + apiKey.slice(-4);
    apiKeyCell.innerHTML = `
			<div class="api-key-display">
			<span class="masked-key"></span>
			<button type="button" class="btn-icon-small billing-key-copy" title="Copy API Key" aria-label="Copy API Key">
			<svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
			<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8 16H6a2 2 0 01-2-2V6a2 2 0 012-2h8a2 2 0 012 2v2m-6 12h8a2 2 0 002-2v-8a2 2 0 00-2-2h-8a2 2 0 00-2 2v8a2 2 0 002 2z"></path>
			</svg>
			</button>
			</div>
			`;
    apiKeyCell.querySelector(".masked-key").textContent = maskedKey;
    apiKeyCell
      .querySelector(".billing-key-copy")
      .addEventListener("click", () => this.copyToClipboard(apiKey));
    row.appendChild(apiKeyCell);
    if (result.state !== "active") {
      const errorCell = document.createElement("td");
      errorCell.colSpan = "6";
      errorCell.className = "error-cell";
      errorCell.textContent = result.message;
      row.appendChild(errorCell);
    } else {
      const data = result.cells;
      const nameCell = document.createElement("td");
      nameCell.innerHTML = data[0];
      row.appendChild(nameCell);
      const creditBalanceCell = document.createElement("td");
      creditBalanceCell.appendChild(this.createCreditTable(data[1]));
      row.appendChild(creditBalanceCell);
      for (let i = 2; i < data.length; i++) {
        const cell = document.createElement("td");
        cell.innerHTML = data[i];
        row.appendChild(cell);
      }
    }
    return row;
  }

  createCreditTable(creditData) {
    if (!creditData || creditData.length === 0) {
      const emptyDiv = document.createElement("div");
      emptyDiv.className = "empty-credit";
      emptyDiv.textContent = "No recharge card";
      return emptyDiv;
    }
    const table = document.createElement("table");
    table.className = "credit-table";
    creditData.forEach((item) => {
      const row = document.createElement("tr");
      Object.entries(item).forEach(([key, value]) => {
        const cell = document.createElement("td");
        if (key === "type") {
          const isSub = value === "Subscription";
          cell.innerHTML = `<span class="credit-tag ${isSub ? "sub" : "payg"}">${value}</span>`;
        } else {
          cell.textContent = value;
        }
        if (key === "balance") {
          cell.className = "credit-balance";
        }
        row.appendChild(cell);
      });
      table.appendChild(row);
    });
    return table;
  }

  async loadLogs() {
    if (!this.canManageSubAccounts()) {
      return;
    }

    const loadingDiv = document.getElementById("logsLoading");
    const tableContainer = document.querySelector(".logs-table-container");
    const noLogsDiv = document.getElementById("noLogs");
    loadingDiv.classList.remove("hidden");
    tableContainer.classList.add("hidden");
    noLogsDiv.classList.add("hidden");
    try {
      const response = await fetch(`${this.BASE_URL}/dashboard/logs`, {
        headers: { Authorization: `Bearer ${this.currentApiKey}` },
      });
      if (!response.ok) {
        throw new Error(`Failed to get logs (${response.status})`);
      }
      const data = await response.json();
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
      detailsHTML = `<span class="log-details-json" title="${this.escapeHtml(log.details)}">View Details</span>`;
    } catch {
      detailsHTML = `<span class="log-details-text">${this.escapeHtml(log.details)}</span>`;
    }
    row.innerHTML = `
            <td class="log-time">${this.escapeHtml(formattedTime)}</td>
            <td><span class="log-action ${actionClass}">${this.escapeHtml(actionText)}</span></td>
            <td class="log-target">
            ${
              log.user_name
                ? `
                    <div class="target-info">
                    <span class="target-name">${this.escapeHtml(log.user_name)}</span>
                    <span class="target-id">#${this.escapeHtml(log.user_id || "-")}</span>
                    </div>
                    `
                : "-"
            }
            </td>
            <td class="log-details">${detailsHTML}</td>
            <td class="log-ip" title="${this.escapeHtml(log.user_agent || "")}">${this.escapeHtml(log.ip || "-")}</td>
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
      const secretKeyContainer = document.getElementById("secretKeyContainer");
      const nonRootHint = document.getElementById("nonRootHint");
      title.textContent = `Operation Details - ${this.formatAction(log.action)}`;
      content.textContent = formattedDetails;
      if (secretKeyContainer) secretKeyContainer.classList.add("hidden");
      if (nonRootHint) nonRootHint.classList.add("hidden");
      this.showResultModal(modal);
    } catch {
      this.showNotification("Unable to parse details data", "error");
    }
  }

  async handleCreate(e) {
    e.preventDefault();
    const formData = new FormData(e.target);
    const fundingType = String(formData.get("fundingType") || "").trim();
    const alias = String(formData.get("alias") || "").trim();
    const data = {
      Email: formData.get("email").trim(),
      CreditGranted: Number(formData.get("credit")),
    };
    if (alias) {
      if (!this.isValidAlias(alias)) {
        this.showNotification(
          "Alias must be 2-32 characters, use letters, numbers, Chinese, _ or -, and fit within the system length limit",
          "error",
        );
        return;
      }
      data.Alias = alias;
    }
    if (fundingType) {
      data.FundingType = fundingType;
    }
    await this.submitRequest(
      `${this.BASE_URL}/x-users`,
      "POST",
      data,
      e.target,
    );
  }

  async handleRecharge(e) {
    e.preventDefault();
    const formData = new FormData(e.target);
    const name = formData.get("name").trim();
    const daysRaw = String(formData.get("days") || "").trim();
    const fundingType = String(formData.get("fundingType") || "").trim();
    const creditGranted = Number(formData.get("credit"));
    if (creditGranted > 0) {
      const refreshedProfile = await this.refreshCreditBalanceSnapshots();
      if (!refreshedProfile) {
        this.showNotification("Unable to refresh the main account credit. Please try again.", "error");
        return;
      }
    }
    const data = {
      CreditGranted: creditGranted,
    };
    if (creditGranted > 0) {
      // Ordinary delegated funding inherits the source buckets' expiries. Only
      // a user-entered Days value opts into an intentional shorter cap.
      data.DaysExplicit = this.isFundingOwner || Boolean(daysRaw);
    }
    if (fundingType) {
      data.FundingType = fundingType;
    }
    if (daysRaw) {
      const days = Number(daysRaw);
      if (
        !Number.isFinite(days) ||
        days <= 0 ||
        days > RECHARGE_MAX_DAYS
      ) {
        this.showNotification(
          `Valid days must be > 0 and <= ${RECHARGE_MAX_DAYS}`,
          "error",
        );
        return;
      }
      data.Days = days;
    } else if (creditGranted > 0 && this.isFundingOwner) {
      // Owners create credit instead of transferring source buckets, so keep
      // the existing console default for that privileged path.
      data.Days = RECHARGE_DEFAULT_DAYS;
    }
    await this.submitRequest(
      this.buildSubUserActionUrl("/x-users", { identifier: name }),
      "PUT",
      data,
      e.target,
    );
  }

  async handleView(e) {
    e.preventDefault();
    const formData = new FormData(e.target);
    const name = formData.get("name").trim();
    const url = this.buildSubUserActionUrl("/x-dna", {
      identifier: name,
      allowExtended: true,
    });
    await this.submitRequest(url, "GET", null, e.target);
  }

  async handleUpdate(e) {
    e.preventDefault();
    const formData = new FormData(e.target);
    const name = formData.get("name").trim();
    if (!name) {
      this.showNotification("Please enter sub-account identifier", "error");
      return;
    }
    let data;
    try {
      data = this.buildUpdateData(formData);
    } catch (error) {
      this.showNotification(error.message || "Invalid field value", "error");
      return;
    }
    await this.submitRequest(
      this.buildSubUserActionUrl("/x-users", { identifier: name }),
      "PUT",
      data,
      e.target,
    );
  }

  buildUpdateData(formData) {
    const data = {};
    const fieldMappings = {
      email: "Email",
      alias: "Alias",
      rates: "Rates",
      gear: "Gear",
      level: "Level",
      role: "Role",
      factor: "Factor",
      hardLimit: "HardLimit",
      dailyLimit: "DailyLimit",
      userLimit: "UserLimit",
      rpm: "RPM",
      rph: "RPH",
      rpd: "RPD",
      tpm: "TPM",
      tph: "TPH",
      tpd: "TPD",
      allowIPs: "AllowIPs",
      allowModels: "AllowModels",
      allowLevels: "AllowLevels",
      resources: "Resources",
      modelMapper: "ModelMapper",
      levelMapper: "LevelMapper",
      billingEmail: "BillingEmail",
      qrcode: "QRCode",
    };
    const numericFields = [
      "Rates",
      "Gear",
      "Level",
      "Role",
      "Factor",
      "HardLimit",
      "DailyLimit",
      "UserLimit",
      "RPM",
      "RPH",
      "RPD",
      "TPM",
      "TPH",
      "TPD",
    ];
    const ownerOnlyFields = new Set(["Gear", "Level", "Role", "Factor"]);

    Object.entries(fieldMappings).forEach(([field, apiField]) => {
      if (ownerOnlyFields.has(apiField) && !this.isOwnerUser) return;
      const value = formData.get(field);
      if (value && value.trim() !== "") {
        const trimmed = value.trim();
        if (apiField === "Email" && !this.isValidEmail(trimmed)) {
          throw new Error("Please enter a valid email address");
        }
        if (apiField === "Alias" && !this.isValidAlias(trimmed)) {
          throw new Error("Alias must be 2-32 characters, use letters, numbers, _ or -, and fit within the system length limit");
        }
        if (apiField === "BillingEmail" && !this.isValidEmailList(trimmed)) {
          throw new Error("Please enter up to 3 valid billing email addresses separated by commas");
        }
        data[apiField] = numericFields.includes(apiField)
          ? Number(value)
          : trimmed;
      }
    });
    const status = formData.get("status");
    if (status) {
      data.Status = status === "true";
    }

    const modelLimitsStr = formData.get("modelLimits");
    if (modelLimitsStr && modelLimitsStr.trim() !== "") {
      const trimmed = modelLimitsStr.trim();
      if (trimmed === "*" || trimmed === "=" || trimmed.startsWith("-")) {
        data.ModelLimits = trimmed;
      } else {
        try {
          const modelLimits = JSON.parse(trimmed);
          data.ModelLimits = modelLimits;
        } catch (error) {
          this.showNotification(
            `Invalid ModelLimits JSON format: ${error.message}`,
            "error"
          );
          throw error;
        }
      }
    }

    return data;
  }

  ensureSubUsersLoaded() {
    if (!this.currentUser || !this.currentUser.manage || this.subUsersLoaded) return;
    this.loadSubUsersPage(1);
  }

  applySubUsersSearch(value) {
    this.subUsersQuery = String(value || "").trim();
    this.subUsersLoaded = false;
    this.loadSubUsersPage(1);
  }

  applySubUsersDnaFilter(value) {
    const dna = String(value || "").trim();
    if (!dna) return;

    const searchInput = document.getElementById("subUsersSearchInput");
    if (searchInput) {
      searchInput.value = dna;
    }
    this.applySubUsersSearch(dna);
  }

  invalidateSubUsersSearchCache({ clearData = false } = {}) {
    this.subUsersSearchCacheLoaded = false;
    if (clearData) {
      this.subUsersAll = [];
    }
  }

  buildSubUserLookupParams(identifier, { allowExtended = true } = {}) {
    const params = new URLSearchParams();
    const raw = String(identifier || "").trim();
    if (!raw) {
      return params;
    }
    if (/^\d+$/.test(raw)) {
      params.set("id", raw);
      return params;
    }
    if (allowExtended && raw.includes("@")) {
      params.set("email", raw);
      return params;
    }
    if (allowExtended && raw.startsWith(".")) {
      params.set("dna", raw);
      return params;
    }
    params.set("name", raw);
    return params;
  }

  buildSubUserActionUrl(
    path,
    { id = null, identifier = "", allowExtended = false } = {},
  ) {
    const url = new URL(path, this.BASE_URL);
    const normalizedId = String(id ?? "").trim();
    if (normalizedId) {
      url.searchParams.set("id", normalizedId);
      return url.toString();
    }
    const params = this.buildSubUserLookupParams(identifier, { allowExtended });
    params.forEach((value, key) => {
      url.searchParams.set(key, value);
    });
    return url.toString();
  }

  resolveSubUsersSearchStrategy(query) {
    const raw = String(query || "").trim();
    if (!raw) {
      return { mode: "browse", filters: null };
    }
    if (/\s/.test(raw)) {
      return { mode: "fuzzy", filters: null };
    }

    const filters = this.buildSubUserLookupParams(raw, { allowExtended: true });
    const searchKey = Array.from(filters.keys())[0] || "";
    if (searchKey === "id" || searchKey === "email" || searchKey === "dna") {
      return { mode: "remote", filters };
    }

    return { mode: "fuzzy", filters: null };
  }

  buildSubUsersListUrl(
    page,
    { size = this.subUsersPageSize, filters = null } = {},
  ) {
    const normalizedPage = Math.max(1, Number(page) || 1);
    const baseUrl = String(this.BASE_URL || "").replace(/\/+$/, "");
    const url = new URL(`${baseUrl}/x-dna`);
    url.searchParams.set("page", normalizedPage);
    url.searchParams.set("size", size);
    url.searchParams.set("order", "id_desc");
    if (filters instanceof URLSearchParams) {
      filters.forEach((value, key) => {
        if (value !== "") {
          url.searchParams.set(key, value);
        }
      });
    }
    return url.toString();
  }

  async fetchSubUsersPageData(
    page,
    { size = this.subUsersPageSize, filters = null } = {},
  ) {
    const response = await fetch(
      this.buildSubUsersListUrl(page, { size, filters }),
      {
        headers: { Authorization: this.currentApiKey },
      },
    );

    if (!response.ok) {
      await this.handleErrorResponse(response);
      return null;
    }

    const data = await response.json();
    const totalCountHeader = response.headers.get("X-Total-Count");
    const totalPagesHeader = response.headers.get("X-Total-Pages");
    const items = Array.isArray(data) ? data : [];
    const totalCount =
      totalCountHeader !== null ? Number(totalCountHeader) : items.length;
    const totalPages =
      totalPagesHeader !== null ? Number(totalPagesHeader) : NaN;

    return {
      items,
      totalCount: Number.isFinite(totalCount) ? totalCount : items.length,
      totalPages:
        Number.isFinite(totalPages) && totalPages > 0
          ? totalPages
          : Math.max(1, Math.ceil(items.length / size)),
    };
  }

  normalizeSubUserSearchTerm(value) {
    return String(value || "").trim().toLowerCase();
  }

  buildSubUserSearchText(user) {
    if (!user || typeof user !== "object") return "";
    return [
      user.ID,
      user.Email,
      user.Name,
      user.name,
      user.Alias,
      user.alias,
      user.DNA,
      user.dna,
    ]
      .map((value) => String(value ?? "").trim().toLowerCase())
      .filter(Boolean)
      .join("\n");
  }

  filterSubUsersByQuery(users, query) {
    const keywords = this.normalizeSubUserSearchTerm(query)
      .split(/\s+/)
      .filter(Boolean);
    const list = Array.isArray(users) ? users : [];
    if (keywords.length === 0) {
      return list.slice();
    }

    return list.filter((user) => {
      const searchText = this.buildSubUserSearchText(user);
      return keywords.every((keyword) => searchText.includes(keyword));
    });
  }

  setSubUsersPageData(items, { page = 1, totalCount = items.length, totalPages = null } = {}) {
    this.subUsers = Array.isArray(items) ? items : [];
    this.subUsersTotalCount = Number.isFinite(totalCount)
      ? totalCount
      : this.subUsers.length;
    this.subUsersTotalPages =
      Number.isFinite(totalPages) && totalPages > 0
        ? totalPages
        : Math.max(1, Math.ceil(this.subUsersTotalCount / this.subUsersPageSize));
    this.subUsersPage = Math.min(
      Math.max(1, Number(page) || 1),
      this.subUsersTotalPages,
    );
  }

  setFilteredSubUsersPage(page) {
    const filteredUsers = this.filterSubUsersByQuery(
      this.subUsersAll,
      this.subUsersQuery,
    );
    const totalCount = filteredUsers.length;
    const totalPages = Math.max(
      1,
      Math.ceil(totalCount / this.subUsersPageSize),
    );
    const safePage = Math.min(Math.max(1, Number(page) || 1), totalPages);
    const start = (safePage - 1) * this.subUsersPageSize;
    const items = filteredUsers.slice(start, start + this.subUsersPageSize);

    this.setSubUsersPageData(items, {
      page: safePage,
      totalCount,
      totalPages,
    });
  }

  async ensureSubUsersSearchCache() {
    if (!this.currentApiKey) {
      return null;
    }
    if (this.subUsersSearchCacheLoaded) {
      return this.subUsersAll;
    }

    const firstPage = await this.fetchSubUsersPageData(1);
    if (!firstPage) {
      return null;
    }

    const allUsers = [...firstPage.items];
    const totalPages = Math.max(1, Number(firstPage.totalPages) || 1);

    for (let currentPage = 2; currentPage <= totalPages; currentPage += 1) {
      const pageData = await this.fetchSubUsersPageData(currentPage);
      if (!pageData) {
        return null;
      }
      allUsers.push(...pageData.items);
    }

    this.subUsersAll = allUsers;
    this.subUsersSearchCacheLoaded = true;
    return this.subUsersAll;
  }

  parseSubUserCreatedAt(value) {
    if (!value) return null;
    const parsed = value instanceof Date ? value : new Date(value);
    return Number.isNaN(parsed.getTime()) ? null : parsed;
  }

  async loadSubUsersPage(
    page,
    forceRefresh = false,
    { refreshBalance = true } = {},
  ) {
    if (!this.currentApiKey || this.subUsersLoading) return;

    const nextPage = Math.max(1, Number(page) || 1);
    const searchStrategy = this.resolveSubUsersSearchStrategy(
      this.subUsersQuery,
    );
    if (!forceRefresh && this.subUsersLoaded && nextPage === this.subUsersPage) {
      return;
    }
    if (forceRefresh) {
      this.invalidateSubUsersSearchCache({ clearData: true });
    }

    this.subUsersLoading = true;
    this.setSubUsersLoading(true);
    this.subUsersPage = nextPage;
    this.updateSubUsersMeta();

    try {
      if (searchStrategy.mode === "fuzzy") {
        const allUsers = await this.ensureSubUsersSearchCache();
        if (!allUsers) {
          return;
        }
        this.setFilteredSubUsersPage(nextPage);
      } else {
        const pageData = await this.fetchSubUsersPageData(nextPage, {
          filters: searchStrategy.mode === "remote"
            ? searchStrategy.filters
            : null,
        });
        if (!pageData) {
          return;
        }
        this.setSubUsersPageData(pageData.items, {
          page: nextPage,
          totalCount: pageData.totalCount,
          totalPages: pageData.totalPages,
        });
      }

      this.subUsersLoaded = true;
      this.renderSubUsersCards();
      this.updateSubUsersMeta();
      if (refreshBalance) {
        this.invalidateLiveQuotaCache();
        void this.refreshUserBalance({ force: true });
      }
    } catch (error) {
      this.showNotification(error.message || "Failed to load sub-accounts", "error");
    } finally {
      this.subUsersLoading = false;
      this.setSubUsersLoading(false);
      this.renderSubUsersCards();
      this.updateSubUsersMeta();
    }
  }

  setSubUsersLoading(isLoading) {
    const loading = document.getElementById("subUsersLoading");
    const grid = document.getElementById("subUsersGrid");
    const emptyState = document.getElementById("subUsersEmpty");
    const prevBtn = document.getElementById("subUsersPrev");
    const nextBtn = document.getElementById("subUsersNext");
    const refreshBtn = document.getElementById("subUsersRefresh");
    const batchCreditBtn = document.getElementById("subUsersBatchCredit");
    const searchInput = document.getElementById("subUsersSearchInput");
    const searchBtn = document.getElementById("subUsersSearchBtn");
    const jumpInput = document.getElementById("subUsersJumpInput");
    const jumpBtn = document.getElementById("subUsersJumpBtn");

    if (loading) loading.classList.toggle("hidden", !isLoading);
    if (isLoading) {
      if (grid) grid.classList.add("hidden");
      if (emptyState) emptyState.classList.add("hidden");
    }

    if (prevBtn) prevBtn.disabled = isLoading || this.subUsersPage <= 1;
    if (nextBtn)
      nextBtn.disabled =
        isLoading || this.subUsersPage >= this.subUsersTotalPages;
    if (refreshBtn) refreshBtn.disabled = isLoading;
    if (batchCreditBtn) batchCreditBtn.disabled = isLoading;
    if (searchInput) searchInput.disabled = isLoading;
    if (searchBtn) searchBtn.disabled = isLoading;
    if (jumpInput) jumpInput.disabled = isLoading;
    if (jumpBtn) jumpBtn.disabled = isLoading;
  }

  updateSubUsersMeta() {
    const totalBadge = document.getElementById("subUsersTotalBadge");
    const pageInfo = document.getElementById("subUsersPageInfo");
    const prevBtn = document.getElementById("subUsersPrev");
    const nextBtn = document.getElementById("subUsersNext");
    const jumpInput = document.getElementById("subUsersJumpInput");
    const jumpBtn = document.getElementById("subUsersJumpBtn");

    const totalCount = Number.isFinite(this.subUsersTotalCount)
      ? this.subUsersTotalCount
      : this.subUsers.length;
    const totalPages = Math.max(1, Number(this.subUsersTotalPages) || 1);
    const page = Math.min(this.subUsersPage, totalPages);

    if (totalBadge) {
      totalBadge.textContent = `${totalCount} sub-accounts`;
    }

    if (pageInfo) {
      pageInfo.textContent = `Page ${page} / ${totalPages} · Total ${totalCount}`;
    }

    if (!this.subUsersLoading) {
      if (prevBtn) prevBtn.disabled = page <= 1;
      if (nextBtn) nextBtn.disabled = page >= totalPages;
    }

    if (jumpInput) {
      jumpInput.max = totalPages;
      jumpInput.placeholder = `1-${totalPages}`;
    }
    if (jumpBtn && !this.subUsersLoading) {
      jumpBtn.disabled = totalPages <= 1;
    }
  }

  renderSubUsersCards() {
    const grid = document.getElementById("subUsersGrid");
    const emptyState = document.getElementById("subUsersEmpty");
    if (!grid) return;

    if (!this.subUsers || this.subUsers.length === 0) {
      grid.innerHTML = "";
      this.updateSubUsersEmptyState();
      if (emptyState) emptyState.classList.remove("hidden");
      grid.classList.add("hidden");
      return;
    }

    if (emptyState) emptyState.classList.add("hidden");
    grid.classList.remove("hidden");

    grid.innerHTML = this.subUsers
      .map((user) => {
        const status = user.Status === undefined ? true : !!user.Status;
        const statusClass = status
          ? "bg-emerald-50 text-emerald-700"
          : "bg-rose-50 text-rose-700";
        const statusLabel = status ? "Enabled" : "Disabled";
        const id = String(user.ID ?? "-");
        const parentId =
          user.PID === undefined || user.PID === null ? user.pid : user.PID;
        const currentUserId = this.currentUser?.id;
        const isDirect =
          currentUserId !== undefined &&
          currentUserId !== null &&
          String(parentId) === String(currentUserId);
        const lineageLabel = isDirect ? "Direct" : "Descendant";
        const lineageClass = isDirect
          ? "subuser-badge subuser-badge-direct"
          : "subuser-badge subuser-badge-descendant";
        const dnaRaw =
          !isDirect && typeof (user.DNA ?? user.dna) === "string"
            ? String(user.DNA ?? user.dna).trim()
            : "";
        const dnaHtml =
          dnaRaw && dnaRaw !== "."
            ? `
                <button
                  type="button"
                  class="subuser-card-dna"
                  data-action="filter-dna"
                  title="Filter by this DNA branch"
                  aria-label="Filter by DNA ${this.escapeHtml(dnaRaw)}"
                >${this.escapeHtml(dnaRaw)}</button>
              `
            : "";
        const userName = this.escapeHtml(String(user.Name || user.name || "-"));
        const rawAlias = String(user.Alias || user.alias || "").trim();
        const aliasHtml =
          rawAlias &&
          rawAlias !== String(user.Name || user.name || "").trim()
            ? ` · ${this.escapeHtml(rawAlias)}`
            : "";

        const createdAt = this.formatSubUserCreatedAt(
          user.CreatedAt || user.created_at || user.createdAt,
        );
        const metaHtml = this.isOwnerUser
          ? `
              ${this.renderSubUserMeta("Role", user.Role)}
              ${this.renderSubUserMeta("Gear", user.Gear)}
              ${this.renderSubUserMeta("Level", user.Level)}
              ${this.renderSubUserMeta("Factor", user.Factor)}
              ${this.renderSubUserMeta("", createdAt)}
            `
          : "";
        const capabilityHtml = this.renderSubUserCapability(
          this.getSubUserCapability(user),
        );
        const creditHtml = this.renderSubUserCreditSummary(user);

        return `
          <div class="subuser-card ${isDirect ? "" : "is-descendant"}" data-subuser-card-id="${id}">
            <div class="subuser-card-header">
              <div class="subuser-card-id-row">
                <div class="subuser-card-id">#${this.escapeHtml(id)}</div>
                ${dnaHtml}
              </div>
              <div class="subuser-card-badges">
                <span class="${lineageClass}">${lineageLabel}</span>
                <span class="inline-flex items-center px-2.5 py-0.5 rounded-full text-xs font-medium ${statusClass}">
                  ${statusLabel}
                </span>
              </div>
              <div class="subuser-card-email">${this.escapeHtml(
                String(user.Email || "-"),
              )}</div>
              <div class="subuser-card-name">${userName}${aliasHtml}</div>
            </div>
            ${metaHtml ? `<div class="subuser-card-meta">${metaHtml}</div>` : ""}
            ${capabilityHtml}
            ${creditHtml}
            <div class="subuser-card-actions">
              <button
                type="button"
                class="btn-outline subuser-action subuser-action-delete"
                data-action="delete"
                data-subuser-id="${id}"
              >
                Delete
              </button>
              <button
                type="button"
                class="btn-outline subuser-action"
                data-action="edit"
                data-subuser-id="${id}"
              >
                Edit
              </button>
            </div>
          </div>
        `;
      })
      .join("");
  }

  renderSubUserCapability(capability) {
    const variant = capability?.variant === "blocked" ? "is-blocked" : "is-created";
    const label = capability?.label || "-";
    const detail = capability?.detail || "-";
    return `
      <div class="subuser-capability ${variant}">
        <span class="subuser-capability-label">${this.escapeHtml(label)}</span>
        <span class="subuser-capability-detail">${this.escapeHtml(detail)}</span>
      </div>
    `;
  }

  resolveSubUserCapabilityState(user) {
    const tpd = this.getSubUserNumericValue(user, ["TPD", "tpd"]);
    if (tpd <= SUB_ACCOUNT_TPD_THRESHOLD) {
      return { code: "tpd_low" };
    }

    const used = Math.max(
      0,
      this.getSubUserNumericValue(user, ["UserN", "user_n", "userN"]),
    );
    const limit = Math.max(
      0,
      this.getSubUserNumericValue(user, ["UserLimit", "user_limit", "userLimit"]),
    );

    if (limit <= 0 && used <= 0) {
      return { code: "disabled" };
    }

    const minBalance = Number(this.currentUser?.userApiBalance);
    if (Number.isFinite(minBalance)) {
      const balance = this.calculateSubUserBalance(user);
      if (balance <= minBalance) {
        return { code: "low_balance" };
      }
    }

    if (limit <= 0 || used >= limit) {
      return { code: "quota_exhausted" };
    }

    return { code: "available", used, limit };
  }

  describeSubUserCapability(state) {
    switch (state?.code) {
      case "tpd_low":
        return {
          variant: "blocked",
          label: "Cannot Create",
          detail: "TPD Too Low",
        };
      case "disabled":
        return {
          variant: "blocked",
          label: "Cannot Create",
          detail: "Sub-account Disabled",
        };
      case "low_balance":
        return {
          variant: "blocked",
          label: "Cannot Create",
          detail: "Low Balance",
        };
      case "quota_exhausted":
        return {
          variant: "blocked",
          label: "Cannot Create",
          detail: "Quota Exhausted",
        };
      default:
        return {
          variant: "created",
          label: state?.used > 0 ? "Sub-Accounts Created" : "Available",
          detail: `${state?.used ?? 0}/${state?.limit ?? 0}`,
        };
    }
  }

  getSubUserCapability(user) {
    return {
      ...this.describeSubUserCapability(this.resolveSubUserCapabilityState(user)),
    };
  }

  renderSubUserCreditSummary(user) {
    const id = String(user?.ID ?? "");
    const balance = this.calculateSubUserBalance(user);
    const cards = this.getSubUserCreditCards(user);
    const cardRows = cards.slice(0, 4).map((card) => `
      <div class="subuser-credit-card-row">
        <span class="subuser-credit-card-kind ${card.kindClass}">${this.escapeHtml(card.kindLabel)}</span>
        <span class="subuser-credit-card-amount">${this.escapeHtml(card.amountText)}</span>
        <span class="subuser-credit-card-expiry">${this.escapeHtml(card.expiryText)}</span>
      </div>
    `);
    if (cards.length > 4) {
      cardRows.push(`
        <div class="subuser-credit-card-row subuser-credit-card-more">
          ${cards.length - 4} more credit records
        </div>
      `);
    }

    const cardsHtml = cardRows.length
      ? cardRows.join("")
      : '<div class="subuser-credit-empty">No active credit cards</div>';

    return `
      <div class="subuser-credit-panel">
        <div class="subuser-credit-head">
          <div class="subuser-credit-balance">
            <strong>${this.escapeHtml(this.formatQuotaCurrency(balance))}</strong>
          </div>
          <div class="subuser-credit-actions" aria-label="Quick credit adjustment">
            <button
              type="button"
              class="subuser-credit-action subuser-credit-action-plus"
              data-action="credit-increase"
              data-subuser-id="${this.escapeHtml(id)}"
              data-loading-mode="icon"
              title="Add credit"
              aria-label="Add credit"
            >+</button>
            <button
              type="button"
              class="subuser-credit-action subuser-credit-action-minus"
              data-action="credit-decrease"
              data-subuser-id="${this.escapeHtml(id)}"
              data-loading-mode="icon"
              title="Reduce credit"
              aria-label="Reduce credit"
            >-</button>
          </div>
        </div>
        <div class="subuser-credit-card-list">
          ${cardsHtml}
        </div>
      </div>
    `;
  }

  getSubUserCredits(user) {
    let credits =
      user?.CreditBalance ?? user?.credit_balance ?? user?.creditBalance ?? [];
    if (typeof credits === "string") {
      try {
        credits = JSON.parse(credits);
      } catch {
        return [];
      }
    }
    return Array.isArray(credits) ? credits : [];
  }

  getSubUserCreditCards(user) {
    const now = Date.now();
    return this.getSubUserCredits(user)
      .map((credit) => this.normalizeSubUserCreditCard(credit))
      .filter((card) => {
        if (!card) return false;
        if (card.balance === 0) return false;
        if (card.balance > 0 && card.expiresAt && now > card.expiresAt.getTime()) {
          return false;
        }
        return true;
      });
  }

  normalizeSubUserCreditCard(credit) {
    if (!credit || typeof credit !== "object") return null;
    const amount = Number(credit.Amount ?? credit.amount ?? 0);
    const balance = Number(credit.Balance ?? credit.balance ?? 0);
    if (!Number.isFinite(balance)) return null;

    const reference = String(credit.Reference ?? credit.reference ?? "").trim();
    if (balance < 0) {
      return {
        balance,
        kindClass: "debt",
        kindLabel: "Debt",
        amountText: this.formatQuotaCurrency(balance),
        expiryText: "Outstanding",
      };
    }

    const expiresAtRaw =
      credit.ExpiresAt ?? credit.expires_at ?? credit.expiresAt ?? "";
    const expiresAt = expiresAtRaw ? new Date(expiresAtRaw) : null;
    const validExpiresAt =
      expiresAt && !Number.isNaN(expiresAt.getTime()) ? expiresAt : null;
    const isSubscription = reference.includes("[SUB]");
    const kindLabel = isSubscription ? "Subscription" : "Pay-as-you-go";
    const amountBase = Math.max(Number.isFinite(amount) ? amount : 0, balance);
    const amountText = `${this.formatQuotaCurrency(balance)} / ${this.formatQuotaCurrency(amountBase)}`;

    return {
      balance,
      expiresAt: validExpiresAt,
      kindClass: isSubscription ? "subscription" : "payg",
      kindLabel,
      amountText,
      expiryText: this.formatSubUserCreditExpiry(validExpiresAt),
    };
  }

  formatSubUserCreditExpiry(date) {
    if (!date || date.getFullYear() <= 1) return "No expiry";
    const month = String(date.getMonth() + 1).padStart(2, "0");
    const day = String(date.getDate()).padStart(2, "0");
    return `${month}-${day}`;
  }

  calculateSubUserBalance(user) {
    const credits = this.getSubUserCredits(user);
    if (!credits.length) return 0;

    const now = Date.now();
    let total = 0;
    credits.forEach((credit) => {
      if (!credit || typeof credit !== "object") return;
      const balance = Number(credit.Balance ?? credit.balance ?? 0);
      if (!Number.isFinite(balance) || balance === 0) return;

      if (balance > 0) {
        const expiresAtRaw =
          credit.ExpiresAt ?? credit.expires_at ?? credit.expiresAt ?? "";
        if (expiresAtRaw) {
          const expiresAt = new Date(expiresAtRaw);
          if (!Number.isNaN(expiresAt.getTime()) && now > expiresAt.getTime()) {
            return;
          }
        }
      }

      total += balance;
    });

    return total;
  }

  getSubUserNumericValue(user, keys) {
    if (!user || !Array.isArray(keys)) return 0;
    for (const key of keys) {
      const raw = user[key];
      if (raw === undefined || raw === null || raw === "") continue;
      const value = Number(raw);
      if (Number.isFinite(value)) {
        return value;
      }
    }
    return 0;
  }

  updateSubUsersEmptyState() {
    const emptyState = document.getElementById("subUsersEmpty");
    if (!emptyState) return;
    const titleEl = emptyState.querySelector(".empty-title");
    const textEl = emptyState.querySelector(".empty-text");

    if (!this.subUsersEmptyCopy) {
      this.subUsersEmptyCopy = {
        title: titleEl ? titleEl.textContent : "",
        text: textEl ? textEl.textContent : "",
      };
    }

    if (this.subUsersQuery) {
      if (titleEl) titleEl.textContent = "No matching sub-accounts";
      if (textEl) textEl.textContent = "Try other keywords such as ID, email, DNA, identifier, or alias";
    } else {
      if (titleEl) titleEl.textContent = this.subUsersEmptyCopy.title;
      if (textEl) textEl.textContent = this.subUsersEmptyCopy.text;
    }
  }

  renderSubUserMeta(label, value) {
    const labelMarkup = label
      ? `<span class="subuser-meta-label">${label}</span>`
      : "";
    return `
      <div class="subuser-meta-item">
        ${labelMarkup}
        <span class="subuser-meta-value">${this.formatSubUserValue(value)}</span>
      </div>
    `;
  }

  formatSubUserCreatedAt(value) {
    if (!value) return "-";
    const date = this.parseSubUserCreatedAt(value);
    if (!date) return String(value);
    const month = String(date.getMonth() + 1).padStart(2, "0");
    const day = String(date.getDate()).padStart(2, "0");
    const hours = String(date.getHours()).padStart(2, "0");
    const minutes = String(date.getMinutes()).padStart(2, "0");
    return `${month}-${day} ${hours}:${minutes}`;
  }

  openSubUserDrawer(id) {
    const user = this.getSubUserById(id);
    const drawer = document.getElementById("subUserDrawer");
    if (!user || !drawer) return;

    this.subUserDrawerGeneration += 1;
    if (this.subUserDrawerHideTimer) {
      clearTimeout(this.subUserDrawerHideTimer);
      this.subUserDrawerHideTimer = null;
    }
    this.setSubUserDrawerBusy(false);
    this.setLoadingState(document.getElementById("subUserDrawerSave"), false);
    this.subUserEditingId = String(id);
    const title = document.getElementById("subUserDrawerTitle");
    if (title) {
      title.textContent = `#${user.ID} · ${user.Email || "-"}`;
    }

    this.populateSubUserDrawer(user);

    if (drawer.classList.contains("hidden")) {
      this.subUserDrawerReturnFocus = document.activeElement;
    }
    drawer.classList.remove("hidden");
    const openGeneration = this.subUserDrawerGeneration;
    requestAnimationFrame(() => {
      if (this.isSubUserDrawerOperationCurrent(openGeneration, id)) {
        drawer.classList.add("open");
        document
          .getElementById("subUserDrawerEmail")
          ?.focus({ preventScroll: true });
      }
    });
    document.body.classList.add("drawer-open");
  }

  closeSubUserDrawer({ force = false } = {}) {
    const drawer = document.getElementById("subUserDrawer");
    if (!drawer) return;
    if (this.subUserDrawerBusy && !force) return;

    if (force) {
      const confirmModal = document.getElementById("confirmModal");
      if (confirmModal && !confirmModal.classList.contains("hidden")) {
        document.getElementById("confirmCancelButton")?.click();
      }
    }

    this.subUserDrawerGeneration += 1;
    this.setSubUserDrawerBusy(false);
    this.setLoadingState(document.getElementById("subUserDrawerSave"), false);
    drawer.classList.remove("open");
    document.body.classList.remove("drawer-open");
    if (this.subUserDrawerHideTimer) {
      clearTimeout(this.subUserDrawerHideTimer);
    }
    this.subUserDrawerHideTimer = setTimeout(() => {
      drawer.classList.add("hidden");
      this.subUserDrawerHideTimer = null;
    }, 300);
    const returnFocus = this.subUserDrawerReturnFocus;
    this.subUserDrawerReturnFocus = null;
    if (returnFocus?.isConnected && typeof returnFocus.focus === "function") {
      returnFocus.focus({ preventScroll: true });
    }
    this.subUserEditingId = null;
  }

  setSubUserDrawerBusy(isBusy) {
    const busy = Boolean(isBusy);
    this.subUserDrawerBusy = busy;

    const drawer = document.getElementById("subUserDrawer");
    if (drawer) {
      if (busy) {
        drawer.setAttribute("aria-busy", "true");
      } else {
        drawer.removeAttribute("aria-busy");
      }
    }

    const controls = [
      ...document.querySelectorAll("#subUserDrawerForm input, #subUserDrawerForm textarea, #subUserDrawerForm select"),
      document.getElementById("subUserDrawerClose"),
      document.getElementById("subUserDrawerCancel"),
    ].filter(Boolean);

    controls.forEach((control) => {
      if (busy) {
        if (control.dataset.drawerBusyWasDisabled === undefined) {
          control.dataset.drawerBusyWasDisabled = control.disabled ? "true" : "false";
        }
        control.disabled = true;
        return;
      }
      if (control.dataset.drawerBusyWasDisabled !== undefined) {
        control.disabled = control.dataset.drawerBusyWasDisabled === "true";
        delete control.dataset.drawerBusyWasDisabled;
      }
    });
  }

  getSubUserDrawerStateSignature() {
    const fields = document.querySelectorAll(
      "#subUserDrawerForm input, #subUserDrawerForm textarea, #subUserDrawerForm select",
    );
    return JSON.stringify(
      Array.from(fields, (field) => [
        field.id,
        field.type,
        field.value,
        Boolean(field.checked),
      ]),
    );
  }

  isSubUserDrawerOperationCurrent(generation, id) {
    return (
      this.subUserDrawerGeneration === generation &&
      String(this.subUserEditingId ?? "") === String(id ?? "")
    );
  }

  bindSubUserDrawerEvents() {
    const drawer = document.getElementById("subUserDrawer");
    const closeBtn = document.getElementById("subUserDrawerClose");
    const cancelBtn = document.getElementById("subUserDrawerCancel");
    const saveBtn = document.getElementById("subUserDrawerSave");
    const aclScope = document.getElementById("subUserDrawerAclScope");

    if (!drawer) return;

    const close = () => this.closeSubUserDrawer();

    if (closeBtn) closeBtn.addEventListener("click", close);
    if (cancelBtn) cancelBtn.addEventListener("click", close);
    if (saveBtn) saveBtn.addEventListener("click", () => this.updateSubUserFromDrawer());
    if (aclScope) {
      aclScope.addEventListener("change", () => this.syncSubUserDrawerRecursiveAclState());
    }

    drawer.addEventListener("click", (event) => {
      const target = event.target;
      if (target && target.hasAttribute("data-drawer-close")) {
        close();
      }
    });

    document.addEventListener("keydown", (event) => {
      const confirmModal = document.getElementById("confirmModal");
      const confirmIsOpen = confirmModal && !confirmModal.classList.contains("hidden");
      if (!confirmIsOpen && drawer.classList.contains("open")) {
        this.trapDialogFocus(event, drawer);
      }
      if (
        event.key === "Escape" &&
        drawer.classList.contains("open") &&
        !confirmIsOpen &&
        !this.subUserDrawerBusy
      ) {
        close();
      }
    });
  }

  populateSubUserDrawer(user) {
    this.setDrawerFieldValue("subUserDrawerEmail", user.Email || "");
    this.setDrawerFieldValue("subUserDrawerAlias", user.Alias || "");
    this.setDrawerFieldValue(
      "subUserDrawerStatus",
      user.Status === undefined ? "true" : user.Status ? "true" : "false",
    );
    this.setDrawerFieldValue("subUserDrawerRates", this.formatSubUserInputValue(user.Rates));
    this.setDrawerFieldValue("subUserDrawerGear", this.formatSubUserInputValue(user.Gear));
    this.setDrawerFieldValue("subUserDrawerLevel", this.formatSubUserInputValue(user.Level));
    this.setDrawerFieldValue("subUserDrawerRole", this.formatSubUserInputValue(user.Role));
    this.setDrawerFieldValue("subUserDrawerFactor", this.formatSubUserInputValue(user.Factor));
    this.setDrawerFieldValue("subUserDrawerHardLimit", this.formatSubUserInputValue(user.HardLimit));
    this.setDrawerFieldValue("subUserDrawerDailyLimit", this.formatSubUserInputValue(user.DailyLimit));
    this.setDrawerFieldValue("subUserDrawerUserLimit", this.formatSubUserInputValue(user.UserLimit));
    this.setDrawerFieldValue("subUserDrawerRPM", this.formatSubUserInputValue(user.RPM));
    this.setDrawerFieldValue("subUserDrawerRPH", this.formatSubUserInputValue(user.RPH));
    this.setDrawerFieldValue("subUserDrawerRPD", this.formatSubUserInputValue(user.RPD));
    this.setDrawerFieldValue("subUserDrawerTPM", this.formatSubUserInputValue(user.TPM));
    this.setDrawerFieldValue("subUserDrawerTPH", this.formatSubUserInputValue(user.TPH));
    this.setDrawerFieldValue("subUserDrawerTPD", this.formatSubUserInputValue(user.TPD));
    this.setDrawerFieldValue("subUserDrawerAllowIPs", this.formatAllowSet(user.AllowIPs));
    this.setDrawerFieldValue("subUserDrawerAllowModels", this.formatAllowSet(user.AllowModels));
    this.setDrawerFieldValue("subUserDrawerAllowLevels", this.formatAllowSet(user.AllowLevels));
    this.setDrawerFieldValue("subUserDrawerResources", this.formatAllowSet(user.Resources));
    this.setDrawerFieldValue("subUserDrawerAclScope", "self");
    this.setDrawerCheckboxValue("subUserDrawerRecursiveAllowModels", false);
    this.setDrawerCheckboxValue("subUserDrawerRecursiveResources", false);
    this.syncSubUserDrawerRecursiveAclState();
    this.setDrawerFieldValue("subUserDrawerModelMapper", this.formatMapper(user.ModelMapper));
    this.setDrawerFieldValue("subUserDrawerLevelMapper", this.formatMapper(user.LevelMapper));
    this.setDrawerFieldValue("subUserDrawerModelLimits", this.formatModelLimits(user.ModelLimits));
    this.setDrawerFieldValue("subUserDrawerBillingEmail", user.BillingEmail || "");
    this.setDrawerFieldValue("subUserDrawerQRCode", user.QRCode || "");
  }

  setDrawerFieldValue(id, value) {
    const field = document.getElementById(id);
    if (!field) return;
    field.value = value === undefined || value === null ? "" : String(value);
  }

  setDrawerCheckboxValue(id, checked) {
    const field = document.getElementById(id);
    if (!field) return;
    field.checked = Boolean(checked);
  }

  getSubUserDrawerAclScope() {
    const field = document.getElementById("subUserDrawerAclScope");
    const scope = String(field?.value || "self").trim().toLowerCase();
    return scope === "tree" || scope === "descendants" ? scope : "self";
  }

  syncSubUserDrawerRecursiveAclState() {
    const isRecursive = this.getSubUserDrawerAclScope() !== "self";
    const group = document.getElementById("subUserDrawerRecursiveAclFields");
    const checkboxes = [
      document.getElementById("subUserDrawerRecursiveAllowModels"),
      document.getElementById("subUserDrawerRecursiveResources"),
    ].filter(Boolean);

    if (group) {
      group.setAttribute("aria-disabled", isRecursive ? "false" : "true");
    }
    checkboxes.forEach((checkbox) => {
      if (!isRecursive) {
        checkbox.checked = false;
      }
      checkbox.disabled = !isRecursive;
    });
  }

  getSubUserDrawerRecursiveAclFields() {
    const fields = [];
    if (document.getElementById("subUserDrawerRecursiveAllowModels")?.checked) {
      fields.push("AllowModels");
    }
    if (document.getElementById("subUserDrawerRecursiveResources")?.checked) {
      fields.push("Resources");
    }
    return fields;
  }

  normalizeRecursiveAclCommand(raw) {
    const trimmed = String(raw || "").trim();
    const tokens = trimmed
      .split(/[,;\s]+/)
      .map((token) => token.trim())
      .filter(Boolean);
    const hasCommandSyntax = tokens.some(
      (token) => token.startsWith("+") || token.startsWith("-") || token === "*" || token === "=",
    );

    if (hasCommandSyntax) return trimmed;

    const entries = tokens.filter((token) => token !== "None");
    return ["-*", ...entries.map((entry) => `+${entry}`)].join(",");
  }

  getSubUserAclScopeLabel(scope) {
    if (scope === "tree") return "Current account and all descendants";
    if (scope === "descendants") return "Descendants only (excluding current account)";
    return "Current account only";
  }

  async fetchSubUserUpdateResponse(id, payload, apiKey, consumeResponse) {
    const controller = new AbortController();
    const timeoutId = setTimeout(() => controller.abort(), 60000);
    try {
      const response = await fetch(this.buildSubUserActionUrl("/x-users", { id }), {
        method: "PUT",
        headers: {
          Authorization: apiKey,
          "Content-Type": "application/json",
        },
        body: JSON.stringify(payload),
        signal: controller.signal,
      });
      return await consumeResponse(response);
    } catch (error) {
      if (error?.name === "AbortError") {
        throw new Error("Update request timed out after 60 seconds. Check the account state before retrying.");
      }
      throw error;
    } finally {
      clearTimeout(timeoutId);
    }
  }

  async requestScopedSubUserAclUpdate(id, payload, operationIsCurrent, apiKey) {
    return this.fetchSubUserUpdateResponse(id, payload, apiKey, async (response) => {
      if (!response.ok) {
        if (!operationIsCurrent()) return null;
        await this.handleErrorResponse(response);
        return null;
      }
      if (!operationIsCurrent()) return null;
      return response.json();
    });
  }

  async updateSubUserFromDrawer() {
    if (!this.currentApiKey) {
      this.showNotification("Please sign in to update sub-accounts", "warning");
      return;
    }

    const id = this.subUserEditingId;
    const user = this.getSubUserById(id);
    const saveBtn = document.getElementById("subUserDrawerSave");
    if (!id || !user || this.subUserDrawerBusy) return;
    const operationApiKey = this.currentApiKey;
    const operationGeneration = this.subUserDrawerGeneration;
    const drawerIsCurrent = () =>
      this.isSubUserDrawerOperationCurrent(operationGeneration, id);
    const operationIsCurrent = () =>
      drawerIsCurrent() && this.currentApiKey === operationApiKey;

    let updates;
    try {
      updates = this.collectSubUserDrawerUpdates(user);
    } catch (error) {
      this.showNotification(error.message || "Invalid field values", "error");
      return;
    }

    const aclScope = this.getSubUserDrawerAclScope();
    let recursiveAclFields = [];
    if (aclScope !== "self") {
      recursiveAclFields = this.getSubUserDrawerRecursiveAclFields();
      if (recursiveAclFields.length === 0) {
        this.showNotification("Select at least one recursive field: Model allowlist or API resource allowlist.", "warning");
        return;
      }

      const selectedFields = new Set(recursiveAclFields);
      const aclFields = {
        AllowModels: {
          id: "subUserDrawerAllowModels",
          label: "Model allowlist",
          original: this.formatAllowSet(user.AllowModels),
        },
        Resources: {
          id: "subUserDrawerResources",
          label: "API resource allowlist",
          original: this.formatAllowSet(user.Resources),
        },
      };
      const otherFields = new Set(
        Object.keys(updates).filter((field) => !selectedFields.has(field)),
      );
      Object.entries(aclFields).forEach(([field, config]) => {
        if (selectedFields.has(field)) return;
        const raw = String(document.getElementById(config.id)?.value || "").trim();
        if (raw !== String(config.original || "").trim()) {
          otherFields.add(field);
        }
      });
      if (otherFields.size > 0) {
        this.showNotification(
          `Recursive requests cannot include unselected or unrelated fields (${Array.from(otherFields).join(", ")}). Save them separately with “Current account only”, or select the corresponding allowlist field.`,
          "warning",
        );
        return;
      }

      updates = {};
      for (const field of recursiveAclFields) {
        const config = aclFields[field];
        const raw = String(document.getElementById(config.id)?.value || "").trim();
        if (!raw) {
          this.showNotification(
            `${config.label} cannot be empty for a recursive update. Use "-*" to deny all, or "*"/"=" to restore inheritance (unrestricted for an owner).`,
            "warning",
          );
          return;
        }
        updates[field] = this.normalizeRecursiveAclCommand(raw);
      }
    }

    if (Object.keys(updates).length === 0) {
      this.showNotification("No changes detected", "info");
      return;
    }

    const drawerStateSignature = this.getSubUserDrawerStateSignature();
    const drawerStateIsCurrent = () =>
      this.getSubUserDrawerStateSignature() === drawerStateSignature;
    this.setSubUserDrawerBusy(true);
    this.setLoadingState(
      saveBtn,
      true,
      aclScope === "self" ? "Updating..." : "Previewing...",
    );

    try {
      if (aclScope !== "self") {
        const scopedPayload = {
          ...updates,
          Scope: aclScope,
          DryRun: true,
        };
        const preview = await this.requestScopedSubUserAclUpdate(
          id,
          scopedPayload,
          operationIsCurrent,
          operationApiKey,
        );
        if (!operationIsCurrent()) return;
        if (!preview) return;
        if (!drawerStateIsCurrent()) {
          this.showNotification("The form changed during preview. This operation was canceled; preview it again.", "warning");
          return;
        }

        const matchedCount = Math.max(0, Number(preview.MatchedCount) || 0);
        const updatedCount = Math.max(0, Number(preview.UpdatedCount) || 0);
        const unchangedCount = Math.max(0, Number(preview.UnchangedCount) || 0);
        const allowModelsUpdatedCount = Math.max(0, Number(preview.AllowModelsUpdatedCount) || 0);
        const resourcesUpdatedCount = Math.max(0, Number(preview.ResourcesUpdatedCount) || 0);
        const rootID = preview.RootID ?? id;
        const selectedLabels = [];
        const commandLines = [];
        const changeLines = [];
        if (recursiveAclFields.includes("AllowModels")) {
          selectedLabels.push("Model allowlist");
          commandLines.push(`Model allowlist command: ${scopedPayload.AllowModels}`);
          changeLines.push(`Estimated model allowlist changes: ${allowModelsUpdatedCount} accounts`);
        }
        if (recursiveAclFields.includes("Resources")) {
          selectedLabels.push("API resource allowlist");
          commandLines.push(`API resource allowlist command: ${scopedPayload.Resources}`);
          changeLines.push(`Estimated API resource allowlist changes: ${resourcesUpdatedCount} accounts`);
        }
        const confirmed = await this.confirmAction({
          title: "Confirm Recursive Model & Resource Update",
          message:
            `Scope: ${this.getSubUserAclScopeLabel(aclScope)}\n` +
            `Fields: ${selectedLabels.join(", ")}\n` +
            `Root account: #${rootID}\n` +
            `${commandLines.join("\n")}\n\n` +
            `${changeLines.join("\n")}\n` +
            `${matchedCount} accounts matched in total; at least one field will change on ${updatedCount}, and all fields will remain unchanged on ${unchangedCount}.\n\n` +
            "The final request recalculates the scope and counts from the latest account tree, so they may differ from this preview.\n" +
            "Apply this update?",
          confirmText: `Apply (${updatedCount})`,
          cancelText: "Cancel",
          variant: "danger",
        });
        if (!operationIsCurrent()) return;
        if (!confirmed) return;
        if (!drawerStateIsCurrent()) {
          this.showNotification("The form changed during confirmation. This operation was canceled; preview it again.", "warning");
          return;
        }

        this.setLoadingState(saveBtn, true, "Updating recursively...");
        const result = await this.requestScopedSubUserAclUpdate(
          id,
          {
            ...scopedPayload,
            DryRun: false,
          },
          operationIsCurrent,
          operationApiKey,
        );
        if (!operationIsCurrent()) return;
        if (!result) return;

        const resultMatched = Math.max(0, Number(result.MatchedCount) || 0);
        const resultUpdated = Math.max(0, Number(result.UpdatedCount) || 0);
        const resultUnchanged = Math.max(0, Number(result.UnchangedCount) || 0);
        const resultAllowModelsUpdated = Math.max(0, Number(result.AllowModelsUpdatedCount) || 0);
        const resultResourcesUpdated = Math.max(0, Number(result.ResourcesUpdatedCount) || 0);
        const fieldResultParts = [];
        if (recursiveAclFields.includes("AllowModels")) {
          fieldResultParts.push(`${resultAllowModelsUpdated} model changes`);
        }
        if (recursiveAclFields.includes("Resources")) {
          fieldResultParts.push(`${resultResourcesUpdated} resource changes`);
        }
        this.setSubUserDrawerBusy(false);
        this.setLoadingState(saveBtn, false);
        this.closeSubUserDrawer();
        await this.loadSubUsersPage(this.subUsersPage, true, { refreshBalance: false });
        this.showNotification(
          `Recursive model and resource update complete: ${resultMatched} matched, ${resultUpdated} changed in at least one field, ${resultUnchanged} unchanged; ${fieldResultParts.join(", ")}`,
          "success",
        );
        return;
      }

      const result = await this.fetchSubUserUpdateResponse(
        id,
        updates,
        operationApiKey,
        async (response) => {
          if (!response.ok) {
            if (!operationIsCurrent()) return null;
            await this.handleErrorResponse(response);
            return null;
          }
          if (!operationIsCurrent()) return null;
          return response.json();
        },
      );
      if (!operationIsCurrent()) return;
      if (!result) return;
      const serverUpdates =
        result && result.User && typeof result.User.Updates === "object"
          ? result.User.Updates
          : null;
      const mergedUpdates = serverUpdates || updates;
      this.applySubUserUpdates(user, mergedUpdates);
      const cachedUser = this.subUsersAll.find(
        (item) => String(item.ID) === String(id),
      );
      if (cachedUser && cachedUser !== user) {
        this.applySubUserUpdates(cachedUser, mergedUpdates);
      }
      const searchStrategy = this.resolveSubUsersSearchStrategy(
        this.subUsersQuery,
      );
      if (searchStrategy.mode === "fuzzy") {
        this.setFilteredSubUsersPage(this.subUsersPage);
      } else if (searchStrategy.mode === "remote") {
        const pageData = await this.fetchSubUsersPageData(this.subUsersPage, {
          filters: searchStrategy.filters,
        });
        if (pageData) {
          this.setSubUsersPageData(pageData.items, {
            page: this.subUsersPage,
            totalCount: pageData.totalCount,
            totalPages: pageData.totalPages,
          });
        }
      }
      if (!operationIsCurrent()) return;
      this.renderSubUsersCards();
      this.updateSubUsersMeta();
      this.invalidateLiveQuotaCache();
      void this.refreshUserBalance({ force: true });
      this.showNotification("Sub-account updated", "success");
      this.setSubUserDrawerBusy(false);
      this.setLoadingState(saveBtn, false);
      this.closeSubUserDrawer();
    } catch (error) {
      if (operationIsCurrent()) {
        this.showNotification(error.message || "Update failed", "error");
      }
    } finally {
      if (drawerIsCurrent()) {
        this.setSubUserDrawerBusy(false);
        this.setLoadingState(saveBtn, false);
      }
    }
  }

  collectSubUserDrawerUpdates(user) {
    const fields = [
      { id: "subUserDrawerEmail", api: "Email", type: "string", label: "Email", original: user.Email || "" },
      { id: "subUserDrawerAlias", api: "Alias", type: "string", label: "Alias", original: user.Alias || "" },
      { id: "subUserDrawerStatus", api: "Status", type: "boolean", label: "Status", original: user.Status === undefined ? true : !!user.Status },
      { id: "subUserDrawerRates", api: "Rates", type: "number", label: "Rate", original: user.Rates },
      { id: "subUserDrawerGear", api: "Gear", type: "number", label: "Gear", original: user.Gear, ownerOnly: true },
      { id: "subUserDrawerLevel", api: "Level", type: "number", label: "Level", original: user.Level, ownerOnly: true },
      { id: "subUserDrawerRole", api: "Role", type: "number", label: "Role", original: user.Role, ownerOnly: true },
      { id: "subUserDrawerFactor", api: "Factor", type: "number", label: "Factor", original: user.Factor, ownerOnly: true },
      { id: "subUserDrawerHardLimit", api: "HardLimit", type: "number", label: "Monthly Limit", original: user.HardLimit },
      { id: "subUserDrawerDailyLimit", api: "DailyLimit", type: "number", label: "Daily Limit", original: user.DailyLimit },
      { id: "subUserDrawerUserLimit", api: "UserLimit", type: "number", label: "Sub-account Limit", original: user.UserLimit },
      { id: "subUserDrawerRPM", api: "RPM", type: "number", label: "RPM", original: user.RPM },
      { id: "subUserDrawerRPH", api: "RPH", type: "number", label: "RPH", original: user.RPH },
      { id: "subUserDrawerRPD", api: "RPD", type: "number", label: "RPD", original: user.RPD },
      { id: "subUserDrawerTPM", api: "TPM", type: "number", label: "TPM", original: user.TPM },
      { id: "subUserDrawerTPH", api: "TPH", type: "number", label: "TPH", original: user.TPH },
      { id: "subUserDrawerTPD", api: "TPD", type: "number", label: "TPD", original: user.TPD },
      { id: "subUserDrawerAllowIPs", api: "AllowIPs", type: "string", label: "Allowed IPs", original: this.formatAllowSet(user.AllowIPs) },
      { id: "subUserDrawerAllowModels", api: "AllowModels", type: "string", label: "Allowed Models", original: this.formatAllowSet(user.AllowModels) },
      { id: "subUserDrawerAllowLevels", api: "AllowLevels", type: "string", label: "Allowed Levels", original: this.formatAllowSet(user.AllowLevels), ownerOnly: true },
      { id: "subUserDrawerResources", api: "Resources", type: "string", label: "Allowed Resources", original: this.formatAllowSet(user.Resources) },
      { id: "subUserDrawerModelMapper", api: "ModelMapper", type: "string", label: "Model Mapper", original: this.formatMapper(user.ModelMapper) },
      { id: "subUserDrawerLevelMapper", api: "LevelMapper", type: "string", label: "Level Mapper", original: this.formatMapper(user.LevelMapper), ownerOnly: true },
      { id: "subUserDrawerModelLimits", api: "ModelLimits", type: "modellimits", label: "Model Limits", original: this.formatModelLimits(user.ModelLimits) },
      { id: "subUserDrawerBillingEmail", api: "BillingEmail", type: "string", label: "Billing Email", original: user.BillingEmail || "" },
      { id: "subUserDrawerQRCode", api: "QRCode", type: "string", label: "QR Code URL", original: user.QRCode || "", clearable: true },
    ];

    const updates = {};

    fields.forEach((field) => {
      if (field.ownerOnly && !this.isOwnerUser) return;
      const input = document.getElementById(field.id);
      if (!input) return;
      const raw = String(input.value || "").trim();

      if (field.type === "boolean") {
        const value = raw === "true";
        if (value !== field.original) {
          updates[field.api] = value;
        }
        return;
      }

      if (!raw) {
        if (field.clearable) {
          const original = String(field.original || "").trim();
          if (original) {
            updates[field.api] = "";
          }
        }
        return;
      }

      const original = String(field.original || "").trim();
      if (field.type === "string" && raw === original) {
        return;
      }

      if (field.api === "Email" && !this.isValidEmail(raw)) {
        throw new Error("Please enter a valid email address");
      }

      if (field.api === "Alias" && !this.isValidAlias(raw)) {
        throw new Error("Alias must be 2-32 characters, use letters, numbers, _ or -, and fit within the system length limit");
      }

      if (field.api === "BillingEmail" && !this.isValidEmailList(raw)) {
        throw new Error("Please enter up to 3 valid billing email addresses separated by commas");
      }

      if (field.type === "number") {
        const value = Number(raw);
        if (!Number.isFinite(value)) {
          throw new Error(`${field.label} must be a number`);
        }
        const originalNumber = Number(field.original);
        if (!Number.isNaN(originalNumber) && value === originalNumber) return;
        updates[field.api] = value;
        return;
      }

      if (field.type === "modellimits") {
        if (raw === original) return;
        updates[field.api] = this.normalizeModelLimitsInput(raw);
        return;
      }

      if (raw === original) return;
      updates[field.api] = raw;
    });

    return updates;
  }

  normalizeModelLimitsInput(raw) {
    const trimmed = raw.trim();
    if (trimmed === "*" || trimmed === "=" || trimmed.startsWith("-")) {
      return trimmed;
    }
    try {
      return JSON.parse(trimmed);
    } catch (error) {
      throw new Error(`Invalid ModelLimits JSON format: ${error.message}`);
    }
  }

  getSubUserById(id) {
    return this.subUsers.find((item) => String(item.ID) === String(id));
  }

  getSubUserDeleteRefreshPage() {
    const totalCount = Number.isFinite(this.subUsersTotalCount)
      ? this.subUsersTotalCount
      : this.subUsers.length;
    const remainingCount = Math.max(0, totalCount - 1);
    const totalPages = Math.max(
      1,
      Math.ceil(remainingCount / this.subUsersPageSize),
    );

    return Math.min(Math.max(1, this.subUsersPage), totalPages);
  }

  buildSubUserDeleteLabel(user) {
    if (!user) return "";
    const parts = [];
    if (user.ID !== undefined && user.ID !== null && user.ID !== "") {
      parts.push(`#${user.ID}`);
    }

    const email = String(user.Email || "").trim();
    if (email) {
      parts.push(email);
    }

    return parts.join(" · ");
  }

  async deleteSubUserFromList(id, button) {
    if (!this.currentApiKey) {
      this.showNotification("Please sign in to delete sub-accounts", "warning");
      return;
    }

    const user = this.getSubUserById(id);
    if (!user) {
      this.showNotification("Sub-account not found", "error");
      return;
    }

    const label = this.buildSubUserDeleteLabel(user) || `#${id}`;
    const confirmed = await this.confirmAction({
      title: "Delete Sub-account",
      message: `Are you sure you want to delete ${label}? This action cannot be undone.`,
      confirmText: "Delete",
      cancelText: "Cancel",
      variant: "danger",
    });

    if (!confirmed) {
      return;
    }

    const targetPage = this.getSubUserDeleteRefreshPage();
    this.setLoadingState(button, true, "Deleting...");

    try {
      const response = await fetch(
        this.buildSubUserActionUrl("/x-users", { id }),
        {
          method: "DELETE",
          headers: { Authorization: this.currentApiKey },
        },
      );

      if (!response.ok) {
        await this.handleErrorResponse(response);
        return;
      }

      this.showNotification("Sub-account deleted", "success");
      this.invalidateLiveQuotaCache();
      await this.loadSubUsersPage(targetPage, true, { refreshBalance: false });
      void this.refreshUserBalance({ force: true });
    } catch (error) {
      this.showNotification(error.message || "Delete failed", "error");
    } finally {
      this.setLoadingState(button, false);
    }
  }

  buildSubUserDisplayLabel(user) {
    if (!user) return "";
    const parts = [];
    if (user.ID !== undefined && user.ID !== null && user.ID !== "") {
      parts.push(`#${user.ID}`);
    }
    const email = String(user.Email || "").trim();
    if (email) parts.push(email);
    const name = String(user.Name || user.name || "").trim();
    if (name) parts.push(name);
    return parts.join(" · ");
  }

  formatSignedQuotaCurrency(value) {
    const amount = this.toNumber(value);
    if (amount === 0) return this.formatQuotaCurrency(0);
    const formatted = this.formatQuotaCurrency(Math.abs(amount));
    return amount > 0 ? `+${formatted}` : `-${formatted}`;
  }

  getBatchCreditStatusLabel(status) {
    switch (status) {
      case "applied":
        return "Applied";
      case "skipped_parent_insufficient":
        return "Parent Low";
      case "skipped_child_insufficient":
        return "Child Low";
      case "skipped_parent_gear":
        return "Gear Low";
      case "skipped_invalid_rate":
        return "Rate Error";
      case "skipped_level_mismatch":
        return "Level Mismatch";
      case "skipped_invalid_credit_state":
        return "Credit Error";
      case "skipped_forbidden":
        return "Forbidden";
      case "skipped_not_found":
        return "Missing";
      default:
        return "Skipped";
    }
  }

  renderBatchCreditResultTarget(item) {
    if (!item || typeof item !== "object") return "-";
    const parts = [];
    if (item.ID !== undefined && item.ID !== null) {
      parts.push(`#${item.ID}`);
    }
    const email = String(item.Email || "").trim();
    if (email) parts.push(email);
    const name = String(item.Name || "").trim();
    if (name) parts.push(name);
    return parts.join(" · ") || "-";
  }

  renderBatchSubUserCreditPreview(result, container, { final = false } = {}) {
    if (!container) return;
    if (!result || typeof result !== "object") {
      container.innerHTML = "";
      return;
    }

    const results = Array.isArray(result.Results) ? result.Results : [];
    const visibleResults = results.slice(0, 12);
    const rows = visibleResults.map((item) => {
      const status = String(item.Status || "skipped");
      const statusClass = status === "applied" ? "applied" : "skipped";
      const message = String(item.Message || this.getBatchCreditStatusLabel(status));
      return `
        <div class="batch-credit-result-row" title="${this.escapeHtml(message)}">
          <div class="batch-credit-result-target">${this.escapeHtml(this.renderBatchCreditResultTarget(item))}</div>
          <span class="batch-credit-status ${statusClass}">${this.escapeHtml(this.getBatchCreditStatusLabel(status))}</span>
          <span>${this.escapeHtml(this.formatSignedQuotaCurrency(item.CreditGranted || 0))}</span>
        </div>
      `;
    });
    if (results.length > visibleResults.length) {
      rows.push(`
        <div class="batch-credit-result-more">${results.length - visibleResults.length} more results hidden</div>
      `);
    }

    container.innerHTML = `
      <div class="batch-credit-preview">
        <div class="batch-credit-preview-summary">
          <div class="batch-credit-preview-stat">
            <div class="batch-credit-preview-label">${final ? "Final applied" : "Estimated applied"}</div>
            <div class="batch-credit-preview-value">${Number(result.AppliedCount || 0)} / ${Number(result.RequestedCount || 0)}</div>
          </div>
          <div class="batch-credit-preview-stat">
            <div class="batch-credit-preview-label">Skipped accounts</div>
            <div class="batch-credit-preview-value">${Number(result.SkippedCount || 0)}</div>
          </div>
          <div class="batch-credit-preview-stat">
            <div class="batch-credit-preview-label">Sub-account total delta</div>
            <div class="batch-credit-preview-value">${this.escapeHtml(this.formatSignedQuotaCurrency(result.TotalChildDelta || 0))}</div>
          </div>
          <div class="batch-credit-preview-stat">
            <div class="batch-credit-preview-label">Parent account delta</div>
            <div class="batch-credit-preview-value">${this.escapeHtml(this.formatSignedQuotaCurrency(result.TotalParentDelta || 0))}</div>
          </div>
        </div>
        <div class="batch-credit-result-list">
          ${rows.length ? rows.join("") : '<div class="batch-credit-result-more">No matching sub-accounts</div>'}
        </div>
      </div>
    `;
  }

  async buildBatchSubUserCreditTargetPayload() {
    const searchStrategy = this.resolveSubUsersSearchStrategy(this.subUsersQuery);
    const payload = { Order: "id_desc" };
    let targetLabel = "All descendant sub-accounts";

    if (searchStrategy.mode === "remote" && searchStrategy.filters) {
      const filters = {};
      searchStrategy.filters.forEach((value, key) => {
        filters[key] = value;
      });
      payload.Filters = filters;
      targetLabel = `Current filter (${Array.from(searchStrategy.filters.entries()).map(([key, value]) => `${key}=${value}`).join(", ")})`;
    } else if (searchStrategy.mode === "fuzzy") {
      const allUsers = await this.ensureSubUsersSearchCache();
      if (!allUsers) {
        throw new Error("Unable to load current filter results");
      }
      const filteredUsers = this.filterSubUsersByQuery(allUsers, this.subUsersQuery);
      payload.IDs = filteredUsers
        .map((user) => Number(user.ID))
        .filter((id) => Number.isFinite(id) && id > 0);
      targetLabel = `Current fuzzy filter (${payload.IDs.length} accounts)`;
    } else if (Number.isFinite(this.subUsersTotalCount) && this.subUsersTotalCount > 0) {
      targetLabel = `All descendant sub-accounts (about ${this.subUsersTotalCount})`;
    }

    return { payload, targetLabel };
  }

  async submitBatchSubUserCredit(payload) {
    const response = await fetch(new URL("/x-users/batch-credit", this.BASE_URL).toString(), {
      method: "POST",
      headers: {
        Authorization: this.currentApiKey,
        "Content-Type": "application/json",
      },
      body: JSON.stringify(payload),
    });

    if (!response.ok) {
      await this.handleErrorResponse(response);
      return null;
    }

    return response.json();
  }

  async openBatchSubUserCreditModal() {
    if (!this.currentApiKey) {
      this.showNotification("Sign in before batch adjusting credits", "warning");
      return;
    }

    const refreshedProfile = await this.refreshCreditBalanceSnapshots();
    if (!refreshedProfile) {
      this.showNotification("Unable to refresh the main account credit. Please try again.", "error");
      return;
    }

    const allowManualFunding = this.isFundingOwner;
    const assignableCreditWindow = this.getAssignableCreditWindow();
    const defaultDays = assignableCreditWindow?.defaultDays ?? RECHARGE_DEFAULT_DAYS;
    const fundingTypeField = allowManualFunding
      ? `
              <div class="form-group">
                <label class="form-label">Credit Type</label>
                <select name="fundingType" class="form-input">
                  <option value="payg">Add-on credits</option>
                  <option value="subscription">Subscription credits</option>
                </select>
              </div>
        `
      : "";

    const returnFocus = document.activeElement;
    const modal = document.createElement("div");
    modal.className = "modal";
    modal.setAttribute("role", "dialog");
    modal.setAttribute("aria-modal", "true");
    modal.setAttribute("aria-labelledby", "batch-credit-modal-title");
    modal.innerHTML = `
      <div class="modal-content subuser-credit-modal-content">
        <div class="modal-header">
          <h3 id="batch-credit-modal-title" class="modal-title">Batch Adjust Credits</h3>
          <button class="modal-close" type="button" data-batch-credit-close aria-label="Close">
            <svg class="w-6 h-6" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-hidden="true">
              <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M6 18L18 6M6 6l12 12"></path>
            </svg>
          </button>
        </div>
        <form>
          <div class="modal-body">
            <div class="subuser-credit-target" data-batch-credit-target>Current sub-account list filter will be used</div>
            <div class="subuser-credit-form-grid">
              <div class="form-group">
                <label class="form-label required">CreditGranted</label>
                <input name="amount" type="number" step="0.01" required class="form-input" placeholder="Positive grants, negative reclaims" />
              </div>
              ${fundingTypeField}
              <div class="form-group">
                <label class="form-label">Valid Days</label>
                <input name="days" type="number" step="any" max="${RECHARGE_MAX_DAYS}" class="form-input" value="${this.escapeHtml(String(defaultDays))}" />
              </div>
            </div>
            <p class="subuser-credit-form-hint">Positive values are fully granted in list order; when parent balance is insufficient, remaining accounts are skipped. Negative values reclaim a full amount from each sub-account; accounts with insufficient balance are skipped. For non-owners, leaving validity empty preserves each source card's expiry.</p>
            <div data-batch-credit-preview></div>
          </div>
          <div class="modal-actions">
            <button type="button" class="btn-outline" data-batch-credit-close>Cancel</button>
            <button type="submit" class="btn-outline" data-batch-credit-preview-btn>Preview</button>
            <button type="button" class="btn-warning" data-batch-credit-confirm disabled>Confirm</button>
          </div>
        </form>
      </div>
    `;
    document.body.appendChild(modal);

    const form = modal.querySelector("form");
    const amountInput = modal.querySelector('input[name="amount"]');
    const daysInput = modal.querySelector('input[name="days"]');
    const fundingTypeInput = modal.querySelector('select[name="fundingType"]');
    const previewContainer = modal.querySelector("[data-batch-credit-preview]");
    const targetEl = modal.querySelector("[data-batch-credit-target]");
    const previewBtn = modal.querySelector("[data-batch-credit-preview-btn]");
    const confirmBtn = modal.querySelector("[data-batch-credit-confirm]");
    let lastPayload = null;
    let daysExplicit = false;
    let closed = false;

    const cleanup = () => {
      if (closed) return;
      closed = true;
      document.removeEventListener("keydown", onKeydown);
      modal.remove();
      if (returnFocus?.isConnected && typeof returnFocus.focus === "function") {
        returnFocus.focus();
      }
    };

    const close = () => cleanup();
    const onKeydown = (event) => {
      this.trapDialogFocus(event, modal);
      if (event.key === "Escape") {
        event.preventDefault();
        close();
      }
    };

    const invalidatePreview = () => {
      lastPayload = null;
      if (confirmBtn) confirmBtn.disabled = true;
      if (previewContainer) previewContainer.innerHTML = "";
    };

    const collectPayload = async (dryRun) => {
      const amount = Number(amountInput.value);
      if (!Number.isFinite(amount) || amount === 0) {
        this.showNotification("Enter a non-zero CreditGranted value", "warning");
        amountInput.focus();
        return null;
      }

      const daysRaw = String(daysInput.value || "").trim();
      let days = defaultDays;
      if (daysRaw) {
        days = Number(daysRaw);
        if (!Number.isFinite(days) || days <= 0 || days > RECHARGE_MAX_DAYS) {
          this.showNotification(
            `Valid days must be greater than 0 and no more than ${RECHARGE_MAX_DAYS}`,
            "warning",
          );
          daysInput.focus();
          return null;
        }
      }

      const target = await this.buildBatchSubUserCreditTargetPayload();
      if (targetEl) targetEl.textContent = target.targetLabel;
      const payload = {
        ...target.payload,
        CreditGranted: amount,
        DryRun: dryRun,
      };
      const shouldSendDays = Boolean(
        amount > 0 && (allowManualFunding || (daysExplicit && daysRaw)),
      );
      if (amount > 0) {
        payload.DaysExplicit = shouldSendDays;
      }
      if (shouldSendDays) {
        payload.Days = days;
      }
      if (allowManualFunding && fundingTypeInput) {
        payload.FundingType = String(fundingTypeInput.value || "payg");
      }
      return payload;
    };

    modal.addEventListener("click", (event) => {
      if (event.target === modal || event.target.closest("[data-batch-credit-close]")) {
        close();
      }
    });

    if (amountInput) amountInput.addEventListener("input", invalidatePreview);
    if (daysInput) {
      daysInput.addEventListener("input", () => {
        daysExplicit = true;
        invalidatePreview();
      });
    }
    if (fundingTypeInput) {
      fundingTypeInput.addEventListener("input", invalidatePreview);
      fundingTypeInput.addEventListener("change", invalidatePreview);
    }

    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      this.setLoadingState(previewBtn, true, "Previewing...");
      try {
        const payload = await collectPayload(true);
        if (!payload) return;
        const result = await this.submitBatchSubUserCredit(payload);
        if (!result) return;
        lastPayload = { ...payload, DryRun: false };
        this.renderBatchSubUserCreditPreview(result, previewContainer);
        if (confirmBtn) confirmBtn.disabled = Number(result.AppliedCount || 0) <= 0;
      } catch (error) {
        this.showNotification(error.message || "Batch credit preview failed", "error");
      } finally {
        this.setLoadingState(previewBtn, false);
      }
    });

    confirmBtn.addEventListener("click", async () => {
      if (!lastPayload) return;
      this.setLoadingState(confirmBtn, true, "Applying...");
      let completed = false;
      try {
        const result = await this.submitBatchSubUserCredit(lastPayload);
        if (!result) return;
        this.renderBatchSubUserCreditPreview(result, previewContainer, { final: true });
        completed = true;
        void this.refreshCreditBalanceSnapshots();
        await this.loadSubUsersPage(this.subUsersPage, true);
        void this.refreshUserBalance({ force: true });
        this.showNotification("Batch credit adjustment complete", "success");
      } catch (error) {
        this.showNotification(error.message || "Batch credit adjustment failed", "error");
      } finally {
        this.setLoadingState(confirmBtn, false);
        if (completed) {
          confirmBtn.disabled = true;
          lastPayload = null;
        }
      }
    });

    document.addEventListener("keydown", onKeydown);
    requestAnimationFrame(() => {
      if (modal.isConnected) amountInput.focus();
    });
  }

  async promptSubUserCreditAdjustment(user, direction) {
    const isDecrease = direction === "decrease";
    const allowManualFunding = this.isFundingOwner;
    let assignableCreditWindow = null;
    if (!isDecrease) {
      const refreshedProfile = await this.refreshCreditBalanceSnapshots();
      if (!refreshedProfile) {
        this.showNotification(
          "Unable to refresh the main account credit. Please try again.",
          "error",
        );
        return null;
      }
      assignableCreditWindow = this.getAssignableCreditWindow();
    }
    const defaultDays = isDecrease
      ? RECHARGE_MAX_DAYS
      : assignableCreditWindow?.defaultDays ?? RECHARGE_DEFAULT_DAYS;
    const hintText = isDecrease
      ? "The amount will be submitted as a negative credit adjustment."
      : assignableCreditWindow?.hasCredit
      ? `Credit will be transferred from the main account. Leaving validity empty preserves each source card's expiry; the latest source card has about ${assignableCreditWindow.label} remaining.`
      : "Credit will be transferred from the main account. Leaving validity empty preserves each source card's expiry.";
    const fundingTypeField = allowManualFunding
      ? `
              <div class="form-group">
                <label class="form-label">Credit Type</label>
                <select name="fundingType" class="form-input">
                  <option value="payg">Pay-as-you-go</option>
                  <option value="subscription">Subscription</option>
                </select>
              </div>
        `
      : "";
    const returnFocus = document.activeElement;
    const modal = document.createElement("div");
    modal.className = "modal";
    modal.setAttribute("role", "dialog");
    modal.setAttribute("aria-modal", "true");
    modal.setAttribute("aria-labelledby", "credit-adjust-modal-title");
    modal.innerHTML = `
      <div class="modal-content subuser-credit-modal-content">
        <div class="modal-header">
          <h3 id="credit-adjust-modal-title" class="modal-title">${isDecrease ? "Reduce Sub-account Credit" : "Add Sub-account Credit"}</h3>
          <button class="modal-close" type="button" data-credit-adjust-close aria-label="Close">
            <svg class="w-6 h-6" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-hidden="true">
              <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M6 18L18 6M6 6l12 12"></path>
            </svg>
          </button>
        </div>
        <form>
          <div class="modal-body">
            <div class="subuser-credit-target">${this.escapeHtml(this.buildSubUserDisplayLabel(user) || "Current sub-account")}</div>
            <div class="subuser-credit-form-grid">
              <div class="form-group">
                <label class="form-label required">Amount</label>
                <input name="amount" type="number" min="0.01" step="0.01" required class="form-input" placeholder="Enter a positive amount" />
              </div>
              ${fundingTypeField}
              <div class="form-group">
                <label class="form-label">Valid Days</label>
                <input name="days" type="number" step="any" max="${RECHARGE_MAX_DAYS}" class="form-input" value="${this.escapeHtml(String(defaultDays))}" />
              </div>
            </div>
            <p class="subuser-credit-form-hint">${this.escapeHtml(hintText)}</p>
          </div>
          <div class="modal-actions">
            <button type="button" class="btn-outline" data-credit-adjust-close>Cancel</button>
            <button type="submit" class="${isDecrease ? "btn-danger" : "btn-success"}">${isDecrease ? "Confirm Deduction" : "Confirm Recharge"}</button>
          </div>
        </form>
      </div>
    `;
    document.body.appendChild(modal);

    return new Promise((resolve) => {
      const form = modal.querySelector("form");
      const amountInput = modal.querySelector('input[name="amount"]');
      const daysInput = modal.querySelector('input[name="days"]');
      const fundingTypeInput = modal.querySelector('select[name="fundingType"]');
      let settled = false;
      let daysExplicit = false;

      const cleanup = (value) => {
        if (settled) return;
        settled = true;
        document.removeEventListener("keydown", onKeydown);
        modal.remove();
        if (returnFocus?.isConnected && typeof returnFocus.focus === "function") {
          returnFocus.focus();
        }
        resolve(value);
      };

      const close = () => cleanup(null);

      const onKeydown = (event) => {
        this.trapDialogFocus(event, modal);
        if (event.key === "Escape") {
          event.preventDefault();
          close();
        }
      };

      modal.addEventListener("click", (event) => {
        if (event.target === modal || event.target.closest("[data-credit-adjust-close]")) {
          close();
        }
      });

      daysInput.addEventListener("input", () => {
        daysExplicit = true;
      });

      form.addEventListener("submit", (event) => {
        event.preventDefault();
        const amount = Number(amountInput.value);
        if (!Number.isFinite(amount) || amount <= 0) {
          this.showNotification("Enter an amount greater than 0", "warning");
          amountInput.focus();
          return;
        }

        const daysRaw = String(daysInput.value || "").trim();
        let days = defaultDays;
        if (daysRaw) {
          days = Number(daysRaw);
          if (!Number.isFinite(days) || days <= 0 || days > RECHARGE_MAX_DAYS) {
            this.showNotification(
              `Valid days must be greater than 0 and no more than ${RECHARGE_MAX_DAYS}`,
              "warning",
            );
            daysInput.focus();
            return;
          }
        }

        cleanup({
          amount,
          days,
          daysExplicit: allowManualFunding || (daysExplicit && Boolean(daysRaw)),
          fundingType: allowManualFunding && fundingTypeInput
            ? String(fundingTypeInput.value || "payg")
            : "",
        });
      });

      document.addEventListener("keydown", onKeydown);
      requestAnimationFrame(() => {
        if (modal.isConnected) amountInput.focus();
      });
    });
  }

  async adjustSubUserCreditFromList(id, direction, button) {
    if (!this.currentApiKey) {
      this.showNotification("Please log in before adjusting credit", "warning");
      return;
    }

    const user = this.getSubUserById(id);
    if (!user) {
      this.showNotification("Sub-account not found", "error");
      return;
    }

    const adjustment = await this.promptSubUserCreditAdjustment(user, direction);
    if (!adjustment) return;

    const isDecrease = direction === "decrease";
    const data = {
      CreditGranted: isDecrease ? -adjustment.amount : adjustment.amount,
    };
    if (!isDecrease) {
      data.DaysExplicit = Boolean(adjustment.daysExplicit);
    }
    if (adjustment.daysExplicit) {
      data.Days = adjustment.days;
    }
    if (adjustment.fundingType) {
      data.FundingType = adjustment.fundingType;
    }

    this.setLoadingState(button, true, isDecrease ? "Deducting..." : "Recharging...");

    try {
      const response = await fetch(this.buildSubUserActionUrl("/x-users", { id }), {
        method: "PUT",
        headers: {
          Authorization: this.currentApiKey,
          "Content-Type": "application/json",
        },
        body: JSON.stringify(data),
      });

      if (!response.ok) {
        await this.handleErrorResponse(response);
        return;
      }

      const result = await response.json();
      const serverUpdates =
        result && result.User && typeof result.User.Updates === "object"
          ? result.User.Updates
          : null;
      const mergedUpdates = serverUpdates || data;
      this.applySubUserUpdates(user, mergedUpdates);
      const cachedUser = this.subUsersAll.find(
        (item) => String(item.ID) === String(id),
      );
      if (cachedUser && cachedUser !== user) {
        this.applySubUserUpdates(cachedUser, mergedUpdates);
      }
      this.renderSubUsersCards();
      this.updateSubUsersMeta();
      void this.refreshCreditBalanceSnapshots();
      void this.refreshUserBalance({ force: true });
      this.showNotification(isDecrease ? "Sub-account deducted" : "Sub-account recharged", "success");
    } catch (error) {
      this.showNotification(error.message || "Credit adjustment failed", "error");
    } finally {
      this.setLoadingState(button, false);
    }
  }

  applySubUserUpdates(user, updates) {
    const map = {
      Email: "Email",
      Alias: "Alias",
      Status: "Status",
      Rates: "Rates",
      Gear: "Gear",
      Level: "Level",
      Role: "Role",
      Factor: "Factor",
      HardLimit: "HardLimit",
      DailyLimit: "DailyLimit",
      UserLimit: "UserLimit",
      RPM: "RPM",
      RPH: "RPH",
      RPD: "RPD",
      TPM: "TPM",
      TPH: "TPH",
      TPD: "TPD",
      AllowIPs: "AllowIPs",
      AllowModels: "AllowModels",
      AllowLevels: "AllowLevels",
      Resources: "Resources",
      ModelMapper: "ModelMapper",
      LevelMapper: "LevelMapper",
      ModelLimits: "ModelLimits",
      BillingEmail: "BillingEmail",
      QRCode: "QRCode",
      CreditBalance: "CreditBalance",
      CreditGranted: "CreditGranted",
      ChargeAmount: "ChargeAmount",
      CreditUsed: "CreditUsed",
    };

    Object.entries(updates).forEach(([apiField, value]) => {
      const target = map[apiField];
      if (!target) return;
      user[target] = value;
    });
  }

  formatSubUserInputValue(value) {
    if (value === null || value === undefined) return "";
    return String(value);
  }

  formatAllowSet(value) {
    if (!value) return "";
    if (Array.isArray(value)) {
      return value.join(", ");
    }
    if (typeof value === "object") {
      const keys = this.sortKeys(Object.keys(value));
      return keys.join(", ");
    }
    if (typeof value === "string") {
      return value;
    }
    return "";
  }

  formatMapper(value) {
    if (!value) return "";
    if (typeof value === "string") return value;
    if (typeof value !== "object") return "";
    const keys = this.sortKeys(Object.keys(value));
    return keys.map((key) => `${key}=${value[key]}`).join(", ");
  }

  formatModelLimits(value) {
    if (!value) return "";
    if (typeof value === "string") return value;
    if (typeof value !== "object") return "";
    if (Object.keys(value).length === 0) return "";
    return JSON.stringify(value, null, 2);
  }

  sortKeys(keys) {
    return keys.sort((a, b) => {
      const numA = Number(a);
      const numB = Number(b);
      if (!Number.isNaN(numA) && !Number.isNaN(numB)) {
        return numA - numB;
      }
      return String(a).localeCompare(String(b));
    });
  }

  formatSubUserValue(value) {
    if (value === null || value === undefined || value === "") return "-";
    return this.escapeHtml(String(value));
  }

  async handleDelete(e) {
    e.preventDefault();
    const formData = new FormData(e.target);
    const name = formData.get("name").trim();
    if (!name) {
      this.showNotification("Please enter sub-account identifier", "error");
      return;
    }
    const confirmed = await this.confirmAction({
      title: "Delete Sub-account",
      message: `Are you sure you want to delete sub-account "${name}"? This action cannot be undone!`,
      confirmText: "Confirm Delete",
      cancelText: "Cancel",
      variant: "danger",
    });

    if (!confirmed) {
      return;
    }

    await this.submitRequest(
      this.buildSubUserActionUrl("/x-users", { identifier: name }),
      "DELETE",
      null,
      e.target,
    );
  }

  async submitRequest(url, method, data, form) {
    const submitButton = form.querySelector('button[type="submit"]');
    this.setLoadingState(submitButton, true, "Processing...");
    try {
      const options = {
        method,
        headers: { Authorization: this.currentApiKey },
      };
      if (data) {
        options.headers["Content-Type"] = "application/json";
        options.body = JSON.stringify(data);
      }
      const response = await fetch(url, options);
      if (!response.ok) {
        await this.handleErrorResponse(response);
        return;
      }
      const result = await response.json();
      const mutatesUsers = method !== "GET" && url.includes("/x-users");
      if (mutatesUsers) {
        this.subUsersLoaded = false;
        this.invalidateSubUsersSearchCache({ clearData: true });
        void this.refreshCreditBalanceSnapshots();
        void this.refreshUserBalance({ force: true });
      }
      this.showModal(result);
      form.reset();
      this.updateAllApiExamples();
      this.showNotification("Operation successful", "success");
    } catch (error) {
      this.showNotification(error.message || "Operation failed", "error");
    } finally {
      this.setLoadingState(submitButton, false);
    }
  }

  async handleErrorResponse(response) {
    if (response.status === 401) {
      this.handleLogout({ notice: "Login expired, please log in again" });
      return;
    }
    let errorMessage = `Request failed (${response.status})`;
    try {
      const rawBody = (await response.text()).trim();
      if (rawBody) {
        let parsedBody = null;
        try {
          parsedBody = JSON.parse(rawBody);
        } catch {}

        const structuredMessage =
          parsedBody && typeof parsedBody === "object"
            ? parsedBody.message || parsedBody.error
            : typeof parsedBody === "string"
              ? parsedBody
              : "";
        const serverMessage =
          typeof structuredMessage === "string" && structuredMessage.trim()
            ? structuredMessage.trim()
            : rawBody;
        errorMessage = serverMessage.slice(0, 2000);
      }
    } catch (error) {
      if (error?.name === "AbortError") throw error;
    }
    throw new Error(errorMessage);
  }

  showModal(data) {
    const modal = document.getElementById("resultModal");
    const content = document.getElementById("resultContent");
    const title = modal?.querySelector(".modal-title");
    const secretKeyContainer = document.getElementById("secretKeyContainer");
    const secretKeyValue = document.getElementById("secretKeyValue");
    const nonRootHint = document.getElementById("nonRootHint");
    const secretKeyTitle = secretKeyContainer?.querySelector(".secret-key-title");
    const secretKeyHint = secretKeyContainer?.querySelector(".secret-key-hint");

    const isCreateResult =
      data &&
      data.Action === "add" &&
      data.User &&
      typeof data.User === "object";
    const rotatedKey = String(data?.rotate?.key || "").trim();
    const isRotateResult = Boolean(data?.success && data?.rotate && rotatedKey);
    const updates =
      isCreateResult && data.User && typeof data.User.Updates === "object"
        ? data.User.Updates
        : null;

    if (title) {
      title.textContent = isCreateResult
        ? "Sub-account Created"
        : isRotateResult
          ? "API Key Regenerated"
          : "Operation Result";
    }
    if (secretKeyContainer) {
      secretKeyContainer.classList.add("hidden");
    }
    if (nonRootHint) {
      nonRootHint.classList.add("hidden");
    }
    if (secretKeyTitle) {
      secretKeyTitle.textContent = isRotateResult ? "New API Key" : "Sub-account API Key";
    }
    if (secretKeyHint) {
      secretKeyHint.textContent = isRotateResult
        ? "Copy it now and update your local tool configuration. The old key is already invalid."
        : "Keep this key safe. It is used for sub-account API authentication.";
    }

    if (content) {
      if (isRotateResult) {
        const rotate = data.rotate || {};
        const summary = [
          "Your API Key was regenerated. The old key is already invalid.",
          `Account: ${rotate.name || "-"}`,
          `Email: ${rotate.email || "-"}`,
          "Copy the new key below and update Codex, Claude Code, or OpenCode.",
        ];
        content.textContent = summary.join("\n");
      } else if (isCreateResult && updates) {
        const summary = [
          "Sub-account created successfully. A unique system identifier was generated automatically.",
          `System identifier: ${updates.Name || "-"}`,
          `Email: ${updates.Email || "-"}`,
          `User ID: ${data.User.ID || "-"}`,
          `Initial credit: ${updates.CreditGranted ?? "-"}`,
        ];
        content.textContent = summary.join("\n");
      } else {
        content.textContent = JSON.stringify(data, null, 2);
      }
    }

    if (secretKeyValue) {
      secretKeyValue.textContent = "";
    }
    if (isRotateResult && secretKeyValue) {
      secretKeyValue.textContent = rotatedKey;
      if (secretKeyContainer) {
        secretKeyContainer.classList.remove("hidden");
      }
    } else if (isCreateResult && secretKeyValue && data.User.SecretKey) {
      secretKeyValue.textContent = String(data.User.SecretKey);
      if (secretKeyContainer) {
        secretKeyContainer.classList.remove("hidden");
      }
    } else if (isCreateResult && nonRootHint) {
      nonRootHint.classList.remove("hidden");
    }
    this.showResultModal(modal);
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

  async copySecretKey() {
    const secretKey = document.getElementById("secretKeyValue").textContent;
    await this.copyToClipboard(secretKey);
  }

  async loadBilling(forceRefresh = false) {
    const loadingEl = document.getElementById("billingLoading");
    const errorEl = document.getElementById("billingError");
    const contentEl = document.getElementById("billingContent");
    const refreshBtn = document.getElementById("refreshBilling");

    if (!loadingEl || !errorEl || !contentEl) {
      return;
    }

    if (!this.currentApiKey) {
      this.showNotification(
        "Please sign in to view billing analytics",
        "warning",
      );
      return;
    }

    this.ensureBillingRangeDefaults();

    if (this.billingData && !forceRefresh) {
      this.renderBilling(this.billingData);
      loadingEl.classList.add("hidden");
      errorEl.classList.add("hidden");
      contentEl.classList.remove("hidden");
      return;
    }

    loadingEl.classList.remove("hidden");
    errorEl.classList.add("hidden");
    contentEl.classList.add("hidden");
    // Only the latest request may install its bill.
    const requestSeq = (this.billingRequestSeq = (this.billingRequestSeq || 0) + 1);


    if (refreshBtn) {
      this.setLoadingState(refreshBtn, true, "Refreshing...");
    }

    try {
      const url = new URL("/x-bill", this.BASE_URL);
      if (this.billingRange) {
        url.searchParams.set("start", this.billingRange.start);
        url.searchParams.set("end", this.billingRange.end);
      }

      const response = await fetch(url.toString(), {
        headers: { Authorization: `Bearer ${this.currentApiKey}` },
      });

      if (!response.ok) {
        throw new Error(`Failed to fetch billing data (${response.status})`);
      }

      const data = await response.json();
      if (requestSeq !== this.billingRequestSeq) return;
      this.billingData = data || {};
      this.renderBilling(this.billingData);
      contentEl.classList.remove("hidden");
    } catch (error) {
      if (requestSeq !== this.billingRequestSeq) return;
      const message = error.message || "Failed to load billing data";
      const errorText = document.getElementById("billingErrorMessage");
      if (errorText) {
        errorText.textContent = message;
      }
      errorEl.classList.remove("hidden");
      this.showNotification(message, "error");
    } finally {
      // A superseded request leaves the loading state to its successor.
      if (requestSeq === this.billingRequestSeq) {
        loadingEl.classList.add("hidden");
        if (refreshBtn) {
          this.setLoadingState(refreshBtn, false);
        }
      }
    }
  }

  renderBilling(billing) {
    if (!billing) {
      return;
    }
    // The page still shows this bill; leaving the tab dropped only its charts.
    if (this.renderedBilling === billing) {
      void this.renderInsightCharts(billing);
      return;
    }


    const dailyCosts = Array.isArray(billing.daily_costs)
      ? [...billing.daily_costs]
      : [];

    dailyCosts.sort(
      (a, b) => this.parseBillingDate(a) - this.parseBillingDate(b),
    );
    const timelineCosts = [...dailyCosts].sort(
      (a, b) => this.parseBillingDate(b) - this.parseBillingDate(a),
    );

    const totals = this.computeBillingTotals(billing, dailyCosts);
    const summaryModels = this.prepareModelSummary(billing, totals);

    this.updateBillingHeader(totals);
    this.updateInsightTrendVisibility(dailyCosts);
    this.renderBillingSummary(totals);
    this.renderBillingTopModels(summaryModels, totals);
    this.renderBillingModelTable(summaryModels, totals);

    const users = Array.isArray(billing.usage_users)
      ? [...billing.usage_users]
      : [];
    this.renderBillingUsersTable(users, totals);
    this.renderBillingDailyTimeline(timelineCosts, billing);

    const modelBadge = document.getElementById("billingModelCount");
    if (modelBadge) {
      modelBadge.textContent = summaryModels.length
        ? `${summaryModels.length} models`
        : "No model data";
    }

    const userBadge = document.getElementById("billingUserCount");
    if (userBadge) {
      userBadge.textContent = users.length
        ? `${users.length} active users`
        : "No user data";
    }

    this.renderedBilling = billing;
    void this.renderInsightCharts(billing);
  }

  async renderInsightCharts(billing) {
    try {
      await Promise.all([
        this.loadChartLibrary(),
        this.loadLazyScript("insight-charts"),
      ]);
    } catch (error) {
      console.error(error);
      return;
    }
    // Another bill, or another tab, has taken over while the scripts were loading.
    if (this.billingData !== billing || this.currentTab !== "insight") return;

    this.insightCharts ||= new InsightCharts();
    this.insightCharts.initCharts(billing);
  }

  updateInsightTrendVisibility(dailyCosts = []) {
    const showTrendCharts = this.getBillingRangeDayCount(dailyCosts) > 1;
    const container = document.querySelector(
      "#insightTab .insight-charts-grid",
    );
    if (!container) {
      return;
    }

    const trendChart = container.querySelector(".trend-chart");
    const dailyChart = container.querySelector(".daily-trend-chart");

    [trendChart, dailyChart].forEach((chart) => {
      if (!chart) {
        return;
      }
      chart.classList.toggle("hidden", !showTrendCharts);
    });
  }

  updateBillingHeader(totals) {
    const asOfEl = document.getElementById("billingAsOf");
    if (asOfEl) {
      const refreshed = this.formatDateTime(new Date());
      const rangeText =
        this.billingRange && this.billingRange.start && this.billingRange.end
          ? `${this.billingRange.start} to ${this.billingRange.end}`
          : totals.dateLabel;
      const requestText =
        totals.totalRequests > 0
          ? ` · Total requests ${this.formatNumber(totals.totalRequests, "limit")}`
          : "";
      asOfEl.textContent = `Range: ${rangeText}${requestText} · Refreshed at ${refreshed}`;
    }
  }

  computeBillingTotals(billing, dailyCosts) {
    const tokenSummary = this.getTokenSummary(billing);
    const totals = {
      totalCost: this.toNumber(billing.total_credit_used),
      totalRequests: this.toNumber(billing.total_requests),
      totalQueryN: this.toNumber(billing.total_query_n),
      totalPrompt: tokenSummary.inputTotal,
      totalCompletion: tokenSummary.outputTotal,
      totalReasoning: tokenSummary.reasoningOutput,
      totalImageN: this.toNumber(billing.total_image_n),
      cacheRead: tokenSummary.cacheRead,
      cacheCreate: tokenSummary.cacheWrite,
      cachedPromptTokens: tokenSummary.cacheRead,
      reasoningTokens: tokenSummary.reasoningOutput,
      totalTokens: tokenSummary.processedTotal,
      totalCacheTokens: tokenSummary.cacheRelated,
      cacheDisplay: this.formatCacheReadWriteSummary(tokenSummary),
      dateLabel: this.buildRangeLabel(dailyCosts),
    };

    totals.rangeDays = this.getBillingRangeDayCount(dailyCosts);
    totals.avgCostPerDay =
      totals.rangeDays > 0
        ? totals.totalCost / totals.rangeDays
        : totals.totalCost;

    totals.avgCostPerRequest =
      totals.totalRequests > 0
        ? totals.totalCost / totals.totalRequests
        : 0;
    totals.avgPromptPerRequest =
      totals.totalRequests > 0
        ? totals.totalPrompt / totals.totalRequests
        : 0;
    totals.avgCompletionPerRequest =
      totals.totalRequests > 0
        ? totals.totalCompletion / totals.totalRequests
        : 0;
    totals.costPerThousandPrompt =
      totals.totalPrompt > 0
        ? totals.totalCost / (totals.totalPrompt / 1000)
        : 0;

    return totals;
  }

  renderBillingSummary(totals) {
    const totalCostEl = document.getElementById("billingTotalCost");
    if (totalCostEl) {
      totalCostEl.textContent = this.formatCurrency(totals.totalCost);
    }

    const requestsEl = document.getElementById("billingTotalRequests");
    if (requestsEl) {
      requestsEl.textContent = this.formatNumber(
        totals.totalRequests,
        "limit",
      );
    }

    const searchesEl = document.getElementById("billingTotalSearches");
    if (searchesEl) {
      searchesEl.textContent = this.formatNumber(
        totals.totalQueryN,
        "limit",
      );
    }

    const totalTokensEl = document.getElementById("billingTotalTokens");
    if (totalTokensEl) {
      totalTokensEl.textContent = this.formatNumber(
        totals.totalTokens,
        "limit",
      );
    }

    const totalImagesEl = document.getElementById("billingTotalImages");
    if (totalImagesEl) {
      totalImagesEl.textContent = this.formatNumber(
        totals.totalImageN,
        "limit",
      );
    }

    const promptEl = document.getElementById("billingTotalPrompt");
    if (promptEl) {
      promptEl.textContent = this.formatNumber(
        totals.totalPrompt,
        "limit",
      );
    }

    const completionEl = document.getElementById("billingTotalCompletion");
    if (completionEl) {
      completionEl.textContent = this.formatNumber(
        totals.totalCompletion,
        "limit",
      );
    }

    const cacheTokensEl = document.getElementById("billingTotalCacheTokens");
    if (cacheTokensEl) {
      cacheTokensEl.textContent = totals.cacheDisplay;
    }
  }

  renderBillingTopModels(models, totals) {
    const container = document.getElementById("billingTopModels");
    if (!container) {
      return;
    }

    container.innerHTML = "";

    if (!models.length) {
      container.innerHTML =
        '<div class="billing-empty">No model usage data</div>';
      return;
    }

    const limit = 5;
    models.slice(0, limit).forEach((item, index) => {
      const stats = item.stats || {};
      const tokenSummary = item.tokenSummary || this.getTokenSummary(item);
      const cost = Number.isFinite(item.cost)
        ? item.cost
        : this.toNumber(stats.CreditUsed);
      const requests = this.toNumber(stats.Requests);
      const promptTokens = tokenSummary.inputTotal;
      const completionTokens = tokenSummary.outputTotal;
      const costShare = Number.isFinite(item.costShare)
        ? item.costShare
        : totals.totalCost > 0
          ? (cost / totals.totalCost) * 100
          : 0;
      const requestShare = Number.isFinite(item.requestShare)
        ? item.requestShare
        : totals.totalRequests > 0
          ? (requests / totals.totalRequests) * 100
          : 0;

      const card = document.createElement("div");
      card.className = "billing-model-item";
      card.innerHTML = `
        <div class="billing-model-header">
          <div class="billing-model-title">
            <span class="billing-model-rank">#${index + 1}</span>
            <span>${this.escapeHtml(item.name || "-")}</span>
          </div>
          <div class="billing-model-value">${this.formatCurrency(cost)}</div>
        </div>
        <div class="billing-model-meta">
          <span>Requests ${this.formatNumber(requests, "limit")}</span>
          <span>Input ${this.formatNumber(promptTokens, "limit")}</span>
          <span>Output ${this.formatNumber(
            completionTokens,
            "limit",
          )}</span>
        </div>
        <div class="billing-progress">
          <div class="billing-progress-bar" style="width: ${Math.min(
            100,
            costShare,
          ).toFixed(2)}%"></div>
        </div>
        <div class="billing-progress-footer">
          <span>Cost share ${this.formatPercentage(costShare)}</span>
          <span>Request share ${this.formatPercentage(requestShare)}</span>
        </div>
      `;
      container.appendChild(card);
    });

    if (models.length > limit) {
      const others = models.slice(limit);
      const othersCost = others.reduce(
        (sum, item) =>
          sum +
          (Number.isFinite(item.cost)
            ? item.cost
            : this.toNumber(item.stats?.CreditUsed)),
        0,
      );
      const othersRequests = others.reduce(
        (sum, item) => sum + this.toNumber(item.stats?.Requests),
        0,
      );
      const card = document.createElement("div");
      card.className = "billing-model-item";
      card.innerHTML = `
        <div class="billing-model-header">
          <div class="billing-model-title">
            <span class="billing-model-rank">...</span>
            <span>Other models (${others.length})</span>
          </div>
          <div class="billing-model-value">${this.formatCurrency(
            othersCost,
          )}</div>
        </div>
        <div class="billing-model-meta">
          <span>Requests ${this.formatNumber(othersRequests, "limit")}</span>
        </div>
        <div class="billing-progress">
          <div class="billing-progress-bar" style="width: ${Math.min(
            100,
            totals.totalCost > 0 ? (othersCost / totals.totalCost) * 100 : 0,
          ).toFixed(2)}%"></div>
        </div>
        <div class="billing-progress-footer">
          <span>Cost share ${this.formatPercentage(
            totals.totalCost > 0 ? (othersCost / totals.totalCost) * 100 : 0,
          )}</span>
        </div>
      `;
      container.appendChild(card);
    }
  }

  renderBillingModelTable(lineItems, totals) {
    const tbody = document.querySelector("#billingModelTable tbody");
    if (!tbody) {
      return;
    }

    tbody.innerHTML = "";

    if (!lineItems.length) {
      const row = document.createElement("tr");
      row.innerHTML =
        '<td colspan="8" class="py-4 text-center text-gray-500">No model data</td>';
      tbody.appendChild(row);
      return;
    }

    lineItems.forEach((item) => {
      const stats = item.stats || {};
      const tokenSummary = item.tokenSummary || this.getTokenSummary(item);
      const cost = Number.isFinite(item.cost)
        ? item.cost
        : this.toNumber(stats.CreditUsed);
      const requests = this.toNumber(stats.Requests);
      const searches = this.toNumber(stats.QueryN);
      const promptTokens = tokenSummary.inputTotal;
      const completionTokens = tokenSummary.outputTotal;
      const costShare = Number.isFinite(item.costShare)
        ? item.costShare
        : totals.totalCost > 0
          ? (cost / totals.totalCost) * 100
          : 0;
      const requestShare = Number.isFinite(item.requestShare)
        ? item.requestShare
        : totals.totalRequests > 0
          ? (requests / totals.totalRequests) * 100
          : 0;

      const row = document.createElement("tr");
      row.className = "table-row";
      row.innerHTML = `
        <td>${this.escapeHtml(item.name || "-")}</td>
        <td>${this.formatNumber(requests, "limit")}</td>
        <td>${this.formatNumber(searches, "limit")}</td>
        <td>${this.formatNumber(promptTokens, "limit")}</td>
        <td>${this.formatNumber(completionTokens, "limit")}</td>
        <td>${this.formatCurrency(cost)}</td>
        <td>${this.formatPercentage(requestShare)}</td>
        <td>${this.formatPercentage(costShare)}</td>
      `;
      tbody.appendChild(row);
    });
  }

  getBillingUserDisplay(user) {
    const identifier = String(user?.name || user?.Name || "").trim();
    const alias = String(user?.alias || user?.Alias || "").trim();
    const label = alias || identifier || "-";
    const title =
      alias && identifier && alias !== identifier
        ? `${alias} (${identifier})`
        : label;

    return { label, title };
  }

  renderBillingUsersTable(users, totals) {
    const tbody = document.querySelector("#billingUserTable tbody");
    if (!tbody) {
      return;
    }

    tbody.innerHTML = "";

    if (!users.length) {
      const row = document.createElement("tr");
      row.innerHTML =
        '<td colspan="13" class="py-4 text-center text-gray-500">No user data</td>';
      tbody.appendChild(row);
      return;
    }

    const rankedUsers = users;

    const totalCost =
      totals.totalCost ||
      rankedUsers.reduce(
        (sum, user) => sum + this.toNumber(user.total_credit_used),
        0,
      );
    const totalRequests =
      totals.totalRequests ||
      rankedUsers.reduce(
        (sum, user) => sum + this.toNumber(user.total_requests),
        0,
      );
    const shareOrFallback = (value, fallback) =>
      value === undefined || value === null || Number.isNaN(Number(value))
        ? fallback
        : this.toNumber(value);

    const limit = BILLING_USER_TABLE_LIMIT;
    const fragment = document.createDocumentFragment();
    rankedUsers.slice(0, limit).forEach((user) => {
      const tokenSummary = this.getTokenSummary(user);
      const cost = this.toNumber(user.total_credit_used);
      const requests = this.toNumber(user.total_requests);
      const searches = this.toNumber(user.total_query_n);
      const promptTokens = tokenSummary.inputTotal;
      const completionTokens = tokenSummary.outputTotal;
      const imageN = this.toNumber(user.total_image_n);
      const topCostModel = String(user.top_cost_model || "-");
      const topRequestModel = String(user.top_request_model || "-");
      const topCostDisplay =
        topCostModel.length > 30
          ? `${topCostModel.substring(0, 27)}...`
          : topCostModel;
      const topRequestDisplay =
        topRequestModel.length > 30
          ? `${topRequestModel.substring(0, 27)}...`
          : topRequestModel;

      const cacheDisplay = this.formatCacheReadWriteSummary(tokenSummary);
      const usageAnalysis = user.usage_analysis || {};
      const userDisplay = this.getBillingUserDisplay(user);

      const costShare = shareOrFallback(
        usageAnalysis.cost_percentage,
        totalCost > 0 ? (cost / totalCost) * 100 : 0,
      );
      const requestShare = shareOrFallback(
        usageAnalysis.request_percentage,
        totalRequests > 0 ? (requests / totalRequests) * 100 : 0,
      );

      const idValue =
        user.id === undefined || user.id === null
          ? "-"
          : this.escapeHtml(String(user.id));

      const row = document.createElement("tr");
      row.className = "table-row";
      row.innerHTML = `
        <td>${idValue}</td>
        <td title="${this.escapeHtml(userDisplay.title)}">${this.escapeHtml(userDisplay.label)}</td>
        <td>${this.formatNumber(requests, "limit")}</td>
        <td>${this.formatNumber(searches, "limit")}</td>
        <td>${this.formatNumber(promptTokens, "limit")}</td>
        <td>${this.formatNumber(completionTokens, "limit")}</td>
        <td>${cacheDisplay}</td>
        <td>${this.formatNumber(imageN, "limit")}</td>
        <td class="model-name-cell" title="${this.escapeHtml(topCostModel)}">${this.escapeHtml(topCostDisplay)}</td>
        <td class="model-name-cell" title="${this.escapeHtml(topRequestModel)}">${this.escapeHtml(topRequestDisplay)}</td>
        <td>${this.formatCurrency(cost, true)}</td>
        <td>${this.formatPercentage(costShare)}</td>
        <td>${this.formatPercentage(requestShare)}</td>
      `;
      fragment.appendChild(row);
    });

    if (rankedUsers.length > limit) {
      const others = rankedUsers.slice(limit);
      const othersCost = others.reduce(
        (sum, user) => sum + this.toNumber(user.total_credit_used),
        0,
      );
      const othersRequests = others.reduce(
        (sum, user) => sum + this.toNumber(user.total_requests),
        0,
      );
      const othersSearches = others.reduce(
        (sum, user) => sum + this.toNumber(user.total_query_n),
        0,
      );
      const othersPrompt = others.reduce(
        (sum, user) => sum + this.getTokenSummary(user).inputTotal,
        0,
      );
      const othersCompletion = others.reduce(
        (sum, user) => sum + this.getTokenSummary(user).outputTotal,
        0,
      );
      const othersCache = others.reduce(
        (sum, user) => {
          const tokenSummary = this.getTokenSummary(user);
          sum.cacheRead += tokenSummary.cacheRead;
          sum.cacheWrite += tokenSummary.cacheWrite;
          return sum;
        },
        { cacheRead: 0, cacheWrite: 0 },
      );
      const othersImages = others.reduce(
        (sum, user) => sum + this.toNumber(user.total_image_n),
        0,
      );
      const othersRequestShare =
        totalRequests > 0 ? (othersRequests / totalRequests) * 100 : 0;

      const row = document.createElement("tr");
      row.className = "table-row";
      row.innerHTML = `
        <td>Other users (${others.length})</td>
        <td>-</td>
        <td>${this.formatNumber(othersRequests, "limit")}</td>
        <td>${this.formatNumber(othersSearches, "limit")}</td>
        <td>${this.formatNumber(othersPrompt, "limit")}</td>
        <td>${this.formatNumber(othersCompletion, "limit")}</td>
        <td>${this.formatCacheReadWriteSummary(othersCache)}</td>
        <td>${this.formatNumber(othersImages, "limit")}</td>
        <td>-</td>
        <td>-</td>
        <td>${this.formatCurrency(othersCost, true)}</td>
        <td>${this.formatPercentage(
          totalCost > 0 ? (othersCost / totalCost) * 100 : 0,
        )}</td>
        <td>${this.formatPercentage(othersRequestShare)}</td>
      `;
      fragment.appendChild(row);
    }

    tbody.appendChild(fragment);
  }

  renderBillingDailyTimeline(dailyCosts, billing) {
    const container = document.getElementById("billingDailyTimeline");
    if (!container) {
      return;
    }

    container.innerHTML = "";

    if (!dailyCosts.length) {
      container.innerHTML =
        '<div class="billing-empty">No billing history</div>';
      return;
    }

    dailyCosts.forEach((day) => {
      const tokenSummary = this.getTokenSummary(day);
      const totalCost = this.toNumber(
        typeof day.total_credit_used !== "undefined"
          ? day.total_credit_used
          : billing.total_credit_used,
      );
      const totalRequests = this.toNumber(
        typeof day.total_requests !== "undefined"
          ? day.total_requests
          : billing.total_requests,
      );
      const totalSearches = this.toNumber(
        typeof day.total_query_n !== "undefined"
          ? day.total_query_n
          : billing.total_query_n,
      );
      const promptTokens = tokenSummary.inputTotal;
      const completionTokens = tokenSummary.outputTotal;

      const card = document.createElement("div");
      card.className = "billing-daily-card";

      const header = document.createElement("div");
      header.className = "billing-daily-header";

      const cacheText =
        tokenSummary.cacheRelated > 0
          ? `Cache ${this.formatCacheReadWriteSummary(tokenSummary)}`
          : "";

      header.innerHTML = `
        <div>
          <div class="billing-daily-date">${this.escapeHtml(
            this.formatDateLabel(day.date || day.timestamp),
          )}</div>
          <div class="billing-daily-meta">
            <span class="billing-daily-meta-item">Total requests ${this.formatNumber(totalRequests, "limit")}</span>
            <span class="billing-daily-meta-item">Total cost ${this.formatCurrency(totalCost)}</span>
          </div>
        </div>
      `;

      const body = document.createElement("div");
      body.className = "billing-daily-body";

      const metrics = document.createElement("div");
      metrics.className = "billing-daily-metrics";

      const metricParts = [
        `Input ${this.formatNumber(promptTokens, "limit")}`,
        `Output ${this.formatNumber(completionTokens, "limit")}`,
      ];
      if (cacheText) {
        metricParts.push(cacheText);
      }
      if (totalSearches > 0) {
        metricParts.push(`Searches ${this.formatNumber(totalSearches, "limit")}`);
      }

      metrics.textContent = metricParts.join(" · ");
      body.appendChild(metrics);

      const lineItems = Array.isArray(day.line_items)
        ? [...day.line_items]
        : [];
      if (!lineItems.length) {
        const empty = document.createElement("div");
        empty.className = "billing-empty";
        empty.textContent = "No model breakdown";
        body.appendChild(empty);
      } else {
        lineItems.sort(
          (a, b) =>
            this.toNumber(b.cost) - this.toNumber(a.cost),
        );
        const limit = 8;
        const list = document.createElement("div");
        list.className = "billing-lineitems";

        lineItems.slice(0, limit).forEach((item) => {
          const stats = item?.usage?.model_stats || {};
          const tokenSummary = this.getTokenSummary(item.usage || {});
          const cost = this.toNumber(item.cost);
          const requests = this.toNumber(stats.Requests);
          const prompt = tokenSummary.inputTotal;
          const completion = tokenSummary.outputTotal;
          const costShare =
            totalCost > 0 ? (cost / totalCost) * 100 : 0;

          const row = document.createElement("div");
          row.className = "billing-lineitem";
          row.innerHTML = `
            <div class="billing-lineitem-main">
              <div class="billing-lineitem-name">${this.escapeHtml(
                item.name || "-",
              )}</div>
              <div class="billing-lineitem-meta">
                <span>Requests ${this.formatNumber(requests, "limit")}</span>
                <span>Input ${this.formatNumber(prompt, "limit")}</span>
                <span>Output ${this.formatNumber(
                  completion,
                  "limit",
                )}</span>
              </div>
              <div class="billing-progress billing-lineitem-progress">
                <div class="billing-progress-bar" style="width: ${Math.min(
                  100,
                  costShare,
                ).toFixed(2)}%"></div>
              </div>
            </div>
            <div class="billing-lineitem-cost">${this.formatCurrency(cost)}</div>
          `;
          list.appendChild(row);
        });

        if (lineItems.length > limit) {
          const othersCost = lineItems
            .slice(limit)
            .reduce((sum, item) => sum + this.toNumber(item.cost), 0);
          const othersRow = document.createElement("div");
          othersRow.className = "billing-lineitem";
          othersRow.innerHTML = `
            <div class="billing-lineitem-main">
              <div class="billing-lineitem-name">Other models (${lineItems.length - limit})</div>
              <div class="billing-progress billing-lineitem-progress">
                <div class="billing-progress-bar" style="width: ${Math.min(
                  100,
                  totalCost > 0 ? (othersCost / totalCost) * 100 : 0,
                ).toFixed(2)}%"></div>
              </div>
            </div>
            <div class="billing-lineitem-cost">${this.formatCurrency(
              othersCost,
            )}</div>
          `;
          list.appendChild(othersRow);
        }

        body.appendChild(list);
      }

      card.appendChild(header);
      card.appendChild(body);
      container.appendChild(card);
    });
  }

  initializeBillingRangeForm() {
    const startInput = document.getElementById("billingStart");
    const endInput = document.getElementById("billingEnd");
    if (!startInput || !endInput) {
      return;
    }

    const today = this.getTodayDateString();
    const minDate = this.shiftDate(today, -BILLING_RANGE_MAX_DAYS);

    startInput.max = endInput.max = today;
    startInput.min = endInput.min = minDate;

    if (!this.billingRange) {
      this.billingRange = { start: today, end: today };
    }

    this.billingRange.start = this.clampDate(
      this.billingRange.start,
      minDate,
      today,
    );
    this.billingRange.end = this.clampDate(
      this.billingRange.end,
      minDate,
      today,
    );

    if (
      this.parseDateString(this.billingRange.start) >
      this.parseDateString(this.billingRange.end)
    ) {
      this.billingRange.start = this.billingRange.end;
    }

    this.syncBillingRangeInputs();
  }

  handleBillingRangeSubmit() {
    const startInput = document.getElementById("billingStart");
    const endInput = document.getElementById("billingEnd");
    if (!startInput || !endInput) {
      return;
    }

    const startValue = startInput.value;
    const endValue = endInput.value;

    if (!startValue || !endValue) {
      this.showNotification(
        "Please select a complete date range",
        "warning",
      );
      return;
    }

    const startDate = this.parseDateString(startValue);
    const endDate = this.parseDateString(endValue);
    const todayDate = this.parseDateString(this.getTodayDateString());
    const minDate = this.parseDateString(
      this.shiftDate(this.getTodayDateString(), -BILLING_RANGE_MAX_DAYS),
    );

    if (!startDate || !endDate) {
      this.showNotification("Invalid date format", "warning");
      return;
    }

    if (startDate > endDate) {
      this.showNotification(
        "Start date cannot be later than end date",
        "warning",
      );
      return;
    }

    if (endDate > todayDate) {
      this.showNotification("Future dates are not supported", "warning");
      return;
    }

    const diffDays = Math.floor(
      (endDate - startDate) / (1000 * 60 * 60 * 24),
    );
    if (diffDays > BILLING_RANGE_MAX_DAYS) {
      this.showNotification(
        `The range can cover at most the past ${BILLING_RANGE_MAX_YEARS} years`,
        "warning",
      );
      return;
    }

    if (startDate < minDate) {
      this.showNotification(
        `Start date can only go back ${BILLING_RANGE_MAX_YEARS} years`,
        "warning",
      );
      return;
    }

    this.billingRange = {
      start: this.formatDate(startDate),
      end: this.formatDate(endDate),
    };

    this.syncBillingRangeInputs();
    this.loadBilling(true);
  }

  ensureBillingRangeDefaults() {
    const today = this.getTodayDateString();
    const minDate = this.shiftDate(today, -BILLING_RANGE_MAX_DAYS);

    if (!this.billingRange) {
      this.billingRange = { start: today, end: today };
    }

    this.billingRange.start = this.clampDate(
      this.billingRange.start,
      minDate,
      today,
    );
    this.billingRange.end = this.clampDate(
      this.billingRange.end,
      minDate,
      today,
    );

    if (
      this.parseDateString(this.billingRange.start) >
      this.parseDateString(this.billingRange.end)
    ) {
      this.billingRange.start = this.billingRange.end;
    }

    this.syncBillingRangeInputs();
  }

  syncBillingRangeInputs() {
    const startInput = document.getElementById("billingStart");
    const endInput = document.getElementById("billingEnd");
    if (!startInput || !endInput || !this.billingRange) {
      return;
    }

    const today = this.getTodayDateString();
    const minDate = this.shiftDate(today, -BILLING_RANGE_MAX_DAYS);
    startInput.max = endInput.max = today;
    startInput.min = endInput.min = minDate;

    startInput.value = this.billingRange.start || today;
    endInput.value = this.billingRange.end || today;
  }

  getBillingRangeDayCount(dailyCosts = []) {
    if (this.billingRange && this.billingRange.start && this.billingRange.end) {
      const start = this.parseDateString(this.billingRange.start);
      const end = this.parseDateString(this.billingRange.end);
      if (start && end) {
        const diff = Math.floor((end - start) / 86400000) + 1;
        if (diff > 0) {
          return diff;
        }
      }
    }

    if (Array.isArray(dailyCosts) && dailyCosts.length > 0) {
      const uniqueDates = new Set(
        dailyCosts
          .map((day) => day?.date)
          .filter((date) => typeof date === "string" && date.length > 0),
      );
      if (uniqueDates.size > 0) {
        return uniqueDates.size;
      }
    }

    return 1;
  }

  updateBillingRangeHint() {
    const hint = document.getElementById("billingRangeHint");
    if (!hint) {
      return;
    }
    hint.textContent = `Up to ${BILLING_RANGE_MAX_YEARS} years`;
  }

  buildRangeLabel(dailyCosts = []) {
    let startDate = null;
    let endDate = null;

    if (Array.isArray(dailyCosts) && dailyCosts.length > 0) {
      const first = dailyCosts[0]?.date;
      const last = dailyCosts[dailyCosts.length - 1]?.date;
      if (first) startDate = first;
      if (last) endDate = last;
    }

    if (this.billingRange && this.billingRange.start && this.billingRange.end) {
      startDate = startDate || this.billingRange.start;
      endDate = endDate || this.billingRange.end;
    }

    if (startDate && endDate) {
      if (startDate === endDate) {
        return startDate;
      }
      return `${startDate} to ${endDate}`;
    }

    if (startDate) {
      return startDate;
    }

    return "-";
  }

  prepareModelSummary(billing, totals) {
    const usageSummary = billing.usage_summary || {};
    const models = Object.entries(usageSummary).map(([name, value]) => {
      const stats = value?.model_stats || {};
      const tokenSummary = this.getTokenSummary(value);
      const analysis = value?.usage_analysis || {};
      const cost = this.toNumber(stats.CreditUsed);
      const requests = this.toNumber(stats.Requests);
      const rawCostShare = analysis.cost_percentage;
      const rawRequestShare = analysis.request_percentage;
      const costShare =
        rawCostShare !== undefined
          ? this.toNumber(rawCostShare)
          : totals.totalCost > 0
            ? (cost / totals.totalCost) * 100
            : 0;
      const requestShare =
        rawRequestShare !== undefined
          ? this.toNumber(rawRequestShare)
          : totals.totalRequests > 0
            ? (requests / totals.totalRequests) * 100
            : 0;

      return {
        name,
        stats,
        tokenSummary,
        cost,
        costShare,
        requestShare,
      };
    });

    models.sort((a, b) => this.toNumber(b.cost) - this.toNumber(a.cost));
    return models;
  }

  getTodayDateString() {
    return this.formatDate(new Date());
  }

  shiftDate(dateString, offsetDays) {
    const date = this.parseDateString(dateString);
    if (!date) {
      return dateString;
    }
    date.setDate(date.getDate() + offsetDays);
    return this.formatDate(date);
  }

  clampDate(dateString, minDateString, maxDateString) {
    const date = this.parseDateString(dateString);
    const minDate = this.parseDateString(minDateString);
    const maxDate = this.parseDateString(maxDateString);

    if (!minDate || !maxDate) {
      return dateString || minDateString;
    }

    if (!date) {
      return this.formatDate(minDate);
    }

    if (date < minDate) {
      return this.formatDate(minDate);
    }
    if (date > maxDate) {
      return this.formatDate(maxDate);
    }
    return this.formatDate(date);
  }

  parseDateString(value) {
    if (!value) return null;
    const [year, month, day] = value.split("-").map((v) => Number(v));
    if (
      Number.isNaN(year) ||
      Number.isNaN(month) ||
      Number.isNaN(day) ||
      !year ||
      !month ||
      !day
    ) {
      return null;
    }
    const date = new Date(year, month - 1, day);
    if (Number.isNaN(date.getTime())) {
      return null;
    }
    return date;
  }

  parseBillingDate(day) {
    if (!day) return 0;
    if (typeof day.timestamp === "number") {
      return day.timestamp * 1000;
    }
    if (typeof day.date === "string") {
      const parsed = Date.parse(day.date);
      if (!Number.isNaN(parsed)) {
        return parsed;
      }
    }
    return 0;
  }

  toNumber(value) {
    const num = Number(value);
    return Number.isFinite(num) ? num : 0;
  }

  normalizeTokenSummary(summary = {}) {
    return {
      inputTotal: this.toNumber(summary.input_total ?? summary.inputTotal),
      inputUncached: this.toNumber(
        summary.input_uncached ?? summary.inputUncached,
      ),
      cacheRead: this.toNumber(summary.cache_read ?? summary.cacheRead),
      cacheWrite: this.toNumber(summary.cache_write ?? summary.cacheWrite),
      cacheRelated: this.toNumber(
        summary.cache_related ?? summary.cacheRelated,
      ),
      outputTotal: this.toNumber(summary.output_total ?? summary.outputTotal),
      reasoningOutput: this.toNumber(
        summary.reasoning_output ?? summary.reasoningOutput,
      ),
      processedTotal: this.toNumber(
        summary.processed_total ?? summary.processedTotal,
      ),
    };
  }

  getRawTokenValue(source, totalKey, modelKey, altKey) {
    if (source && typeof source[totalKey] !== "undefined") {
      return this.toNumber(source[totalKey]);
    }
    if (source && typeof source[modelKey] !== "undefined") {
      return this.toNumber(source[modelKey]);
    }
    if (altKey && source && typeof source[altKey] !== "undefined") {
      return this.toNumber(source[altKey]);
    }
    return 0;
  }

  getRawTokenMap(source, totalKey, modelKey, altKey) {
    const value =
      source?.[totalKey] ?? source?.[modelKey] ?? (altKey ? source?.[altKey] : undefined);
    return value && typeof value === "object" ? value : {};
  }

  buildFallbackTokenSummary(source) {
    const prompt = this.getRawTokenValue(
      source,
      "total_prompt",
      "Prompt",
      "prompt_tokens",
    );
    const completion = this.getRawTokenValue(
      source,
      "total_completion",
      "Completion",
      "completion_tokens",
    );
    const reasoning = Math.max(
      this.getRawTokenValue(
        source,
        "total_reasoning",
        "Reasoning",
        "reasoning_tokens",
      ),
      this.toNumber(
        this.getRawTokenMap(
          source,
          "total_completion_details",
          "CompletionDetails",
          "completion_tokens_details",
        ).reasoning_tokens,
      ),
    );

    const cachedDetails = this.getRawTokenMap(
      source,
      "total_cached_details",
      "CachedDetails",
      "cached_tokens_details",
    );
    const promptDetails = this.getRawTokenMap(
      source,
      "total_prompt_details",
      "PromptDetails",
      "prompt_tokens_details",
    );
    const completionDetails = this.getRawTokenMap(
      source,
      "total_completion_details",
      "CompletionDetails",
      "completion_tokens_details",
    );

    const cacheWrite = this.toNumber(cachedDetails.cache_creation_input_tokens);
    const anthropicCacheRead = this.toNumber(cachedDetails.cache_read_input_tokens);
    let cacheRead = anthropicCacheRead;
    if (cacheRead <= 0) {
      const modalityCache =
        this.toNumber(cachedDetails.text_tokens) +
        this.toNumber(cachedDetails.audio_tokens) +
        this.toNumber(cachedDetails.image_tokens);
      cacheRead =
        modalityCache ||
        this.toNumber(cachedDetails.cached_tokens) ||
        this.toNumber(promptDetails.cached_tokens);
    }

    let inputTotal = prompt;
    let inputUncached = prompt;
    if (cacheWrite > 0 || anthropicCacheRead > 0) {
      inputTotal = prompt + anthropicCacheRead + cacheWrite;
      inputUncached = prompt;
      cacheRead = anthropicCacheRead;
    } else {
      cacheRead = Math.min(cacheRead, inputTotal);
      inputUncached = Math.max(inputTotal - cacheRead, 0);
    }

    return {
      inputTotal,
      inputUncached,
      cacheRead,
      cacheWrite,
      cacheRelated: cacheRead + cacheWrite,
      outputTotal: completion,
      reasoningOutput: Math.max(
        reasoning,
        this.toNumber(completionDetails.reasoning_tokens),
      ),
      processedTotal: inputTotal + completion,
    };
  }

  getTokenSummary(source) {
    if (source && source.token_summary && typeof source.token_summary === "object") {
      return this.normalizeTokenSummary(source.token_summary);
    }
    const raw = source?.model_stats || source || {};
    return this.buildFallbackTokenSummary(raw);
  }

  formatCacheReadWriteSummary(summary, readLabel = "Read", writeLabel = "Write") {
    const normalized = this.normalizeTokenSummary(summary);
    const read = this.formatNumber(normalized.cacheRead, "limit");
    if (normalized.cacheWrite > 0) {
      return `${readLabel} ${read} / ${writeLabel} ${this.formatNumber(normalized.cacheWrite, "limit")}`;
    }
    return read;
  }

  formatCacheReadWrite(source, readLabel = "Read", writeLabel = "Write") {
    return this.formatCacheReadWriteSummary(
      this.getTokenSummary(source),
      readLabel,
      writeLabel,
    );
  }

  prefixCurrency(value) {
    return `¥${value}`;
  }

  formatCurrency(value, precisionOverride = false) {
    let num = this.toNumber(value);
    if (Math.abs(num) < 0.00005) {
      num = 0;
    }

    let decimals;
    if (typeof precisionOverride === "number") {
      decimals = precisionOverride;
    } else if (precisionOverride === true) {
      decimals = Math.abs(num) >= 1 ? 2 : Math.abs(num) >= 0.1 ? 3 : 4;
    } else {
      decimals = Math.abs(num) >= 1 ? 2 : Math.abs(num) >= 0.1 ? 3 : 4;
    }

    return this.prefixCurrency(num.toLocaleString(undefined, {
      minimumFractionDigits: decimals,
      maximumFractionDigits: decimals,
    }));
  }

  formatPercentage(value) {
    const num = this.toNumber(value);
    if (Math.abs(num) < 0.005) return "0%";
    if (Math.abs(num) < 0.01) return num.toFixed(3) + "%";
    return num.toFixed(2) + "%";
  }

  formatDateLabel(value) {
    if (value instanceof Date) {
      return this.formatDate(value);
    }
    if (typeof value === "number") {
      const date = new Date(value * (value > 9999999999 ? 1 : 1000));
      if (!Number.isNaN(date.getTime())) {
        return this.formatDate(date);
      }
    }
    if (typeof value === "string") {
      const parsed = Date.parse(value);
      if (!Number.isNaN(parsed)) {
        return this.formatDate(new Date(parsed));
      }
      return value;
    }
    return "-";
  }

  formatDate(date) {
    const year = date.getFullYear();
    const month = String(date.getMonth() + 1).padStart(2, "0");
    const day = String(date.getDate()).padStart(2, "0");
    return `${year}-${month}-${day}`;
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

  formatYuanDisplay(value) {
    if (!Number.isFinite(value)) return "";
    const rounded = Math.round(value * 100) / 100;
    const fixed = rounded.toFixed(2);
    return fixed.replace(/\.?0+$/, "");
  }

  formatLimit(num) {
    return this.formatNumber(num, "limit");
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
      add_user: "Create",
      update_user: "Update",
      get_users: "View",
      delete_user: "Delete",
      create_news: "Broadcast",
      rotate_self: "Rotate",
      rotate_root: "Rotate",
      add_key: "Add Key",
      update_key: "Update Key",
      delete_key: "Delete Key",
      sleep_key: "Sleep Key",
      wake_key: "Wake Key",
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
      auto_config: "action-update",
    };
    return classMap[action] || "action-default";
  }

  escapeHtml(text) {
    return String(text ?? "")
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

  isValidEmail(email) {
    return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email);
  }

  isValidAlias(value) {
    return (
      /^[\p{L}\p{N}_-]{2,32}$/u.test(value) &&
      /\p{L}/u.test(value) &&
      new TextEncoder().encode(value).length <= 63
    );
  }

  isValidEmailList(value) {
    const emails = String(value || "")
      .split(/[,\n;]/)
      .map((item) => item.trim())
      .filter(Boolean);
    return (
      emails.length > 0 &&
      emails.length <= 3 &&
      emails.every((email) => this.isValidEmail(email))
    );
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

  async copyCode(type) {
    return this.copyElementTextById(`${type}-code`, {
      notFoundMessage: "Code block not found",
      successMessage: "Code copied to clipboard",
      errorMessage: "Copy failed",
    });
  }

  async copyApiExample(tabName, language) {
    return this.copyElementTextById(`${tabName}-${language}-code`, {
      notFoundMessage: "Code not found",
      successMessage: "API example copied to clipboard",
      errorMessage: "Copy failed",
    });
  }

  async copyElementTextById(
    elementId,
    {
      notFoundMessage = "Code not found",
      successMessage = "Copied to clipboard",
      errorMessage = "Copy failed",
    } = {},
  ) {
    const codeElement = document.getElementById(elementId);
    if (!codeElement) {
      this.showNotification(notFoundMessage, "error");
      return;
    }

    const text = codeElement.textContent || codeElement.innerText || "";
    await this.copyToClipboard(text, { successMessage, errorMessage });
  }

  getCurrentApiKeyForGuide() {
    const apiKey = this.currentApiKey || this.getStoredApiKey() || "";
    return this.isValidXaiApiKey(apiKey) ? apiKey : "";
  }

  async copyGuideTextWithCurrentApiKey(
    elementId,
    {
      successMessage = "Copied to clipboard with the current XAI API Key",
      fallbackMessage = "Copied to clipboard. Replace sk-Xvs... with your XAI API Key",
      errorMessage = "Copy failed",
    } = {},
  ) {
    const codeElement = document.getElementById(elementId);
    if (!codeElement) {
      this.showNotification("Code not found", "error");
      return;
    }

    const apiKey = this.getCurrentApiKeyForGuide();
    const rawText = codeElement.textContent || codeElement.innerText || "";
    const text = rawText.replace(/sk-Xvs\.\.\./g, apiKey || "sk-Xvs...");
    await this.copyToClipboard(text, {
      successMessage: apiKey ? successMessage : fallbackMessage,
      errorMessage,
    });
  }

  async copyAgentPrompt() {
    return this.copyGuideTextWithCurrentApiKey("agentPrompt", {
      successMessage: "Copied. Paste it to your agent",
      fallbackMessage: "Copied. Replace sk-Xvs... with your XAI API Key",
    });
  }

  async copyCodexAuthJson() {
    return this.copyGuideTextWithCurrentApiKey("guideCodexAuthJson", {
      successMessage: "Copied auth.json with the current XAI API Key",
      fallbackMessage: "Copied auth.json. Replace sk-Xvs... with your XAI API Key",
    });
  }

  async copyCodexUnixSetup() {
    return this.copyGuideTextWithCurrentApiKey("guideCodexUnixFiles", {
      successMessage: "Copied one-shot setup with the current XAI API Key",
      fallbackMessage: "Copied one-shot setup. Replace sk-Xvs... with your XAI API Key",
    });
  }

  confirmAction({
    title = "Confirm",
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

    const isIconOnlyLoading = button.dataset.loadingMode === "icon";

    if (isIconOnlyLoading) {
      button.disabled = isLoading;
      button.classList.toggle("is-loading", isLoading);
      if (isLoading) {
        button.setAttribute("aria-busy", "true");
      } else {
        button.removeAttribute("aria-busy");
      }
      return;
    }

    if (isLoading) {
      if (!button.dataset.originalHtml) {
        button.dataset.originalHtml = button.innerHTML;
      }

      const loadingLabel =
        text || button.dataset.loadingLabel || button.textContent.trim();

      const labelMarkup = loadingLabel
        ? `<span class="btn-spinner-text">${this.escapeHtml(loadingLabel)}</span>`
        : "";

      button.disabled = true;
      button.classList.add("is-loading");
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
    const visibleDuration = safeType === "error" ? 6000 : safeType === "warning" ? 4000 : 2500;
    setTimeout(() => {
      notification.classList.remove("show");
      setTimeout(() => notification.remove(), 300);
    }, visibleDuration);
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

  generateApiExample(tabName, language = "curl") {
    if (!this.currentApiKey) return "";
    const createFundingType = this.getSelectableFundingTypeValue("create");
    const rechargeFundingType = this.getSelectableFundingTypeValue("recharge");
    const createFundingJson = createFundingType
      ? `,\n    "FundingType": "${createFundingType}"`
      : "";
    const rechargeFundingJson = rechargeFundingType
      ? `,\n    "FundingType": "${rechargeFundingType}"`
      : "";
    const createFundingJs = createFundingType
      ? `,\n    FundingType: '${createFundingType}'`
      : "";
    const rechargeFundingJs = rechargeFundingType
      ? `,\n    FundingType: '${rechargeFundingType}'`
      : "";
    const examples = {
      create: {
        curl: `curl -X POST '${this.BASE_URL}/x-users' \\
  -H 'Authorization: Bearer ${this.currentApiKey}' \\
  -H 'Content-Type: application/json' \\
  -d '{
    "Email": "alice@example.com",
    "CreditGranted": 10.0${createFundingJson}
  }'`,
        python: `import requests

url = "${this.BASE_URL}/x-users"
headers = {
  "Authorization": "Bearer ${this.currentApiKey}",
  "Content-Type": "application/json"
}
data = {
  "Email": "alice@example.com",
  "CreditGranted": 10.0${createFundingJson}
}

response = requests.post(url, json=data, headers=headers)
print(response.json())`,
        javascript: `const response = await fetch('${this.BASE_URL}/x-users', {
  method: 'POST',
  headers: {
    'Authorization': 'Bearer ${this.currentApiKey}',
    'Content-Type': 'application/json'
  },
  body: JSON.stringify({
    Email: 'alice@example.com',
    CreditGranted: 10.0${createFundingJs}
  })
});

const result = await response.json();
console.log(result);`,
      },
      recharge: {
        curl: `curl -X PUT '${this.BASE_URL}/x-users?id={userId}' \\
  -H 'Authorization: Bearer ${this.currentApiKey}' \\
  -H 'Content-Type: application/json' \\
  -d '{
    "CreditGranted": 20.0,
    "DaysExplicit": true,
    "Days": 0.5${rechargeFundingJson}
  }'`,
        python: `import requests

url = "${this.BASE_URL}/x-users?id={userId}"
headers = {
  "Authorization": "Bearer ${this.currentApiKey}",
  "Content-Type": "application/json"
}
data = {
  "CreditGranted": 20.0,
  "DaysExplicit": True,
  "Days": 0.5${rechargeFundingJson}  # Optional: explicitly set a shorter validity (>0 and <=365)
}

response = requests.put(url, json=data, headers=headers)
print(response.json())`,
        javascript: `const response = await fetch('${this.BASE_URL}/x-users?id={userId}', {
  method: 'PUT',
  headers: {
    'Authorization': 'Bearer ${this.currentApiKey}',
    'Content-Type': 'application/json'
  },
  body: JSON.stringify({
    CreditGranted: 20.0,
    DaysExplicit: true,
    Days: 0.5${rechargeFundingJs} // Optional: explicitly set a shorter validity (>0 and <=365)
  })
});

const result = await response.json();
console.log(result);`,
      },
      view: {
        curl: `# View specific sub-account
	curl -X GET '${this.BASE_URL}/x-dna?id={userId}' \\
  -H 'Authorization: Bearer ${this.currentApiKey}'

# View all sub-accounts
curl -X GET '${this.BASE_URL}/x-dna' \\
  -H 'Authorization: Bearer ${this.currentApiKey}'`,
        python: `import requests

# View specific sub-account
url = "${this.BASE_URL}/x-dna?id={userId}"
headers = {"Authorization": "Bearer ${this.currentApiKey}"}
response = requests.get(url, headers=headers)
print(response.json())

# View all sub-accounts
url = "${this.BASE_URL}/x-dna"
response = requests.get(url, headers=headers)
print(response.json())`,
        javascript: `// View specific sub-account
let response = await fetch('${this.BASE_URL}/x-dna?id={userId}', {
  headers: {
    'Authorization': 'Bearer ${this.currentApiKey}'
  }
});
console.log(await response.json());

response = await fetch('${this.BASE_URL}/x-dna', {
  headers: {
    'Authorization': 'Bearer ${this.currentApiKey}'
  }
});
console.log(await response.json());`,
      },
      update: {
        curl: `curl -X PUT '${this.BASE_URL}/x-users?id={userId}' \\
  -H 'Authorization: Bearer ${this.currentApiKey}' \\
  -H 'Content-Type: application/json' \\
  -d '{
    "RPM": 1000,
    "TPD": 5000000,
    "DailyLimit": 100,
    "HardLimit": 100,
    "ModelLimits": {
      "gpt-6.2-sol": {
        "rpm": 500,
        "rph": 10000,
        "rpd": 100000,
        "tpm": 50000,
        "tph": 1000000,
        "tpd": 10000000
      },
      "gpt-6-luna": {
        "rpm": 100,
        "rph": 2000,
        "rpd": 20000,
        "tpm": 10000,
        "tph": 200000,
        "tpd": 2000000
      }
    }
  }'`,
        python: `import requests

url = "${this.BASE_URL}/x-users?id={userId}"
headers = {
  "Authorization": "Bearer ${this.currentApiKey}",
  "Content-Type": "application/json"
}
data = {
  "RPM": 1000,
  "TPD": 5000000,
  "DailyLimit": 100,
  "HardLimit": 100,
  "ModelLimits": {
    "gpt-6.2-sol": {
      "rpm": 500,
      "rph": 10000,
      "rpd": 100000,
      "tpm": 50000,
      "tph": 1000000,
      "tpd": 10000000
    },
    "gpt-6-luna": {
      "rpm": 100,
      "rph": 2000,
      "rpd": 20000,
      "tpm": 10000,
      "tph": 200000,
      "tpd": 2000000
    }
  }
}

response = requests.put(url, json=data, headers=headers)
print(response.json())`,
        javascript: `const response = await fetch('${this.BASE_URL}/x-users?id={userId}', {
  method: 'PUT',
  headers: {
    'Authorization': 'Bearer ${this.currentApiKey}',
    'Content-Type': 'application/json'
  },
  body: JSON.stringify({
    RPM: 1000,
    TPD: 5000000,
    DailyLimit: 100,
    HardLimit: 100,
    ModelLimits: {
      "gpt-6.2-sol": {
        rpm: 500,
        rph: 10000,
        rpd: 100000,
        tpm: 50000,
        tph: 1000000,
        tpd: 10000000
      },
      "gpt-6-luna": {
        rpm: 100,
        rph: 2000,
        rpd: 20000,
        tpm: 10000,
        tph: 200000,
        tpd: 2000000
      }
    }
  })
});

const result = await response.json();
console.log(result);`,
      },
      delete: {
        curl: `curl -X DELETE '${this.BASE_URL}/x-users?id={userId}' \\
  -H 'Authorization: Bearer ${this.currentApiKey}'`,
        python: `import requests

url = "${this.BASE_URL}/x-users?id={userId}"
headers = {"Authorization": "Bearer ${this.currentApiKey}"}

response = requests.delete(url, headers=headers)
print(response.json())`,
        javascript: `const response = await fetch('${this.BASE_URL}/x-users?id={userId}', {
  method: 'DELETE',
  headers: {
    'Authorization': 'Bearer ${this.currentApiKey}'
  }
});

const result = await response.json();
console.log(result);`,
      },
    };
    return examples[tabName]?.[language] || "";
  }

  updateApiExample(tabName) {
    ["curl", "python", "javascript"].forEach((lang) => {
      const codeElement = document.getElementById(`${tabName}-${lang}-code`);
      if (codeElement) {
        codeElement.textContent = this.generateApiExample(tabName, lang);
      }
    });
  }

  updateAllApiExamples() {
    ["create", "recharge", "view", "update", "delete"].forEach((tabName) => {
      this.updateApiExample(tabName);
    });
  }
}

document.addEventListener("DOMContentLoaded", () => {
  window.xaiManager = new XAIManager();
});
