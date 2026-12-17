package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"xsi/conf"
	"xsi/internal/xstring"
	"xsi/models"
	"xsi/repo"
)

const (
	fnv64aOffset = 14695981039346656037
	fnv64aPrime  = 1099511628211
)

var (
	modelList                []string
	modelMatcher             *xstring.ModelMatcher
	allModels                map[string]bool
	allPricing               AllPricing
	usersDailyUsage          atomicFloat64
	wildcardRegexCache       sync.Map
	modelMapperAssignPattern = regexp.MustCompile(`\s*[=]\s*`)
	modelListCache           sync.Map
	pricingVersion           uint64
)

// atomicFloat64 provides atomic load/store/add for a float64 that is written
// concurrently by request goroutines, the usage worker and daily-reset timers.
type atomicFloat64 struct{ bits atomic.Uint64 }

func (f *atomicFloat64) Load() float64 { return math.Float64frombits(f.bits.Load()) }

func (f *atomicFloat64) Store(v float64) { f.bits.Store(math.Float64bits(v)) }

func (f *atomicFloat64) Swap(v float64) float64 {
	return math.Float64frombits(f.bits.Swap(math.Float64bits(v)))
}

func (f *atomicFloat64) Add(delta float64) {
	for {
		old := f.bits.Load()
		if f.bits.CompareAndSwap(old, math.Float64bits(math.Float64frombits(old)+delta)) {
			return
		}
	}
}

type modelListItem struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	OwnedBy string `json:"owned_by"`
}

type modelListResponse struct {
	Object string          `json:"object"`
	Data   []modelListItem `json:"data"`
}

type modelListCacheEntry struct {
	hash    uint64
	version uint64
	data    []byte
}

var ChatPricing = map[string]ChatModel{
	"gpt-5": {
		CachedText: 2.5,
		InputText:  5.00,
		OutputText: 15.00,
		Rates:      7,
	},
	"gpt-5-nano": {
		CachedText: 0.075,
		InputText:  0.15,
		OutputText: 0.60,
		Rates:      7,
	},
}

var FineTuningPricing = map[string]ChatModel{
	"gpt-4o-mini-2024-07-18": {
		InputText:  6,
		OutputText: 12,
		Rates:      7,
	},
}

var ImgPricing = map[string]ImgModel{
	"dall-e-3-hd": {
		Rates: 7,
		Sizes: map[string]float64{
			"1024x1024": 0.08,
			"1024x1792": 0.12,
			"1792x1024": 0.12,
		},
	},
}

var VideoPricing = map[string]VideoModel{
	"grok-imagine-video": {
		InputImage: 0.002,
		Rates:      7,
		Resolutions: map[string]float64{
			"480p": 0.05,
			"720p": 0.07,
		},
	},
	"grok-imagine-video-1.5": {
		InputImage: 0.01,
		Rates:      7,
		Resolutions: map[string]float64{
			"480p":  0.08,
			"720p":  0.14,
			"1080p": 0.25,
		},
	},
}

var AudioPricing = map[string]AudioModel{
	"tts-1": {
		Input: 15,
		Rates: 7,
	},
	"tts-1-hd": {
		Input: 30,
		Rates: 7,
	},
	"whisper-1": {
		Input: 0.006,
		Rates: 7,
	},
}

var CallPricing = map[string]CallModel{
	"rerank-v3.5": {
		Call:  0.002,
		Rates: 7,
	},
}

var RerankPricing = map[string]RerankModel{
	"gte-rerank-v2": {
		Input: 0.8,
		Call:  0.01,
		Rates: 1,
	},
}

func init() {
	loadPricingFromFile("pricing.json")
}

func loadPricingFromFile(fileName string) bool {
	jsonFile, err := os.Open(fileName)
	if err != nil {
		return false
	}
	defer jsonFile.Close()

	if err := json.NewDecoder(jsonFile).Decode(&allPricing); err != nil {
		return false
	}
	normalizeAllPricing(&allPricing)

	ChatPricing = allPricing.ChatPricing
	ImgPricing = allPricing.ImgPricing
	VideoPricing = allPricing.VideoPricing
	AudioPricing = allPricing.AudioPricing
	CallPricing = allPricing.CallPricing
	RerankPricing = allPricing.RerankPricing
	FineTuningPricing = allPricing.FineTuningPricing
	populateHeaderCache()

	// 刷新默认的有效价格快照，确保当 Owner 未设置自定义定价时，
	// getEffectivePricing() 返回的默认价格与系统 pricing.json 保持一致。
	// 注意：defaultEffective 与 cloneDefaults 定义在 owner_pricing.go 中，
	// 这里直接刷新其内容以避免初始化时的旧值被长期使用。
	defaultEffective = cloneDefaults()

	allModels = make(map[string]bool)
	for model := range ChatPricing {
		allModels[model] = true
	}
	for model := range ImgPricing {
		allModels[model] = true
	}
	for model := range VideoPricing {
		allModels[model] = true
	}
	for model := range AudioPricing {
		allModels[model] = true
	}
	for model := range CallPricing {
		allModels[model] = true
	}
	for model := range RerankPricing {
		allModels[model] = true
	}

	modelList = make([]string, 0, len(allModels))
	for model := range allModels {
		// A pseudo model prices one endpoint: no other name may resolve to it.
		if !isDeepSeekEndpointModel(model) {
			modelList = append(modelList, model)
		}
	}
	sort.Strings(modelList)
	modelMatcher = xstring.NewModelMatcher(modelList)

	atomic.AddUint64(&pricingVersion, 1)

	log.Printf("Successfully Loaded %d Model Configurations", len(allModels))
	return true
}

func buildModelListJSON(user *models.User) ([]byte, error) {
	oid := uint(0)
	if user != nil {
		oid = user.OID
	}

	version := atomic.LoadUint64(&pricingVersion)

	if oid != 0 {
		cfg := conf.OwnerConfigs.GetOrLoadConfig(oid)
		if cfg != nil && cfg.Pricing != "" {
			sum := hashString(cfg.Pricing)
			if cached, ok := modelListCache.Load(oid); ok {
				entry := cached.(modelListCacheEntry)
				if entry.hash == sum && entry.version == version && len(entry.data) > 0 {
					return entry.data, nil
				}
			}

			data, err := buildModelListJSONFromPricing(getEffectivePricing(oid))
			if err != nil {
				return nil, err
			}
			modelListCache.Store(oid, modelListCacheEntry{hash: sum, version: version, data: data})
			return data, nil
		}
	}

	if cached, ok := modelListCache.Load(uint(0)); ok {
		entry := cached.(modelListCacheEntry)
		if entry.version == version && len(entry.data) > 0 {
			return entry.data, nil
		}
	}

	data, err := buildModelListJSONFromPricing(getEffectivePricing(0))
	if err != nil {
		return nil, err
	}
	modelListCache.Store(uint(0), modelListCacheEntry{version: version, data: data})
	return data, nil
}

func buildModelListJSONFromPricing(ep *EffectivePricing) ([]byte, error) {
	if ep == nil {
		resp := modelListResponse{Object: "list", Data: []modelListItem{}}
		return json.Marshal(resp)
	}

	modelSet := make(map[string]struct{})
	for model := range ep.ChatPricing {
		modelSet[model] = struct{}{}
	}
	for model := range ep.ImgPricing {
		modelSet[model] = struct{}{}
	}
	for model := range ep.VideoPricing {
		modelSet[model] = struct{}{}
	}
	for model := range ep.AudioPricing {
		modelSet[model] = struct{}{}
	}
	for model := range ep.CallPricing {
		modelSet[model] = struct{}{}
	}
	for model := range ep.RerankPricing {
		modelSet[model] = struct{}{}
	}
	for model := range ep.FineTuningPricing {
		modelSet[model] = struct{}{}
	}

	models := make([]string, 0, len(modelSet))
	for model := range modelSet {
		models = append(models, model)
	}
	sort.Strings(models)

	items := make([]modelListItem, 0, len(models))
	for _, model := range models {
		items = append(items, modelListItem{
			ID:      model,
			Object:  "model",
			OwnedBy: "xai",
		})
	}

	resp := modelListResponse{
		Object: "list",
		Data:   items,
	}
	return json.Marshal(resp)
}

func hashString(value string) uint64 {
	hash := uint64(fnv64aOffset)
	for i := 0; i < len(value); i++ {
		hash ^= uint64(value[i])
		hash *= fnv64aPrime
	}
	return hash
}

func modelExists(xModel string) bool {
	switch {
	case allModels[xModel]:
		return true
	case strings.HasPrefix(xModel, "self"), strings.HasPrefix(xModel, "local"), strings.HasPrefix(xModel, "thread"):
		return true
	case strings.HasPrefix(xModel, "ft:"):
		parts := strings.SplitN(xModel, ":", 3)
		if len(parts) > 1 {
			_, ok := FineTuningPricing[parts[1]]
			return ok
		}
		return false
	default:
		_, err := strconv.Atoi(xModel)
		return err == nil
	}
}

// modelExistsFor 支持按 Owner 定制的模型集合
func modelExistsFor(oid uint, xModel string) bool {
	ep := getEffectivePricing(oid)
	switch {
	case ep != nil && epContainsModel(ep, xModel):
		return true
	case strings.HasPrefix(xModel, "self"), strings.HasPrefix(xModel, "thread"):
		return true
	case strings.HasPrefix(xModel, "ft:"):
		parts := strings.SplitN(xModel, ":", 3)
		if len(parts) > 1 {
			_, ok := ep.FineTuningPricing[parts[1]]
			return ok
		}
		return false
	default:
		_, err := strconv.Atoi(xModel)
		return err == nil
	}
}

