package handler

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/json"
	"fmt"
	"html/template"
	"maps"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"xsi/conf"
	"xsi/internal/email"
	"xsi/internal/xcrypto"
	"xsi/internal/xstring"
	"xsi/middleware"
	"xsi/models"

	"gorm.io/gorm"
)

// SignRequest 注册请求
type SignRequest struct {
	Email        string `json:"email"`
	Code         string `json:"code,omitempty"`
	ReferralCode string `json:"referral_code,omitempty"`
	ReferrerID   uint   `json:"-"`
}

// SignResponse 注册响应
type SignResponse struct {
	Success bool        `json:"success"`
	Message string      `json:"message"`
	Data    interface{} `json:"data,omitempty"`
}

// ActivationToken 激活令牌结构
type ActivationToken struct {
	Email      string    `json:"email"`
	Code       string    `json:"code"`
	ReferrerID uint      `json:"referrer_id,omitempty"`
	ExpiresAt  time.Time `json:"expires_at"`
}

const (
	signVerificationCodeTTL = 10 * time.Minute
	signActivationTokenTTL  = 10 * time.Minute
	signEmailCooldownTTL    = 2 * time.Minute
	ownerAccountNamePrefix  = "o_"
	userAccountNamePrefix   = "u_"
	childAccountNamePrefix  = "c_"
	systemNameLength        = 10
)

// Global anti-abuse middleware instance
var (
	antiAbuse *middleware.AntiAbuseMiddleware
	ctx       = context.Background()
)

// 单租户模式下的全局信封加密密钥（明文）
// 用于在单租户模式下传递 OID=1 的 EncryptionKey
var (
	globalEncryptionKey string
	encryptionKeyMutex  sync.RWMutex
	// signParentCommittedHook is used by concurrency regression tests to pause
	// signup after its parent transaction while the runtime parent lock is held.
	signParentCommittedHook func(parentID uint)
)

// SetGlobalEncryptionKey 设置全局信封加密密钥（明文）
// 仅在单租户模式下使用
func SetGlobalEncryptionKey(key string) {
	encryptionKeyMutex.Lock()
	defer encryptionKeyMutex.Unlock()
	globalEncryptionKey = key
}

// GetGlobalEncryptionKey 获取全局信封加密密钥（明文）
// 仅在单租户模式下使用
func GetGlobalEncryptionKey() string {
	encryptionKeyMutex.RLock()
	defer encryptionKeyMutex.RUnlock()
	return globalEncryptionKey
}

func init() {
	// 只有在启用安全防护时才初始化中间件
	if conf.SafeEnable {
		antiAbuse = middleware.NewAntiAbuseMiddleware(conf.MailRedis, middleware.DefaultSignupConfig)
	}
}

// SignHandler 处理注册相关请求
func SignHandler(p *ProxyHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Sign-up needs no key and decodes its JSON body whole.
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		// 检查注册功能是否启用
		if !conf.SignEnable {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			response := SignResponse{
				Success: false,
				Message: "Self-registration is currently disabled",
			}
			json.NewEncoder(w).Encode(response)
			return
		}

		switch {
		case r.URL.Path == "/x-sign" && r.Method == http.MethodPost:
			if conf.SafeEnable && antiAbuse != nil {
				antiAbuse.ProtectSignup(func(w http.ResponseWriter, r *http.Request) {
					sendVerificationCode(w, r, p)
				})(w, r)
			} else {
				sendVerificationCode(w, r, p)
			}
		case r.URL.Path == "/x-sign/verify" && r.Method == http.MethodPost:
			if conf.SafeEnable && antiAbuse != nil {
				antiAbuse.ProtectSignup(func(w http.ResponseWriter, r *http.Request) {
					verifyAndCreateAccount(w, r, p)
				})(w, r)
			} else {
				verifyAndCreateAccount(w, r, p)
			}
		case r.URL.Path == "/x-sign/activate" && r.Method == http.MethodGet:
			showActivationPage(w, r)
		case r.URL.Path == "/x-sign/activate" && r.Method == http.MethodPost:
			if conf.SafeEnable && antiAbuse != nil {
				antiAbuse.ProtectSignup(func(w http.ResponseWriter, r *http.Request) {
					activateAccount(w, r, p)
				})(w, r)
			} else {
				activateAccount(w, r, p)
			}
		default:
			http.Error(w, "Not found", http.StatusNotFound)
		}
	}
}

