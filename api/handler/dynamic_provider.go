package handler

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"xsi/conf"
	"xsi/internal/xstring"
	"xsi/models"
	"xsi/pkg"
	"xsi/pkg/gjson"
	"xsi/pkg/sjson"

	"github.com/golang-jwt/jwt/v5"
)

// ProviderConfig 定义不同提供商的配置接口
type ProviderConfig interface {
	Apply(req *http.Request, key *models.Key) error
}

// AzureConfig Azure OpenAI 配置
type AzureConfig struct {
	ModelMapping map[string]string `json:"model_mapping"` // 可选：model 到 deployment 的映射
	APIVersions  map[string]string `json:"api_versions"`  // 可选：不同端点的 API 版本映射（覆盖环境变量）
	modelMapper  *pkg.ModelMapper  // 内部使用的 ModelMapper 实例
	isOpenAI     bool              // 缓存是否为 OpenAI Azure 端点
}

// extractAzureRequestModel resolves the model a request is actually asking for.
// The body wins whenever it carries one: an Azure realtime client_secrets call
// sends the real model in session.model while the inbound query string may
// still hold an unrelated value that is dropped before forwarding. The query is
// only consulted for realtime handshakes that arrive without a JSON body.
func extractAzureRequestModel(req *http.Request, body []byte) string {
	if model := strings.TrimSpace(gjson.GetBytes(body, "model").String()); model != "" {
		return model
	}
	if model := strings.TrimSpace(gjson.GetBytes(body, "session.model").String()); model != "" {
		return model
	}
	if req != nil && req.URL != nil {
		if model := strings.TrimSpace(req.URL.Query().Get("model")); model != "" {
			return model
		}
	}
	return ""
}

// Apply 应用 Azure 配置到请求
func (c *AzureConfig) Apply(req *http.Request, key *models.Key) error {
	endpointURL, err := xstring.ParseHTTPURL(key.Provider)
	if err != nil {
		return fmt.Errorf("invalid provider endpoint: %w", err)
	}

	// 设置基础 URL
	req.URL.Scheme = endpointURL.Scheme
	req.URL.Host = endpointURL.Host
	req.Host = endpointURL.Host

	// 从请求体中获取 model
	var body []byte
	if req.Body != nil {
		body, err = io.ReadAll(req.Body)
		if err != nil {
			return fmt.Errorf("failed to read request body: %w", err)
		}
		req.Body = io.NopCloser(bytes.NewReader(body))
	}

	model := extractAzureRequestModel(req, body)
	if model == "" && !strings.Contains(req.URL.Path, "/realtime") {
		model = "gpt-5"
	}

	// 确定 deployment name
	deployment := c.getModel(model)
	if isJSONRequest(req) && model != "" && deployment != "" && deployment != model {
		rewrittenBody := body
		rewroteBody := false
		if gjson.GetBytes(body, "model").Exists() {
			nextBody, setErr := sjson.SetBytes(rewrittenBody, "model", deployment)
			if setErr != nil {
				return fmt.Errorf("failed to rewrite azure model field: %w", setErr)
			}
			rewrittenBody = nextBody
			rewroteBody = true
		}
		if gjson.GetBytes(body, "session.model").Exists() {
			nextBody, setErr := sjson.SetBytes(rewrittenBody, "session.model", deployment)
			if setErr != nil {
				return fmt.Errorf("failed to rewrite azure session.model field: %w", setErr)
			}
			rewrittenBody = nextBody
			rewroteBody = true
		}
		if rewroteBody {
			body = rewrittenBody
			req.Body = io.NopCloser(bytes.NewReader(body))
			req.ContentLength = int64(len(body))
			req.Header.Set("Content-Length", fmt.Sprintf("%d", len(body)))
		}
	}

	// 处理路径
	query := req.URL.Query()
	if c.isOpenAI {
		req.URL.Path = rewriteAzureOpenAIPath(req.URL.Path)
		if strings.HasSuffix(req.URL.Path, "/realtime") && deployment != "" {
			query.Del("deployment")
			query.Set("model", deployment)
		} else {
			query.Del("deployment")
			if strings.Contains(req.URL.Path, "/realtime/") {
				query.Del("model")
			}
		}
	} else {
		req.URL.Path = "/models/chat/completions"
	}

	req.URL.RawPath = req.URL.EscapedPath()

	// 添加 API version
	apiVersion := c.getAPIVersion(req.URL.Path)
	if apiVersion != "" {
		query.Set("api-version", apiVersion)
	}
	req.URL.RawQuery = query.Encode()

	// 设置认证头
	req.Header.Set("api-key", key.SecretKey)
	req.Header.Del("Authorization")

	return nil
}

