package handler

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"net"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"xsi/conf"
	"xsi/internal/xcrypto"
	"xsi/internal/xmath"
	"xsi/internal/xstring"
	"xsi/models"
	"xsi/repo"

	"gorm.io/gorm"
)

// isAncestor is the management relation: an account manages exactly the
// accounts below it in the DNA tree, never itself. Every account except root
// has a DNA starting with ".1.", so root reaches every tenant without a
// special case.
func isAncestor(ancestor, descendant *models.User) bool {
	return strings.Contains(descendant.DNA, fmt.Sprintf(".%d.", ancestor.ID))
}

// isOwner marks a tenant owner (ID == OID). Its upstream keys, configuration
// and credit issuance cover the accounts whose OID is its ID; it never grants
// the right to manage another account.
func isOwner(user *models.User) bool {
	return user.ID == user.OID
}

// isRoot marks the platform root (DNA "."), which holds system-wide powers
// such as sign-up policy, payment fulfilment and data correction.
func isRoot(user *models.User) bool {
	return user.DNA == "."
}

// planFollowsParent reports whether the account's parent is an ordinary
// account rather than the tenant owner. Such an account's Level and price
// follow its parent, so it cannot buy a package of its own.
func planFollowsParent(user *models.User) bool {
	return !isOwner(user) && user.PID != 0 && user.PID != user.OID
}

var selfServiceUpdatableFields = map[string]struct{}{
	"email":        {},
	"alias":        {},
	"billingemail": {},
	"invoiceinfo":  {},
	"qrcode":       {},
}

const (
	minDelegableUserLimit     int64 = 64
	maxInvoiceEmailRecipients       = 3
	selfKeyRotationCooldown         = 10 * time.Minute
)

const invalidModelMapperMessage = "Invalid ModelMapper value format or model does not exist"

func selfKeyRotationCooldownKey(userID uint) string {
	return fmt.Sprintf("rotate:self:%d", userID)
}

func clampConfiguredUserLimit(limit int64, maxAllowed int64) int64 {
	if limit < 0 {
		return 0
	}
	if maxAllowed < 0 {
		return 0
	}
	return min(limit, maxAllowed)
}

func shouldFreezeChildUserLimit(parent *models.User) bool {
	if parent == nil {
		return false
	}
	if isRoot(parent) {
		return false
	}
	return parent.UserLimit < minDelegableUserLimit
}

// enforceDelegationUserLimitRule applies the delegation rule on the current operator-target pair:
// for non-root operators, when operator.UserLimit < threshold, descendants cannot keep UserLimit > 0.
func enforceDelegationUserLimitRule(operator *models.User, target *models.User) {
	if operator == nil || target == nil {
		return
	}
	if isRoot(operator) || isRoot(target) || target.PID == 0 {
		return
	}
	// Self update should not unexpectedly mutate UserLimit via delegation rule.
	if operator.ID == target.ID {
		return
	}

	if shouldFreezeChildUserLimit(operator) {
		target.UserLimit = 0
	}
}

func applyUserModelMapperUpdate(user *models.User, mapper string, maxEntries int) error {
	if user.ModelMapper == nil {
		user.ModelMapper = make(models.ModelMapper)
	}

	tokens := xstring.SplitString(mapper, xstring.Delimiters1)
	for _, token := range tokens {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}

		if token == "*" || token == "=" {
			user.ModelMapper = make(models.ModelMapper)
			continue
		}

		if strings.HasPrefix(token, "-") {
			target := strings.TrimSpace(strings.TrimPrefix(token, "-"))
			if target == "" {
				continue
			}
			delete(user.ModelMapper, target)
			continue
		}

		kv := modelMapperAssignPattern.Split(token, 2)
		if len(kv) != 2 {
			return errors.New(invalidModelMapperMessage)
		}

		key := strings.TrimSpace(kv[0])
		value := strings.TrimSpace(kv[1])
		if key == "" || value == "" || !xstring.Match(xstring.ValidModelRegex, value) {
			return errors.New(invalidModelMapperMessage)
		}
		if !modelExistsFor(user.OID, value) {
			log.Printf("Skipping ModelMapper entry because target model does not exist: user_id=%d oid=%d key=%q value=%q", user.ID, user.OID, key, value)
			continue
		}
		if maxEntries > 0 && len(user.ModelMapper) >= maxEntries {
			return errors.New(invalidModelMapperMessage)
		}
		user.ModelMapper[key] = value
	}

	return nil
}

func getUserIdentifierFromRequest(r *http.Request) (string, error) {
	if r == nil || r.URL == nil {
		return "", fmt.Errorf("Invalid URL")
	}

	if id := strings.TrimSpace(r.URL.Query().Get("id")); id != "" {
		return id, nil
	}
	if name := strings.TrimSpace(r.URL.Query().Get("name")); name != "" {
		return name, nil
	}
	if identifier, found := strings.CutPrefix(r.URL.Path, "/x-users/"); found {
		identifier = strings.TrimSpace(identifier)
		if identifier != "" {
			return identifier, nil
		}
	}

	return "", fmt.Errorf("Invalid URL")
}

func resolveManagedTargetUser(p *ProxyHandler, operator *models.User, identifier string) (*models.User, error) {
	if p == nil || p.user == nil {
		return nil, fmt.Errorf("user repository unavailable")
	}
	if operator == nil {
		return nil, fmt.Errorf("operator cannot be nil")
	}
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return nil, repo.ErrUserNotFound
	}

	if id, err := strconv.Atoi(identifier); err == nil {
		return p.user.Get(uint(id))
	}

	if identifier == operator.Name || identifier == operator.Email {
		return operator, nil
	}

	var filters []repo.SubUserFilter
	if strings.Contains(identifier, "@") {
		filters = append(filters, repo.WithSubUserEmail(identifier))
	} else {
		filters = append(filters, repo.WithSubUserName(identifier))
	}

	targets, err := p.user.GetDescendantsOrdered(operator.ID, 0, 1, "", filters...)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, repo.ErrUserNotFound
	}

	return &targets[0], nil
}

func isSubscriptionPlanType(planType string) bool {
	return strings.EqualFold(strings.TrimSpace(planType), "subscription")
}

func isProfileResetPlanType(planType string) bool {
	normalized := strings.TrimSpace(planType)
	return isSubscriptionPlanType(normalized) || strings.EqualFold(normalized, "payg")
}

func normalizeFundingRequestValue(raw string) (models.FundingSource, bool, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "", "auto", "default":
		return models.FundingSourceAuto, false, nil
	case "subscription", "sub", "monthly":
		return models.FundingSourceSubscription, true, nil
	case "payg", "quota", "credit":
		return models.FundingSourcePayg, true, nil
	default:
		return models.FundingSourceAuto, false, fmt.Errorf(`Invalid funding type %q, expected "subscription" or "payg"`, raw)
	}
}

func resolveRequestedFundingType(raw string) (models.FundingSource, bool, error) {
	return normalizeFundingRequestValue(raw)
}

func validateInvoiceInfoLength(label, value string, max int) error {
	if len([]rune(value)) > max {
		return fmt.Errorf("%s must be at most %d characters", label, max)
	}
	return nil
}

func validateInvoiceInfoEmailList(value string) error {
	if value == "" {
		return nil
	}
	if !xstring.IsValidEmails(value) {
		return fmt.Errorf("InvoiceInfo.Email is invalid")
	}
	if len(xstring.SplitEmails(value)) > maxInvoiceEmailRecipients {
		return fmt.Errorf("InvoiceInfo.Email supports at most %d recipients", maxInvoiceEmailRecipients)
	}
	return nil
}

func sanitizeInvoiceInfo(raw interface{}) (models.InvoiceInfo, error) {
	data, err := json.Marshal(raw)
	if err != nil {
		return models.InvoiceInfo{}, fmt.Errorf("Invalid InvoiceInfo format")
	}
	var info models.InvoiceInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return models.InvoiceInfo{}, fmt.Errorf("Invalid InvoiceInfo format")
	}

	info.Type = strings.ToLower(strings.TrimSpace(info.Type))
	if info.Type == "" {
		info.Type = "general"
	}
	info.CompanyName = strings.TrimSpace(info.CompanyName)
	info.TaxNo = strings.TrimSpace(info.TaxNo)
	info.RegisteredAddress = strings.TrimSpace(info.RegisteredAddress)
	info.RegisteredPhone = strings.TrimSpace(info.RegisteredPhone)
	info.BankName = strings.TrimSpace(info.BankName)
	info.BankAccount = strings.TrimSpace(info.BankAccount)
	info.Email = strings.TrimSpace(info.Email)

	hasAny := info.CompanyName != "" ||
		info.TaxNo != "" ||
		info.RegisteredAddress != "" ||
		info.RegisteredPhone != "" ||
		info.BankName != "" ||
		info.BankAccount != "" ||
		info.Email != ""
	if !hasAny {
		return models.InvoiceInfo{Type: "general"}, nil
	}

	for _, field := range []struct {
		label string
		value string
		max   int
	}{
		{"InvoiceInfo.CompanyName", info.CompanyName, 255},
		{"InvoiceInfo.TaxNo", info.TaxNo, 64},
		{"InvoiceInfo.RegisteredAddress", info.RegisteredAddress, 512},
		{"InvoiceInfo.RegisteredPhone", info.RegisteredPhone, 64},
		{"InvoiceInfo.BankName", info.BankName, 255},
		{"InvoiceInfo.BankAccount", info.BankAccount, 128},
		{"InvoiceInfo.Email", info.Email, 255},
	} {
		if err := validateInvoiceInfoLength(field.label, field.value, field.max); err != nil {
			return models.InvoiceInfo{}, err
		}
	}

	if info.Type != "general" && info.Type != "special" {
		return models.InvoiceInfo{}, fmt.Errorf("InvoiceInfo.Type must be general or special")
	}
	if info.CompanyName == "" || info.TaxNo == "" {
		return models.InvoiceInfo{}, fmt.Errorf("InvoiceInfo.CompanyName and InvoiceInfo.TaxNo are required")
	}
	if info.Type == "special" && (info.RegisteredAddress == "" ||
		info.RegisteredPhone == "" ||
		info.BankName == "" ||
		info.BankAccount == "") {
		return models.InvoiceInfo{}, fmt.Errorf("Special invoice requires registered address, phone, bank name and bank account")
	}
	if err := validateInvoiceInfoEmailList(info.Email); err != nil {
		return models.InvoiceInfo{}, err
	}
	return info, nil
}

func ensureFundingRequestAllowed(operator *models.User, fundingProvided bool) error {
	if !fundingProvided || operator == nil || isOwner(operator) {
		return nil
	}
	return fmt.Errorf("Only owner can specify FundingType")
}

func parseRequestedFundingTypeFromUpdates(updates map[string]interface{}) (models.FundingSource, bool, error) {
	var (
		raw   interface{}
		found bool
	)
	for key, value := range updates {
		if !strings.EqualFold(key, "FundingType") {
			continue
		}
		delete(updates, key)
		if found {
			return models.FundingSourceAuto, false, fmt.Errorf("FundingType provided multiple times")
		}
		raw = value
		found = true
	}
	if !found {
		return models.FundingSourceAuto, false, nil
	}
	if raw == nil {
		return models.FundingSourceAuto, false, nil
	}
	value, ok := raw.(string)
	if !ok {
		return models.FundingSourceAuto, false, fmt.Errorf("FundingType must be a string")
	}
	return resolveRequestedFundingType(value)
}

func boolFlagFromUpdates(updates map[string]interface{}, field string) (bool, bool, error) {
	var (
		raw   interface{}
		found bool
	)
	for key, value := range updates {
		if !strings.EqualFold(key, field) {
			continue
		}
		delete(updates, key)
		if found {
			return false, false, fmt.Errorf("%s provided multiple times", field)
		}
		raw = value
		found = true
	}
	if !found {
		return false, false, nil
	}
	value, ok := raw.(bool)
	if !ok {
		return false, true, fmt.Errorf("%s must be a boolean", field)
	}
	return value, true, nil
}

func applyFundingReference(reference string, funding models.FundingSource) string {
	if reference == "" {
		return reference
	}
	trimmed := strings.TrimSpace(reference)
	if strings.HasPrefix(trimmed, models.SubscriptionReferenceMarker) {
		trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, models.SubscriptionReferenceMarker))
	}
	if funding != models.FundingSourceSubscription {
		return trimmed
	}
	if trimmed == "" {
		return models.SubscriptionReferenceMarker
	}
	return models.SubscriptionReferenceMarker + " " + trimmed
}

func shouldUseSubscriptionReference(planType string, funding models.FundingSource, fundingProvided bool) bool {
	switch {
	case fundingProvided && funding == models.FundingSourceSubscription:
		return true
	case fundingProvided && funding == models.FundingSourcePayg:
		return false
	default:
		return isSubscriptionPlanType(planType)
	}
}

func addExpiryByDays(base time.Time, days float64) time.Time {
	if days <= 0 {
		return base
	}
	return base.Add(time.Duration(days * 24 * float64(time.Hour)))
}

func defaultCreditDays(userFilter bool, maxDays float64) float64 {
	if userFilter {
		return 365
	}
	return maxDays
}

type creditDaysResolution struct {
	Days                float64
	DefaultDays         float64
	IsExplicit          bool
	UseDelegatedDaysCap bool
}

func resolveCreditDays(updates map[string]interface{}, userFilter bool, maxDays float64, explicitOverride *bool) (creditDaysResolution, error) {
	var (
		raw    interface{}
		exists bool
	)
	for field, value := range updates {
		if strings.EqualFold(strings.TrimSpace(field), "Days") {
			raw = value
			exists = true
			break
		}
	}

	isExplicit := exists
	// A delegated transfer with no Days is an ordinary funding-flow operation:
	// the source buckets are authoritative and their expiries must be copied as
	// is. A supplied Days value remains an explicit upper bound for backwards
	// compatibility. DaysExplicit=false makes the automatic/inherit intent
	// unambiguous even when a stale client also sends a Days value. The owner
	// paths still use DefaultDays when they create a new bucket.
	useDelegatedDaysCap := exists
	if explicitOverride != nil {
		isExplicit = *explicitOverride
		useDelegatedDaysCap = *explicitOverride
		if isExplicit && !exists {
			return creditDaysResolution{}, fmt.Errorf("Days is required when DaysExplicit is true")
		}
	}

	defaultDays := defaultCreditDays(userFilter, maxDays)
	if !exists {
		return creditDaysResolution{
			Days:                defaultDays,
			DefaultDays:         defaultDays,
			IsExplicit:          isExplicit,
			UseDelegatedDaysCap: useDelegatedDaysCap,
		}, nil
	}

	val, ok := raw.(float64)
	if !ok || val <= 0 {
		return creditDaysResolution{}, fmt.Errorf("Invalid Days, must be a number > 0")
	}

	if userFilter {
		return creditDaysResolution{
			Days:                min(val, 365),
			DefaultDays:         defaultDays,
			IsExplicit:          isExplicit,
			UseDelegatedDaysCap: useDelegatedDaysCap,
		}, nil
	}
	return creditDaysResolution{
		Days:                min(val, maxDays),
		DefaultDays:         defaultDays,
		IsExplicit:          isExplicit,
		UseDelegatedDaysCap: useDelegatedDaysCap,
	}, nil
}

func delegatedCreditExpiryCap(parentCredits models.CreditBalance, requestedExpiry time.Time, now time.Time) time.Time {
	parentExpiry := models.LatestActiveCreditExpiry(parentCredits, now)
	if requestedExpiry.IsZero() {
		return parentExpiry
	}
	if parentExpiry.IsZero() || requestedExpiry.Before(parentExpiry) {
		return requestedExpiry
	}
	return parentExpiry
}

var subUserFilterPattern = regexp.MustCompile(`^([LlGgRrTtFf])(\d+(\.\d+)?)`)

// subUserPathFilterPattern is the same filter as a whole path segment, as in
// /x-users/L2.
var subUserPathFilterPattern = regexp.MustCompile(`^([LlGgRrTtFf])(\d+(\.\d+)?)$`)

func mergeFloatMap(dst, src map[string]float64) {
	for k, v := range src {
		dst[k] += v
	}
}

func newAggregatedModelStats() *repo.ModelStats {
	return &repo.ModelStats{
		CachedDetails:     make(map[string]float64),
		PromptDetails:     make(map[string]float64),
		CompletionDetails: make(map[string]float64),
	}
}

func addModelStatsToUser(stats *userStat, model string, modelStats *repo.ModelStats) {
	stats.prompt += modelStats.Prompt
	stats.completion += modelStats.Completion
	stats.reasoning += modelStats.Reasoning
	stats.find += modelStats.Find
	stats.pageN += modelStats.PageN
	stats.queryN += modelStats.QueryN
	stats.imageN += modelStats.ImageN
	stats.sizeHigh += modelStats.SizeHigh
	stats.sizeMedium += modelStats.SizeMedium
	stats.sizeLow += modelStats.SizeLow
	stats.creditUsed += modelStats.CreditUsed
	stats.requests += modelStats.Requests

	mergeFloatMap(stats.cachedDetails, modelStats.CachedDetails)
	mergeFloatMap(stats.promptDetails, modelStats.PromptDetails)
	mergeFloatMap(stats.completionDetails, modelStats.CompletionDetails)

	modelTotals := stats.modelUsage[model]
	modelTotals.requests += modelStats.Requests
	modelTotals.creditUsed += modelStats.CreditUsed
	stats.modelUsage[model] = modelTotals
}

func pickTopModelsByUserUsage(modelUsage map[string]userModelStat) (string, string) {
	if len(modelUsage) == 0 {
		return "", ""
	}

	topCostModel := ""
	topRequestModel := ""
	maxCost := -1.0
	maxRequests := -1

	for model, stats := range modelUsage {
		if stats.creditUsed > maxCost || (stats.creditUsed == maxCost && (topCostModel == "" || model < topCostModel)) {
			maxCost = stats.creditUsed
			topCostModel = model
		}
		if stats.requests > maxRequests || (stats.requests == maxRequests && (topRequestModel == "" || model < topRequestModel)) {
			maxRequests = stats.requests
			topRequestModel = model
		}
	}

	return topCostModel, topRequestModel
}

func pickUserFilter(userParam string) []repo.SubUserFilter {
	if userParam == "" {
		return nil
	}
	if id, err := strconv.Atoi(userParam); err == nil {
		// No account has ID 0, so a negative ID matches nothing rather than
		// wrapping to a value the database cannot bind.
		return []repo.SubUserFilter{repo.WithSubUserID(uint(max(id, 0)))}
	}
	filters := make([]repo.SubUserFilter, 0, 1)
	switch {
	case strings.HasPrefix(userParam, "."):
		filters = append(filters, repo.WithSubUserDNA(userParam))
	case strings.Contains(userParam, "@"):
		filters = append(filters, repo.WithSubUserEmail(userParam))
	default:
		if match := subUserFilterPattern.FindStringSubmatch(userParam); len(match) > 2 {
			value, _ := strconv.ParseFloat(match[2], 64)
			switch strings.ToUpper(match[1]) {
			case "L":
				filters = append(filters, repo.WithSubUserLevel(int(value)))
			case "G":
				filters = append(filters, repo.WithSubUserGear(int(value)))
			case "R":
				filters = append(filters, repo.WithSubUserRole(int(value)))
			case "T":
				filters = append(filters, repo.WithSubUserTier(int(value)))
			case "F":
				filters = append(filters, repo.WithSubUserFactor(value))
			}
		} else {
			filters = append(filters, repo.WithSubUserName(userParam))
		}
	}
	return filters
}

func makeUsageUser(user *models.User, stats *userStat) UsageUser {
	topCostModel, topRequestModel := pickTopModelsByUserUsage(stats.modelUsage)
	return UsageUser{
		ID:                     user.ID,
		Name:                   user.Name,
		Alias:                  user.Alias,
		Email:                  user.Email,
		TopCostModel:           topCostModel,
		TopRequestModel:        topRequestModel,
		TotalPrompt:            stats.prompt,
		TotalCompletion:        stats.completion,
		TotalReasoning:         stats.reasoning,
		TotalFind:              stats.find,
		TotalPageN:             stats.pageN,
		TotalQueryN:            stats.queryN,
		TotalImageN:            stats.imageN,
		TotalSizeHigh:          stats.sizeHigh,
		TotalSizeMedium:        stats.sizeMedium,
		TotalSizeLow:           stats.sizeLow,
		TotalCreditUsed:        stats.creditUsed,
		TotalRequests:          stats.requests,
		TotalCachedDetails:     stats.cachedDetails,
		TotalPromptDetails:     stats.promptDetails,
		TotalCompletionDetails: stats.completionDetails,
		TokenSummary: tokenSummaryFromRaw(
			stats.prompt, stats.completion, stats.reasoning,
			stats.cachedDetails, stats.promptDetails, stats.completionDetails,
		),
	}
}

func aggregateUsageForBill(
	combinedUsage map[string]*repo.UserStats,
	users []models.User,
	usageByUser map[uint]map[string]*repo.UserStats,
) []UsageUser {
	var activeUsers []UsageUser
	for i := range users {
		user := &users[i]
		usage := usageByUser[user.ID]
		if len(usage) == 0 {
			continue
		}

		stats := &userStat{
			cachedDetails:     make(map[string]float64),
			promptDetails:     make(map[string]float64),
			completionDetails: make(map[string]float64),
			modelUsage:        make(map[string]userModelStat),
		}

		for date, dayStats := range usage {
			dayAggregate, exists := combinedUsage[date]
			if !exists {
				dayAggregate = &repo.UserStats{
					ModelStats: *newAggregatedModelStats(),
					ModelUsage: make(map[string]*repo.ModelStats),
				}
				combinedUsage[date] = dayAggregate
			}

			for model, modelStats := range dayStats.ModelUsage {
				addModelStatsToUser(stats, model, modelStats)

				modelAggregate, exists := dayAggregate.ModelUsage[model]
				if !exists {
					modelAggregate = newAggregatedModelStats()
					dayAggregate.ModelUsage[model] = modelAggregate
				}
				modelAggregate.Add(modelStats)
			}
		}
		if stats.requests > 0 {
			activeUsers = append(activeUsers, makeUsageUser(user, stats))
		}
	}
	return activeUsers
}

