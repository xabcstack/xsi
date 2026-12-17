package conf

import (
	"crypto/tls"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"xsi/internal/xsecurity"
	"xsi/internal/xstring"
	"xsi/models"
	"xsi/repo"
)

const (
	TimeFormat    = "2006-01-02 15:04:05.000"
	DisplayFormat = "2006-01-02 15:04:05"
	DateFormat    = "2006-01-02"
	MonthFormat   = "2006-01"
	NewsLimit     = 8

	SimilarityThreshold = 0.7

	SaveCacheInterval = 8100 * time.Second

	MaxDaysToAdd   = 365 * 100
	MaxUserLimit   = 99999999999999999
	MaxInt64Limit  = 9000000000000000000
	MaxCreditLimit = 90000000000000000000.0

	TPDThreshold = 800000000
)

var (
	Port     string
	Redis    *repo.RedisClient
	Postgres *repo.PostgreSQL

	MailRedis *repo.RedisClient

	OpenaiPattern *regexp.Regexp
	ClaudePattern *regexp.Regexp
	GeminiPattern *regexp.Regexp
	CoherePattern *regexp.Regexp

	EmbeddingPattern *regexp.Regexp

	EmailPort   string
	EmailSMTP   string
	EmailAuth   string
	EmailPass   string
	EmailSender string

	SingleMode bool
	SyncEnable bool
	MaskErrors bool

	TrustedProxyNetworks []*net.IPNet

	StatsInterval int64
	// RequestBodyLimitBytes bounds proxy request bodies after content decoding.
	// Zero disables the limit.
	RequestBodyLimitBytes int64
	UserFilter            bool
	KeyBack               int64
	XAIMail               string

	XAICredit          float64
	XAPIFee            float64
	UserMinBalance     float64
	UserApiBalance     float64
	BalanceLimit       float64
	MonthlyUserCredit  float64
	ReferralRewardRate float64

	SignEnable   bool
	SafeEnable   bool
	SingleTenant bool

	XAISvc    string
	XAIApi    string
	XAIDocs   string
	XAIAdmin  string
	XAIManage string
	QRCode    string

	Transport = &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 90 * time.Second,
		}).DialContext,
		MaxIdleConns:          4096,
		MaxIdleConnsPerHost:   256,
		MaxConnsPerHost:       2048,
		IdleConnTimeout:       120 * time.Second,
		TLSHandshakeTimeout:   12 * time.Second,
		ResponseHeaderTimeout: responseHeaderTimeout(),
		DisableCompression:    false,
		WriteBufferSize:       64 * 1024,
		ReadBufferSize:        64 * 1024,
		ForceAttemptHTTP2:     true,
		TLSClientConfig: &tls.Config{
			ClientSessionCache: tls.NewLRUClientSessionCache(512),
		},
	}

	Client = &http.Client{
		Timeout:   30 * time.Minute,
		Transport: Transport,
	}

	ForwardHeaders = map[string]bool{
		"X-Forwarded-For":  true,
		"Cf-Connecting-Ip": true,
		"X-Real-IP":        true,
		"X-Forwarded-Host": true,
		"True-Client-IP":   true,
		"Forwarded":        true,
	}

	CfHeaders = map[string]bool{
		"Cf-Ipcountry": true,
		"Cf-Ray":       true,
	}

	StatusCodes          []int
	NoRetryStatus        map[int]bool
	AutoDisableKeyStatus map[int]bool
	AutoDeleteKeyStatus  map[int]bool
	ModelLimits          models.ModelLimits
	ModelMapper          models.ModelMapper
	LevelMapper          models.LevelMapper
	Resources            models.AllowSet

	ModelFailoverThreshold int
	SwitchOverTTL          time.Duration
	ModelFailoverTTL       time.Duration
	StickyScheduler        bool

	ProviderMappers = map[string][]string{
		"https://api.openai.com": {
			"gpt*", "o*", "chatgpt*", "text-embedding*", "tts*", "whisper*",
		},
		"https://api.anthropic.com": {
			"claude*",
		},
		"https://generativelanguage.googleapis.com": {
			"gemini*", "imagen*",
		},
		"https://api.x.ai": {
			"grok*",
		},
		"https://api.perplexity.ai": {
			"sonar*",
		},
		"https://api.mistral.ai": {
			"mistral*", "codestral*", "pixtral*",
		},
		"https://api.deepseek.com": {
			"deepseek*",
		},
		"https://api.moonshot.cn": {
			"kimi*",
		},
		"https://api.cohere.ai": {
			"command*", "embed*", "rerank*",
		},
		"https://dashscope.aliyuncs.com": {
			"qwen*",
		},
		"https://qianfan.baidubce.com": {
			"ernie*",
		},
		"https://openrouter.ai": {
			"openai*", "anthropic*", "xai*", "cohere*", "deepseek*",
		},
		"https://ai-gateway.vei.volces.com": {
			"doubao*",
		},
		"https://ark.cn-beijing.volces.com": {
			"doubao*", "ark-code-latest",
		},
		"https://api.longcat.chat": {
			"LongCat*",
		},
		"https://open.bigmodel.cn": {
			"glm*",
		},
		"https://api.minimaxi.com": {
			"MiniMax*",
		},
		"https://api.z.ai": {
			"glm*",
		},
		"https://api.cerebras.ai": {
			"zai*",
		},
		"https://api.siliconflow.cn": {
			"tencent*",
		},
		"https://api.kimi.com/coding/": {
			"kimi-for-coding",
		},
		"google": {
			"google*", "gemini*",
		},
		"vertex": {
			"google*", "gemini*",
		},
		"azure": {
			"gpt*", "o*", "chatgpt*", "text-embedding*", "tts*", "whisper*",
		},
		"aws": {
			"claude*", "nova*", "palmyra*",
		},
		"bedrock": {
			"claude*", "nova*", "palmyra*",
		},
		"claude": {
			"claude*",
		},
		"xai": {
			"grok*",
		},
		"grok": {
			"grok*",
		},
		"doubao": {
			"doubao*",
		},
		"minimax": {
			"MiniMax*",
		},
		"baidu": {
			"ernie*",
		},
		"qwen": {
			"qwen*",
		},
		"local": {
			"self*", "local*",
		},
	}

	PathMappers = map[int]map[string]string{
		0: {
			"/v1/chat/completions":     "/v1/chat/completions",
			"/v1/images/generations":   "/v1/images/generations",
			"/v1/images/variations":    "/v1/images/variations",
			"/v1/images/edits":         "/v1/images/edits",
			"/v1/embeddings":           "/v1/embeddings",
			"/v1/models":               "/v1/models",
			"/v1/responses":            "/v1/responses",
			"/v1/files":                "/v1/files",
			"/v1/batches":              "/v1/batches",
			"/v1/fine_tuning":          "/v1/fine_tuning",
			"/v1/audio/speech":         "/v1/audio/speech",
			"/v1/audio/translations":   "/v1/audio/translations",
			"/v1/audio/transcriptions": "/v1/audio/transcriptions",
			"/v1/fine_tuning/jobs":     "/v1/fine_tuning/jobs",
			"/v1/realtime":             "/v1/realtime",
			"/v1/moderations":          "/v1/moderations",
			"/chat/completions":        "/v1/chat/completions",
			"/images/generations":      "/v1/images/generations",
			"/images/variations":       "/v1/images/variations",
			"/images/edits":            "/v1/images/edits",
			"/embeddings":              "/v1/embeddings",
			"/models":                  "/v1/models",
			"/responses":               "/v1/responses",
			"/files":                   "/v1/files",
			"/batches":                 "/v1/batches",
			"/fine_tuning":             "/v1/fine_tuning",
			"/audio/speech":            "/v1/audio/speech",
			"/audio/translations":      "/v1/audio/translations",
			"/audio/transcriptions":    "/v1/audio/transcriptions",
			"/fine_tuning/jobs":        "/v1/fine_tuning/jobs",
			"/realtime":                "/v1/realtime",
			"/moderations":             "/v1/moderations",
		},
		1: {
			"/messages":              "/v1/messages",
			"/messages/count_tokens": "/v1/messages/count_tokens",
		},
		2: {
			"/v1/chat/completions": "/chat/completions",
		},
		3: {
			"/v1beta/openai/chat/completions": "/v1beta/openai/chat/completions",
			"/v1beta/openai/embeddings":       "/v1beta/openai/embeddings",
			"/v1beta/chat/completions":        "/v1beta/openai/chat/completions",
			"/v1beta/embeddings":              "/v1beta/openai/embeddings",
			"/v1/chat/completions":            "/v1beta/openai/chat/completions",
			"/chat/completions":               "/v1beta/openai/chat/completions",
			"/v1/embeddings":                  "/v1beta/openai/embeddings",
			"/embeddings":                     "/v1beta/openai/embeddings",
		},
		4: {
			"/v1/chat/completions": "/v1/openai/chat/completions",
			"/chat/completions":    "/v1/openai/chat/completions",
		},
		5: {
			"/v1/chat/completions":   "/api/paas/v4/chat/completions",
			"/chat/completions":      "/api/paas/v4/chat/completions",
			"/v1/embeddings":         "/api/paas/v4/embeddings",
			"/embeddings":            "/api/paas/v4/embeddings",
			"/v1/images/generations": "/api/paas/v4/images/generations",
			"/images/generations":    "/api/paas/v4/images/generations",
			"/v1/agents":             "/api/v1/agents",
			"/agents":                "/api/v1/agents",
		},
		6: {
			"/v1/chat/completions": "/compatibility/v1/chat/completions",
			"/v1/embeddings":       "/compatibility/v1/embeddings",
			"/chat/completions":    "/compatibility/v1/chat/completions",
			"/embeddings":          "/compatibility/v1/embeddings",
		},
		7: {
			"/v1/chat/completions": "/inference/chat/completions",
			"/chat/completions":    "/inference/chat/completions",
		},
		8: {
			"/v1/chat/completions":   "/v2/chat/completions",
			"/chat/completions":      "/v2/chat/completions",
			"/v1/images/generations": "/v2/images/generations",
			"/images/generations":    "/v2/images/generations",
			"/v1/embeddings":         "/v2/embeddings",
			"/embeddings":            "/v2/embeddings",
			"/v1/responses":          "/v2/responses",
			"/responses":             "/v2/responses",
			"/v1/messages":           "/anthropic/v1/messages",
			"/messages":              "/anthropic/v1/messages",
			"/v1/rerank":             "/v2/rerank",
			"/rerank":                "/v2/rerank",
		},
		9: {
			"/v1/chat/completions": "/compatible-mode/v1/chat/completions",
			"/v1/embeddings":       "/compatible-mode/v1/embeddings",
			"/chat/completions":    "/compatible-mode/v1/chat/completions",
			"/embeddings":          "/compatible-mode/v1/embeddings",
			"/v1/reranks":          "/compatible-api/v1/reranks",
			"/reranks":             "/compatible-api/v1/reranks",
			"/messages":            "/apps/anthropic/v1/messages",
			"/v1/messages":         "/apps/anthropic/v1/messages",
			"/v1/responses":        "/api/v2/apps/protocols/compatible-mode/v1/responses",
			"/responses":           "/api/v2/apps/protocols/compatible-mode/v1/responses",
		},
		10: {
			"/v1/chat/completions":      "/api/v3/chat/completions",
			"/v1/responses":             "/api/v3/responses",
			"/chat/completions":         "/api/v3/chat/completions",
			"/responses":                "/api/v3/responses",
			"/v1/embeddings":            "/api/v3/embeddings",
			"/embeddings":               "/api/v3/embeddings",
			"/v1/embeddings/multimodal": "/api/v3/embeddings/multimodal",
			"/embeddings/multimodal":    "/api/v3/embeddings/multimodal",
			"/v1/images/generations":    "/api/v3/images/generations",
			"/images/generations":       "/api/v3/images/generations",
			"/v1/messages":              "/api/compatible/v1/messages",
			"/messages":                 "/api/compatible/v1/messages",
		},
		11: {
			"/messages":            "/anthropic/v1/messages",
			"/v1/messages":         "/anthropic/v1/messages",
			"/chat/completions":    "/openai/v1/chat/completions",
			"/v1/chat/completions": "/openai/v1/chat/completions",
		},
		12: {
			"/messages":              "/anthropic/v1/messages",
			"/v1/messages":           "/anthropic/v1/messages",
			"/anthropic/v1/messages": "/anthropic/v1/messages",
		},
		13: {
			"/messages":                  "/api/anthropic/v1/messages",
			"/v1/messages":               "/api/anthropic/v1/messages",
			"/api/anthropic/v1/messages": "/api/anthropic/v1/messages",
		},
		14: {
			"/messages":    "/apps/anthropic/v1/messages",
			"/v1/messages": "/apps/anthropic/v1/messages",
		},
		15: {
			"/v1/chat/completions": "/api/plan/v3/chat/completions",
			"/v1/responses":        "/api/plan/v3/responses",
			"/chat/completions":    "/api/plan/v3/chat/completions",
			"/responses":           "/api/plan/v3/responses",
			"/v1/messages":         "/api/plan/v1/messages",
			"/messages":            "/api/plan/v1/messages",
		},
		16: {
			"/chat/completions": "/v1/chat/completions",
			"/embeddings":       "/v1/embeddings",
			"/responses":        "/v1/responses",
			"/messages":         "/v1/messages",
		},
		17: {
			"/messages":    "/coding/anthropic/v1/messages",
			"/v1/messages": "/coding/anthropic/v1/messages",
		},
		18: {
			"/chat/completions":    "/coding/v3/chat/completions",
			"/v1/chat/completions": "/coding/v3/chat/completions",
		},
		19: {
			"/v1/chat/completions": "/inference/v1/chat/completions",
			"/chat/completions":    "/inference/v1/chat/completions",
			"/v1/completions":      "/inference/v1/completions",
			"/completions":         "/inference/v1/completions",
			"/v1/responses":        "/inference/v1/responses",
			"/responses":           "/inference/v1/responses",
			"/v1/messages":         "/inference/v1/messages",
			"/messages":            "/inference/v1/messages",
			"/v1/rerank":           "/inference/v1/rerank",
			"/rerank":              "/inference/v1/rerank",
		},
		20: {
			"/v1/realtime": "/api-ws/v1/realtime",
			"/realtime":    "/api-ws/v1/realtime",
		},
		// Command Code Provider API (https://api.commandcode.ai/provider/v1).
		21: {
			"/chat/completions":    "/provider/v1/chat/completions",
			"/v1/chat/completions": "/provider/v1/chat/completions",
			"/messages":            "/provider/v1/messages",
			"/v1/messages":         "/provider/v1/messages",
		},
		// DeepSeek (https://api.deepseek.com): the OpenAI format has no /v1,
		// the tools do, and the Anthropic format lives under /anthropic.
		22: {
			"/v1/chat/completions":      "/chat/completions",
			"/v1/responses":             "/responses",
			"/messages":                 "/anthropic/v1/messages",
			"/v1/messages":              "/anthropic/v1/messages",
			"/messages/count_tokens":    "/anthropic/v1/messages/count_tokens",
			"/v1/messages/count_tokens": "/anthropic/v1/messages/count_tokens",
			"/tools/search":             "/v1/tools/search",
			"/tools/fetch":              "/v1/tools/fetch",
			"/tools/ocr":                "/v1/tools/ocr",
			"/tools/tts":                "/v1/tools/tts",
			"/tools/asr":                "/v1/tools/asr",
		},
	}
)

