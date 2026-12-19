package handler

import (
	"bytes"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	"xsi/conf"
	"xsi/internal/xload"
	"xsi/models"
	"xsi/repo"
)

type ChatModel struct {
	CacheWrite  float64 `json:"CacheWrite,omitempty"`
	CachedText  float64 `json:"CachedText,omitempty"`
	CachedAudio float64 `json:"CachedAudio,omitempty"`
	CachedImage float64 `json:"CachedImage,omitempty"`
	InputText   float64 `json:"InputText,omitempty"`
	InputAudio  float64 `json:"InputAudio,omitempty"`
	InputImage  float64 `json:"InputImage,omitempty"`
	ReasonText  float64 `json:"ReasonText,omitempty"`
	OutputText  float64 `json:"OutputText,omitempty"`
	OutputAudio float64 `json:"OutputAudio,omitempty"`
	OutputImage float64 `json:"OutputImage,omitempty"`
	SizeHigh    float64 `json:"SizeHigh,omitempty"`
	SizeMedium  float64 `json:"SizeMedium,omitempty"`
	SizeLow     float64 `json:"SizeLow,omitempty"`
	Call        float64 `json:"Call,omitempty"`
	Find        float64 `json:"Find,omitempty"`
	Page        float64 `json:"Page,omitempty"`
	Query       float64 `json:"Query,omitempty"`
	// FastTokenMultiplier scales token-based charges when the upstream reports
	// fast inference. Unit and fixed charges are intentionally unaffected.
	FastTokenMultiplier float64 `json:"FastTokenMultiplier,omitempty"`
	Rates               float64 `json:"Rates"` // 不使用 omitempty,以支持免费模型 (Rates=0)
	// ContextTiers defines one or more context-size pricing tiers. The tier with
	// the highest InputThreshold that is still exceeded by the request wins.
	ContextTiers []ChatContextPricing `json:"ContextTiers,omitempty"`
}

// ChatContextPricing defines an optional higher pricing tier that applies when
// the request's total input tokens exceed InputThreshold. Zero-valued fields
// inherit the base ChatModel pricing so models can override only the fields
// that change at the context tier.
type ChatContextPricing struct {
	InputThreshold float64 `json:"InputThreshold,omitempty"`
	CacheWrite     float64 `json:"CacheWrite,omitempty"`
	CachedText     float64 `json:"CachedText,omitempty"`
	CachedAudio    float64 `json:"CachedAudio,omitempty"`
	CachedImage    float64 `json:"CachedImage,omitempty"`
	InputText      float64 `json:"InputText,omitempty"`
	InputAudio     float64 `json:"InputAudio,omitempty"`
	InputImage     float64 `json:"InputImage,omitempty"`
	ReasonText     float64 `json:"ReasonText,omitempty"`
	OutputText     float64 `json:"OutputText,omitempty"`
	OutputAudio    float64 `json:"OutputAudio,omitempty"`
	OutputImage    float64 `json:"OutputImage,omitempty"`
	Call           float64 `json:"Call,omitempty"`
	Find           float64 `json:"Find,omitempty"`
	Page           float64 `json:"Page,omitempty"`
	Query          float64 `json:"Query,omitempty"`
	Rates          float64 `json:"Rates,omitempty"`
}

type ImgModel struct {
	InputImage float64            `json:"InputImage,omitempty"`
	Call       float64            `json:"Call,omitempty"`
	Rates      float64            `json:"Rates"` // 不使用 omitempty,以支持免费模型 (Rates=0)
	Sizes      map[string]float64 `json:"Sizes,omitempty"`
}

type VideoModel struct {
	InputImage  float64            `json:"InputImage,omitempty"`
	Call        float64            `json:"Call,omitempty"`
	Rates       float64            `json:"Rates"` // 不使用 omitempty,以支持免费模型 (Rates=0)
	Resolutions map[string]float64 `json:"Resolutions,omitempty"`
}