func finalizeBillUsers(activeUsers []UsageUser, overall UsageData) {
	for i := range activeUsers {
		user := &activeUsers[i]
		user.UsageAnalysis = newUsageAnalysis(user.TotalRequests, overall.TotalRequests, user.TotalCreditUsed, overall.TotalCreditUsed)
	}

	sort.Slice(activeUsers, func(i, j int) bool {
		return activeUsers[i].TotalCreditUsed > activeUsers[j].TotalCreditUsed
	})
}

func subscriptionCarryoverMinBalance(unitCredit, durationDays float64) float64 {
	if unitCredit <= 0 || durationDays <= 0 {
		return 0
	}
	return unitCredit / durationDays
}

// latestSubscriptionCarryover returns the latest active subscription expiry and the
// remaining balance carried by buckets on that exact expiry. Tiny residual carryover
// should not extend a new renewal cycle indefinitely.
func latestSubscriptionCarryover(cb models.CreditBalance, now time.Time) (time.Time, float64) {
	var latest time.Time
	var carryover float64
	for _, c := range cb {
		if !models.IsSubscriptionCreditReference(c.Reference) || c.Balance <= 0 {
			continue
		}
		if !c.ExpiresAt.IsZero() && now.After(c.ExpiresAt) {
			continue
		}
		switch {
		case c.ExpiresAt.After(latest):
			latest = c.ExpiresAt
			carryover = c.Balance
		case c.ExpiresAt.Equal(latest):
			carryover += c.Balance
		}
	}
	if latest.IsZero() {
		return time.Time{}, 0
	}
	return latest, carryover
}

func subscriptionRenewalBaseExpiry(cb models.CreditBalance, unitCredit, durationDays float64, now time.Time) time.Time {
	latestExpiry, carryover := latestSubscriptionCarryover(cb, now)
	if latestExpiry.IsZero() {
		return now
	}
	if carryover < subscriptionCarryoverMinBalance(unitCredit, durationDays) {
		return now
	}
	if latestExpiry.After(now) {
		return latestExpiry
	}
	return now
}

// dropSubscriptionCredits removes subscription-marked credits but keeps pay-as-you-go
// credits and any debt.
func dropSubscriptionCredits(cb models.CreditBalance) models.CreditBalance {
	if len(cb) == 0 {
		return cb
	}
	filtered := make(models.CreditBalance, 0, len(cb))
	for _, c := range cb {
		if !models.IsSubscriptionCreditReference(c.Reference) || c.Balance < 0 {
			filtered = append(filtered, c)
		}
	}
	return filtered
}

// mergeLatestUserUsageForLockedTx refreshes usage-sensitive fields on a DB-locked user
// with fresher runtime state from memory first, then Redis.
func (p *ProxyHandler) mergeLatestUserUsageForLockedTx(lockedUser *models.User, runtimeUser *models.User) {
	if lockedUser == nil {
		return
	}
	if runtimeUser != nil && runtimeUser.ID == lockedUser.ID {
		_ = mergeUsageFromRedis(lockedUser, runtimeUser)
	}
	_ = p.getUserLock(lockedUser.ID).refreshSharedUsage(lockedUser)
	if lockedUser.OID == 0 {
		lockedUser.OID = lockedUser.ID
	}
	lockedUser.VirtualLevel = lockedUser.Level
}

// mergeUsageDeltaFromLatestState applies only the incremental usage that happened
// after baseline was captured, preserving credit-bucket mutations already committed
// by the current business transaction.
func mergeUsageDeltaFromLatestState(target *models.User, baseline *models.User, runtimeUser *models.User) {
	if target == nil || baseline == nil {
		return
	}

	applyDelta := func(latest *models.User) {
		if latest == nil || latest.ID != target.ID || latest.ID != baseline.ID {
			return
		}

		if latest.CreditUsed > baseline.CreditUsed {
			delta := latest.CreditUsed - baseline.CreditUsed
			target.CreditUsed += delta
			breakdown := fundingUsageBreakdownFromBalanceDelta(baseline.CreditBalance, latest.CreditBalance, delta)
			target.CreditBalance = applyFundingUsageBreakdown(target.CreditBalance, breakdown)
			if residual := delta - breakdown.total(); residual > 0 {
				target.CreditBalance = models.UpdateBalance(target.CreditBalance, -residual, "Deduction")
			}
			baseline.CreditBalance = append(models.CreditBalance(nil), latest.CreditBalance...)
			baseline.CreditUsed = latest.CreditUsed
		}

		if latest.Requests > baseline.Requests {
			target.Requests += latest.Requests - baseline.Requests
			baseline.Requests = latest.Requests
		}

		if latest.UpdatedAt.After(target.UpdatedAt) {
			target.UpdatedAt = latest.UpdatedAt
		}
	}

	applyDelta(runtimeUser)
	if redisUser, err := conf.Redis.GetUserByID(target.ID); err == nil && redisUser != nil {
		applyDelta(redisUser)
	}

	if target.OID == 0 {
		target.OID = target.ID
	}
	target.VirtualLevel = target.Level
}

func cloneUserState(user *models.User) *models.User {
	if user == nil {
		return nil
	}

	cloned := *user
	cloned.CreditBalance = append(models.CreditBalance(nil), user.CreditBalance...)
	cloned.Resources = maps.Clone(user.Resources)
	cloned.AllowIPs = maps.Clone(user.AllowIPs)
	cloned.AllowModels = maps.Clone(user.AllowModels)
	cloned.AllowLevels = maps.Clone(user.AllowLevels)
	cloned.AllowedDomains = maps.Clone(user.AllowedDomains)
	cloned.ModelLimits = maps.Clone(user.ModelLimits)
	cloned.ModelMapper = maps.Clone(user.ModelMapper)
	cloned.LevelMapper = maps.Clone(user.LevelMapper)
	return &cloned
}

// cloneUserScalars copies what the usage worker reads after a deduction: the
// scalar fields and CreditBalance. The maps are dropped rather than shared, so
// the copy can never race with writes to the live user's maps.
func cloneUserScalars(user *models.User) *models.User {
	cloned := *user
	cloned.CreditBalance = append(models.CreditBalance(nil), user.CreditBalance...)
	cloned.Resources = nil
	cloned.AllowIPs = nil
	cloned.AllowModels = nil
	cloned.AllowLevels = nil
	cloned.AllowedDomains = nil
	cloned.ModelLimits = nil
	cloned.ModelMapper = nil
	cloned.LevelMapper = nil
	return &cloned
}

func applyUserState(target *models.User, source *models.User) {
	if target == nil || source == nil {
		return
	}
	cloned := cloneUserState(source)
	*target = *cloned
}

// Authentication and target resolution happen before reading the request
// body. Once all account locks are held, prefer usage on the live account.
func userForLockedMutation(p *ProxyHandler, snapshot *models.User) *models.User {
	if live, ok := getUserFromCacheByID(snapshot.ID, p); ok {
		return live
	}
	return snapshot
}

var errManagementAccessDenied = errors.New("Management access denied")

// Authorization and parsing precede row locking. Refuse a stale credential or
// lost privilege before acting on the current account tree.
func canMutateLockedUser(authenticated, locked *models.User, needsManager bool) bool {
	if !locked.Status || authenticated.PartialKey != locked.PartialKey || authenticated.EncryptionKey != locked.EncryptionKey ||
		(isOwner(authenticated) && !isOwner(locked)) || (isRoot(authenticated) && !isRoot(locked)) {
		return false
	}
	if !needsManager {
		return true
	}
	allowed, _ := canManageUserTree(locked, models.CalculateBalance(locked.CreditBalance))
	return allowed
}

// Keep the transaction's detached copy for notifications and response encoding.
// Existing requests retain the same live pointer, even on a concurrent cold load.
func publishCommittedUserLocked(p *ProxyHandler, user *models.User) {
	next := cloneUserState(user)
	if live, published := publishMutableUser(user.ID, next, p); !published {
		*live = *next
	}
	p.userTime.Store(user.ID, user.UpdatedAt)
}

// Creating or deleting a child changes the parent's balance and count, not
// its routing. Keep the runtime resolutions unless the locked row was newer.
func publishParentAfterChildChange(p *ProxyHandler, parent, baseline, live *models.User) {
	mergeUsageDeltaFromLatestState(parent, baseline, live)
	if !baseline.UpdatedAt.After(live.UpdatedAt) && parent.Level == live.Level && parent.OID == live.OID {
		parent.ModelMapper = live.ModelMapper
		parent.LevelMapper = live.LevelMapper
		parent.VirtualLevel = live.VirtualLevel
	}
	publishCommittedUserLocked(p, parent)
	p.saveUserLocked(parent)
}

func lockUserMutexesInOrder(p *ProxyHandler, userIDs []uint) func() {
	normalized := repo.OrderedUserIDs(userIDs)
	locks := make([]*userLock, 0, len(normalized))
	for _, id := range normalized {
		mu := p.getUserLock(id)
		mu.lockForChange()
		locks = append(locks, mu)
	}

	// Allow an early release before notifications and a deferred error path.
	return sync.OnceFunc(func() {
		for i := len(locks) - 1; i >= 0; i-- {
			locks[i].unlockForChange()
		}
	})
}

func refreshRotatedUserRuntimeStateLocked(p *ProxyHandler, user *models.User, oldKey string, newKey string) {
	if p == nil || user == nil || user.ID == 0 {
		return
	}

	if user.OID == 0 {
		user.OID = user.ID
	}
	user.VirtualLevel = user.Level

	cacheKey := user.ID
	runtimeUser := cloneUserState(user)
	if value, ok := p.userCache.Load(cacheKey); ok {
		if cachedUser, ok := value.(*models.User); ok && cachedUser != nil {
			applyUserState(cachedUser, user)
			if cachedUser.OID == 0 {
				cachedUser.OID = cachedUser.ID
			}
			cachedUser.VirtualLevel = cachedUser.Level
			runtimeUser = cachedUser
		}
	}

	p.userCache.Store(cacheKey, runtimeUser)
	p.userTime.Store(cacheKey, time.Now())

	if oldKey != "" {
		p.keyToIDCache.Delete(oldKey)
	}
	if newKey != "" {
		p.rememberUserKey(newKey, user)
	}
}

type stagedUsageUpdate struct {
	update          repo.UpdateUsage
	dailyUsageDelta float64
}

var addUserLockedParentHook func(parent *models.User)
var updateUserLockedStateHook func(parent *models.User, user *models.User)

func buildUsageUpdate(p *ProxyHandler, userID uint, requests int, creditUsed float64) repo.UpdateUsage {
	date, month := p.currentUsagePeriod()
	return repo.UpdateUsage{
		UserID:            userID,
		Requests:          requests,
		Prompt:            0,
		Completion:        0,
		Reasoning:         0,
		CreditUsed:        creditUsed,
		Month:             month,
		Date:              date,
		Model:             "XAPI",
		Find:              0,
		PageN:             0,
		QueryN:            0,
		ImageN:            0,
		ImageCost:         0,
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}
}

func stageUserCreditDeduction(user *models.User, amount float64, p *ProxyHandler, staged *[]stagedUsageUpdate) bool {
	if user == nil || amount <= 0 || !conf.UserFilter {
		return false
	}

	user.CreditUsed += amount
	user.CreditBalance = models.UpdateBalance(user.CreditBalance, -amount, "Deduction")
	*staged = append(*staged, stagedUsageUpdate{
		update:          buildUsageUpdate(p, user.ID, 1, amount),
		dailyUsageDelta: amount,
	})
	return true
}

func flushStagedUsageUpdates(p *ProxyHandler, staged []stagedUsageUpdate) {
	for _, pending := range staged {
		if pending.dailyUsageDelta != 0 {
			p.addDailyUsageForDate(pending.update.Date, pending.dailyUsageDelta)
			p.triggerDailyUsageBaseline(pending.update.Date)
		}
		pending.update.UserDeleted = &p.getUserLock(pending.update.UserID).deleted
		p.usage.Updates <- pending.update
	}
}

func getBill(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateManagerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	parentUser := ctx.User

	query := r.URL.Query()
	var startDate, endDate string
	var startTime, endTime time.Time
	var ok bool

	endTime = time.Now()
	endDate = endTime.Format(conf.DateFormat)
	if days, err := strconv.Atoi(query.Get("days")); err == nil && days > 0 {
		startTime = endTime.AddDate(0, 0, -days)
		startDate = startTime.Format(conf.DateFormat)
	} else {
		startTime = endTime
		startDate = endDate
	}

	dateKeys := []string{"d", "date"}
	startKeys := []string{"s", "start", "start_date"}
	endKeys := []string{"e", "end", "end_date"}

	if date := getFirst(query, dateKeys, ""); date != "" {
		endTime, ok = parseDate(date)
		if !ok {
			http.Error(w, "Invalid date format. Please use YYYY-MM-DD format", http.StatusBadRequest)
			return
		}
		startTime = endTime
		startDate, endDate = date, date
	} else {
		startDate = getFirst(query, startKeys, startDate)
		endDate = getFirst(query, endKeys, endDate)

		startTime, ok = parseDate(startDate)
		if !ok {
			http.Error(w, "Invalid date format. Please use YYYY-MM-DD format", http.StatusBadRequest)
			return
		}

		endTime, ok = parseDate(endDate)
		if !ok {
			http.Error(w, "Invalid date format. Please use YYYY-MM-DD format", http.StatusBadRequest)
			return
		}
	}

	if endTime.Sub(startTime) > time.Hour*24*365*3 {
		startTime = endTime.AddDate(0, -36, 0)
	}

	userParam := getFirst(query, []string{"u", "user"}, "")
	combinedUsage := make(map[string]*repo.UserStats)
	var activeUsers []UsageUser
	foundUsers := false
	err = p.user.ForEachBillUserBatch(r.Context(), parentUser, func(users []models.User) error {
		foundUsers = true
		ids := make([]uint, len(users))
		for i := range users {
			ids[i] = users[i].ID
		}
		usageByUser, err := p.usage.GetUsersUsageRange(ids, startTime, endTime, conf.Redis)
		if err != nil {
			return err
		}
		activeUsers = append(activeUsers, aggregateUsageForBill(combinedUsage, users, usageByUser)...)
		return nil
	}, pickUserFilter(userParam)...)
	if err != nil {
		log.Printf("Failed to load bill for user %d: %v", parentUser.ID, err)
		http.Error(w, "Failed to load bill", http.StatusInternalServerError)
		return
	}
	if userParam != "" && !foundUsers {
		http.Error(w, "User not found", http.StatusNotFound)
		return
	}

	type OutputData struct {
		UsageData
		UsageUsers []UsageUser `json:"usage_users,omitempty"`
	}

	overall := transformUsageData(combinedUsage)
	finalizeBillUsers(activeUsers, overall)
	outputData := OutputData{
		UsageData:  overall,
		UsageUsers: activeUsers,
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(outputData); err != nil {
		http.Error(w, "Failed to generate JSON", http.StatusInternalServerError)
	}
}

func rotateSelfKey(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	user := ctx.User
	secretKey := ctx.SecretKey

	// 安全短语
	var rotateRequest RotateRequest

	if err := json.NewDecoder(r.Body).Decode(&rotateRequest); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}

	confirmAction := "SELF"
	if isRoot(user) {
		confirmAction = "ROOT"
	}

	// 验证安全短语
	confirm := time.Now().Format(conf.DateFormat) + "-ROTATE-" + confirmAction
	if rotateRequest.Confirm != confirm {
		http.Error(w, "Invalid confirmation phrase", http.StatusBadRequest)
		return
	}

	newKey := rotateRequest.Key
	if !xstring.IsValidKey(newKey, "sk-Xvs") {
		newKey = xcrypto.GenerateKey("sk-Xvs")
	}
	oldKey := secretKey

	oldPartialKey := oldKey[len(oldKey)-20:]
	newPartialKey := newKey[len(newKey)-20:]

	cooldownKey := selfKeyRotationCooldownKey(user.ID)
	cooldownAcquired, err := conf.Redis.SetIfAbsent(
		cooldownKey,
		time.Now().UTC().Format(time.RFC3339Nano),
		selfKeyRotationCooldown,
	)
	if err != nil {
		log.Printf("rotateSelfKey: failed to apply cooldown for user %d: %v", user.ID, err)
		http.Error(w, "Failed to apply key rotation cooldown", http.StatusInternalServerError)
		return
	}
	if !cooldownAcquired {
		w.Header().Set("Retry-After", strconv.Itoa(int(selfKeyRotationCooldown/time.Second)))
		http.Error(w, "API Key was regenerated recently. Please try again later.", http.StatusTooManyRequests)
		return
	}
	rotationPersisted := false
	defer func() {
		if rotationPersisted {
			return
		}
		if err := conf.Redis.Delete(cooldownKey); err != nil {
			log.Printf("rotateSelfKey: failed to release cooldown for user %d: %v", user.ID, err)
		}
	}()

	userMu := p.getUserLock(user.ID)
	userMu.lockForChange()
	userMuLocked := true
	defer func() {
		if userMuLocked {
			userMu.unlockForChange()
		}
	}()

	runtimeUser, _ := getUserFromCacheByID(user.ID, p)
	var rotatedUser *models.User
	err = p.user.WithUsersLockTx([]uint{user.ID}, func(tx *gorm.DB, lockedUsers map[uint]*models.User) error {
		lockedUser := lockedUsers[user.ID]
		if lockedUser == nil {
			return gorm.ErrRecordNotFound
		}

		p.mergeLatestUserUsageForLockedTx(lockedUser, runtimeUser)
		if lockedUser.PartialKey != oldPartialKey {
			return repo.ErrSecretKeyMismatch
		}

		decryptedSecretKey, err := xcrypto.Decrypt(lockedUser.SecretKey, oldKey)
		if err != nil {
			return err
		}
		if decryptedSecretKey != oldKey {
			return repo.ErrSecretKeyMismatch
		}

		decryptedKey, err := xcrypto.Decrypt(lockedUser.EncryptionKey, oldKey)
		if err != nil {
			return err
		}

		encryptedKey, err := xcrypto.Encrypt(decryptedKey, newKey)
		if err != nil {
			return err
		}
		encryptedSecretKey, err := xcrypto.Encrypt(newKey, newKey)
		if err != nil {
			return err
		}

		lockedUser.EncryptionKey = encryptedKey
		lockedUser.SecretKey = encryptedSecretKey
		lockedUser.PartialKey = newPartialKey
		lockedUser.UpdatedAt = time.Now()
		rotatedUser = cloneUserState(lockedUser)

		return p.user.UpdateUserInTx(tx, lockedUser)
	})
	if err != nil {
		if errors.Is(err, repo.ErrSecretKeyMismatch) {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		http.Error(w, "Failed to update user key", http.StatusInternalServerError)
		return
	}
	if rotatedUser == nil {
		http.Error(w, "Failed to update user key", http.StatusInternalServerError)
		return
	}
	rotationPersisted = true
	user = rotatedUser

	refreshRotatedUserRuntimeStateLocked(p, user, oldKey, newKey)
	if err := p.saveUserReplacingPartialLocked(user, oldPartialKey); err != nil {
		log.Printf("rotateSelfKey: failed to refresh Redis user cache for user %d: %v", user.ID, err)
	}

	// A reused suffix already indexes the new credential in Redis.
	if oldPartialKey != newPartialKey {
		addInvalidUser(oldKey, p)
	}
	delInvalidUser(newKey, p)

	userMu.unlockForChange()
	userMuLocked = false

	// 通知其他节点更新
	HandleUserChange(user.ID, p)

	// 邮件通知
	balance := models.CalculateBalance(user.CreditBalance)
	SendRotationEmail(p, user, user, newKey, balance)

	// 返回响应
	response := map[string]interface{}{
		"success": true,
		"message": "Self key rotated successfully",
		"rotate": map[string]interface{}{
			"action":    ActionRotateSelf,
			"id":        user.ID,
			"name":      user.Name,
			"email":     user.Email,
			"key":       newKey,
			"timestamp": time.Now(),
		},
	}

	p.setOperation(r, user, ActionRotateSelf, user, fmt.Sprintf("Self key rotated, old partial: %s, new partial: %s", oldPartialKey, newPartialKey))

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, "Error encoding JSON", http.StatusInternalServerError)
	}
}

// createNews handles news creation with proper permission checks
func createNews(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateManagerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	parentUser := ctx.User

	var newsReq NewsRequest
	if err := json.NewDecoder(r.Body).Decode(&newsReq); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if newsReq.Content == "" {
		http.Error(w, "Content is required", http.StatusBadRequest)
		return
	}

	// Create news object
	news := &News{
		Title:     newsReq.Title,
		Content:   newsReq.Content,
		CreatedAt: time.Now(),
		CreatedBy: fmt.Sprintf("%s %d", parentUser.Name, parentUser.ID),
	}

	var key string
	var expDays int
	var newsType string
	var targetDesc string

	// Parse path to determine news type
	if r.URL.Path == "/x-news" {
		// System news - only root or ywgx can create
		if !isRoot(parentUser) {
			http.Error(w, "Only root or ywgx can create system news", http.StatusForbidden)
			return
		}

		newsType = "sys"
		key = "news:sys"
		targetDesc = "all users"

		// Default 32 days for system news
		expDays = 32
		if newsReq.Days > 0 && newsReq.Days <= 32 {
			expDays = newsReq.Days
		}

	} else if identifier, found := strings.CutPrefix(r.URL.Path, "/x-news/"); found {
		// Targeted news
		if identifier == "" {
			http.Error(w, "Target identifier is required", http.StatusBadRequest)
			return
		}

		// Default 32 days for targeted news
		expDays = 32
		if newsReq.Days > 0 && newsReq.Days <= 32 {
			expDays = newsReq.Days
		}

		// Determine target type
		if id, err := strconv.Atoi(identifier); err == nil {
			// User ID target
			targetUser, err := p.user.Get(uint(id))
			if err != nil || targetUser == nil {
				http.Error(w, "Target user not found", http.StatusNotFound)
				return
			}

			// Check if parent is ancestor of target
			if !isAncestor(parentUser, targetUser) {
				http.Error(w, "You can only create news for your descendants", http.StatusForbidden)
				return
			}

			newsType = "user"
			key = fmt.Sprintf("news:user:%d", id)
			targetDesc = fmt.Sprintf("user %s (ID: %d)", targetUser.Name, id)

		} else if strings.HasPrefix(identifier, ".") {
			// Check if parent has authority over this DNA group
			if !strings.Contains(identifier, fmt.Sprintf(".%d.", parentUser.ID)) {
				http.Error(w, "You can only create news for your descendants", http.StatusForbidden)
				return
			}

			newsType = "dna"
			key = fmt.Sprintf("news:dna:%s", identifier)
			targetDesc = fmt.Sprintf("group %s", identifier)
		} else {
			// Username target
			targetUser, err := resolveManagedTargetUser(p, parentUser, identifier)
			if err != nil || targetUser == nil {
				http.Error(w, "Target user not found", http.StatusNotFound)
				return
			}

			// Check if parent is ancestor of target
			if !isAncestor(parentUser, targetUser) {
				http.Error(w, "You can only create news for your descendants", http.StatusForbidden)
				return
			}

			newsType = "user"
			key = fmt.Sprintf("news:user:%d", targetUser.ID)
			targetDesc = fmt.Sprintf("user %s", identifier)
		}
	} else {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}

	news.ExpiresAt = time.Now().Add(time.Duration(expDays) * 24 * time.Hour)

	// Save to cache (会自动处理超出限制的情况)
	if err := p.addNews(key, news); err != nil {
		http.Error(w, "Failed to save news", http.StatusInternalServerError)
		return
	}

	// Log operation
	p.setOperation(r, parentUser, "create_news", parentUser, fmt.Sprintf("Created %s news: %s (for %s)", newsType, news.Title, targetDesc))

	// Return response (简化返回内容)
	response := map[string]interface{}{
		"success": true,
		"news":    news,
		"message": fmt.Sprintf("%s news created successfully for %s", newsType, targetDesc),
		"type":    newsType,
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, "Failed to encode response", http.StatusInternalServerError)
		return
	}
}