func resolveSignupReferrerID(referralCode string, referrerID uint, p *ProxyHandler) (uint, error) {
	if conf.ReferralRewardRate <= 0 {
		return 0, nil
	}

	if referrerID != 0 {
		referrer, err := p.user.Get(referrerID)
		if err != nil || referrer == nil || !referrer.Status {
			return 0, fmt.Errorf("invalid referral code")
		}
		return referrer.ID, nil
	}

	referralCode = strings.TrimSpace(referralCode)
	if referralCode == "" {
		return 0, nil
	}

	referrer, err := p.user.GetUserByPublicKey(referralCode)
	if err != nil || referrer == nil || !referrer.Status {
		return 0, fmt.Errorf("invalid referral code")
	}
	return referrer.ID, nil
}

// sendVerificationCode 发送验证码
func sendVerificationCode(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	var req SignRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		sendSignResponse(w, false, "Invalid request body", nil)
		return
	}

	req.Email = xstring.NormalizeEmail(req.Email)

	// 验证邮箱格式
	if !xstring.IsValidEmail(req.Email) {
		sendSignResponse(w, false, "Invalid email address", nil)
		return
	}

	// 获取客户端IP（使用更严谨的getIP函数）
	ip := getIP(r)

	if allowRules := conf.RootSignupAllowDomains(); len(allowRules) > 0 {
		if allowed, _ := conf.IsEmailDomainAllowed(req.Email, allowRules); !allowed {
			appendSignupLog(ip, req.Email, "blocked_allowlist")
			sendSignResponse(w, false, "Email domain is not allowed for self-registration", nil)
			return
		}
	}

	if denied, rule := conf.IsEmailDomainDenied(req.Email, conf.RootSignupDenyDomains()); denied {
		appendSignupLog(ip, req.Email, fmt.Sprintf("blocked_domain:%s", rule))
		sendSignResponse(w, false, "Email domain is not allowed for self-registration", nil)
		return
	}

	// 如果启用了安全防护，检查邮箱是否可以注册
	if conf.SafeEnable && antiAbuse != nil {
		if allowed, reason := antiAbuse.CheckEmailRegistration(ip, req.Email); !allowed {
			sendSignResponse(w, false, reason, nil)
			return
		}
	}

	// 检查邮箱是否已被注册
	existingUser, _ := p.user.GetByNameOrEmail("", req.Email)
	if existingUser != nil {
		sendSignResponse(w, false, "Email already registered", nil)
		return
	}

	referrerID, err := resolveSignupReferrerID(req.ReferralCode, 0, p)
	if err != nil {
		sendSignResponse(w, false, err.Error(), nil)
		return
	}

	// 检查邮箱级别的发送频率限制（2分钟内只能发送一次）
	emailRateLimitKey := fmt.Sprintf("sign:rate:email:%s", req.Email)
	acquired, err := conf.MailRedis.SetIfAbsent(emailRateLimitKey, "1", signEmailCooldownTTL)
	if err != nil {
		sendSignResponse(w, false, "Failed to apply verification rate limit", nil)
		return
	}
	if !acquired {
		sendSignResponse(w, false, "Please wait before requesting another verification code", nil)
		return
	}

	// 如果启用了安全防护，检查同IP验证码请求次数
	if conf.SafeEnable && conf.ShouldApplyIPSignupLimits(ip) {
		ipCodeKey := fmt.Sprintf("sign:ip:codes:%s:%s", ip, time.Now().Format("2006-01-02"))
		codeCount, _ := conf.MailRedis.IncrWithExpiry(ipCodeKey, 24*time.Hour)
		if codeCount > 10 {
			sendSignResponse(w, false, "Too many verification codes requested from this IP today", nil)
			return
		}
	}

	// 生成6位验证码
	code := generateVerificationCode()

	// 存储验证码到Redis，10分钟过期
	codeKey := fmt.Sprintf("sign:code:%s", req.Email)
	if err := conf.MailRedis.Set(codeKey, code, signVerificationCodeTTL); err != nil {
		conf.MailRedis.DelKeys(emailRateLimitKey)
		sendSignResponse(w, false, "Failed to save verification code", nil)
		return
	}

	// 记录验证码发送日志
	appendSignupLog(ip, req.Email, "code_sent")

	// 发送验证码邮件
	if err := sendVerificationEmail(p, req.Email, code, referrerID); err != nil {
		conf.MailRedis.DelKeys(codeKey, emailRateLimitKey)
		sendSignResponse(w, false, "Failed to send verification email", nil)
		return
	}

	sendSignResponse(w, true, "Verification code sent successfully", map[string]string{
		"email": req.Email,
	})
}