// getModel 获取映射后的 model/deployment name
func (c *AzureConfig) getModel(model string) string {
	if c.modelMapper == nil {
		return model
	}
	if mapped, found := c.modelMapper.GetModel(model); found {
		return mapped
	}
	return model
}

// getAPIVersion 根据路径获取对应的 API 版本
func (c *AzureConfig) getAPIVersion(path string) string {
	// 默认 API 版本（从环境变量获取）
	defaultVersion := conf.GetEnv("AZURE_AI_APIVERSION", "")

	// 根据路径类型选择 API 版本
	var endpointType string
	var envDefault string

	switch {
	case strings.Contains(path, "/completions"):
		endpointType = "chat"
		envDefault = conf.GetEnv("AZURE_AI_APIVERSION_CHAT", "")
	case strings.Contains(path, "/responses"):
		endpointType = "responses"
		envDefault = conf.GetEnv("AZURE_AI_APIVERSION_RESPONSES", "")
	case strings.Contains(path, "/embeddings"):
		endpointType = "embeddings"
		envDefault = conf.GetEnv("AZURE_AI_APIVERSION_EMBEDDINGS", "")
	case strings.Contains(path, "/images"):
		endpointType = "images"
		envDefault = conf.GetEnv("AZURE_AI_APIVERSION_IMAGES", "")
	case strings.Contains(path, "/audio"):
		endpointType = "audio"
		envDefault = conf.GetEnv("AZURE_AI_APIVERSION_AUDIO", "")
	case strings.Contains(path, "/realtime"):
		endpointType = "realtime"
		envDefault = conf.GetEnv("AZURE_AI_APIVERSION_REALTIME", "")
	default:
		return defaultVersion
	}

	// 如果有用户配置的版本映射，优先使用
	if c.APIVersions != nil {
		if v, ok := c.APIVersions[endpointType]; ok {
			return v
		}
	}

	// 否则使用环境变量配置
	return envDefault
}

// VertexAIConfig Google Vertex AI 配置
type VertexAIConfig struct {
	BaseURL     string `json:"base_url"`     // 必须：基础 URL，如 https://aiplatform.googleapis.com/v1/projects/{project}/locations/{location}
	ProjectID   string `json:"project_id"`   // 必须：项目 ID
	ClientEmail string `json:"client_email"` // 必须：服务账号邮箱
	PrivateKey  string `json:"private_key"`  // 必须：服务账号私钥

	// The access token belongs to this key's own credentials. configCache keeps
	// one VertexAIConfig per key and drops it when the key changes, so a token is
	// never served to another key that merely names the same service account.
	tokenMu sync.Mutex
	token   string
	expiry  time.Time
}

// Apply 应用 Vertex AI 配置到请求
func (c *VertexAIConfig) Apply(req *http.Request, key *models.Key) error {
	if c.BaseURL == "" || c.ProjectID == "" || c.ClientEmail == "" || c.PrivateKey == "" {
		return fmt.Errorf("base_url, project_id, client_email and private_key are required for Vertex AI")
	}

	// 获取访问令牌
	token, err := c.getOrCreateAccessToken()
	if err != nil {
		return fmt.Errorf("failed to get access token: %w", err)
	}

	// 设置请求 URL
	// 将 /v1/* 路径转换为 Vertex AI 路径
	originPath := req.URL.Path
	if after, found := strings.CutPrefix(originPath, "/v1"); found {
		originPath = after
	}
	vertexPath := originPath

	baseURL, err := xstring.ParseHTTPURL(c.BaseURL)
	if err != nil {
		return fmt.Errorf("invalid base_url: %w", err)
	}

	req.URL.Scheme = baseURL.Scheme
	req.URL.Host = baseURL.Host
	req.Host = baseURL.Host
	req.URL.Path = baseURL.Path + vertexPath

	// 设置认证头
	req.Header.Set("Authorization", "Bearer "+token)

	return nil
}

// getOrCreateAccessToken 获取或创建 Vertex AI 访问令牌
func (c *VertexAIConfig) getOrCreateAccessToken() (string, error) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()

	if time.Now().Before(c.expiry) {
		return c.token, nil
	}

	jwt, err := c.createSignedJWT()
	if err != nil {
		return "", err
	}
	token, err := c.exchangeJwtForAccessToken(jwt)
	if err != nil {
		return "", err
	}
	c.token, c.expiry = token, time.Now().Add(59*time.Minute)
	return token, nil
}

