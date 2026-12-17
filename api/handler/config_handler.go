package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/mail"
	"strings"

	"xsi/conf"
	"xsi/models"
)

// KeyValuePair 键值对
type KeyValuePair struct {
	Key   string
	Value string
}

// ValidationResult 验证结果（只记录严重错误）
type ValidationResult struct {
	SelfReferences []string // 自引用（SWITCH_OVER）
	Cycles         []string // 循环引用（MODEL_MAPPER, SWITCH_OVER, MODEL_FAILOVER）
}

var rootOnlyConfigKeys = map[string]bool{
	"SIGNUP_ALLOW_DOMAINS": true,
	"SIGNUP_DENY_DOMAINS":  true,
}

func canAccessConfigKey(user *models.User, key string) bool {
	if !rootOnlyConfigKeys[key] {
		return true
	}
	return isRoot(user)
}

func normalizeModelLimitsConfigValue(raw string, ownerConfig *conf.OwnerConfig) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}

	switch {
	case trimmed == "*" || trimmed == "=":
		return "{}", nil
	case strings.HasPrefix(trimmed, "-"):
		if ownerConfig == nil {
			return "", fmt.Errorf("owner config required for selective model limit deletion")
		}
		next := make(models.ModelLimits)
		for model, limit := range ownerConfig.ModelLimits {
			next[model] = limit
		}
		tokens := strings.FieldsFunc(trimmed[1:], func(r rune) bool {
			return r == ',' || r == '，' || r == ';'
		})
		for _, token := range tokens {
			token = strings.TrimSpace(token)
			if token == "" {
				continue
			}
			if token == "*" || token == "=" {
				next = make(models.ModelLimits)
				break
			}
			delete(next, token)
		}
		compactJSON, err := json.Marshal(next)
		if err != nil {
			return "", err
		}
		return string(compactJSON), nil
	default:
		var modelLimits map[string]map[string]float64
		if err := json.Unmarshal([]byte(trimmed), &modelLimits); err != nil {
			return "", err
		}
		compactJSON, err := json.Marshal(modelLimits)
		if err != nil {
			return "", err
		}
		return string(compactJSON), nil
	}
}

func normalizeModelLimitsConfigForOwner(ownerID uint, raw string, ownerConfig *conf.OwnerConfig) (string, *conf.OwnerConfig, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "-") && ownerConfig == nil && conf.OwnerConfigs != nil {
		ownerConfig = conf.OwnerConfigs.GetOrLoadConfig(ownerID)
	}

	normalized, err := normalizeModelLimitsConfigValue(raw, ownerConfig)
	return normalized, ownerConfig, err
}

// parseKeyValuePairs 解析键值对配置
func parseKeyValuePairs(rawValue string) []KeyValuePair {
	if rawValue == "" {
		return nil
	}

	pairs := make([]KeyValuePair, 0)
	// 支持逗号、中文逗号、分号分隔
	items := strings.FieldsFunc(rawValue, func(r rune) bool {
		return r == ',' || r == '，' || r == ';'
	})

	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}

		parts := strings.Split(item, "=")
		if len(parts) != 2 {
			continue
		}

		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])
		if key == "" || value == "" {
			continue
		}

		pairs = append(pairs, KeyValuePair{Key: key, Value: value})
	}

	return pairs
}

// validateModelMapper 验证 MODEL_MAPPER 配置（只检测循环引用）
func validateModelMapper(rawValue string) *ValidationResult {
	pairs := parseKeyValuePairs(rawValue)
	result := &ValidationResult{
		Cycles: make([]string, 0),
	}

	if len(pairs) == 0 {
		return result
	}

	// 构建映射关系（跳过删除指令）
	mapping := make(map[string]string)
	validPairs := make([]KeyValuePair, 0, len(pairs))
	for _, pair := range pairs {
		if strings.HasPrefix(pair.Key, "-") {
			continue
		}
		mapping[pair.Key] = pair.Value
		validPairs = append(validPairs, pair)
	}

	// 检测循环引用
	detected := make(map[string]bool)
	for _, pair := range validPairs {
		if detected[pair.Key] {
			continue
		}

		visited := make(map[string]bool)
		current := pair.Key
		chain := make([]string, 0)

		for {
			if visited[current] {
				// 找到循环
				chain = append(chain, current)
				cycle := strings.Join(chain, " → ")
				if !detected[cycle] {
					result.Cycles = append(result.Cycles, cycle)
					// 标记循环中的所有节点
					for _, node := range chain {
						detected[node] = true
					}
				}
				break
			}

			chain = append(chain, current)
			visited[current] = true

			next, exists := mapping[current]
			if !exists {
				break
			}
			current = next
		}
	}

	return result
}

