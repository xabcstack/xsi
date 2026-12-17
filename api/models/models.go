package models

import (
	"bytes"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

const (
	TimeFormat                   = "2006-01-02 15:04:05.000"
	MaxCreditLimit               = 90000000000000000000.0
	MaxDaysToAdd                 = 365 * 100
	SubscriptionReferenceMarker  = "[SUB]"
	DebtCarryReferenceBase       = "Debt carry"
	creditBucketCompactThreshold = 12
	refundBucketCompactWindow    = 7 * 24 * time.Hour
	refundAggregateMarker        = "Refund Aggregated by system"
)

type FundingSource string

const (
	FundingSourceAuto         FundingSource = ""
	FundingSourceSubscription FundingSource = "subscription"
	FundingSourcePayg         FundingSource = "payg"
)

type User struct {
	ID                 uint          `gorm:"primaryKey"`
	OID                uint          `gorm:"column:oid;not null;index:idx_users_oid;comment:Keys Owner ID"`
	PID                uint          `gorm:"column:pid;not null;default:1;index:idx_pid;comment:父ID,如果为1则表示该User是一级主User,其拥有配置管理XAIControl的权限"`
	DNA                string        `gorm:"type:text;default:'.1.';comment:User 遗传DNA,用来跟踪,管理和观察一个User族群的分布"`
	Name               string        `gorm:"size:64;not null;uniqueIndex:uk_name;comment:User 唯一标识,其中 root 名称的User为系统超级管理员"`
	Level              int           `gorm:"not null;default:1;comment:User 层级(可以与 Key 层级对应,user.Level 选择对应的 Key.Level 中的 XAI 服务凭证官方 API Keys 进行轮询请求服务)"`
	Tier               int           `gorm:"not null;default:0;comment:User 充值等级,数字越小等级越低(0-10级)"`
	Gear               int           `gorm:"not null;comment:User 档位,数字越小档位越低,关联漂移调度场景,调用失败情况下,0档没有漂移调度"`
	Role               int           `gorm:"not null;default:0;comment:User 角色属性,Role 为3表示包月订阅用户"`
	Rates              float64       `gorm:"not null;default:1;comment:User 费用计算倍率(在父User生成关联子User的情况下,父User可以自定义其子User费用倍率,从而获得代理收益)"`
	Factor             float64       `gorm:"not null;default:1;comment:User 费用计算系数(系统设定,由 Owner User控制)"`
	CreditUsed         float64       `gorm:"not null;default:0;comment:根据不同模型消费的 prompt_tokens 和 completion_tokens 乘以各自对应的计算因子换算为服务消费的资金累积"`
	CreditBalance      CreditBalance `gorm:"type:jsonb;not null;default:'[]';comment:User关联的一系列信用额度,每个信用额度都有一个金额,授予日期和到期日期"`
	CreditGranted      float64       `gorm:"not null;default:0;comment:最新一次充值期间授予User的信用额度"`
	ChargeAmount       float64       `gorm:"not null;default:0;comment:User 消费额度累计"`
	DailyLimit         float64       `gorm:"not null;default:1000000000000;comment:当您的组织每日达到此使用阈值时,后续请求将被拒绝"`
	HardLimit          float64       `gorm:"not null;default:1000000000000;comment:当您的组织每月达到此使用阈值时,后续请求将被拒绝"`
	SoftLimit          float64       `gorm:"not null;default:1000000000000;comment:当您的组织每月达到此使用阈值时,将发送通知邮件"`
	RPM                int64         `gorm:"not null;default:999999999999999999;comment:请求RRM限速,999999999999999999代表不限速,小于1000000000000代表每分最大请求次数"`
	RPH                int64         `gorm:"not null;default:999999999999999999;comment:请求RPM限速,999999999999999999代表不限速,小于1000000000000代表每时最大请求次数"`
	RPD                int64         `gorm:"not null;default:999999999999999999;comment:请求RPM限速,999999999999999999代表不限速,小于1000000000000代表每天最大请求次数"`
	TPM                int64         `gorm:"not null;default:999999999999999999;comment:请求TPM限量,999999999999999999代表不限量,小于9000000000000代表每分最大请求tokens数量"`
	TPH                int64         `gorm:"not null;default:999999999999999999;comment:请求TPH限量,999999999999999999代表不限量,小于9000000000000代表每分最大请求tokens数量"`
	TPD                int64         `gorm:"not null;default:999999999999999999;comment:请求TPM限量,999999999999999999代表不限量,小于9000000000000代表每分最大请求tokens数量"`
	UserLimit          int64         `gorm:"not null;default:0;comment:User 所能拥有的子User最大数量,按配置限制"`
	UserN              int64         `gorm:"not null;default:0;comment:User 已创建的直属子User数量"`
	Requests           int64         `gorm:"not null;default:0;comment:User 调用 XAI 服务次数累计"`
	EncryptionKey      string        `gorm:"size:128;not null;comment:传递 EncryptionKey"`
	PartialKey         string        `gorm:"size:20;not null;uniqueIndex:uk_user_partial_key;comment:User 使用 XAI 服务凭证,Virtual API Key(后20位)"`
	SecretKey          string        `gorm:"size:128;not null;uniqueIndex:uk_user_secret_key;comment:User 使用 XAI 服务凭证,Virtual API Key(加密)"`
	PublicKey          string        `gorm:"size:32;not null;uniqueIndex:uk_user_public_key;comment:用于公开查询的API Key"`
	ReferrerID         uint          `gorm:"not null;default:0;index:idx_users_referrer_id;comment:推荐人User ID"`
	ReferralRewardedAt *time.Time    `gorm:"comment:推荐奖励发放时间"`
	Resources          AllowSet      `gorm:"type:jsonb;not null;default:'{}';comment:允许调用的白名单 API Resources 集合"`
	AllowIPs           AllowSet      `gorm:"type:jsonb;not null;default:'{}';comment:允许调用的白名单 IP 集合"`
	AllowModels        AllowSet      `gorm:"type:jsonb;not null;default:'{}';comment:允许调用的白名单 Model 集合"`
	AllowLevels        LevelSet      `gorm:"type:jsonb;not null;default:'{}';comment:允许调用的 Level 集合, 调用者可以在不同 Level 的 Key 之间漂移调用, 系统自动切换 XAI Provider"`
	AllowedDomains     AllowSet      `gorm:"type:jsonb;not null;default:'{}';comment:允许调用查询API的域名白名单 (CORS)"`
	ModelLimits        ModelLimits   `gorm:"type:jsonb;not null;default:'{}';comment:模型维度的限制配置"`
	ModelMapper        ModelMapper   `gorm:"type:jsonb;not null;default:'{}';comment:模型映射"`
	LevelMapper        LevelMapper   `gorm:"type:jsonb;not null;default:'{}';comment:模型服务商映射"`
	BillingEmail       string        `gorm:"size:512;comment:账单通知邮箱,不要求唯一性"`
	InvoiceInfo        InvoiceInfo   `gorm:"type:jsonb;not null;default:'{}';comment:User 默认发票抬头信息"`
	Email              string        `gorm:"size:128;not null;uniqueIndex:uk_email;comment:User邮箱"`
	Alias              string        `gorm:"size:64;comment:User 的个性化名称,用于在界面上显示,不要求唯一性"`
	QRCode             string        `gorm:"size:128;null;comment:User 二维码图片URL,一般继承自父 User"`
	Status             bool          `gorm:"not null;default:1;comment:User 状态 1: 正常 0: 禁用"`
	Suspended          bool          `gorm:"not null;default:0;comment:User API 是否被临时冻结"`
	CreatedAt          time.Time     `gorm:"not null;default:CURRENT_TIMESTAMP;comment:创建时间"`
	UpdatedAt          time.Time     `gorm:"not null;default:CURRENT_TIMESTAMP;comment:更新时间"`

	// 运行时缓存字段（不存储到数据库）
	VirtualLevel int    `gorm:"-"` // User 虚拟层级（在约束条件下动态变化，常态与 user.Level 一致）
	FundingType  string `gorm:"-" json:",omitempty"`
}

type Key struct {
	ID         uint      `gorm:"primaryKey"`
	OID        uint      `gorm:"column:oid;not null;index:idx_keys_oid;comment:Keys Owner ID"`
	Name       string    `gorm:"size:256;default:'';comment:Key 备注名称或描述,与实际调用无关"`
	Level      int       `gorm:"not null;default:1;comment:Key 分组"`
	Provider   string    `gorm:"size:256;default:'https://api.openai.com';comment:Model Provider"`
	SecretKey  string    `gorm:"size:4096;not null;comment:所属 AI 服务凭证官方 API Key (加密)"`
	PartialKey string    `gorm:"size:20;not null;comment:所属 AI 服务凭证官方 API Key (后20位)"`
	Config     ConfigMap `gorm:"type:jsonb;not null;default:'{}';comment:动态配置,支持 Azure、AWS、Vertex 等多种云服务配置"`
	NoSleep    bool      `gorm:"not null;default:0;comment:Key 是否免于自动休眠 1: 免休眠 0: 正常"`
	Status     bool      `gorm:"not null;default:1;comment:Key 状态 1: 正常 0: 禁用"`
	CreatedAt  time.Time `gorm:"not null;default:CURRENT_TIMESTAMP;comment:创建时间"`

	// 运行时缓存字段（不存储到数据库）
	ParsedURL             *url.URL `gorm:"-"`          // 解析后的 Provider URL
	ProviderPublicIP      bool     `gorm:"-" json:"-"` // Provider 是否为公网 IP（运行时缓存）
	CredentialFingerprint string   `gorm:"-" json:"-"` // 存储态 Provider 凭据代次（仅运行时）
	Sleeping              bool     `gorm:"-"`          // 当前是否休眠（运行时状态，不持久化）
	SleepMode             string   `gorm:"-"`          // 休眠来源（auto/manual）
}

// StampStoredCredentialFingerprint must run while SecretKey is still in its
// encrypted storage form. The ciphertext is stable until an operator replaces
// the credential, while its random nonce makes a replacement a new generation
// even when the same plaintext is submitted again. Nil and empty config maps
// are canonicalized to the same JSON representation so a DB round-trip cannot
// create a false credential-generation replacement.
func (k *Key) StampStoredCredentialFingerprint() {
	if k == nil {
		return
	}
	config := []byte("{}")
	if k.Config != nil {
		config, _ = json.Marshal(k.Config)
	}
	h := sha256.New()
	_, _ = h.Write([]byte(k.Provider))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(k.SecretKey))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(config)
	k.CredentialFingerprint = hex.EncodeToString(h.Sum(nil))
}

