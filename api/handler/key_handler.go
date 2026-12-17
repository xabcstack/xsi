package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"xsi/conf"
	"xsi/internal/xcrypto"
	"xsi/internal/xstring"
	"xsi/models"
	"xsi/repo"

	"gorm.io/gorm"
)

var normalizeReplacer = strings.NewReplacer(
	"https://", "",
	"api.", "",
	".com", "",
	".ai", "",
	".cn", "",
)

type autoMappingResult struct {
	Added   []string `json:"added,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

// fillKeySleepStatus 填充 keys 的休眠状态（运行时字段）
// Sleeping=false 表示当前未休眠；Sleeping=true 表示当前休眠中。
// 该函数高效、并发安全，只遍历传入的 keys，时间复杂度 O(n)
func (p *ProxyHandler) fillKeySleepStatus(keys []*models.Key) {
	if len(keys) == 0 {
		return
	}

	// NOTE: Key objects may be reused across requests (e.g. round-robin cache).
	// Always reset runtime fields to avoid stale UI/status.
	for _, key := range keys {
		key.Sleeping = false
		key.SleepMode = ""
	}

	// Reconcile any distributed manual-sleep / wake markers before reading local timers,
	// so admin list responses stay accurate after restarts and across instances.
	p.syncDistributedKeySleepState(keys)

	// 使用读锁快速构建休眠 key 快照，避免持锁执行后续逻辑
	p.timersMu.RLock()
	keyTimers, hasTimers := p.timers["key"]
	if !hasTimers || len(keyTimers) == 0 {
		p.timersMu.RUnlock()
		return
	}
	sleepingSet := make(map[uint]struct{}, len(keyTimers))
	for id := range keyTimers {
		sleepingSet[id] = struct{}{}
	}
	p.timersMu.RUnlock()

	// 快速填充：只遍历传入的 keys，对每个 key 检查是否在休眠集合中
	// 时间复杂度：O(n)，其中 n 是 keys 的数量
	for _, key := range keys {
		if _, sleeping := sleepingSet[key.ID]; sleeping {
			key.Sleeping = true
			p.applyKeySleepMetadata(key)
		}
	}
}

// processKeyConfig 处理 key 配置中的敏感信息（存储前加密）
func processKeyConfig(config map[string]interface{}, encryptionKey string) map[string]interface{} {
	if len(config) == 0 {
		return config
	}

	// 复制配置，避免修改原始数据
	processed := make(map[string]interface{})
	for k, v := range config {
		processed[k] = v
	}

	providerType := normalizeProviderTypeConfig(processed)

	switch providerType {
	case "vertex":
		// 清理并加密 Vertex AI 的 private_key
		if privateKey, ok := processed["private_key"].(string); ok && privateKey != "" {
			cleaned := cleanPrivateKey(privateKey)
			processed["private_key"], _ = xcrypto.Encrypt(cleaned, encryptionKey)
		}
	}

	// Request body compression was a Codex-Cloud-only option; drop stale values
	// at the persistence boundary.
	delete(processed, "request_body_compression")

	return processed
}

// normalizeProviderTypeConfig keeps provider_type as a single, canonical
// string value. Invalid JSON values are removed at the persistence boundary so
// they cannot become inert-but-permanent configuration debris. An empty value
// means the standard provider and is represented by an absent marker.
func normalizeProviderTypeConfig(config map[string]interface{}) string {
	raw, exists := config["provider_type"]
	if !exists {
		return ""
	}

	value, ok := raw.(string)
	if !ok {
		delete(config, "provider_type")
		return ""
	}

	providerType := strings.ToLower(strings.TrimSpace(value))
	if providerType == "" {
		delete(config, "provider_type")
		return ""
	}

	config["provider_type"] = providerType
	return providerType
}

func validateKeyConfig(config map[string]interface{}) error {
	if len(config) == 0 {
		return nil
	}

	if value, exists := config["provider_type"]; exists && value != nil {
		if _, ok := value.(string); !ok {
			return fmt.Errorf("config.provider_type must be a string")
		}
	}
	return nil
}

// cleanPrivateKey 清理私钥格式，去除多余的空格但保留必要的换行
func cleanPrivateKey(privateKey string) string {
	lines := strings.Split(privateKey, "\n")
	var cleaned []string

	for _, line := range lines {
		// 去除每行的前后空格
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}

	// 重新组合，确保 BEGIN 和 END 行后有换行
	result := strings.Join(cleaned, "\n")

	// 确保格式正确
	if !strings.HasSuffix(result, "\n") && strings.Contains(result, "END PRIVATE KEY") {
		result += "\n"
	}

	return result
}

// parsePaginationParams 解析并验证分页参数
// 返回：page (>=1 或 0), size (>0 或 0)
// 逻辑：如果 size > 0 但 page 无效，默认 page = 1
func parsePaginationParams(query map[string][]string) (page int, size int) {
	pageStr := ""
	sizeStr := ""

	if values, ok := query["page"]; ok && len(values) > 0 {
		pageStr = values[0]
	}
	if values, ok := query["size"]; ok && len(values) > 0 {
		sizeStr = values[0]
	}

	// 解析 page，失败时默认为 0
	if pageStr != "" {
		if p, err := strconv.Atoi(pageStr); err == nil && p > 0 {
			page = p
		}
	}

	// 解析 size，失败时默认为 0
	if sizeStr != "" {
		if s, err := strconv.Atoi(sizeStr); err == nil && s > 0 {
			size = s
		}
	}

	// 如果只指定了 size 但没有 page，默认 page = 1
	if size > 0 && page == 0 {
		page = 1
	}

	return page, size
}

type keyResponseMode string

const (
	keyResponseModeFull    keyResponseMode = "full"
	keyResponseModeSummary keyResponseMode = "summary"
)

func parseKeyResponseMode(r *http.Request, defaultMode keyResponseMode) keyResponseMode {
	if r == nil {
		return defaultMode
	}

	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("fields"))) {
	case "summary", "list", "lite":
		return keyResponseModeSummary
	case "full", "detail", "details":
		return keyResponseModeFull
	default:
		return defaultMode
	}
}

func buildKeyResponse(key *models.Key, mode keyResponseMode) map[string]interface{} {
	response := map[string]interface{}{
		"ID":         key.ID,
		"Name":       key.Name,
		"Level":      key.Level,
		"Provider":   key.Provider,
		"PartialKey": key.PartialKey,
		"NoSleep":    key.NoSleep,
		"Status":     key.Status,
		"Sleeping":   key.Sleeping,
		"CreatedAt":  key.CreatedAt,
	}

	if key.SleepMode != "" {
		response["SleepMode"] = key.SleepMode
	}

	if providerType := providerTypeOfKey(key); providerType != "" {
		response["ProviderType"] = providerType
	}

	if mode == keyResponseModeFull {
		response["SecretKey"] = key.SecretKey
		response["Config"] = key.Config
	}

	return response
}

func buildKeysResponse(keys []*models.Key, mode keyResponseMode) []map[string]interface{} {
	response := make([]map[string]interface{}, len(keys))
	for i, key := range keys {
		response[i] = buildKeyResponse(key, mode)
	}
	return response
}

func generateApiKey(w http.ResponseWriter, r *http.Request) {
	key := xcrypto.GenerateKey("sk-Xvs")
	response := map[string]string{
		"Key": key,
	}
	json.NewEncoder(w).Encode(response)
}

func normalizeString(s string) string {
	return normalizeReplacer.Replace(strings.TrimSpace(strings.ToLower(s)))
}

type normalizedEndpointHost struct {
	hostname string
	port     string
}

func normalizeEndpointHost(raw string) (normalizedEndpointHost, bool) {
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}

	u, err := xstring.ParseHTTPURL(raw)
	if err != nil {
		return normalizedEndpointHost{}, false
	}

	hostname := strings.ToLower(u.Hostname())
	if hostname == "" {
		return normalizedEndpointHost{}, false
	}

	return normalizedEndpointHost{
		hostname: hostname,
		port:     u.Port(),
	}, true
}

func isSelfReferenceProvider(requestHost string, provider string) bool {
	current, ok := normalizeEndpointHost(requestHost)
	if !ok {
		return false
	}

	upstream, ok := normalizeEndpointHost(provider)
	if !ok {
		return false
	}

	if current.hostname != upstream.hostname {
		return false
	}

	if current.port != "" && upstream.port != "" && current.port != upstream.port {
		return false
	}

	return true
}

func validateProviderURL(provider string) error {
	if _, err := xstring.ParseHTTPURL(provider); err != nil {
		return err
	}
	return nil
}

// findBestProviderMatch 使用模糊匹配找到最相似的 Provider
func findBestProviderMatch(keyName string, providerMappers map[string][]string) (string, float64) {
	var bestMatch string
	var bestScore float64

	// 预处理输入字符串（转小写、去空格等）
	normalizedKeyName := normalizeString(keyName)

	for provider := range providerMappers {
		normalizedProvider := normalizeString(provider)

		// 计算相似度
		similarity := xstring.Similarity(normalizedKeyName, normalizedProvider)

		// 更新最佳匹配
		if similarity > bestScore {
			bestScore = similarity
			bestMatch = provider
		}
	}

	return bestMatch, bestScore
}

func autoConfigMapping(r *http.Request, p *ProxyHandler, owner *models.User, key *models.Key, encryptionKey string) (*autoMappingResult, error) {
	config := conf.CloneOwnerConfig(conf.OwnerConfigs.GetOrLoadConfig(owner.ID))

	// 1. 首先获取该主账户所有活跃的 Level
	activeLevels := make(map[int]bool)
	keys, err := p.key.GetKeysByOwner(owner.ID, encryptionKey)
	if err != nil {
		return nil, err
	}

	for _, k := range keys {
		if k.Status {
			activeLevels[k.Level] = true
		}
	}

	// 2. 清理无效的 Level 映射，但保留尚未上线的手动配置
	originalLevelMapper := maps.Clone(config.LevelMapper)
	cleanedMapper := make(map[string]int)
	removedModels := []string{}

	resetModelMapperFor(owner.ID, config.ModelMapper)

	resetLevels := p.getOwnerLevelsSnapshot(owner.ID)
	if resetLevels == nil {
		resetLevels = make(models.LevelSet)
	}
	for _, level := range originalLevelMapper {
		resetLevels[level] = struct{}{}
	}
	resetLevels[key.Level] = struct{}{}

	resetLevelMapperFor(owner.ID, config.LevelMapper, resetLevels)

	for model, level := range config.LevelMapper {
		cleanedMapper[model] = level
	}
	for model := range originalLevelMapper {
		if _, ok := cleanedMapper[model]; !ok {
			removedModels = append(removedModels, model)
		}
	}

	// 查找匹配的模型模式
	var modelPatterns []string

	// 1. 精确匹配 Provider
	if patterns, exists := conf.ProviderMappers[key.Provider]; exists {
		modelPatterns = patterns
	}

	// 2. 如果没找到，尝试通过 Name 精确匹配（忽略大小写）
	if len(modelPatterns) == 0 && key.Name != "" {
		if patterns, exists := conf.ProviderMappers[key.Name]; exists {
			modelPatterns = patterns
		}
	}

	// 3. 如果还没找到，使用特征提取的相似度匹配
	if len(modelPatterns) == 0 && key.Name != "" {
		bestMatch, bestScore := findBestProviderMatch(key.Name, conf.ProviderMappers)
		if bestScore >= conf.SimilarityThreshold {
			modelPatterns = conf.ProviderMappers[bestMatch]
		}
	}

	// 检查该 Level 是否已有映射
	hasMapping := false
	for _, level := range cleanedMapper {
		if level == key.Level {
			hasMapping = true
			break
		}
	}

	// 6. 如果没有映射且找到了模型模式，添加新映射；否则在首个活跃 Key 时兜底到当前 Level
	addedModels := []string{}
	if len(modelPatterns) == 0 {
		if !hasMapping && len(cleanedMapper) == 0 && len(activeLevels) == 1 {
			cleanedMapper["*"] = key.Level
			addedModels = append(addedModels, "*")
		} else {
			return nil, nil
		}
	} else if !hasMapping {
		for _, pattern := range modelPatterns {
			// 检查该模型是否已经映射到其他 Level
			if _, exists := cleanedMapper[pattern]; exists {
				continue
			}
			cleanedMapper[pattern] = key.Level
			addedModels = append(addedModels, pattern)
		}
	}

	// 7. 只有在有变化时才更新配置
	if len(removedModels) > 0 || len(addedModels) > 0 {
		// 构建配置字符串（去重并稳定排序）
		mappingStr := conf.FormatLevelMapper(cleanedMapper)

		// 更新配置
		if err := conf.OwnerConfigs.UpdateConfig(owner.ID, "LEVEL_MAPPER", mappingStr); err != nil {
			return nil, err
		}

		// 记录操作日志
		details := fmt.Sprintf("Auto-configured Level mapping: added=%v, removed=%v", addedModels, removedModels)
		p.setOperation(r, owner, ActionAutoConfig, owner, details)
		return &autoMappingResult{
			Added:   addedModels,
			Removed: removedModels,
		}, nil
	}

	return nil, nil
}

// 修改 addKey 函数
func addKey(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	userKey := ctx.SecretKey
	owner := ctx.User

	// 使用临时结构体来接收请求，处理 config 字段
	var req struct {
		Name      string                 `json:"Name"`
		Level     int                    `json:"Level"`
		Provider  string                 `json:"Provider"`
		SecretKey string                 `json:"SecretKey"`
		Config    map[string]interface{} `json:"config"`
		NoSleep   bool                   `json:"NoSleep"`
		Status    bool                   `json:"Status"`
	}
	err = json.NewDecoder(r.Body).Decode(&req)
	if err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	// 验证必填字段
	if req.Provider == "" {
		http.Error(w, "Provider is required", http.StatusBadRequest)
		return
	}

	if len(req.SecretKey) < 20 {
		http.Error(w, "Secret key must be at least 20 characters long", http.StatusBadRequest)
		return
	}

	// 验证 Provider URL 格式
	if err := validateProviderURL(req.Provider); err != nil {
		http.Error(w, "Provider must be a valid URL", http.StatusBadRequest)
		return
	}

	// 防止自引用
	if isSelfReferenceProvider(r.Host, req.Provider) {
		http.Error(w, fmt.Sprintf("Provider %s is not allowed (self-reference)", req.Provider), http.StatusForbidden)
		return
	}

	if err := validateKeyConfig(req.Config); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// 获取加密密钥
	encryptionKey, err := xcrypto.Decrypt(owner.EncryptionKey, userKey)
	if err != nil {
		http.Error(w, "Failed to decrypt key", http.StatusInternalServerError)
		return
	}

	// 处理 config 中的敏感信息
	processedConfig := processKeyConfig(req.Config, encryptionKey)

	// 创建 Key 对象
	key := models.Key{
		Name:      req.Name,
		Level:     req.Level,
		Provider:  req.Provider,
		SecretKey: req.SecretKey,
		Config:    models.ConfigMap(processedConfig),
		NoSleep:   req.NoSleep,
		Status:    req.Status,
	}

	key.OID = owner.ID
	partialKey := key.SecretKey[len(key.SecretKey)-20:]

	// 检查密钥是否已存在
	//existingKey, _ := p.key.GetKey(key.SecretKey, encryptionKey)
	//if existingKey != nil && existingKey.OID == owner.ID {
	//	http.Error(w, "Key already exists", http.StatusBadRequest)
	//	return
	//}

	key.PartialKey = partialKey

	// 1. 添加到数据库
	if err := p.key.Add(&key, encryptionKey); err != nil {
		http.Error(w, "Failed to add key", http.StatusInternalServerError)
		return
	}

	// 2. 清除旧版本仍可能读取的 Redis Key 列表缓存。
	if err := conf.Redis.DelKeys(fmt.Sprintf("keys:%d", owner.ID)); err != nil {
		fmt.Printf("failed to delete redis keys cache for owner %d: %v\n", owner.ID, err)
	}

	// 3. 更新内存轮询结构（同步执行，避免第一次读取仍为旧数据）
	p.LoadKeysForOwner(owner.ID, encryptionKey)

	mappingResult, err := autoConfigMapping(r, p, owner, &key, encryptionKey)
	if err != nil {
		log.Printf("failed to auto-configure model mapping after adding key %d: %v", key.ID, err)
	}

	// 4. 通知变更
	HandleKeyChange(owner.ID, encryptionKey, p)

	// 记录操作日志
	p.setOperation(r, owner, ActionAddKey, owner, fmt.Sprintf("Added key: %d %d %s %s %s", key.ID, key.Level, key.Name, key.PartialKey, key.Provider))

	// 填充休眠状态（新添加的key通常不休眠，但为了一致性还是填充）
	p.fillKeySleepStatus([]*models.Key{&key})

	response := map[string]interface{}{
		"Action": "add",
		"Key": map[string]interface{}{
			"ID":         key.ID,
			"Name":       key.Name,
			"Level":      key.Level,
			"Provider":   key.Provider,
			"PartialKey": key.PartialKey,
			"NoSleep":    key.NoSleep,
			"Status":     key.Status,
			"Sleeping":   key.Sleeping,
			"CreatedAt":  key.CreatedAt,
			"Config":     key.Config,
		},
		"Message": "Key added successfully",
	}
	if mappingResult != nil && (len(mappingResult.Added) > 0 || len(mappingResult.Removed) > 0) {
		response["AutoMapping"] = mappingResult
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// 修改 updateKey 函数
func updateKey(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	userKey := ctx.SecretKey
	owner := ctx.User

	ID, err := strconv.Atoi(r.URL.Path[len("/x-keys/"):])
	if err != nil {
		http.Error(w, "Invalid Key ID.", http.StatusBadRequest)
		return
	}
	keyLifecycleLock := p.keyLifecycleLock(uint(ID))
	keyLifecycleLock.Lock()
	defer keyLifecycleLock.Unlock()

	oldKey, err := p.key.Get(uint(ID))
	if err != nil {
		http.Error(w, "Key not found.", http.StatusNotFound)
		return
	}

	if oldKey.OID != owner.ID {
		http.Error(w, "Key not found.", http.StatusNotFound)
		return
	}
	var newKey struct {
		Name      *string                `json:"Name"`
		Level     *int                   `json:"Level"`
		Provider  *string                `json:"Provider"`
		SecretKey *string                `json:"SecretKey"`
		NoSleep   *bool                  `json:"NoSleep"`
		Status    *bool                  `json:"Status"`
		Config    map[string]interface{} `json:"config"`
	}

	if err := json.NewDecoder(r.Body).Decode(&newKey); err != nil {
		http.Error(w, "Invalid request body.", http.StatusBadRequest)
		return
	}

	// 保存旧值用于日志
	oldValues := map[string]interface{}{
		"Name":     oldKey.Name,
		"Level":    oldKey.Level,
		"Provider": oldKey.Provider,
		"NoSleep":  oldKey.NoSleep,
		"Status":   oldKey.Status,
		"Config":   oldKey.Config,
	}

	if newKey.Name != nil {
		oldKey.Name = *newKey.Name
	}

	if newKey.Level != nil {
		// 允许任何整数值，包括0和负数
		oldKey.Level = *newKey.Level
	}

	if newKey.Provider != nil {
		if *newKey.Provider == "" {
			http.Error(w, "Provider cannot be empty", http.StatusBadRequest)
			return
		}

		if err := validateProviderURL(*newKey.Provider); err != nil {
			http.Error(w, "Provider must be a valid URL", http.StatusBadRequest)
			return
		}

		if isSelfReferenceProvider(r.Host, *newKey.Provider) {
			http.Error(w, fmt.Sprintf("Provider %s is not allowed (self-reference)", *newKey.Provider), http.StatusForbidden)
			return
		}

		oldKey.Provider = *newKey.Provider
	}

	if newKey.Config != nil {
		if err := validateKeyConfig(newKey.Config); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	encryptionKey, err := xcrypto.Decrypt(owner.EncryptionKey, userKey)
	if err != nil {
		http.Error(w, "Failed to decrypt key", http.StatusInternalServerError)
		return
	}

	if newKey.SecretKey != nil {
		secretKey := *newKey.SecretKey

		// 验证密钥长度
		if len(secretKey) < 20 {
			http.Error(w, "Secret key must be at least 20 characters long", http.StatusBadRequest)
			return
		}

		partialKey := secretKey[len(secretKey)-20:]

		// 检查密钥是否已存在
		//existingKey, _ := p.key.GetKey(secretKey, encryptionKey)
		//if existingKey != nil && existingKey.ID != oldKey.ID {
		//	http.Error(w, "Key already exists", http.StatusBadRequest)
		//	return
		//}

		oldKey.PartialKey = partialKey
		oldKey.SecretKey, err = xcrypto.Encrypt(secretKey, encryptionKey)
		if err != nil {
			http.Error(w, "Failed to encrypt key.", http.StatusInternalServerError)
			return
		}
	}

	if newKey.Status != nil {
		oldKey.Status = *newKey.Status
	}

	if newKey.NoSleep != nil {
		oldKey.NoSleep = *newKey.NoSleep
	}

	// 处理 Config 字段更新
	if newKey.Config != nil {
		// 处理 config 中的敏感信息
		processedConfig := processKeyConfig(newKey.Config, encryptionKey)
		oldKey.Config = models.ConfigMap(processedConfig)

		// 清除配置缓存（如果配置被更新）
		InvalidateConfigCache(oldKey.ID)
	}

	// 1. 更新数据库. The initial object above may have been read from a stale
	// process-local/cache snapshot; rebase the requested fields onto a fresh row
	// so an automatic status transition is not overwritten by an old admin
	// object.
	latest, err := p.key.Get(oldKey.ID)
	if err != nil || latest == nil || latest.OID != owner.ID {
		http.Error(w, "Failed to update key.", http.StatusInternalServerError)
		return
	}
	previousCredentialFingerprint := latest.CredentialFingerprint
	if newKey.Name != nil {
		latest.Name = oldKey.Name
	}
	if newKey.Level != nil {
		latest.Level = oldKey.Level
	}
	if newKey.Provider != nil {
		latest.Provider = oldKey.Provider
	}
	if newKey.SecretKey != nil {
		latest.SecretKey = oldKey.SecretKey
		latest.PartialKey = oldKey.PartialKey
	}
	if newKey.Status != nil {
		latest.Status = *newKey.Status
	}
	if newKey.NoSleep != nil {
		latest.NoSleep = oldKey.NoSleep
	}
	if newKey.Config != nil {
		latest.Config = oldKey.Config
	}
	oldKey = latest
	credentialChanged := false
	if newKey.SecretKey != nil || newKey.Provider != nil || newKey.Config != nil {
		oldKey.StampStoredCredentialFingerprint()
		credentialChanged = oldKey.CredentialFingerprint != previousCredentialFingerprint
	}
	if err := p.key.Update(oldKey); err != nil {
		http.Error(w, "Failed to update key.", http.StatusInternalServerError)
		return
	}

	// An explicit status update reconciles the shared markers even when the
	// persisted value already matches, which repairs a marker left by an
	// interrupted lifecycle action.
	if (newKey.Status != nil || credentialChanged) && conf.Redis != nil {
		var markerErr error
		if oldKey.Status {
			markerErr = conf.Redis.DelKeys(redisKeyDisabled(oldKey.ID), redisKeyManualSleep(oldKey.ID), redisKeySleepWake(oldKey.ID))
		} else {
			markerErr = errors.Join(
				conf.Redis.Set(redisKeyDisabled(oldKey.ID), 1, autoKeyDisabledTTL),
				conf.Redis.DelKeys(redisKeyManualSleep(oldKey.ID), redisKeySleepWake(oldKey.ID)),
			)
		}
		if markerErr != nil {
			log.Printf("failed to reconcile lifecycle markers for key %d: %v", oldKey.ID, markerErr)
		}
	}
	if newKey.Status != nil {
		p.cancelKeySleepTimer(oldKey.ID)
	}

	// 2. 清除滚动升级期间旧实例可能保留的 Key 列表缓存。
	if err := conf.Redis.DelKeys(fmt.Sprintf("keys:%d", owner.ID)); err != nil {
		fmt.Printf("failed to delete redis keys cache for owner %d: %v\n", owner.ID, err)
	}
	// 3. 更新内存轮询结构（同步执行，保持与新增/删除一致）
	p.LoadKeysForOwner(owner.ID, encryptionKey)

	mappingResult, err := autoConfigMapping(r, p, owner, oldKey, encryptionKey)
	if err != nil {
		log.Printf("failed to auto-configure model mapping after updating key %d: %v", oldKey.ID, err)
	}

	// 4. 通知变更
	HandleKeyChange(owner.ID, encryptionKey, p)

	// 记录操作日志
	newValues := map[string]interface{}{
		"Name":     oldKey.Name,
		"Level":    oldKey.Level,
		"Provider": oldKey.Provider,
		"NoSleep":  oldKey.NoSleep,
		"Status":   oldKey.Status,
		"Config":   oldKey.Config,
	}
	details := fmt.Sprintf("Updated key ID %d: %v -> %v", ID, oldValues, newValues)
	p.setOperation(r, owner, ActionUpdateKey, owner, details)

	// 填充休眠状态（运行时字段）
	p.fillKeySleepStatus([]*models.Key{oldKey})

	response := map[string]interface{}{
		"Action": "update",
		"Key": map[string]interface{}{
			"ID":         oldKey.ID,
			"Name":       oldKey.Name,
			"Level":      oldKey.Level,
			"Provider":   oldKey.Provider,
			"PartialKey": oldKey.PartialKey,
			"NoSleep":    oldKey.NoSleep,
			"Status":     oldKey.Status,
			"Sleeping":   oldKey.Sleeping,
			"Config":     oldKey.Config,
		},
		"Message": "Key updated successfully",
	}
	if mappingResult != nil && (len(mappingResult.Added) > 0 || len(mappingResult.Removed) > 0) {
		response["AutoMapping"] = mappingResult
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// 修改 delKey 函数
func delKey(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	userKey := ctx.SecretKey
	owner := ctx.User

	ID, err := strconv.Atoi(r.URL.Path[len("/x-keys/"):])
	if err != nil {
		http.Error(w, "Invalid Key ID.", http.StatusBadRequest)
		return
	}
	keyLifecycleLock := p.keyLifecycleLock(uint(ID))
	keyLifecycleLock.Lock()
	defer keyLifecycleLock.Unlock()

	key, err := p.key.Get(uint(ID))
	if err != nil {
		http.Error(w, "Key not found.", http.StatusNotFound)
		return
	}

	if key.OID != owner.ID {
		http.Error(w, "Key not found.", http.StatusNotFound)
		return
	}

	encryptionKey, err := xcrypto.Decrypt(owner.EncryptionKey, userKey)
	if err != nil {
		http.Error(w, "Failed to decrypt key", http.StatusInternalServerError)
		return
	}

	// 清除配置缓存
	InvalidateConfigCache(uint(ID))

	// 1. 从数据库删除
	if err := p.key.Delete(uint(ID)); err != nil {
		http.Error(w, "Failed to delete key.", http.StatusInternalServerError)
		return
	}

	// Mark as disabled and stop any sleep timer so it disappears from SleepingKeys immediately.
	_ = conf.Redis.Set(redisKeyDisabled(key.ID), 1, autoKeyDisabledTTL)
	_ = conf.Redis.DelKeys(redisKeyManualSleep(key.ID), redisKeySleepWake(key.ID))
	p.cancelKeySleepTimer(key.ID)
	p.local.DelKeys(keyNoSleepLocalKey(key.ID))

	// 2. 清除滚动升级期间旧实例可能保留的 Key 列表缓存。
	if err := conf.Redis.DelKeys(fmt.Sprintf("keys:%d", owner.ID)); err != nil {
		fmt.Printf("failed to delete redis keys cache for owner %d: %v\n", owner.ID, err)
	}
	// 3. 刷新内存轮询结构（同步执行，保持与新增/修改一致）
	p.LoadKeysForOwner(owner.ID, encryptionKey)

	// 4. 通知变更
	HandleKeyChange(owner.ID, encryptionKey, p)

	// 记录操作日志
	p.setOperation(r, owner, ActionDeleteKey, owner, fmt.Sprintf("Deleted key: %s", key.PartialKey))

	response := map[string]interface{}{
		"Action": "delete",
		"Key": map[string]interface{}{
			"ID":         key.ID,
			"Name":       key.Name,
			"Level":      key.Level,
			"Provider":   key.Provider,
			"PartialKey": key.PartialKey,
			"Status":     key.Status,
			"CreatedAt":  key.CreatedAt,
		},
		"Message": "Key deleted successfully",
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

func parseKeyActionID(path string, action string) (uint, bool) {
	trimmed, found := strings.CutPrefix(path, "/x-keys/")
	if !found || trimmed == "" {
		return 0, false
	}

	parts := strings.Split(strings.Trim(trimmed, "/"), "/")
	if len(parts) != 2 || parts[1] != action {
		return 0, false
	}

	id, err := strconv.Atoi(parts[0])
	if err != nil || id <= 0 {
		return 0, false
	}

	return uint(id), true
}

func sleepKeyManually(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	userKey := ctx.SecretKey
	owner := ctx.User

	keyID, ok := parseKeyActionID(r.URL.Path, "sleep")
	if !ok {
		http.Error(w, "Invalid Key ID.", http.StatusBadRequest)
		return
	}

	key, err := p.key.Get(keyID)
	if err != nil || key == nil || key.OID != owner.ID {
		http.Error(w, "Key not found.", http.StatusNotFound)
		return
	}
	if !key.Status {
		http.Error(w, "Disabled key cannot be manually slept.", http.StatusConflict)
		return
	}

	duration := defaultManualKeySleepDuration

	encryptionKey, err := xcrypto.Decrypt(owner.EncryptionKey, userKey)
	if err != nil {
		http.Error(w, "Failed to decrypt key", http.StatusInternalServerError)
		return
	}

	sleepUntil := time.Now().UTC().Add(duration)
	if err := conf.Redis.DelKeys(redisKeySleepWake(key.ID)); err != nil {
		http.Error(w, "Failed to update sleep state.", http.StatusInternalServerError)
		return
	}
	if err := conf.Redis.Set(redisKeyManualSleep(key.ID), encodeKeySleepUntil(sleepUntil), duration); err != nil {
		http.Error(w, "Failed to update sleep state.", http.StatusInternalServerError)
		return
	}

	p.LoadKeysForOwner(owner.ID, encryptionKey)
	HandleKeyChange(owner.ID, encryptionKey, p)

	p.fillKeySleepStatus([]*models.Key{key})
	p.setOperation(
		r,
		owner,
		ActionSleepKey,
		owner,
		fmt.Sprintf("Manually slept key ID %d until %s", key.ID, sleepUntil.Format(time.RFC3339)),
	)

	response := map[string]interface{}{
		"Action":  "sleep",
		"Key":     buildKeyResponse(key, keyResponseModeSummary),
		"Message": "Key manual sleep scheduled",
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

func wakeKey(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	userKey := ctx.SecretKey
	owner := ctx.User

	keyID, ok := parseKeyActionID(r.URL.Path, "wake")
	if !ok {
		http.Error(w, "Invalid Key ID.", http.StatusBadRequest)
		return
	}

	key, err := p.key.Get(keyID)
	if err != nil || key == nil || key.OID != owner.ID {
		http.Error(w, "Key not found.", http.StatusNotFound)
		return
	}

	p.fillKeySleepStatus([]*models.Key{key})
	if !key.Sleeping {
		http.Error(w, "Key is not sleeping.", http.StatusConflict)
		return
	}

	encryptionKey, err := xcrypto.Decrypt(owner.EncryptionKey, userKey)
	if err != nil {
		http.Error(w, "Failed to decrypt key", http.StatusInternalServerError)
		return
	}

	if err := conf.Redis.DelKeys(redisKeyManualSleep(key.ID)); err != nil {
		http.Error(w, "Failed to update sleep state.", http.StatusInternalServerError)
		return
	}
	if err := conf.Redis.Set(redisKeySleepWake(key.ID), time.Now().UTC().Format(time.RFC3339Nano), keySleepWakeBroadcastTTL); err != nil {
		http.Error(w, "Failed to update sleep state.", http.StatusInternalServerError)
		return
	}

	p.LoadKeysForOwner(owner.ID, encryptionKey)
	HandleKeyChange(owner.ID, encryptionKey, p)

	p.fillKeySleepStatus([]*models.Key{key})
	p.setOperation(
		r,
		owner,
		ActionWakeKey,
		owner,
		fmt.Sprintf("Woke key ID %d", key.ID),
	)

	response := map[string]interface{}{
		"Action":  "wake",
		"Key":     buildKeyResponse(key, keyResponseModeSummary),
		"Message": "Key wake scheduled",
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

func getKeysWithFilters(w http.ResponseWriter, r *http.Request, p *ProxyHandler, page int, size int, mode keyResponseMode, filters ...repo.KeyFilter) {
	ctx, status, err := authenticateOwnerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	owner := ctx.User

	// 添加 OID 过滤器
	filters = append(filters, repo.WithKeyOID(owner.ID))

	// 获取总数
	total, err := p.key.CountKeys(filters...)
	if err != nil {
		http.Error(w, "Error counting keys", http.StatusInternalServerError)
		return
	}

	// 获取数据
	keys, err := p.key.GetKeys(page, size, filters...)
	if err != nil {
		http.Error(w, "Error fetching keys", http.StatusInternalServerError)
		return
	}

	if mode == keyResponseModeFull {
		encryptionKey, err := xcrypto.Decrypt(owner.EncryptionKey, ctx.SecretKey)
		if err != nil {
			http.Error(w, "Failed to decrypt key", http.StatusInternalServerError)
			return
		}
		xcrypto.DecryptKeys(keys, encryptionKey)
	}

	// 填充休眠状态（运行时字段）
	p.fillKeySleepStatus(keys)
	response := buildKeysResponse(keys, mode)

	// 设置分页元数据到 HTTP Headers (GitHub 风格)
	w.Header().Set("X-Total-Count", strconv.FormatInt(total, 10))
	if page > 0 && size > 0 {
		totalPages := (int(total) + size - 1) / size // 向上取整
		w.Header().Set("X-Page", strconv.Itoa(page))
		w.Header().Set("X-Per-Page", strconv.Itoa(size))
		w.Header().Set("X-Total-Pages", strconv.Itoa(totalPages))
	}
	exposePaginationHeaders(w)

	// 响应体始终返回数组（保持格式一致）
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, "Error formatting JSON", http.StatusInternalServerError)
		return
	}
}

func getKeys(w http.ResponseWriter, r *http.Request, p *ProxyHandler, mode keyResponseMode) {
	ctx, status, err := authenticateOwnerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	owner := ctx.User

	var keys []*models.Key
	if mode == keyResponseModeFull {
		encryptionKey, err := xcrypto.Decrypt(owner.EncryptionKey, ctx.SecretKey)
		if err != nil {
			http.Error(w, "Failed to decrypt key", http.StatusInternalServerError)
			return
		}
		keys, err = p.key.GetKeysByOwner(owner.ID, encryptionKey)
	} else {
		keys, err = p.key.GetKeysByOwnerRaw(owner.ID)
	}
	if err != nil {
		http.Error(w, "Error fetching keys", http.StatusInternalServerError)
		return
	}

	// 填充休眠状态（运行时字段）
	p.fillKeySleepStatus(keys)
	response := buildKeysResponse(keys, mode)

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, "Error formatting JSON", http.StatusInternalServerError)
		return
	}
}

func encryptKey(w http.ResponseWriter, r *http.Request) {
	key, found := strings.CutPrefix(r.URL.Path, "/x-ekey/")
	if !found || key == "" {
		http.Error(w, "No key provided.", http.StatusBadRequest)
		return
	}

	encryptedKey, err := xcrypto.Encrypt(key, xcrypto.EncryptionKey)
	if err != nil {
		http.Error(w, "Failed to encrypt key.", http.StatusInternalServerError)
		return
	}

	response := map[string]string{
		"EncryptedKey": encryptedKey,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

func decryptKey(w http.ResponseWriter, r *http.Request) {
	key, found := strings.CutPrefix(r.URL.Path, "/x-dkey/")
	if !found || key == "" {
		http.Error(w, "No key provided.", http.StatusBadRequest)
		return
	}

	decryptedKey, err := xcrypto.Decrypt(key, xcrypto.EncryptionKey)
	if err != nil {
		http.Error(w, "Failed to decrypt key.", http.StatusInternalServerError)
		return
	}

	response := map[string]string{
		"DecryptedKey": decryptedKey,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

func getConf(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	userKey := ctx.SecretKey
	owner := ctx.User

	encryptionKey, err := xcrypto.Decrypt(owner.EncryptionKey, userKey)
	if err != nil {
		http.Error(w, "Failed to decrypt key", http.StatusInternalServerError)
		return
	}

	// 获取主账户的配置
	config := conf.CloneOwnerConfig(conf.OwnerConfigs.GetOrLoadConfig(owner.ID))

	sleepingKeys := make([]map[string]interface{}, 0)
	disabledKeys := make([]map[string]interface{}, 0)

	keys, keysErr := p.key.GetKeysByOwner(owner.ID, encryptionKey)
	if keysErr == nil {
		p.syncDistributedKeySleepState(keys)
	}

	// 获取该主账户的休眠密钥（先快照 ID，避免持锁访问 DB）
	sleepingKeyIDs := make([]uint, 0)
	p.timersMu.RLock()
	if keyTypeTimers, ok := p.timers["key"]; ok {
		sleepingKeyIDs = make([]uint, 0, len(keyTypeTimers))
		for id := range keyTypeTimers {
			sleepingKeyIDs = append(sleepingKeyIDs, id)
		}
	}
	p.timersMu.RUnlock()

	for _, id := range sleepingKeyIDs {
		key, err := p.key.GetKey(id, encryptionKey)
		if err == nil && key.OID == owner.ID {
			key.Sleeping = true
			p.applyKeySleepMetadata(key)
			sleepingKeys = append(sleepingKeys, map[string]interface{}{
				"ID":        key.ID,
				"Name":      key.Name,
				"Level":     key.Level,
				"SecretKey": key.SecretKey,
				"Provider":  key.Provider,
				"NoSleep":   key.NoSleep,
				"Status":    key.Status,
				"Sleeping":  key.Sleeping,
				"SleepMode": key.SleepMode,
			})
		}
	}

	// 获取该主账户的禁用密钥
	if keysErr == nil {
		for _, key := range keys {
			if !key.Status {
				disabledKeys = append(disabledKeys, map[string]interface{}{
					"ID":        key.ID,
					"Name":      key.Name,
					"Level":     key.Level,
					"SecretKey": key.SecretKey,
					"Provider":  key.Provider,
					"NoSleep":   key.NoSleep,
					"Status":    key.Status,
				})
			}
		}
	}

	response := map[string]interface{}{
		"Resources":      config.Resources,
		"LevelMapper":    config.LevelMapper,
		"ModelMapper":    config.ModelMapper,
		"ModelFailover":  config.ModelFailover,
		"ModelLimits":    config.ModelLimits,
		"SwitchOver":     config.SwitchOver,
		"SleepingKeys":   sleepingKeys,
		"DisabledKeys":   disabledKeys,
		"UserMinBalance": conf.UserMinBalance,
		"UserApiBalance": conf.UserApiBalance,
	}

	w.Header().Set("Content-Type", "application/json")
	responseJson, err := json.MarshalIndent(response, "", "  ")
	if err != nil {
		http.Error(w, "Error formatting JSON", http.StatusInternalServerError)
		return
	}
	w.Write(responseJson)
}

func getInfo(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	owner := ctx.User

	query := r.URL.Query()
	var user *models.User

	if userParam := getFirst(query, []string{"u", "user"}, ""); userParam != "" {
		var err error
		if id, err := strconv.Atoi(userParam); err == nil {
			user, err = p.user.Get(uint(id))
		} else {
			user, err = p.user.GetByName(userParam)
		}
		if err != nil {
			http.Error(w, "Error getting user", http.StatusInternalServerError)
			return
		}
		if user == nil {
			http.Error(w, "User not found", http.StatusNotFound)
			return
		}

		// 验证用户属于当前主账户
		if user.OID != owner.ID {
			http.Error(w, "User not found", http.StatusNotFound)
			return
		}
		// 使用内存/Redis 的最新用户数据（单机模式优先内存）
		if cachedUser, found := getUserByID(user.ID, p); found && cachedUser != nil {
			if cachedUser.OID != owner.ID {
				http.Error(w, "User not found", http.StatusNotFound)
				return
			}
			user = cachedUser
		}
	} else {
		http.Error(w, "User parameter is required", http.StatusBadRequest)
		return
	}

	info := p.userInfo(user, true)
	info.Status = user.Status

	jsonOutput, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		http.Error(w, "Failed to generate JSON", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(jsonOutput)
}

// Recheck once after reading the body, before any owner or member edit.
// Other nodes may have disabled the owner or rotated its credentials.
func (p *ProxyHandler) recheckConfigOwner(owner *models.User) error {
	mu := p.getUserLock(owner.ID)
	mu.RLock()
	defer mu.RUnlock()
	if mu.deleted.Load() {
		return errManagementAccessDenied
	}
	if live, ok := getUserFromCacheByID(owner.ID, p); ok {
		if !canMutateLockedUser(owner, live, false) {
			return errManagementAccessDenied
		}
		if conf.SingleMode {
			return nil
		}
	}
	current, err := p.user.Get(owner.ID)
	if err != nil {
		return err
	}
	normalizeMutableUser(current)
	if !canMutateLockedUser(owner, current, false) {
		return errManagementAccessDenied
	}
	// The request owns this detached snapshot. Use the same configuration
	// we just authorized when applying incremental mapper commands.
	*owner = *current
	return nil
}

func confHandler(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	userKey := ctx.SecretKey
	owner := ctx.User

	var requestBody struct {
		LoadKeys      *bool       `json:"LoadKeys"`
		SaveCache     *bool       `json:"SaveCache"`
		Resources     *string     `json:"Resources"`
		LevelMapper   *string     `json:"LevelMapper"`
		ModelMapper   *string     `json:"ModelMapper"`
		ModelFailover *string     `json:"ModelFailover"`
		Gear          *int        `json:"Gear"`
		Level         *int        `json:"Level"`
		DelKeys       *bool       `json:"DelKeys"`
		StatsInterval *int64      `json:"StatsInterval"`
		ModelLimits   interface{} `json:"ModelLimits"`
	}

	err = json.NewDecoder(r.Body).Decode(&requestBody)
	if err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if requestBody.Gear != nil && *requestBody.Gear < 0 {
		http.Error(w, "Invalid Gear", http.StatusBadRequest)
		return
	}
	if requestBody.Level != nil && *requestBody.Level < 1 {
		http.Error(w, "Invalid Level", http.StatusBadRequest)
		return
	}

	if err := p.recheckConfigOwner(owner); err != nil {
		if errors.Is(err, errManagementAccessDenied) || errors.Is(err, repo.ErrUserNotFound) {
			http.Error(w, "Forbidden", http.StatusForbidden)
		} else {
			http.Error(w, "Failed to verify account owner", http.StatusInternalServerError)
		}
		return
	}

	encryptionKey, err := xcrypto.Decrypt(owner.EncryptionKey, userKey)
	if err != nil {
		http.Error(w, "Failed to decrypt key", http.StatusInternalServerError)
		return
	}

	response := make(map[string]interface{})
	config := conf.CloneOwnerConfig(conf.OwnerConfigs.GetOrLoadConfig(owner.ID))

	if requestBody.LoadKeys != nil && *requestBody.LoadKeys {
		// 重新加载该主账户的密钥
		go p.LoadKeysForOwner(owner.ID, encryptionKey)
		response["LoadKeys"] = "true"
	}

	if requestBody.SaveCache != nil {
		now := time.Now()
		date := now.Format(conf.DateFormat)
		month := now.Format(conf.MonthFormat)
		p.SaveUserCache(date, month)
		response["SaveCache"] = "true"
	}

	// 处理主账户配置更新
	if requestBody.ModelLimits != nil {
		switch v := requestBody.ModelLimits.(type) {
		case string:
			nextLimits := maps.Clone(config.ModelLimits)
			if nextLimits == nil {
				nextLimits = make(models.ModelLimits)
			}
			changed := false
			touched := false
			tokens := xstring.SplitString(v, xstring.Delimiters1)
			for _, token := range tokens {
				token = strings.TrimSpace(token)
				if token == "" {
					continue
				}

				if token == "*" || token == "=" {
					touched = true
					nextLimits = make(models.ModelLimits)
					changed = true
					continue
				}

				if strings.HasPrefix(token, "-") {
					touched = true
					model := strings.TrimSpace(strings.TrimPrefix(token, "-"))
					if model == "" {
						continue
					}
					if _, ok := nextLimits[model]; ok {
						delete(nextLimits, model)
						changed = true
					}
				}
			}
			if touched || changed {
				config.ModelLimits = nextLimits
				response["ModelLimits"] = nextLimits
			}
		case map[string]interface{}:
			nextLimits := maps.Clone(config.ModelLimits)
			if nextLimits == nil {
				nextLimits = make(models.ModelLimits)
			}
			for model, limits := range v {
				if limitsMap, ok := limits.(map[string]interface{}); ok {
					limit := nextLimits[model]
					if _, exists := nextLimits[model]; !exists {
						limit = models.ModelLimit{
							RPM: 999999999999999999,
							RPH: 999999999999999999,
							RPD: 999999999999999999,
							TPM: 999999999999999999,
							TPH: 999999999999999999,
							TPD: 999999999999999999,
						}
					}

					if rpm, ok := limitsMap["rpm"].(float64); ok {
						limit.RPM = int64(rpm)
					}
					if rph, ok := limitsMap["rph"].(float64); ok {
						limit.RPH = int64(rph)
						limit.RPM = min(limit.RPM, limit.RPH)
					}
					if rpd, ok := limitsMap["rpd"].(float64); ok {
						limit.RPD = int64(rpd)
						limit.RPH = min(limit.RPH, limit.RPD)
						limit.RPM = min(limit.RPM, limit.RPH)
					}
					if tpm, ok := limitsMap["tpm"].(float64); ok {
						limit.TPM = int64(tpm)
					}
					if tph, ok := limitsMap["tph"].(float64); ok {
						limit.TPH = int64(tph)
						limit.TPM = min(limit.TPM, limit.TPH)
					}
					if tpd, ok := limitsMap["tpd"].(float64); ok {
						limit.TPD = int64(tpd)
						limit.TPH = min(limit.TPH, limit.TPD)
						limit.TPM = min(limit.TPM, limit.TPH)
					}

					nextLimits[model] = limit
				}
			}
			config.ModelLimits = nextLimits
			response["ModelLimits"] = nextLimits
		default:
			http.Error(w, "Invalid ModelLimits format", http.StatusBadRequest)
			return
		}

		// 更新 Owner 自己的 ModelLimits
		limits := routingEdit{field: "model_limits", apply: func(user *models.User) bool {
			setUserModelLimits(user, requestBody.ModelLimits)
			return true
		}}
		if _, err := p.editUserRouting(owner, limits); err != nil {
			http.Error(w, fmt.Sprintf("Failed to persist owner model limits: %v", err), http.StatusInternalServerError)
			return
		}

		// 批量更新本租户账号的 ModelLimits
		if _, err := p.editTenantRouting(owner.ID, limits); err != nil {
			http.Error(w, fmt.Sprintf("Failed to update tenant model limits: %v", err), http.StatusInternalServerError)
			return
		}
	}

	if requestBody.Resources != nil {
		conf.OwnerConfigs.UpdateConfig(owner.ID, "RESOURCES", *requestBody.Resources)
		config.Resources = conf.CloneOwnerConfig(conf.OwnerConfigs.GetOrLoadConfig(owner.ID)).Resources
		response["Resources"] = config.Resources
	}

	if requestBody.ModelMapper != nil {
		mapperUpdate := strings.TrimSpace(*requestBody.ModelMapper)

		if mapperUpdate != "" {
			edit := routingEdit{field: "model_mapper", gear: requestBody.Gear, level: requestBody.Level, apply: func(user *models.User) bool {
				return setUserModelMapper(user, mapperUpdate)
			}}
			targetedUpdate := requestBody.Gear != nil || requestBody.Level != nil
			if !targetedUpdate {
				nextMapper := cloneModelMapper(config.ModelMapper)
				if changed := applyModelMapper(nextMapper, mapperUpdate); changed {
					if err := conf.OwnerConfigs.UpdateConfig(owner.ID, "MODEL_MAPPER", formatModelMapper(nextMapper)); err != nil {
						http.Error(w, fmt.Sprintf("Failed to update owner model mapper: %v", err), http.StatusInternalServerError)
						return
					}
					config.ModelMapper = cloneModelMapper(nextMapper)
				}

				if _, err := p.editUserRouting(owner, edit); err != nil {
					http.Error(w, fmt.Sprintf("Failed to persist owner model mapper: %v", err), http.StatusInternalServerError)
					return
				}
			}

			updated, err := p.editTenantRouting(owner.ID, edit)
			if err != nil {
				http.Error(w, fmt.Sprintf("Failed to update tenant model mappers: %v", err), http.StatusInternalServerError)
				return
			}
			if targetedUpdate {
				if requestBody.Gear != nil {
					response["Gear"] = *requestBody.Gear
				}
				if requestBody.Level != nil {
					response["Level"] = *requestBody.Level
				}
				response["ModelMapperUpdated"] = updated
			}
		}

		response["ModelMapper"] = config.ModelMapper
		p.refreshModelFailoversForOwner(owner.ID)
	}

	if requestBody.ModelFailover != nil {
		conf.OwnerConfigs.UpdateConfig(owner.ID, "MODEL_FAILOVER", *requestBody.ModelFailover)
		config.ModelFailover = conf.CloneOwnerConfig(conf.OwnerConfigs.GetOrLoadConfig(owner.ID)).ModelFailover
		response["ModelFailover"] = config.ModelFailover
		p.refreshModelFailoversForOwner(owner.ID)
	}

	if requestBody.LevelMapper != nil {
		mapperUpdate := strings.TrimSpace(*requestBody.LevelMapper)

		if mapperUpdate != "" {
			targetedUpdate := requestBody.Level != nil
			if !targetedUpdate {
				nextMapper := cloneLevelMapper(config.LevelMapper)
				levels := p.getOwnerLevelsSnapshot(owner.ID)
				if changed := applyLevelMapper(nextMapper, mapperUpdate, levels); changed {
					if err := conf.OwnerConfigs.UpdateConfig(owner.ID, "LEVEL_MAPPER", conf.FormatLevelMapper(nextMapper)); err != nil {
						http.Error(w, fmt.Sprintf("Failed to update owner level mapper: %v", err), http.StatusInternalServerError)
						return
					}
					config.LevelMapper = cloneLevelMapper(nextMapper)
				}
			}

			// Owner 不需要更新自己的 user.LevelMapper，因为 Owner 直接读 OwnerConfig.LevelMapper

			var targetGear *int
			if requestBody.Level != nil {
				targetGear = requestBody.Gear
			}
			updated, err := p.editTenantRouting(owner.ID, routingEdit{field: "level_mapper", gear: targetGear, level: requestBody.Level, apply: func(user *models.User) bool {
				return p.setUserLevelMapper(user, mapperUpdate)
			}})
			if err != nil {
				http.Error(w, fmt.Sprintf("Failed to update tenant level mappers: %v", err), http.StatusInternalServerError)
				return
			}
			if targetedUpdate {
				if requestBody.Gear != nil {
					response["Gear"] = *requestBody.Gear
				}
				if requestBody.Level != nil {
					response["Level"] = *requestBody.Level
				}
				response["LevelMapperUpdated"] = updated
			}
		}

		response["LevelMapper"] = config.LevelMapper
	}

	if requestBody.DelKeys != nil && *requestBody.DelKeys {
		// 删除该主账户的休眠密钥
		delKeys := make([]map[string]interface{}, 0)
		keyTimers := p.getOwnerKeyTimersSnapshot(owner.ID)
		for id := range keyTimers {
			key, err := p.key.GetKey(id, encryptionKey)
			if err == nil && key.OID == owner.ID {
				HandleKeyChange(owner.ID, encryptionKey, p)

				delKeys = append(delKeys, map[string]interface{}{
					"ID":        key.ID,
					"Name":      key.Name,
					"Level":     key.Level,
					"SecretKey": key.SecretKey,
					"Status":    key.Status,
					"Provider":  key.Provider,
				})

				p.cancelKeySleepTimer(id)
			}
		}
		response["DelKeys"] = delKeys
	}

	w.Header().Set("Content-Type", "application/json")
	responseJson, err := json.MarshalIndent(response, "", "  ")
	if err != nil {
		http.Error(w, "Error formatting JSON", http.StatusInternalServerError)
		return
	}
	w.Write(responseJson)
}

func cloneModelMapper(src map[string]string) map[string]string {
	if len(src) == 0 {
		return make(map[string]string)
	}

	clone := make(map[string]string, len(src))
	for key, value := range src {
		clone[key] = value
	}
	return clone
}

type routingEdit struct {
	field       string
	gear, level *int
	apply       func(*models.User) bool
}

// Choose the current member and evaluate filters under the same user lock.
// Never write an authentication snapshot or a tenant list row back over a
// newer balance. Only the selected routing column is persisted to SQL.
func (p *ProxyHandler) editUserRouting(row *models.User, edit routingEdit) (changed bool, err error) {
	id := row.ID
	mu := p.getUserLock(id)
	mu.lockForChange()
	defer func() {
		mu.unlockForChange()
		if changed {
			HandleUserChange(id, p)
		}
	}()
	user := userForLockedMutation(p, row)
	// The write must stay scoped to the tenant that enumerated this row.
	if mu.deleted.Load() || user.OID != row.OID {
		return false, gorm.ErrRecordNotFound
	}
	// A peer may already have committed a new credential or permission set
	// while this gateway is still waiting for its change notification.
	base := user
	if !conf.SingleMode {
		base = row
	}
	if (edit.gear != nil && base.Gear != *edit.gear) || (edit.level != nil && base.Level != *edit.level) {
		return false, nil
	}
	next := cloneUserState(base)
	if !edit.apply(next) {
		return false, nil
	}
	if user == row || !conf.SingleMode {
		mergeUsageFromRedis(next, user)
		if err := mu.refreshSharedUsage(next); err != nil {
			return false, err
		}
	}
	next.UpdatedAt = time.Now()
	var committed *models.User
	if !conf.SingleMode {
		committed = new(models.User)
	}
	if err := p.user.UpdateRoutingField(next, edit.field, committed, edit.gear, edit.level); err != nil {
		return false, err
	}
	if committed != nil {
		normalizeMutableUser(committed)
		mergeUsageFromRedis(committed, next)
		next = committed
	}
	if live, published := publishMutableUser(id, next, p); !published {
		*live = *next
	}
	p.userTime.Store(id, next.UpdatedAt)
	return true, p.saveUserLocked(next)
}

// OID selects tenant members independently of the depth of the DNA tree.
func (p *ProxyHandler) editTenantRouting(ownerID uint, edit routingEdit) (int, error) {
	members, err := p.user.GetTenantMembers(ownerID)
	if err != nil {
		return 0, err
	}
	updated := 0
	for i := range members {
		changed, err := p.editUserRouting(&members[i], edit)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// Deleted or moved since enumeration. Leave the new tenant alone.
			continue
		}
		if err != nil {
			return updated, fmt.Errorf("update %s for user %d: %w", edit.field, members[i].ID, err)
		}
		if changed {
			updated++
		}
	}
	return updated, nil
}

func applyModelMapper(mapper map[string]string, command string) bool {
	if mapper == nil {
		return false
	}

	command = strings.TrimSpace(command)
	if command == "" {
		return false
	}

	changed := false

	tokens := xstring.SplitString(command, xstring.Delimiters1)
	for _, token := range tokens {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}

		if token == "*" || token == "=" {
			if len(mapper) > 0 {
				clear(mapper)
				changed = true
			}
			continue
		}

		if strings.HasPrefix(token, "-") {
			key := strings.TrimSpace(strings.TrimPrefix(token, "-"))
			if key == "" {
				continue
			}
			if _, ok := mapper[key]; ok {
				delete(mapper, key)
				changed = true
			}
			continue
		}

		kv := modelMapperAssignPattern.Split(token, 2)
		if len(kv) != 2 {
			continue
		}

		key := strings.TrimSpace(kv[0])
		value := strings.TrimSpace(kv[1])

		if key == "" || value == "" {
			continue
		}

		if current, ok := mapper[key]; !ok || current != value {
			mapper[key] = value
			changed = true
		}
	}

	return changed
}

func formatModelMapper(mapper map[string]string) string {
	if len(mapper) == 0 {
		return ""
	}

	keys := make([]string, 0, len(mapper))
	for key := range mapper {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	var builder strings.Builder
	for idx, key := range keys {
		if idx > 0 {
			builder.WriteByte(',')
		}
		builder.WriteString(key)
		builder.WriteByte('=')
		builder.WriteString(mapper[key])
	}

	return builder.String()
}

func cloneLevelMapper(src map[string]int) map[string]int {
	if len(src) == 0 {
		return make(map[string]int)
	}

	clone := make(map[string]int, len(src))
	for key, value := range src {
		clone[key] = value
	}
	return clone
}

func applyLevelMapper(mapper map[string]int, command string, levels models.LevelSet) bool {
	if mapper == nil {
		return false
	}

	command = strings.TrimSpace(command)
	if command == "" {
		return false
	}

	changed := false

	tokens := xstring.SplitString(command, xstring.Delimiters1)
	for _, token := range tokens {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}

		if token == "*" || token == "=" {
			if len(mapper) > 0 {
				clear(mapper)
				changed = true
			}
			continue
		}

		if strings.HasPrefix(token, "-") {
			key := strings.TrimSpace(strings.TrimPrefix(token, "-"))
			if key == "" {
				continue
			}
			if _, ok := mapper[key]; ok {
				delete(mapper, key)
				changed = true
			}
			continue
		}

		kv := modelMapperAssignPattern.Split(token, 2)
		if len(kv) != 2 {
			continue
		}

		key := strings.TrimSpace(kv[0])
		valueStr := strings.TrimSpace(kv[1])

		if key == "" || valueStr == "" {
			continue
		}

		levelValue, err := strconv.Atoi(valueStr)
		if err != nil {
			continue
		}

		if len(levels) > 0 {
			if _, allowed := levels[levelValue]; !allowed {
				continue
			}
		}

		if current, ok := mapper[key]; !ok || current != levelValue {
			mapper[key] = levelValue
			changed = true
		}
	}

	return changed
}

// keyLevelPathPattern reads the level from a path such as /x-keys/L2.
var keyLevelPathPattern = regexp.MustCompile(`^[Ll](\d+)`)

func KeysHandler(p *ProxyHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			responseMode := parseKeyResponseMode(r, keyResponseModeFull)
			switch {
			case r.URL.Path == "/x-keys":
				query := r.URL.Query()

				// 提取分页参数
				page, size := parsePaginationParams(query)

				// 构建过滤器
				var filters []repo.KeyFilter
				id := query.Get("id")
				level := query.Get("level")
				provider := query.Get("provider")

				if id != "" {
					if idUint, err := strconv.Atoi(id); err == nil {
						filters = append(filters, repo.WithKeyID(uint(idUint)))
					}
				}
				if level != "" {
					if levelInt, err := strconv.Atoi(level); err == nil {
						filters = append(filters, repo.WithKeyLevel(levelInt))
					}
				}
				if provider != "" {
					filters = append(filters, repo.WithKeyProvider(provider))
				}

				// 无过滤和分页时走轻量列表路径。
				hasFilters := len(filters) > 0
				hasPagination := page > 0 || size > 0

				if !hasFilters && !hasPagination {
					getKeys(w, r, p, responseMode)
				} else {
					// 有过滤或分页时，走数据库查询
					getKeysWithFilters(w, r, p, page, size, responseMode, filters...)
				}
			case r.URL.Path == "/x-info":
				getInfo(w, r, p)
			case r.URL.Path == "/x-conf":
				getConf(w, r, p)
			case strings.HasPrefix(r.URL.Path, "/x-keys/"):
				if keyIdentifier, found := strings.CutPrefix(r.URL.Path, "/x-keys/"); found {
					if id, err := strconv.Atoi(keyIdentifier); err == nil {
						getKeysWithFilters(w, r, p, 0, 0, responseMode, repo.WithKeyID(uint(id)))
					} else if keyIdentifier != "" {
						match := keyLevelPathPattern.FindStringSubmatch(keyIdentifier)
						if len(match) > 1 {
							level, _ := strconv.Atoi(match[1])
							getKeysWithFilters(w, r, p, 0, 0, responseMode, repo.WithKeyLevel(level))
						} else {
							getKeysWithFilters(w, r, p, 0, 0, responseMode, repo.WithKeyProvider(keyIdentifier))
						}
					} else {
						// 空标识符，返回所有 keys（无分页）
						getKeysWithFilters(w, r, p, 0, 0, responseMode)
					}
				}
			case r.URL.Path == "/x-gkey":
				generateApiKey(w, r)
			case strings.HasPrefix(r.URL.Path, "/x-ekey/"):
				encryptKey(w, r)
			case strings.HasPrefix(r.URL.Path, "/x-dkey/"):
				decryptKey(w, r)
			default:
				http.Error(w, "Not found", http.StatusNotFound)
			}
		case http.MethodPost:
			switch r.URL.Path {
			case "/x-keys":
				addKey(w, r, p)
			case "/x-conf":
				confHandler(w, r, p)
			default:
				if _, ok := parseKeyActionID(r.URL.Path, "sleep"); ok {
					sleepKeyManually(w, r, p)
				} else if _, ok := parseKeyActionID(r.URL.Path, "wake"); ok {
					wakeKey(w, r, p)
				} else if strings.HasPrefix(r.URL.Path, "/x-keys/") {
					updateKey(w, r, p)
				} else {
					http.Error(w, "Not found", http.StatusNotFound)
				}
			}
		case http.MethodPut:
			if strings.HasPrefix(r.URL.Path, "/x-keys/") {
				// 统一使用 updateKey，它已支持更新 config 字段
				updateKey(w, r, p)
			} else {
				http.Error(w, "Not found", http.StatusNotFound)
			}
		case http.MethodDelete:
			if strings.HasPrefix(r.URL.Path, "/x-keys/") {
				delKey(w, r, p)
			} else {
				http.Error(w, "Not found", http.StatusNotFound)
			}
		default:
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		}
	}
}