// delNews handles news deletion - deletes ALL news for the target
func delNews(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateManagerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	parentUser := ctx.User

	var key string
	var authorized bool
	var newsType string
	var targetDesc string

	// Parse path to determine news type and authorization
	if r.URL.Path == "/x-news" {
		// System news - only root or admin can delete
		if isRoot(parentUser) {
			authorized = true
			key = "news:sys"
			newsType = "sys"
			targetDesc = "all users"
		}
	} else if identifier, found := strings.CutPrefix(r.URL.Path, "/x-news/"); found {
		if identifier == "" {
			http.Error(w, "Target identifier is required", http.StatusBadRequest)
			return
		}

		// Determine target type
		if id, err := strconv.Atoi(identifier); err == nil {
			// User ID target
			targetUser, err := p.user.Get(uint(id))
			if err == nil && targetUser != nil {
				if isAncestor(parentUser, targetUser) {
					authorized = true
					key = fmt.Sprintf("news:user:%d", id)
					newsType = "user"
					targetDesc = fmt.Sprintf("user ID %d", id)
				}
			}
		} else if strings.HasPrefix(identifier, ".") {
			// DNA target
			if strings.Contains(identifier, fmt.Sprintf(".%d.", parentUser.ID)) {
				authorized = true
				key = fmt.Sprintf("news:dna:%s", identifier)
				newsType = "dna"
				targetDesc = fmt.Sprintf("group %s", identifier)
			}
		} else {
			// Username target - convert to user ID
			targetUser, err := resolveManagedTargetUser(p, parentUser, identifier)
			if err == nil && targetUser != nil {
				if isAncestor(parentUser, targetUser) {
					authorized = true
					key = fmt.Sprintf("news:user:%d", targetUser.ID)
					newsType = "user"
					targetDesc = fmt.Sprintf("user %s", identifier)
				}
			}
		}
	}

	if !authorized {
		http.Error(w, "You don't have permission to delete this news", http.StatusForbidden)
		return
	}

	// Delete ALL news for this key
	err = p.delAllNews(key)
	if err != nil {
		http.Error(w, "Failed to delete news", http.StatusInternalServerError)
		return
	}

	// Log operation
	p.setOperation(r, parentUser, ActionCreateNews, parentUser, fmt.Sprintf("Deleted %s news (for %s)", newsType, targetDesc))

	response := map[string]interface{}{
		"success": true,
		"message": fmt.Sprintf("Deleted %s news items", newsType),
		"type":    newsType,
		"target":  targetDesc,
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, "Failed to encode response", http.StatusInternalServerError)
		return
	}
}

func updateNews(p *ProxyHandler, parentUser, user *models.User) {
	title := "Account Update"

	var contentParts []string
	contentParts = append(contentParts, fmt.Sprintf("Your account has been updated by %s at %s:", parentUser.Name, time.Now().Format(conf.DisplayFormat)))

	if user.CreditGranted != 0 {
		if user.CreditGranted > 0 {
			contentParts = append(contentParts, fmt.Sprintf("Credit Added: +%.2f", user.CreditGranted))
		} else {
			contentParts = append(contentParts, fmt.Sprintf("Credit Refunded: %.2f", user.CreditGranted))
		}
	} else {
		contentParts = append(contentParts, "Account settings updated")
	}

	news := &News{
		Title:     title,
		Content:   strings.Join(contentParts, "\n"),
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(1 * 24 * time.Hour),
		CreatedBy: fmt.Sprintf("%s %d", parentUser.Name, parentUser.ID),
	}

	key := fmt.Sprintf("news:user:%d", user.ID)
	if err := p.addNews(key, news); err != nil {
		fmt.Printf("Failed to add update notification: %v", err)
	}
}

func hasMaterialFundingChange(amount float64) bool {
	return math.Abs(amount) > 0.5
}

const maxRechargeOrderRefLength = 255

var rechargeOrderRefPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*$`)

type rechargeRequest struct {
	OrderRef      string
	CreditGranted float64
	RequestHash   string
}

// parseRechargeRequest validates the two payment-facing fields even when no
// idempotency reference is supplied. UpdateUser's legacy update map preserves
// input key casing, so accepting a case-insensitive spelling here would let the
// claim and the actual balance update observe different values.
func parseRechargeRequest(updates map[string]interface{}, parentUserID, targetUserID uint) (*rechargeRequest, float64, error) {
	var (
		orderRef      string
		orderRefFound bool
		creditGranted float64
		creditFound   bool
	)
	for field, value := range updates {
		switch {
		case strings.EqualFold(field, "ReferralOrderRef"):
			if field != "ReferralOrderRef" {
				return nil, 0, fmt.Errorf("ReferralOrderRef field name is case-sensitive")
			}
			ref, ok := value.(string)
			if !ok {
				return nil, 0, fmt.Errorf("ReferralOrderRef must be a string")
			}
			if ref != strings.TrimSpace(ref) || ref == "" {
				return nil, 0, fmt.Errorf("ReferralOrderRef must be non-empty and contain no surrounding whitespace")
			}
			if len(ref) > maxRechargeOrderRefLength || !rechargeOrderRefPattern.MatchString(ref) {
				return nil, 0, fmt.Errorf("ReferralOrderRef has an invalid format")
			}
			orderRef = ref
			orderRefFound = true
		case strings.EqualFold(field, "CreditGranted"):
			if field != "CreditGranted" {
				return nil, 0, fmt.Errorf("CreditGranted field name is case-sensitive")
			}
			amount, ok := value.(float64)
			if !ok || math.IsNaN(amount) || math.IsInf(amount, 0) {
				return nil, 0, fmt.Errorf("CreditGranted must be a finite number")
			}
			creditGranted = amount
			creditFound = true
		}
	}

	if !orderRefFound {
		return nil, creditGranted, nil
	}
	if !creditFound || creditGranted == 0 {
		return nil, 0, fmt.Errorf("ReferralOrderRef requires a non-zero CreditGranted")
	}

	canonical, err := json.Marshal(struct {
		ParentUserID uint                   `json:"parent_user_id"`
		TargetUserID uint                   `json:"target_user_id"`
		Updates      map[string]interface{} `json:"updates"`
	}{
		ParentUserID: parentUserID,
		TargetUserID: targetUserID,
		Updates:      updates,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("failed to canonicalize recharge request: %w", err)
	}
	requestHash := sha256.Sum256(canonical)
	return &rechargeRequest{
		OrderRef:      orderRef,
		CreditGranted: creditGranted,
		RequestHash:   fmt.Sprintf("%x", requestHash),
	}, creditGranted, nil
}

func rechargeOrderRefTag(orderRef string) string {
	return "[order:" + orderRef + "]"
}

// creditBucketHasOrderRef is used only to migrate orders committed by the
// pre-ledger implementation. New requests are deduplicated exclusively by the
// transactional recharge_ledgers row.
func creditBucketHasOrderRef(credits models.CreditBalance, orderRef string) bool {
	tag := rechargeOrderRefTag(orderRef)
	for _, credit := range credits {
		if strings.Contains(credit.Reference, tag) {
			return true
		}
	}
	return false
}

func writeDuplicateRechargeResponse(w http.ResponseWriter, userID uint) {
	response := map[string]interface{}{
		"Action":    "update",
		"Duplicate": true,
		"User": map[string]interface{}{
			"ID":      userID,
			"Updates": map[string]interface{}{},
		},
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, "Error encoding JSON", http.StatusInternalServerError)
	}
}

func addReferralRewardBalance(credits models.CreditBalance, amount float64, reference string, expiry time.Time) models.CreditBalance {
	if expiry.IsZero() {
		return models.UpdateBalance(credits, amount, reference)
	}
	return models.UpdateBalance(credits, amount, reference, expiry)
}

func resumeSuspendedUserIfBalanceRecovered(user *models.User, balance float64) bool {
	if user == nil || !user.Status || !user.Suspended || balance <= conf.BalanceLimit {
		return false
	}
	user.Suspended = false
	return true
}

// Inherit once from the locked parent. A concurrent package change or ACL
// restriction must apply to both the new account and its initial funding.
func inheritChildPolicy(user, parent *models.User) {
	user.PID, user.OID = parent.ID, parent.OID
	user.DNA = fmt.Sprintf("%s%d.", parent.DNA, parent.ID)
	user.QRCode = parent.QRCode
	user.Level, user.VirtualLevel = parent.Level, parent.Level
	user.Gear, user.Role = parent.Gear, parent.Role
	user.Rates = max(user.Rates, parent.Rates)
	user.DailyLimit = parent.DailyLimit
	if isOwner(parent) {
		user.Factor = max(user.Factor, parent.Factor)
		user.UserLimit = clampConfiguredUserLimit(user.UserLimit, conf.MaxUserLimit)
	} else {
		user.Factor = parent.Factor
		user.UserLimit = clampConfiguredUserLimit(user.UserLimit, parent.UserLimit)
	}
	if shouldFreezeChildUserLimit(parent) {
		user.UserLimit = 0
	}
	inheritLimit := func(requested, limit int64) int64 {
		if requested < 1 {
			return limit
		}
		return min(requested, limit)
	}
	user.RPM = inheritLimit(user.RPM, parent.RPM)
	user.RPH = inheritLimit(user.RPH, parent.RPH)
	user.RPD = inheritLimit(user.RPD, parent.RPD)
	user.TPM = inheritLimit(user.TPM, parent.TPM)
	user.TPH = inheritLimit(user.TPH, parent.TPH)
	user.TPD = inheritLimit(user.TPD, parent.TPD)

	user.Resources = maps.Clone(parent.Resources)
	user.AllowIPs = maps.Clone(parent.AllowIPs)
	user.AllowModels = maps.Clone(parent.AllowModels)
	user.ModelLimits = maps.Clone(parent.ModelLimits)
	user.AllowLevels = maps.Clone(parent.AllowLevels)
	user.ModelMapper = maps.Clone(parent.ModelMapper)
	user.LevelMapper = maps.Clone(parent.LevelMapper)
}

func AddUser(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateSubUserCreateRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	parentUser := ctx.User
	parentKey := ctx.SecretKey

	var user models.User
	err = json.NewDecoder(r.Body).Decode(&user)
	if err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	// Server-managed fields never come from the request.
	user.ID, user.UserN, user.Requests, user.CreditUsed = 0, 0, 0, 0
	user.CreatedAt, user.UpdatedAt = time.Time{}, time.Time{}
	user.ReferrerID, user.ReferralRewardedAt = 0, nil

	if !xstring.IsValidEmail(user.Email) {
		http.Error(w, "Invalid email address", http.StatusBadRequest)
		return
	}

	if strings.TrimSpace(user.Name) == "" {
		user.Name = generateSystemName(childAccountNamePrefix, p)
	}

	if !xstring.IsValidKey(user.SecretKey, "sk-Xvs") {
		user.SecretKey = xcrypto.GenerateKey("sk-Xvs")
	}

	if !xstring.IsValidName(user.Name) {
		http.Error(w, "Name: 4-63 chars, at least 1 letters", http.StatusBadRequest)
		return
	}

	isTaken, err := p.user.IsNameOrEmailTaken(user.Name, user.Email, 0)
	if err != nil {
		http.Error(w, "Error checking name or email availability", http.StatusInternalServerError)
		return
	}
	if isTaken {
		http.Error(w, "User already exists", http.StatusConflict)
		return
	}

	user.CreditGranted = min(user.CreditGranted, conf.MaxCreditLimit)
	if user.CreditGranted < conf.UserMinBalance {
		user.CreditGranted = conf.UserMinBalance
	}
	requestedFunding, requestedFundingProvided, err := resolveRequestedFundingType(user.FundingType)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := ensureFundingRequestAllowed(parentUser, requestedFundingProvided); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}

	user.Status = true
	user.Suspended = false

	// 子账号默认账号别名
	if !xstring.IsValidName(user.Alias) {
		user.Alias = defaultAliasFromEmail(user.Email, user.Name)
	}

	// 子账号默认账单邮箱
	if !xstring.IsValidEmails(user.BillingEmail) {
		user.BillingEmail = user.Email
	}

	// 发票抬头是用户自己的默认资料，不随父子账号关系传递。
	user.InvoiceInfo = models.InvoiceInfo{}

	// 传递信封加密的密钥
	encryptionKey, err := xcrypto.Decrypt(parentUser.EncryptionKey, parentKey)
	if err != nil {
		http.Error(w, "Failed to decrypt key.", http.StatusInternalServerError)
		return
	}

	encryptedKey, err := xcrypto.Encrypt(encryptionKey, user.SecretKey)
	if err != nil {
		http.Error(w, "Failed to encrypt key.", http.StatusInternalServerError)
		return
	}
	user.EncryptionKey = encryptedKey

	user.PublicKey = xcrypto.GenerateKey("pk-Xvs", 32)

	user.ChargeAmount = user.CreditGranted
	refreshUserTierFromChargeAmount(&user)
	userBalance := user.CreditGranted
	user.HardLimit = min(math.Ceil(userBalance/100)*100000, conf.MaxCreditLimit)
	user.SoftLimit = user.HardLimit * 0.8

	unlockParent := lockUserMutexesInOrder(p, []uint{parentUser.ID})
	defer unlockParent()
	cachedParent := userForLockedMutation(p, parentUser)
	secretKey := user.SecretKey
	var usageBaselineParent *models.User
	var expiry time.Time
	errSubUserLimitReached := errors.New("sub-user limit reached")
	errInsufficientBalance := errors.New("insufficient balance")
	errInvalidParentState := errors.New("invalid parent state")
	err = p.user.WithParentLockTx(parentUser.ID, func(tx *gorm.DB, lockedParent *models.User) error {
		p.mergeLatestUserUsageForLockedTx(lockedParent, cachedParent)
		usageBaselineParent = cloneUserScalars(lockedParent)
		if addUserLockedParentHook != nil {
			addUserLockedParentHook(lockedParent)
		}

		lockedUserN, err := p.user.CountByPIDInTx(tx, lockedParent.ID)
		if err != nil {
			return err
		}
		if !isRoot(lockedParent) && lockedUserN >= lockedParent.UserLimit {
			return errSubUserLimitReached
		}
		if !canMutateLockedUser(ctx.User, lockedParent, true) {
			return errManagementAccessDenied
		}
		lockedParent.UserN = lockedUserN + 1
		inheritChildPolicy(&user, lockedParent)

		initialFundingReference := "InitialFunding from " + lockedParent.Name
		if requestedFundingProvided {
			initialFundingReference = applyFundingReference(initialFundingReference, requestedFunding)
		}
		lockedParent.CreditGranted = 0
		if isOwner(lockedParent) {
			now := time.Now()
			expiry = now.AddDate(1, 0, 0)
			if user.CreditGranted > 100000000 {
				expiry = now.AddDate(100, 0, 0)
			}
			user.CreditBalance = models.CreditBalance{{
				Amount: user.CreditGranted, Balance: user.CreditGranted,
				Reference: initialFundingReference, GrantedAt: now, ExpiresAt: expiry,
			}}
		} else {
			if lockedParent.Rates <= 0 || len(lockedParent.CreditBalance) == 0 {
				return errInvalidParentState
			}

			parentBalance := models.CalculateBalance(lockedParent.CreditBalance)
			if user.CreditGranted > parentBalance*user.Rates/lockedParent.Rates {
				return errInsufficientBalance
			}

			lockedParent.CreditGranted = -user.CreditGranted / user.Rates * lockedParent.Rates
			transferFn := batchCreditTransferFn(requestedFunding, requestedFundingProvided)
			updatedParentCreditBalance, transferredCredits, transferErr := transferFn(
				lockedParent.CreditBalance,
				-lockedParent.CreditGranted,
				user.Rates/lockedParent.Rates,
				initialFundingReference,
			)
			if errors.Is(transferErr, models.ErrInsufficientTransferBalance) {
				return errInsufficientBalance
			}
			if transferErr != nil {
				return errInvalidParentState
			}

			lockedParent.CreditBalance = updatedParentCreditBalance
			user.CreditBalance = transferredCredits
			expiry = models.CommonCreditExpiry(transferredCredits)
		}

		lockedParent.UpdatedAt = time.Now()
		parentUpdates := map[string]interface{}{
			"user_n":         lockedParent.UserN,
			"credit_granted": lockedParent.CreditGranted,
			"credit_balance": lockedParent.CreditBalance,
			"credit_used":    usageBaselineParent.CreditUsed,
			"requests":       usageBaselineParent.Requests,
			"updated_at":     lockedParent.UpdatedAt,
		}
		if err := tx.Model(&models.User{}).Where("id = ?", lockedParent.ID).Updates(parentUpdates).Error; err != nil {
			return err
		}

		parentUser = lockedParent
		return p.user.AddInTx(tx, &user)
	})
	if err != nil {
		if errors.Is(err, errManagementAccessDenied) {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if errors.Is(err, errSubUserLimitReached) {
			http.Error(w, "Sub-user limit reached", http.StatusForbidden)
			return
		}
		if errors.Is(err, errInsufficientBalance) {
			http.Error(w, "Insufficient balance", http.StatusForbidden)
			return
		}
		if errors.Is(err, errInvalidParentState) {
			http.Error(w, "Invalid parent state", http.StatusBadRequest)
			return
		}
		http.Error(w, "Error creating user", http.StatusInternalServerError)
		return
	}
	publishParentAfterChildChange(p, parentUser, usageBaselineParent, cachedParent)
	unlockParent()

	p.setOperation(r, parentUser, ActionAddUser, &user, fmt.Sprintf("Created user with email: %s, rates: %.2f, granted: %.2f", user.Email, user.Rates, user.CreditGranted))
	HandleUserChange(parentUser.ID, p)
	delInvalidUser(secretKey, p)
	HandleUserChange(user.ID, p)

	SendWelcomeEmail(p, &user, userBalance, secretKey)

	if hasMaterialFundingChange(parentUser.CreditGranted) {
		parentBalance := models.CalculateBalance(parentUser.CreditBalance)
		reference := fmt.Sprintf("Recharge to %s [%s] [%s]", user.Name, user.Email, time.Now().Format(conf.TimeFormat))
		SendFundedEmail(p, parentUser, parentUser.CreditGranted, parentBalance, expiry, reference)
	}

	// 子账号数据
	updates := map[string]interface{}{
		"Level":         user.Level,
		"Tier":          user.Tier,
		"Name":          user.Name,
		"Gear":          user.Gear,
		"Role":          user.Role,
		"Email":         user.Email,
		"Rates":         user.Rates,
		"DailyLimit":    user.DailyLimit,
		"HardLimit":     user.HardLimit,
		"SoftLimit":     user.SoftLimit,
		"RPM":           user.RPM,
		"RPH":           user.RPH,
		"RPD":           user.RPD,
		"TPM":           user.TPM,
		"TPH":           user.TPH,
		"TPD":           user.TPD,
		"CreditBalance": user.CreditBalance,
		"CreditGranted": user.CreditGranted,
		"ChargeAmount":  user.ChargeAmount,
		"UserLimit":     user.UserLimit,
		"UserN":         0,
		"Alias":         user.Alias,
		"BillingEmail":  user.BillingEmail,
		"Resources":     user.Resources,
		"AllowIPs":      user.AllowIPs,
		"AllowModels":   user.AllowModels,
		"AllowLevels":   user.AllowLevels,
		"ModelLimits":   user.ModelLimits,
	}

	response := map[string]interface{}{
		"Action": "add",
		"User": map[string]interface{}{
			"ID":        user.ID,
			"SecretKey": secretKey,
			"Updates":   updates,
		},
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, "Error encoding JSON", http.StatusInternalServerError)
	}
}

func UpdateUser(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	parentUser := ctx.User
	currentBalance := ctx.Balance

	identifier, err := getUserIdentifierFromRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// 检查是否自我更新
	isSelfUpdate := false
	var id int
	id, err = strconv.Atoi(identifier)
	if err == nil {
		if uint(id) == parentUser.ID {
			isSelfUpdate = true
		}
	} else {
		if identifier == parentUser.Name {
			isSelfUpdate = true
		}
	}

	var user *models.User
	if isSelfUpdate {
		user = parentUser
	} else {
		if allowed, reason := canManageUserTree(parentUser, currentBalance); !allowed {
			http.Error(w, reason, http.StatusForbidden)
			return
		}

		// 从 DB 读取 user 数据,非实时数据
		user, err = resolveManagedTargetUser(p, parentUser, identifier)
		if errors.Is(err, repo.ErrUserNotFound) || user == nil {
			http.Error(w, "User not found", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, "Error getting user", http.StatusInternalServerError)
			return
		}

		if !isAncestor(parentUser, user) {
			p.deductUserCredit(parentUser, conf.XAPIFee)
			HandleUserChange(parentUser.ID, p)
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
	}

	updates, duplicate, err := decodeUniqueUpdateFields(r.Body)
	if duplicate != "" {
		http.Error(w, "Duplicate field: "+duplicate, http.StatusBadRequest)
		return
	}
	if err != nil || len(updates) == 0 {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	userFields := map[string]bool{
		"email": true, "dailylimit": true, "hardlimit": true, "softlimit": true, "rpm": true, "rph": true, "rpd": true, "tpm": true, "tph": true, "tpd": true, "userlimit": true, "rates": true, "status": true, "suspended": true, "creditgranted": true, "alias": true, "billingemail": true, "invoiceinfo": true, "days": true, "daysexplicit": true, "resources": true, "allowips": true, "allowmodels": true, "allowlevels": true, "modelmapper": true, "qrcode": true, "modellimits": true, "gear": true, "fundingtype": true, "scope": true, "dryrun": true,
	}
	rawScope, scopeProvided := popUpdateField(updates, "Scope")
	if scopeProvided && rawScope == nil {
		http.Error(w, "Invalid Scope", http.StatusBadRequest)
		return
	}
	resourceScope, err := normalizeResourceUpdateScope(rawScope)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rawDryRun, dryRunProvided := popUpdateField(updates, "DryRun")
	dryRun := false
	if dryRunProvided {
		var ok bool
		dryRun, ok = rawDryRun.(bool)
		if !ok {
			http.Error(w, "Invalid DryRun", http.StatusBadRequest)
			return
		}
	}
	selfServiceOnly := false
	if isSelfUpdate {
		// Non-owner accounts must never widen their own permissions through the
		// generic self-update path, even if they can manage descendants.
		if !isOwner(parentUser) {
			selfServiceOnly = true
		} else if allowed, _ := canManageUserTree(parentUser, currentBalance); !allowed {
			selfServiceOnly = true
		}
	}
	if isOwner(parentUser) {
		userFields["level"] = true
		userFields["role"] = true
		userFields["factor"] = true
		userFields["levelmapper"] = true
	}
	if isRoot(parentUser) {
		userFields["dna"] = true
		userFields["parentid"] = true
		userFields["creditused"] = true
		userFields["chargeamount"] = true
		userFields["xcredit"] = true
		userFields["plantype"] = true
		userFields["subscriptionreset"] = true
		userFields["profilereset"] = true
		userFields["subscriptionunitcredit"] = true
		userFields["subscriptiondurationdays"] = true
		userFields["referralorderref"] = true
		userFields["fulfillmentsource"] = true
		userFields["expectedcurrentlevel"] = true
	}
	for field := range updates {
		lowerField := strings.ToLower(field)
		if _, ok := userFields[lowerField]; !ok {
			http.Error(w, "Unknown field: "+field, http.StatusBadRequest)
			return
		}
		if isSelfUpdate && (lowerField == "status" || lowerField == "suspended") {
			http.Error(w, "Forbidden field for self update: "+field, http.StatusForbidden)
			return
		}
		if lowerField == "invoiceinfo" && !isSelfUpdate {
			http.Error(w, "InvoiceInfo can only be updated by the account itself", http.StatusForbidden)
			return
		}
		if selfServiceOnly {
			if resourceScope == resourceUpdateScopeDescendants && (lowerField == "resources" || lowerField == "allowmodels" || lowerField == "scope" || lowerField == "dryrun") {
				continue
			}
			if _, ok := selfServiceUpdatableFields[lowerField]; !ok {
				http.Error(w, "Forbidden field for self update: "+field, http.StatusForbidden)
				return
			}
		}
	}

	if scopeProvided || dryRunProvided || resourceScope != resourceUpdateScopeSelf {
		rawResources, resourcesFound := popUpdateField(updates, "Resources")
		rawAllowModels, modelsFound := popUpdateField(updates, "AllowModels")
		commands := scopedPermissionCommands{
			UpdateResources: resourcesFound,
			UpdateModels:    modelsFound,
		}
		if !resourcesFound && !modelsFound {
			http.Error(w, "Resources or AllowModels is required for scoped updates", http.StatusBadRequest)
			return
		}
		if resourcesFound {
			resources, valid := rawResources.(string)
			if !valid || strings.TrimSpace(resources) == "" {
				http.Error(w, "Invalid Resources", http.StatusBadRequest)
				return
			}
			commands.Resources = resources
		}
		if modelsFound {
			allowModels, valid := rawAllowModels.(string)
			if !valid || strings.TrimSpace(allowModels) == "" {
				http.Error(w, "Invalid AllowModels", http.StatusBadRequest)
				return
			}
			commands.AllowModels = allowModels
		}
		if len(updates) != 0 {
			http.Error(w, "Scoped updates only support Resources and AllowModels", http.StatusBadRequest)
			return
		}
		updatePermissionsWithScope(w, r, p, parentUser, user, commands, resourceScope, dryRun)
		return
	}
	if len(updates) == 0 {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	targetParentID := parentUser.ID
	targetUserID := user.ID
	recharge, requestedCreditGranted, err := parseRechargeRequest(updates, targetParentID, targetUserID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	daysExplicit, daysExplicitProvided, err := boolFlagFromUpdates(updates, "DaysExplicit")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var daysExplicitOverride *bool
	if daysExplicitProvided {
		daysExplicitOverride = &daysExplicit
	}
	// Consume the payment-worker-only marker after the recharge hash has been
	// calculated. Keeping it in the hash makes retries with a different source
	// marker a durable order conflict, while removing it prevents persistence as
	// a user model field.
	systemSubscriptionSourceProvided, err := parseSystemSubscriptionFulfillment(updates, parentUser)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if systemSubscriptionSourceProvided {
		if err := rejectSystemSubscriptionSensitiveUpdates(updates); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	expectedCurrentLevel, expectedCurrentLevelProvided, err := parseExpectedCurrentLevel(updates)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if expectedCurrentLevelProvided && !systemSubscriptionSourceProvided {
		http.Error(w, "ExpectedCurrentLevel requires FulfillmentSource", http.StatusBadRequest)
		return
	}
	requestedSubscriptionLevel, subscriptionLevelProvided, err := parseExplicitSubscriptionLevel(updates)
	if err != nil && systemSubscriptionSourceProvided {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	referralOrderRef := ""
	if recharge != nil {
		referralOrderRef = recharge.OrderRef
	}
	referralReferrerID := uint(0)
	if conf.ReferralRewardRate > 0 && referralOrderRef != "" && requestedCreditGranted > 0 && !isSelfUpdate && user.ReferrerID != 0 {
		referralReferrerID = user.ReferrerID
	}

	var (
		saveCacheDate      string
		saveCacheMonth     string
		needSaveCache      bool
		parentNeedsPersist bool
		pendingNews        bool
		cancelUserTimer    bool
		stagedUsageUpdates []stagedUsageUpdate
		// Filled only after a successful, non-duplicate transaction. The before
		// snapshot is cloned inside the row lock and never aliases live balance
		// buckets.
		pendingSubscriptionLevelReset   *subscriptionLevelResetEvent
		subscriptionLevelResetBefore    *models.User
		subscriptionLevelResetRequested bool
		lockedUserBeforeWorkingUpdate   *models.User
	)

	defer func() {
		if needSaveCache && saveCacheDate != "" && saveCacheMonth != "" {
			p.SaveUserCache(saveCacheDate, saveCacheMonth)
		}
	}()

	// 🔒 获取锁，保护并发修改
	runtimeLockIDs := []uint{targetUserID}
	if !isSelfUpdate {
		runtimeLockIDs = append(runtimeLockIDs, targetParentID)
	}
	if referralReferrerID != 0 {
		runtimeLockIDs = append(runtimeLockIDs, referralReferrerID)
	}
	unlockRuntimeUsers := lockUserMutexesInOrder(p, runtimeLockIDs)
	defer unlockRuntimeUsers()

	cachedParentUser := userForLockedMutation(p, parentUser)
	cachedUser := cachedParentUser
	if !isSelfUpdate {
		cachedUser = userForLockedMutation(p, user)
	}
	var cachedReferrerUser *models.User
	if referralReferrerID != 0 && referralReferrerID != targetUserID && referralReferrerID != targetParentID {
		cachedReferrerUser, _ = getUserFromCacheByID(referralReferrerID, p)
	}

	var expiry time.Time
	var reference string
	var userBalance, parentBalance float64
	var usageBaselineUser *models.User
	var usageBaselineParent *models.User
	var usageBaselineReferrer *models.User
	var referrerUser *models.User
	var referralRewardAmount float64
	var referralRewardExpiry time.Time
	var referralRewardApplied bool
	var legacyRechargeDuplicate bool
	errResponseHandled := errors.New("update user response handled")
	errRechargeDuplicate := errors.New("recharge already committed")
	errRechargeConflict := errors.New("recharge order parameters conflict")
	failUpdateUser := func(status int, message string) error {
		http.Error(w, message, status)
		return errResponseHandled
	}
	applyWorkingUpdate := func(tx *gorm.DB) error {
		if isSelfUpdate {
			stageUserCreditDeduction(parentUser, conf.XAPIFee, p, &stagedUsageUpdates)
		}

		user.CreditGranted = 0
		parentUser.CreditGranted = 0
		if newCreditGranted, ok := updates["CreditGranted"].(float64); ok && newCreditGranted != 0 {
			user.CreditGranted = min(newCreditGranted, conf.MaxCreditLimit)
			if newCreditGranted < 0 {
				now := time.Now()
				saveCacheDate = now.Format(conf.DateFormat)
				saveCacheMonth = now.Format(conf.MonthFormat)
				needSaveCache = true
			}
		}

		var newEmail string
		var emailUpdated bool

		if email, ok := updates["Email"].(string); ok && xstring.IsValidEmail(email) {
			newEmail = email
			emailUpdated = true
		}

		if emailUpdated {
			isTaken, err := repo.NewUserRepository(tx).IsNameOrEmailTaken(user.Name, newEmail, user.ID)
			if err != nil {
				return failUpdateUser(http.StatusInternalServerError, "Error checking name or email availability")
			}
			if isTaken {
				return failUpdateUser(http.StatusConflict, "User name or email already exists")
			}

			user.Email = newEmail
		}

		if newQRCode, ok := updates["QRCode"].(string); ok {
			newQRCode = strings.TrimSpace(newQRCode)
			if newQRCode == "" {
				user.QRCode = ""
			} else if xstring.IsURL(newQRCode) {
				user.QRCode = newQRCode
			} else {
				return failUpdateUser(http.StatusBadRequest, "Invalid QRCode URL: must be an https image URL")
			}
		}
		if newAlias, ok := updates["Alias"].(string); ok {
			if xstring.IsValidName(newAlias) {
				user.Alias = newAlias
			}
		}
		if newBillingEmail, ok := updates["BillingEmail"].(string); ok {
			if xstring.IsValidEmails(newBillingEmail) {
				user.BillingEmail = newBillingEmail
			}
		}
		if rawInvoiceInfo, ok := updates["InvoiceInfo"]; ok {
			invoiceInfo, err := sanitizeInvoiceInfo(rawInvoiceInfo)
			if err != nil {
				return failUpdateUser(http.StatusBadRequest, err.Error())
			}
			user.InvoiceInfo = invoiceInfo
		}
		suspendedProvided := false
		if newSuspended, ok := updates["Suspended"].(bool); ok {
			user.Suspended = newSuspended
			suspendedProvided = true
		}

		var days float64
		planType := ""
		if v, ok := updates["PlanType"].(string); ok {
			planType = strings.ToLower(strings.TrimSpace(v))
			delete(updates, "PlanType")
		}
		requestedFunding, requestedFundingProvided, err := parseRequestedFundingTypeFromUpdates(updates)
		if err != nil {
			return failUpdateUser(http.StatusBadRequest, err.Error())
		}
		if err := ensureFundingRequestAllowed(parentUser, requestedFundingProvided); err != nil {
			return failUpdateUser(http.StatusForbidden, err.Error())
		}
		if systemSubscriptionSourceProvided {
			// A source marker is accepted only for a positive, order-backed
			// subscription fulfillment carrying an explicit target Level. This
			// keeps manual Level edits, PAYG orders, and refund restores outside
			// the destructive reset path.
			if !isRoot(parentUser) || recharge == nil || referralOrderRef == "" || requestedCreditGranted <= 0 || user.CreditGranted <= 0 {
				return failUpdateUser(http.StatusBadRequest, "FulfillmentSource requires a positive subscription order")
			}
			if !subscriptionLevelProvided {
				return failUpdateUser(http.StatusBadRequest, "FulfillmentSource requires an explicit Level")
			}
			if requestedSubscriptionLevel <= 0 {
				return failUpdateUser(http.StatusBadRequest, "FulfillmentSource requires a positive Level")
			}
			if planType != "" && !isSubscriptionPlanType(planType) {
				return failUpdateUser(http.StatusBadRequest, "FulfillmentSource requires subscription PlanType")
			}
			if !shouldUseSubscriptionReference(planType, requestedFunding, requestedFundingProvided) {
				return failUpdateUser(http.StatusBadRequest, "FulfillmentSource requires subscription funding")
			}
			if user.Level != requestedSubscriptionLevel {
				subscriptionLevelResetRequested = true
				if lockedUserBeforeWorkingUpdate != nil {
					subscriptionLevelResetBefore = cloneUserState(lockedUserBeforeWorkingUpdate)
				} else {
					subscriptionLevelResetBefore = cloneUserState(user)
				}
			}
		}
		subscriptionUnitCredit := conf.MonthlyUserCredit
		subscriptionDurationDays := 31.0
		if v, ok := updates["SubscriptionUnitCredit"].(float64); ok && v > 0 {
			subscriptionUnitCredit = v
		}
		if v, ok := updates["SubscriptionDurationDays"].(float64); ok && v > 0 {
			subscriptionDurationDays = v
		}
		delete(updates, "SubscriptionUnitCredit")
		delete(updates, "SubscriptionDurationDays")
		if subscriptionUnitCredit <= 0 {
			subscriptionUnitCredit = conf.MonthlyUserCredit
		}
		if subscriptionUnitCredit <= 0 {
			subscriptionUnitCredit = 1
		}
		if subscriptionDurationDays <= 0 {
			subscriptionDurationDays = 31
		}
		oldRates := user.Rates
		creditBalanceScaled := false
		scaleUserCreditBalance := func() {
			if creditBalanceScaled {
				return
			}
			// 新费率需要联动子账号余额更新,将子账号原有余额以新费率折算。
			if !xmath.IsEqual(user.Rates, oldRates) {
				for i := range user.CreditBalance {
					user.CreditBalance[i].Amount *= user.Rates / oldRates
					user.CreditBalance[i].Balance *= user.Rates / oldRates
				}
			}
			creditBalanceScaled = true
		}
		buildUserFundingReference := func() string {
			ref := fmt.Sprintf("Refund to %s [%s]", parentUser.Name, time.Now().Format(conf.TimeFormat))
			if user.CreditGranted > 0 {
				ref = fmt.Sprintf("Recharge through %s [%s]", parentUser.Name, time.Now().Format(conf.TimeFormat))
			}
			if shouldUseSubscriptionReference(planType, requestedFunding, requestedFundingProvided) {
				ref = "[SUB] " + ref
			}
			if referralOrderRef != "" {
				// 把网关订单号固化进 credit bucket，作为对账凭证与幂等二次防线。
				ref += " " + rechargeOrderRefTag(referralOrderRef)
			}
			return ref
		}
		finalizeUserCreditChange := func() {
			pendingNews = true

			// 根据累计充值额度更新账号等级
			if !isSelfUpdate {
				user.ChargeAmount += user.CreditGranted
				if models.CalculateBalance(user.CreditBalance) > 0 {
					user.ChargeAmount = max(user.CreditUsed, user.ChargeAmount)
				}
				switch {
				case user.ChargeAmount > 100000000000:
					user.Tier = 10
				case user.ChargeAmount > 10000000000:
					user.Tier = 9
				case user.ChargeAmount > 1000000000:
					user.Tier = 8
				case user.ChargeAmount > 100000000:
					user.Tier = 7
				case user.ChargeAmount > 10000000:
					user.Tier = 6
				case user.ChargeAmount > 1000000:
					user.Tier = 5
				case user.ChargeAmount > 100000:
					user.Tier = 4
				case user.ChargeAmount > 10000:
					user.Tier = 3
				case user.ChargeAmount > 1000:
					user.Tier = 2
				case user.ChargeAmount > 10:
					user.Tier = 1
				}
			}
		}
		updateBalances := func() {
			scaleUserCreditBalance()
			reference = buildUserFundingReference()
			if requestedFundingProvided && user.CreditGranted < 0 {
				user.CreditBalance = models.UpdateBalanceByFunding(user.CreditBalance, user.CreditGranted, reference, requestedFunding)
			} else {
				user.CreditBalance = models.UpdateBalance(user.CreditBalance, user.CreditGranted, reference, expiry)
			}
			finalizeUserCreditChange()
		}

		parentBalance = models.CalculateBalance(parentUser.CreditBalance)

		// userMu 已经在上面定义并锁定，这里直接使用
		resetAllowIPs(user.AllowIPs)
		resetResources(user.Resources)
		resetAllowModels(user.AllowModels)
		resetModelMapperFor(user.OID, user.ModelMapper)
		ownerLevels := p.getOwnerLevelsSnapshot(user.OID)
		resetLevelMapperFor(user.OID, user.LevelMapper, ownerLevels)

		// detect subscription reset flag (for upgrade scenarios)
		resetRequested := false
		if v, ok := updates["SubscriptionReset"].(bool); ok {
			resetRequested = v
			delete(updates, "SubscriptionReset")
		}
		profileResetRequested, profileResetProvided, err := boolFlagFromUpdates(updates, "ProfileReset")
		if err != nil {
			return failUpdateUser(http.StatusBadRequest, err.Error())
		}
		if subscriptionLevelResetRequested {
			// A subscription Level transition clears the whole positive balance
			// but keeps any debt. Do not touch CreditUsed/ChargeAmount/Tier or any
			// account policy fields; the existing subscription grant is applied
			// immediately below in the same database transaction.
			user.CreditBalance = models.RetainDebtBuckets(user.CreditBalance)
		}

		if !isOwner(parentUser) {
			// A sub-account follows its parent's Level below and never outranks
			// the parent's Gear. Credit does not cross a Level boundary: when this
			// update moves the account onto the parent's Level, its positive
			// balance is cleared first, and it cannot be returned to the parent.
			if !isSelfUpdate && user.Level != parentUser.Level {
				if user.CreditGranted < 0 {
					return failUpdateUser(http.StatusForbidden, "Sub-user is on a different Level; its balance cannot be returned")
				}
				user.CreditBalance = models.RetainDebtBuckets(user.CreditBalance)
			}
			user.Gear = min(user.Gear, parentUser.Gear)

			isSubscription := isSubscriptionPlanType(planType)
			isProfileResetAllowed := isProfileResetPlanType(planType)
			if isSubscription {
				// Subscription grants retain their plan/renewal expiry policy. The
				// source-bucket inheritance rule below applies only to ordinary PAYG
				// delegated funding.
				if profileResetRequested {
					user.CreditBalance = models.RetainDebtBuckets(user.CreditBalance)
				} else if resetRequested {
					// Clear only subscription credits; keep pay-as-you-go balance
					user.CreditBalance = dropSubscriptionCredits(user.CreditBalance)
				}
				user.CreditGranted = math.Ceil(max(user.CreditGranted, 0)/subscriptionUnitCredit) * subscriptionUnitCredit
				days = min(math.Floor(user.CreditGranted/subscriptionUnitCredit)*subscriptionDurationDays, float64(conf.MaxDaysToAdd))

				now := time.Now()
				baseExpiry := subscriptionRenewalBaseExpiry(user.CreditBalance, subscriptionUnitCredit, subscriptionDurationDays, now)
				expiresAt := baseExpiry.AddDate(0, 0, int(days))
				expiry = delegatedCreditExpiryCap(parentUser.CreditBalance, expiresAt, now)
			} else {
				if profileResetProvided && !isProfileResetAllowed {
					return failUpdateUser(http.StatusBadRequest, "ProfileReset requires PlanType subscription or payg")
				}
				if profileResetRequested {
					user.CreditBalance = models.RetainDebtBuckets(user.CreditBalance)
				}
				daysResolution, resolveErr := resolveCreditDays(
					updates,
					conf.UserFilter,
					float64(conf.MaxDaysToAdd),
					daysExplicitOverride,
				)
				if resolveErr != nil {
					return failUpdateUser(http.StatusBadRequest, resolveErr.Error())
				}
				days = daysResolution.Days
				now := time.Now()
				if daysResolution.UseDelegatedDaysCap {
					requestedExpiry := addExpiryByDays(now, days)
					expiry = delegatedCreditExpiryCap(parentUser.CreditBalance, requestedExpiry, now)
				} else {
					// No cap: TransferCreditBucketsPreservingFunding copies each
					// consumed source bucket's expiry to the child.
					expiry = time.Time{}
				}
			}

			if newRates, ok := updates["Rates"].(float64); ok {
				user.Rates = max(newRates, parentUser.Rates)
			}
			// The sub-user's Rates never drop below the parent's. Raise them before
			// the balance is rescaled below so existing buckets, debt included, are
			// converted to the new Rates as well.
			user.Rates = max(user.Rates, parentUser.Rates)
			if parentUser.Rates <= 0 || user.Rates <= 0 {
				return failUpdateUser(http.StatusBadRequest, "Invalid rate state")
			}

			if user.CreditGranted > parentBalance*user.Rates/parentUser.Rates {
				return failUpdateUser(http.StatusForbidden, "Insufficient balance")
			}

			// 涉及 DB 的 API 调用需要扣除少量的费用额度 conf.XAPIFee/100
			if stageUserCreditDeduction(parentUser, conf.XAPIFee, p, &stagedUsageUpdates) {
				parentNeedsPersist = true
			}

			// 子账号退款的时候,需要扣除少许交易费用(API 安全)
			if user.CreditGranted < 0 {
				scaleUserCreditBalance()
				userBalance = models.CalculateBalance(user.CreditBalance)
				user.CreditGranted = -min(-user.CreditGranted, userBalance)
				if stageUserCreditDeduction(parentUser, conf.XAPIFee, p, &stagedUsageUpdates) {
					parentNeedsPersist = true
				}
			}

			scaleUserCreditBalance()
			switch {
			case user.CreditGranted > 0:
				userReference := buildUserFundingReference()
				parentDebit := user.CreditGranted / user.Rates * parentUser.Rates
				transferFn := models.TransferCreditBucketsPreservingFunding
				if requestedFundingProvided {
					transferFn = func(source models.CreditBalance, sourceAmount float64, targetScale float64, reference string, expiryCap ...time.Time) (models.CreditBalance, models.CreditBalance, error) {
						return models.TransferCreditBucketsByFunding(source, sourceAmount, targetScale, reference, requestedFunding, expiryCap...)
					}
				}
				updatedParentCreditBalance, transferredCredits, transferErr := transferFn(
					parentUser.CreditBalance,
					parentDebit,
					user.Rates/parentUser.Rates,
					userReference,
					expiry,
				)
				if errors.Is(transferErr, models.ErrInsufficientTransferBalance) {
					return failUpdateUser(http.StatusForbidden, "Insufficient balance")
				}
				if transferErr != nil {
					return failUpdateUser(http.StatusBadRequest, "Invalid parent state")
				}

				user.CreditBalance = models.AppendCreditBuckets(user.CreditBalance, transferredCredits)
				parentUser.CreditGranted = -parentDebit
				parentUser.CreditBalance = updatedParentCreditBalance
				parentNeedsPersist = true
				expiry = models.CommonCreditExpiry(transferredCredits)
			case user.CreditGranted < 0:
				parentReference := fmt.Sprintf("Refund from %s [%s %d]", user.Name, time.Now().Format(conf.TimeFormat), user.ID)
				if requestedFundingProvided {
					parentReference = applyFundingReference(parentReference, requestedFunding)
				}
				transferFn := models.TransferCreditBucketsPreservingFunding
				if requestedFundingProvided {
					transferFn = func(source models.CreditBalance, sourceAmount float64, targetScale float64, reference string, expiryCap ...time.Time) (models.CreditBalance, models.CreditBalance, error) {
						return models.TransferCreditBucketsByFunding(source, sourceAmount, targetScale, reference, requestedFunding, expiryCap...)
					}
				}
				updatedUserCreditBalance, transferredCredits, transferErr := transferFn(
					user.CreditBalance,
					-user.CreditGranted,
					parentUser.Rates/user.Rates,
					parentReference,
				)
				if errors.Is(transferErr, models.ErrInsufficientTransferBalance) {
					return failUpdateUser(http.StatusForbidden, "Insufficient balance")
				}
				if transferErr != nil {
					return failUpdateUser(http.StatusBadRequest, "Invalid user state")
				}

				user.CreditBalance = updatedUserCreditBalance
				parentUser.CreditGranted = models.CalculateBalance(transferredCredits)
				parentUser.CreditBalance = models.AppendCreditBuckets(parentUser.CreditBalance, transferredCredits)
				parentNeedsPersist = true
				expiry = models.CommonCreditExpiry(transferredCredits)
			default:
				parentUser.CreditGranted = 0
			}
			finalizeUserCreditChange()

			userBalance = models.CalculateBalance(user.CreditBalance)
			if userBalance > conf.BalanceLimit {
				user.Suspended = false
			} else {
				user.Suspended = true
			}

			// 子账号的关键字段限定于其父账号
			user.Level = parentUser.Level
			user.ModelMapper = maps.Clone(parentUser.ModelMapper)
			user.LevelMapper = maps.Clone(parentUser.LevelMapper)
			// 允许非 owner 用户设置子账号的 Gear,但不能超过父账号的 Gear
			if newGear, ok := updates["Gear"].(float64); ok {
				user.Gear = min(int(newGear), parentUser.Gear)
			}
			user.Role = parentUser.Role
			user.QRCode = parentUser.QRCode
			user.Factor = max(user.Factor, parentUser.Factor)
			user.Tier = min(user.Tier, parentUser.Tier)
			user.UserLimit = min(user.UserLimit, parentUser.UserLimit)
			user.RPM = min(user.RPM, parentUser.RPM)
			user.RPH = min(user.RPH, parentUser.RPH)
			user.RPD = min(user.RPD, parentUser.RPD)
			user.TPM = min(user.TPM, parentUser.TPM)
			user.TPH = min(user.TPH, parentUser.TPH)
			user.TPD = min(user.TPD, parentUser.TPD)

			user.AllowIPs = intersectAllowIPs(user.AllowIPs, parentUser.AllowIPs)
			user.Resources = intersectResources(user.Resources, parentUser.Resources)
			user.AllowModels = intersectAllowModels(user.AllowModels, parentUser.AllowModels)
			user.AllowLevels = intersectAllowLevels(user.AllowLevels, parentUser.AllowLevels, user.Level)
			user.ModelLimits = inheritModelLimits(user.ModelLimits, parentUser.ModelLimits)

			if newStatus, ok := updates["Status"].(bool); ok {
				user.Status = newStatus
				if !newStatus {
					user.Suspended = true
				} else if !suspendedProvided {
					user.Suspended = false
				}
			}
			if newDailyLimit, ok := updates["DailyLimit"].(float64); ok {
				user.DailyLimit = min(newDailyLimit, parentUser.DailyLimit)
			}
			if newHardLimit, ok := updates["HardLimit"].(float64); ok {
				user.HardLimit = min(newHardLimit, parentUser.HardLimit)
			}
			if newSoftLimit, ok := updates["SoftLimit"].(float64); ok {
				user.SoftLimit = min(newSoftLimit, user.HardLimit)
			}
			if newUserLimit, ok := updates["UserLimit"].(float64); ok {
				user.UserLimit = clampConfiguredUserLimit(int64(newUserLimit), parentUser.UserLimit)
			}
			if newRPM, ok := updates["RPM"].(float64); ok {
				user.RPM = min(int64(newRPM), parentUser.RPM)
				if user.RPM < 0 {
					user.RPM = parentUser.RPM
				}
			}
			if newRPH, ok := updates["RPH"].(float64); ok {
				user.RPH = min(int64(newRPH), parentUser.RPH)
				if user.RPH < 0 {
					user.RPH = parentUser.RPH
				}
				user.RPM = min(user.RPM, user.RPH)
			}
			if newRPD, ok := updates["RPD"].(float64); ok {
				user.RPD = min(int64(newRPD), parentUser.RPD)
				if user.RPD < 0 {
					user.RPD = parentUser.RPD
				}
				user.RPH = min(user.RPH, user.RPD)
				user.RPM = min(user.RPM, user.RPH)
			}
			if newTPM, ok := updates["TPM"].(float64); ok {
				user.TPM = min(int64(newTPM), parentUser.TPM)
				if user.TPM < 0 {
					user.TPM = parentUser.TPM
				}
			}
			if newTPH, ok := updates["TPH"].(float64); ok {
				user.TPH = min(int64(newTPH), parentUser.TPH)
				if user.TPH < 0 {
					user.TPH = parentUser.TPH
				}
				user.TPM = min(user.TPM, user.TPH)
			}
			if newTPD, ok := updates["TPD"].(float64); ok {
				user.TPD = min(int64(newTPD), parentUser.TPD)
				if user.TPD < 0 {
					user.TPD = parentUser.TPD
				}
				user.TPH = min(user.TPH, user.TPD)
				user.TPM = min(user.TPM, user.TPH)
			}

			user.DailyLimit = max(user.DailyLimit, 0)
			user.DailyLimit = min(user.DailyLimit, user.HardLimit)

			enforceDelegationUserLimitRule(parentUser, user)

			if modelLimits, ok := updates["ModelLimits"]; ok {
				switch v := modelLimits.(type) {
				case string:
					tokens := xstring.SplitString(v, xstring.Delimiters1)
					for _, token := range tokens {
						token = strings.TrimSpace(token)
						if token == "" {
							continue
						}

						if token == "*" || token == "=" {
							user.ModelLimits = maps.Clone(parentUser.ModelLimits)
							continue
						}

						if strings.HasPrefix(token, "-") {
							model := strings.TrimSpace(strings.TrimPrefix(token, "-"))
							if model == "" {
								continue
							}
							if _, ok := parentUser.ModelLimits[model]; !ok {
								delete(user.ModelLimits, model)
							}
						}
					}
				case map[string]interface{}:
					if user.ModelLimits == nil {
						user.ModelLimits = make(models.ModelLimits)
					}
					for model, limits := range v {
						if !modelExistsFor(user.OID, model) {
							continue
						}

						limitsMap, ok := limits.(map[string]interface{})
						if !ok {
							continue
						}

						limit := user.ModelLimits[model]
						if _, exists := user.ModelLimits[model]; !exists {
							limit = models.ModelLimit{
								RPM: conf.MaxInt64Limit,
								RPH: conf.MaxInt64Limit,
								RPD: conf.MaxInt64Limit,
								TPM: conf.MaxInt64Limit,
								TPH: conf.MaxInt64Limit,
								TPD: conf.MaxInt64Limit,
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

						if parentLimit, exists := parentUser.ModelLimits[model]; exists {
							limit.RPM = min(limit.RPM, parentLimit.RPM)
							limit.RPH = min(limit.RPH, parentLimit.RPH)
							limit.RPD = min(limit.RPD, parentLimit.RPD)
							limit.TPM = min(limit.TPM, parentLimit.TPM)
							limit.TPH = min(limit.TPH, parentLimit.TPH)
							limit.TPD = min(limit.TPD, parentLimit.TPD)
						}

						user.ModelLimits[model] = limit
					}
				default:
					return failUpdateUser(http.StatusBadRequest, "Invalid ModelLimits format")
				}
				user.ModelLimits = inheritModelLimits(user.ModelLimits, parentUser.ModelLimits)
				delete(updates, "ModelLimits")
			}

			if resources, ok := updates["Resources"]; ok {
				if eStr, ok := resources.(string); ok {
					eList := xstring.SplitString(eStr, xstring.Delimiters2)
					isRemoving := false
					for i, e := range eList {
						if strings.HasPrefix(e, "-") {
							isRemoving = true
							e = e[1:]
						} else if strings.HasPrefix(e, "+") {
							isRemoving = false
							e = e[1:]
						} else if i == 0 || strings.HasPrefix(eList[i-1], "+") {
							isRemoving = false
						}

						if e == "*" || e == "=" {
							if isRemoving {
								user.Resources = models.AllowSet{"None": struct{}{}}
							} else {
								user.Resources = maps.Clone(parentUser.Resources)
							}
							continue
						}

						if isRemoving {
							delete(user.Resources, e)
						} else if xstring.IsValidPath(e) {
							_, ok := conf.Resources[e]
							if (len(conf.Resources) == 0 || ok) && len(user.Resources) < 4096 {
								if resourceAllowedBy(parentUser.Resources, e) {
									user.Resources[e] = struct{}{}
								}
							}
						}
					}

					if len(user.Resources) == 0 {
						user.Resources = maps.Clone(parentUser.Resources)
					}

					if len(user.Resources) > 1 {
						delete(user.Resources, "None")
					}
				} else {
					return failUpdateUser(http.StatusBadRequest, "Invalid Resource")
				}
				delete(updates, "Resources")
			}

			if ip, ok := updates["AllowIPs"]; ok {
				if eStr, ok := ip.(string); ok {
					eList := xstring.SplitString(eStr, xstring.Delimiters2)
					isRemoving := false
					for i, e := range eList {
						if strings.HasPrefix(e, "-") {
							isRemoving = true
							e = e[1:]
						} else if strings.HasPrefix(e, "+") {
							isRemoving = false
							e = e[1:]
						} else if i == 0 || strings.HasPrefix(eList[i-1], "+") {
							isRemoving = false
						}

						if e == "*" || e == "=" {
							if isRemoving {
								user.AllowIPs = models.AllowSet{"127.0.0.1": struct{}{}}
							} else {
								user.AllowIPs = maps.Clone(parentUser.AllowIPs)
							}
							continue
						}

						if isRemoving {
							delete(user.AllowIPs, e)
						} else {
							_, _, err := net.ParseCIDR(e)
							if (err == nil || net.ParseIP(e) != nil) && ipAllowedBy(parentUser.AllowIPs, e) && len(user.AllowIPs) < 4096 {
								user.AllowIPs[e] = struct{}{}
							}
						}
					}

					if len(user.AllowIPs) == 0 {
						user.AllowIPs = maps.Clone(parentUser.AllowIPs)
					}

					if len(user.AllowIPs) > 1 {
						delete(user.AllowIPs, "127.0.0.1")
					}
				} else {
					return failUpdateUser(http.StatusBadRequest, "Invalid IP")
				}
				delete(updates, "AllowIPs")
			}

			if model, ok := updates["AllowModels"]; ok {
				if eStr, ok := model.(string); ok {
					eList := xstring.SplitString(eStr, xstring.Delimiters2)
					isRemoving := false
					for i, e := range eList {
						if strings.HasPrefix(e, "-") {
							isRemoving = true
							e = e[1:]
						} else if strings.HasPrefix(e, "+") {
							isRemoving = false
							e = e[1:]
						} else if i == 0 || strings.HasPrefix(eList[i-1], "+") {
							isRemoving = false
						}

						if e == "*" || e == "=" {
							if isRemoving {
								user.AllowModels = models.AllowSet{"None": struct{}{}}
							} else {
								user.AllowModels = maps.Clone(parentUser.AllowModels)
							}
							continue
						}

						if isRemoving {
							delete(user.AllowModels, e)
						} else if modelExistsFor(user.OID, e) || strings.Contains(e, "*") {
							if modelAllowedBy(parentUser.AllowModels, e) && len(user.AllowModels) < 4096 {
								user.AllowModels[e] = struct{}{}
							}
						}
					}

					if len(user.AllowModels) == 0 {
						user.AllowModels = maps.Clone(parentUser.AllowModels)
					}

					if len(user.AllowModels) > 1 {
						delete(user.AllowModels, "None")
					}
				} else {
					return failUpdateUser(http.StatusBadRequest, "Invalid Model")
				}
				delete(updates, "AllowModels")
			}

			if level, ok := updates["AllowLevels"]; ok {
				if eStr, ok := level.(string); ok {
					eList := xstring.SplitString(eStr, xstring.Delimiters2)
					isRemoving := false
					removedLevels := make(map[int]struct{})
					for i, e := range eList {
						if strings.HasPrefix(e, "-") {
							isRemoving = true
							e = e[1:]
						} else if strings.HasPrefix(e, "+") {
							isRemoving = false
							e = e[1:]
						} else if i == 0 || strings.HasPrefix(eList[i-1], "+") {
							isRemoving = false
						}

						if e == "*" || e == "=" {
							if isRemoving {
								user.AllowLevels = models.LevelSet{}
								user.LevelMapper = make(models.LevelMapper)
							} else {
								user.AllowLevels = maps.Clone(parentUser.AllowLevels)
							}
							continue
						}

						lvl, err := strconv.Atoi(e)
						if err == nil {
							if isRemoving {
								if lvl != user.Level {
									delete(user.AllowLevels, lvl)
									removedLevels[lvl] = struct{}{}
								}
							} else {
								ownerLevels := p.getOwnerLevelsSnapshot(user.OID)
								if _, ok := ownerLevels[lvl]; ok {
									if _, ok := parentUser.AllowLevels[lvl]; ok {
										user.AllowLevels[lvl] = struct{}{}
									} else {
										return failUpdateUser(http.StatusBadRequest, fmt.Sprintf("Cannot add the Level %d not allowed by the parent account", lvl))
									}
								}
							}
						}
					}

					for key, mappedLevel := range user.LevelMapper {
						if _, ok := removedLevels[mappedLevel]; ok {
							delete(user.LevelMapper, key)
						}
					}
				} else {
					return failUpdateUser(http.StatusBadRequest, "Invalid AllowLevels format")
				}
				delete(updates, "AllowLevels")
			}

			resetModelMapperFor(parentUser.OID, parentUser.ModelMapper)

			// userMu 已经在函数开始时加锁，这里不需要再次加锁
			if mapper, ok := updates["ModelMapper"].(string); ok && len(parentUser.ModelMapper) == 0 {
				if err := applyUserModelMapperUpdate(user, mapper, 4096); err != nil {
					return failUpdateUser(http.StatusBadRequest, err.Error())
				}
			}

			updates = map[string]interface{}{
				"CreditBalance": user.CreditBalance,
				"CreditGranted": user.CreditGranted,
				"ChargeAmount":  user.ChargeAmount,
				"Level":         user.Level,
				"Tier":          user.Tier,
				"Name":          user.Name,
				"Gear":          user.Gear,
				"Role":          user.Role,
				"Email":         user.Email,
				"Rates":         user.Rates,
				"DailyLimit":    user.DailyLimit,
				"HardLimit":     user.HardLimit,
				"SoftLimit":     user.SoftLimit,
				"RPM":           user.RPM,
				"RPH":           user.RPH,
				"RPD":           user.RPD,
				"TPM":           user.TPM,
				"TPH":           user.TPH,
				"TPD":           user.TPD,
				"Alias":         user.Alias,
				"QRCode":        user.QRCode,
				"BillingEmail":  user.BillingEmail,
				"InvoiceInfo":   user.InvoiceInfo,
				"UserLimit":     user.UserLimit,
				"Status":        user.Status,
				"Suspended":     user.Suspended,
				"Resources":     user.Resources,
				"AllowIPs":      user.AllowIPs,
				"AllowModels":   user.AllowModels,
				"AllowLevels":   user.AllowLevels,
				"ModelLimits":   user.ModelLimits,
				"ModelMapper":   user.ModelMapper,
				"LevelMapper":   user.LevelMapper,
			}
		} else {
			isSubscription := isSubscriptionPlanType(planType)
			isProfileResetAllowed := isProfileResetPlanType(planType)
			if isSubscription {
				if profileResetRequested {
					user.CreditBalance = models.RetainDebtBuckets(user.CreditBalance)
				} else if resetRequested {
					user.CreditBalance = dropSubscriptionCredits(user.CreditBalance)
				}
				user.CreditGranted = math.Ceil(max(user.CreditGranted, 0)/subscriptionUnitCredit) * subscriptionUnitCredit
				days = math.Floor(user.CreditGranted/subscriptionUnitCredit) * subscriptionDurationDays
				baseExpiry := subscriptionRenewalBaseExpiry(user.CreditBalance, subscriptionUnitCredit, subscriptionDurationDays, time.Now())
				expiry = baseExpiry.AddDate(0, 0, int(days))
			} else {
				if profileResetProvided && !isProfileResetAllowed {
					return failUpdateUser(http.StatusBadRequest, "ProfileReset requires PlanType subscription or payg")
				}
				if profileResetRequested {
					user.CreditBalance = models.RetainDebtBuckets(user.CreditBalance)
				}
				daysResolution, resolveErr := resolveCreditDays(
					updates,
					conf.UserFilter,
					float64(conf.MaxDaysToAdd),
					daysExplicitOverride,
				)
				if resolveErr != nil {
					return failUpdateUser(http.StatusBadRequest, resolveErr.Error())
				}
				days = daysResolution.Days
				if !daysResolution.UseDelegatedDaysCap {
					days = daysResolution.DefaultDays
				}
				expiry = addExpiryByDays(time.Now(), days)
			}

			if newRates, ok := updates["Rates"].(float64); ok {
				if newRates > 0 {
					user.Rates = newRates
				}
			}

			updateBalances()
			userBalance = models.CalculateBalance(user.CreditBalance)
			if userBalance > conf.BalanceLimit {
				user.Suspended = false
			} else {
				user.Suspended = true
			}

			if newLevel, ok := updates["Level"].(float64); ok {
				cancelUserTimer = true
				oldLevel := user.Level
				delete(user.AllowLevels, oldLevel)
				user.Level = int(newLevel)

				for key, mappedLevel := range user.LevelMapper {
					if mappedLevel == oldLevel {
						delete(user.LevelMapper, key)
					}
				}
			}
			if newRole, ok := updates["Role"].(float64); ok {
				user.Role = int(newRole)
			}
			if newGear, ok := updates["Gear"].(float64); ok {
				user.Gear = int(newGear)
			}
			if newFactor, ok := updates["Factor"].(float64); ok {
				user.Factor = newFactor
			}
			if newStatus, ok := updates["Status"].(bool); ok {
				user.Status = newStatus
				if !newStatus {
					user.Suspended = true
				} else if !suspendedProvided {
					user.Suspended = false
				}
			}
			if newDailyLimit, ok := updates["DailyLimit"].(float64); ok {
				user.DailyLimit = newDailyLimit
			}
			if newHardLimit, ok := updates["HardLimit"].(float64); ok {
				user.HardLimit = newHardLimit
			}
			if newSoftLimit, ok := updates["SoftLimit"].(float64); ok {
				user.SoftLimit = min(newSoftLimit, user.HardLimit)
			}
			if newUserLimit, ok := updates["UserLimit"].(float64); ok {
				user.UserLimit = clampConfiguredUserLimit(int64(newUserLimit), conf.MaxUserLimit)
			}
			if newRPM, ok := updates["RPM"].(float64); ok {
				user.RPM = min(int64(newRPM), conf.MaxInt64Limit)
				if user.RPM < 0 {
					user.RPM = parentUser.RPM
				}
			}
			if newRPH, ok := updates["RPH"].(float64); ok {
				user.RPH = min(int64(newRPH), conf.MaxInt64Limit)
				if user.RPH < 0 {
					user.RPH = parentUser.RPH
				}
				user.RPM = min(user.RPM, user.RPH)
			}
			if newRPD, ok := updates["RPD"].(float64); ok {
				user.RPD = min(int64(newRPD), conf.MaxInt64Limit)
				if user.RPD < 0 {
					user.RPD = parentUser.RPD
				}
				user.RPH = min(user.RPH, user.RPD)
				user.RPM = min(user.RPM, user.RPH)
			}
			if newTPM, ok := updates["TPM"].(float64); ok {
				user.TPM = min(int64(newTPM), conf.MaxInt64Limit)
				if user.TPM < 0 {
					user.TPM = parentUser.TPM
				}
			}
			if newTPH, ok := updates["TPH"].(float64); ok {
				user.TPH = min(int64(newTPH), conf.MaxInt64Limit)
				if user.TPH < 0 {
					user.TPH = parentUser.TPH
				}
				user.TPM = min(user.TPM, user.TPH)
			}
			if newTPD, ok := updates["TPD"].(float64); ok {
				user.TPD = min(int64(newTPD), conf.MaxInt64Limit)
				if user.TPD < 0 {
					user.TPD = parentUser.TPD
				}
				user.TPH = min(user.TPH, user.TPD)
				user.TPM = min(user.TPM, user.TPH)
			}

			user.DailyLimit = max(user.DailyLimit, 0)
			user.DailyLimit = min(user.DailyLimit, user.HardLimit)

			enforceDelegationUserLimitRule(parentUser, user)

			if modelLimits, ok := updates["ModelLimits"]; ok {
				switch v := modelLimits.(type) {
				case string:
					tokens := xstring.SplitString(v, xstring.Delimiters1)
					for _, token := range tokens {
						token = strings.TrimSpace(token)
						if token == "" {
							continue
						}

						if token == "*" || token == "=" {
							if isOwner(user) {
								user.ModelLimits = make(models.ModelLimits)
							} else {
								user.ModelLimits = maps.Clone(parentUser.ModelLimits)
							}
							continue
						}

						if strings.HasPrefix(token, "-") {
							model := strings.TrimSpace(strings.TrimPrefix(token, "-"))
							if model == "" {
								continue
							}
							if isOwner(user) {
								delete(user.ModelLimits, model)
							} else if _, ok := parentUser.ModelLimits[model]; !ok {
								delete(user.ModelLimits, model)
							}
						}
					}
				case map[string]interface{}:
					if user.ModelLimits == nil {
						user.ModelLimits = make(models.ModelLimits)
					}
					for model, limits := range v {
						if !modelExistsFor(user.OID, model) {
							continue
						}

						limitsMap, ok := limits.(map[string]interface{})
						if !ok {
							continue
						}

						limit := user.ModelLimits[model]
						if _, exists := user.ModelLimits[model]; !exists {
							limit = models.ModelLimit{
								RPM: conf.MaxInt64Limit,
								RPH: conf.MaxInt64Limit,
								RPD: conf.MaxInt64Limit,
								TPM: conf.MaxInt64Limit,
								TPH: conf.MaxInt64Limit,
								TPD: conf.MaxInt64Limit,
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
				default:
					return failUpdateUser(http.StatusBadRequest, "Invalid ModelLimits format")
				}
				if !isOwner(user) {
					user.ModelLimits = inheritModelLimits(user.ModelLimits, parentUser.ModelLimits)
				}
				delete(updates, "ModelLimits")
			}

			if resources, ok := updates["Resources"]; ok {
				if eStr, ok := resources.(string); ok {
					eList := xstring.SplitString(eStr, xstring.Delimiters2)
					isRemoving := false
					for i, e := range eList {
						if strings.HasPrefix(e, "-") {
							isRemoving = true
							e = e[1:]
						} else if strings.HasPrefix(e, "+") {
							isRemoving = false
							e = e[1:]
						} else if i == 0 || strings.HasPrefix(eList[i-1], "+") {
							isRemoving = false
						}

						if e == "*" || e == "=" {
							if isRemoving {
								user.Resources = models.AllowSet{"None": struct{}{}}
							} else if isOwner(user) {
								user.Resources = make(models.AllowSet)
							} else {
								user.Resources = maps.Clone(parentUser.Resources)
							}
							continue
						}

						if isRemoving {
							delete(user.Resources, e)
						} else if xstring.IsValidPath(e) {
							_, ok := conf.Resources[e]
							if (len(conf.Resources) == 0 || ok) && len(user.Resources) < 4096 {
								if isOwner(user) || resourceAllowedBy(parentUser.Resources, e) {
									user.Resources[e] = struct{}{}
								}
							}
						}
					}

					if !isOwner(user) && len(user.Resources) == 0 {
						user.Resources = maps.Clone(parentUser.Resources)
					}
					if !isOwner(user) {
						user.Resources = intersectResources(user.Resources, parentUser.Resources)
					}

					if len(user.Resources) > 1 {
						delete(user.Resources, "None")
					}
				} else {
					return failUpdateUser(http.StatusBadRequest, "Invalid Resource")
				}
				delete(updates, "Resources")
			}

			if ip, ok := updates["AllowIPs"]; ok {
				if eStr, ok := ip.(string); ok {
					eList := xstring.SplitString(eStr, xstring.Delimiters2)
					isRemoving := false
					for i, e := range eList {
						if strings.HasPrefix(e, "-") {
							isRemoving = true
							e = e[1:]
						} else if strings.HasPrefix(e, "+") {
							isRemoving = false
							e = e[1:]
						} else if i == 0 || strings.HasPrefix(eList[i-1], "+") {
							isRemoving = false
						}

						if e == "*" || e == "=" {
							if isRemoving {
								user.AllowIPs = models.AllowSet{"127.0.0.1": struct{}{}}
							} else if isOwner(user) {
								user.AllowIPs = make(models.AllowSet)
							} else {
								user.AllowIPs = maps.Clone(parentUser.AllowIPs)
							}
							continue
						}

						if isRemoving {
							delete(user.AllowIPs, e)
						} else {
							_, _, err := net.ParseCIDR(e)
							if (err == nil || net.ParseIP(e) != nil) && (isOwner(user) || ipAllowedBy(parentUser.AllowIPs, e)) && len(user.AllowIPs) < 4096 {
								user.AllowIPs[e] = struct{}{}
							}
						}
					}
					if !isOwner(user) && len(user.AllowIPs) == 0 {
						user.AllowIPs = maps.Clone(parentUser.AllowIPs)
					}
					if !isOwner(user) {
						user.AllowIPs = intersectAllowIPs(user.AllowIPs, parentUser.AllowIPs)
					}
					if len(user.AllowIPs) > 1 {
						delete(user.AllowIPs, "127.0.0.1")
					}
				} else {
					return failUpdateUser(http.StatusBadRequest, "Invalid IP format")
				}
				delete(updates, "AllowIPs")
			}

			if model, ok := updates["AllowModels"]; ok {
				if eStr, ok := model.(string); ok {
					eList := xstring.SplitString(eStr, xstring.Delimiters2)
					isRemoving := false
					for i, e := range eList {
						if strings.HasPrefix(e, "-") {
							isRemoving = true
							e = e[1:]
						} else if strings.HasPrefix(e, "+") {
							isRemoving = false
							e = e[1:]
						} else if i == 0 || strings.HasPrefix(eList[i-1], "+") {
							isRemoving = false
						}

						if e == "*" || e == "=" {
							if isRemoving {
								user.AllowModels = models.AllowSet{"None": struct{}{}}
							} else if isOwner(user) {
								user.AllowModels = make(models.AllowSet)
							} else {
								user.AllowModels = maps.Clone(parentUser.AllowModels)
							}
							continue
						}

						if isRemoving {
							delete(user.AllowModels, e)
						} else if modelExistsFor(user.OID, e) || strings.Contains(e, "*") {
							if isOwner(user) || modelAllowedBy(parentUser.AllowModels, e) {
								user.AllowModels[e] = struct{}{}
							}
						}
					}
					if !isOwner(user) && len(user.AllowModels) == 0 {
						user.AllowModels = maps.Clone(parentUser.AllowModels)
					}
					if !isOwner(user) {
						user.AllowModels = intersectAllowModels(user.AllowModels, parentUser.AllowModels)
					}
					if len(user.AllowModels) > 1 {
						delete(user.AllowModels, "None")
					}
				} else {
					return failUpdateUser(http.StatusBadRequest, "Invalid Model")
				}
				delete(updates, "AllowModels")
			}

			if level, ok := updates["AllowLevels"]; ok {
				if eStr, ok := level.(string); ok {
					eList := xstring.SplitString(eStr, xstring.Delimiters2)
					isRemoving := false
					removedLevels := make(map[int]struct{})
					for i, e := range eList {
						if strings.HasPrefix(e, "-") {
							isRemoving = true
							e = e[1:]
						} else if strings.HasPrefix(e, "+") {
							isRemoving = false
							e = e[1:]
						} else if i == 0 || strings.HasPrefix(eList[i-1], "+") {
							isRemoving = false
						}

						if e == "*" || e == "=" {
							if !isOwner(user) {
								if isRemoving {
									user.AllowLevels = models.LevelSet{}
									user.LevelMapper = make(models.LevelMapper)
								} else {
									user.AllowLevels = maps.Clone(parentUser.AllowLevels)
								}
							} else if isRemoving || user.Gear > 0 {
								user.AllowLevels = models.LevelSet{user.Level: {}}
								user.LevelMapper = make(models.LevelMapper)
							} else {
								user.AllowLevels = p.getOwnerLevelsSnapshot(user.OID)
							}
							continue
						}

						lvl, err := strconv.Atoi(e)
						if err == nil {
							if isRemoving {
								if lvl != user.Level {
									delete(user.AllowLevels, lvl)
									removedLevels[lvl] = struct{}{}
								}
							} else {
								ownerLevels := p.getOwnerLevelsSnapshot(user.OID)
								if _, ok := ownerLevels[lvl]; ok {
									if isOwner(user) {
										user.AllowLevels[lvl] = struct{}{}
									} else if _, ok := parentUser.AllowLevels[lvl]; ok {
										user.AllowLevels[lvl] = struct{}{}
									}
								}
							}
						}
					}
					for key, mappedLevel := range user.LevelMapper {
						if _, ok := removedLevels[mappedLevel]; ok {
							delete(user.LevelMapper, key)
						}
					}
					if !isOwner(user) {
						user.AllowLevels = constrainAllowLevels(user.AllowLevels, parentUser.AllowLevels, user.Level)
					}
				} else {
					return failUpdateUser(http.StatusBadRequest, "Invalid AllowLevels format")
				}
				delete(updates, "AllowLevels")
			}

			if mapper, ok := updates["ModelMapper"].(string); ok {
				if err := applyUserModelMapperUpdate(user, mapper, 0); err != nil {
					return failUpdateUser(http.StatusBadRequest, err.Error())
				}
			}

			if mapper, ok := updates["LevelMapper"].(string); ok {
				levels := p.getOwnerLevelsSnapshot(user.OID)
				tokens := xstring.SplitString(mapper, xstring.Delimiters1)
				for _, token := range tokens {
					token = strings.TrimSpace(token)
					if token == "" {
						continue
					}

					if token == "*" || token == "=" {
						user.LevelMapper = make(models.LevelMapper)
						continue
					}

					if strings.HasPrefix(token, "-") {
						target := strings.TrimSpace(strings.TrimPrefix(token, "-"))
						if target == "" {
							continue
						}
						delete(user.LevelMapper, target)
						continue
					}

					kv := modelMapperAssignPattern.Split(token, 2)
					if len(kv) != 2 {
						return failUpdateUser(http.StatusBadRequest, "Invalid LevelMapper value format or level does not exist")
					}

					key := strings.TrimSpace(kv[0])
					valueStr := strings.TrimSpace(kv[1])
					levelValue, err := strconv.Atoi(valueStr)
					if key == "" || valueStr == "" || err != nil {
						return failUpdateUser(http.StatusBadRequest, "Invalid LevelMapper value format or level does not exist")
					}

					if len(levels) == 0 {
						user.LevelMapper[key] = levelValue
					} else if _, ok := levels[levelValue]; ok {
						user.LevelMapper[key] = levelValue
					} else {
						return failUpdateUser(http.StatusBadRequest, "Invalid LevelMapper value format or level does not exist")
					}
				}
			}

			// 账号敏感字段,root 账号订正数据时使用
			if newCreditUsed, ok := updates["CreditUsed"].(float64); ok {
				if delta := newCreditUsed - user.CreditUsed; delta != 0 {
					stagedUsageUpdates = append(stagedUsageUpdates, stagedUsageUpdate{
						update: buildUsageUpdate(p, user.ID, 0, delta),
					})
				}
				user.CreditBalance = models.UpdateBalance(user.CreditBalance, user.CreditUsed-newCreditUsed, "System")
				user.CreditUsed = newCreditUsed
				user.Status = true
				user.Suspended = false
			}
			if newChargeAmount, ok := updates["ChargeAmount"].(float64); ok {
				user.ChargeAmount = newChargeAmount
			}
			if creditIdentifier, ok := updates["XCredit"]; ok {
				updatedBalance, balance, updated := models.XCredit(user.CreditBalance, creditIdentifier)
				if updated {
					user.CreditBalance = models.CleanExpiredCredits(updatedBalance)
					user.ChargeAmount += balance
					// 充值成功即恢复用户
					user.Status = true
					user.Suspended = false
				} else {
					return failUpdateUser(http.StatusNotFound, "XCredit with specified identifier not found")
				}
				delete(updates, "XCredit")
			}

			// 确保子账号数量一致
			user.UserN, _ = p.user.CountByPIDInTx(tx, user.ID)

			updates = map[string]interface{}{
				"CreditUsed":    user.CreditUsed,
				"CreditBalance": user.CreditBalance,
				"CreditGranted": user.CreditGranted,
				"ChargeAmount":  user.ChargeAmount,
				"Level":         user.Level,
				"Tier":          user.Tier,
				"Name":          user.Name,
				"Gear":          user.Gear,
				"Role":          user.Role,
				"Email":         user.Email,
				"Rates":         user.Rates,
				"Factor":        user.Factor,
				"DailyLimit":    user.DailyLimit,
				"HardLimit":     user.HardLimit,
				"SoftLimit":     user.SoftLimit,
				"RPM":           user.RPM,
				"RPH":           user.RPH,
				"RPD":           user.RPD,
				"TPM":           user.TPM,
				"TPH":           user.TPH,
				"TPD":           user.TPD,
				"UserN":         user.UserN,
				"Alias":         user.Alias,
				"QRCode":        user.QRCode,
				"BillingEmail":  user.BillingEmail,
				"InvoiceInfo":   user.InvoiceInfo,
				"UserLimit":     user.UserLimit,
				"Status":        user.Status,
				"Suspended":     user.Suspended,
				"Resources":     user.Resources,
				"AllowIPs":      user.AllowIPs,
				"AllowModels":   user.AllowModels,
				"AllowLevels":   user.AllowLevels,
				"ModelLimits":   user.ModelLimits,
				"ModelMapper":   user.ModelMapper,
				"LevelMapper":   user.LevelMapper,
			}
		}

		if _, ok := user.AllowLevels[user.Level]; !ok {
			user.AllowLevels[user.Level] = struct{}{}
		}

		// userMu 已经在函数开始时加锁，这里不需要再次加锁
		user.VirtualLevel = user.Level
		resetAllowIPs(user.AllowIPs)
		resetResources(user.Resources)
		resetAllowModels(user.AllowModels)
		resetModelMapperFor(user.OID, user.ModelMapper)
		ownerLevels = p.getOwnerLevelsSnapshot(user.OID)
		resetLevelMapperFor(user.OID, user.LevelMapper, ownerLevels)
		return nil
	}

	var persistedAt time.Time
	err = p.user.WithUsersLockTx(runtimeLockIDs, func(tx *gorm.DB, lockedUsers map[uint]*models.User) error {
		lockedUser := lockedUsers[targetUserID]
		if lockedUser == nil {
			return gorm.ErrRecordNotFound
		}
		p.mergeLatestUserUsageForLockedTx(lockedUser, cachedUser)
		user = cloneUserState(lockedUser)

		if isSelfUpdate {
			parentUser = user
		} else {
			lockedParent := lockedUsers[targetParentID]
			if lockedParent == nil {
				return gorm.ErrRecordNotFound
			}
			p.mergeLatestUserUsageForLockedTx(lockedParent, cachedParentUser)
			parentUser = cloneUserState(lockedParent)
		}
		if !canMutateLockedUser(ctx.User, parentUser, !selfServiceOnly) || (!isSelfUpdate && !isAncestor(parentUser, user)) {
			return failUpdateUser(http.StatusForbidden, errManagementAccessDenied.Error())
		}
		usageBaselineUser = cloneUserScalars(user)
		if !isSelfUpdate {
			usageBaselineParent = cloneUserScalars(parentUser)
		}
		if updateUserLockedStateHook != nil {
			updateUserLockedStateHook(parentUser, user)
		}
		// Capture the effective locked state before applyWorkingUpdate resets
		// CreditGranted or changes any policy. This snapshot is used exclusively
		// for the level-reset audit event.
		if systemSubscriptionSourceProvided {
			lockedUserBeforeWorkingUpdate = cloneUserState(user)
		}
		if recharge != nil {
			existing, claimed, claimErr := p.user.ClaimRechargeInTx(tx, &models.RechargeLedger{
				OrderRef:      recharge.OrderRef,
				ParentUserID:  targetParentID,
				TargetUserID:  targetUserID,
				CreditGranted: recharge.CreditGranted,
				RequestHash:   recharge.RequestHash,
			})
			if claimErr != nil {
				return claimErr
			}
			if !claimed {
				if existing.RequestHash != recharge.RequestHash {
					return errRechargeConflict
				}
				return errRechargeDuplicate
			}
			if creditBucketHasOrderRef(user.CreditBalance, recharge.OrderRef) {
				// Upgrade an order written by the old bucket-tag implementation into
				// the durable ledger without applying its balance mutation again.
				legacyRechargeDuplicate = true
				return nil
			}
		}
		if systemSubscriptionSourceProvided && expectedCurrentLevelProvided && lockedUser.Level != expectedCurrentLevel {
			return failUpdateUser(
				http.StatusConflict,
				fmt.Sprintf(
					"subscription Level changed before fulfillment: expected %d, current %d",
					expectedCurrentLevel,
					lockedUser.Level,
				),
			)
		}
		// A sub-user whose parent is not the tenant owner follows its parent's
		// package, so an order may not move it onto another Level. Rejecting
		// leaves the payment for a manual refund instead of a balance that the
		// parent's next update would clear.
		if referralOrderRef != "" && subscriptionLevelProvided && planFollowsParent(lockedUser) && requestedSubscriptionLevel != lockedUser.Level {
			return failUpdateUser(http.StatusConflict, "Sub-user packages follow the parent's Level")
		}

		if err := applyWorkingUpdate(tx); err != nil {
			return err
		}

		if conf.ReferralRewardRate > 0 &&
			referralOrderRef != "" &&
			user.CreditGranted > 0 &&
			user.ReferrerID != 0 &&
			user.ReferrerID != user.ID &&
			user.ReferralRewardedAt == nil {
			lockedReferrer := lockedUsers[user.ReferrerID]
			if lockedReferrer != nil && lockedReferrer.Status {
				if user.ReferrerID == parentUser.ID {
					referrerUser = parentUser
				} else {
					p.mergeLatestUserUsageForLockedTx(lockedReferrer, cachedReferrerUser)
					referrerUser = cloneUserState(lockedReferrer)
					usageBaselineReferrer = cloneUserScalars(referrerUser)
				}

				if referrerUser != nil && referrerUser.Status {
					referralRewardAmount = user.CreditGranted * conf.ReferralRewardRate
					if referralRewardAmount > 0 {
						rewardedAt := time.Now()
						referralRewardExpiry = expiry
						rewardRef := fmt.Sprintf("Referral bonus from order %s [%s]", referralOrderRef, rewardedAt.Format(conf.TimeFormat))
						referrerRewardRef := fmt.Sprintf("Referral reward from %s [%d] order %s [%s]", user.Name, user.ID, referralOrderRef, rewardedAt.Format(conf.TimeFormat))

						user.CreditBalance = addReferralRewardBalance(user.CreditBalance, referralRewardAmount, rewardRef, referralRewardExpiry)
						user.ReferralRewardedAt = &rewardedAt
						referrerUser.CreditBalance = models.UpdateBalance(referrerUser.CreditBalance, referralRewardAmount, referrerRewardRef)
						updates["CreditBalance"] = user.CreditBalance
						updates["ReferralRewardedAt"] = user.ReferralRewardedAt
						referralRewardApplied = true
						userBalance = models.CalculateBalance(user.CreditBalance)
						if resumeSuspendedUserIfBalanceRecovered(user, userBalance) {
							updates["Suspended"] = user.Suspended
						}
						referrerBalance := models.CalculateBalance(referrerUser.CreditBalance)
						resumeSuspendedUserIfBalanceRecovered(referrerUser, referrerBalance)
						if referrerUser.ID == parentUser.ID {
							parentNeedsPersist = true
							parentBalance = referrerBalance
						}
					}
				}
			}
		}

		if subscriptionLevelResetRequested && subscriptionLevelResetBefore != nil {
			if user.Level == subscriptionLevelResetBefore.Level {
				// A marker requested a transition, but a later policy constraint or
				// hook kept the persisted level unchanged. Roll back rather than
				// silently clearing credits without an auditable alert.
				return fmt.Errorf("subscription Level transition was not applied")
			}
			// Build the immutable event only after all in-transaction balance and
			// referral mutations have succeeded. The caller sends it only after the
			// transaction commits, so a rollback can never produce a false alert.
			pendingSubscriptionLevelReset = newSubscriptionLevelResetEvent(
				subscriptionLevelResetBefore,
				user,
				referralOrderRef,
				time.Now(),
			)
		}
		if pendingSubscriptionLevelReset != nil && recharge != nil {
			rawEvent, marshalErr := json.Marshal(pendingSubscriptionLevelReset)
			if marshalErr != nil {
				return marshalErr
			}
			nextAttemptAt := time.Now().UTC()
			if err := p.user.CreateNotificationOutboxInTx(tx, &models.NotificationOutbox{
				EventKey:      pendingSubscriptionLevelReset.EventKey,
				EventType:     models.NotificationEventTypeSubscriptionLevelReset,
				Payload:       string(rawEvent),
				NextAttemptAt: &nextAttemptAt,
				CreatedAt:     nextAttemptAt,
			}); err != nil {
				return err
			}
		}

		persistedAt = time.Now()
		user.UpdatedAt = persistedAt
		if !isSelfUpdate && parentNeedsPersist {
			parentUser.UpdatedAt = persistedAt
			if err := p.user.UpdateUserInTx(tx, parentUser); err != nil {
				return err
			}
		}
		if referralRewardApplied && referrerUser != nil && referrerUser.ID != parentUser.ID {
			referrerUser.UpdatedAt = persistedAt
			if err := p.user.UpdateUserInTx(tx, referrerUser); err != nil {
				return err
			}
		}

		return p.user.UpdateUserInTx(tx, user)
	})
	refreshRechargeDuplicateCache := func() {
		// The duplicate transaction acquired the same database row locks as the
		// winner, so these snapshots include the committed balance mutation. Merge
		// only usage that arrived after the snapshot, then refresh this instance's
		// local cache without replaying any business side effects.
		mergeUsageDeltaFromLatestState(user, usageBaselineUser, cachedUser)
		publishCommittedUserLocked(p, user)

		if isSelfUpdate {
			return
		}
		mergeUsageDeltaFromLatestState(parentUser, usageBaselineParent, cachedParentUser)
		publishCommittedUserLocked(p, parentUser)
	}
	if err != nil {
		needSaveCache = false
		if errors.Is(err, errRechargeDuplicate) {
			refreshRechargeDuplicateCache()
			unlockRuntimeUsers()
			if systemSubscriptionSourceProvided {
				// A duplicate paid fulfillment wakes the durable outbox. If its reset
				// alert is already complete or this was a same-Level order, the scan is
				// a no-op.
				p.triggerSubscriptionLevelResetNotification()
			}
			writeDuplicateRechargeResponse(w, targetUserID)
			return
		}
		if errors.Is(err, errRechargeConflict) {
			http.Error(w, "ReferralOrderRef was already used with different parameters", http.StatusConflict)
			return
		}
		if errors.Is(err, errResponseHandled) {
			return
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			http.Error(w, "User not found", http.StatusNotFound)
			return
		}
		http.Error(w, "Error updating user", http.StatusInternalServerError)
		return
	}
	if legacyRechargeDuplicate {
		refreshRechargeDuplicateCache()
		unlockRuntimeUsers()
		writeDuplicateRechargeResponse(w, targetUserID)
		return
	}

	mergeUsageDeltaFromLatestState(user, usageBaselineUser, cachedUser)
	if !isSelfUpdate && parentNeedsPersist {
		mergeUsageDeltaFromLatestState(parentUser, usageBaselineParent, cachedParentUser)
	}
	if referralRewardApplied && referrerUser != nil && referrerUser.ID != parentUser.ID {
		mergeUsageDeltaFromLatestState(referrerUser, usageBaselineReferrer, cachedReferrerUser)
	}

	if cancelUserTimer {
		p.cancelTimer("user", user.ID)
	}

	// userMu 已经持有，直接刷新提交后的运行时 failover 状态。
	p.refreshModelFailoverForUserLocked(user)

	if !isSelfUpdate && parentNeedsPersist {
		parentBalance = models.CalculateBalance(parentUser.CreditBalance)
		publishCommittedUserLocked(p, parentUser)
		p.saveUserLocked(parentUser)
	}
	if referralRewardApplied && referrerUser != nil && referrerUser.ID != parentUser.ID {
		publishCommittedUserLocked(p, referrerUser)
		p.saveUserLocked(referrerUser)
	}

	delInvalidUser(user.PartialKey, p)
	publishCommittedUserLocked(p, user)
	p.saveUserLocked(user)
	unlockRuntimeUsers()

	if !isSelfUpdate && parentNeedsPersist {
		HandleUserChange(parentUser.ID, p)
	}
	if referralRewardApplied && referrerUser != nil && referrerUser.ID != parentUser.ID {
		HandleUserChange(referrerUser.ID, p)
	}
	HandleUserChange(user.ID, p)
	flushStagedUsageUpdates(p, stagedUsageUpdates)
	if pendingNews {
		updateNews(p, parentUser, user)
	}

	userFundingChanged := !isSelfUpdate && hasMaterialFundingChange(user.CreditGranted)
	parentFundingChanged := userFundingChanged && parentNeedsPersist && hasMaterialFundingChange(parentUser.CreditGranted)
	if userFundingChanged {
		reference = fmt.Sprintf("Recharge through %s [%s]", parentUser.Name, time.Now().Format(conf.TimeFormat))
		if user.CreditGranted < 0 {
			reference = fmt.Sprintf("Refund to %s [%s]", parentUser.Name, time.Now().Format(conf.TimeFormat))
		}
		SendFundedEmail(p, user, user.CreditGranted, userBalance, expiry, reference)
		if parentFundingChanged {
			reference = fmt.Sprintf("Recharge to %s [%s %d] [%s]", user.Name, user.Email, user.ID, time.Now().Format(conf.TimeFormat))
			if parentUser.CreditGranted > 0 {
				reference = fmt.Sprintf("Refund from %s [%s %d] [%s]", user.Name, user.Email, user.ID, time.Now().Format(conf.TimeFormat))
			}
			SendFundedEmail(p, parentUser, parentUser.CreditGranted, parentBalance, expiry, reference)
		}
	}

	// Delete redis tag
	conf.Redis.DelKeys(fmt.Sprintf("email:%d", user.ID), fmt.Sprintf("email:%s", user.Email))

	if !isSelfUpdate {
		delete(updates, "InvoiceInfo")
	}

	// 记录更新日志
	updateDetails, _ := json.Marshal(updates)
	operationDetails := string(updateDetails)
	if pendingSubscriptionLevelReset != nil {
		operationDetails += " | " + pendingSubscriptionLevelReset.auditDetails()
	}
	p.setOperation(r, parentUser, ActionUpdateUser, user, operationDetails)
	if pendingSubscriptionLevelReset != nil {
		// Deliver only after commit, through the durable DB claim path. A queue
		// outage records a retry and never turns a successful payment into a
		// failed request.
		p.triggerSubscriptionLevelResetNotification()
	}

	response := map[string]interface{}{
		"Action": "update",
		"User": map[string]interface{}{
			"ID":      user.ID,
			"Updates": updates,
		},
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, "Error encoding JSON", http.StatusInternalServerError)
	}
}

func DelUser(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateManagerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	parentUser := ctx.User

	identifier, err := getUserIdentifierFromRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var user *models.User
	user, err = resolveManagedTargetUser(p, parentUser, identifier)
	if errors.Is(err, repo.ErrUserNotFound) || user == nil {
		http.Error(w, "User not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "Error getting user", http.StatusInternalServerError)
		return
	}

	if !isAncestor(parentUser, user) {
		p.deductUserCredit(parentUser, conf.XAPIFee)
		HandleUserChange(parentUser.ID, p)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	lockIDs := []uint{parentUser.ID, user.ID, user.PID}
	unlockRuntimeUsers := lockUserMutexesInOrder(p, lockIDs)
	defer unlockRuntimeUsers()
	cachedParent := userForLockedMutation(p, parentUser)
	runtimeUser := userForLockedMutation(p, user)
	var expiry time.Time
	errInvalidRateState := errors.New("invalid rate state")
	errInvalidCreditState := errors.New("invalid credit state")
	var directParent, updatedParent, usageBaselineParent *models.User
	err = p.user.WithUsersLockTx(lockIDs, func(tx *gorm.DB, lockedUsers map[uint]*models.User) error {
		lockedParent := lockedUsers[parentUser.ID]
		lockedChild := lockedUsers[user.ID]
		if lockedParent == nil || lockedChild == nil {
			return gorm.ErrRecordNotFound
		}
		p.mergeLatestUserUsageForLockedTx(lockedParent, cachedParent)
		if !canMutateLockedUser(ctx.User, lockedParent, true) || !isAncestor(lockedParent, lockedChild) || lockedChild.PID != user.PID {
			return errManagementAccessDenied
		}
		p.mergeLatestUserUsageForLockedTx(lockedChild, runtimeUser)
		usageBaselineParent = cloneUserScalars(lockedParent)
		user = cloneUserState(lockedChild)
		user.Status = false
		user.Suspended = true

		persistedAt := time.Now()
		updatedParent = lockedParent
		updatedParent.CreditGranted = 0
		updatedParent.UpdatedAt = persistedAt

		if len(lockedChild.CreditBalance) > 0 {
			childCredits := lockedChild.CreditBalance
			// Debt is always settled. Positive balance comes back only from accounts
			// above the TPD threshold, and never across a Level boundary.
			if lockedChild.TPD <= conf.TPDThreshold || (!isOwner(lockedParent) && lockedChild.Level != lockedParent.Level) {
				childCredits = models.RetainDebtBuckets(childCredits)
			}
			reference := fmt.Sprintf("Refund from %s [%s %d]", user.Name, user.Email, user.ID)
			settledBalance, refundGranted, settledExpiry, settleErr := models.SettleDelegatedCreditsOnDelete(
				updatedParent.CreditBalance,
				childCredits,
				lockedParent.Rates,
				lockedChild.Rates,
				conf.XAPIFee,
				reference,
			)
			if errors.Is(settleErr, models.ErrInvalidTransferScale) {
				return errInvalidRateState
			}
			if settleErr != nil {
				return errInvalidCreditState
			}
			updatedParent.CreditBalance = settledBalance
			updatedParent.CreditGranted = refundGranted
			expiry = settledExpiry
		}

		if err := tx.Delete(&models.User{}, user.ID).Error; err != nil {
			return err
		}

		updates := map[string]interface{}{
			"credit_granted": updatedParent.CreditGranted,
			"credit_balance": updatedParent.CreditBalance,
			"credit_used":    updatedParent.CreditUsed,
			"requests":       updatedParent.Requests,
			"updated_at":     persistedAt,
		}

		if user.PID == parentUser.ID {
			userN, err := p.user.CountByPIDInTx(tx, lockedParent.ID)
			if err != nil {
				return err
			}
			updatedParent.UserN = userN
			updates["user_n"] = userN
		} else if directParent = lockedUsers[user.PID]; directParent != nil {
			userN, err := p.user.CountByPIDInTx(tx, user.PID)
			if err != nil {
				return err
			}
			directParent.UserN = userN
			if err := tx.Model(&models.User{}).Where("id = ?", user.PID).Updates(map[string]interface{}{
				"user_n":     userN,
				"updated_at": persistedAt,
			}).Error; err != nil {
				return err
			}
		}

		return tx.Model(&models.User{}).Where("id = ?", lockedParent.ID).Updates(updates).Error
	})
	if err != nil {
		if errors.Is(err, errManagementAccessDenied) {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			http.Error(w, "User not found", http.StatusNotFound)
			return
		}
		if errors.Is(err, errInvalidRateState) {
			http.Error(w, "Invalid rate state", http.StatusBadRequest)
			return
		}
		if errors.Is(err, errInvalidCreditState) {
			http.Error(w, "Invalid credit state", http.StatusBadRequest)
			return
		}
		http.Error(w, "Error deleting user", http.StatusInternalServerError)
		return
	}

	publishParentAfterChildChange(p, updatedParent, usageBaselineParent, cachedParent)
	if directParent != nil {
		p.saveParentCountLocked(directParent, updatedParent.UpdatedAt)
	}
	cleanupDeletedUser(user, p)
	unlockRuntimeUsers()
	p.usage.DeleteUser(user.ID)

	HandleUserChange(user.ID, p)
	if directParent != nil {
		HandleUserChange(user.PID, p)
	}
	HandleUserChange(updatedParent.ID, p)

	p.setOperation(r, updatedParent, ActionDeleteUser, user, fmt.Sprintf("Deleted user: %s (%s), refunded: %.2f, balance was: %.2f", user.Name, user.Email, updatedParent.CreditGranted, models.CalculateBalance(user.CreditBalance)))
	SendDeleteEmail(p, user)
	if hasMaterialFundingChange(updatedParent.CreditGranted) {
		reference := fmt.Sprintf("Refund from %s [%s %d]", user.Name, user.Email, user.ID)
		SendFundedEmail(p, updatedParent, updatedParent.CreditGranted, models.CalculateBalance(updatedParent.CreditBalance), expiry, reference)
	}

	response := map[string]interface{}{
		"Action": "delete",
		"User": map[string]interface{}{
			"ID":            user.ID,
			"Name":          user.Name,
			"Email":         user.Email,
			"Rates":         user.Rates,
			"CreditBalance": user.CreditBalance,
		},
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, "Error encoding JSON", http.StatusInternalServerError)
	}
}

type batchCreditRequest struct {
	CreditGranted float64                `json:"CreditGranted"`
	IDs           []uint                 `json:"IDs"`
	Filters       map[string]interface{} `json:"Filters"`
	Order         string                 `json:"Order"`
	Days          *float64               `json:"Days"`
	// DaysExplicit distinguishes a user-entered short duration from the
	// management UI's automatic parent-expiry window. A false value makes the
	// source buckets authoritative. With a nil marker, a supplied Days value is
	// treated as explicit while an omitted Days value inherits source expiries.
	DaysExplicit *bool  `json:"DaysExplicit"`
	FundingType  string `json:"FundingType"`
	DryRun       bool   `json:"DryRun"`
}

type batchCreditResult struct {
	ID            uint    `json:"ID"`
	Name          string  `json:"Name,omitempty"`
	Email         string  `json:"Email,omitempty"`
	Status        string  `json:"Status"`
	Message       string  `json:"Message,omitempty"`
	CreditGranted float64 `json:"CreditGranted"`
	ParentDelta   float64 `json:"ParentDelta"`
	Balance       float64 `json:"Balance"`
}

type batchCreditResponse struct {
	Action              string              `json:"Action"`
	DryRun              bool                `json:"DryRun"`
	CreditGranted       float64             `json:"CreditGranted"`
	RequestedCount      int                 `json:"RequestedCount"`
	AppliedCount        int                 `json:"AppliedCount"`
	SkippedCount        int                 `json:"SkippedCount"`
	TotalChildDelta     float64             `json:"TotalChildDelta"`
	TotalParentDelta    float64             `json:"TotalParentDelta"`
	ParentBalanceBefore float64             `json:"ParentBalanceBefore"`
	ParentBalanceAfter  float64             `json:"ParentBalanceAfter"`
	ApiFee              float64             `json:"ApiFee"`
	Results             []batchCreditResult `json:"Results"`
}

func parseBatchCreditFilterFloat(field string, value interface{}) (float64, bool, error) {
	if value == nil {
		return 0, false, nil
	}
	switch v := value.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false, fmt.Errorf("Invalid filter %s", field)
		}
		return v, true, nil
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0, false, nil
		}
		parsed, err := strconv.ParseFloat(trimmed, 64)
		if err != nil {
			return 0, false, fmt.Errorf("Invalid filter %s", field)
		}
		if math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return 0, false, fmt.Errorf("Invalid filter %s", field)
		}
		return parsed, true, nil
	default:
		return 0, false, fmt.Errorf("Invalid filter %s", field)
	}
}

func parseBatchCreditFilterInt(field string, value interface{}) (int, bool, error) {
	parsed, ok, err := parseBatchCreditFilterFloat(field, value)
	if err != nil || !ok {
		return 0, ok, err
	}
	if parsed != math.Trunc(parsed) {
		return 0, false, fmt.Errorf("Invalid filter %s", field)
	}
	maxInt := int(^uint(0) >> 1)
	if parsed < float64(-maxInt-1) || parsed > float64(maxInt) {
		return 0, false, fmt.Errorf("Invalid filter %s", field)
	}
	return int(parsed), true, nil
}

func parseBatchCreditFilterString(value interface{}) (string, bool, error) {
	if value == nil {
		return "", false, nil
	}
	text, ok := value.(string)
	if !ok {
		return "", false, fmt.Errorf("Invalid string filter")
	}
	text = strings.TrimSpace(text)
	return text, text != "", nil
}

func buildBatchCreditFilters(raw map[string]interface{}) ([]repo.SubUserFilter, error) {
	if len(raw) == 0 {
		return nil, nil
	}

	filters := make([]repo.SubUserFilter, 0, len(raw))
	for field, value := range raw {
		switch strings.ToLower(strings.TrimSpace(field)) {
		case "id":
			parsed, ok, err := parseBatchCreditFilterInt(field, value)
			if err != nil {
				return nil, err
			}
			if ok && parsed > 0 {
				filters = append(filters, repo.WithSubUserID(uint(parsed)))
			}
		case "name":
			parsed, ok, err := parseBatchCreditFilterString(value)
			if err != nil {
				return nil, fmt.Errorf("Invalid filter %s", field)
			}
			if ok {
				filters = append(filters, repo.WithSubUserName(parsed))
			}
		case "email":
			parsed, ok, err := parseBatchCreditFilterString(value)
			if err != nil {
				return nil, fmt.Errorf("Invalid filter %s", field)
			}
			if ok {
				filters = append(filters, repo.WithSubUserEmail(parsed))
			}
		case "dna":
			parsed, ok, err := parseBatchCreditFilterString(value)
			if err != nil {
				return nil, fmt.Errorf("Invalid filter %s", field)
			}
			if ok {
				filters = append(filters, repo.WithSubUserDNA(parsed))
			}
		case "level":
			parsed, ok, err := parseBatchCreditFilterInt(field, value)
			if err != nil {
				return nil, err
			}
			if ok {
				filters = append(filters, repo.WithSubUserLevel(parsed))
			}
		case "gear":
			parsed, ok, err := parseBatchCreditFilterInt(field, value)
			if err != nil {
				return nil, err
			}
			if ok {
				filters = append(filters, repo.WithSubUserGear(parsed))
			}
		case "role":
			parsed, ok, err := parseBatchCreditFilterInt(field, value)
			if err != nil {
				return nil, err
			}
			if ok {
				filters = append(filters, repo.WithSubUserRole(parsed))
			}
		case "tier":
			parsed, ok, err := parseBatchCreditFilterInt(field, value)
			if err != nil {
				return nil, err
			}
			if ok {
				filters = append(filters, repo.WithSubUserTier(parsed))
			}
		case "factor":
			parsed, ok, err := parseBatchCreditFilterFloat(field, value)
			if err != nil {
				return nil, err
			}
			if ok {
				filters = append(filters, repo.WithSubUserFactor(parsed))
			}
		case "":
			continue
		default:
			return nil, fmt.Errorf("Unknown filter: %s", field)
		}
	}

	return filters, nil
}

func resolveBatchCreditTargets(p *ProxyHandler, parent *models.User, req batchCreditRequest) ([]uint, error) {
	if p == nil || parent == nil {
		return nil, fmt.Errorf("Unauthorized")
	}

	filters, err := buildBatchCreditFilters(req.Filters)
	if err != nil {
		return nil, err
	}
	if req.IDs != nil {
		ids := repo.OrderedUserIDs(req.IDs)
		if len(ids) == 0 {
			return nil, nil
		}
		if len(ids) > repo.MaxRecords {
			return nil, fmt.Errorf("Too many target users")
		}
		filters = append(filters, repo.WithSubUserIDs(ids))
	}

	targetIDs, err := p.user.BatchCreditTargetIDs(parent, req.Order, filters...)
	if err != nil {
		return nil, err
	}
	if len(targetIDs) > repo.MaxRecords {
		return nil, fmt.Errorf("Too many target users")
	}
	return targetIDs, nil
}

func isBatchCreditRequestError(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.HasPrefix(message, "Invalid ") ||
		strings.HasPrefix(message, "Unknown filter") ||
		strings.HasPrefix(message, "Too many ")
}

func resolveBatchCreditDays(days *float64, explicitOverride *bool) (creditDaysResolution, error) {
	if days == nil {
		return resolveCreditDays(map[string]interface{}{}, conf.UserFilter, float64(conf.MaxDaysToAdd), explicitOverride)
	}
	return resolveCreditDays(map[string]interface{}{"Days": *days}, conf.UserFilter, float64(conf.MaxDaysToAdd), explicitOverride)
}

func refreshUserTierFromChargeAmount(user *models.User) {
	if user == nil {
		return
	}
	switch {
	case user.ChargeAmount > 100000000000:
		user.Tier = 10
	case user.ChargeAmount > 10000000000:
		user.Tier = 9
	case user.ChargeAmount > 1000000000:
		user.Tier = 8
	case user.ChargeAmount > 100000000:
		user.Tier = 7
	case user.ChargeAmount > 10000000:
		user.Tier = 6
	case user.ChargeAmount > 1000000:
		user.Tier = 5
	case user.ChargeAmount > 100000:
		user.Tier = 4
	case user.ChargeAmount > 10000:
		user.Tier = 3
	case user.ChargeAmount > 1000:
		user.Tier = 2
	case user.ChargeAmount > 10:
		user.Tier = 1
	default:
		user.Tier = 0
	}
}

func finalizeBatchCreditUser(user *models.User, creditGranted float64) float64 {
	if user == nil {
		return 0
	}
	user.CreditGranted = creditGranted
	user.ChargeAmount += creditGranted
	balance := models.CalculateBalance(user.CreditBalance)
	if balance > 0 {
		user.ChargeAmount = max(user.CreditUsed, user.ChargeAmount)
	}
	refreshUserTierFromChargeAmount(user)
	user.Suspended = balance <= conf.BalanceLimit
	return balance
}

func batchCreditTransferFn(requestedFunding models.FundingSource, requestedFundingProvided bool) func(models.CreditBalance, float64, float64, string, ...time.Time) (models.CreditBalance, models.CreditBalance, error) {
	if requestedFundingProvided {
		return func(source models.CreditBalance, sourceAmount float64, targetScale float64, reference string, expiryCap ...time.Time) (models.CreditBalance, models.CreditBalance, error) {
			return models.TransferCreditBucketsByFunding(source, sourceAmount, targetScale, reference, requestedFunding, expiryCap...)
		}
	}
	return models.TransferCreditBucketsPreservingFunding
}

func applyBatchCreditReference(reference string, requestedFunding models.FundingSource, requestedFundingProvided bool) string {
	if requestedFundingProvided {
		return applyFundingReference(reference, requestedFunding)
	}
	return reference
}

func BatchCreditSubUsers(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateManagerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	parentUser := ctx.User

	var req batchCreditRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	if req.CreditGranted == 0 || math.IsInf(req.CreditGranted, 0) || math.IsNaN(req.CreditGranted) {
		http.Error(w, "CreditGranted must be a non-zero number", http.StatusBadRequest)
		return
	}
	if math.Abs(req.CreditGranted) > conf.MaxCreditLimit {
		http.Error(w, "CreditGranted exceeds maximum credit limit", http.StatusBadRequest)
		return
	}

	daysResolution, err := resolveBatchCreditDays(req.Days, req.DaysExplicit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	requestedFunding := models.FundingSourceAuto
	requestedFundingProvided := strings.TrimSpace(req.FundingType) != ""
	if requestedFundingProvided {
		requestedFunding, requestedFundingProvided, err = resolveRequestedFundingType(req.FundingType)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if err := ensureFundingRequestAllowed(parentUser, requestedFundingProvided); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}

	targetIDs, err := resolveBatchCreditTargets(p, parentUser, req)
	if err != nil {
		if isBatchCreditRequestError(err) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.Error(w, "Error resolving target users", http.StatusInternalServerError)
		return
	}

	response := batchCreditResponse{
		Action:         "batch_credit",
		DryRun:         req.DryRun,
		CreditGranted:  req.CreditGranted,
		RequestedCount: len(targetIDs),
		Results:        make([]batchCreditResult, 0, len(targetIDs)),
	}
	if len(targetIDs) == 0 {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(response); err != nil {
			http.Error(w, "Error encoding JSON", http.StatusInternalServerError)
		}
		return
	}

	lockIDs := append([]uint{parentUser.ID}, targetIDs...)
	unlockRuntimeUsers := lockUserMutexesInOrder(p, lockIDs)
	defer unlockRuntimeUsers()

	cachedParentUser := userForLockedMutation(p, parentUser)
	cachedUsers := make(map[uint]*models.User, len(targetIDs))
	for _, id := range targetIDs {
		if cached, found := getUserFromCacheByID(id, p); found && cached != nil {
			cachedUsers[id] = cached
		}
	}

	var (
		updatedParent       *models.User
		parentBaseline      *models.User
		updatedUsers        = make(map[uint]*models.User)
		userBaselines       = make(map[uint]*models.User)
		stagedUsageUpdates  []stagedUsageUpdate
		parentNeedsPersist  bool
		netParentCreditMove float64
	)

	err = p.user.WithUsersLockTx(lockIDs, func(tx *gorm.DB, lockedUsers map[uint]*models.User) error {
		lockedParent := lockedUsers[parentUser.ID]
		if lockedParent == nil {
			return gorm.ErrRecordNotFound
		}
		p.mergeLatestUserUsageForLockedTx(lockedParent, cachedParentUser)
		if !canMutateLockedUser(ctx.User, lockedParent, true) {
			return errManagementAccessDenied
		}
		parentBaseline = cloneUserScalars(lockedParent)
		workingParent := cloneUserState(lockedParent)
		response.ParentBalanceBefore = models.CalculateBalance(workingParent.CreditBalance)

		if !isOwner(workingParent) && conf.UserFilter && conf.XAPIFee > 0 {
			beforeFeeBalance := models.CalculateBalance(workingParent.CreditBalance)
			if stageUserCreditDeduction(workingParent, conf.XAPIFee, p, &stagedUsageUpdates) {
				parentNeedsPersist = true
				response.ApiFee = beforeFeeBalance - models.CalculateBalance(workingParent.CreditBalance)
			}
		}

		amount := math.Abs(req.CreditGranted)
		isGrant := req.CreditGranted > 0
		now := time.Now()
		expiryCap := time.Time{}
		// Owners create new buckets and therefore retain the configured default
		// duration. Delegated transfers only receive a cap when the caller
		// explicitly supplied Days; otherwise each source bucket keeps its own
		// expiry through TransferCreditBucketsPreservingFunding.
		if daysResolution.UseDelegatedDaysCap || isOwner(workingParent) {
			effectiveDays := daysResolution.Days
			if !daysResolution.UseDelegatedDaysCap {
				effectiveDays = daysResolution.DefaultDays
			}
			expiryCap = addExpiryByDays(now, effectiveDays)
			if !isOwner(workingParent) {
				expiryCap = delegatedCreditExpiryCap(workingParent.CreditBalance, expiryCap, now)
			}
		}
		stopGranting := false
		transferFn := batchCreditTransferFn(requestedFunding, requestedFundingProvided)

		for _, targetID := range targetIDs {
			lockedUser := lockedUsers[targetID]
			if lockedUser == nil {
				response.Results = append(response.Results, batchCreditResult{
					ID:      targetID,
					Status:  "skipped_not_found",
					Message: "Target user no longer exists",
				})
				continue
			}
			if !isAncestor(workingParent, lockedUser) {
				response.Results = append(response.Results, batchCreditResult{
					ID:      targetID,
					Name:    lockedUser.Name,
					Email:   lockedUser.Email,
					Status:  "skipped_forbidden",
					Message: "Target user is outside current account tree",
					Balance: models.CalculateBalance(lockedUser.CreditBalance),
				})
				continue
			}

			p.mergeLatestUserUsageForLockedTx(lockedUser, cachedUsers[targetID])
			userBaselines[targetID] = cloneUserScalars(lockedUser)
			user := cloneUserState(lockedUser)
			result := batchCreditResult{
				ID:      user.ID,
				Name:    user.Name,
				Email:   user.Email,
				Status:  "skipped",
				Balance: models.CalculateBalance(user.CreditBalance),
			}

			if stopGranting && isGrant && !isOwner(workingParent) {
				result.Status = "skipped_parent_insufficient"
				result.Message = "Parent balance is insufficient for a full allocation"
				response.Results = append(response.Results, result)
				continue
			}
			if !isOwner(workingParent) && (workingParent.Rates <= 0 || user.Rates <= 0) {
				result.Status = "skipped_invalid_rate"
				result.Message = "Invalid rate state"
				response.Results = append(response.Results, result)
				continue
			}
			// Credit does not cross a Level boundary. Updating the sub-user moves
			// it onto the parent's Level and clears its old balance first.
			if !isOwner(workingParent) && user.Level != workingParent.Level {
				result.Status = "skipped_level_mismatch"
				result.Message = "Sub-user is on a different Level; update it to follow the parent first"
				response.Results = append(response.Results, result)
				continue
			}

			parentDelta := 0.0
			if isGrant {
				if !isOwner(workingParent) {
					if user.Gear > workingParent.Gear {
						result.Status = "skipped_parent_gear"
						result.Message = "Parent gear is lower than sub-user gear"
						response.Results = append(response.Results, result)
						continue
					}
					parentDebit := amount / user.Rates * workingParent.Rates
					parentReference := fmt.Sprintf("Batch recharge to %s [%s %d] [%s]", user.Name, user.Email, user.ID, time.Now().Format(conf.TimeFormat))
					updatedParentCreditBalance, transferredCredits, transferErr := transferFn(
						workingParent.CreditBalance,
						parentDebit,
						user.Rates/workingParent.Rates,
						parentReference,
						expiryCap,
					)
					if errors.Is(transferErr, models.ErrInsufficientTransferBalance) {
						stopGranting = true
						result.Status = "skipped_parent_insufficient"
						result.Message = "Parent balance is insufficient for a full allocation"
						response.Results = append(response.Results, result)
						continue
					}
					if transferErr != nil {
						result.Status = "skipped_invalid_credit_state"
						result.Message = "Invalid parent credit state"
						response.Results = append(response.Results, result)
						continue
					}

					workingParent.CreditBalance = updatedParentCreditBalance
					user.CreditBalance = models.AppendCreditBuckets(user.CreditBalance, transferredCredits)
					parentDelta = -parentDebit
					netParentCreditMove += parentDelta
					parentNeedsPersist = true
				} else {
					reference := fmt.Sprintf("Batch recharge through %s [%s]", workingParent.Name, time.Now().Format(conf.TimeFormat))
					reference = applyBatchCreditReference(reference, requestedFunding, requestedFundingProvided)
					user.CreditBalance = models.UpdateBalance(user.CreditBalance, amount, reference, expiryCap)
				}
			} else {
				availableBalance := models.CalculateBalance(user.CreditBalance)
				if requestedFundingProvided {
					availableBalance = models.CalculateFundingBalance(user.CreditBalance, requestedFunding)
				}
				if availableBalance+1e-9 < amount {
					result.Status = "skipped_child_insufficient"
					result.Message = "Sub-user balance is insufficient for a full deduction"
					response.Results = append(response.Results, result)
					continue
				}

				if !isOwner(workingParent) {
					parentReference := fmt.Sprintf("Batch refund from %s [%s %d] [%s]", user.Name, user.Email, user.ID, time.Now().Format(conf.TimeFormat))
					parentReference = applyBatchCreditReference(parentReference, requestedFunding, requestedFundingProvided)
					updatedUserCreditBalance, transferredCredits, transferErr := transferFn(
						user.CreditBalance,
						amount,
						workingParent.Rates/user.Rates,
						parentReference,
					)
					if transferErr != nil {
						result.Status = "skipped_invalid_credit_state"
						result.Message = "Invalid sub-user credit state"
						response.Results = append(response.Results, result)
						continue
					}
					user.CreditBalance = updatedUserCreditBalance
					parentDelta = models.CalculateBalance(transferredCredits)
					workingParent.CreditBalance = models.AppendCreditBuckets(workingParent.CreditBalance, transferredCredits)
					netParentCreditMove += parentDelta
					parentNeedsPersist = true
				} else if requestedFundingProvided {
					reference := applyBatchCreditReference("Batch deduction", requestedFunding, requestedFundingProvided)
					user.CreditBalance = models.UpdateBalanceByFunding(user.CreditBalance, -amount, reference, requestedFunding)
				} else {
					user.CreditBalance = models.UpdateBalance(user.CreditBalance, -amount, "Batch deduction")
				}
			}

			actualCreditGranted := amount
			if !isGrant {
				actualCreditGranted = -amount
			}
			result.CreditGranted = actualCreditGranted
			result.ParentDelta = parentDelta
			result.Balance = finalizeBatchCreditUser(user, actualCreditGranted)
			result.Status = "applied"
			response.AppliedCount++
			response.TotalChildDelta += actualCreditGranted
			response.Results = append(response.Results, result)
			updatedUsers[user.ID] = user
		}

		workingParent.CreditGranted = netParentCreditMove
		response.ParentBalanceAfter = models.CalculateBalance(workingParent.CreditBalance)
		response.TotalParentDelta = response.ParentBalanceAfter - response.ParentBalanceBefore
		updatedParent = workingParent
		response.SkippedCount = len(response.Results) - response.AppliedCount

		if req.DryRun {
			return nil
		}

		persistedAt := time.Now()
		if parentNeedsPersist {
			updatedParent.UpdatedAt = persistedAt
			if err := p.user.UpdateUserInTx(tx, updatedParent); err != nil {
				return err
			}
		}
		for _, user := range updatedUsers {
			user.UpdatedAt = persistedAt
			if err := p.user.UpdateUserInTx(tx, user); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errManagementAccessDenied) {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			http.Error(w, "User not found", http.StatusNotFound)
			return
		}
		http.Error(w, "Error adjusting sub-user credits", http.StatusInternalServerError)
		return
	}

	var changedUserIDs []uint
	if !req.DryRun {
		if parentNeedsPersist && updatedParent != nil {
			mergeUsageDeltaFromLatestState(updatedParent, parentBaseline, cachedParentUser)
			publishCommittedUserLocked(p, updatedParent)
			p.saveUserLocked(updatedParent)
			changedUserIDs = append(changedUserIDs, updatedParent.ID)
		}

		for id, user := range updatedUsers {
			mergeUsageDeltaFromLatestState(user, userBaselines[id], cachedUsers[id])
			delInvalidUser(user.PartialKey, p)
			publishCommittedUserLocked(p, user)
			p.saveUserLocked(user)
			changedUserIDs = append(changedUserIDs, id)
		}
	}

	// Change notifications must run after releasing every user mutex. In
	// single-node mode their consumer reloads the same users, so it waits
	// behind this request; once its channel is full, this request would wait
	// on the channel in turn and neither could ever continue.
	unlockRuntimeUsers()
	if !req.DryRun {
		flushStagedUsageUpdates(p, stagedUsageUpdates)
		p.setOperation(r, updatedParent, ActionUpdateUser, updatedParent, fmt.Sprintf("Batch adjusted sub-user credits: granted %.2f, applied %d, skipped %d", req.CreditGranted, response.AppliedCount, response.SkippedCount))
	}
	for _, id := range changedUserIDs {
		HandleUserChange(id, p)
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, "Error encoding JSON", http.StatusInternalServerError)
	}
}

// The SQL list already contains the fallback rows. Overlay live snapshots
// first and pipeline only misses. Listing a large subtree must not populate
// runtime caches or issue another database query per inactive account.
func prepareUserList(p *ProxyHandler, users []models.User) {
	for batch := range slices.Chunk(users, 256) {
		var missing map[uint]int
		for i := range batch {
			id := batch[i].ID
			if live, found := getUserFromCacheByID(id, p); found {
				batch[i] = *snapshotUserState(p, id, live)
				continue
			}
			if missing == nil {
				missing = make(map[uint]int)
			}
			missing[id] = i
		}
		if len(missing) == 0 {
			continue
		}
		remote, _ := conf.Redis.GetUsersByIDs(slices.Collect(maps.Keys(missing)))
		for _, user := range remote {
			if i, ok := missing[user.ID]; ok {
				batch[i] = *user
			}
		}
		for id, i := range missing {
			// An account may have become active while Redis was responding.
			if live, found := getUserFromCacheByID(id, p); found {
				batch[i] = *snapshotUserState(p, id, live)
			} else {
				normalizeMutableUser(&batch[i])
			}
		}
	}
	for i := range users {
		users[i].SecretKey = "*"
		users[i].PublicKey = "*"
		users[i].PartialKey = "*"
		users[i].EncryptionKey = "*"
	}
}

func GetSubUsers(w http.ResponseWriter, r *http.Request, p *ProxyHandler, page int, size int, filters ...repo.SubUserFilter) {
	getManagedUsers(w, r, p, false, page, size, filters...)
}

func GetDescendants(w http.ResponseWriter, r *http.Request, p *ProxyHandler, page int, size int, filters ...repo.SubUserFilter) {
	getManagedUsers(w, r, p, true, page, size, filters...)
}

func getManagedUsers(w http.ResponseWriter, r *http.Request, p *ProxyHandler, descendants bool, page int, size int, filters ...repo.SubUserFilter) {
	ctx, status, err := authenticateManagerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	parent := ctx.User
	count, list, label := p.user.CountSubUsers, p.user.GetSubUsersOrdered, "sub-users"
	if descendants {
		count, list, label = p.user.CountDescendants, p.user.GetDescendantsOrdered, "descendants"
	}

	// Use the actual page size for both the offset and the response headers.
	size = min(size, repo.MaxRecords)
	total, err := count(parent.ID, filters...)
	if err != nil {
		p.deductUserCredit(parent, conf.XAPIFee)
		HandleUserChange(parent.ID, p)
		http.Error(w, "Error counting "+label, http.StatusInternalServerError)
		return
	}
	users, err := list(parent.ID, page, size, r.URL.Query().Get("order"), filters...)
	if err == nil {
		prepareUserList(p, users)
	}
	p.deductUserCredit(parent, conf.XAPIFee)
	HandleUserChange(parent.ID, p)
	if err != nil {
		http.Error(w, "Error getting "+label, http.StatusInternalServerError)
		return
	}

	w.Header().Set("X-Total-Count", strconv.FormatInt(total, 10))
	if page > 0 && size > 0 {
		totalPages := (int(total) + size - 1) / size
		w.Header().Set("X-Page", strconv.Itoa(page))
		w.Header().Set("X-Per-Page", strconv.Itoa(size))
		w.Header().Set("X-Total-Pages", strconv.Itoa(totalPages))
	}
	exposePaginationHeaders(w)
	p.setOperation(r, parent, ActionGetUsers, parent, fmt.Sprintf("Retrieved %d %s (page: %d, size: %d, total: %d)", len(users), label, page, size, total))
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(users); err != nil {
		http.Error(w, "Error encoding JSON", http.StatusInternalServerError)
	}
}

func UsersHandler(p *ProxyHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			switch r.URL.Path {
			case "/x-users":
				AddUser(w, r, p)
			case "/x-users/batch-credit":
				BatchCreditSubUsers(w, r, p)
			case "/x-self":
				rotateSelfKey(w, r, p)
			case "/x-news":
				createNews(w, r, p)
			default:
				if strings.HasPrefix(r.URL.Path, "/x-users/") {
					UpdateUser(w, r, p)
				} else if strings.HasPrefix(r.URL.Path, "/x-news/") {
					createNews(w, r, p)
				} else {
					http.Error(w, "Not found", http.StatusNotFound)
				}
			}
		case http.MethodPut:
			if r.URL.Path == "/x-users" || strings.HasPrefix(r.URL.Path, "/x-users/") {
				UpdateUser(w, r, p)
			} else {
				http.Error(w, "Not found", http.StatusNotFound)
			}
		case http.MethodDelete:
			if r.URL.Path == "/x-users" || strings.HasPrefix(r.URL.Path, "/x-users/") {
				DelUser(w, r, p)
			} else if r.URL.Path == "/x-news" || strings.HasPrefix(r.URL.Path, "/x-news/") {
				delNews(w, r, p)
			} else {
				http.Error(w, "Not found", http.StatusNotFound)
			}
		case http.MethodGet:
			if r.URL.Path == "/x-bill" {
				getBill(w, r, p)
			} else if r.URL.Path == "/x-users" || r.URL.Path == "/x-dna" {
				query := r.URL.Query()

				// 使用统一的参数解析函数（与 /x-keys 一致）
				page, size := parsePaginationParams(query)

				// 构建过滤器
				var filters []repo.SubUserFilter
				if subUserId := query.Get("id"); subUserId != "" {
					if id, err := strconv.Atoi(subUserId); err == nil {
						filters = append(filters, repo.WithSubUserID(uint(id)))
					}
				}
				if subUserName := query.Get("name"); subUserName != "" {
					filters = append(filters, repo.WithSubUserName(subUserName))
				}
				if subUserLevel := query.Get("level"); subUserLevel != "" {
					if level, err := strconv.Atoi(subUserLevel); err == nil {
						filters = append(filters, repo.WithSubUserLevel(level))
					}
				}
				if subUserEmail := query.Get("email"); subUserEmail != "" {
					filters = append(filters, repo.WithSubUserEmail(subUserEmail))
				}
				if subUserDNA := query.Get("dna"); subUserDNA != "" {
					filters = append(filters, repo.WithSubUserDNA(subUserDNA))
				}

				// 调用对应的处理函数
				switch r.URL.Path {
				case "/x-users":
					GetSubUsers(w, r, p, page, size, filters...)
				case "/x-dna":
					GetDescendants(w, r, p, page, size, filters...)
				}
			} else if subUserIdentifier, found := strings.CutPrefix(r.URL.Path, "/x-users/"); found {
				if id, err := strconv.Atoi(subUserIdentifier); err == nil {
					GetSubUsers(w, r, p, 0, 0, repo.WithSubUserID(uint(id)))
				} else if subUserIdentifier != "" {
					if strings.Contains(subUserIdentifier, "@") {
						GetSubUsers(w, r, p, 0, 0, repo.WithSubUserEmail(subUserIdentifier))
					} else if subUserIdentifier[0] == '.' {
						GetSubUsers(w, r, p, 0, 0, repo.WithSubUserDNA(subUserIdentifier))
					} else {
						match := subUserPathFilterPattern.FindStringSubmatch(subUserIdentifier)
						if len(match) > 2 {
							switch match[1] {
							case "L", "l":
								level, _ := strconv.Atoi(match[2])
								GetSubUsers(w, r, p, 0, 0, repo.WithSubUserLevel(level))
							case "G", "g":
								gear, _ := strconv.Atoi(match[2])
								GetSubUsers(w, r, p, 0, 0, repo.WithSubUserGear(gear))
							case "R", "r":
								role, _ := strconv.Atoi(match[2])
								GetSubUsers(w, r, p, 0, 0, repo.WithSubUserRole(role))
							case "T", "t":
								tier, _ := strconv.Atoi(match[2])
								GetSubUsers(w, r, p, 0, 0, repo.WithSubUserTier(tier))
							case "F", "f":
								factor, _ := strconv.ParseFloat(match[2], 64)
								GetSubUsers(w, r, p, 0, 0, repo.WithSubUserFactor(factor))
							}
						} else {
							GetSubUsers(w, r, p, 0, 0, repo.WithSubUserName(subUserIdentifier))
						}
					}
				} else {
					GetSubUsers(w, r, p, 0, 0)
				}
			} else if subUserIdentifier, found := strings.CutPrefix(r.URL.Path, "/x-dna/"); found {
				if id, err := strconv.Atoi(subUserIdentifier); err == nil {
					GetDescendants(w, r, p, 0, 0, repo.WithSubUserID(uint(id)))
				} else if subUserIdentifier != "" {
					if strings.Contains(subUserIdentifier, "@") {
						GetDescendants(w, r, p, 0, 0, repo.WithSubUserEmail(subUserIdentifier))
					} else if subUserIdentifier[0] == '.' {
						GetDescendants(w, r, p, 0, 0, repo.WithSubUserDNA(subUserIdentifier))
					} else {
						match := subUserPathFilterPattern.FindStringSubmatch(subUserIdentifier)
						if len(match) > 2 {
							switch match[1] {
							case "L", "l":
								level, _ := strconv.Atoi(match[2])
								GetDescendants(w, r, p, 0, 0, repo.WithSubUserLevel(level))
							case "G", "g":
								gear, _ := strconv.Atoi(match[2])
								GetDescendants(w, r, p, 0, 0, repo.WithSubUserGear(gear))
							case "R", "r":
								role, _ := strconv.Atoi(match[2])
								GetDescendants(w, r, p, 0, 0, repo.WithSubUserRole(role))
							case "T", "t":
								tier, _ := strconv.Atoi(match[2])
								GetDescendants(w, r, p, 0, 0, repo.WithSubUserTier(tier))
							case "F", "f":
								factor, _ := strconv.ParseFloat(match[2], 64)
								GetDescendants(w, r, p, 0, 0, repo.WithSubUserFactor(factor))
							}
						} else {
							GetDescendants(w, r, p, 0, 0, repo.WithSubUserName(subUserIdentifier))
						}
					}
				} else {
					GetDescendants(w, r, p, 0, 0)
				}
			} else {
				http.Error(w, "Not found", http.StatusNotFound)
			}
		default:
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		}
	}
}
