package handler

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"log"
	"reflect"
	"strconv"
	"strings"
	"time"

	"xsi/conf"
	"xsi/internal/email"
	"xsi/internal/queue"
	"xsi/internal/xstring"
	"xsi/models"
	"xsi/repo"
)

var (
	emailQueue     *queue.EmailClient
	emailTemplates map[string]*template.Template
)

const (
	subjectPrefix       = "[XSI]"
	emailEnqueuedLogKey = "EmailEnqueued"

	failoverEmailWindow       = 8 * time.Hour
	failoverEmailLimit  int64 = 3
)

func init() {
	// Tests supply a queue backed by their own Redis fixture.
	if conf.MailRedis != nil {
		redisAddr := conf.GetEnv("MAIL_REDIS_ADDR", conf.GetEnv("REDIS_ADDR"))
		redisPass := conf.GetEnv("MAIL_REDIS_PASS", conf.GetEnv("REDIS_PASS"))
		redisDB := int(conf.GetEnvInt64("MAIL_REDIS_DB", 1, 1))

		emailQueue = queue.NewEmailClient(redisAddr, redisPass, redisDB)
		log.Printf("Email queue initialized (Redis: %s, DB: %d)", redisAddr, redisDB)
	}

	// 初始化所有邮件模板
	emailTemplates = make(map[string]*template.Template)
	allTemplates := email.GetAllTemplates()

	for name, getTemplate := range allTemplates {
		tmpl := template.New(name).Funcs(email.ParseFuncMap)
		tmpl, err := tmpl.Parse(getTemplate())
		if err != nil {
			log.Fatalf("Error parsing %s template: %v", name, err)
		}
		emailTemplates[name] = tmpl
	}
}

func getOwnerNotificationEmail(oid uint) string {
	config := conf.OwnerConfigs.GetOrLoadConfig(oid)
	if config.XAIMail != "" {
		return config.XAIMail
	}
	return conf.XAIMail
}

func normalizeSubject(subject string) string {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return subjectPrefix + " Notification"
	}
	if len(subject) >= len(subjectPrefix) && strings.EqualFold(subject[:len(subjectPrefix)], subjectPrefix) {
		return subject
	}
	return subjectPrefix + " " + subject
}

func appendEmailEnqueuedLog(limit int, format string, args ...interface{}) {
	conf.Redis.AddValueToListWithLimit(
		emailEnqueuedLogKey,
		fmt.Sprintf(
			"%s Enqueued %s",
			time.Now().Format(conf.TimeFormat),
			fmt.Sprintf(format, args...),
		),
		int64(limit),
	)
}

// templateDataWrapper 包装数据并添加主题信息
type templateDataWrapper struct {
	Theme email.Theme
	Data  interface{}
}

// wrapDataWithTheme 使用反射将结构体字段和Theme合并到一个map
func wrapDataWithTheme(data interface{}, theme email.Theme) map[string]interface{} {
	result := make(map[string]interface{})
	addEmailTemplateDefaults(result, theme)

	flattenExportedFields(reflect.ValueOf(data), result)

	return result
}

// balanceCurrencySymbol prefixes every amount in emails: balances settle in CNY.
const balanceCurrencySymbol = "¥"

func addEmailTemplateDefaults(data map[string]interface{}, theme email.Theme) {
	data["Theme"] = theme
	data["CurrencySymbol"] = balanceCurrencySymbol
}

// flattenExportedFields 将结构体中的导出字段提升到结果 map 中,支持匿名字段递归展开
func flattenExportedFields(val reflect.Value, result map[string]interface{}) {
	if !val.IsValid() {
		return
	}

	if val.Kind() == reflect.Ptr {
		if val.IsNil() {
			return
		}
		val = val.Elem()
	}

	if val.Kind() != reflect.Struct {
		return
	}

	typ := val.Type()
	for i := 0; i < val.NumField(); i++ {
		field := typ.Field(i)
		// 仅处理导出字段
		if field.PkgPath != "" {
			continue
		}

		fieldValue := val.Field(i)
		result[field.Name] = fieldValue.Interface()

		if field.Anonymous {
			flattenExportedFields(fieldValue, result)
		}
	}
}