type AudioModel struct {
	// For per_minute pricing, Input covers active time. If Standby is
	// omitted the same rate applies to the entire duration.
	Unit        string  `json:"Unit,omitempty"`
	Input       float64 `json:"Input,omitempty"`
	Standby     float64 `json:"Standby,omitempty"`
	InputAudio  float64 `json:"InputAudio,omitempty"`
	Output      float64 `json:"Output,omitempty"`
	OutputAudio float64 `json:"OutputAudio,omitempty"`
	Call        float64 `json:"Call,omitempty"`
	Rates       float64 `json:"Rates"` // 不使用 omitempty,以支持免费模型 (Rates=0)
}

type RerankModel struct {
	// Input is the legacy per-1M tokens pricing (all modalities combined).
	// Prefer InputText/InputImage when present.
	Input      float64 `json:"Input,omitempty"`
	InputText  float64 `json:"InputText,omitempty"`
	InputImage float64 `json:"InputImage,omitempty"`
	Call       float64 `json:"Call,omitempty"`
	Rates      float64 `json:"Rates"` // 不使用 omitempty,以支持免费模型 (Rates=0)
}

type CallModel struct {
	Call  float64 `json:"Call,omitempty"`
	Rates float64 `json:"Rates"` // 不使用 omitempty,以支持免费模型 (Rates=0)
}

type AllPricing struct {
	ChatPricing       map[string]ChatModel   `json:"ChatPricing,omitempty"`
	AudioPricing      map[string]AudioModel  `json:"AudioPricing,omitempty"`
	CallPricing       map[string]CallModel   `json:"CallPricing,omitempty"`
	RerankPricing     map[string]RerankModel `json:"RerankPricing,omitempty"`
	FineTuningPricing map[string]ChatModel   `json:"FineTuningPricing,omitempty"`
	ImgPricing        map[string]ImgModel    `json:"ImgPricing,omitempty"`
	VideoPricing      map[string]VideoModel  `json:"VideoPricing,omitempty"`
}

type roundRobinKeyRef struct {
	Key        *models.Key
	Index      uint32
	RoundRobin *xload.RoundRobin[models.Key]
}