// RefreshProviderPublicIP 根据 ParsedURL 刷新 ProviderPublicIP 运行时标记。
// 仅当 provider host 是公网 IP 时为 true。
func (k *Key) RefreshProviderPublicIP() {
	if k == nil || k.ParsedURL == nil {
		return
	}
	k.ProviderPublicIP = false
	if ip := net.ParseIP(strings.ToLower(k.ParsedURL.Hostname())); ip != nil {
		k.ProviderPublicIP = ip.IsGlobalUnicast() && !ip.IsPrivate()
	}
}

type Credit struct {
	Amount    float64   `json:"amount"`
	Balance   float64   `json:"balance"`
	Reference string    `json:"reference"`
	GrantedAt time.Time `json:"granted_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type CreditBalance []Credit

func (cb *CreditBalance) normalize() {
	if cb != nil && *cb == nil {
		*cb = CreditBalance{}
	}
}

func (cb CreditBalance) MarshalJSON() ([]byte, error) {
	if cb == nil {
		return []byte("[]"), nil
	}
	type alias CreditBalance
	return json.Marshal(alias(cb))
}

func (cb *CreditBalance) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*cb = CreditBalance{}
		return nil
	}

	type alias CreditBalance
	var decoded alias
	if err := json.Unmarshal(trimmed, &decoded); err != nil {
		return err
	}
	*cb = CreditBalance(decoded)
	cb.normalize()
	return nil
}

func IsSubscriptionCreditReference(reference string) bool {
	return strings.Contains(reference, SubscriptionReferenceMarker)
}

func trimCreditReference(reference string) string {
	reference = strings.TrimSpace(reference)
	if strings.HasPrefix(reference, SubscriptionReferenceMarker) {
		reference = strings.TrimSpace(strings.TrimPrefix(reference, SubscriptionReferenceMarker))
	}
	return reference
}

func IsDelegatedCreditReference(reference string) bool {
	reference = trimCreditReference(reference)
	if reference == "" {
		return false
	}
	return strings.Contains(reference, "InitialFunding from ") ||
		strings.Contains(reference, "Recharge through ") ||
		isRefundCreditReference(reference)
}

func isAggregatedCreditReference(reference string) bool {
	return strings.Contains(trimCreditReference(reference), "Aggregated by system")
}

func isRefundCreditReference(reference string) bool {
	reference = trimCreditReference(reference)
	if reference == "" {
		return false
	}
	return strings.Contains(reference, "Refund from ") ||
		strings.Contains(reference, "Refund to ") ||
		strings.Contains(reference, refundAggregateMarker)
}

func isDebtCarryReference(reference string) bool {
	return trimCreditReference(reference) == DebtCarryReferenceBase
}

func fundingSourceFromReference(reference string) FundingSource {
	if IsSubscriptionCreditReference(reference) {
		return FundingSourceSubscription
	}
	return FundingSourcePayg
}

func (cb *CreditBalance) Scan(src interface{}) error {
	switch src := src.(type) {
	case nil:
		*cb = CreditBalance{}
		return nil
	case []byte:
		if len(bytes.TrimSpace(src)) == 0 {
			*cb = CreditBalance{}
			return nil
		}
		if err := json.Unmarshal(src, cb); err != nil {
			return err
		}
		cb.normalize()
		return nil
	case string:
		if strings.TrimSpace(src) == "" {
			*cb = CreditBalance{}
			return nil
		}
		if err := json.Unmarshal([]byte(src), cb); err != nil {
			return err
		}
		cb.normalize()
		return nil
	default:
		return errors.New("unsupported type for CreditBalance")
	}
}

func (cb CreditBalance) Value() (driver.Value, error) {
	return json.Marshal(cb)
}

type InvoiceInfo struct {
	Type              string `json:"type,omitempty"`
	CompanyName       string `json:"company_name,omitempty"`
	TaxNo             string `json:"tax_no,omitempty"`
	RegisteredAddress string `json:"registered_address,omitempty"`
	RegisteredPhone   string `json:"registered_phone,omitempty"`
	BankName          string `json:"bank_name,omitempty"`
	BankAccount       string `json:"bank_account,omitempty"`
	Email             string `json:"email,omitempty"`
}

func (ii *InvoiceInfo) Scan(src interface{}) error {
	switch src := src.(type) {
	case nil:
		*ii = InvoiceInfo{}
		return nil
	case []byte:
		if len(bytes.TrimSpace(src)) == 0 {
			*ii = InvoiceInfo{}
			return nil
		}
		return json.Unmarshal(src, ii)
	case string:
		if strings.TrimSpace(src) == "" {
			*ii = InvoiceInfo{}
			return nil
		}
		return json.Unmarshal([]byte(src), ii)
	default:
		return errors.New("unsupported type for InvoiceInfo")
	}
}

func (ii InvoiceInfo) Value() (driver.Value, error) {
	return json.Marshal(ii)
}

type AllowSet map[string]struct{}

func (ips *AllowSet) Scan(src interface{}) error {
	switch src := src.(type) {
	case []byte:
		return json.Unmarshal(src, ips)
	case string:
		return json.Unmarshal([]byte(src), ips)
	default:
		return errors.New("unsupported type for AllowSet")
	}
}

func (ips AllowSet) Value() (driver.Value, error) {
	return json.Marshal(ips)
}

type LevelSet map[int]struct{}

func (las *LevelSet) Scan(src interface{}) error {
	switch src := src.(type) {
	case []byte:
		return json.Unmarshal(src, las)
	case string:
		return json.Unmarshal([]byte(src), las)
	default:
		return errors.New("unsupported type for LevelSet")
	}
}

func (las LevelSet) Value() (driver.Value, error) {
	return json.Marshal(las)
}

type ModelMapper map[string]string

func (m ModelMapper) Value() (driver.Value, error) {
	return json.Marshal(m)
}

func (m *ModelMapper) Scan(src interface{}) error {
	switch src := src.(type) {
	case []byte:
		return json.Unmarshal(src, m)
	case string:
		return json.Unmarshal([]byte(src), m)
	default:
		return errors.New("unsupported type for ModelMapper")
	}
}

type LevelMapper map[string]int

func (l LevelMapper) Value() (driver.Value, error) {
	return json.Marshal(l)
}

func (l *LevelMapper) Scan(src interface{}) error {
	switch src := src.(type) {
	case []byte:
		return json.Unmarshal(src, l)
	case string:
		return json.Unmarshal([]byte(src), l)
	default:
		return errors.New("unsupported type for LevelMapper")
	}
}

type ModelLimit struct {
	RPM int64 `json:"rpm"`
	RPH int64 `json:"rph"`
	RPD int64 `json:"rpd"`
	TPM int64 `json:"tpm"`
	TPH int64 `json:"tph"`
	TPD int64 `json:"tpd"`
}

type ModelLimits map[string]ModelLimit

func (ml ModelLimits) Value() (driver.Value, error) {
	return json.Marshal(ml)
}

func (ml *ModelLimits) Scan(src interface{}) error {
	switch src := src.(type) {
	case []byte:
		return json.Unmarshal(src, ml)
	case string:
		return json.Unmarshal([]byte(src), ml)
	default:
		return errors.New("unsupported type for ModelLimits")
	}
}

func (u *User) AfterCreate(tx *gorm.DB) (err error) {
	if u.OID == 0 {
		if err := tx.Model(u).UpdateColumn("OID", u.ID).Error; err != nil {
			return err
		}
		u.OID = u.ID
	}
	return nil
}

func defaultCreditExpiry(now time.Time, amount float64) time.Time {
	if amount > 100000000 {
		return now.AddDate(100, 0, 0)
	}
	return now.AddDate(1, 0, 0)
}

func debtCarryReference(funding FundingSource) string {
	return normalizeFundingReference(DebtCarryReferenceBase, funding)
}

func sameCreditExpiryDay(left, right time.Time) bool {
	return left.Year() == right.Year() && left.YearDay() == right.YearDay()
}

func canCompactCreditBuckets(left, right Credit) bool {
	if left.Balance <= 0 || right.Balance <= 0 {
		return false
	}
	if IsDelegatedCreditReference(left.Reference) || IsDelegatedCreditReference(right.Reference) {
		return false
	}
	if IsSubscriptionCreditReference(left.Reference) != IsSubscriptionCreditReference(right.Reference) {
		return false
	}
	return sameCreditExpiryDay(left.ExpiresAt, right.ExpiresAt)
}

func sortCreditBucketsForStorage(credits CreditBalance) {
	sort.SliceStable(credits, func(i, j int) bool {
		leftDebt := credits[i].Balance < 0
		rightDebt := credits[j].Balance < 0
		if leftDebt != rightDebt {
			return leftDebt
		}
		if leftDebt {
			if credits[i].GrantedAt.Equal(credits[j].GrantedAt) {
				return credits[i].Reference < credits[j].Reference
			}
			return credits[i].GrantedAt.Before(credits[j].GrantedAt)
		}
		return credits[i].ExpiresAt.Before(credits[j].ExpiresAt)
	})
}

func collapseDebtBuckets(credits CreditBalance, now time.Time) CreditBalance {
	type debtAggregate struct {
		total      float64
		grantedAt  time.Time
		hasGranted bool
	}

	if len(credits) == 0 {
		return credits
	}

	aggregates := map[FundingSource]debtAggregate{}
	normalized := make(CreditBalance, 0, len(credits))
	for _, credit := range credits {
		if credit.Balance >= 0 {
			normalized = append(normalized, credit)
			continue
		}

		funding := fundingSourceFromReference(credit.Reference)
		aggregate := aggregates[funding]
		aggregate.total += credit.Balance
		if !credit.GrantedAt.IsZero() && (!aggregate.hasGranted || credit.GrantedAt.Before(aggregate.grantedAt)) {
			aggregate.grantedAt = credit.GrantedAt
			aggregate.hasGranted = true
		}
		aggregates[funding] = aggregate
	}

	appendDebt := func(funding FundingSource) {
		aggregate, ok := aggregates[funding]
		if !ok || aggregate.total >= 0 {
			return
		}

		grantedAt := now
		if aggregate.hasGranted {
			grantedAt = aggregate.grantedAt
		}

		normalized = append(normalized, Credit{
			Amount:    aggregate.total,
			Balance:   aggregate.total,
			Reference: debtCarryReference(funding),
			GrantedAt: grantedAt,
			ExpiresAt: time.Time{},
		})
	}

	appendDebt(FundingSourcePayg)
	appendDebt(FundingSourceSubscription)
	return normalized
}

func settleDebtCarryAgainstPositiveBuckets(credits CreditBalance) CreditBalance {
	for debtIndex := range credits {
		if credits[debtIndex].Balance >= 0 || !isDebtCarryReference(credits[debtIndex].Reference) {
			continue
		}

		funding := fundingSourceFromReference(credits[debtIndex].Reference)
		debtRemaining := -credits[debtIndex].Balance
		for i := len(credits) - 1; i >= 0 && debtRemaining > 0; i-- {
			if i == debtIndex || credits[i].Balance <= 0 || !CreditMatchesFundingSource(credits[i], funding) {
				continue
			}

			repay := min(debtRemaining, credits[i].Balance)
			credits[i].Balance -= repay
			credits[debtIndex].Amount += repay
			credits[debtIndex].Balance += repay
			debtRemaining -= repay
		}
	}
	return credits
}

func normalizeCreditState(credits CreditBalance, now time.Time) CreditBalance {
	credits = pruneInactiveCreditBuckets(credits, now)
	credits = collapseDebtBuckets(credits, now)
	sortCreditBucketsForStorage(credits)
	credits = settleDebtCarryAgainstPositiveBuckets(credits)
	credits = pruneInactiveCreditBuckets(credits, now)
	credits = collapseDebtBuckets(credits, now)
	sortCreditBucketsForStorage(credits)
	return credits
}

func applyPositiveCredit(credits CreditBalance, credit Credit, now time.Time) CreditBalance {
	if credit.Balance <= 0 {
		return pruneInactiveCreditBuckets(credits, now)
	}

	funding := fundingSourceFromReference(credit.Reference)
	remaining := credit.Balance
	for i := 0; i < len(credits) && remaining > 0; i++ {
		if !CreditMatchesFundingSource(credits[i], funding) || credits[i].Balance >= 0 || !isDebtCarryReference(credits[i].Reference) {
			continue
		}

		repay := min(remaining, -credits[i].Balance)
		credits[i].Amount += repay
		credits[i].Balance += repay
		remaining -= repay
	}

	credits = pruneInactiveCreditBuckets(credits, now)
	if remaining <= 0 {
		sortCreditBucketsForStorage(credits)
		if isRefundCreditReference(credit.Reference) {
			return compactRefundCreditBuckets(credits, now)
		}
		return credits
	}

	credit.Amount = remaining
	credit.Balance = remaining
	credits = append(credits, credit)
	sortCreditBucketsForStorage(credits)
	if isRefundCreditReference(credit.Reference) {
		return compactRefundCreditBuckets(credits, now)
	}
	return credits
}

func appendDebtCarry(credits CreditBalance, shortage float64, funding FundingSource, now time.Time) CreditBalance {
	if shortage <= 0 {
		return credits
	}

	for i := range credits {
		if !CreditMatchesFundingSource(credits[i], funding) || credits[i].Balance >= 0 || !isDebtCarryReference(credits[i].Reference) {
			continue
		}
		credits[i].Amount -= shortage
		credits[i].Balance -= shortage
		return credits
	}

	credits = append(credits, Credit{
		Amount:    -shortage,
		Balance:   -shortage,
		Reference: debtCarryReference(funding),
		GrantedAt: now,
		ExpiresAt: time.Time{},
	})
	return credits
}

func latestPositiveCreditIndex(credits CreditBalance) int {
	for i := len(credits) - 1; i >= 0; i-- {
		if credits[i].Balance > 0 {
			return i
		}
	}
	return -1
}

// 在 handler.SaveUserCache() 里面定期检测执行
func CleanExpiredCredits(credits CreditBalance) CreditBalance {
	now := time.Now()
	credits = normalizeCreditState(credits, now)
	shouldCompactGeneralBuckets := len(credits) > creditBucketCompactThreshold
	credits = compactRefundCreditBuckets(credits, now)
	if !shouldCompactGeneralBuckets {
		return credits
	}

	aggregatedAt := now.Format(TimeFormat)
	buildAggregatedReference := func(reference string) string {
		if isAggregatedCreditReference(reference) {
			return reference
		}
		prefix := ""
		if IsSubscriptionCreditReference(reference) {
			prefix = SubscriptionReferenceMarker + " "
		}
		return fmt.Sprintf("%sAggregated by system [%s]", prefix, aggregatedAt)
	}

	compacted := make(CreditBalance, 0, len(credits))
	for _, credit := range credits {
		if len(compacted) == 0 {
			compacted = append(compacted, credit)
			continue
		}

		last := &compacted[len(compacted)-1]
		if canCompactCreditBuckets(*last, credit) {
			last.Amount += credit.Amount
			last.Balance += credit.Balance
			last.Reference = buildAggregatedReference(last.Reference)
			if last.GrantedAt.IsZero() || (!credit.GrantedAt.IsZero() && credit.GrantedAt.Before(last.GrantedAt)) {
				last.GrantedAt = credit.GrantedAt
			}
			continue
		}

		compacted = append(compacted, credit)
	}

	return normalizeCreditState(compacted, now)
}

func buildRefundAggregatedReference(reference, aggregatedAt string) string {
	if strings.Contains(trimCreditReference(reference), refundAggregateMarker) {
		return reference
	}

	prefix := ""
	if IsSubscriptionCreditReference(reference) {
		prefix = SubscriptionReferenceMarker + " "
	}
	return fmt.Sprintf("%s%s [%s]", prefix, refundAggregateMarker, aggregatedAt)
}

func compactRefundCreditBuckets(credits CreditBalance, now time.Time) CreditBalance {
	if len(credits) == 0 {
		return credits
	}

	paygRefunds := make(CreditBalance, 0)
	subscriptionRefunds := make(CreditBalance, 0)
	others := make(CreditBalance, 0, len(credits))

	for _, credit := range credits {
		if credit.Balance > 0 && isRefundCreditReference(credit.Reference) {
			if IsSubscriptionCreditReference(credit.Reference) {
				subscriptionRefunds = append(subscriptionRefunds, credit)
			} else {
				paygRefunds = append(paygRefunds, credit)
			}
			continue
		}
		others = append(others, credit)
	}

	if len(paygRefunds) == 0 && len(subscriptionRefunds) == 0 {
		return credits
	}

	aggregatedAt := now.Format(TimeFormat)
	if len(paygRefunds) > creditBucketCompactThreshold {
		paygRefunds = compactRefundCreditsForFunding(paygRefunds, aggregatedAt)
	}
	if len(subscriptionRefunds) > creditBucketCompactThreshold {
		subscriptionRefunds = compactRefundCreditsForFunding(subscriptionRefunds, aggregatedAt)
	}

	compacted := make(CreditBalance, 0, len(others)+len(paygRefunds)+len(subscriptionRefunds))
	compacted = append(compacted, others...)
	compacted = append(compacted, paygRefunds...)
	compacted = append(compacted, subscriptionRefunds...)
	sortCreditBucketsForStorage(compacted)
	return compacted
}

func compactRefundCreditsForFunding(refunds CreditBalance, aggregatedAt string) CreditBalance {
	if len(refunds) <= 1 {
		return refunds
	}

	sortCreditBucketsByExpiry(refunds)
	compacted := make(CreditBalance, 0, len(refunds))
	for _, credit := range refunds {
		if len(compacted) == 0 {
			compacted = append(compacted, credit)
			continue
		}

		last := &compacted[len(compacted)-1]
		if credit.ExpiresAt.Sub(last.ExpiresAt) <= refundBucketCompactWindow {
			last.Amount += credit.Amount
			last.Balance += credit.Balance
			last.Reference = buildRefundAggregatedReference(last.Reference, aggregatedAt)
			if last.GrantedAt.IsZero() || (!credit.GrantedAt.IsZero() && credit.GrantedAt.Before(last.GrantedAt)) {
				last.GrantedAt = credit.GrantedAt
			}
			continue
		}

		compacted = append(compacted, credit)
	}

	return compacted
}

func isExpiredPositiveCreditBucket(credit Credit, now time.Time) bool {
	return credit.Balance > 0 && !credit.ExpiresAt.IsZero() && now.After(credit.ExpiresAt)
}

func shouldDropCreditBucket(credit Credit, now time.Time) bool {
	return credit.Balance == 0 || isExpiredPositiveCreditBucket(credit, now)
}

func pruneInactiveCreditBuckets(credits CreditBalance, now time.Time) CreditBalance {
	for i := 0; i < len(credits); {
		if shouldDropCreditBucket(credits[i], now) {
			credits = append(credits[:i], credits[i+1:]...)
			continue
		}
		i++
	}
	return credits
}

// RetainDebtBuckets keeps only the buckets with a negative balance. A balance
// reset clears what an account holds but must not forgive what it owes.
func RetainDebtBuckets(credits CreditBalance) CreditBalance {
	var debts CreditBalance
	for _, credit := range credits {
		if credit.Balance < 0 {
			debts = append(debts, credit)
		}
	}
	return debts
}

func CalculateBalance(credits CreditBalance) float64 {
	var total float64
	now := time.Now()
	for _, credit := range credits {
		if isExpiredPositiveCreditBucket(credit, now) {
			continue
		}
		total += credit.Balance
	}
	return total
}

func CreditMatchesFundingSource(credit Credit, funding FundingSource) bool {
	switch funding {
	case FundingSourceSubscription:
		return IsSubscriptionCreditReference(credit.Reference)
	case FundingSourcePayg:
		return !IsSubscriptionCreditReference(credit.Reference)
	default:
		return true
	}
}

func CalculateFundingBalance(credits CreditBalance, funding FundingSource) float64 {
	if funding == FundingSourceAuto {
		return CalculateBalance(credits)
	}

	var total float64
	now := time.Now()
	for _, credit := range credits {
		if !CreditMatchesFundingSource(credit, funding) || isExpiredPositiveCreditBucket(credit, now) {
			continue
		}
		total += credit.Balance
	}
	return total
}

func normalizeFundingReference(reference string, funding FundingSource) string {
	if reference == "" {
		return reference
	}
	trimmed := trimCreditReference(reference)
	if funding != FundingSourceSubscription {
		return trimmed
	}
	if trimmed == "" {
		return SubscriptionReferenceMarker
	}
	return SubscriptionReferenceMarker + " " + trimmed
}

func UpdateBalanceByFunding(credits CreditBalance, amount float64, reference string, funding FundingSource) CreditBalance {
	if funding == FundingSourceAuto {
		return UpdateBalance(credits, amount, reference)
	}
	now := time.Now()
	reference = normalizeFundingReference(reference, funding)
	credits = pruneInactiveCreditBuckets(credits, now)

	if amount > 0 {
		if amount > MaxCreditLimit {
			amount = MaxCreditLimit
		}
		credits = collapseDebtBuckets(credits, now)
		sortCreditBucketsForStorage(credits)
		return applyPositiveCredit(credits, Credit{
			Amount:    amount,
			Balance:   amount,
			Reference: reference,
			GrantedAt: now,
			ExpiresAt: defaultCreditExpiry(now, amount),
		}, now)
	}
	if amount == 0 {
		return credits
	}

	remaining := -amount

	for i := 0; i < len(credits) && remaining > 0; i++ {
		if !CreditMatchesFundingSource(credits[i], funding) {
			continue
		}
		if credits[i].Balance <= 0 {
			continue
		}
		if credits[i].Balance >= remaining {
			credits[i].Balance -= remaining
			remaining = 0
			break
		}
		remaining -= credits[i].Balance
		credits[i].Balance = 0
	}

	if remaining > 0 {
		credits = appendDebtCarry(credits, remaining, funding, now)
	}

	return pruneInactiveCreditBuckets(credits, now)
}

func UpdateBalance(credits CreditBalance, amount float64, reference string, expiry ...time.Time) CreditBalance {
	now := time.Now()
	credits = pruneInactiveCreditBuckets(credits, now)

	if amount > 0 {
		if amount > MaxCreditLimit {
			amount = MaxCreditLimit
		}

		var expiresAt time.Time
		if len(expiry) > 0 {
			expiresAt = expiry[0]
		} else {
			expiresAt = defaultCreditExpiry(now, amount)
		}
		credits = collapseDebtBuckets(credits, now)
		sortCreditBucketsForStorage(credits)
		return applyPositiveCredit(credits, Credit{
			Amount:    amount,
			Balance:   amount,
			Reference: reference,
			GrantedAt: now,
			ExpiresAt: expiresAt,
		}, now)
	} else if amount < 0 {
		remaining := -amount
		debtFunding := FundingSourceAuto
		for i := 0; i < len(credits) && remaining > 0; i++ {
			if credits[i].Balance <= 0 {
				continue
			}
			debtFunding = fundingSourceFromReference(credits[i].Reference)
			if credits[i].Balance >= remaining {
				credits[i].Balance -= remaining
				remaining = 0
				break
			}
			remaining -= credits[i].Balance
			credits[i].Balance = 0
		}
		if remaining > 0 {
			if debtFunding == FundingSourceAuto {
				debtFunding = fundingSourceFromReference(reference)
			}
			credits = appendDebtCarry(credits, remaining, debtFunding, now)
		}
		// 特殊处理,当 user.Role = 3 的子用户扣款的时候触发缩短最后一张卡的过期时间,意味着包月父用户创建一个包月子用户出售,那么自身就少了这个时间段
		if len(expiry) > 0 {
			if latestCredit := latestPositiveCreditIndex(credits); latestCredit >= 0 {
				credits[latestCredit].ExpiresAt = expiry[0]
			}
		}
	}
	return pruneInactiveCreditBuckets(credits, now)
}

func validateExpiryDate(t time.Time) time.Time {
	minDate := time.Now()
	maxDate := minDate.AddDate(0, 0, MaxDaysToAdd)

	switch {
	case t.Before(minDate):
		return minDate
	case t.After(maxDate):
		return maxDate
	default:
		return t
	}
}

// ConfigMap 用于存储不同提供商的配置信息
// 支持 Azure OpenAI、Google Vertex AI、AWS Bedrock 等多种云服务配置
type ConfigMap map[string]interface{}

func (c ConfigMap) Value() (driver.Value, error) {
	return json.Marshal(c)
}

func (c *ConfigMap) Scan(src interface{}) error {
	switch src := src.(type) {
	case []byte:
		return json.Unmarshal(src, c)
	case string:
		return json.Unmarshal([]byte(src), c)
	default:
		return errors.New("unsupported type for ConfigMap")
	}
}

// GetString 从 ConfigMap 中获取字符串值
func (c ConfigMap) GetString(key string) string {
	if v, ok := c[key]; ok {
		if str, ok := v.(string); ok {
			return str
		}
	}
	return ""
}

// ProviderType returns the canonical provider type used by all routing and
// credential adapters. Provider type is configuration data rather than a
// hostname hint, so readers should share this normalization instead of
// interpreting the raw JSON value independently.
func (c ConfigMap) ProviderType() string {
	return strings.ToLower(strings.TrimSpace(c.GetString("provider_type")))
}

// GetMap 从 ConfigMap 中获取子 map
func (c ConfigMap) GetMap(key string) map[string]interface{} {
	if v, ok := c[key]; ok {
		if m, ok := v.(map[string]interface{}); ok {
			return m
		}
	}
	return nil
}

// GetStringMap 从 ConfigMap 中获取 string map
func (c ConfigMap) GetStringMap(key string) map[string]string {
	result := make(map[string]string)
	if v, ok := c[key]; ok {
		if m, ok := v.(map[string]interface{}); ok {
			for k, val := range m {
				if str, ok := val.(string); ok {
					result[k] = str
				}
			}
		}
	}
	return result
}

// IsAzure 检查是否为 Azure 配置
func (c ConfigMap) IsAzure() bool {
	return c.ProviderType() == "azure"
}

// IsVertex 检查是否为 Vertex AI 配置
func (c ConfigMap) IsVertex() bool {
	return c.ProviderType() == "vertex"
}

func XCredit(credits CreditBalance, identifier interface{}) (CreditBalance, float64, bool) {
	switch v := identifier.(type) {
	case string:
		var reference, value string
		var isBalance bool

		switch {
		case strings.Contains(v, "+b"):
			reference, value, _ = strings.Cut(v, "+b")
			isBalance = true
		case strings.Contains(v, "-b"):
			reference, value, _ = strings.Cut(v, "-b")
			value = "-" + value
			isBalance = true
		case strings.Contains(v, "b+"):
			reference, value, _ = strings.Cut(v, "b+")
			isBalance = true
		case strings.Contains(v, "b-"):
			reference, value, _ = strings.Cut(v, "b-")
			value = "-" + value
			isBalance = true
		case strings.Contains(v, "+d"):
			reference, value, _ = strings.Cut(v, "+d")
			isBalance = false
		case strings.Contains(v, "-d"):
			reference, value, _ = strings.Cut(v, "-d")
			value = "-" + value
			isBalance = false
		case strings.Contains(v, "d+"):
			reference, value, _ = strings.Cut(v, "d+")
			isBalance = false
		case strings.Contains(v, "d-"):
			reference, value, _ = strings.Cut(v, "d-")
			value = "-" + value
			isBalance = false
		case strings.Contains(v, "++"):
			reference, value, _ = strings.Cut(v, "++")
			isBalance = true
		case strings.Contains(v, "--"):
			reference, value, _ = strings.Cut(v, "--")
			value = "-" + value
			isBalance = true
		case strings.Contains(v, "="):
			reference, value, _ = strings.Cut(v, "=")
			for i, credit := range credits {
				if credit.Reference == reference {
					credits[i].Reference = value
					return credits, 0, true
				}
			}
			return credits, 0, false
		default:
			for i, credit := range credits {
				if credit.Reference == v {
					newCredits := append(credits[:i], credits[i+1:]...)
					return newCredits, -credit.Balance, true
				}
			}
			return credits, 0, false
		}

		for i, credit := range credits {
			if credit.Reference == reference {
				switch isBalance {
				case true:
					balance, err := strconv.ParseFloat(value, 64)
					if err != nil {
						return credits, 0, false
					}
					credits[i].Amount += balance
					credits[i].Balance += balance
					return credits, balance, true
				case false:
					switch {
					case strings.HasSuffix(value, "m"):
						value = strings.TrimSuffix(value, "m")
						months, err := strconv.Atoi(value)
						if err != nil {
							return credits, 0, false
						}
						credits[i].ExpiresAt = validateExpiryDate(credits[i].ExpiresAt.AddDate(0, months, 0).AddDate(0, 0, -credits[i].ExpiresAt.AddDate(0, months, 0).Day()))
						return credits, 0, true

					case strings.HasSuffix(value, "y"):
						value = strings.TrimSuffix(value, "y")
						years, err := strconv.Atoi(value)
						if err != nil {
							return credits, 0, false
						}
						credits[i].ExpiresAt = validateExpiryDate(credits[i].ExpiresAt.AddDate(years, 0, 0).AddDate(0, 0, -credits[i].ExpiresAt.AddDate(years, 0, 0).Day()))
						return credits, 0, true
					default:
						days, err := strconv.Atoi(value)
						if err != nil {
							return credits, 0, false
						}
						credits[i].ExpiresAt = validateExpiryDate(credits[i].ExpiresAt.AddDate(0, 0, days))
						return credits, 0, true
					}
				}
			}
		}
	case float64:
		for i, credit := range credits {
			if credit.Amount == v || credit.Balance == v {
				newCredits := append(credits[:i], credits[i+1:]...)
				return newCredits, -credit.Balance, true
			}
		}
	default:
		return credits, 0, false
	}
	return credits, 0, false
}
