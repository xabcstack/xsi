package handler

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"xsi/models"
)

const publicPricingDefaultOwnerID uint = 1

type pricingCatalogResponse struct {
	Object      string                 `json:"object"`
	OID         uint                   `json:"oid"`
	Public      bool                   `json:"public"`
	Currency    string                 `json:"currency"`
	UnitNotes   map[string]string      `json:"unit_notes"`
	GeneratedAt string                 `json:"generated_at"`
	User        *pricingCatalogUser    `json:"user,omitempty"`
	Data        []pricingCatalogRecord `json:"data"`
}

type pricingCatalogUser struct {
	ID         uint    `json:"id"`
	OID        uint    `json:"oid"`
	Rates      float64 `json:"rates"`
	Factor     float64 `json:"factor"`
	Multiplier float64 `json:"multiplier"`
}

type pricingCatalogRecord struct {
	ID        string                 `json:"id"`
	Category  string                 `json:"category"`
	Kind      string                 `json:"kind"`
	Unit      string                 `json:"unit"`
	Base      map[string]interface{} `json:"base,omitempty"`
	Effective map[string]interface{} `json:"effective"`
	Final     map[string]interface{} `json:"final"`
	Rates     pricingCatalogRates    `json:"rates"`
	Override  bool                   `json:"override"`
	Custom    bool                   `json:"custom"`
}

type pricingCatalogRates struct {
	Model     float64 `json:"model"`
	User      float64 `json:"user"`
	Factor    float64 `json:"factor"`
	Effective float64 `json:"effective"`
}

func PublicPricingHandler(p *ProxyHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		user, authProvided, status, err := optionalPricingAuthUser(r, p)
		if err != nil {
			http.Error(w, err.Error(), status)
			return
		}

		ownerID := publicPricingDefaultOwnerID
		if user != nil {
			ownerID = user.OID
		} else {
			ownerID, status, err = resolvePublicPricingOwnerID(r, p)
			if err != nil {
				http.Error(w, err.Error(), status)
				return
			}
		}

		response := buildPricingCatalogResponse(ownerID, user, authProvided)
		writeJSONResponse(w, response)
	}
}

func optionalPricingAuthUser(r *http.Request, p *ProxyHandler) (*models.User, bool, int, error) {
	secretKey, ok := getAuthHeader(r)
	if !ok || strings.TrimSpace(secretKey) == "" {
		return nil, false, http.StatusOK, nil
	}

	ctx, status, err := authenticateRequest(r, p)
	if err != nil {
		return nil, true, status, err
	}
	return ctx.User, true, http.StatusOK, nil
}

func resolvePublicPricingOwnerID(r *http.Request, p *ProxyHandler) (uint, int, error) {
	if oid, ok, err := parsePricingOwnerID(r.URL.Query().Get("oid")); ok || err != nil {
		if err != nil {
			return 0, http.StatusBadRequest, err
		}
		return oid, http.StatusOK, nil
	}
	if oid, ok, err := parsePricingOwnerID(r.URL.Query().Get("owner")); ok || err != nil {
		if err != nil {
			return 0, http.StatusBadRequest, err
		}
		return oid, http.StatusOK, nil
	}

	publicKey := strings.TrimSpace(r.URL.Query().Get("public_key"))
	if publicKey == "" {
		return publicPricingDefaultOwnerID, http.StatusOK, nil
	}
	// The public ID is 32 bytes. Only secret API keys are 51 bytes.
	if len(publicKey) != 32 || !strings.HasPrefix(publicKey, "pk-Xvs") {
		return 0, http.StatusBadRequest, errors.New("invalid public_key")
	}
	if p == nil || p.user == nil {
		return 0, http.StatusServiceUnavailable, errors.New("user repository unavailable")
	}
	user, err := p.user.GetUserByPublicKey(publicKey)
	if err != nil || user == nil {
		return 0, http.StatusNotFound, errors.New("public key not found")
	}
	return user.OID, http.StatusOK, nil
}

func parsePricingOwnerID(raw string) (uint, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false, nil
	}
	parsed, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || parsed == 0 {
		return 0, true, errors.New("owner id must be a positive integer")
	}
	return uint(parsed), true, nil
}

func buildPricingCatalogResponse(ownerID uint, user *models.User, authProvided bool) pricingCatalogResponse {
	if ownerID == 0 {
		ownerID = publicPricingDefaultOwnerID
	}

	userRates := 1.0
	userFactor := 1.0
	if user != nil {
		userRates = user.Rates
		userFactor = user.Factor
	}
	userMultiplier := userRates * userFactor

	response := pricingCatalogResponse{
		Object:      "pricing_catalog",
		OID:         ownerID,
		Public:      !authProvided,
		Currency:    "CNY",
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		UnitNotes: map[string]string{
			"per_1m_tokens": "Token prices are displayed per 1M tokens.",
			"per_minute":    "Voice duration is displayed per minute and billed per second.",
			"per_image":     "Image size prices are displayed per generated image.",
			"per_second":    "Video resolution prices are displayed per generated second.",
			"per_call":      "Call prices are displayed per request.",
		},
		Data: buildPricingCatalogRecords(
			getEffectivePricing(0),
			getEffectivePricing(ownerID),
			userRates,
			userFactor,
			userMultiplier,
		),
	}
	if user != nil {
		response.User = &pricingCatalogUser{
			ID:         user.ID,
			OID:        user.OID,
			Rates:      roundPricingFloat(userRates),
			Factor:     roundPricingFloat(userFactor),
			Multiplier: roundPricingFloat(userMultiplier),
		}
	}
	return response
}