type ProxyHandler struct {
	key               *repo.Key
	user              *repo.User
	local             *repo.Local
	recentInvalidAuth *recentInvalidAuthCache
	invalidAuthIPs    *invalidAuthIPCache
	usage             *repo.Usage
	proxyPool         *ProxyPool
	keyLifecycleLocks [keyLifecycleLockStripeCount]sync.Mutex
	autoKeySourceOnce sync.Once
	autoKeySourceID   string
	userLock          sync.Map
	userTime          sync.Map
	userCache         sync.Map // uint ID -> *models.User, fields protected by getUserLock(ID)
	mutableUserLoads  singleflight.Group
	userKeyLoads      singleflight.Group
	videoJobKeyLoads  singleflight.Group
	requestN          int64

	keyToIDCache     sync.Map                                       // 完整 userKey -> cachedCredential
	ownerRoundRobins map[uint]map[int]*xload.RoundRobin[models.Key] // OID -> Level -> RoundRobin
	ownerKeyIndex    map[uint]map[int]map[uint]roundRobinKeyRef     // OID -> Level -> KeyID -> key/index
	ownerLevels      map[uint]models.LevelSet
	ownerDataMu      sync.RWMutex

	// Coalesces concurrent lazy loads; failures are not cached.
	ownerRoundRobinLoads singleflight.Group

	switchOverCount     int64
	usageChan           chan Usage
	sessionUsage        *sessionUsageStore
	estimateAlerts      sync.Map // userID -> *estimateAlertState
	userChan            chan userItem
	callerIPs           chan callerIPSighting // see caller_ips.go
	asyncUsageWG        sync.WaitGroup
	checkpointOnce      sync.Once
	checkpointGate      chan struct{}
	saveUserCacheOnce   sync.Once
	saveUserCacheGate   chan struct{}
	closing             atomic.Bool
	usagePeriodMu       sync.RWMutex
	date                string
	month               string
	dailyUsageBaselines sync.Map // date -> *dailyUsageBaselineState
	// dailyUsageBaselineBackoff is nil in production and may be set by tests
	// before the handler starts. It keeps retry timing deterministic without a
	// process-wide mutable clock hook.
	dailyUsageBaselineBackoff   func(failures int) time.Duration
	dailyUsageBaselineWorkersMu sync.Mutex
	dailyUsageBaselineWorkers   sync.WaitGroup
	dailyUsageBaselineRetryOnce sync.Once
	dailyUsageBaselineRetryStop chan struct{}
	// Redis Pub/Sub consumers (KeyChange, UserChange, auto-managed keys) are
	// long-lived goroutines; the stop signal interrupts their reconnect backoff
	// and closes an idle subscription so FinalCheckpoint can wait for them.
	redisSubscriptionsWG       sync.WaitGroup
	redisSubscriptionStopOnce  sync.Once
	redisSubscriptionStopClose sync.Once
	redisSubscriptionStop      chan struct{}
	dailyUsageOther            map[string]float64 // non-current date deltas, guarded by usagePeriodMu
	dailyUsagePersistMu        sync.Mutex         // serializes Redis writes for global daily totals
	dailyUsagePendingMu        sync.Mutex
	dailyUsagePending          map[string]dailyUsagePendingWrite
	resetNotifyMu              sync.Mutex
	resetNotifyStarted         bool
	resetNotifyStop            chan struct{}
	resetNotifyWake            chan struct{}
	resetNotifyWG              sync.WaitGroup
	// The following hooks are nil in production and keep notification retry
	// and failure-recovery tests deterministic without package-global state.
	resetNotifyNow          func() time.Time
	resetNotifyBackoff      func(attempt uint64) time.Duration
	resetNotifyPollInterval time.Duration
	resetNotifyLease        time.Duration
	resetNotifyEmailSender  func(*subscriptionLevelResetEvent) error
	timers                  map[string]map[uint]*time.Timer
	sleepingKeys            map[uint]*models.Key                  // key ID -> latest timer-owned key snapshot, guarded by timersMu
	sleepingKeyIndex        map[uint]map[int]map[uint]*models.Key // owner ID -> level -> key ID -> key snapshot, guarded by timersMu
	timersMu                sync.RWMutex
	newsCache               sync.Map

	modelFailoverMu sync.RWMutex
	modelFailovers  map[uint]map[string]*modelFailoverState

	wsSessionsMu sync.Mutex
	wsSessions   map[*wsSession]struct{}
	wsSessionsWG sync.WaitGroup

	stickyEnabled bool
}

type userItem struct {
	ID    uint
	flush chan error
}

type modelFailoverState struct {
	UserID    uint
	Fallback  string
	AppliedAt time.Time
	Timer     *time.Timer
}

type dailyUsageBaselineState struct {
	ready          chan struct{}
	confirmed      atomic.Bool
	applied        atomic.Bool
	retryScheduled atomic.Bool
	err            error     // published by closing ready
	retryAt        time.Time // published by closing ready
	failures       int       // published by closing ready
}

type dailyUsagePendingWrite struct {
	amount   float64
	absolute bool
}