var (
	BufferPool = sync.Pool{
		New: func() interface{} {
			return make([]byte, 0, 64*1024)
		},
	}
)

func init() {
	// 禁用内存转储，防止敏感数据泄露
	xsecurity.DisableMemoryDump()

	Port = GetEnv("PORT", "3443")

	// Package initialization also runs in every importing test binary. Never
	// open the deployment database or clear its Redis keys during go test.
	testMode := testing.Testing() || GetEnv("XAI_TEST_MODE") == "true"
	if !testMode {
		Postgres = InitPostgres()
		Redis = InitRedis()
		MailRedis = InitMailRedis()
		Redis.DelKeys("ValidKeys")
	}

	// 初始化正则表达式
	OpenaiPattern = regexp.MustCompile("(?i)^(gpt|o|chat|text|embedding|tts|whisper|ft|azure|anthropic|amazon|xai|sonar|gemma|codestral|magistral|cohere|pixtral|mi|deepseek|devstral|kimi|doubao|ark|ernie|glm|qwq|LongCat|qwen|grok|self|local).*")
	ClaudePattern = regexp.MustCompile("^(claude).*")
	GeminiPattern = regexp.MustCompile("^(gemini).*")
	CoherePattern = regexp.MustCompile("^(command|rerank|embed).*")
	EmbeddingPattern = regexp.MustCompile("(?i)^(text|embedding).*")

	// 系统级配置（不在 ConfigManager 中管理）
	SingleMode = GetEnv("SINGLE_MODE") != "false"
	SyncEnable = GetEnv("SYNC_ENABLE") == "true"
	SignEnable = GetEnv("SIGN_ENABLE", "true") == "true"
	SafeEnable = GetEnv("SAFE_ENABLE", "true") == "true"
	SingleTenant = GetEnv("SINGLE_TENANT", "true") == "true"
	MaskErrors = GetEnv("MASK_ERRORS", "false") == "true"
	TrustedProxyNetworks = ParseTrustedProxyNetworks(GetEnv("TRUSTED_PROXY_CIDRS", "127.0.0.1/32,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"))

	StatsInterval = GetEnvInt64("STATS_INTERVAL", 1000, 10)
	RequestBodyLimitBytes = GetEnvInt64("REQUEST_BODY_LIMIT_BYTES", 200*1024*1024, 0)
	UserFilter = GetEnv("USER_FILTER", "true") != "false"
	KeyBack = GetEnvInt64("KEY_BACK", 60, 3)

	XAIMail = GetEnv("XAI_MAIL")
	XAISvc = GetEnv("XAI_SVC", "xsirouter.com")
	XAIApi = GetEnv("XAI_API", "api."+XAISvc)
	XAIDocs = GetEnv("XAI_DOCS", "docs."+XAISvc)
	XAIAdmin = GetEnv("XAI_ADMIN", "admin."+XAISvc)
	XAIManage = GetEnv("XAI_MANAGE", "manage."+XAISvc)
	QRCode = GetEnv("QR_CODE")

	// 根据 SingleTenant 模式设置默认注册赠金
	defaultCredit := 120.0
	if SingleTenant {
		defaultCredit = 2.0
	}
	XAICredit = GetEnvFloat64("XAI_CREDIT", defaultCredit)
	XAPIFee = min(GetEnvFloat64("XAPI_FEE", 0.012), 0.24)
	UserMinBalance = max(GetEnvFloat64("USER_MIN_BALANCE", 1.00), 1.00)
	UserApiBalance = max(GetEnvFloat64("USER_API_BALANCE", 100.00), 2.00)
	BalanceLimit = UserMinBalance - 0.01
	MonthlyUserCredit = max(GetEnvFloat64("MONTHLY_USER_CREDIT", 3000), 100)
	ReferralRewardRate = min(max(GetEnvFloat64("XAI_REFERRAL_REWARD_RATE", 0.05), 0), 0.1)

	// 固定配置
	StatusCodes = GetEnvIntSlice("STATUS_CODES", []int{429, 401, 402, 503, 408, 524})
	NoRetryStatus = GetEnvIntMap("NO_RETRY_STATUS", map[int]bool{200: true, 400: true, 403: true, 404: true, 405: true, 413: true, 421: true, 422: true, 499: true, 500: true})
	AutoDisableKeyStatus = GetEnvIntMap("AUTO_DISABLE_KEY_STATUS", map[int]bool{})
	AutoDeleteKeyStatus = GetEnvIntMap("AUTO_DELETE_KEY_STATUS", map[int]bool{})

	ModelFailoverThreshold = GetEnvInt("MODEL_FAILOVER_THRESHOLD", 3, 1)
	SwitchOverTTL = GetEnvDuration("SWITCH_OVER_TTL", time.Hour, time.Minute)
	ModelFailoverTTL = GetEnvDuration("MODEL_FAILOVER_TTL", time.Hour, time.Minute)
	StickyScheduler = GetEnv("STICKY_SCHEDULER", "true") == "true"

	// 初始化 ConfigManager 并加载配置
	OwnerConfigs = InitOwnerConfigManagerWithOptions(Redis, !testMode)
}