type preparedTemplateEmail struct {
	payload  queue.SendEmailPayload
	priority queue.Priority
	uid      uint
}

func prepareTemplateEmail(user *models.User, to []string, subject, templateName string, data interface{}) (*preparedTemplateEmail, error) {
	subject = normalizeSubject(subject)
	// 获取模板
	tmpl, exists := emailTemplates[templateName]
	if !exists {
		return nil, fmt.Errorf("unknown template name: %s", templateName)
	}

	// 获取邮件样式主题
	theme := email.GetTheme(templateName)

	// 将Theme嵌入到数据中
	// 如果数据已经是map,添加Theme字段
	// 否则创建一个包装结构
	var wrappedData interface{}
	if dataMap, ok := data.(map[string]interface{}); ok {
		if dataMap == nil {
			dataMap = make(map[string]interface{})
		}
		addEmailTemplateDefaults(dataMap, theme)
		wrappedData = dataMap
	} else {
		// 使用反射将原始数据和Theme合并
		wrappedData = struct {
			Theme email.Theme
			Data  interface{}
		}{
			Theme: theme,
			Data:  data,
		}
		// 为了让模板可以直接访问原始数据字段,我们需要将它们提升到顶层
		// 这里使用一个简单的方法:将原始struct的字段复制到新的map
		wrappedData = wrapDataWithTheme(data, theme)
	}

	// 渲染模板内容
	var contentBuf bytes.Buffer
	if err := tmpl.Execute(&contentBuf, wrappedData); err != nil {
		log.Printf("Error rendering template: %v", err)
		return nil, err
	}

	// 渲染完整的邮件HTML
	finalHTML, err := email.RenderTemplate(theme, subject, contentBuf.String())
	if err != nil {
		log.Printf("Error rendering final email: %v", err)
		return nil, err
	}

	// 过滤并去重收件人，避免同一地址重复投递
	validTo := make([]string, 0, len(to))
	seenTo := make(map[string]struct{}, len(to))
	for _, emailAddr := range to {
		emailAddr = strings.TrimSpace(emailAddr)
		if emailAddr == "" || !strings.Contains(emailAddr, "@") {
			continue
		}
		normalized := strings.ToLower(emailAddr)
		if _, exists := seenTo[normalized]; exists {
			continue
		}
		seenTo[normalized] = struct{}{}
		validTo = append(validTo, emailAddr)
	}

	if len(validTo) == 0 {
		return nil, fmt.Errorf("no valid recipients")
	}

	// 初始化 UID/OID 和 SMTP 配置
	var uid uint
	var oid uint
	var smtpConfig *queue.SMTPConfig

	// 如果 user 不为 nil，尝试获取 Owner 的邮件配置
	if user != nil {
		uid = user.ID
		oid = user.OID

		// 获取Owner的邮件配置
		ownerConfig := conf.OwnerConfigs.GetOrLoadConfig(user.OID)

		// 如果Owner有自定义配置，使用它
		if ownerConfig.EmailSMTP != "" && ownerConfig.EmailAuth != "" && ownerConfig.EmailPass != "" {
			port := 465
			if ownerConfig.EmailPort != "" {
				if p, err := strconv.Atoi(ownerConfig.EmailPort); err == nil {
					port = p
				}
			}

			smtpConfig = &queue.SMTPConfig{
				Host:   ownerConfig.EmailSMTP,
				Port:   port,
				Auth:   ownerConfig.EmailAuth,
				Pass:   ownerConfig.EmailPass,
				Sender: ownerConfig.EmailSender,
				TLS:    true,
			}
		}
	} else {
		oid = 0 // 系统邮件使用 OID 0
	}

	// 创建邮件 payload
	return &preparedTemplateEmail{
		payload: queue.SendEmailPayload{
			OID:        oid,
			To:         validTo,
			Subject:    subject,
			HTML:       finalHTML,
			SMTPConfig: smtpConfig,
		},
		priority: getPriorityForTemplate(user, templateName),
		uid:      uid,
	}, nil
}