// resolveBillingModelFor 返回用于计费、限流统计和模型聚合的规范模型名。
// 语义约定：
//   - XModel: 用户原始请求模型
//   - YModel: 实际转发给上游的请求模型
//   - ResponseModel: 上游响应体报告的模型/版本，仅作诊断与计费兜底
//
// 优先使用 YModel 作为计费口径；当 YModel 只是别名或未进入定价表时，
// 再使用 ResponseModel 补足具体版本信息。这样既不会让响应快照污染日志，
// 也能兼容 Gemini latest 这类需要响应版本参与定价的场景。
func resolveBillingModelFor(oid uint, xModel, yModel, responseModel string) string {
	tryExact := func(model string) (string, bool) {
		if model == "" {
			return "", false
		}
		if modelExistsFor(oid, model) {
			return model, true
		}
		return "", false
	}

	tryResolve := func(model string) (string, bool) {
		if resolved, ok := tryExact(model); ok {
			return resolved, true
		}
		if model == "" {
			return "", false
		}
		if resolved, ok := findOptimalFor(oid, model); ok && modelExistsFor(oid, resolved) {
			return resolved, true
		}
		return "", false
	}

	for _, candidate := range []string{yModel, responseModel, xModel} {
		if resolved, ok := tryExact(candidate); ok {
			return resolved
		}
	}

	for _, candidate := range []string{yModel, responseModel, xModel} {
		if resolved, ok := tryResolve(candidate); ok {
			return resolved
		}
	}

	if yModel != "" {
		return yModel
	}
	if responseModel != "" {
		return responseModel
	}
	return xModel
}

func resolveTrackedBillingModel(oid uint, xModel, yModel, responseModel string) string {
	billingModel := resolveBillingModelFor(oid, xModel, yModel, responseModel)
	if billingModel == "" {
		return "XAPI"
	}
	return billingModel
}

func getEffectiveModelLimitWithConfig(user *models.User, model string, config *conf.OwnerConfig) (models.ModelLimit, bool) {
	if user == nil {
		return models.ModelLimit{}, false
	}
	if limit, ok := user.ModelLimits[model]; ok {
		return limit, true
	}
	if config == nil {
		return models.ModelLimit{}, false
	}
	limit, ok := config.ModelLimits[model]
	return limit, ok
}

func getEffectiveModelLimit(user *models.User, model string) (models.ModelLimit, bool) {
	return getEffectiveModelLimitWithConfig(user, model, conf.OwnerConfigs.GetOrLoadConfig(user.OID))
}

func epContainsModel(ep *EffectivePricing, model string) bool {
	if ep == nil {
		return false
	}
	if _, ok := ep.ChatPricing[model]; ok {
		return true
	}
	if _, ok := ep.ImgPricing[model]; ok {
		return true
	}
	if _, ok := ep.VideoPricing[model]; ok {
		return true
	}
	if _, ok := ep.AudioPricing[model]; ok {
		return true
	}
	if _, ok := ep.CallPricing[model]; ok {
		return true
	}
	if _, ok := ep.RerankPricing[model]; ok {
		return true
	}
	return false
}

func getDisplayName(user *models.User) string {
	if user.Alias != "" {
		return user.Alias
	}
	return user.Name
}

const (
	authNegativeCacheLocalTTLSingle = 20 * time.Second
	authNegativeCacheLocalTTLMulti  = 10 * time.Second
	authNegativeCacheRedisTTLMulti  = 60 * time.Second
)

func authNegativeCacheLocalTTL() time.Duration {
	if conf.SingleMode {
		return authNegativeCacheLocalTTLSingle
	}
	return authNegativeCacheLocalTTLMulti
}

func authNegativeCacheRedisTTL() time.Duration {
	if conf.SingleMode {
		return 0
	}
	return authNegativeCacheRedisTTLMulti
}

func invalidUserLocalCacheKey(partial string) string {
	return "auth:invalid:" + partial
}

func invalidUserRedisCacheKey(partial string) string {
	return "invalid:user:" + partial
}

func isInvalidUserPartialFromLocal(partial string, p *ProxyHandler) bool {
	if partial == "" || p == nil || p.local == nil {
		return false
	}
	return p.local.Exists(invalidUserLocalCacheKey(partial))
}

func isInvalidUserPartialFromRedis(partial string, p *ProxyHandler) bool {
	if partial == "" || p == nil || conf.SingleMode {
		return false
	}
	if conf.Redis.Exists(invalidUserRedisCacheKey(partial)) {
		p.local.Set(invalidUserLocalCacheKey(partial), 1, authNegativeCacheLocalTTL())
		return true
	}
	return false
}

func isInvalidUserFromCache(secretKey string, p *ProxyHandler) bool {
	partial := invalidUserKey(secretKey)
	return isInvalidUserPartialFromLocal(partial, p)
}

func isInvalidUserFromRedis(secretKey string, p *ProxyHandler) bool {
	partial := invalidUserKey(secretKey)
	return isInvalidUserPartialFromRedis(partial, p)
}

func invalidUserKey(secretKey string) string {
	if secretKey == "" {
		return ""
	}
	if len(secretKey) > 20 {
		return secretKey[len(secretKey)-20:]
	}
	return secretKey
}