// defaultResponseHeaderTimeoutSecs bounds how long an upstream may take to
// return response headers. Long-running agent and reasoning requests can
// legitimately spend several minutes before producing their first headers.
const defaultResponseHeaderTimeoutSecs = 30 * 60

// responseHeaderTimeout resolves the upstream response-header deadline.
// Deployments that front a provider which legitimately takes longer to produce
// headers for a non-streaming completion can raise it with
// RESPONSE_HEADER_TIMEOUT_SECS.
func responseHeaderTimeout() time.Duration {
	return time.Duration(GetEnvInt("RESPONSE_HEADER_TIMEOUT_SECS", defaultResponseHeaderTimeoutSecs, 1)) * time.Second
}

func GetEnv(key string, defaultValue ...string) string {
	if value, exists := os.LookupEnv(key); exists {
		return value
	}
	if len(defaultValue) > 0 {
		return defaultValue[0]
	}
	return ""
}

func GetEnvInt(key string, defaultValue, minValue int) int {
	if value, exists := os.LookupEnv(key); exists {
		if v, err := strconv.Atoi(value); err == nil && v >= minValue {
			return v
		}
	}
	return defaultValue
}

func GetEnvInt64(key string, defaultValue, minValue int64) int64 {
	if value, exists := os.LookupEnv(key); exists {
		if v, err := strconv.ParseInt(value, 10, 64); err == nil && v >= minValue {
			return v
		}
	}
	return defaultValue
}