func buildPricingCatalogRecords(base, effective *EffectivePricing, userRates, userFactor, userMultiplier float64) []pricingCatalogRecord {
	if effective == nil {
		return []pricingCatalogRecord{}
	}
	if base == nil {
		base = &EffectivePricing{}
	}

	records := make([]pricingCatalogRecord, 0)
	records = appendChatPricingRecords(records, "ChatPricing", "chat", base.ChatPricing, effective.ChatPricing, userRates, userFactor, userMultiplier)
	records = appendImagePricingRecords(records, base.ImgPricing, effective.ImgPricing, userRates, userFactor, userMultiplier)
	records = appendVideoPricingRecords(records, base.VideoPricing, effective.VideoPricing, userRates, userFactor, userMultiplier)
	records = appendAudioPricingRecords(records, base.AudioPricing, effective.AudioPricing, userRates, userFactor, userMultiplier)
	records = appendCallPricingRecords(records, base.CallPricing, effective.CallPricing, userRates, userFactor, userMultiplier)
	records = appendRerankPricingRecords(records, base.RerankPricing, effective.RerankPricing, userRates, userFactor, userMultiplier)
	records = appendChatPricingRecords(records, "FineTuningPricing", "fine_tuning", base.FineTuningPricing, effective.FineTuningPricing, userRates, userFactor, userMultiplier)

	sort.SliceStable(records, func(i, j int) bool {
		if pricingCategoryOrder(records[i].Category) != pricingCategoryOrder(records[j].Category) {
			return pricingCategoryOrder(records[i].Category) < pricingCategoryOrder(records[j].Category)
		}
		return records[i].ID < records[j].ID
	})
	return records
}

func appendChatPricingRecords(records []pricingCatalogRecord, category, kind string, baseMap, effectiveMap map[string]ChatModel, userRates, userFactor, userMultiplier float64) []pricingCatalogRecord {
	for _, model := range sortedPricingKeys(effectiveMap) {
		effective := effectiveMap[model]
		var baseValue interface{}
		var baseFound bool
		if baseMap != nil {
			if v, ok := baseMap[model]; ok {
				baseValue = v
				baseFound = true
			}
		}
		records = append(records, makePricingCatalogRecord(model, category, kind, "per_1m_tokens", baseValue, baseFound, effective, effective.Rates, userRates, userFactor, userMultiplier))
	}
	return records
}

func appendImagePricingRecords(records []pricingCatalogRecord, baseMap, effectiveMap map[string]ImgModel, userRates, userFactor, userMultiplier float64) []pricingCatalogRecord {
	for _, model := range sortedPricingKeys(effectiveMap) {
		effective := effectiveMap[model]
		var baseValue interface{}
		var baseFound bool
		if baseMap != nil {
			if v, ok := baseMap[model]; ok {
				baseValue = v
				baseFound = true
			}
		}
		records = append(records, makePricingCatalogRecord(model, "ImgPricing", "image", "per_image", baseValue, baseFound, effective, effective.Rates, userRates, userFactor, userMultiplier))
	}
	return records
}

func appendVideoPricingRecords(records []pricingCatalogRecord, baseMap, effectiveMap map[string]VideoModel, userRates, userFactor, userMultiplier float64) []pricingCatalogRecord {
	for _, model := range sortedPricingKeys(effectiveMap) {
		effective := effectiveMap[model]
		var baseValue interface{}
		var baseFound bool
		if baseMap != nil {
			if v, ok := baseMap[model]; ok {
				baseValue = v
				baseFound = true
			}
		}
		records = append(records, makePricingCatalogRecord(model, "VideoPricing", "video", "per_second", baseValue, baseFound, effective, effective.Rates, userRates, userFactor, userMultiplier))
	}
	return records
}

func appendAudioPricingRecords(records []pricingCatalogRecord, baseMap, effectiveMap map[string]AudioModel, userRates, userFactor, userMultiplier float64) []pricingCatalogRecord {
	for _, model := range sortedPricingKeys(effectiveMap) {
		effective := effectiveMap[model]
		var baseValue interface{}
		var baseFound bool
		if baseMap != nil {
			if v, ok := baseMap[model]; ok {
				baseValue = v
				baseFound = true
			}
		}
		unit := "per_1m_tokens"
		if effective.Unit == "per_minute" {
			unit = effective.Unit
		}
		records = append(records, makePricingCatalogRecord(model, "AudioPricing", "audio", unit, baseValue, baseFound, effective, effective.Rates, userRates, userFactor, userMultiplier))
	}
	return records
}