func matchWildcard(pattern, str string) bool {
	if re, ok := wildcardRegexCache.Load(pattern); ok {
		return re.(*regexp.Regexp).MatchString(str)
	}

	var sb strings.Builder
	sb.WriteString("^")
	for _, c := range pattern {
		if c == '*' {
			sb.WriteString(".*")
		} else {
			// Model wildcards are globs, not regular expressions. Quote every
			// literal rune so model names containing dots stay literal and a
			// malformed legacy pattern cannot make regexp.MustCompile panic.
			sb.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	sb.WriteString("$")

	re := regexp.MustCompile(sb.String())
	wildcardRegexCache.Store(pattern, re)

	return re.MatchString(str)
}

func resetAllowModels(allowModels map[string]struct{}) {
	if len(allowModels) > 0 {
		var keysToDelete []string
		for key := range allowModels {
			if strings.Contains(key, "*") {
				for xModel := range allowModels {
					if xModel != key && matchWildcard(key, xModel) {
						keysToDelete = append(keysToDelete, xModel)
					}
				}
			}
		}
		for _, key := range keysToDelete {
			delete(allowModels, key)
		}
	}
}

func resetAllowIPs(allowIPs map[string]struct{}) {
	MuM.Lock()
	defer MuM.Unlock()

	if len(allowIPs) > 0 {
		cidrs := make(map[string]*net.IPNet)
		ips := make(map[string]net.IP)

		for addr := range allowIPs {
			if strings.Contains(addr, "/") {
				_, ipNet, err := net.ParseCIDR(addr)
				if err == nil {
					cidrs[addr] = ipNet
				}
			} else {
				ip := net.ParseIP(addr)
				if ip != nil {
					ips[addr] = ip
				}
			}
		}

		for ipStr, ip := range ips {
			covered := false
			for _, ipNet := range cidrs {
				if ipNet.Contains(ip) {
					covered = true
					break
				}
			}
			if covered {
				delete(allowIPs, ipStr)
			}
		}
	}
}

// modelMapperEntryShieldsUserFallback detects owner-equivalent entries that are
// still required to outrank broader user rules such as "*=...".
func modelMapperEntryShieldsUserFallback(mapper map[string]string, key, value string) bool {
	if len(mapper) <= 1 || key == "" || value == "" {
		return false
	}

	for _, probe := range modelMapperCleanupProbes(mapper, key) {
		if probe == "" {
			continue
		}
		current, ok := findModel(mapper, probe)
		if !ok || current != value {
			continue
		}
		fallback, ok := findModelExcept(mapper, key, probe)
		if ok && fallback != value {
			return true
		}
	}

	return false
}

func modelMapperCleanupProbes(mapper map[string]string, key string) []string {
	seen := make(map[string]struct{})
	probes := make([]string, 0, len(mapper)+1)
	addProbe := func(probe string) {
		if probe == "" {
			return
		}
		if _, ok := seen[probe]; ok {
			return
		}
		seen[probe] = struct{}{}
		probes = append(probes, probe)
	}

	if !strings.Contains(key, "*") {
		addProbe(key)
		return probes
	}

	addProbe(wildcardProbe(key))
	for otherKey := range mapper {
		if otherKey == key {
			continue
		}
		if strings.Contains(otherKey, "*") {
			if probe, ok := wildcardIntersectionProbe(key, otherKey); ok {
				addProbe(probe)
			}
			continue
		}
		if matchWildcard(key, otherKey) {
			addProbe(otherKey)
		}
	}

	return probes
}

func findModelExcept(mapper map[string]string, skipKey, xModel string) (string, bool) {
	if skipKey != xModel {
		if value, ok := mapper[xModel]; ok {
			return value, true
		}
	}

	var bestPattern string
	var bestScore xstring.WildcardPatternScore
	var found bool
	for key := range mapper {
		if key == skipKey {
			continue
		}
		if strings.Contains(key, "*") && matchWildcard(key, xModel) {
			score := xstring.ScoreWildcardPattern(key, xModel)
			if !found || xstring.BetterWildcardPattern(key, score, bestPattern, bestScore) {
				bestPattern = key
				bestScore = score
				found = true
			}
		}
	}
	return mapper[bestPattern], found
}

func wildcardProbe(pattern string) string {
	var builder strings.Builder
	for _, char := range pattern {
		if char == '*' {
			builder.WriteByte('x')
			continue
		}
		builder.WriteRune(char)
	}
	if builder.Len() == 0 {
		return "x"
	}
	return builder.String()
}

type wildcardProbeResult struct {
	value string
	ok    bool
}

func wildcardIntersectionProbe(a, b string) (string, bool) {
	memo := make(map[[2]int]wildcardProbeResult)

	var solve func(int, int) (string, bool)
	solve = func(i, j int) (string, bool) {
		state := [2]int{i, j}
		if result, ok := memo[state]; ok {
			return result.value, result.ok
		}

		save := func(value string, ok bool) (string, bool) {
			memo[state] = wildcardProbeResult{value: value, ok: ok}
			return value, ok
		}

		if i == len(a) && j == len(b) {
			return save("", true)
		}

		if i < len(a) && a[i] == '*' {
			if suffix, ok := solve(i+1, j); ok {
				return save(suffix, true)
			}
			if j < len(b) {
				if b[j] == '*' {
					if suffix, ok := solve(i, j+1); ok {
						return save(suffix, true)
					}
					if suffix, ok := solve(i+1, j+1); ok {
						return save(suffix, true)
					}
				} else if suffix, ok := solve(i, j+1); ok {
					return save(string(b[j])+suffix, true)
				}
			}
			return save("", false)
		}

		if j < len(b) && b[j] == '*' {
			if suffix, ok := solve(i, j+1); ok {
				return save(suffix, true)
			}
			if i < len(a) {
				if suffix, ok := solve(i+1, j); ok {
					return save(string(a[i])+suffix, true)
				}
			}
			return save("", false)
		}

		if i < len(a) && j < len(b) && a[i] == b[j] {
			if suffix, ok := solve(i+1, j+1); ok {
				return save(string(a[i])+suffix, true)
			}
		}

		return save("", false)
	}

	probe, ok := solve(0, 0)
	if !ok {
		return "", false
	}
	if probe == "" {
		probe = wildcardProbe(a)
		if !matchWildcard(b, probe) {
			probe = wildcardProbe(b)
		}
	}
	if !matchWildcard(a, probe) || !matchWildcard(b, probe) {
		return "", false
	}
	return probe, true
}

func resetResources(allowResources map[string]struct{}) {
	if len(allowResources) > 0 {
		toKeep := make(map[string]struct{})

		for path := range allowResources {
			shouldKeep := true

			for otherPath := range allowResources {
				if path != otherPath && strings.HasPrefix(otherPath, path) {
					shouldKeep = true
					break
				}

				if path != otherPath && strings.HasPrefix(path, otherPath) {
					shouldKeep = false
					break
				}
			}

			if shouldKeep {
				toKeep[path] = struct{}{}
			}
		}

		for k := range allowResources {
			delete(allowResources, k)
		}

		for k := range toKeep {
			allowResources[k] = struct{}{}
		}
	}
}

// --- Owner 版本，使用按 OID 的模型存在性判断 ---

func resetLevelMapperFor(oid uint, levelMapper map[string]int, levels models.LevelSet) {
	MuM.Lock()
	defer MuM.Unlock()

	var keysToDelete []string
	for key, value := range levelMapper {
		shouldDelete := false
		if !strings.Contains(key, "*") {
			hasSameLevelWildcard := false
			hasConflictWildcard := false

			for pattern, patternLevel := range levelMapper {
				if pattern == key || !strings.Contains(pattern, "*") {
					continue
				}
				if matchWildcard(pattern, key) {
					if patternLevel == value {
						hasSameLevelWildcard = true
					} else {
						hasConflictWildcard = true
						break
					}
				}
			}

			if hasSameLevelWildcard && !hasConflictWildcard {
				shouldDelete = true
			}

			if !modelExistsFor(oid, key) {
				shouldDelete = true
			}
		}
		if len(levels) > 0 {
			if _, ok := levels[value]; !ok {
				shouldDelete = true
			}
		}
		if shouldDelete {
			keysToDelete = append(keysToDelete, key)
		}
	}
	for _, key := range keysToDelete {
		delete(levelMapper, key)
	}
}

func resetModelMapperFor(oid uint, mapper map[string]string) {
	MuM.Lock()
	defer MuM.Unlock()

	ownerMapper := conf.ModelMapper
	if conf.OwnerConfigs != nil {
		if config := conf.OwnerConfigs.GetOrLoadConfig(oid); config != nil && len(config.ModelMapper) > 0 {
			ownerMapper = config.ModelMapper
		}
	}

	var keysToDelete []string
	for key, value := range mapper {
		shouldDelete := false

		if strings.Contains(key, " ") || strings.HasPrefix(key, "ft:") {
			shouldDelete = true
		} else if strings.Contains(key, "*") {
			for k, v := range mapper {
				if key != k && matchWildcard(key, k) && v == value {
					keysToDelete = append(keysToDelete, k)
				}
			}
			for sysKey, sysValue := range ownerMapper {
				if sysKey == key && sysValue == value {
					shouldDelete = !modelMapperEntryShieldsUserFallback(mapper, key, value)
					break
				}
			}
		} else {
			if key == value {
				shouldDelete = true
				for sysKey, sysValue := range ownerMapper {
					if ((strings.Contains(sysKey, "*") && matchWildcard(sysKey, key)) || sysKey == key) && sysValue != value {
						shouldDelete = false
						break
					}
				}
			} else {
				for sysKey, sysValue := range ownerMapper {
					if ((strings.Contains(sysKey, "*") && matchWildcard(sysKey, key)) || sysKey == key) && sysValue == value {
						shouldDelete = !modelMapperEntryShieldsUserFallback(mapper, key, value)
						break
					}
				}
			}
		}

		if !modelExistsFor(oid, value) {
			shouldDelete = true
		}

		if shouldDelete {
			keysToDelete = append(keysToDelete, key)
		}
	}

	for _, key := range keysToDelete {
		delete(mapper, key)
	}
}

func tidyModelMapperFor(oid uint, mapper map[string]string) {
	MuM.Lock()
	defer MuM.Unlock()

	var keysToDelete []string
	for key, value := range mapper {
		if strings.Contains(key, " ") || !modelExistsFor(oid, value) {
			keysToDelete = append(keysToDelete, key)
		}
	}

	for _, key := range keysToDelete {
		delete(mapper, key)
	}
}

func tidyLevelMapperFor(oid uint, mapper map[string]int) {
	MuM.Lock()
	defer MuM.Unlock()

	var keysToDelete []string
	for key := range mapper {
		if !strings.Contains(key, "*") && !modelExistsFor(oid, key) {
			keysToDelete = append(keysToDelete, key)
		}
	}

	for _, key := range keysToDelete {
		delete(mapper, key)
	}
}

// cidrContains 检查 child CIDR 是否完全在 parent CIDR 内
func cidrContains(parent, child *net.IPNet) bool {
	parentMaskSize, _ := parent.Mask.Size()
	childMaskSize, _ := child.Mask.Size()

	// 子网掩码必须大于等于父网掩码（范围更小）
	if childMaskSize < parentMaskSize {
		return false
	}

	// 检查子网的网络地址是否在父网内
	return parent.Contains(child.IP)
}

// intersectAllowIPs 返回子账号 IP 集合与父账号 IP 集合的交集
func intersectAllowIPs(childIPs, parentIPs models.AllowSet) models.AllowSet {
	if len(parentIPs) == 0 {
		return childIPs
	}
	if _, denyAll := childIPs["127.0.0.1"]; denyAll && len(childIPs) == 1 {
		return maps.Clone(childIPs)
	}

	result := make(models.AllowSet)

	for addr := range childIPs {
		if ipAllowedBy(parentIPs, addr) {
			result[addr] = struct{}{}
		}
	}

	if len(result) == 0 {
		return maps.Clone(parentIPs)
	}

	return result
}

func ipAllowedBy(parentIPs models.AllowSet, addr string) bool {
	if len(parentIPs) == 0 {
		return true
	}
	if _, ok := parentIPs[addr]; ok {
		return true
	}

	if strings.Contains(addr, "/") {
		_, childNet, err := net.ParseCIDR(addr)
		if err != nil {
			return false
		}
		for parentAddr := range parentIPs {
			if _, parentNet, err := net.ParseCIDR(parentAddr); err == nil && cidrContains(parentNet, childNet) {
				return true
			}
		}
		return false
	}

	ip := net.ParseIP(addr)
	if ip == nil {
		return false
	}
	for parentAddr := range parentIPs {
		if _, parentNet, err := net.ParseCIDR(parentAddr); err == nil && parentNet.Contains(ip) {
			return true
		}
	}
	return false
}

// intersectAllowModels 返回子账号模型集合与父账号模型集合的交集
func intersectAllowModels(childModels, parentModels models.AllowSet) models.AllowSet {
	if len(parentModels) == 0 {
		return childModels
	}
	if _, denyAll := childModels["None"]; denyAll && len(childModels) == 1 {
		return maps.Clone(childModels)
	}

	result := make(models.AllowSet)

	for model := range childModels {
		if model == "None" {
			continue
		}
		if modelAllowedBy(parentModels, model) {
			result[model] = struct{}{}
		}
	}

	if len(result) == 0 {
		return maps.Clone(parentModels)
	}

	return result
}

func modelAllowedBy(parentModels models.AllowSet, model string) bool {
	if len(parentModels) == 0 {
		return true
	}
	if _, ok := parentModels[model]; ok {
		return true
	}

	var parentWildcards []string
	for parentModel := range parentModels {
		if strings.Contains(parentModel, "*") {
			parentWildcards = append(parentWildcards, parentModel)
		}
	}

	for _, pattern := range parentWildcards {
		if matchWildcard(pattern, model) {
			return true
		}
	}

	if strings.Contains(model, "*") {
		_, hasWildcard := parentModels["*"]
		return hasWildcard
	}
	return false
}

// intersectResources returns the target resource set constrained by the operator set.
func intersectResources(childResources, parentResources models.AllowSet) models.AllowSet {
	if len(parentResources) == 0 {
		return childResources
	}
	if _, denyAll := childResources["None"]; denyAll && len(childResources) == 1 {
		return maps.Clone(childResources)
	}

	result := make(models.AllowSet)
	for resource := range childResources {
		if resource == "None" {
			continue
		}
		if resourcesAcl(parentResources, resource, nil, 0) {
			result[resource] = struct{}{}
		}
	}

	if len(result) == 0 {
		return maps.Clone(parentResources)
	}
	return result
}

func resourceAllowedBy(parentResources models.AllowSet, resource string) bool {
	return len(parentResources) == 0 || resourcesAcl(parentResources, resource, nil, 0)
}

// intersectAllowLevels 返回子账号级别集合与父账号级别集合的交集
func intersectAllowLevels(childLevels, parentLevels models.LevelSet, userLevel int) models.LevelSet {
	if len(parentLevels) == 0 {
		return childLevels
	}

	result := make(models.LevelSet)

	for level := range childLevels {
		if _, ok := parentLevels[level]; ok {
			result[level] = struct{}{}
		}
	}

	if _, ok := parentLevels[userLevel]; ok {
		result[userLevel] = struct{}{}
	}

	if len(result) == 0 {
		result = maps.Clone(parentLevels)
		result[userLevel] = struct{}{}
	}

	return result
}

func constrainAllowLevels(childLevels, parentLevels models.LevelSet, userLevel int) models.LevelSet {
	if len(parentLevels) == 0 {
		return childLevels
	}

	result := make(models.LevelSet)
	for level := range childLevels {
		if _, ok := parentLevels[level]; ok || level == userLevel {
			result[level] = struct{}{}
		}
	}
	if len(result) == 0 {
		result[userLevel] = struct{}{}
	}
	return result
}

func inheritModelLimits(childLimits, parentLimits models.ModelLimits) models.ModelLimits {
	if len(parentLimits) == 0 {
		return childLimits
	}
	if childLimits == nil {
		childLimits = make(models.ModelLimits)
	}

	for model, parentLimit := range parentLimits {
		if limit, exists := childLimits[model]; exists {
			limit.RPM = min(limit.RPM, parentLimit.RPM)
			limit.RPH = min(limit.RPH, parentLimit.RPH)
			limit.RPD = min(limit.RPD, parentLimit.RPD)
			limit.TPM = min(limit.TPM, parentLimit.TPM)
			limit.TPH = min(limit.TPH, parentLimit.TPH)
			limit.TPD = min(limit.TPD, parentLimit.TPD)
			childLimits[model] = limit
		} else {
			childLimits[model] = parentLimit
		}
	}

	return childLimits
}

func delInvalidUser(secretKey string, p *ProxyHandler) {
	partial := invalidUserKey(secretKey)
	if partial == "" {
		return
	}
	if p != nil && p.local != nil {
		p.local.DelKeys(invalidUserLocalCacheKey(partial))
	}
	if !conf.SingleMode {
		conf.Redis.DelKeys(invalidUserRedisCacheKey(partial))
	}
}

func addInvalidUser(secretKey string, p *ProxyHandler) {
	partial := invalidUserKey(secretKey)
	if partial == "" {
		return
	}
	if p != nil && p.local != nil {
		p.local.Set(invalidUserLocalCacheKey(partial), 1, authNegativeCacheLocalTTL())
	}
	if ttl := authNegativeCacheRedisTTL(); ttl > 0 {
		conf.Redis.Set(invalidUserRedisCacheKey(partial), "1", ttl)
	}
	conf.Redis.DelKeys(fmt.Sprintf("id:%s", partial))
	if p != nil {
		p.keyToIDCache.Delete(secretKey)
	}
}

// Use the per-user lock, as rotation and configuration refresh can
// replace all fields of a live user. This lookup does not refresh userTime.
func cachedUserKeys(userID uint, p *ProxyHandler) (partial, encryptionKey string, found bool) {
	mu := p.getUserLock(userID)
	mu.RLock()
	defer mu.RUnlock()
	if value, ok := p.userCache.Load(userID); ok {
		if user, ok := value.(*models.User); ok {
			return user.PartialKey, user.EncryptionKey, true
		}
	}
	return "", "", false
}

// Caller holds both locks. The flag travels with in-flight usage records,
// so producers never have to wait on a full queue while holding a user lock.
func (p *ProxyHandler) forgetDeletedUserLocked(id uint) {
	mu := p.getUserLock(id)
	mu.deleted.Store(true)
	mu.pending = nil
	p.userTime.Delete(id)
	p.userCache.Delete(id)
}

func cleanupDeletedUser(user *models.User, p *ProxyHandler) {
	if user == nil {
		return
	}

	delInvalidUser(user.PartialKey, p)
	p.forgetDeletedUserLocked(user.ID)

	if err := conf.Redis.DeleteUserArtifacts(user); err != nil {
		log.Printf("failed to purge Redis user data for %d: %v", user.ID, err)
	}
	p.purgeUserFiles(user)

	emailKeys := []string{
		fmt.Sprintf("email:%d", user.ID),
		fmt.Sprintf("email:expiry:%d", user.ID),
	}

	if user.Email != "" {
		emailKeys = append(emailKeys, fmt.Sprintf("email:%s", user.Email))
	}
	if user.BillingEmail != "" {
		emailKeys = append(emailKeys, fmt.Sprintf("email:%s", user.BillingEmail))
	}
	if user.Name != "" {
		emailKeys = append(emailKeys, fmt.Sprintf("email:%s", user.Name))
	}
	if user.PartialKey != "" {
		emailKeys = append(emailKeys, fmt.Sprintf("email:%s", user.PartialKey))
	}

	unique := make(map[string]struct{}, len(emailKeys))
	pruned := make([]string, 0, len(emailKeys))
	for _, key := range emailKeys {
		if key == "" {
			continue
		}
		if _, seen := unique[key]; seen {
			continue
		}
		unique[key] = struct{}{}
		pruned = append(pruned, key)
	}

	if len(pruned) == 0 {
		return
	}

	if err := conf.Redis.DelKeys(pruned...); err != nil {
		log.Printf("failed to delete Redis email markers for %d: %v", user.ID, err)
	}
}

func (p *ProxyHandler) EnsureRootFunding() {
	const (
		rootTopUpThreshold = 100000000.0
		rootTargetBalance  = 100000000000000000000.0
	)

	root, err := p.loadFreshRootUser()
	if err != nil || root == nil {
		log.Printf("ensureRootFunding: failed to load root user: %v", err)
		return
	}

	mu := p.getUserLock(root.ID)
	mu.lockForChange()
	if live, ok := getUserFromCacheByID(root.ID, p); ok {
		root = cloneUserState(live)
	}
	balance := models.CalculateBalance(root.CreditBalance)
	if balance >= rootTopUpThreshold {
		mu.unlockForChange()
		return
	}

	remaining := rootTargetBalance - balance
	if remaining <= 0 {
		mu.unlockForChange()
		return
	}

	reference := fmt.Sprintf("System auto top-up [%s]", time.Now().Format(conf.TimeFormat))
	root.CreditBalance = models.CreditBalance{
		{
			Amount:    rootTargetBalance,
			Balance:   rootTargetBalance,
			Reference: reference,
			GrantedAt: time.Now(),
			ExpiresAt: time.Now().AddDate(3600, 0, 0),
		},
	}

	root.CreditGranted = remaining
	root.ChargeAmount += remaining
	root.Status = true
	root.Suspended = false

	if err := p.user.UpdateUser(root); err != nil {
		mu.unlockForChange()
		log.Printf("ensureRootFunding: failed to update root user: %v", err)
		return
	}

	if err := p.saveUserLocked(root); err != nil {
		log.Printf("ensureRootFunding: failed to update Redis cache: %v", err)
	}

	id := root.ID
	publishCommittedUserLocked(p, root)
	mu.unlockForChange()
	HandleUserChange(id, p)
}

func (p *ProxyHandler) loadFreshRootUser() (*models.User, error) {
	root, err := p.user.GetByName("root")
	if err != nil || root == nil {
		return nil, err
	}

	// Resolve root identity from DB, then prefer the freshest runtime view from
	// cache/Redis because usage updates can be ahead of the persisted DB row.
	if cachedRoot, found := getUserByID(root.ID, p); found && cachedRoot != nil {
		return cachedRoot, nil
	}

	return root, nil
}

func addInvalidUserByID(userID uint, p *ProxyHandler) {
	var secretKeys []string
	p.keyToIDCache.Range(func(k, v interface{}) bool {
		if credential, ok := v.(cachedCredential); ok && credential.id == userID {
			if key, ok := k.(string); ok {
				secretKeys = append(secretKeys, key)
			}
		}
		return true
	})

	for _, secretKey := range secretKeys {
		addInvalidUser(secretKey, p)
	}
	partial, _, _ := cachedUserKeys(userID, p)
	if partial == "" {
		if user, err := conf.Redis.GetUserByID(userID); err == nil && user != nil {
			partial = user.PartialKey
		}
	}
	if partial != "" {
		addInvalidUser(partial, p)
	}

	mu := p.getUserLock(userID)
	mu.Lock()
	p.forgetDeletedUserLocked(userID)
	mu.Unlock()
	p.usage.DeleteUser(userID)
}

// Rotation re-encrypts the account key even if the new credential has the
// same suffix. Retain that immutable string with the ID at authentication.
type cachedCredential struct {
	id            uint
	encryptionKey string
}

func (p *ProxyHandler) rememberUserKey(secretKey string, user *models.User) {
	p.keyToIDCache.Store(secretKey, cachedCredential{user.ID, user.EncryptionKey})
}

func (c cachedCredential) matches(secretKey, partial, encryptionKey string) bool {
	return c.encryptionKey == encryptionKey && (partial == "" || partial == invalidUserKey(secretKey))
}

// Credential validation and the snapshot must see the same live state.
func getUserFromCache(secretKey string, p *ProxyHandler) (*models.User, bool) {
	value, ok := p.keyToIDCache.Load(secretKey)
	if !ok {
		return nil, false
	}
	credential := value.(cachedCredential)
	mu := p.getUserLock(credential.id)
	mu.RLock()
	defer mu.RUnlock()
	user, found := getUserFromCacheByID(credential.id, p)
	if !found || !credential.matches(secretKey, user.PartialKey, user.EncryptionKey) {
		p.keyToIDCache.CompareAndDelete(secretKey, value)
		return nil, false
	}
	return cloneUserState(user), true
}

func getUserByKeyErr(secretKey string, p *ProxyHandler) (*models.User, error) {
	if user, found := getUserFromCache(secretKey, p); found {
		return user, nil
	}

	// Coalesce only the cold work, keyed by the entire credential. Every
	// caller still checks the published key and gets its own detached maps.
	_, err, _ := p.userKeyLoads.Do(secretKey, func() (any, error) {
		if _, found := getUserFromCache(secretKey, p); found {
			return nil, nil
		}
		return nil, loadUserByKey(secretKey, p)
	})
	if err != nil {
		return nil, err
	}
	if user, found := getUserFromCache(secretKey, p); found {
		return user, nil
	}
	return nil, repo.ErrUserNotFound
}

func loadUserByKey(secretKey string, p *ProxyHandler) error {
	user, redisErr := conf.Redis.GetUserByKey(secretKey)
	if redisErr != nil {
		// A stale local negative marker must not shadow a valid key on
		// another node. Transient database errors never poison the cache.
		if (conf.SingleMode && isInvalidUserFromCache(secretKey, p)) || isInvalidUserFromRedis(secretKey, p) {
			return repo.ErrUserNotFound
		}
		var err error
		user, err = p.user.GetUserByKey(secretKey)
		if err != nil {
			if errors.Is(err, repo.ErrUserNotFound) {
				addInvalidUser(secretKey, p)
			}
			if !shouldRecordInvalidAuth(err) && errors.Is(redisErr, repo.ErrSecretKeyMismatch) {
				return repo.ErrSecretKeyMismatch
			}
			return err
		}
		if _, cached := getUserFromCacheByID(user.ID, p); !cached {
			if redisUser, err := conf.Redis.GetUserByID(user.ID); err == nil {
				mergeUsageFromRedis(user, redisUser)
			}
		}
	}

	normalizeMutableUser(user)
	id := user.ID
	mu := p.getUserLock(id)
	mu.persist.Lock()
	defer mu.persist.Unlock()
	mu.Lock()
	if mu.deleted.Load() {
		mu.Unlock()
		return repo.ErrUserNotFound
	}
	live, published := publishMutableUser(id, user, p)
	if !published && !conf.SingleMode && user.UpdatedAt.After(live.UpdatedAt) {
		// Another node may have published a new configuration. Keep any
		// usage which advanced locally while the shared store was read.
		mergeUsageFromRedis(user, live)
		*live = *user
	}
	// In single-node mode a lookup by ID may already have populated the
	// authoritative live user. Never reset its routing caches or rotated key.
	if (live.PartialKey != "" && live.PartialKey != invalidUserKey(secretKey)) || live.EncryptionKey != user.EncryptionKey {
		mu.Unlock()
		return repo.ErrSecretKeyMismatch
	}
	p.rememberUserKey(secretKey, live)
	var snapshot *models.User
	// A missing credential index does not mean a live account is missing.
	// Keep its pending charges for the shared usage writer.
	if redisErr != nil && (published || conf.SingleMode) {
		snapshot = cloneUserState(live)
	}
	mu.Unlock()
	if snapshot != nil {
		_ = cacheLoadedUser(snapshot)
	}
	delInvalidUser(secretKey, p)
	return nil
}

func getUserByKey(secretKey string, p *ProxyHandler) (*models.User, bool) {
	user, err := getUserByKeyErr(secretKey, p)
	if err != nil {
		return nil, false
	}
	return user, user != nil
}

func getUserFromCacheByID(userID uint, p *ProxyHandler) (*models.User, bool) {
	value, ok := p.userCache.Load(userID)
	if !ok {
		return nil, false
	}
	user, ok := value.(*models.User)
	if ok && conf.SingleMode {
		// Only single-node cache maintenance uses this timestamp, with a
		// 150-minute cutoff. Avoid allocating and rewriting it on every hit.
		last, _ := p.userTime.Load(userID)
		if at, valid := last.(time.Time); !valid || time.Since(at) >= time.Second {
			p.userTime.Store(userID, time.Now())
		}
	}
	return user, ok
}

// 通过 ID 获取用户的完整流程
func getUserByID(userID uint, p *ProxyHandler) (*models.User, bool) {
	user, found := getMutableUserByID(userID, p)
	if !found || user == nil {
		return nil, false
	}

	mu := p.getUserLock(userID)
	mu.RLock()
	defer mu.RUnlock()
	if mu.deleted.Load() {
		return nil, false
	}
	return cloneUserState(user), true
}

// getMutableUserByID 获取可变的内部用户对象，仅用于需要写共享运行时状态的场景
func getMutableUserByID(userID uint, p *ProxyHandler) (*models.User, bool) {
	if user, found := getUserFromCacheByID(userID, p); found {
		return user, true
	}

	return loadMutableUserByIDCold(userID, p, mutableUserLoadSource{
		getFromRedis: conf.Redis.GetUserByID,
		getFromDB:    p.user.Get,
		updateRedis:  cacheLoadedUser,
	})
}

// A peer may already have settled usage while this gateway read SQL.
func cacheLoadedUser(user *models.User) error {
	if conf.SingleMode {
		return conf.Redis.UpdateUser(user)
	}
	_, err := conf.Redis.UpdateUserIfUnchanged(user, "")
	return err
}

// mutableUserLoadSource keeps the cold-load orchestration testable without
// installing process-wide Redis or database hooks.
type mutableUserLoadSource struct {
	getFromRedis func(uint) (*models.User, error)
	getFromDB    func(uint) (*models.User, error)
	updateRedis  func(*models.User) error
	beforeFlight func() // test-only synchronization point after the fast-path miss
}

func loadMutableUserByIDCold(userID uint, p *ProxyHandler, source mutableUserLoadSource) (*models.User, bool) {
	if source.beforeFlight != nil {
		source.beforeFlight()
	}

	value, _, _ := p.mutableUserLoads.Do(strconv.FormatUint(uint64(userID), 10), func() (interface{}, error) {
		mu := p.getUserLock(userID)
		mu.persist.Lock()
		defer mu.persist.Unlock()
		if mu.deleted.Load() {
			return nil, nil
		}
		// A previous flight may have published the user after the caller's fast
		// cache check but before this flight started.
		if user, found := getUserFromCacheByID(userID, p); found {
			return user, nil
		}

		if source.getFromRedis != nil {
			if user, err := source.getFromRedis(userID); err == nil && user != nil {
				normalizeMutableUser(user)
				live, _ := publishMutableUser(userID, user, p)
				return live, nil
			}
		}

		if source.getFromDB == nil {
			return nil, nil
		}
		dbUser, err := source.getFromDB(userID)
		if err != nil || dbUser == nil {
			return nil, nil
		}

		normalizeMutableUser(dbUser)
		// Copy all map/slice state before publishing dbUser. Once published,
		// request paths may mutate the live object while Redis marshals this
		// detached snapshot.
		redisSnapshot := cloneUserState(dbUser)
		live, published := publishMutableUser(userID, dbUser, p)
		if published && source.updateRedis != nil {
			_ = source.updateRedis(redisSnapshot)
		}
		return live, nil
	})

	user, ok := value.(*models.User)
	return user, ok && user != nil
}

func normalizeMutableUser(user *models.User) {
	if user.OID == 0 {
		user.OID = user.ID
	}
	user.VirtualLevel = user.Level
}

func publishMutableUser(cacheKey uint, candidate *models.User, p *ProxyHandler) (*models.User, bool) {
	actual, loaded := p.userCache.LoadOrStore(cacheKey, candidate)
	if !loaded {
		return candidate, true
	}

	if live, ok := actual.(*models.User); ok && live != nil {
		return live, false
	}

	// userCache is internal and should only contain *models.User values. Recover
	// defensively if a malformed entry was installed by older code.
	p.userCache.Store(cacheKey, candidate)
	return candidate, true
}

// Use the lookup ID to lock before reading any field. A configuration
// refresh can replace the whole struct, including the ID, in place.
func snapshotUserState(p *ProxyHandler, id uint, user *models.User) *models.User {
	userMu := p.getUserLock(id)
	userMu.RLock()
	cloned := cloneUserState(user)
	userMu.RUnlock()
	return cloned
}

// The caller owns a detached snapshot. Keep self-only fields (DNA and
// invoice details) and the owner-only status flag at the respective endpoints.
func (p *ProxyHandler) userInfo(user *models.User, includeUsage bool) UserInfo {
	info := UserInfo{
		Object:        "user_info",
		ID:            user.ID,
		Name:          user.Name,
		Level:         user.Level,
		Tier:          user.Tier,
		Role:          user.Role,
		Factor:        user.Factor,
		CreditUsed:    user.CreditUsed,
		CreditBalance: user.CreditBalance,
		HardLimit:     user.HardLimit,
		DailyLimit:    user.DailyLimit,
		SoftLimit:     user.SoftLimit,
		UserLimit:     user.UserLimit,
		RPM:           user.RPM,
		RPH:           user.RPH,
		RPD:           user.RPD,
		TPM:           user.TPM,
		TPH:           user.TPH,
		TPD:           user.TPD,
		UserN:         user.UserN,
		Requests:      user.Requests,
		Resources:     user.Resources,
		AllowIPs:      user.AllowIPs,
		AllowModels:   user.AllowModels,
		AllowLevels:   user.AllowLevels,
		ModelLimits:   user.ModelLimits,
		ModelMapper:   user.ModelMapper,
		LevelMapper:   user.LevelMapper,
		BillingEmail:  user.BillingEmail,
		Email:         user.Email,
		Alias:         user.Alias,
		QRCode:        user.QRCode,
		SupportQRCode: resolveSupportQRCode(user),
		Suspended:     user.Suspended,
		CreatedAt:     user.CreatedAt,
		Balance:       models.CalculateBalance(user.CreditBalance),
	}

	if includeUsage {
		date, month := p.currentUsagePeriod()
		info.DailyUsage, info.MonthlyUsage = p.usage.GetUserReportUsage(conf.Redis, user.ID, date, month)
	}
	return info
}

// The routing editor passes a detached copy of the current account.
func setUserModelLimits(user *models.User, modelLimits interface{}) {
	switch v := modelLimits.(type) {
	case models.ModelLimits:
		user.ModelLimits = make(models.ModelLimits, len(v))
		for model, limit := range v {
			user.ModelLimits[model] = limit
		}
	case string:
		tokens := xstring.SplitString(v, xstring.Delimiters1)
		for _, token := range tokens {
			token = strings.TrimSpace(token)
			if token == "" {
				continue
			}

			if token == "*" || token == "=" {
				user.ModelLimits = make(models.ModelLimits)
				continue
			}

			if strings.HasPrefix(token, "-") {
				model := strings.TrimSpace(strings.TrimPrefix(token, "-"))
				if model == "" {
					continue
				}
				delete(user.ModelLimits, model)
			}
		}
	case map[string]interface{}:
		if user.ModelLimits == nil {
			user.ModelLimits = make(models.ModelLimits)
		}
		for model, limits := range v {
			if limitsMap, ok := limits.(map[string]interface{}); ok {
				limit := conf.ModelLimits[model]
				if _, exists := conf.ModelLimits[model]; !exists {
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

				user.ModelLimits[model] = limit
			}
		}
	}
}

func setUserModelMapper(user *models.User, mapper string) bool {
	if user.ModelMapper == nil {
		user.ModelMapper = make(models.ModelMapper)
	}
	resetModelMapperFor(user.OID, user.ModelMapper)
	if !applyModelMapper(user.ModelMapper, mapper) {
		return false
	}
	tidyModelMapperFor(user.OID, user.ModelMapper)
	return true
}

func (p *ProxyHandler) setUserLevelMapper(user *models.User, mapper string) bool {
	// Gear > 0 reads OwnerConfig.LevelMapper directly.
	if user.Gear > 0 {
		return false
	}
	if user.LevelMapper == nil {
		user.LevelMapper = make(models.LevelMapper)
	}
	levels := p.getOwnerLevelsSnapshot(user.OID)
	resetLevelMapperFor(user.OID, user.LevelMapper, levels)
	if !applyLevelMapper(user.LevelMapper, mapper, levels) {
		return false
	}
	tidyLevelMapperFor(user.OID, user.LevelMapper)
	return true
}

func (p *ProxyHandler) getUserLock(userID uint) *userLock {
	if lock, ok := p.userLock.Load(userID); ok {
		return lock.(*userLock)
	}
	lock, _ := p.userLock.LoadOrStore(userID, &userLock{})
	return lock.(*userLock)
}

func (p *ProxyHandler) getOwnerLevelsSnapshot(oid uint) models.LevelSet {
	p.ownerDataMu.RLock()
	levels := maps.Clone(p.ownerLevels[oid])
	p.ownerDataMu.RUnlock()
	if levels == nil {
		return make(models.LevelSet)
	}
	return levels
}

func (p *ProxyHandler) getOwnerKeyTimersSnapshot(oid uint) map[uint]*time.Timer {
	if oid == 0 {
		return nil
	}

	p.timersMu.RLock()
	keyTimers, ok := p.timers["key"]
	if !ok || len(keyTimers) == 0 {
		p.timersMu.RUnlock()
		return nil
	}
	timersSnapshot := make(map[uint]*time.Timer, len(keyTimers))
	for id, timer := range keyTimers {
		timersSnapshot[id] = timer
	}
	p.timersMu.RUnlock()

	timers := make(map[uint]*time.Timer)
	for id, timer := range timersSnapshot {
		if p.local.Get(keyOwnerLocalKey(id)) == int64(oid) {
			timers[id] = timer
		}
	}

	if len(timers) == 0 {
		return nil
	}
	return timers
}

func (p *ProxyHandler) cancelTimer(group string, id uint) {
	p.timersMu.Lock()
	defer p.timersMu.Unlock()
	if timersGroup, ok := p.timers[group]; ok {
		if timer, ok := timersGroup[id]; ok {
			timer.Stop()
			delete(timersGroup, id)
			if len(timersGroup) == 0 {
				delete(p.timers, group)
			}
		}
	}
}

func (p *ProxyHandler) deductUserCredit(user *models.User, amount float64) {
	p.deductUserCreditWithFunding(user, amount, models.FundingSourceAuto, false)
}

func (p *ProxyHandler) deductUserCreditWithFunding(user *models.User, amount float64, funding models.FundingSource, trackBusinessQuota bool) {
	if !conf.UserFilter || amount <= 0 || user == nil {
		return
	}

	now := time.Now()
	date := now.Format(conf.DateFormat)
	month := now.Format(conf.MonthFormat)
	p.addDailyUsageForDate(date, amount)
	p.triggerDailyUsageBaseline(date)

	userMu := p.getUserLock(user.ID)
	if liveUser, found := getMutableUserByID(user.ID, p); found && liveUser != nil {
		userMu.Lock()
		if userMu.deleted.Load() {
			userMu.Unlock()
			return
		}
		userMu.recordCharge(amount, funding)
		liveUser.CreditUsed += amount
		liveUser.CreditBalance = models.UpdateBalanceByFunding(liveUser.CreditBalance, -amount, "Deduction", funding)
		if user != liveUser {
			user.CreditUsed = liveUser.CreditUsed
			user.CreditBalance = append(models.CreditBalance(nil), liveUser.CreditBalance...)
		}
		userMu.Unlock()
	}

	p.usage.Updates <- repo.UpdateUsage{
		UserDeleted:        &userMu.deleted,
		UserID:             user.ID,
		Requests:           1,
		Prompt:             0,
		Completion:         0,
		Reasoning:          0,
		CreditUsed:         amount,
		TrackBusinessQuota: trackBusinessQuota,
		Month:              month,
		Date:               date,
		Model:              "XAPI",
		Find:               0,
		PageN:              0,
		QueryN:             0,
		ImageN:             0,
		ImageCost:          0,
	}
}

func getAuthHeader(r *http.Request) (string, bool) {
	authHeader := r.Header.Get("Authorization")
	if i := strings.Index(authHeader, " "); i != -1 {
		return authHeader[i+1:], true
	}
	return authHeader, authHeader != ""
}

// findOptimalFor 支持 Owner 级别的模型模糊匹配
func findOptimalFor(oid uint, xModel string) (string, bool) {
	// 1. 首先检查是否在 Owner 的有效定价中（精确匹配）
	if modelExistsFor(oid, xModel) {
		return xModel, true
	}

	alias := xstring.NamespaceModelAlias(xModel)

	// 2. 特殊模式直接返回
	switch {
	case strings.HasPrefix(xModel, "ft:"),
		strings.HasPrefix(xModel, "thread"),
		func() bool { _, err := strconv.Atoi(xModel); return err == nil }():
		return xModel, true
	}

	// 3. 对 namespace/model 形式的输入，优先尝试其稳定尾部别名的精确命中。
	// 例如 xairouter/gpt-5.4-mini 应优先落到 gpt-5.4-mini，而不是进入通用模糊匹配。
	if alias != "" && modelExistsFor(oid, alias) {
		return alias, true
	}

	// 4. 在系统模型 + Owner 自定义模型里按家族、版本与变体的结构找最接近的一个，
	// 例如 gpt-image-2.5-flare 落到 gpt-image-2.6-flare（见 xstring.ModelMatcher）
	return getEffectivePricing(oid).modelMatcher().Match(xModel)
}

func parseDate(date string) (time.Time, bool) {
	t, err := time.Parse(conf.DateFormat, date)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func getFirst(query url.Values, keys []string, defaultValue string) string {
	for _, key := range keys {
		if v := query.Get(key); v != "" {
			return v
		}
	}
	return defaultValue
}

// newUsageAnalysis reports usage as percentages of a total, rounded to two
// decimals. A total of zero has no shares, and dividing by it would give a NaN
// that cannot be encoded as JSON.
func newUsageAnalysis(requests, totalRequests int, cost, totalCost float64) UsageAnalysis {
	share := func(part, total float64) float64 {
		if total <= 0 {
			return 0
		}
		return math.Round(part/total*10000) / 100
	}
	return UsageAnalysis{
		RequestPercentage: share(float64(requests), float64(totalRequests)),
		CostPercentage:    share(cost, totalCost),
	}
}

func transformUsageData(input map[string]*repo.UserStats) UsageData {
	var usageSummary map[string]*ModelUsage
	var dailyCosts []DailyCost
	var totalPrompt float64
	var totalCompletion float64
	var totalReasoning float64
	var totalFind float64
	var totalPageN float64
	var totalQueryN float64
	var totalImageN float64
	var totalSizeHigh float64
	var totalSizeMedium float64
	var totalSizeLow float64
	var totalCreditUsed float64
	var totalRequests int

	totalCachedDetails := make(map[string]float64)
	totalPromptDetails := make(map[string]float64)
	totalCompletionDetails := make(map[string]float64)

	usageSummary = make(map[string]*ModelUsage)

	dailyStatsMap := make(map[string]struct {
		items                  []LineItem
		totalPrompt            float64
		totalCompletion        float64
		totalReasoning         float64
		totalFind              float64
		totalPageN             float64
		totalQueryN            float64
		totalImageN            float64
		totalSizeHigh          float64
		totalSizeMedium        float64
		totalSizeLow           float64
		totalCreditUsed        float64
		totalRequests          int
		totalCachedDetails     map[string]float64
		totalPromptDetails     map[string]float64
		totalCompletionDetails map[string]float64
	})

	for date, data := range input {
		dailyStats := dailyStatsMap[date]

		// 初始化 map
		if dailyStats.totalCachedDetails == nil {
			dailyStats.totalCachedDetails = make(map[string]float64)
		}
		if dailyStats.totalPromptDetails == nil {
			dailyStats.totalPromptDetails = make(map[string]float64)
		}
		if dailyStats.totalCompletionDetails == nil {
			dailyStats.totalCompletionDetails = make(map[string]float64)
		}

		for modelName, model := range data.ModelUsage {
			if model.CreditUsed > 0 {
				dailyStats.totalPrompt += model.Prompt
				dailyStats.totalCompletion += model.Completion
				dailyStats.totalReasoning += model.Reasoning
				dailyStats.totalFind += model.Find
				dailyStats.totalPageN += model.PageN
				dailyStats.totalQueryN += model.QueryN
				dailyStats.totalImageN += model.ImageN
				dailyStats.totalSizeHigh += model.SizeHigh
				dailyStats.totalSizeMedium += model.SizeMedium
				dailyStats.totalSizeLow += model.SizeLow
				dailyStats.totalCreditUsed += model.CreditUsed
				dailyStats.totalRequests += model.Requests

				for k, v := range model.CachedDetails {
					dailyStats.totalCachedDetails[k] += v
				}
				for k, v := range model.PromptDetails {
					dailyStats.totalPromptDetails[k] += v
				}
				for k, v := range model.CompletionDetails {
					dailyStats.totalCompletionDetails[k] += v
				}

				totalPrompt += model.Prompt
				totalCompletion += model.Completion
				totalReasoning += model.Reasoning
				totalFind += model.Find
				totalPageN += model.PageN
				totalQueryN += model.QueryN
				totalImageN += model.ImageN
				totalSizeHigh += model.SizeHigh
				totalSizeMedium += model.SizeMedium
				totalSizeLow += model.SizeLow
				totalCreditUsed += model.CreditUsed
				totalRequests += model.Requests

				for k, v := range model.CachedDetails {
					totalCachedDetails[k] += v
				}
				for k, v := range model.PromptDetails {
					totalPromptDetails[k] += v
				}
				for k, v := range model.CompletionDetails {
					totalCompletionDetails[k] += v
				}

				lineItemStats := cloneModelStatsForUsageResponse(model)
				dailyStats.items = append(dailyStats.items, LineItem{
					Name: modelName,
					Cost: model.CreditUsed,
					Usage: ModelUsage{
						ModelStats:   lineItemStats,
						TokenSummary: tokenSummaryFromModelStats(&lineItemStats),
					},
				})

				if existing, ok := usageSummary[modelName]; ok {
					existing.Requests += model.Requests
					existing.Prompt += model.Prompt
					existing.Completion += model.Completion
					existing.Reasoning += model.Reasoning
					existing.CreditUsed += model.CreditUsed
					existing.Find += model.Find
					existing.PageN += model.PageN
					existing.QueryN += model.QueryN
					existing.ImageN += model.ImageN
					existing.ImageCost += model.ImageCost
					existing.SizeHigh += model.SizeHigh
					existing.SizeMedium += model.SizeMedium
					existing.SizeLow += model.SizeLow
					for k, v := range model.CachedDetails {
						if existing.CachedDetails == nil {
							existing.CachedDetails = make(map[string]float64)
						}
						existing.CachedDetails[k] += v
					}
					for k, v := range model.PromptDetails {
						if existing.PromptDetails == nil {
							existing.PromptDetails = make(map[string]float64)
						}
						existing.PromptDetails[k] += v
					}
					for k, v := range model.CompletionDetails {
						if existing.CompletionDetails == nil {
							existing.CompletionDetails = make(map[string]float64)
						}
						existing.CompletionDetails[k] += v
					}
				} else {
					summaryStats := cloneModelStatsForUsageResponse(model)
					usageSummary[modelName] = &ModelUsage{
						ModelStats:    summaryStats,
						UsageAnalysis: UsageAnalysis{},
						TokenSummary:  tokenSummaryFromModelStats(&summaryStats),
					}
				}
			}
		}
		dailyStatsMap[date] = dailyStats
	}

	for _, stats := range usageSummary {
		stats.UsageAnalysis = newUsageAnalysis(stats.Requests, totalRequests, stats.CreditUsed, totalCreditUsed)
		stats.TokenSummary = tokenSummaryFromModelStats(&stats.ModelStats)
	}

	for date, stats := range dailyStatsMap {
		if len(stats.items) > 0 {
			// A line item's shares are of its day, whose totals are complete only now.
			for i := range stats.items {
				item := &stats.items[i]
				item.Usage.UsageAnalysis = newUsageAnalysis(item.Usage.Requests, stats.totalRequests, item.Cost, stats.totalCreditUsed)
			}
			sort.Slice(stats.items, func(i, j int) bool {
				return stats.items[i].Cost < stats.items[j].Cost
			})

			timestamp, _ := parseDate(date)

			dailyCosts = append(dailyCosts, DailyCost{
				Timestamp:              float64(timestamp.Unix()),
				LineItems:              stats.items,
				Date:                   date,
				TotalPrompt:            stats.totalPrompt,
				TotalCompletion:        stats.totalCompletion,
				TotalReasoning:         stats.totalReasoning,
				TotalFind:              stats.totalFind,
				TotalPageN:             stats.totalPageN,
				TotalQueryN:            stats.totalQueryN,
				TotalImageN:            stats.totalImageN,
				TotalSizeHigh:          stats.totalSizeHigh,
				TotalSizeMedium:        stats.totalSizeMedium,
				TotalSizeLow:           stats.totalSizeLow,
				TotalCreditUsed:        stats.totalCreditUsed,
				TotalRequests:          stats.totalRequests,
				TotalCachedDetails:     stats.totalCachedDetails,
				TotalPromptDetails:     stats.totalPromptDetails,
				TotalCompletionDetails: stats.totalCompletionDetails,
				UsageAnalysis:          newUsageAnalysis(stats.totalRequests, totalRequests, stats.totalCreditUsed, totalCreditUsed),
				TokenSummary: tokenSummaryFromRaw(
					stats.totalPrompt,
					stats.totalCompletion,
					stats.totalReasoning,
					stats.totalCachedDetails,
					stats.totalPromptDetails,
					stats.totalCompletionDetails,
				),
			})
		}
	}

	sort.Slice(dailyCosts, func(i, j int) bool {
		return dailyCosts[i].Timestamp < dailyCosts[j].Timestamp
	})

	return UsageData{
		Object:                 "bill_info",
		DailyCosts:             dailyCosts,
		UsageSummary:           usageSummary,
		TotalPrompt:            totalPrompt,
		TotalCompletion:        totalCompletion,
		TotalReasoning:         totalReasoning,
		TotalFind:              totalFind,
		TotalPageN:             totalPageN,
		TotalQueryN:            totalQueryN,
		TotalImageN:            totalImageN,
		TotalSizeHigh:          totalSizeHigh,
		TotalSizeMedium:        totalSizeMedium,
		TotalSizeLow:           totalSizeLow,
		TotalCreditUsed:        totalCreditUsed,
		TotalRequests:          totalRequests,
		TotalCachedDetails:     totalCachedDetails,
		TotalPromptDetails:     totalPromptDetails,
		TotalCompletionDetails: totalCompletionDetails,
		TokenSummary: tokenSummaryFromRaw(
			totalPrompt,
			totalCompletion,
			totalReasoning,
			totalCachedDetails,
			totalPromptDetails,
			totalCompletionDetails,
		),
	}
}

func cloneModelStatsForUsageResponse(stats *repo.ModelStats) repo.ModelStats {
	if stats == nil {
		return repo.ModelStats{
			CachedDetails:     make(map[string]float64),
			PromptDetails:     make(map[string]float64),
			CompletionDetails: make(map[string]float64),
		}
	}

	return repo.ModelStats{
		Requests:          stats.Requests,
		Prompt:            stats.Prompt,
		Completion:        stats.Completion,
		Reasoning:         stats.Reasoning,
		CreditUsed:        stats.CreditUsed,
		Find:              stats.Find,
		PageN:             stats.PageN,
		QueryN:            stats.QueryN,
		ImageN:            stats.ImageN,
		ImageCost:         stats.ImageCost,
		SizeHigh:          stats.SizeHigh,
		SizeMedium:        stats.SizeMedium,
		SizeLow:           stats.SizeLow,
		CachedDetails:     cloneUsageFloatMap(stats.CachedDetails),
		PromptDetails:     cloneUsageFloatMap(stats.PromptDetails),
		CompletionDetails: cloneUsageFloatMap(stats.CompletionDetails),
	}
}

// 记录操作日志
func (p *ProxyHandler) setOperation(r *http.Request, parent *models.User, action string, user *models.User, details string) {
	oLog := OperationLog{
		ID:         fmt.Sprintf("%d", time.Now().UnixNano()),
		Timestamp:  time.Now(),
		PID:        parent.ID,
		ParentName: parent.Name,
		Action:     action,
		UserID:     user.ID,
		UserName:   user.Name,
		Details:    details,
		IP:         getIP(r),
		UserAgent:  r.UserAgent(),
	}

	// 序列化日志
	logData, err := json.Marshal(oLog)
	if err != nil {
		return
	}

	// 存储到用户专属的日志列表
	conf.Redis.AddValueToListWithLimit(fmt.Sprintf("logs:%d", parent.ID), string(logData), 10)

	// 敏感操作审计日志
	sensitiveActions := []string{ActionDeleteUser}
	if xstring.Contains(sensitiveActions, action) {
		conf.Redis.AddValueToListWithLimit("logs:sensitive", string(logData), 1000)
	}
}

// 获取操作日志
func (p *ProxyHandler) getOperation(userID uint, page, size int, filters map[string]string) ([]OperationLog, int64, error) {
	key := fmt.Sprintf("logs:%d", userID)

	// 获取总数
	total, err := conf.Redis.GetListLength(key)
	if err != nil {
		return nil, 0, err
	}

	// 计算分页
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 20
	}

	start := int64((page - 1) * size)
	end := start + int64(size) - 1

	// 获取日志数据（从新到旧）
	logStrings, err := conf.Redis.GetListRange(key, -end-1, -start-1)
	if err != nil {
		return nil, 0, err
	}

	logs := make([]OperationLog, 0, len(logStrings))
	for i := len(logStrings) - 1; i >= 0; i-- {
		var oLog OperationLog
		if err := json.Unmarshal([]byte(logStrings[i]), &oLog); err != nil {
			continue
		}

		// 应用过滤器
		if action, ok := filters["action"]; ok && action != "" && oLog.Action != action {
			continue
		}
		if userID, ok := filters["user_id"]; ok && userID != "" {
			if id, _ := strconv.Atoi(userID); uint(id) != oLog.UserID {
				continue
			}
		}

		logs = append(logs, oLog)
	}

	return logs, total, nil
}

// getNews attempts to get news from memory cache first, then Redis
func (p *ProxyHandler) getNews(key string) ([]News, error) {
	var newsList []News

	// Try memory cache first
	if value, ok := p.newsCache.Load(key); ok {
		if cachedNews, ok := value.([]News); ok {
			// Filter out expired news
			for _, news := range cachedNews {
				if time.Now().Before(news.ExpiresAt) {
					newsList = append(newsList, news)
				}
			}
			if len(newsList) > 0 {
				return newsList, nil
			}
			// All expired, remove from cache
			p.newsCache.Delete(key)
		}
	}

	// Try Redis
	newsData, err := conf.Redis.Get(key)
	if err != nil {
		return nil, err
	}

	if err := json.Unmarshal([]byte(newsData), &newsList); err != nil {
		return nil, err
	}

	// Filter out expired news
	var validNews []News
	for _, news := range newsList {
		if time.Now().Before(news.ExpiresAt) {
			validNews = append(validNews, news)
		}
	}

	if len(validNews) == 0 {
		conf.Redis.DelKeys(key)
		return nil, fmt.Errorf("no valid news found")
	}

	// Store in memory cache
	p.newsCache.Store(key, validNews)
	return validNews, nil
}

// addNews adds a news item to both memory and Redis
func (p *ProxyHandler) addNews(key string, news *News) error {
	// Get existing news
	existingNews, _ := p.getNews(key)

	// Add new news
	existingNews = append(existingNews, *news)

	// Sort by creation time (newest first)
	sort.Slice(existingNews, func(i, j int) bool {
		return existingNews[i].CreatedAt.After(existingNews[j].CreatedAt)
	})

	// Keep only the most recent news
	if len(existingNews) > conf.NewsLimit {
		existingNews = existingNews[:conf.NewsLimit]
	}

	// Store in memory
	p.newsCache.Store(key, existingNews)

	// Store in Redis
	newsData, err := json.Marshal(existingNews)
	if err != nil {
		return err
	}

	// Set Redis expiration to the latest news expiration
	var latestExpiration time.Duration
	for _, n := range existingNews {
		exp := time.Until(n.ExpiresAt)
		if exp > latestExpiration {
			latestExpiration = exp
		}
	}

	return conf.Redis.Set(key, string(newsData), latestExpiration)
}

// getAllNews gets all news for a user (system + user + DNA)
func (p *ProxyHandler) getAllNews(user *models.User) (*NewsResponse, error) {
	response := &NewsResponse{
		SysNews:  []News{},
		UserNews: []News{},
		DNANews:  []News{},
	}

	// 1. Get system news
	sysKey := "news:sys"
	if sysNews, err := p.getNews(sysKey); err == nil {
		response.SysNews = sysNews
	}

	// 2. Get user-specific news
	userKey := fmt.Sprintf("news:user:%d", user.ID)
	if userNews, err := p.getNews(userKey); err == nil {
		response.UserNews = userNews
	}

	// 3. Get DNA group news
	dnaKey := fmt.Sprintf("news:dna:%s", user.DNA)
	if dnaNews, err := p.getNews(dnaKey); err == nil {
		response.DNANews = dnaNews
	}

	return response, nil
}

// delAllNews deletes all news items for a given key
func (p *ProxyHandler) delAllNews(key string) error {
	MuN.Lock()
	p.newsCache.Delete(key)
	MuN.Unlock()

	err := conf.Redis.DelKeys(key)
	if err != nil {
		return err
	}

	return nil
}

func HandleUserChange(userID uint, p *ProxyHandler) {
	if p != nil && p.closing.Load() {
		return
	}
	userChange := UserChange{
		UserID: userID,
	}
	if conf.SingleMode {
		userChangeChan <- userChange
	} else {
		publishUserChange(userChange)
	}
}

func publishUserChange(change UserChange) {
	data, _ := json.Marshal(change)
	if err := conf.Redis.Publish("UserChange", string(data)); err != nil {
		log.Printf("Failed to publish user change for user %d: %v", change.UserID, err)
	}
}

func HandleKeyChange(ownerID uint, encryptionKey string, p *ProxyHandler) {
	if p != nil && p.closing.Load() {
		return
	}
	keyChange := KeyChange{
		OwnerID:       ownerID,
		EncryptionKey: encryptionKey,
	}
	if conf.SingleMode {
		keyChangeChan <- keyChange
	} else {
		keyChangeBytes, _ := json.Marshal(keyChange)
		conf.Redis.Publish(fmt.Sprintf("KeyChange:%d", ownerID), string(keyChangeBytes))
	}
}

// Prune obsolete mappings in a single maintenance pass rather than
// scanning every credential on every account edit. Authentication checks
// the credential immediately, independently of this memory cleanup.
func (p *ProxyHandler) cleanupExpiredMappings() {
	p.keyToIDCache.Range(func(key, value interface{}) bool {
		secretKey := key.(string)
		credential := value.(cachedCredential)
		partial, encryptionKey, found := cachedUserKeys(credential.id, p)
		if !found || !credential.matches(secretKey, partial, encryptionKey) {
			p.keyToIDCache.CompareAndDelete(secretKey, value)
		}
		return true
	})
}