// SendTemplateEmail renders a template and appends it to the mail stream.
func SendTemplateEmail(p *ProxyHandler, user *models.User, to []string, subject, templateName string, data interface{}) error {
	prepared, err := prepareTemplateEmail(user, to, subject, templateName, data)
	if err != nil {
		return err
	}

	// 发送到队列
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = emailQueue.Enqueue(ctx, prepared.payload, prepared.priority)
	if err != nil {
		log.Printf("Failed to enqueue email: template=%s, uid=%d, oid=%d, priority=%s, err=%v",
			templateName, prepared.uid, prepared.payload.OID, prepared.priority, err)
		return err
	}

	log.Printf("Email enqueued: template=%s, uid=%d, oid=%d, priority=%s, to=%v",
		templateName, prepared.uid, prepared.payload.OID, prepared.priority, prepared.payload.To)

	return nil
}

// SendTemplateEmailIdempotent renders a template and atomically appends it to
// the mail stream together with an idempotency marker. The returned boolean is
// true when an earlier request already enqueued the same payload.
func SendTemplateEmailIdempotent(
	p *ProxyHandler,
	user *models.User,
	to []string,
	subject string,
	templateName string,
	data interface{},
	idempotencyScope string,
	payloadDigest string,
	ttl time.Duration,
) (bool, error) {
	prepared, err := prepareTemplateEmail(user, to, subject, templateName, data)
	if err != nil {
		return false, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	enqueued, err := emailQueue.EnqueueIdempotent(
		ctx,
		prepared.payload,
		prepared.priority,
		idempotencyScope,
		payloadDigest,
		ttl,
	)
	if err != nil {
		log.Printf("Failed to enqueue idempotent email: template=%s, uid=%d, oid=%d, priority=%s, err=%v",
			templateName, prepared.uid, prepared.payload.OID, prepared.priority, err)
		return false, err
	}
	if !enqueued {
		log.Printf("Email enqueue deduplicated: template=%s, uid=%d, oid=%d, priority=%s",
			templateName, prepared.uid, prepared.payload.OID, prepared.priority)
		return true, nil
	}

	log.Printf("Email enqueued idempotently: template=%s, uid=%d, oid=%d, priority=%s, to=%v",
		templateName, prepared.uid, prepared.payload.OID, prepared.priority, prepared.payload.To)
	return false, nil
}

// getPriorityForTemplate determines email priority based on template
func getPriorityForTemplate(user *models.User, templateName string) queue.Priority {
	// 系统邮件或高优先级状态邮件使用最高优先级
	if user == nil ||
		templateName == "suspended" ||
		templateName == "groupBuyFormed" ||
		templateName == "fulfillmentDead" ||
		templateName == "subscriptionLevelReset" ||
		templateName == "refundReconcileStale" {
		return queue.PriorityCritical
	}

	// 重要邮件
	if templateName == "welcome" || templateName == "funded" || templateName == "revenueDailyReport" {
		return queue.PriorityImportant
	}

	// 默认优先级
	return queue.PriorityDefault
}

// SendOwnerEmail sends email to owner (convenience function)
func SendOwnerEmail(p *ProxyHandler, ownerID uint, to []string, subject, templateName string, data interface{}) error {
	tempUser := &models.User{OID: ownerID}
	return SendTemplateEmail(p, tempUser, to, subject, templateName, data)
}

// ============================================================================
// Specific email sending functions
// ============================================================================

func SendWelcomeEmail(p *ProxyHandler, user *models.User, balance float64, secretKey string) error {
	subState := buildSubAccountEmailState(user, balance)
	data := email.WelcomeData{
		BaseData: email.BaseData{
			Docs:        conf.XAIDocs,
			Svc:         conf.XAISvc,
			Api:         conf.XAIApi,
			Admin:       conf.XAIAdmin,
			Manage:      conf.XAIManage,
			ManageLabel: subState.ManageLabel,
			Year:        time.Now().Year(),
		},
		Name:           getDisplayName(user),
		ID:             user.ID,
		CreditGranted:  user.CreditGranted,
		Balance:        balance,
		UserApiBalance: conf.UserApiBalance,
		SecretKey:      secretKey,
		SingleTenant:   conf.SingleTenant,
		QrCode:         resolveSupportQRCode(user),
	}

	to := []string{user.Email}
	subject := "Welcome to XAI - Your Account is Ready!"

	err := SendTemplateEmail(p, user, to, subject, "welcome", data)
	if err == nil {
		appendEmailEnqueuedLog(10000, "Welcome %d %d %s %s %s %.2f",
			user.PID, user.ID, user.Name,
			user.Email, user.BillingEmail, user.CreditGranted)
	}
	return err
}

func SendBalanceEmail(p *ProxyHandler, user *models.User, balance float64) error {
	times, _ := p.local.IncrWithExpiry(fmt.Sprintf("Balance:%d", user.ID), 1, 7*24*time.Hour)
	if times > 2 {
		return nil
	}

	redisKey := fmt.Sprintf("email:%d", user.ID)
	if conf.Redis.Exists(redisKey) {
		return nil
	}

	subState := buildSubAccountEmailState(user, balance)
	data := email.BalanceData{
		BaseData: email.BaseData{
			Docs:   conf.XAIDocs,
			Svc:    conf.XAISvc,
			Api:    conf.XAIApi,
			Manage: conf.XAIManage,
			Year:   time.Now().Year(),
		},
		Name:           getDisplayName(user),
		ID:             user.ID,
		Balance:        balance,
		UserApiBalance: conf.UserApiBalance,
		Remind:         subState.LowBalanceReminder,
		QrCode:         resolveSupportQRCode(user),
	}

	to := xstring.EmailStrings(user.Email, user.BillingEmail)
	subject := "API usage has reached the system threshold"

	err := SendTemplateEmail(p, user, to, subject, "balance", data)
	if err == nil {
		conf.Redis.Set(redisKey, 1, 7*24*time.Hour)
		appendEmailEnqueuedLog(10000, "Balance %d %d %s %s %s %.2f",
			user.PID, user.ID, user.Name,
			user.Email, user.BillingEmail, balance)
	}
	return err
}

func SendFundedEmail(p *ProxyHandler, user *models.User, creditGranted float64, balance float64, expiry time.Time, reference ...string) error {
	ref := ""
	if len(reference) > 0 {
		ref = reference[0]
	}
	expiryText := ""
	if !expiry.IsZero() {
		expiryText = expiry.Format(conf.TimeFormat)
	}

	subState := buildSubAccountEmailState(user, balance)
	data := email.FundedData{
		BaseData: email.BaseData{
			Docs:   conf.XAIDocs,
			Svc:    conf.XAISvc,
			Api:    conf.XAIApi,
			Manage: conf.XAIManage,
			Year:   time.Now().Year(),
		},
		Name:           getDisplayName(user),
		ID:             user.ID,
		CreditGranted:  creditGranted,
		Balance:        balance,
		Expiry:         expiryText,
		UserApiBalance: conf.UserApiBalance,
		IsPositive:     creditGranted > 0,
		CanCreateSubs:  subState.CanCreateSubs,
		ShowPausedNote: subState.LowBalanceReminder && creditGranted <= 0,
		ThresholdLabel: subState.ThresholdLabel,
		Reference:      ref,
		QrCode:         resolveSupportQRCode(user),
	}

	subject := "Your XAI API account has been funded"
	to := xstring.EmailStrings(user.Email, user.BillingEmail)

	err := SendTemplateEmail(p, user, to, subject, "funded", data)
	if err == nil {
		appendEmailEnqueuedLog(10000, "Funded %d %d %s %s %s %.2f %.2f",
			user.PID, user.ID, user.Name,
			user.Email, user.BillingEmail,
			creditGranted, balance)
	}
	return err
}

func SendDeleteEmail(p *ProxyHandler, user *models.User) error {
	data := email.DeleteData{
		BaseData: email.BaseData{
			Docs: conf.XAIDocs,
			Svc:  conf.XAISvc,
			Year: time.Now().Year(),
		},
		Name:       getDisplayName(user),
		ID:         user.ID,
		CreditUsed: user.CreditUsed,
		QrCode:     resolveSupportQRCode(user),
	}

	subject := "Your XAI API account has been deleted"
	to := xstring.EmailStrings(user.Email, user.BillingEmail)

	err := SendTemplateEmail(p, user, to, subject, "delete", data)
	if err == nil {
		appendEmailEnqueuedLog(10000, "Delete %d %d %s %s %s %.2f",
			user.PID, user.ID, user.Name,
			user.Email, user.BillingEmail,
			user.CreditUsed)
	}
	return err
}

func SendSuspendedEmail(p *ProxyHandler, user *models.User, balance float64) error {
	times, _ := p.local.IncrWithExpiry(fmt.Sprintf("Suspended:%d", user.ID), 1, time.Hour)
	if times > 1 {
		return nil
	}

	redisKey := fmt.Sprintf("email:%s", user.Email)
	times, _ = conf.Redis.IncrWithExpiry(redisKey, time.Hour)
	if times > 1 {
		return nil
	}

	data := email.SuspendedData{
		BaseData: email.BaseData{
			Docs:   conf.XAIDocs,
			Svc:    conf.XAISvc,
			Api:    conf.XAIApi,
			Manage: conf.XAIManage,
			Year:   time.Now().Year(),
		},
		Name:           getDisplayName(user),
		ID:             user.ID,
		Balance:        balance,
		UserMinBalance: conf.UserMinBalance,
		QrCode:         resolveSupportQRCode(user),
	}

	subject := "Your XAI API Access Suspended"
	to := xstring.EmailStrings(user.Email, user.BillingEmail)

	err := SendTemplateEmail(p, user, to, subject, "suspended", data)
	if err == nil {
		conf.Redis.Set(redisKey, 1, time.Hour)
		appendEmailEnqueuedLog(10000, "Suspended %d %d %s %s %s %.2f",
			user.PID, user.ID, user.Name,
			user.Email, user.BillingEmail, balance)
	}
	return err
}

func SendInfoEmail(p *ProxyHandler, user *models.User, key *models.Key, xModel string, requestURL string, subject string, requestBody string) error {
	times, _ := p.local.IncrWithExpiry(fmt.Sprintf("Info:%d", user.ID), 1, 3*time.Hour)
	if times > 2 {
		return nil
	}

	redisKey := fmt.Sprintf("email:%s", user.PartialKey)
	times, _ = conf.Redis.IncrWithExpiry(redisKey, 3*time.Hour)
	if times > 2 {
		return nil
	}

	data := email.InfoData{
		BaseData: email.BaseData{
			Svc:  conf.XAISvc,
			Year: time.Now().Year(),
		},
		Name:        getDisplayName(user),
		ID:          user.ID,
		UserLevel:   user.Level,
		KeyLevel:    key.Level,
		KeyID:       key.ID,
		KeyProvider: key.Provider,
		XModel:      xModel,
		RequestURL:  requestURL,
		RequestBody: requestBody,
		Times:       times,
	}

	ownerEmail := getOwnerNotificationEmail(user.OID)
	to := xstring.EmailStrings(ownerEmail)

	err := SendTemplateEmail(p, user, to, subject, "info", data)
	if err == nil {
		conf.Redis.Set(redisKey, 1, time.Hour)
		appendEmailEnqueuedLog(10000, "Info %d %d %s %s to %s %d %s",
			user.PID, user.ID, user.Name,
			xModel, ownerEmail, times, requestURL)
	}
	return err
}

func SendExpiryEmail(p *ProxyHandler, user *models.User, balance float64) error {
	times, _ := p.local.IncrWithExpiry(fmt.Sprintf("Expiry:%d", user.ID), 1, 240*time.Hour)
	if times > 2 {
		return nil
	}

	redisKey := fmt.Sprintf("email:expiry:%d", user.ID)
	if conf.Redis.Exists(redisKey) {
		return nil
	}

	data := email.ExpiryData{
		BaseData: email.BaseData{
			Docs:   conf.XAIDocs,
			Svc:    conf.XAISvc,
			Api:    conf.XAIApi,
			Manage: conf.XAIManage,
			Year:   time.Now().Year(),
		},
		Name:    getDisplayName(user),
		ID:      user.ID,
		Balance: balance,
		QrCode:  resolveSupportQRCode(user),
	}

	subject := "Your XAI API Account is Expiring Soon"
	to := xstring.EmailStrings(user.Email, user.BillingEmail)

	conf.Redis.Set(redisKey, 1, 240*time.Hour)
	appendEmailEnqueuedLog(10000, "Expiry %d %d %s %s %s %.2f",
		user.PID, user.ID, user.Name,
		user.Email, user.BillingEmail, balance)
	return SendTemplateEmail(p, user, to, subject, "expiry", data)
}

func SendGroupFailoverEmail(p *ProxyHandler, user *models.User, model string, fromLevel, toLevel int, ttl time.Duration, threshold int) error {
	if user == nil {
		return fmt.Errorf("user is nil")
	}

	ttl = normalizeTTL(ttl, time.Hour)
	ownerEmail := getOwnerNotificationEmail(user.OID)
	to := xstring.EmailStrings(ownerEmail)
	if len(to) == 0 {
		return fmt.Errorf("no recipients for group failover email")
	}

	if !allowFailoverEmail(p, user.ID) {
		return nil
	}
	if !allowFailoverOwnerEmail(p, user.OID) {
		return nil
	}

	data := email.FailoverData{
		BaseData: email.BaseData{
			Docs:   conf.XAIDocs,
			Svc:    conf.XAISvc,
			Api:    conf.XAIApi,
			Manage: conf.XAIManage,
			Year:   time.Now().Year(),
		},
		Name:        getDisplayName(user),
		ID:          user.ID,
		Scope:       "group",
		Model:       model,
		From:        fmt.Sprintf("Group %d", fromLevel),
		To:          fmt.Sprintf("Group %d", toLevel),
		Threshold:   threshold,
		TriggeredAt: time.Now().Format(conf.TimeFormat),
		TTLMinutes:  ttlToMinutes(ttl),
	}

	subject := "Model Group Failover Notice"
	return SendTemplateEmail(p, user, to, subject, "failover", data)
}

func SendModelFailoverEmail(p *ProxyHandler, user *models.User, model, fallback string, ttl time.Duration, threshold int) error {
	if user == nil {
		return fmt.Errorf("user is nil")
	}

	ttl = normalizeTTL(ttl, time.Hour)
	ownerEmail := getOwnerNotificationEmail(user.OID)
	to := xstring.EmailStrings(ownerEmail)
	if len(to) == 0 {
		return fmt.Errorf("no recipients for model failover email")
	}

	if !allowFailoverEmail(p, user.ID) {
		return nil
	}
	if !allowFailoverOwnerEmail(p, user.OID) {
		return nil
	}

	data := email.FailoverData{
		BaseData: email.BaseData{
			Docs:   conf.XAIDocs,
			Svc:    conf.XAISvc,
			Api:    conf.XAIApi,
			Manage: conf.XAIManage,
			Year:   time.Now().Year(),
		},
		Name:        getDisplayName(user),
		ID:          user.ID,
		Scope:       "model",
		Model:       model,
		From:        model,
		To:          fallback,
		Threshold:   threshold,
		TriggeredAt: time.Now().Format(conf.TimeFormat),
		TTLMinutes:  ttlToMinutes(ttl),
	}

	subject := "Model Mapping Failover Notice"
	return SendTemplateEmail(p, user, to, subject, "failover", data)
}

func normalizeTTL(ttl time.Duration, fallback time.Duration) time.Duration {
	if ttl <= 0 {
		return fallback
	}
	if ttl < time.Minute {
		return time.Minute
	}
	return ttl
}

func ttlToMinutes(ttl time.Duration) int {
	minutes := int(ttl / time.Minute)
	if ttl%time.Minute != 0 {
		minutes++
	}
	if minutes <= 0 {
		minutes = 1
	}
	return minutes
}

func allowEmailRateLimit(p *ProxyHandler, localKey, redisKey string, window time.Duration, limit int64) bool {
	if p != nil && p.local != nil {
		if count, _ := p.local.IncrWithExpiry(localKey, 1, window); count > limit {
			return false
		}
	}

	if count, err := conf.Redis.IncrWithExpiry(redisKey, window); err == nil && count > limit {
		return false
	}

	return true
}

func allowFailoverEmail(p *ProxyHandler, userID uint) bool {
	rateKey := fmt.Sprintf("email:failover:%d", userID)
	return allowEmailRateLimit(p, rateKey, rateKey, failoverEmailWindow, failoverEmailLimit)
}

func allowFailoverOwnerEmail(p *ProxyHandler, ownerID uint) bool {
	rateKey := fmt.Sprintf("email:failover:owner:%d", ownerID)
	return allowEmailRateLimit(p, rateKey, rateKey, failoverEmailWindow, failoverEmailLimit)
}

func SendRotationEmail(p *ProxyHandler, parent *models.User, user *models.User, newKey string, balance float64) error {
	data := email.RotationData{
		BaseData: email.BaseData{
			Docs:   conf.XAIDocs,
			Svc:    conf.XAISvc,
			Api:    conf.XAIApi,
			Manage: conf.XAIManage,
			Year:   time.Now().Year(),
		},
		Name:       getDisplayName(user),
		ID:         user.ID,
		Email:      user.Email,
		NewKey:     newKey,
		Balance:    balance,
		ParentName: getDisplayName(parent),
		PID:        parent.ID,
		Timestamp:  time.Now().Format(conf.TimeFormat),
		QrCode:     resolveSupportQRCode(user),
	}

	subject := "Your XAI API Key Has Been Rotated"
	to := xstring.EmailStrings(user.Email, user.BillingEmail)

	err := SendTemplateEmail(p, user, to, subject, "rotation", data)
	if err == nil {
		appendEmailEnqueuedLog(10000, "Rotation %d %d %s %s by %s(%d)",
			user.PID, user.ID, user.Name,
			user.Email, parent.Name, parent.ID)
	}
	return err
}

// SendNewCallerIPEmail tells an account that its key was used from addresses it
// had not been used from before. It goes to the account's own address only.
func SendNewCallerIPEmail(p *ProxyHandler, user *models.User, fresh []repo.CallerIP, last bool) error {
	ips := make([]email.NewCallerIP, 0, len(fresh))
	for _, entry := range fresh {
		ips = append(ips, email.NewCallerIP{IP: entry.IP, UserAgent: entry.UserAgent})
	}
	data := email.NewCallerIPData{
		BaseData: email.BaseData{
			Docs:   conf.XAIDocs,
			Svc:    conf.XAISvc,
			Api:    conf.XAIApi,
			Manage: conf.XAIManage,
			Year:   time.Now().Year(),
		},
		Name:      getDisplayName(user),
		ID:        user.ID,
		IPs:       ips,
		Last:      last,
		Timestamp: time.Now().Format(conf.TimeFormat),
	}

	subject := "Your XAI API Key Was Used From a New IP"
	to := xstring.EmailStrings(user.Email)

	err := SendTemplateEmail(p, user, to, subject, "newCallerIP", data)
	if err == nil {
		appendEmailEnqueuedLog(10000, "NewCallerIP %d %d %s %s %v",
			user.PID, user.ID, user.Name, user.Email, ips)
	}
	return err
}

func buildActivationURL(token string) string {
	base := strings.TrimSpace(conf.XAIApi)
	if base == "" || token == "" {
		return ""
	}
	base = strings.TrimRight(base, "/")
	if strings.HasPrefix(base, "http://") || strings.HasPrefix(base, "https://") {
		return fmt.Sprintf("%s/x-sign/activate?token=%s", base, token)
	}
	return fmt.Sprintf("https://%s/x-sign/activate?token=%s", base, token)
}