// generateVerificationCode 生成6位数字验证码
func generateVerificationCode() string {
	n, err := cryptorand.Int(cryptorand.Reader, big.NewInt(1000000))
	if err != nil {
		return fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	}
	return fmt.Sprintf("%06d", n.Int64())
}

func normalizeGeneratedUsernameBase(email string) string {
	baseUsername := strings.TrimSpace(email)
	if at := strings.Index(baseUsername, "@"); at >= 0 {
		baseUsername = baseUsername[:at]
	}

	cleanUsername := strings.Map(func(r rune) rune {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			return r
		case r >= '0' && r <= '9':
			return r
		case r == '_' || r == '-':
			return r
		default:
			return '_'
		}
	}, baseUsername)

	cleanUsername = strings.Trim(cleanUsername, "_-")
	if cleanUsername == "" {
		return "xai_user"
	}

	if xstring.IsNum(cleanUsername) {
		cleanUsername = "xai_" + cleanUsername
	}

	if len(cleanUsername) < 4 {
		cleanUsername += "_user"
	}
	if len(cleanUsername) > 63 {
		cleanUsername = strings.Trim(cleanUsername[:63], "_-")
	}

	if !xstring.IsValidName(cleanUsername) {
		cleanUsername = "xai_user"
	}

	return cleanUsername
}

func generateRandomAlphaNum(length int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

	if length <= 0 {
		return ""
	}

	buf := make([]byte, length)
	max := big.NewInt(int64(len(alphabet)))
	for i := 0; i < length; i++ {
		n, err := cryptorand.Int(cryptorand.Reader, max)
		if err != nil {
			return strings.ToLower(xstring.RandString(length))
		}
		buf[i] = alphabet[n.Int64()]
	}
	return string(buf)
}

func generateSystemName(prefix string, p *ProxyHandler) string {
	for {
		username := prefix + generateRandomAlphaNum(systemNameLength)
		if !xstring.IsValidName(username) {
			continue
		}
		existingUser, _ := p.user.GetByName(username)
		if existingUser == nil {
			return username
		}
	}
}

func defaultAliasFromEmail(email string, fallback string) string {
	alias := normalizeGeneratedUsernameBase(email)
	if xstring.IsValidName(alias) {
		return alias
	}
	return fallback
}

// sendWelcomeEmailWithKey 发送包含API密钥的欢迎邮件
func sendWelcomeEmailWithKey(p *ProxyHandler, user *models.User, secretKey string) error {
	balance := models.CalculateBalance(user.CreditBalance)
	return SendWelcomeEmail(p, user, balance, secretKey)
}

// sendSignResponse 发送统一格式的响应
func sendSignResponse(w http.ResponseWriter, success bool, message string, data interface{}) {
	response := SignResponse{
		Success: success,
		Message: message,
		Data:    data,
	}

	w.Header().Set("Content-Type", "application/json")
	if !success {
		w.WriteHeader(http.StatusBadRequest)
	}

	json.NewEncoder(w).Encode(response)
}

// generateActivationToken 生成激活令牌
func generateActivationToken(email, code string, referrerID ...uint) (string, error) {
	token := ActivationToken{
		Email:     email,
		Code:      code,
		ExpiresAt: time.Now().Add(signActivationTokenTTL),
	}
	if len(referrerID) > 0 {
		token.ReferrerID = referrerID[0]
	}

	jsonData, err := json.Marshal(token)
	if err != nil {
		return "", err
	}

	opaqueToken := xcrypto.GenerateRandomString(48)
	tokenKey := fmt.Sprintf("sign:activate:%s", opaqueToken)

	if err := conf.MailRedis.Set(tokenKey, jsonData, signActivationTokenTTL); err != nil {
		return "", err
	}

	return opaqueToken, nil
}

// parseActivationToken 解析激活令牌
func parseActivationToken(tokenStr string) (*ActivationToken, error) {
	tokenKey := fmt.Sprintf("sign:activate:%s", strings.TrimSpace(tokenStr))
	payload, err := conf.MailRedis.Get(tokenKey)
	if err != nil {
		return nil, err
	}

	var token ActivationToken
	if err := json.Unmarshal([]byte(payload), &token); err != nil {
		return nil, err
	}

	// 检查是否过期
	if time.Now().After(token.ExpiresAt) {
		return nil, fmt.Errorf("token expired")
	}

	return &token, nil
}