type ContextData struct {
	Level       int
	Key         *models.Key
	User        *models.User
	OwnerConfig *conf.OwnerConfig
	UserKey     string
	AuthHeader  string
	Index       uint32
	Length      uint32
	BodyBytes   []byte
	// BodyFields is the one-pass scan of BodyBytes, reused by retries.
	BodyFields  requestBodyFields
	XModel      string
	YModel      string
	SessionHash string
	// UsageSessionHash identifies the client conversation (session and thread)
	// regardless of sticky routing, for session-aware usage estimates.
	UsageSessionHash string
	// UsageStartedAt is the admission time that orders this request's usage
	// against compaction resets of the same session.
	UsageStartedAt time.Time
	RequestN       int64
	RequestURL     string
	OriginalPath   string // Store the original path before any modifications
	// ForwardedSpeed records the billing speed of the body actually sent
	// upstream, including provider rewrites and any retry's route changes.
	ForwardedSpeed *string
	// OriginalRawQuery keeps provider query parameters intact when a failed
	// request is rebuilt against another key.
	OriginalRawQuery string
	// ModelNotSupportedRetry marks the narrow Responses 400 failover path so
	// request-finalization logic never treats a model-specific capability miss as
	// a globally unhealthy key.
	ModelNotSupportedRetry bool
	// ClientGone marks a request that ended only because its client left
	// before the upstream answered, which says nothing about the model or key.
	ClientGone bool
	// OutlivesClient marks a request whose upstream work is billed even if
	// the client leaves, so its response is read to the end regardless.
	OutlivesClient bool
}

type responseWriter struct {
	http.ResponseWriter
	header        http.Header
	body          *bytes.Buffer
	contextData   *ContextData
	statusCode    int
	trackUsage    bool
	captureBody   bool
	captureReady  bool
	streamTracker *sseUsageTracker
}

type sseUsageTracker struct {
	lineBuf                 []byte
	eventBuf                []byte
	eventLines              int // newline-joined continuation lines in eventBuf
	responseBytes           int
	fallback                chatUsageFallback
	imageModel              requestImageModel
	usageInfo               map[string]interface{}
	hasReceivedInputTokens  bool
	hasReceivedOutputTokens bool
	usage                   Usage
	// aborted records that the proxy gave up copying this stream.
	aborted bool
}

type userStat struct {
	prompt            float64
	completion        float64
	reasoning         float64
	find              float64
	pageN             float64
	queryN            float64
	imageN            float64
	sizeHigh          float64
	sizeMedium        float64
	sizeLow           float64
	creditUsed        float64
	requests          int
	cachedDetails     map[string]float64
	promptDetails     map[string]float64
	completionDetails map[string]float64
	modelUsage        map[string]userModelStat
}

type userModelStat struct {
	requests   int
	creditUsed float64
}

type Usage struct {
	flush              chan struct{}
	flushCancel        <-chan struct{}
	Date               string
	Month              string
	SecretKey          string
	XModel             string
	YModel             string
	ResponseModel      string
	LimitModel         string
	RequestedSpeed     string
	ResponseSpeed      string
	Prompt             float64
	Completion         float64
	Reasoning          float64
	CachedDetails      map[string]float64 `json:"cached_tokens_details,omitempty"`
	PromptDetails      map[string]float64 `json:"prompt_tokens_details,omitempty"`
	CompletionDetails  map[string]float64 `json:"completion_tokens_details,omitempty"`
	Find               float64
	PageN              float64
	QueryN             float64
	ImageN             float64
	ImageCost          float64
	VideoCost          float64
	videoUsage         bool
	SizeHigh           float64
	SizeMedium         float64
	SizeLow            float64
	FundingSource      models.FundingSource
	TrackBusinessQuota bool
	User               *models.User
	RequestN           int64
	ProxyTime          time.Duration
	ResponseTime       time.Duration
	Level              int
	KeyID              uint
	StatusCode         int
	// BillableUsage marks a non-200 terminal response whose authoritative
	// upstream usage must still be priced normally. It is internal accounting
	// state; StatusCode continues to describe the real HTTP/WS outcome.
	BillableUsage bool
	// UsageSource and FallbackReason distinguish provider counts from estimates
	// in request logs. Presence flags preserve authoritative zero token counts.
	UsageSource      string
	FallbackReason   string
	inputUsageKnown  bool
	outputUsageKnown bool
	// outputSnapshotOnly marks an output count seen only in an early snapshot
	// (Anthropic message_start reports output_tokens:1), never in final usage.
	outputSnapshotOnly bool
	// RequestKind is the official Codex request kind (turn, prewarm,
	// compaction, memory) from x-codex-turn-metadata, kept for request logs.
	RequestKind string
	// sessionPrior is the latest authoritative usage of the same user and
	// session (sessionKey). An estimate for an interrupted request reuses it, so
	// a prefix the provider would have served from cache is priced as cached.
	sessionKey   string
	sessionPrior *sessionUsagePrior
	// compaction marks a context compaction request. Its usage describes the
	// pre-compaction history and must not become the next request's prior.
	compaction bool
	// startedAt is when the request (or websocket turn) was admitted, ordering
	// its usage against session resets.
	startedAt time.Time
	// Continuation adds usage to an already counted session without a second call fee.
	Continuation bool
	// continuationDate lets a voice session spanning midnight start that day's
	// statistics without charging another call fee.
	continuationDate string
	Stream           bool
}