func GetEnvFloat64(key string, defaultValue ...float64) float64 {
	if value, exists := os.LookupEnv(key); exists {
		if floatValue, err := strconv.ParseFloat(value, 64); err == nil {
			return floatValue
		}
	}
	if len(defaultValue) > 0 {
		return defaultValue[0]
	}
	return 1
}

func GetEnvIntMap(key string, defaultValue map[int]bool) map[int]bool {
	if value, exists := os.LookupEnv(key); exists {
		result := make(map[int]bool)
		for _, s := range xstring.SplitString(value) {
			if v, err := strconv.Atoi(s); err == nil {
				result[v] = true
			}
		}
		if len(result) > 0 {
			return result
		}
	}
	return defaultValue
}

func GetEnvIntSlice(key string, defaultValue []int) []int {
	if value, exists := os.LookupEnv(key); exists {
		var result []int
		for _, s := range xstring.SplitString(value) {
			if v, err := strconv.Atoi(s); err == nil {
				result = append(result, v)
			}
		}
		if len(result) > 0 {
			return result
		}
	}
	return defaultValue
}

func GetEnvDuration(key string, defaultValue, minValue time.Duration) time.Duration {
	if value, exists := os.LookupEnv(key); exists {
		if d, err := time.ParseDuration(value); err == nil {
			if d < minValue {
				return minValue
			}
			return d
		}
		if seconds, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil {
			d := time.Duration(seconds) * time.Second
			if d < minValue {
				return minValue
			}
			return d
		}
	}
	return defaultValue
}