func appendSignupLog(ip, email, action string) {
	logKey := fmt.Sprintf("sign:log:%s", time.Now().Format("2006-01-02"))
	logEntry := fmt.Sprintf("%s|%s|%s|%s", time.Now().Format("15:04:05"), ip, email, action)
	conf.MailRedis.AddValueToListWithLimit(logKey, logEntry, 1000)
	conf.MailRedis.Expire(logKey, 7*24*time.Hour)
}

func getActivationTokenFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	if err := r.ParseForm(); err == nil {
		if token := strings.TrimSpace(r.Form.Get("token")); token != "" {
			return token
		}
	}
	return strings.TrimSpace(r.URL.Query().Get("token"))
}

func showActivationPage(w http.ResponseWriter, r *http.Request) {
	tokenStr := getActivationTokenFromRequest(r)
	if tokenStr == "" {
		renderActivationPage(w, false, "Missing activation token", "")
		return
	}

	if _, err := parseActivationToken(tokenStr); err != nil {
		renderActivationPage(w, false, "Invalid or expired activation link", "")
		return
	}

	renderActivationConfirmPage(w, tokenStr)
}

// activateAccount 处理账户激活请求
func activateAccount(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	tokenStr := getActivationTokenFromRequest(r)
	if tokenStr == "" {
		renderActivationPage(w, false, "Missing activation token", "")
		return
	}

	// 解析令牌
	token, err := parseActivationToken(tokenStr)
	if err != nil {
		renderActivationPage(w, false, "Invalid or expired activation link", "")
		return
	}

	// 创建请求并调用验证函数
	req := SignRequest{
		Email:      token.Email,
		Code:       token.Code,
		ReferrerID: token.ReferrerID,
	}

	// 直接调用账户创建逻辑
	result := createAccountInternal(req, p)

	if result.Success {
		conf.MailRedis.DelKeys(fmt.Sprintf("sign:activate:%s", strings.TrimSpace(tokenStr)))
		// 提取 secretKey
		secretKey := ""
		if data, ok := result.Data.(map[string]interface{}); ok {
			if key, ok := data["secret_key"].(string); ok {
				secretKey = key
			}
		}
		renderActivationPage(w, true, "Account activated successfully!", secretKey)
	} else {
		renderActivationPage(w, false, result.Message, "")
	}
}