type TokenSummary struct {
	InputTotal      float64 `json:"input_total"`
	InputUncached   float64 `json:"input_uncached"`
	CacheRead       float64 `json:"cache_read"`
	CacheWrite      float64 `json:"cache_write"`
	CacheRelated    float64 `json:"cache_related"`
	OutputTotal     float64 `json:"output_total"`
	ReasoningOutput float64 `json:"reasoning_output"`
	ProcessedTotal  float64 `json:"processed_total"`
}

type UsageData struct {
	Object                 string                 `json:"object"`
	DailyCosts             []DailyCost            `json:"daily_costs"`
	UsageSummary           map[string]*ModelUsage `json:"usage_summary,omitempty"`
	TotalPrompt            float64                `json:"total_prompt"`
	TotalCompletion        float64                `json:"total_completion"`
	TotalReasoning         float64                `json:"total_reasoning"`
	TotalFind              float64                `json:"total_find"`
	TotalPageN             float64                `json:"total_page_n"`
	TotalQueryN            float64                `json:"total_query_n"`
	TotalImageN            float64                `json:"total_image_n"`
	TotalSizeHigh          float64                `json:"total_size_high"`
	TotalSizeMedium        float64                `json:"total_size_medium"`
	TotalSizeLow           float64                `json:"total_size_low"`
	TotalCreditUsed        float64                `json:"total_credit_used"`
	TotalRequests          int                    `json:"total_requests"`
	TotalCachedDetails     map[string]float64     `json:"total_cached_details,omitempty"`
	TotalPromptDetails     map[string]float64     `json:"total_prompt_details,omitempty"`
	TotalCompletionDetails map[string]float64     `json:"total_completion_details,omitempty"`
	TokenSummary           TokenSummary           `json:"token_summary"`
}

type LineItem struct {
	Name  string     `json:"name"`
	Cost  float64    `json:"cost"`
	Usage ModelUsage `json:"usage"`
}

type UsageUser struct {
	ID                     uint               `json:"id"`
	Name                   string             `json:"name"`
	Alias                  string             `json:"alias,omitempty"`
	Email                  string             `json:"email"`
	TopCostModel           string             `json:"top_cost_model,omitempty"`
	TopRequestModel        string             `json:"top_request_model,omitempty"`
	UsageAnalysis          UsageAnalysis      `json:"usage_analysis"`
	TotalPrompt            float64            `json:"total_prompt"`
	TotalCompletion        float64            `json:"total_completion"`
	TotalReasoning         float64            `json:"total_reasoning"`
	TotalFind              float64            `json:"total_find"`
	TotalPageN             float64            `json:"total_page_n"`
	TotalQueryN            float64            `json:"total_query_n"`
	TotalImageN            float64            `json:"total_image_n"`
	TotalSizeHigh          float64            `json:"total_size_high"`
	TotalSizeMedium        float64            `json:"total_size_medium"`
	TotalSizeLow           float64            `json:"total_size_low"`
	TotalCreditUsed        float64            `json:"total_credit_used"`
	TotalRequests          int                `json:"total_requests"`
	TotalCachedDetails     map[string]float64 `json:"total_cached_details,omitempty"`
	TotalPromptDetails     map[string]float64 `json:"total_prompt_details,omitempty"`
	TotalCompletionDetails map[string]float64 `json:"total_completion_details,omitempty"`
	TokenSummary           TokenSummary       `json:"token_summary"`
}