// createSignedJWT 创建签名的 JWT
func (c *VertexAIConfig) createSignedJWT() (string, error) {
	key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(c.PrivateKey))
	if err != nil {
		return "", fmt.Errorf("failed to parse private key: %w", err)
	}

	now := time.Now()
	claims := jwt.MapClaims{
		"iss":   c.ClientEmail,
		"aud":   "https://www.googleapis.com/oauth2/v4/token",
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
		"scope": "https://www.googleapis.com/auth/cloud-platform",
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	return token.SignedString(key)
}

// exchangeJwtForAccessToken 用 JWT 交换访问令牌
func (c *VertexAIConfig) exchangeJwtForAccessToken(signedJwt string) (string, error) {
	data := fmt.Sprintf("grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer&assertion=%s", signedJwt)

	req, err := http.NewRequest("POST", "https://www.googleapis.com/oauth2/v4/token", strings.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := conf.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token exchange failed with status %d: %s", resp.StatusCode, string(body))
	}

	tokenResult := gjson.GetBytes(body, "access_token")
	if tokenResult.Exists() && tokenResult.Type == gjson.String {
		return tokenResult.String(), nil
	}

	return "", errors.New("failed to get access token: no access_token in response")
}

// ParseProviderConfig 解析 Key 的 Config 字段
func ParseProviderConfig(key *models.Key) (ProviderConfig, error) {
	if len(key.Config) == 0 {
		return nil, nil
	}

	// 使用 ConfigMap 的方法来获取配置类型
	providerType := key.Config.ProviderType()

	switch providerType {
	case "azure":
		config := &AzureConfig{}

		// 判断是否为 OpenAI Azure 端点
		if key.Provider != "" {
			config.isOpenAI = strings.Contains(key.Provider, ".azure.com")
		}

		// 获取 model_mapping
		modelMapping := key.Config.GetMap("model_mapping")
		if modelMapping != nil && len(modelMapping) > 0 {
			config.ModelMapping = make(map[string]string)
			for k, v := range modelMapping {
				if str, ok := v.(string); ok {
					config.ModelMapping[k] = str
				}
			}
			// 初始化 ModelMapper
			config.modelMapper = pkg.NewModelMapper(config.ModelMapping)
		} else {
			// 如果 model_mapping 为空，确保 ModelMapping 和 modelMapper 都是空的
			config.ModelMapping = make(map[string]string)
			config.modelMapper = nil
		}

		// 获取 api_versions
		if apiVersions := key.Config.GetMap("api_versions"); apiVersions != nil {
			config.APIVersions = make(map[string]string)
			for k, v := range apiVersions {
				if str, ok := v.(string); ok {
					config.APIVersions[k] = str
				}
			}
		}

		return config, nil

	case "vertex":
		config := &VertexAIConfig{
			BaseURL:     key.Config.GetString("base_url"),
			ProjectID:   key.Config.GetString("project_id"),
			ClientEmail: key.Config.GetString("client_email"),
			PrivateKey:  key.Config.GetString("private_key"), // 已经在存储时清理并解密
		}

		// 验证必需字段
		if config.BaseURL == "" || config.ProjectID == "" || config.ClientEmail == "" || config.PrivateKey == "" {
			return nil, fmt.Errorf("vertex AI config missing required fields")
		}

		return config, nil

	default:
		// 未知类型，返回 nil（将使用默认的 Provider URL）
		return nil, nil
	}
}

// 配置缓存
var (
	configCache      = make(map[uint]ProviderConfig)
	configCacheMutex sync.RWMutex
)

// InvalidateConfigCache 使指定 key 的配置缓存失效
func InvalidateConfigCache(keyID uint) {
	configCacheMutex.Lock()
	delete(configCache, keyID)
	configCacheMutex.Unlock()
}

// ApplyDynamicConfig 应用动态配置到请求
// 返回值：(是否应用了配置, error)
func ApplyDynamicConfig(req *http.Request, key *models.Key, authHeader string) (bool, error) {
	// 先检查是否有配置需要处理
	if len(key.Config) == 0 {
		// 没有配置，不需要处理，返回false表示未应用配置
		return false, nil
	}

	// 尝试从缓存获取配置
	configCacheMutex.RLock()
	config, cached := configCache[key.ID]
	configCacheMutex.RUnlock()

	if !cached {
		// 缓存未命中，解析配置
		var err error
		config, err = ParseProviderConfig(key)
		if err != nil {
			return false, err
		}

		// 存入缓存（即使是nil也缓存，避免重复解析）
		configCacheMutex.Lock()
		configCache[key.ID] = config
		configCacheMutex.Unlock()
	}

	// 如果解析后没有有效的动态配置
	if config == nil {
		return false, nil
	}

	// 应用动态配置
	err := config.Apply(req, key)
	if err != nil {
		return false, err
	}
	return true, nil
}