// createAccountInternal 内部账户创建逻辑（提取出来复用）
func createAccountInternal(req SignRequest, p *ProxyHandler) SignResponse {
	req.Email = xstring.NormalizeEmail(req.Email)
	req.Code = strings.TrimSpace(req.Code)
	req.ReferralCode = strings.TrimSpace(req.ReferralCode)

	// 验证邮箱格式
	if !xstring.IsValidEmail(req.Email) {
		return SignResponse{Success: false, Message: "Invalid email address"}
	}

	// 验证验证码
	if req.Code == "" {
		return SignResponse{Success: false, Message: "Verification code is required"}
	}

	// 从Redis获取验证码
	codeKey := fmt.Sprintf("sign:code:%s", req.Email)
	storedCode, err := conf.MailRedis.Get(codeKey)
	if err != nil || storedCode == "" {
		return SignResponse{Success: false, Message: "Verification code expired or invalid"}
	}

	// 验证码对比
	if storedCode != req.Code {
		return SignResponse{Success: false, Message: "Incorrect verification code"}
	}

	// 再次检查邮箱是否已被注册
	existingUser, _ := p.user.GetByNameOrEmail("", req.Email)
	if existingUser != nil {
		return SignResponse{Success: false, Message: "Email already registered"}
	}

	referrerID, err := resolveSignupReferrerID(req.ReferralCode, req.ReferrerID, p)
	if err != nil {
		return SignResponse{Success: false, Message: err.Error()}
	}

	namePrefix := ownerAccountNamePrefix
	if conf.SingleTenant {
		namePrefix = userAccountNamePrefix
	}
	username := generateSystemName(namePrefix, p)
	alias := defaultAliasFromEmail(req.Email, username)

	// 创建新用户
	secretKey := xcrypto.GenerateKey("sk-Xvs")
	publicKey := xcrypto.GenerateKey("pk-Xvs", 32)

	newUser := &models.User{
		Name:          username,
		Email:         req.Email,
		SecretKey:     secretKey,
		PublicKey:     publicKey,
		ReferrerID:    referrerID,
		Status:        true,
		PID:           1,
		DNA:           ".1.",
		CreditGranted: conf.XAICredit,
		Rates:         1,
		Factor:        1,
		Level:         1,
		Gear:          1,
		Role:          1,
		Tier:          1,
		Alias:         alias,
		BillingEmail:  req.Email,

		RPM: 60,
		RPH: 3600,
		RPD: 86400,
		TPM: 1280000,
		TPH: 12800000,
		TPD: 864000000,

		DailyLimit: max(conf.XAICredit, 120000),
		HardLimit:  max(conf.XAICredit, 120000),
		SoftLimit:  max(conf.XAICredit*0.8, 120000),
		UserLimit:  1,

		Resources:   make(models.AllowSet),
		AllowIPs:    make(models.AllowSet),
		AllowModels: make(models.AllowSet),
		AllowLevels: make(models.LevelSet),
		ModelMapper: make(models.ModelMapper),
		LevelMapper: make(models.LevelMapper),
		ModelLimits: make(models.ModelLimits),
	}

	// 设置加密密钥
	// 在单租户模式下，需要从全局变量获取 OID=1 的 EncryptionKey
	var encryptionKeyPlaintext string
	if conf.SingleTenant {
		newUser.OID = 1
		encryptionKeyPlaintext = GetGlobalEncryptionKey()
		if encryptionKeyPlaintext == "" {
			// 全局密钥尚未初始化，提示用户稍后再试
			return SignResponse{
				Success: false,
				Message: "System is initializing, please wait a moment and try again.",
			}
		}
		// 使用全局共享的 EncryptionKey 明文，用新用户的 SecretKey 加密
		newUser.EncryptionKey, _ = xcrypto.Encrypt(encryptionKeyPlaintext, newUser.SecretKey)
	} else {
		// 多租户模式或非 OID=1 用户，生成新的 EncryptionKey
		encryptionKeyPlaintext = xcrypto.GenerateEncryptionKey()
		newUser.EncryptionKey, _ = xcrypto.Encrypt(encryptionKeyPlaintext, newUser.SecretKey)
	}
	newUser.PartialKey = xcrypto.GetLastNChars(newUser.SecretKey, 20)

	// 设置初始余额
	now := time.Now()
	credit := models.Credit{
		Amount:    conf.XAICredit,
		Balance:   conf.XAICredit,
		Reference: "Sign-up bonus",
		GrantedAt: now,
		ExpiresAt: now.AddDate(0, 1, 0),
	}
	newUser.CreditBalance = models.CreditBalance{credit}
	newUser.ChargeAmount = conf.XAICredit

	// 设置默认等级
	newUser.AllowLevels[newUser.Level] = struct{}{}
	newUserRuntimeWarmed := false
	warmNewUserRuntime := func() {
		if newUserRuntimeWarmed {
			return
		}
		if newUser.OID == 0 {
			newUser.OID = newUser.ID
		}
		newUser.VirtualLevel = newUser.Level

		cacheKey := newUser.ID
		cacheTime := newUser.UpdatedAt
		if cacheTime.IsZero() {
			cacheTime = time.Now()
		}
		// Never publish the request-local object itself. A recursive update may
		// start as soon as the parent lock is released and mutate the cached user;
		// Redis serialization must read an independent immutable snapshot.
		runtimeUser := cloneUserState(newUser)
		p.userCache.Store(cacheKey, runtimeUser)
		p.userTime.Store(cacheKey, cacheTime)
		p.rememberUserKey(secretKey, newUser)
		delInvalidUser(secretKey, p)
		if err := conf.Redis.UpdateUser(newUser); err != nil {
			fmt.Printf("Failed to warm Redis cache for new user %d: %v\n", newUser.ID, err)
		}
		newUserRuntimeWarmed = true
	}

	// 保存用户（事务内锁父账号，确保并发注册时 user_n 一致）
	if newUser.PID > 0 && newUser.PID != newUser.ID {
		var parentRow *models.User
		var parentPersistedAt time.Time
		// Keep the same runtime -> database lock order used by account updates.
		// Without this lock, a scoped ACL restriction could commit between the
		// parent transaction and the cache refresh below, after which signup would
		// restore older, broader parent ACLs in memory and Redis.
		parentMu := p.getUserLock(newUser.PID)
		parentMu.lockForChange()
		parentMuLocked := true
		defer func() {
			if parentMuLocked {
				parentMu.unlockForChange()
			}
		}()
		if err := p.user.WithParentLockTx(newUser.PID, func(tx *gorm.DB, lockedParent *models.User) error {
			// In single-tenant mode the locked parent is also the owner.
			// Use the same revision for routing, limits and permissions.
			if conf.SingleTenant {
				newUser.Rates, newUser.Factor = lockedParent.Rates, lockedParent.Factor
				newUser.Level, newUser.Gear, newUser.Role = lockedParent.Level, lockedParent.Gear, lockedParent.Role
				newUser.RPM, newUser.RPH, newUser.RPD = lockedParent.RPM, lockedParent.RPH, lockedParent.RPD
				newUser.TPM, newUser.TPH, newUser.TPD = lockedParent.TPM, lockedParent.TPH, lockedParent.TPD
				newUser.AllowLevels = models.LevelSet{newUser.Level: {}}
			}
			newUser.Resources = maps.Clone(lockedParent.Resources)
			newUser.AllowModels = maps.Clone(lockedParent.AllowModels)
			if err := p.user.AddInTx(tx, newUser); err != nil {
				return err
			}

			userN, err := p.user.CountByPIDInTx(tx, lockedParent.ID)
			if err != nil {
				return err
			}
			parentRow = lockedParent
			parentRow.UserN = userN

			parentPersistedAt = time.Now()
			updates := map[string]interface{}{
				"user_n":     userN,
				"updated_at": parentPersistedAt,
			}
			return tx.Model(&models.User{}).Where("id = ?", lockedParent.ID).Updates(updates).Error
		}); err != nil {
			parentMu.unlockForChange()
			parentMuLocked = false
			return SignResponse{Success: false, Message: "Failed to create account"}
		}
		if signParentCommittedHook != nil {
			signParentCommittedHook(newUser.PID)
		}

		p.saveParentCountLocked(parentRow, parentPersistedAt)
		// Publish the child before releasing the parent lock. Scoped tree updates
		// also lock every ancestor, so they can only observe the fully initialized
		// child and can no longer be overwritten by a late signup cache warm.
		warmNewUserRuntime()
		parentMu.unlockForChange()
		parentMuLocked = false
		HandleUserChange(newUser.PID, p)
	} else {
		if err := p.user.Add(newUser); err != nil {
			return SignResponse{Success: false, Message: "Failed to create account"}
		}
	}

	warmNewUserRuntime()

	// 删除验证码
	conf.MailRedis.DelKeys(codeKey)

	// 发送欢迎邮件
	if err := sendWelcomeEmailWithKey(p, newUser, secretKey); err != nil {
		fmt.Printf("Failed to send welcome email: %v\n", err)
	}

	// 给新注册的 owner 用户发送 API 配置提醒（仅多租户模式）
	if !conf.SingleTenant {
		welcomeNews := &News{
			Title: "🔑 Configure Your API Keys / 配置您的 API 密钥",
			Content: `Welcome to XSI Control!
欢迎使用 XSI Control！

⚠️ Action Required / 需要操作

To start using the API service, please configure your third-party AI provider keys:
使用 API 服务前，请先配置您的第三方 AI 供应商密钥：

Quick Setup / 快速设置:
1. Visit Admin Portal / 访问配置后台: https://` + conf.XAIAdmin + `
2. Navigate to API Keys section / 进入 API Keys 配置区
3. Add your provider keys (OpenAI, Anthropic, etc.) / 添加供应商密钥

⚠️ Without API keys configured, your requests will not work.
未配置 API 密钥前，您的请求将无法正常工作。

📚 Documentation / 文档: https://` + conf.XAIDocs + ``,
			CreatedAt: time.Now(),
			ExpiresAt: time.Now().Add(7 * 24 * time.Hour),
			CreatedBy: "System",
		}

		userKey := fmt.Sprintf("news:user:%d", newUser.ID)
		if err := p.addNews(userKey, welcomeNews); err != nil {
			fmt.Printf("Failed to send onboarding news to user %d: %v\n", newUser.ID, err)
		}
	}

	return SignResponse{
		Success: true,
		Message: "Account created successfully",
		Data: map[string]interface{}{
			"email":      newUser.Email,
			"username":   newUser.Name,
			"secret_key": secretKey,
			"message":    "Your API key has been sent to your email",
		},
	}
}