// validateSwitchOver 验证 SWITCH_OVER 配置（检测自引用和循环引用）
func validateSwitchOver(rawValue string) *ValidationResult {
	pairs := parseKeyValuePairs(rawValue)
	result := &ValidationResult{
		SelfReferences: make([]string, 0),
		Cycles:         make([]string, 0),
	}

	if len(pairs) == 0 {
		return result
	}

	// 检测自引用
	for _, pair := range pairs {
		if pair.Key == pair.Value {
			result.SelfReferences = append(result.SelfReferences,
				fmt.Sprintf("Group %s switches to itself", pair.Key))
		}
	}

	// 构建映射关系
	mapping := make(map[string]string)
	for _, pair := range pairs {
		mapping[pair.Key] = pair.Value
	}

	// 检测循环引用
	detected := make(map[string]bool)
	for _, pair := range pairs {
		if detected[pair.Key] {
			continue
		}

		visited := make(map[string]bool)
		current := pair.Key
		chain := make([]string, 0)

		for {
			if visited[current] {
				// 找到循环
				chain = append(chain, current)
				cycle := strings.Join(chain, " → ")
				if !detected[cycle] {
					result.Cycles = append(result.Cycles, cycle)
					// 标记循环中的所有节点
					for _, node := range chain {
						detected[node] = true
					}
				}
				break
			}

			chain = append(chain, current)
			visited[current] = true

			next, exists := mapping[current]
			if !exists {
				break
			}
			current = next
		}
	}

	return result
}

// validateModelFailover 验证 MODEL_FAILOVER 配置（只检测循环引用）
func validateModelFailover(rawValue string) *ValidationResult {
	// MODEL_FAILOVER 和 MODEL_MAPPER 的验证逻辑相同
	return validateModelMapper(rawValue)
}