// parseInitUsers validates all entries before any database writes. The input
// contains administrator keys, so errors identify entries only by position.
func parseInitUsers(raw string) ([]models.User, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	entries := xstring.SplitString(raw)
	users := make([]models.User, 0, len(entries))
	for i, entry := range entries {
		fields := strings.Split(entry, "::")
		if len(fields) != 3 {
			return nil, fmt.Errorf("INIT_USERS entry %d: expected name::email::key", i+1)
		}
		name, email, key := strings.TrimSpace(fields[0]), strings.TrimSpace(fields[1]), strings.TrimSpace(fields[2])
		if name == "" || email == "" {
			return nil, fmt.Errorf("INIT_USERS entry %d: name and email are required", i+1)
		}
		if !xstring.IsValidKey(key, "sk-Xvs") {
			return nil, fmt.Errorf("INIT_USERS entry %d: expected a 51-byte key starting with sk-Xvs", i+1)
		}
		users = append(users, models.User{Name: name, Email: email, SecretKey: key})
	}
	return users, nil
}

func InitRedis() *repo.RedisClient {
	redisAddr := GetEnv("REDIS_ADDR")
	redisPass := GetEnv("REDIS_PASS")
	redisDB := int(GetEnvInt64("REDIS_DB", 0, 0))
	return repo.NewRedisClient(redisAddr, redisPass, redisDB)
}

func InitPostgres() *repo.PostgreSQL {
	users, err := parseInitUsers(GetEnv("INIT_USERS"))
	if err != nil {
		log.Fatal(err)
	}
	postgres, err := repo.NewPostgreSQL(GetEnv("POSTGRES_DSN"), users)
	if err != nil {
		log.Fatal(err)
	}
	return postgres
}

func InitMailRedis() *repo.RedisClient {
	addr := GetEnv("MAIL_REDIS_ADDR", GetEnv("REDIS_ADDR"))
	pass := GetEnv("MAIL_REDIS_PASS", GetEnv("REDIS_PASS"))
	db := int(GetEnvInt64("MAIL_REDIS_DB", 1, 1))
	return repo.NewRedisClient(addr, pass, db)
}