func appendCallPricingRecords(records []pricingCatalogRecord, baseMap, effectiveMap map[string]CallModel, userRates, userFactor, userMultiplier float64) []pricingCatalogRecord {
	for _, model := range sortedPricingKeys(effectiveMap) {
		effective := effectiveMap[model]
		var baseValue interface{}
		var baseFound bool
		if baseMap != nil {
			if v, ok := baseMap[model]; ok {
				baseValue = v
				baseFound = true
			}
		}
		records = append(records, makePricingCatalogRecord(model, "CallPricing", "call", "per_call", baseValue, baseFound, effective, effective.Rates, userRates, userFactor, userMultiplier))
	}
	return records
}

func appendRerankPricingRecords(records []pricingCatalogRecord, baseMap, effectiveMap map[string]RerankModel, userRates, userFactor, userMultiplier float64) []pricingCatalogRecord {
	for _, model := range sortedPricingKeys(effectiveMap) {
		effective := effectiveMap[model]
		var baseValue interface{}
		var baseFound bool
		if baseMap != nil {
			if v, ok := baseMap[model]; ok {
				baseValue = v
				baseFound = true
			}
		}
		records = append(records, makePricingCatalogRecord(model, "RerankPricing", "rerank", "per_1m_tokens", baseValue, baseFound, effective, effective.Rates, userRates, userFactor, userMultiplier))
	}
	return records
}

func makePricingCatalogRecord(model, category, kind, unit string, baseValue interface{}, baseFound bool, effectiveValue interface{}, modelRates, userRates, userFactor, userMultiplier float64) pricingCatalogRecord {
	effectiveMap := pricingValueToMap(effectiveValue)
	record := pricingCatalogRecord{
		ID:        model,
		Category:  category,
		Kind:      kind,
		Unit:      unit,
		Effective: effectiveMap,
		Final:     finalizePricingMap(category, effectiveMap, modelRates, userMultiplier),
		Rates: pricingCatalogRates{
			Model:     roundPricingFloat(modelRates),
			User:      roundPricingFloat(userRates),
			Factor:    roundPricingFloat(userFactor),
			Effective: roundPricingFloat(modelRates * userMultiplier),
		},
		Custom: !baseFound,
	}
	if baseFound {
		record.Base = pricingValueToMap(baseValue)
		record.Override = !reflect.DeepEqual(baseValue, effectiveValue)
	} else {
		record.Override = true
	}
	return record
}

func pricingValueToMap(value interface{}) map[string]interface{} {
	data, err := json.Marshal(value)
	if err != nil {
		return map[string]interface{}{}
	}
	var out map[string]interface{}
	if err := json.Unmarshal(data, &out); err != nil || out == nil {
		return map[string]interface{}{}
	}
	return out
}

func finalizePricingMap(category string, source map[string]interface{}, modelRates, userMultiplier float64) map[string]interface{} {
	value := finalizePricingValue(category, source, modelRates, userMultiplier, nil)
	if out, ok := value.(map[string]interface{}); ok {
		return out
	}
	return map[string]interface{}{}
}

func finalizePricingValue(category string, value interface{}, modelRates, userMultiplier float64, path []string) interface{} {
	switch typed := value.(type) {
	case map[string]interface{}:
		localRates := modelRates
		if len(path) > 0 && path[len(path)-1] == "ContextTiers" {
			if rate, ok := numericPricingValue(typed["Rates"]); ok && rate > 0 {
				localRates = rate
			}
		}
		out := make(map[string]interface{}, len(typed))
		for key, child := range typed {
			if key == "Rates" {
				continue
			}
			out[key] = finalizePricingValue(category, child, localRates, userMultiplier, append(path, key))
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(typed))
		for i, child := range typed {
			out[i] = finalizePricingValue(category, child, modelRates, userMultiplier, path)
		}
		return out
	case float64:
		return finalPricingNumber(category, strings.Join(path, "."), typed, modelRates, userMultiplier)
	default:
		return typed
	}
}

func finalPricingNumber(category, path string, value, modelRates, userMultiplier float64) float64 {
	if path == "InputThreshold" || strings.HasSuffix(path, ".InputThreshold") ||
		path == "FastTokenMultiplier" || strings.HasSuffix(path, ".FastTokenMultiplier") {
		return roundPricingFloat(value)
	}
	multiplier := modelRates * userMultiplier
	if path == "Call" || strings.HasSuffix(path, ".Call") {
		switch category {
		case "ChatPricing", "FineTuningPricing", "RerankPricing":
			multiplier = userMultiplier
		}
	}
	return roundPricingFloat(value * multiplier)
}

func numericPricingValue(value interface{}) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	default:
		return 0, false
	}
}

func sortedPricingKeys[T any](items map[string]T) []string {
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func pricingCategoryOrder(category string) int {
	switch category {
	case "ChatPricing":
		return 10
	case "ImgPricing":
		return 20
	case "VideoPricing":
		return 25
	case "AudioPricing":
		return 30
	case "RerankPricing":
		return 40
	case "CallPricing":
		return 50
	case "FineTuningPricing":
		return 60
	default:
		return 100
	}
}

func roundPricingFloat(value float64) float64 {
	if value == 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return value
	}
	return math.Round(value*1e12) / 1e12
}