// getConfig 获取主账户的配置
func getConfig(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	owner := ctx.User

	// 获取该主账户的配置
	config := conf.OwnerConfigs.GetOrLoadConfig(owner.ID)

	response := map[string]interface{}{
		"success": true,
		"oid":     owner.ID,
		"configs": map[string]interface{}{
			"MODEL_MAPPER":     config.ModelMapper,
			"MODEL_FAILOVER":   config.ModelFailover,
			"LEVEL_MAPPER":     config.LevelMapper,
			"SWITCH_OVER":      config.SwitchOver,
			"STICKY_LEVELS":    conf.FormatStickyLevels(config.StickyLevels),
			"STICKY_SCHEDULER": conf.StickyScheduler,
			"RESOURCES":        config.Resources,
			"MODEL_LIMITS":     config.ModelLimits,
			"PRICING":          config.Pricing,
			"XAI_MAIL":         config.XAIMail,
			"EMAIL_PORT":       config.EmailPort,
			"EMAIL_SMTP":       config.EmailSMTP,
			"EMAIL_AUTH":       config.EmailAuth,
			"EMAIL_SENDER":     config.EmailSender,
		},
	}

	if isRoot(owner) {
		response["configs"].(map[string]interface{})["SIGNUP_ALLOW_DOMAINS"] = strings.Join(config.SignupAllowDomains, "\n")
		response["configs"].(map[string]interface{})["SIGNUP_DENY_DOMAINS"] = strings.Join(config.SignupDenyDomains, "\n")
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// updateConfig 更新主账户的配置
func updateConfig(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	owner := ctx.User

	var configs map[string]string
	if err := json.NewDecoder(r.Body).Decode(&configs); err != nil {
		http.Error(w, "Invalid request body: "+err.Error(), http.StatusBadRequest)
		return
	}

	if len(configs) == 0 {
		http.Error(w, "No configurations provided", http.StatusBadRequest)
		return
	}

	validKeys := map[string]bool{
		"MODEL_MAPPER":         true,
		"MODEL_FAILOVER":       true,
		"LEVEL_MAPPER":         true,
		"SWITCH_OVER":          true,
		"STICKY_LEVELS":        true,
		"RESOURCES":            true,
		"MODEL_LIMITS":         true,
		"PRICING":              true,
		"XAI_MAIL":             true,
		"EMAIL_PORT":           true,
		"EMAIL_SMTP":           true,
		"EMAIL_AUTH":           true,
		"EMAIL_PASS":           true,
		"EMAIL_SENDER":         true,
		"SIGNUP_ALLOW_DOMAINS": true,
		"SIGNUP_DENY_DOMAINS":  true,
	}

	validConfigs := make(map[string]string)
	errors := make(map[string]string)
	var ownerConfig *conf.OwnerConfig

	// 验证配置键和内容
	for key, value := range configs {
		if !validKeys[key] {
			errors[key] = "Invalid config key"
			continue
		}
		if !canAccessConfigKey(owner, key) {
			errors[key] = "Only root can modify this config"
			continue
		}
		if key == "EMAIL_SENDER" && strings.TrimSpace(value) != "" {
			if _, err := mail.ParseAddress(value); err != nil {
				errors[key] = "Invalid sender address"
				continue
			}
		}

		// JSON 字段格式化和验证
		if key == "PRICING" && value != "" {
			// 1. 大小验证（≤ 128k）。必须检查原始输入，不能先通过
			// 反序列化丢掉未知字段后再检查。
			if len(value) > 131072 {
				errors[key] = fmt.Sprintf("JSON size exceeds limit (%d > 128k)", len(value))
				continue
			}

			// 2. JSON 格式验证（拒绝未知字段）
			var pricing AllPricing
			decoder := json.NewDecoder(bytes.NewReader([]byte(value)))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&pricing); err != nil {
				errors[key] = "Invalid JSON format: " + err.Error()
				continue
			}
			if err := decoder.Decode(&struct{}{}); err != io.EOF {
				errors[key] = "Invalid JSON format: trailing JSON data"
				continue
			}

			// 严格校验通过后再存为紧凑 JSON。
			compactJSON, err := json.Marshal(pricing)
			if err != nil {
				errors[key] = "Invalid JSON format: " + err.Error()
				continue
			}
			value = string(compactJSON)
			configs[key] = value

			// 2.1 字段语义验证（数值需为有限非负数）
			schemaErrs := make([]string, 0)
			checkNum := func(v float64, path string) {
				if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
					schemaErrs = append(schemaErrs, fmt.Sprintf("%s must be a finite non-negative number", path))
				}
			}
			validateChatContextTier := func(path string, tier ChatContextPricing) {
				checkNum(tier.InputThreshold, path+".InputThreshold")
				checkNum(tier.CacheWrite, path+".CacheWrite")
				checkNum(tier.CachedText, path+".CachedText")
				checkNum(tier.CachedAudio, path+".CachedAudio")
				checkNum(tier.CachedImage, path+".CachedImage")
				checkNum(tier.InputText, path+".InputText")
				checkNum(tier.InputAudio, path+".InputAudio")
				checkNum(tier.InputImage, path+".InputImage")
				checkNum(tier.ReasonText, path+".ReasonText")
				checkNum(tier.OutputText, path+".OutputText")
				checkNum(tier.OutputAudio, path+".OutputAudio")
				checkNum(tier.OutputImage, path+".OutputImage")
				checkNum(tier.Call, path+".Call")
				checkNum(tier.Find, path+".Find")
				checkNum(tier.Page, path+".Page")
				checkNum(tier.Query, path+".Query")
				checkNum(tier.Rates, path+".Rates")
				if tier.InputThreshold <= 0 {
					schemaErrs = append(schemaErrs, fmt.Sprintf("%s.InputThreshold must be greater than 0", path))
				}
				if !hasChatContextPricingOverrides(tier) {
					schemaErrs = append(schemaErrs, fmt.Sprintf("%s must override at least one billable field", path))
				}
			}
			validateChatModel := func(path string, m ChatModel) {
				checkNum(m.CacheWrite, path+".CacheWrite")
				checkNum(m.CachedText, path+".CachedText")
				checkNum(m.CachedAudio, path+".CachedAudio")
				checkNum(m.CachedImage, path+".CachedImage")
				checkNum(m.InputText, path+".InputText")
				checkNum(m.InputAudio, path+".InputAudio")
				checkNum(m.InputImage, path+".InputImage")
				checkNum(m.ReasonText, path+".ReasonText")
				checkNum(m.OutputText, path+".OutputText")
				checkNum(m.OutputAudio, path+".OutputAudio")
				checkNum(m.OutputImage, path+".OutputImage")
				checkNum(m.SizeHigh, path+".SizeHigh")
				checkNum(m.SizeMedium, path+".SizeMedium")
				checkNum(m.SizeLow, path+".SizeLow")
				checkNum(m.Call, path+".Call")
				checkNum(m.Find, path+".Find")
				checkNum(m.Page, path+".Page")
				checkNum(m.Query, path+".Query")
				checkNum(m.FastTokenMultiplier, path+".FastTokenMultiplier")
				checkNum(m.Rates, path+".Rates")
				if m.FastTokenMultiplier > 0 && m.FastTokenMultiplier < 1 {
					schemaErrs = append(schemaErrs, fmt.Sprintf("%s.FastTokenMultiplier must be at least 1 when configured", path))
				}

				thresholdPaths := make(map[float64]string)
				addTier := func(tierPath string, tier ChatContextPricing) {
					validateChatContextTier(tierPath, tier)
					if tier.InputThreshold <= 0 {
						return
					}
					if prevPath, exists := thresholdPaths[tier.InputThreshold]; exists {
						schemaErrs = append(schemaErrs, fmt.Sprintf("%s.InputThreshold duplicates %s.InputThreshold", tierPath, prevPath))
						return
					}
					thresholdPaths[tier.InputThreshold] = tierPath
				}
				for i, tier := range m.ContextTiers {
					addTier(fmt.Sprintf("%s.ContextTiers[%d]", path, i), tier)
				}
			}

			if pricing.ChatPricing != nil {
				for mk, m := range pricing.ChatPricing {
					validateChatModel("PRICING.ChatPricing["+mk+"]", m)
				}
			}

			if pricing.ImgPricing != nil {
				for mk, m := range pricing.ImgPricing {
					p := "PRICING.ImgPricing[" + mk + "]"
					checkNum(m.InputImage, p+".InputImage")
					checkNum(m.Call, p+".Call")
					checkNum(m.Rates, p+".Rates")
					if m.Sizes != nil {
						for sk, sv := range m.Sizes {
							checkNum(sv, p+".Sizes["+sk+"]")
						}
					}
				}
			}

			if pricing.VideoPricing != nil {
				for mk, m := range pricing.VideoPricing {
					p := "PRICING.VideoPricing[" + mk + "]"
					checkNum(m.InputImage, p+".InputImage")
					checkNum(m.Call, p+".Call")
					checkNum(m.Rates, p+".Rates")
					if len(m.Resolutions) == 0 {
						schemaErrs = append(schemaErrs, p+".Resolutions must contain at least one output price")
					} else {
						for resolution, price := range m.Resolutions {
							if strings.TrimSpace(resolution) == "" {
								schemaErrs = append(schemaErrs, p+".Resolutions contains an empty resolution name")
							}
							checkNum(price, p+".Resolutions["+resolution+"]")
						}
					}
				}
			}

			if pricing.AudioPricing != nil {
				for mk, m := range pricing.AudioPricing {
					p := "PRICING.AudioPricing[" + mk + "]"
					checkNum(m.Input, p+".Input")
					checkNum(m.InputAudio, p+".InputAudio")
					checkNum(m.Output, p+".Output")
					checkNum(m.OutputAudio, p+".OutputAudio")
					checkNum(m.Call, p+".Call")
					checkNum(m.Rates, p+".Rates")
				}
			}

			if pricing.CallPricing != nil {
				for mk, m := range pricing.CallPricing {
					p := "PRICING.CallPricing[" + mk + "]"
					checkNum(m.Call, p+".Call")
					checkNum(m.Rates, p+".Rates")
				}
			}

			if pricing.RerankPricing != nil {
				for mk, m := range pricing.RerankPricing {
					p := "PRICING.RerankPricing[" + mk + "]"
					checkNum(m.Input, p+".Input")
					checkNum(m.InputText, p+".InputText")
					checkNum(m.InputImage, p+".InputImage")
					checkNum(m.Call, p+".Call")
					checkNum(m.Rates, p+".Rates")
				}
			}

			if pricing.FineTuningPricing != nil {
				for mk, m := range pricing.FineTuningPricing {
					validateChatModel("PRICING.FineTuningPricing["+mk+"]", m)
				}
			}

			if len(schemaErrs) > 0 {
				errors[key] = "Invalid PRICING fields: " + strings.Join(schemaErrs, "; ")
				continue
			}

			// 3. 条目数量验证（≤ 1024）
			totalEntries := 0
			if pricing.ChatPricing != nil {
				totalEntries += len(pricing.ChatPricing)
			}
			if pricing.ImgPricing != nil {
				totalEntries += len(pricing.ImgPricing)
			}
			if pricing.VideoPricing != nil {
				totalEntries += len(pricing.VideoPricing)
			}
			if pricing.AudioPricing != nil {
				totalEntries += len(pricing.AudioPricing)
			}
			if pricing.CallPricing != nil {
				totalEntries += len(pricing.CallPricing)
			}
			if pricing.RerankPricing != nil {
				totalEntries += len(pricing.RerankPricing)
			}
			if pricing.FineTuningPricing != nil {
				totalEntries += len(pricing.FineTuningPricing)
			}

			if totalEntries > 1024 {
				errors[key] = fmt.Sprintf("Entry count exceeds limit (%d > 1024)", totalEntries)
				continue
			}
		}

		if key == "SIGNUP_ALLOW_DOMAINS" || key == "SIGNUP_DENY_DOMAINS" {
			var (
				rules      []string
				normalized string
				invalid    []string
			)
			if key == "SIGNUP_ALLOW_DOMAINS" {
				rules, normalized, invalid = conf.NormalizeSignupAllowDomains(value)
			} else {
				rules, normalized, invalid = conf.NormalizeSignupDenyDomains(value)
			}
			_ = rules
			if len(invalid) > 0 {
				errors[key] = "Invalid domain rules: " + strings.Join(invalid, ", ")
				continue
			}
			value = normalized
			configs[key] = value
		}

		// MODEL_LIMITS 处理（支持 JSON / 清空 / 删除指定模型）
		if key == "MODEL_LIMITS" && value != "" {
			normalized, loadedOwnerConfig, err := normalizeModelLimitsConfigForOwner(owner.ID, value, ownerConfig)
			if err != nil {
				errors[key] = "Invalid MODEL_LIMITS format: " + err.Error()
				continue
			}
			ownerConfig = loadedOwnerConfig
			if normalized == "" {
				continue
			}
			value = normalized
			configs[key] = value
		}

		// Key=Value 字段规范化
		if (key == "MODEL_MAPPER" || key == "SWITCH_OVER" || key == "MODEL_FAILOVER") && value != "" {
			pairs := parseKeyValuePairs(value)
			formatted := make([]string, 0, len(pairs))
			for _, pair := range pairs {
				formatted = append(formatted, pair.Key+"="+pair.Value)
			}
			value = strings.Join(formatted, ",")
			configs[key] = value
		}

		// STICKY_LEVELS 清理
		if key == "STICKY_LEVELS" && value != "" {
			_, normalized := conf.NormalizeStickyLevels(value)
			value = normalized
			configs[key] = value
		}

		// RESOURCES 清理
		if key == "RESOURCES" && value != "" {
			resources := strings.FieldsFunc(value, func(r rune) bool {
				return r == ',' || r == ';' || r == '，'
			})
			cleaned := make([]string, 0, len(resources))
			for _, res := range resources {
				if trimmed := strings.TrimSpace(res); trimmed != "" {
					cleaned = append(cleaned, trimmed)
				}
			}
			value = strings.Join(cleaned, ",")
			configs[key] = value
		}

		// 验证 MODEL_MAPPER（系统模型映射）- 只检测循环引用
		if key == "MODEL_MAPPER" && value != "" {
			result := validateModelMapper(value)
			if len(result.Cycles) > 0 {
				errors[key] = "Circular reference detected: " + strings.Join(result.Cycles, "; ")
				continue
			}
		}

		// 验证 SWITCH_OVER（模型分组切换）- 检测自引用和循环引用
		if key == "SWITCH_OVER" && value != "" {
			result := validateSwitchOver(value)
			criticalErrors := make([]string, 0)

			if len(result.SelfReferences) > 0 {
				criticalErrors = append(criticalErrors, "Self-reference: "+strings.Join(result.SelfReferences, "; "))
			}

			if len(result.Cycles) > 0 {
				criticalErrors = append(criticalErrors, "Circular reference: "+strings.Join(result.Cycles, "; "))
			}

			if len(criticalErrors) > 0 {
				errors[key] = "Invalid switch configuration: " + strings.Join(criticalErrors, "; ")
				continue
			}
		}

		// 验证 MODEL_FAILOVER（模型映射切换）- 只检测循环引用
		if key == "MODEL_FAILOVER" && value != "" {
			result := validateModelFailover(value)
			if len(result.Cycles) > 0 {
				errors[key] = "Circular reference detected: " + strings.Join(result.Cycles, "; ")
				continue
			}
		}

		validConfigs[key] = value
	}

	// 批量更新配置
	if len(validConfigs) > 0 {
		if err := conf.OwnerConfigs.UpdateConfigs(owner.ID, validConfigs); err != nil {
			http.Error(w, "Failed to update configs: "+err.Error(), http.StatusInternalServerError)
			return
		}
		_, mapperChanged := validConfigs["MODEL_MAPPER"]
		_, failoverChanged := validConfigs["MODEL_FAILOVER"]
		if mapperChanged || failoverChanged {
			p.refreshModelFailoversForOwner(owner.ID)
		}
	}

	updatedConfigs := make(map[string]interface{}, len(validConfigs))
	for key, value := range validConfigs {
		if key != "EMAIL_PASS" {
			updatedConfigs[key] = value
		}
	}

	response := map[string]interface{}{
		"success": len(errors) == 0,
		"updated": updatedConfigs,
	}

	if len(errors) > 0 {
		response["errors"] = errors
	}

	if len(errors) == 0 {
		response["message"] = "Config updated successfully"
	}

	statusCode := http.StatusOK
	if len(errors) > 0 && len(validConfigs) == 0 {
		statusCode = http.StatusBadRequest
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	json.NewEncoder(w).Encode(response)
}

// deleteConfig 删除主账户的配置（恢复默认值）
func deleteConfig(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	owner := ctx.User

	var body struct {
		Keys []string `json:"keys"`
	}

	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "Invalid request body: "+err.Error(), http.StatusBadRequest)
		return
	}

	if len(body.Keys) == 0 {
		http.Error(w, "No config keys provided", http.StatusBadRequest)
		return
	}

	deletedKeys := make([]string, 0)
	errors := make(map[string]string)

	for _, key := range body.Keys {
		if !canAccessConfigKey(owner, key) {
			errors[key] = "Only root can modify this config"
			continue
		}
		if err := conf.OwnerConfigs.DeleteConfig(owner.ID, key); err != nil {
			errors[key] = err.Error()
		} else {
			deletedKeys = append(deletedKeys, key)
		}
	}

	response := map[string]interface{}{
		"success": len(errors) == 0,
		"deleted": deletedKeys,
	}

	if len(errors) > 0 {
		response["errors"] = errors
	}

	if len(errors) == 0 {
		response["message"] = "Config deleted successfully"
	}

	statusCode := http.StatusOK
	if len(errors) > 0 && len(deletedKeys) == 0 {
		statusCode = http.StatusBadRequest
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	json.NewEncoder(w).Encode(response)
}

// ConfigHandler 配置管理处理器
func ConfigHandler(p *ProxyHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			getConfig(w, r, p)
		case http.MethodPut, http.MethodPost:
			updateConfig(w, r, p)
		case http.MethodDelete:
			deleteConfig(w, r, p)
		default:
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		}
	}
}