type ModelUsage struct {
	repo.ModelStats `json:"model_stats"`
	UsageAnalysis   UsageAnalysis `json:"usage_analysis"`
	TokenSummary    TokenSummary  `json:"token_summary"`
}

type DailyCost struct {
	Timestamp              float64            `json:"timestamp"`
	LineItems              []LineItem         `json:"line_items"`
	Date                   string             `json:"date"`
	TotalPrompt            float64            `json:"total_prompt"`
	TotalCompletion        float64            `json:"total_completion"`
	TotalReasoning         float64            `json:"total_reasoning"`
	TotalFind              float64            `json:"total_find"`
	TotalPageN             float64            `json:"total_page_n"`
	TotalQueryN            float64            `json:"total_query_n"`
	TotalImageN            float64            `json:"total_image_n"`
	TotalSizeHigh          float64            `json:"total_size_high"`
	TotalSizeMedium        float64            `json:"total_size_medium"`
	TotalSizeLow           float64            `json:"total_size_low"`
	TotalCreditUsed        float64            `json:"total_credit_used"`
	TotalRequests          int                `json:"total_requests"`
	TotalCachedDetails     map[string]float64 `json:"total_cached_details,omitempty"`
	TotalPromptDetails     map[string]float64 `json:"total_prompt_details,omitempty"`
	TotalCompletionDetails map[string]float64 `json:"total_completion_details,omitempty"`
	UsageAnalysis          UsageAnalysis      `json:"usage_analysis"`
	TokenSummary           TokenSummary       `json:"token_summary"`
}

type UsageAnalysis struct {
	RequestPercentage float64 `json:"request_percentage"`
	CostPercentage    float64 `json:"cost_percentage"`
}

type UserChange struct {
	UserID  uint
	Settled bool `json:",omitempty"` // read-only follow-up after a gateway merged local charges
}

type KeyChange struct {
	OwnerID       uint
	EncryptionKey string
}

type Result struct {
	Key   *models.Key
	Level int
	Valid bool
}

type UserStatus struct {
	Object         string  `json:"object"`
	ID             uint    `json:"id"`
	DNA            string  `json:"dna"`
	Name           string  `json:"name"`
	Email          string  `json:"email"`
	Alias          string  `json:"alias"`
	PublicKey      string  `json:"public_key"`
	Balance        float64 `json:"balance"`
	Role           int     `json:"role"`
	Factor         float64 `json:"factor"`
	Manage         bool    `json:"manage"`
	Owner          bool    `json:"owner"`
	PlanFollows    bool    `json:"plan_follows_parent"`
	Suspended      bool    `json:"suspended"`
	UserApiBalance float64 `json:"user_api_balance"`
	UserMinBalance float64 `json:"user_min_balance"`
	SupportQRCode  string  `json:"support_qr_url,omitempty"`
}