func renderActivationConfirmPage(w http.ResponseWriter, token string) {
	tmplStr := `
<!DOCTYPE html>
<html lang="zh">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>Confirm XAI Account Activation</title>
    <style>
        body {
            font-family: Arial, sans-serif;
            margin: 0;
            padding: 0;
            background-color: #f4f4f4;
            display: flex;
            justify-content: center;
            align-items: center;
            min-height: 100vh;
        }
        .container {
            max-width: 560px;
            background-color: #ffffff;
            padding: 40px;
            border-radius: 10px;
            box-shadow: 0 0 20px rgba(0, 0, 0, 0.1);
            text-align: center;
        }
        .logo {
            width: 100px;
            margin-bottom: 30px;
        }
        h2 {
            color: #111827;
            margin-bottom: 18px;
        }
        p {
            color: #4b5563;
            line-height: 1.7;
            margin-bottom: 18px;
        }
        .button {
            display: inline-block;
            padding: 12px 32px;
            background-color: #0066cc;
            color: white;
            text-decoration: none;
            border: none;
            border-radius: 6px;
            cursor: pointer;
            font-size: 15px;
            font-weight: 600;
        }
        .button:hover {
            background-color: #0052a3;
        }
    </style>
</head>
<body>
    <div class="container">
        <img src="https://static.xsirouter.com/xai-logo.png" alt="XSI" class="logo">
        <h2>确认激活 / Confirm Activation</h2>
        <p>请点击下方按钮完成账户激活。<br>Please click the button below to complete account activation.</p>
        <form method="post" action="/x-sign/activate">
            <input type="hidden" name="token" value="{{.Token}}">
            <button type="submit" class="button">立即激活 / Activate Now</button>
        </form>
    </div>
</body>
</html>`

	tmpl, err := template.New("activation-confirm").Parse(tmplStr)
	if err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	data := struct {
		Token string
	}{
		Token: token,
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	tmpl.Execute(w, data)
}

// renderActivationPage 渲染激活结果页面
func renderActivationPage(w http.ResponseWriter, success bool, message string, secretKey string) {
	tmplStr := `
<!DOCTYPE html>
<html lang="zh">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>XAI Account Activation</title>
    <style>
        body {
            font-family: Arial, sans-serif;
            margin: 0;
            padding: 0;
            background-color: #f4f4f4;
            display: flex;
            justify-content: center;
            align-items: center;
            min-height: 100vh;
        }
        .container {
            max-width: 600px;
            background-color: #ffffff;
            padding: 40px;
            border-radius: 10px;
            box-shadow: 0 0 20px rgba(0, 0, 0, 0.1);
            text-align: center;
        }
        .logo {
            width: 100px;
            margin-bottom: 30px;
        }
        .icon {
            font-size: 72px;
            margin-bottom: 20px;
        }
        .success {
            color: #28a745;
        }
        .error {
            color: #dc3545;
        }
        h2 {
            color: #333;
            margin-bottom: 20px;
        }
        p {
            color: #666;
            line-height: 1.6;
            margin-bottom: 20px;
        }
        .key-container {
            background: linear-gradient(135deg, #667eea 0%, #764ba2 100%);
            border-radius: 10px;
            padding: 20px;
            margin: 25px 0;
            position: relative;
        }
        .key-label {
            color: #fff;
            font-size: 14px;
            margin-bottom: 10px;
            font-weight: 600;
        }
        .key-box {
            background-color: rgba(255, 255, 255, 0.95);
            border: 2px dashed #667eea;
            border-radius: 8px;
            padding: 15px;
            word-break: break-all;
            font-family: 'Courier New', monospace;
            font-size: 14px;
            color: #1e293b;
            margin-bottom: 15px;
        }
        .copy-btn {
            background-color: #fff;
            color: #667eea;
            border: none;
            padding: 10px 25px;
            border-radius: 6px;
            cursor: pointer;
            font-size: 14px;
            font-weight: 600;
            transition: all 0.3s;
            box-shadow: 0 2px 8px rgba(0, 0, 0, 0.1);
        }
        .copy-btn:hover {
            transform: translateY(-2px);
            box-shadow: 0 4px 12px rgba(0, 0, 0, 0.15);
        }
        .copy-btn.copied {
            background-color: #28a745;
            color: white;
        }
        .notice {
            background-color: #fff3cd;
            border-left: 4px solid #ffc107;
            padding: 15px;
            margin: 20px 0;
            text-align: left;
            border-radius: 5px;
        }
        .notice-title {
            color: #856404;
            font-weight: 600;
            margin-bottom: 8px;
        }
        .notice-text {
            color: #856404;
            font-size: 14px;
            line-height: 1.6;
            margin: 5px 0;
        }
        .button {
            display: inline-block;
            padding: 12px 30px;
            background-color: #0066cc;
            color: white;
            text-decoration: none;
            border-radius: 5px;
            transition: background-color 0.3s;
            margin-top: 10px;
        }
        .button:hover {
            background-color: #0052a3;
        }
    </style>
</head>
<body>
    <div class="container">
        <img src="https://static.xsirouter.com/xai-logo.png" alt="XSI" class="logo">
        {{if .Success}}
            <div class="icon success">✅</div>
            <h2>激活成功！/ Account Activated!</h2>
            <p>{{.Message}}</p>

            {{if .SecretKey}}
            <div class="key-container">
                <div class="key-label">🔑 您的 API 密钥 / Your API Key</div>
                <div class="key-box" id="apiKey">{{.SecretKey}}</div>
                <button class="copy-btn" onclick="copyKey()">📋 复制密钥 / Copy Key</button>
            </div>

            <div class="notice">
                <div class="notice-title">⚠️ 重要提示 / Important Notice</div>
                <div class="notice-text">
                    • 请立即复制并妥善保管您的 API 密钥<br>
                    • Please copy and save your API key securely<br><br>
                    • 详细的使用说明已发送到您的邮箱<br>
                    • Detailed instructions have been sent to your email
                </div>
            </div>
            {{end}}

            <a href="https://{{.RedirectURL}}" class="button">前往管理后台 / Go to Portal</a>
        {{else}}
            <div class="icon error">❌</div>
            <h2>激活失败 / Activation Failed</h2>
            <p>{{.Message}}</p>
            <a href="https://{{.RedirectURL}}" class="button">返回注册页面 / Back to Registration</a>
        {{end}}
    </div>

    <script>
        function copyKey() {
            const keyText = document.getElementById('apiKey').innerText;
            const btn = event.target;

            navigator.clipboard.writeText(keyText).then(() => {
                btn.textContent = '✓ 已复制 / Copied!';
                btn.classList.add('copied');

                setTimeout(() => {
                    btn.textContent = '📋 复制密钥 / Copy Key';
                    btn.classList.remove('copied');
                }, 2000);
            }).catch(err => {
                // Fallback for older browsers
                const textArea = document.createElement('textarea');
                textArea.value = keyText;
                document.body.appendChild(textArea);
                textArea.select();
                document.execCommand('copy');
                document.body.removeChild(textArea);

                btn.textContent = '✓ 已复制 / Copied!';
                btn.classList.add('copied');

                setTimeout(() => {
                    btn.textContent = '📋 复制密钥 / Copy Key';
                    btn.classList.remove('copied');
                }, 2000);
            });
        }
    </script>
</body>
</html>`

	tmpl, err := template.New("activation").Parse(tmplStr)
	if err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	// 根据 SingleTenant 模式选择跳转页面
	redirectURL := conf.XAIAdmin
	if conf.SingleTenant {
		redirectURL = conf.XAIManage
	}

	data := struct {
		Success     bool
		Message     string
		SecretKey   string
		RedirectURL string
	}{
		Success:     success,
		Message:     message,
		SecretKey:   secretKey,
		RedirectURL: redirectURL,
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	tmpl.Execute(w, data)
}

// sendVerificationEmail 发送验证码邮件（更新版）

func sendVerificationEmail(p *ProxyHandler, emailAddr, code string, referrerID ...uint) error {
	// 生成激活令牌
	token, err := generateActivationToken(emailAddr, code, referrerID...)
	if err != nil {
		return err
	}

	activationLink := buildActivationURL(token)

	data := email.VerificationData{
		BaseData: email.BaseData{
			Svc:  conf.XAISvc,
			Api:  conf.XAIApi,
			Year: time.Now().Year(),
		},
		ActivationURL: activationLink,
		Token:         token,
	}

	subject := "Activate Your XAI Account"

	return SendTemplateEmail(p, nil, []string{emailAddr}, subject, "verification", data)
}

// verifyAndCreateAccount 处理POST请求的账户创建
func verifyAndCreateAccount(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	var req SignRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		sendSignResponse(w, false, "Invalid request body", nil)
		return
	}

	// 获取IP并记录账户创建
	ip := getIP(r)

	result := createAccountInternal(req, p)

	// 记录账户创建日志
	if result.Success {
		appendSignupLog(ip, req.Email, "account_created")
	}

	sendSignResponse(w, result.Success, result.Message, result.Data)
}