type UserInfo struct {
	Object        string               `json:"object"`
	ID            uint                 `json:"id"`
	Name          string               `json:"name"`
	Level         int                  `json:"level"`
	Tier          int                  `json:"tier"`
	Role          int                  `json:"role"`
	Factor        float64              `json:"factor"`
	CreditUsed    float64              `json:"credit_used"`
	CreditBalance models.CreditBalance `json:"credit_balance"`
	HardLimit     float64              `json:"hard_limit"`
	DailyLimit    float64              `json:"daily_limit"`
	SoftLimit     float64              `json:"soft_limit"`
	UserLimit     int64                `json:"user_limit"`
	RPM           int64                `json:"rpm"`
	RPH           int64                `json:"rph"`
	RPD           int64                `json:"rpd"`
	TPM           int64                `json:"tpm"`
	TPH           int64                `json:"tph"`
	TPD           int64                `json:"tpd"`
	DNA           string               `json:"dna"`
	UserN         int64                `json:"user_n"`
	Requests      int64                `json:"requests"`
	Resources     models.AllowSet      `json:"resources"`
	AllowIPs      models.AllowSet      `json:"allow_ips,omitempty"`
	AllowModels   models.AllowSet      `json:"allow_models,omitempty"`
	AllowLevels   models.LevelSet      `json:"allow_levels,omitempty"`
	ModelLimits   models.ModelLimits   `json:"model_limits,omitempty"`
	ModelMapper   models.ModelMapper   `json:"model_mapper,omitempty"`
	LevelMapper   models.LevelMapper   `json:"level_mapper,omitempty"`
	BillingEmail  string               `json:"billing_email"`
	InvoiceInfo   models.InvoiceInfo   `json:"invoice_info,omitempty"`
	Email         string               `json:"email"`
	Alias         string               `json:"alias"`
	QRCode        string               `json:"qr_code,omitempty"`
	SupportQRCode string               `json:"support_qr_url,omitempty"`
	Status        bool                 `json:"status,omitempty"`
	Suspended     bool                 `json:"suspended,omitempty"`
	CreatedAt     time.Time            `json:"create_at"`
	Balance       float64              `json:"balance,omitempty"`
	DailyUsage    *repo.UserStats      `json:"daily_usage,omitempty"`
	MonthlyUsage  *repo.UserStats      `json:"monthly_usage,omitempty"`
}

// 操作日志类型
type OperationLog struct {
	ID         string    `json:"id"`          // 日志ID
	Timestamp  time.Time `json:"timestamp"`   // 操作时间
	PID        uint      `json:"pid"`         // 父账户ID
	ParentName string    `json:"parent_name"` // 父账户名称
	Action     string    `json:"action"`      // 操作类型
	UserID     uint      `json:"user_id"`     // 子账户ID
	UserName   string    `json:"user_name"`   // 子账户名称
	Details    string    `json:"details"`     // 操作详情
	IP         string    `json:"ip"`          // 操作者IP
	UserAgent  string    `json:"user_agent"`  // 用户代理
}

// 操作类型常量
const (
	ActionAddKey     = "add_key"
	ActionUpdateKey  = "update_key"
	ActionDeleteKey  = "delete_key"
	ActionSleepKey   = "sleep_key"
	ActionWakeKey    = "wake_key"
	ActionAddUser    = "add_user"
	ActionUpdateUser = "update_user"
	ActionGetUsers   = "get_users"
	ActionDeleteUser = "delete_user"
	ActionCreateNews = "create_news"
	ActionRotateSelf = "rotate_self"
	ActionAutoConfig = "auto_config"
)

// News represents a news announcement
type News struct {
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedBy string    `json:"created_by"`
}

// NewsRequest represents the request body for creating news
type NewsRequest struct {
	Title   string `json:"title"`
	Content string `json:"content"`
	Days    int    `json:"days,omitempty"` // Optional custom expiration days
}

// NewsResponse represents the response for news queries
type NewsResponse struct {
	SysNews  []News `json:"sys_news"`  // 系统通知
	UserNews []News `json:"user_news"` // 个人定向通知
	DNANews  []News `json:"dna_news"`  // DNA族群通知
}

// RotateRequest represents the request body for key rotation
type RotateRequest struct {
	Key     string `json:"key,omitempty"`
	Confirm string `json:"confirm"`
}
