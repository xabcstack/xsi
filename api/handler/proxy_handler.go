package handler

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"math/rand"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httputil"
	"net/textproto"
	"net/url"
	"path"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"xsi/conf"
	"xsi/internal/xload"
	"xsi/internal/xstring"
	"xsi/models"
	"xsi/pkg/gjson"
	"xsi/pkg/sjson"
	"xsi/repo"

	"github.com/andybalholm/brotli"
	"github.com/gorilla/websocket"
	"github.com/klauspost/compress/zstd"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	maxRetryErrorBodySize         = 4 * 1024
	modelNotSupportedFragment     = "not supported"
	dailyUsageBarrierTimeout      = 2 * time.Second
	dailyUsageBaselineLoadTimeout = 5 * time.Second
	dailyUsageBaselineRetryBase   = time.Second
	dailyUsageBaselineRetryMax    = 30 * time.Second
	commandCodeProviderHost       = "api.commandcode.ai"
	commandCodePathMapperID       = 21
)

var (
	errRequestBodyTooLarge              = errors.New("request body too large")
	errAmbiguousRequestBody             = errors.New("ambiguous request body: a field occurs more than once")
	errUnreadableRequestBody            = errors.New("request body must be UTF-8")
	errDailyUsageBaselineUnconfirmed    = errors.New("daily usage baseline is not confirmed")
	errDailyUsagePersistenceUnavailable = errors.New("daily usage persistence is unavailable")
)

var (
	// Cache and status codes
	headerCache sync.Map // map[string]requestHeaderSetter

	// Model failure counters are scoped per tenant. A shared per-model counter
	// would let one owner's failing upstream push every other owner over the
	// SwitchOver threshold for the same model name.
	modelCancelCount  = make(map[ownerModelKey]int)
	modelCancelTime   = make(map[ownerModelKey]time.Time)
	modelSwitchStacks = make(map[ownerModelKey]*modelSwitchStack)
	modelSwitchSeq    int64

	// Mutexes for synchronization
	MuM sync.RWMutex
	MuL sync.Mutex
	MuK sync.Mutex

	// Mutexes for news
	MuN sync.RWMutex

	responseWriterPool = sync.Pool{
		New: func() interface{} {
			return &responseWriter{
				body: &bytes.Buffer{},
			}
		},
	}

	upgrader = websocket.Upgrader{
		EnableCompression: true,
		HandshakeTimeout:  10 * time.Second,
		CheckOrigin: func(r *http.Request) bool {
			return true
		},
	}

	keyChangeChan  = make(chan KeyChange, 1000)
	userChangeChan = make(chan UserChange, 1000)
)

const maskedErrorMessage = "The API is temporarily overloaded."

type requestHeaderSetter func(*http.Request, *models.Key)

type contextDataKeyType string

const contextDataKey contextDataKeyType = "contextData"

type modelSwitchSession struct {
	id int64
	// The owning tenant is the map key, not a session field: every session in
	// one stack belongs to the same owner by construction.
	ownerConfig *conf.OwnerConfig
	fromLevel   int
	toLevel     int
	timer       *time.Timer
	ready       bool
	startedAt   time.Time
}

type modelSwitchStack struct {
	baseLevel int
	sessions  []*modelSwitchSession
}

// boundedPersistenceErrors keeps checkpoint error reporting useful without
// retaining one error object for every failed write during a prolonged outage.
type boundedPersistenceErrors struct {
	first error
	count uint64
}

func (e *boundedPersistenceErrors) add(err error) {
	if err == nil {
		return
	}
	if e.first == nil {
		e.first = err
	}
	e.count++
}

func (e *boundedPersistenceErrors) err() error {
	if e == nil || e.first == nil {
		return nil
	}
	if e.count <= 1 {
		return e.first
	}
	return fmt.Errorf("%w (and %d additional persistence errors)", e.first, e.count-1)
}

func (e *boundedPersistenceErrors) take() error {
	if e == nil {
		return nil
	}
	err := e.err()
	e.first = nil
	e.count = 0
	return err
}

func headerSetterForModel(xModel string) requestHeaderSetter {
	switch {
	case xstring.Match(conf.OpenaiPattern, xModel):
		return func(req *http.Request, key *models.Key) {
			req.Header.Set("Authorization", "Bearer "+key.SecretKey)
		}
	case xstring.Match(conf.ClaudePattern, xModel):
		return func(req *http.Request, key *models.Key) {
			req.Header.Set("x-api-key", key.SecretKey)
		}
	default:
		return func(req *http.Request, key *models.Key) {
			req.Header.Set("Authorization", "Bearer "+key.SecretKey)
		}
	}
}

func populateHeaderCache() {

	chatModels := []map[string]ChatModel{
		ChatPricing,
		FineTuningPricing,
	}

	for _, chatModel := range chatModels {
		for xModel := range chatModel {
			headerCache.Store(xModel, headerSetterForModel(xModel))
		}
	}

	for xModel := range AudioPricing {
		headerCache.Store(xModel, headerSetterForModel(xModel))
	}

	for xModel := range ImgPricing {
		headerCache.Store(xModel, headerSetterForModel(xModel))
	}

	for xModel := range VideoPricing {
		headerCache.Store(xModel, headerSetterForModel(xModel))
	}

	for xModel := range CallPricing {
		headerCache.Store(xModel, headerSetterForModel(xModel))
	}

	for xModel := range RerankPricing {
		headerCache.Store(xModel, headerSetterForModel(xModel))
	}
}

func init() {
	populateHeaderCache()
}

// Bounded reconnect backoff for the cross-instance invalidation channels.
const (
	redisSubscriptionRetryBase = time.Second
	redisSubscriptionRetryMax  = 30 * time.Second
)

// consumeRedisSubscription keeps a Redis subscription alive for the life of the
// process. Both the initial Receive and the delivery channel can fail while
// Redis is briefly unavailable — notably during a rolling restart — and
// returning on the first error would silently disable cross-instance key and
// user invalidation until the next process restart, leaving this instance
// serving stale credentials. Reconnect with bounded backoff instead.
func (p *ProxyHandler) startRedisSubscription(
	name string,
	open func() *redis.PubSub,
	handle func(*redis.Message),
) {
	// Register with the shutdown WaitGroup before the goroutine exists, so
	// FinalCheckpoint can never observe a zero counter that is about to be
	// incremented.
	p.redisSubscriptionsWG.Add(1)
	go func() {
		defer p.redisSubscriptionsWG.Done()
		p.consumeRedisSubscription(name, open, handle)
	}()
}

// consumeRedisSubscription keeps a Redis subscription alive for the life of the
// process. Redis can be briefly unavailable — notably during a rolling
// restart — and giving up on the first error would silently disable
// cross-instance key and user invalidation until the next process restart.
// Reconnect with bounded backoff; the backoff is interruptible by shutdown.
func (p *ProxyHandler) consumeRedisSubscription(
	name string,
	open func() *redis.PubSub,
	handle func(*redis.Message),
) {
	stop := p.redisSubscriptionStopSignal()
	backoff := redisSubscriptionRetryBase
	for !p.closing.Load() {
		if p.serveRedisSubscription(name, open, handle, stop) {
			backoff = redisSubscriptionRetryBase
		}
		if p.closing.Load() {
			return
		}

		timer := time.NewTimer(backoff)
		select {
		case <-stop:
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff = min(backoff*2, redisSubscriptionRetryMax)
	}
}

// serveRedisSubscription opens one subscription and delivers its messages until
// the channel closes or shutdown begins. It reports whether the subscription was
// established, so the caller can reset its backoff.
//
// A watcher closes the PubSub on the stop signal for the connection's whole
// lifetime, including the initial Receive: go-redis runs that without a read
// deadline, so a Redis that accepted the TCP connection but never acknowledges
// SUBSCRIBE would otherwise hold shutdown until the flush timeout.
func (p *ProxyHandler) serveRedisSubscription(
	name string,
	open func() *redis.PubSub,
	handle func(*redis.Message),
	stop <-chan struct{},
) bool {
	pubsub := open()
	if pubsub == nil {
		log.Printf("Redis %s: failed to open subscription", name)
		return false
	}
	defer pubsub.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-stop:
			_ = pubsub.Close()
		case <-done:
		}
	}()

	if _, err := pubsub.Receive(context.Background()); err != nil {
		if !p.closing.Load() {
			log.Printf("Redis %s: failed to subscribe: %v", name, err)
		}
		return false
	}
	for msg := range pubsub.Channel() {
		if p.closing.Load() {
			return true
		}
		handle(msg)
	}
	if !p.closing.Load() {
		log.Printf("Redis %s: subscription ended; reconnecting", name)
	}
	return true
}

func (p *ProxyHandler) subscribeKeyChange() {
	if conf.SingleMode {
		go func() {
			for msg := range keyChangeChan {
				if p.closing.Load() {
					continue
				}
				log.Printf("\033[1;93mChan Received Message %d\033[0m", msg.OwnerID)
				p.LoadKeysForOwner(msg.OwnerID, msg.EncryptionKey)
			}
		}()
	} else {
		p.startRedisSubscription(
			"KeyChange",
			func() *redis.PubSub { return conf.Redis.PSubscribe("KeyChange:*") },
			func(msg *redis.Message) {
				log.Printf("Redis message received: channel=%s", msg.Channel)

				var keyChange KeyChange
				if err := json.Unmarshal([]byte(msg.Payload), &keyChange); err != nil {
					log.Printf("Failed to unmarshal KeyChange: %v", err)
					return
				}
				p.LoadKeysForOwner(keyChange.OwnerID, keyChange.EncryptionKey)
			},
		)
	}
}

// Keep the published pointer stable. A notification sourced from local
// memory may be older than the live configuration by the time it arrives.
func (p *ProxyHandler) mergeUserChangeIntoLive(live, incoming *models.User, fromMemory, sharedBaseline bool) bool {
	mu := p.getUserLock(incoming.ID)
	mu.Lock()
	defer mu.Unlock()

	var merged bool
	if fromMemory {
		merged = mergeUsageFromRedis(live, incoming)
	} else {
		previous := *live
		applyUserState(live, incoming)
		if sharedBaseline && mu.hasPending() && !mu.pending.retrySnapshot {
			// Apply only our local charges to the newly granted buckets.
			mu.pending.apply(live)
			merged = true
		} else {
			merged = mergeUsageFromRedis(live, &previous)
		}
	}
	normalizeMutableUser(live)
	return normalizeUserCredits(live) || merged
}

func (p *ProxyHandler) finishUserChange(
	change UserChange, liveUser *models.User, previous string, persistUsage bool,
) {
	userID := change.UserID
	// A notification is a configuration refresh, not a new request.
	mu := p.getUserLock(userID)
	mu.Lock()
	pending := mu.hasPending()
	// Receiving a configuration update is normally read-only. An observer
	// echoing its copy could overwrite a peer's settlement of local charges.
	if change.Settled || (previous != "" && !pending) {
		partial := liveUser.PartialKey
		mu.Unlock()
		delInvalidUser(partial, p)
		return
	}
	var finalSnapshot *models.User
	var writeErr error
	if !conf.SingleMode && pending {
		mu.Unlock()
		finalSnapshot, writeErr = p.saveSharedAccount(userID, liveUser, mu, previous)
	} else {
		finalSnapshot = mu.takeSnapshot(liveUser)
		mu.Unlock()
		if conf.SingleMode {
			writeErr = mu.writeSnapshot(finalSnapshot)
		} else {
			// Fill a cache miss only if another gateway hasn't filled it.
			saved, err := conf.Redis.UpdateUserIfUnchanged(finalSnapshot, "")
			if err != nil {
				log.Printf("HandleUserChange: failed to cache user %d: %v", userID, err)
			}
			if !saved {
				return
			}
		}
	}
	if writeErr != nil {
		log.Printf("HandleUserChange: failed to update Redis for %d: %v", userID, writeErr)
	}
	if finalSnapshot == nil {
		return
	}

	if persistUsage {
		var err error
		if pending {
			err = p.user.UpdateUsage(userID, finalSnapshot.CreditBalance, finalSnapshot.CreditUsed, finalSnapshot.Requests)
		} else {
			err = p.user.UpdateNormalizedUsage(context.Background(), finalSnapshot, !conf.SingleMode)
		}
		if err != nil {
			log.Printf("HandleUserChange: failed to persist merged credits for user %d: %v", finalSnapshot.ID, err)
		}
	}

	delInvalidUser(finalSnapshot.PartialKey, p)
	if !conf.SingleMode && pending && writeErr == nil {
		// Only a gateway that added usage sends a follow-up. Receivers
		// refresh their caches without publishing or writing back again.
		publishUserChange(UserChange{UserID: userID, Settled: true})
	}
}

func (p *ProxyHandler) handleUserChange(change UserChange) {
	p.handleUserChangeWithObserver(change, nil)
}

// handleUserChangeWithObserver exposes the final pre-publication boundary to
// package tests without installing a mutable production hook.
func (p *ProxyHandler) handleUserChangeWithObserver(change UserChange, beforePublish func()) {
	userID := change.UserID
	if p.closing.Load() {
		return
	}
	mu := p.getUserLock(userID)
	mu.persist.Lock()
	defer mu.persist.Unlock()
	if mu.deleted.Load() {
		return
	}
	var user, redisUser *models.User
	var previous string
	var redisErr error
	var loadedFromDB, loadedFromLiveCache bool
	if conf.SingleMode {
		if cached, found := getUserFromCacheByID(userID, p); found {
			user = snapshotUserState(p, userID, cached)
			loadedFromLiveCache = true
		}
	}
	if user == nil {
		// Capture the shared revision BEFORE reading SQL configuration.
		// A later rotation or charge must invalidate our conditional write.
		redisUser, previous, redisErr = conf.Redis.GetUserForUpdate(userID)
		if conf.SingleMode && redisUser != nil {
			user, redisUser, previous = redisUser, nil, ""
		}
	}
	if user == nil {
		current, err := p.user.Get(userID)
		switch {
		case err == nil:
			user, loadedFromDB = current, true
		case errors.Is(err, repo.ErrUserNotFound):
			addInvalidUserByID(userID, p)
			return
		case redisUser != nil:
			user, redisUser = redisUser, nil
		default:
			log.Printf("HandleUserChange: failed to load user %d: db=%v redis=%v", userID, err, redisErr)
			return
		}
	}

	normalizeMutableUser(user)
	log.Printf("\033[1;93mReceived Message %d \033[0m[\033[0;97m %s %d.%d %d \033[0m]", user.ID, user.Name, user.PID, user.ID, user.Level)

	shared := !conf.SingleMode && previous != ""
	usageChanged := mergeUsageFromRedis(user, redisUser)
	usageChanged = normalizeUserCredits(user) || usageChanged

	if beforePublish != nil {
		beforePublish()
	}

	liveUser, published := publishMutableUser(userID, user, p)
	if !published {
		usageChanged = p.mergeUserChangeIntoLive(liveUser, user, loadedFromLiveCache, shared) || usageChanged
	}

	// SQL configuration, including a revocation, must still reach memory
	// during a Redis error. Do not replace an unreadable shared balance.
	if !conf.SingleMode && redisErr != nil && !errors.Is(redisErr, repo.ErrUserNotFound) {
		log.Printf("HandleUserChange: failed to read shared usage for %d: %v", userID, redisErr)
		return
	}
	p.finishUserChange(change, liveUser, previous, loadedFromDB && usageChanged)
}

func (p *ProxyHandler) subscribeUserChange() {
	if conf.SingleMode {
		go func() {
			for msg := range userChangeChan {
				if p.closing.Load() {
					continue
				}
				p.handleUserChange(msg)
			}
		}()
	} else {
		p.startRedisSubscription(
			"UserChange",
			func() *redis.PubSub { return conf.Redis.Subscribe("UserChange") },
			func(msgBytes *redis.Message) {
				// Decode into a fresh value and check the error: a shared
				// variable would replay the previous UserID whenever a payload
				// fails to decode, invalidating an unrelated user.
				var msg UserChange
				if err := json.Unmarshal([]byte(msgBytes.Payload), &msg); err != nil {
					log.Printf("Redis UserChange: invalid payload: %v", err)
					return
				}
				p.handleUserChange(msg)
			},
		)
	}
}

func (p *ProxyHandler) LoadKeysForOwner(oid uint, encryptionKey string) {
	if p.closing.Load() {
		return
	}
	lock := p.getUserLock(oid)
	lock.Lock()
	defer lock.Unlock()

	// 在单租户模式下，如果是 OID=1 的用户且全局密钥未初始化，则设置全局 EncryptionKey
	if conf.SingleTenant && oid == 1 && GetGlobalEncryptionKey() == "" {
		SetGlobalEncryptionKey(encryptionKey)
	}

	keys, err := p.key.GetKeysByOwner(oid, encryptionKey)
	if err != nil {
		log.Printf("Failed to get keys for owner %d: %v", oid, err)
		return
	}

	for _, k := range keys {
		// Refresh per-key local markers first so in-flight requests can observe the
		// latest policy before any sleep/reload reconciliation completes.
		p.markKeyOwner(k.ID, oid)
		p.markKeyNoSleep(k.ID, k.NoSleep)
	}

	// Rebuild any distributed manual-sleep / wake overrides before reconciling timers.
	p.syncDistributedKeySleepState(keys)

	// Reconcile any in-memory sleep timers based on the latest key list for this owner.
	// This makes disabled/deleted keys disappear from "SleepingKeys" immediately across instances.
	p.reconcileKeySleepTimersForOwner(oid, keys)
	p.refreshSleepingKeySnapshots(keys)

	// Snapshot current sleeping key IDs so reloading round-robin does not prematurely
	// re-activate keys that are still in cooldown. This snapshot and the
	// authority checks below intentionally happen before MuK is acquired; a
	// Redis marker lookup must not hold the global round-robin lock.
	sleepingSet := make(map[uint]struct{})
	p.timersMu.RLock()
	if keyTimers, ok := p.timers["key"]; ok && len(keyTimers) > 0 {
		sleepingSet = make(map[uint]struct{}, len(keyTimers))
		for id := range keyTimers {
			sleepingSet[id] = struct{}{}
		}
	}
	p.timersMu.RUnlock()

	selectableKeys := make([]*models.Key, 0, len(keys))
	for _, k := range keys {
		if keySelectable(k) {
			selectableKeys = append(selectableKeys, k)
		}
	}

	MuK.Lock()
	defer MuK.Unlock()

	p.ownerDataMu.RLock()
	currentOwnerRR := p.ownerRoundRobins[oid]
	previousOwnerRR := make(map[int]*xload.RoundRobin[models.Key], len(currentOwnerRR))
	for level, rr := range currentOwnerRR {
		previousOwnerRR[level] = rr
	}
	p.ownerDataMu.RUnlock()

	ownerKeys := make(map[int]*xload.RoundRobin[models.Key])
	keysByLevel := make(map[int][]*models.Key)
	levelSet := make(models.LevelSet)
	activeKeyCount := 0
	sleepingKeyCount := 0

	for _, k := range selectableKeys {
		if _, sleeping := sleepingSet[k.ID]; sleeping {
			sleepingKeyCount++
			continue
		}
		activeKeyCount++
		keysByLevel[k.Level] = append(keysByLevel[k.Level], k)
		levelSet[k.Level] = struct{}{}
	}

	for level, levelKeys := range keysByLevel {
		rr, _ := xload.NewRoundRobin(levelKeys...)
		ownerKeys[level] = rr
		configureRoundRobinStart(rr, previousOwnerRR[level])
	}

	p.ownerDataMu.Lock()
	p.ownerRoundRobins[oid] = ownerKeys
	p.rebuildOwnerKeyIndexLocked(oid)
	p.ownerLevels[oid] = levelSet
	p.ownerDataMu.Unlock()

	log.Printf("Loaded %d keys for owner %d (active=%d, sleeping=%d)", len(keys), oid, activeKeyCount, sleepingKeyCount)
}

func configureRoundRobinStart(rr *xload.RoundRobin[models.Key], previous *xload.RoundRobin[models.Key]) {
	if rr == nil {
		return
	}

	length := rr.Len()
	if length <= 1 {
		rr.SetNextPosition(0)
		return
	}

	if previous != nil {
		rr.SetNextPosition(previous.Index.Load() + 1)
		return
	}

	// Cold start: pick a random first slot so restarts do not keep favoring the front of the pool.
	rr.SetNextPosition(uint32(rand.Intn(int(length))))
}

func (p *ProxyHandler) saveCache() {
	ticker := time.NewTicker(conf.SaveCacheInterval)
	go func() {
		defer ticker.Stop()
		for {
			<-ticker.C
			if p.closing.Load() {
				return
			}
			date, month := p.currentUsagePeriod()
			p.SaveUserCache(date, month)
		}
	}()
}

func buildRequestUsageUpdate(usage *Usage, billingModel string, creditUsed float64) repo.UpdateUsage {
	requests := 1
	if usage.Continuation && usage.continuationDate == usage.Date {
		requests = 0
	}
	return repo.UpdateUsage{
		UserID:             usage.User.ID,
		Requests:           requests,
		Prompt:             usage.Prompt,
		Completion:         usage.Completion,
		Reasoning:          usage.Reasoning,
		CreditUsed:         creditUsed,
		TrackBusinessQuota: usage.TrackBusinessQuota,
		Month:              usage.Month,
		Date:               usage.Date,
		Model:              billingModel,
		Find:               usage.Find,
		PageN:              usage.PageN,
		QueryN:             usage.QueryN,
		ImageN:             usage.ImageN,
		ImageCost:          usage.ImageCost,
		SizeHigh:           usage.SizeHigh,
		SizeMedium:         usage.SizeMedium,
		SizeLow:            usage.SizeLow,
		CachedDetails:      usage.CachedDetails,
		PromptDetails:      usage.PromptDetails,
		CompletionDetails:  usage.CompletionDetails,
	}
}

type usageLogProjection struct {
	daily             *repo.UserStats
	monthlyCreditUsed float64
	monthlyRequests   int
	dailyTokenSummary TokenSummary
	usagePercentage   float64
	requestPercentage float64
	dailyCostShare    float64
}

func safePercent(numerator, denominator float64) float64 {
	if denominator <= 0 {
		return 0
	}
	return numerator / denominator * 100
}

// The monthly side only feeds two log figures, so it arrives as totals rather
// than a copied stats object.
func projectUsageLogProjection(dailyUsage *repo.UserStats, monthlyCreditUsed float64, monthlyRequests int, update repo.UpdateUsage, totalUsersDailyUsage float64) usageLogProjection {
	projectedDaily := repo.ApplyUsageUpdate(dailyUsage, update)
	monthlyCreditUsed += update.CreditUsed
	monthlyRequests += update.Requests

	return usageLogProjection{
		daily:             projectedDaily,
		monthlyCreditUsed: monthlyCreditUsed,
		monthlyRequests:   monthlyRequests,
		dailyTokenSummary: tokenSummaryFromUserStats(projectedDaily),
		usagePercentage:   safePercent(projectedDaily.CreditUsed, monthlyCreditUsed),
		requestPercentage: safePercent(float64(projectedDaily.Requests), float64(monthlyRequests)),
		dailyCostShare:    safePercent(projectedDaily.CreditUsed, totalUsersDailyUsage),
	}
}

func shouldSendBalanceReminder(balance, userMinBalance, dailyCreditUsed float64) bool {
	if balance <= userMinBalance || dailyCreditUsed <= 0 {
		return false
	}
	return balance < 3*dailyCreditUsed
}

func normalizeUserCredits(user *models.User) bool {
	if user == nil {
		return false
	}
	before := append(models.CreditBalance(nil), user.CreditBalance...)
	user.CreditBalance = models.CleanExpiredCredits(user.CreditBalance)
	return !reflect.DeepEqual(before, user.CreditBalance)
}

func mergeUsageFromRedis(user *models.User, redisUser *models.User) bool {
	if user == nil || redisUser == nil {
		return false
	}
	// Batching charges changes floating-point addition order. When request
	// counts match, let a newer grant win a rounding tie. Bound the tolerance
	// by both credit precision and the size of the accumulated usage.
	delta := redisUser.CreditUsed - user.CreditUsed
	usageAhead := delta > 0 || redisUser.Requests > user.Requests
	if redisUser.Requests == user.Requests && math.Abs(delta) <= min(1e-9, math.Abs(user.CreditUsed)*1e-12) {
		usageAhead = redisUser.UpdatedAt.After(user.UpdatedAt) || (delta > 0 && redisUser.UpdatedAt.Equal(user.UpdatedAt))
	}
	if !usageAhead {
		return false
	}
	user.CreditBalance = redisUser.CreditBalance
	user.CreditUsed = max(user.CreditUsed, redisUser.CreditUsed)
	user.Requests = max(user.Requests, redisUser.Requests)
	if redisUser.UpdatedAt.After(user.UpdatedAt) {
		user.UpdatedAt = redisUser.UpdatedAt
	}
	return true
}

func (p *ProxyHandler) deleteInactiveUser(id uint, cutoff time.Time) (*models.User, error) {
	mu := p.getUserLock(id)
	mu.lockForChange()
	defer mu.unlockForChange()
	if mu.deleted.Load() || mu.hasPending() {
		return nil, nil
	}
	// Do not warm a candidate or refresh its activity during inspection.
	if value, ok := p.userCache.Load(id); ok {
		if user := value.(*models.User); isRoot(user) || user.UpdatedAt.After(cutoff) {
			return nil, nil
		}
	}
	shared, err := conf.Redis.GetUserByID(id)
	if err != nil && !errors.Is(err, repo.ErrUserNotFound) {
		return nil, err
	}
	if shared != nil && (isRoot(shared) || shared.UpdatedAt.After(cutoff)) {
		return nil, nil
	}
	user, err := p.user.DeleteInactive(id, cutoff)
	if user != nil {
		cleanupDeletedUser(user, p)
	}
	return user, err
}

func (p *ProxyHandler) cleanInactiveUsers() {
	now := time.Now()
	warnCutoff := now.AddDate(0, 0, -360)
	deleteCutoff := now.AddDate(0, 0, -365)

	deleteIDs, err := conf.Redis.UserUpdatedIDsByScore("-inf", fmt.Sprintf("%d", deleteCutoff.Unix()))
	if err != nil {
		log.Printf("failed to get delete candidates from user-updated index: %v", err)
		return
	}

	warnIDs, err := conf.Redis.UserUpdatedIDsByScore(fmt.Sprintf("(%d", deleteCutoff.Unix()), fmt.Sprintf("%d", warnCutoff.Unix()))
	if err != nil {
		log.Printf("failed to get warning candidates from user-updated index: %v", err)
		return
	}

	if len(deleteIDs) == 0 && len(warnIDs) == 0 {
		return
	}

	for _, userID := range deleteIDs {
		user, err := p.deleteInactiveUser(userID, deleteCutoff)
		if err != nil {
			log.Printf("Error deleting inactive user %d: %v", userID, err)
			continue
		}
		if user == nil {
			continue
		}
		p.usage.DeleteUser(userID)
		HandleUserChange(userID, p)

		parentMu := p.getUserLock(user.PID)
		parentMu.lockForChange()
		var parent *models.User
		at := time.Now()
		err = p.user.WithParentLockTx(user.PID, func(tx *gorm.DB, lockedParent *models.User) error {
			userN, err := p.user.CountByPIDInTx(tx, lockedParent.ID)
			if err != nil {
				return err
			}
			parent = lockedParent
			parent.UserN = userN
			return tx.Model(&models.User{}).Where("id = ?", parent.ID).
				Updates(map[string]interface{}{"user_n": userN, "updated_at": at}).Error
		})
		if err == nil {
			p.saveParentCountLocked(parent, at)
		}
		parentMu.unlockForChange()
		if err != nil {
			log.Printf("Error updating parent user %d: %v", user.PID, err)
			continue
		}
		HandleUserChange(user.PID, p)
	}

	for _, userID := range warnIDs {
		user, ok := getUserByID(userID, p)
		if !ok || isRoot(user) || user.UpdatedAt.After(warnCutoff) {
			continue
		}

		times := p.local.Get(fmt.Sprintf("Expiry:%d", user.ID))
		if times > 1 {
			continue
		}
		user.CreditBalance = models.CleanExpiredCredits(user.CreditBalance)
		balance := models.CalculateBalance(user.CreditBalance)
		SendExpiryEmail(p, user, balance)
	}
}

func (p *ProxyHandler) currentUsagePeriod() (date, month string) {
	if p == nil {
		return "", ""
	}
	p.usagePeriodMu.RLock()
	date, month = p.date, p.month
	p.usagePeriodMu.RUnlock()
	return date, month
}

func (p *ProxyHandler) initializeUsagePeriod(at time.Time) {
	p.usagePeriodMu.Lock()
	p.date = at.Format(conf.DateFormat)
	p.month = at.Format(conf.MonthFormat)
	if p.dailyUsageOther == nil {
		p.dailyUsageOther = make(map[string]float64)
	}
	p.usagePeriodMu.Unlock()
}

// addDailyUsageForDate keeps the global fast-path counter tied to p.date.
// Charges already stamped for the next day wait in a side bucket until the
// rollover; an old-date late arrival likewise never contaminates today's sum.
func (p *ProxyHandler) addDailyUsageForDate(date string, amount float64) {
	if p == nil || amount == 0 {
		return
	}
	p.usagePeriodMu.RLock()
	if date == p.date {
		usersDailyUsage.Add(amount)
		p.usagePeriodMu.RUnlock()
		return
	}
	p.usagePeriodMu.RUnlock()

	p.usagePeriodMu.Lock()
	if date == p.date {
		usersDailyUsage.Add(amount)
	} else {
		if p.dailyUsageOther == nil {
			p.dailyUsageOther = make(map[string]float64)
		}
		p.dailyUsageOther[date] += amount
	}
	p.usagePeriodMu.Unlock()
}

// applyDailyUsageBaselineForDate publishes baseline inclusion atomically with
// the counter update. Rollover therefore cannot observe "confirmed" without
// also knowing whether its detached total actually contains the Redis value.
func (p *ProxyHandler) applyDailyUsageBaselineForDate(date string, amount float64, state *dailyUsageBaselineState) {
	p.usagePeriodMu.Lock()
	defer p.usagePeriodMu.Unlock()
	if p.date != "" && date < p.date {
		state.confirmed.Store(true)
		return
	}
	if p.date == "" || date == p.date {
		if amount != 0 {
			usersDailyUsage.Add(amount)
		}
		state.applied.Store(true)
		state.confirmed.Store(true)
		return
	}
	if amount != 0 {
		if p.dailyUsageOther == nil {
			p.dailyUsageOther = make(map[string]float64)
		}
		p.dailyUsageOther[date] += amount
	}
	state.applied.Store(true)
	state.confirmed.Store(true)
}

func (p *ProxyHandler) dailyUsageBaselineApplied(date string) bool {
	value, ok := p.dailyUsageBaselines.Load(date)
	if !ok {
		return false
	}
	state, ok := value.(*dailyUsageBaselineState)
	return ok && state.confirmed.Load() && state.applied.Load()
}

func (p *ProxyHandler) rolloverUsagePeriod(at time.Time) (string, float64, bool, bool) {
	newDate := at.Format(conf.DateFormat)
	newMonth := at.Format(conf.MonthFormat)
	p.usagePeriodMu.Lock()
	defer p.usagePeriodMu.Unlock()
	if p.date == newDate {
		p.month = newMonth
		return "", 0, false, false
	}
	oldDate := p.date
	baselineIncluded := p.dailyUsageBaselineApplied(oldDate)
	oldTotal := usersDailyUsage.Swap(0)
	p.date, p.month = newDate, newMonth
	if nextTotal := p.dailyUsageOther[newDate]; nextTotal != 0 {
		usersDailyUsage.Add(nextTotal)
		delete(p.dailyUsageOther, newDate)
	}
	return oldDate, oldTotal, baselineIncluded, true
}

// persistDetachedDailyUsageLocked requires dailyUsagePersistMu. Keeping the
// rollover snapshot and its HSET in one serialization domain prevents a
// periodic save from publishing an older snapshot after this write.
func (p *ProxyHandler) persistDetachedDailyUsageLocked(date string, total float64, baselineIncluded bool) {
	if date == "" {
		return
	}
	pending := dailyUsagePendingWrite{amount: total, absolute: baselineIncluded}
	if !pending.absolute && pending.amount == 0 {
		return
	}
	if err := p.writePendingDailyUsage(date, pending); err == nil {
		p.dailyUsagePendingMu.Lock()
		if current, ok := p.dailyUsagePending[date]; ok && current == pending {
			delete(p.dailyUsagePending, date)
		}
		p.dailyUsagePendingMu.Unlock()
		return
	}
	p.dailyUsagePendingMu.Lock()
	if p.dailyUsagePending == nil {
		p.dailyUsagePending = make(map[string]dailyUsagePendingWrite)
	}
	p.dailyUsagePending[date] = pending
	p.dailyUsagePendingMu.Unlock()
}

func (p *ProxyHandler) writePendingDailyUsage(date string, pending dailyUsagePendingWrite) error {
	if conf.Redis == nil {
		return errDailyUsagePersistenceUnavailable
	}
	if pending.absolute {
		return conf.Redis.HSet("Usage", date, pending.amount)
	}
	_, err := conf.Redis.HIncrByFloat("Usage", date, pending.amount)
	return err
}

func (p *ProxyHandler) retryPendingDailyUsage() {
	if p == nil || conf.Redis == nil {
		return
	}
	p.dailyUsagePendingMu.Lock()
	dates := make([]string, 0, len(p.dailyUsagePending))
	for date := range p.dailyUsagePending {
		dates = append(dates, date)
	}
	p.dailyUsagePendingMu.Unlock()
	for _, date := range dates {
		p.dailyUsagePersistMu.Lock()
		p.dailyUsagePendingMu.Lock()
		write, ok := p.dailyUsagePending[date]
		p.dailyUsagePendingMu.Unlock()
		if !ok {
			p.dailyUsagePersistMu.Unlock()
			continue
		}
		if err := p.writePendingDailyUsage(date, write); err != nil {
			p.dailyUsagePersistMu.Unlock()
			continue
		}
		p.dailyUsagePendingMu.Lock()
		if current, ok := p.dailyUsagePending[date]; ok && current == write {
			delete(p.dailyUsagePending, date)
		}
		p.dailyUsagePendingMu.Unlock()
		p.dailyUsagePersistMu.Unlock()
	}
}

func (p *ProxyHandler) flushPastDailyUsageDeltas() {
	if p == nil || conf.Redis == nil {
		return
	}
	p.dailyUsagePersistMu.Lock()
	defer p.dailyUsagePersistMu.Unlock()
	p.usagePeriodMu.Lock()
	currentDate := p.date
	past := make(map[string]float64)
	for date, delta := range p.dailyUsageOther {
		if date < currentDate {
			past[date] = delta
			delete(p.dailyUsageOther, date)
		}
	}
	p.usagePeriodMu.Unlock()

	for date, delta := range past {
		p.dailyUsagePendingMu.Lock()
		if pending, exists := p.dailyUsagePending[date]; exists {
			pending.amount += delta
			p.dailyUsagePending[date] = pending
			p.dailyUsagePendingMu.Unlock()
			continue
		}
		p.dailyUsagePendingMu.Unlock()
		if _, err := conf.Redis.HIncrByFloat("Usage", date, delta); err == nil {
			continue
		}
		p.usagePeriodMu.Lock()
		// dailyUsagePersistMu prevents rollover while this function runs, so a
		// date selected as past above cannot become the current counter here.
		p.dailyUsageOther[date] += delta
		p.usagePeriodMu.Unlock()
	}
}

func (p *ProxyHandler) resetCounts(at time.Time) {
	if err := p.resetCountsWithBarrierTimeout(at, dailyUsageBarrierTimeout); err != nil {
		log.Printf("daily usage barrier failed: %v", err)
	}
}

func (p *ProxyHandler) resetCountsWithBarrierTimeout(at time.Time, barrierTimeout time.Duration) error {
	// Lock order for global daily persistence is always Redis serialization
	// first, then the in-memory period. Rollover happens before queue draining:
	// an unhealthy downstream can no longer leave the new day using yesterday's
	// quota indefinitely, and late old-date records naturally enter the side
	// bucket for an eventual HINCRBYFLOAT.
	p.dailyUsagePersistMu.Lock()
	oldDate, previousDailyUsage, baselineIncluded, changed := p.rolloverUsagePeriod(at)
	if !changed {
		p.dailyUsagePersistMu.Unlock()
		return nil
	}
	p.persistDetachedDailyUsageLocked(oldDate, previousDailyUsage, baselineIncluded)
	p.dailyUsagePersistMu.Unlock()

	var barrierErr error
	if p.usageChan != nil {
		if barrierTimeout <= 0 {
			barrierTimeout = dailyUsageBarrierTimeout
		}
		ctx, cancel := context.WithTimeout(context.Background(), barrierTimeout)
		barrierErr = p.flushUsageQueue(ctx)
		cancel()
	}
	p.flushPastDailyUsageDeltas()
	return barrierErr
}

func (p *ProxyHandler) resetDailyCounts() {
	now := time.Now()
	p.initializeUsagePeriod(now)
	nextMidnight := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
	duration := nextMidnight.Sub(now)
	timer := time.NewTimer(duration)

	go func() {
		defer timer.Stop()
		for {
			<-timer.C
			if p.closing.Load() {
				return
			}
			now = time.Now()
			p.resetCounts(now)
			nextMidnight = time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
			duration = nextMidnight.Sub(now)
			timer.Reset(duration)

			yesterday := now.AddDate(0, 0, -1)
			date := yesterday.Format(conf.DateFormat)
			month := yesterday.Format(conf.MonthFormat)
			p.SaveUserCache(date, month)

			// 日切时全量清扫 Local 计数器：过期条目只在同 key 再次被访问时
			// 惰性删除，而 rpd_day:<date>:... 这类含日期的 key 与到期的
			// sticky 绑定日切后不会再被访问，不清扫会永久累积。
			// Range 自身会删除遍历到的过期条目，空回调即可。
			p.local.Range(func(key, value interface{}) bool { return true })

			p.cleanInactiveUsers()
		}
	}()
}

func (p *ProxyHandler) getKeyByRoundRobin(user *models.User, userKey string, level int, requestN int64, sessionHash string) (*models.Key, uint32, uint32) {
	return p.getKeyByRoundRobinWithOptions(user, userKey, level, requestN, 0, p.stickyEnabledForLevel(user, level), sessionHash)
}

func (p *ProxyHandler) closeIdleConnections() {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()

	for {
		<-ticker.C
		conf.Client.CloseIdleConnections()
	}
}

// NewProxyHandler creates a new ProxyHandler and loads all keys at once during initialization
func NewProxyHandler(postgres *repo.PostgreSQL, redis *repo.RedisClient) *ProxyHandler {
	handler := &ProxyHandler{
		key:               postgres.Key,
		user:              postgres.User,
		local:             repo.NewLocal(),
		sessionUsage:      newSessionUsageStore(sessionUsageTTL, sessionUsageLimit),
		recentInvalidAuth: newRecentInvalidAuthCache(authRecentInvalidKeyLimit),
		invalidAuthIPs:    newInvalidAuthIPCache(authInvalidIPLimit),
		usage:             repo.NewUsage(conf.SingleMode),
		timers:            make(map[string]map[uint]*time.Timer),
		sleepingKeys:      make(map[uint]*models.Key),
		sleepingKeyIndex:  make(map[uint]map[int]map[uint]*models.Key),
		usageChan:         make(chan Usage, 20000),
		userChan:          make(chan userItem, 20000),
		callerIPs:         make(chan callerIPSighting, callerIPQueueSize),

		ownerRoundRobins: make(map[uint]map[int]*xload.RoundRobin[models.Key]),
		ownerKeyIndex:    make(map[uint]map[int]map[uint]roundRobinKeyRef),
		ownerLevels:      make(map[uint]models.LevelSet),

		modelFailovers: make(map[uint]map[string]*modelFailoverState),
		stickyEnabled:  conf.StickyScheduler,

		proxyPool: NewProxyPool(conf.Transport),

		wsSessions: make(map[*wsSession]struct{}),
	}
	handler.resetDailyCounts()
	date, _ := handler.currentUsagePeriod()
	handler.mergeDailyUsageBaseline(date)
	handler.saveCache()
	handler.startSubscriptionLevelResetNotificationWorker()
	go handler.userUpdateWorker()
	go handler.callerIPWorker()
	handler.subscribeKeyChange()
	handler.subscribeAutoManagedKeyChange()
	handler.subscribeUserChange()
	go handler.handleUsage()
	go handler.closeIdleConnections()
	go handler.usage.StartUpdater(redis)
	return handler
}

func keyOwnerLocalKey(keyID uint) string {
	return fmt.Sprintf("KeyOID:%d", keyID)
}

func keyNoSleepLocalKey(keyID uint) string {
	return fmt.Sprintf("KeyNoSleep:%d", keyID)
}

func keySleepModeLocalKey(keyID uint) string {
	return fmt.Sprintf("KeySleepMode:%d", keyID)
}

func keySleepUntilLocalKey(keyID uint) string {
	return fmt.Sprintf("KeySleepUntil:%d", keyID)
}

func keySleepTokenLocalKey(keyID uint) string {
	return fmt.Sprintf("KeySleepToken:%d", keyID)
}

func redisKeyDisabled(keyID uint) string {
	return fmt.Sprintf("key:disabled:%d", keyID)
}

func redisKeyManualSleep(keyID uint) string {
	return fmt.Sprintf("key:sleep:manual:%d", keyID)
}

func redisKeySleepWake(keyID uint) string {
	return fmt.Sprintf("key:sleep:wake:%d", keyID)
}

const (
	keySleepModeNoneLocal   int64 = 0
	keySleepModeAutoLocal   int64 = 1
	keySleepModeManualLocal int64 = 2

	keySleepModeAuto   = "auto"
	keySleepModeManual = "manual"

	defaultManualKeySleepDuration = 32 * time.Hour
	keySleepWakeBroadcastTTL      = 10 * time.Second
)

func keySleepModeCode(mode string) int64 {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case keySleepModeManual:
		return keySleepModeManualLocal
	case keySleepModeAuto:
		return keySleepModeAutoLocal
	default:
		return keySleepModeNoneLocal
	}
}

func keySleepModeName(code int64) string {
	switch code {
	case keySleepModeManualLocal:
		return keySleepModeManual
	case keySleepModeAutoLocal:
		return keySleepModeAuto
	default:
		return ""
	}
}

func encodeKeySleepUntil(until time.Time) string {
	return strconv.FormatInt(until.UTC().UnixMilli(), 10)
}

func decodeKeySleepUntil(raw string) (time.Time, bool) {
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || value <= 0 {
		return time.Time{}, false
	}
	return time.UnixMilli(value).UTC(), true
}

func redisPrefixedKey(key string) string {
	return fmt.Sprintf("XAI:%s", key)
}

func (p *ProxyHandler) markKeyOwner(keyID uint, ownerID uint) {
	// Store in local cache with a long TTL (default is very long in repo.Local).
	p.local.Set(keyOwnerLocalKey(keyID), int64(ownerID))
}

func (p *ProxyHandler) markKeyNoSleep(keyID uint, noSleep bool) {
	if keyID == 0 {
		return
	}

	value := int64(0)
	if noSleep {
		value = 1
	}
	p.local.Set(keyNoSleepLocalKey(keyID), value)
}

func (p *ProxyHandler) keyNoSleepEnabled(key *models.Key) bool {
	if key == nil {
		return false
	}

	localKey := keyNoSleepLocalKey(key.ID)
	if p.local.Exists(localKey) {
		return p.local.Get(localKey) == 1
	}

	return key.NoSleep
}

func (p *ProxyHandler) markKeySleepMetadata(keyID uint, mode string, until time.Time, token int64) {
	if keyID == 0 {
		return
	}

	modeCode := keySleepModeCode(mode)
	if modeCode == keySleepModeNoneLocal {
		p.clearKeySleepMetadata(keyID)
		return
	}

	until = until.UTC()
	ttl := time.Until(until)
	if ttl <= 0 {
		ttl = time.Second
	}
	ttl += time.Minute

	p.local.Set(keySleepModeLocalKey(keyID), modeCode, ttl)
	p.local.Set(keySleepUntilLocalKey(keyID), until.UnixMilli(), ttl)
	p.local.Set(keySleepTokenLocalKey(keyID), token, ttl)
}

func (p *ProxyHandler) clearKeySleepMetadata(keyID uint) {
	if keyID == 0 {
		return
	}
	p.local.DelKeys(
		keySleepModeLocalKey(keyID),
		keySleepUntilLocalKey(keyID),
		keySleepTokenLocalKey(keyID),
	)
}

func (p *ProxyHandler) applyKeySleepMetadata(key *models.Key) {
	if key == nil || !key.Sleeping {
		return
	}

	key.SleepMode = keySleepModeName(p.local.Get(keySleepModeLocalKey(key.ID)))
	if key.SleepMode == "" {
		key.SleepMode = keySleepModeAuto
	}
}

func (p *ProxyHandler) indexSleepingKeyLocked(key *models.Key, ownerID uint) {
	if p == nil || key == nil || key.ID == 0 || ownerID == 0 {
		return
	}
	if p.sleepingKeyIndex == nil {
		p.sleepingKeyIndex = make(map[uint]map[int]map[uint]*models.Key)
	}
	ownerIndex := p.sleepingKeyIndex[ownerID]
	if ownerIndex == nil {
		ownerIndex = make(map[int]map[uint]*models.Key)
		p.sleepingKeyIndex[ownerID] = ownerIndex
	}
	levelIndex := ownerIndex[key.Level]
	if levelIndex == nil {
		levelIndex = make(map[uint]*models.Key)
		ownerIndex[key.Level] = levelIndex
	}
	levelIndex[key.ID] = key
}

func (p *ProxyHandler) unindexSleepingKeyLocked(keyID uint, key *models.Key) {
	if p == nil || keyID == 0 || p.sleepingKeyIndex == nil {
		return
	}
	if key != nil && key.OID != 0 {
		if ownerIndex := p.sleepingKeyIndex[key.OID]; ownerIndex != nil {
			if levelIndex := ownerIndex[key.Level]; levelIndex != nil {
				if _, ok := levelIndex[keyID]; ok {
					delete(levelIndex, keyID)
					if len(levelIndex) == 0 {
						delete(ownerIndex, key.Level)
					}
					if len(ownerIndex) == 0 {
						delete(p.sleepingKeyIndex, key.OID)
					}
					return
				}
			}
		}
	}

	for ownerID, ownerIndex := range p.sleepingKeyIndex {
		for level, levelIndex := range ownerIndex {
			if _, ok := levelIndex[keyID]; !ok {
				continue
			}
			delete(levelIndex, keyID)
			if len(levelIndex) == 0 {
				delete(ownerIndex, level)
			}
		}
		if len(ownerIndex) == 0 {
			delete(p.sleepingKeyIndex, ownerID)
		}
	}
}

func (p *ProxyHandler) cancelKeySleepTimer(keyID uint) {
	// Remove from "SleepingKeys" immediately (local, per-instance).
	var timer *time.Timer

	p.timersMu.Lock()
	if keyTimers, ok := p.timers["key"]; ok {
		if t, exists := keyTimers[keyID]; exists {
			timer = t
			delete(keyTimers, keyID)
			if len(keyTimers) == 0 {
				delete(p.timers, "key")
			}
		}
	}
	if p.sleepingKeys != nil {
		key := p.sleepingKeys[keyID]
		p.unindexSleepingKeyLocked(keyID, key)
		delete(p.sleepingKeys, keyID)
	}
	p.clearKeySleepMetadata(keyID)
	p.timersMu.Unlock()

	// Best-effort: stop the timer (may already be firing).
	if timer != nil {
		timer.Stop()
	}
}

func (p *ProxyHandler) wakeAutoSleepingKeysForOwnerLevel(ownerID uint, level int, excludeKeyID uint) int {
	if p == nil || ownerID == 0 || level <= 0 {
		return 0
	}
	ownerLock := p.getUserLock(ownerID)
	ownerLock.Lock()
	defer ownerLock.Unlock()

	p.timersMu.RLock()
	levelIndex := p.sleepingKeyIndex[ownerID][level]
	if len(levelIndex) == 0 {
		p.timersMu.RUnlock()
		return 0
	}
	keys := make([]*models.Key, 0, len(levelIndex))
	for keyID, key := range levelIndex {
		if keyID == 0 || key == nil || keyID == excludeKeyID {
			continue
		}
		if !key.Status {
			continue
		}
		if p.local.Get(keySleepModeLocalKey(keyID)) != keySleepModeAutoLocal {
			continue
		}
		keys = append(keys, key)
	}
	p.timersMu.RUnlock()

	woke := 0
	for _, key := range keys {
		if p.local.Get(keySleepModeLocalKey(key.ID)) != keySleepModeAutoLocal || keyDisabledMarkerExists(key.ID) {
			continue
		}
		p.cancelKeySleepTimer(key.ID)
		p.restoreKeyToOwnerRoundRobin(key, ownerID)
		woke++
	}

	return woke
}

func (p *ProxyHandler) refreshSleepingKeySnapshots(keys []*models.Key) {
	if p == nil || len(keys) == 0 {
		return
	}

	p.timersMu.Lock()
	defer p.timersMu.Unlock()

	keyTimers, ok := p.timers["key"]
	if !ok || len(keyTimers) == 0 {
		return
	}

	if p.sleepingKeys == nil {
		p.sleepingKeys = make(map[uint]*models.Key)
	}

	for _, key := range keys {
		if key == nil || key.ID == 0 {
			continue
		}
		if _, sleeping := keyTimers[key.ID]; sleeping {
			p.unindexSleepingKeyLocked(key.ID, p.sleepingKeys[key.ID])
			p.sleepingKeys[key.ID] = key
			p.indexSleepingKeyLocked(key, key.OID)
		}
	}
}

func (p *ProxyHandler) restoreKeyToOwnerRoundRobin(key *models.Key, ownerID uint) {
	if key == nil || ownerID == 0 {
		return
	}

	MuK.Lock()
	defer MuK.Unlock()

	p.ownerDataMu.Lock()
	defer func() {
		p.rebuildOwnerKeyIndexLocked(ownerID)
		p.ownerDataMu.Unlock()
	}()

	ownerRR := p.ownerRoundRobins[ownerID]
	if ownerRR == nil {
		ownerRR = make(map[int]*xload.RoundRobin[models.Key])
		p.ownerRoundRobins[ownerID] = ownerRR
	}

	levels := p.ownerLevels[ownerID]
	if levels == nil {
		levels = make(models.LevelSet)
		p.ownerLevels[ownerID] = levels
	}

	// Remove stale copies by ID before restoring. A sleeping key may have changed
	// level while it was out of rotation, and older timer snapshots can otherwise
	// leave the same key present in more than one level pool.
	for level, rr := range ownerRR {
		if rr == nil {
			delete(ownerRR, level)
			delete(levels, level)
			continue
		}
		for {
			existing, _ := rr.Find(func(existing *models.Key) bool {
				return existing != nil && existing.ID == key.ID
			})
			if existing == nil {
				break
			}
			_ = rr.Del(existing)
		}
		if rr.Len() == 0 {
			delete(ownerRR, level)
			delete(levels, level)
		}
	}

	if !key.Status {
		return
	}

	if rr, ok := ownerRR[key.Level]; ok && rr != nil {
		if existing, _ := rr.Find(func(existing *models.Key) bool {
			return existing != nil && existing.ID == key.ID
		}); existing == nil {
			rr.Add(key)
		}
	} else if rr, err := xload.NewRoundRobin(key); err == nil {
		ownerRR[key.Level] = rr
	}

	levels[key.Level] = struct{}{}
}

func (p *ProxyHandler) handleKeySleepExpiry(keyID uint, ownerID uint, modeCode int64, untilMs int64, token int64) {
	if p.closing.Load() {
		return
	}
	if keyID == 0 || ownerID == 0 {
		return
	}
	ownerLock := p.getUserLock(ownerID)
	ownerLock.Lock()
	defer ownerLock.Unlock()

	p.timersMu.Lock()
	if p.closing.Load() || p.local.Get(keySleepTokenLocalKey(keyID)) != token ||
		p.local.Get(keySleepModeLocalKey(keyID)) != modeCode ||
		p.local.Get(keySleepUntilLocalKey(keyID)) != untilMs {
		p.timersMu.Unlock()
		return
	}

	var key *models.Key
	if timersGroup, ok := p.timers["key"]; ok {
		delete(timersGroup, keyID)
		if len(timersGroup) == 0 {
			delete(p.timers, "key")
		}
	}
	if p.sleepingKeys != nil {
		key = p.sleepingKeys[keyID]
		p.unindexSleepingKeyLocked(keyID, key)
		delete(p.sleepingKeys, keyID)
	}
	p.clearKeySleepMetadata(keyID)
	p.timersMu.Unlock()
	if modeCode == keySleepModeManualLocal {
		_ = conf.Redis.DelKeys(redisKeyManualSleep(keyID))
	}

	if key == nil || key.OID != ownerID || !key.Status || keyDisabledMarkerExists(keyID) {
		return
	}

	p.restoreKeyToOwnerRoundRobin(key, ownerID)
}

// registerKeySleepTimer replaces the key's timer and sleep metadata under the
// same lock the expiry callback uses.
func (p *ProxyHandler) registerKeySleepTimer(key *models.Key, ownerID uint, until time.Time, mode string) {
	if key == nil || ownerID == 0 || p.closing.Load() {
		return
	}

	until = until.UTC()
	duration := time.Until(until)
	if duration <= 0 {
		duration = time.Millisecond
	}

	modeCode := keySleepModeCode(mode)
	if modeCode == keySleepModeNoneLocal {
		return
	}
	p.timersMu.Lock()
	if p.closing.Load() {
		p.timersMu.Unlock()
		return
	}

	token := time.Now().UTC().UnixNano()
	untilMs := until.UnixMilli()
	keyID := key.ID

	p.markKeyOwner(keyID, ownerID)
	p.markKeySleepMetadata(keyID, mode, until, token)

	timer := time.AfterFunc(duration, func() {
		if p.closing.Load() {
			return
		}
		p.handleKeySleepExpiry(keyID, ownerID, modeCode, untilMs, token)
	})

	var previous *time.Timer
	if p.timers == nil {
		p.timers = make(map[string]map[uint]*time.Timer)
	}
	keyTimers, ok := p.timers["key"]
	if !ok {
		keyTimers = make(map[uint]*time.Timer)
		p.timers["key"] = keyTimers
	}
	if current, exists := keyTimers[keyID]; exists {
		previous = current
	}
	keyTimers[keyID] = timer
	if p.sleepingKeys == nil {
		p.sleepingKeys = make(map[uint]*models.Key)
	}
	p.unindexSleepingKeyLocked(keyID, p.sleepingKeys[keyID])
	p.sleepingKeys[keyID] = key
	p.indexSleepingKeyLocked(key, ownerID)
	p.timersMu.Unlock()

	if previous != nil {
		previous.Stop()
	}
}

func (p *ProxyHandler) syncDistributedKeySleepState(keys []*models.Key) {
	if len(keys) == 0 || conf.Redis == nil {
		return
	}

	manualRawKeys := make([]string, 0, len(keys))
	wakeRawKeys := make([]string, 0, len(keys))
	manualRawKeyByID := make(map[uint]string, len(keys))
	wakeRawKeyByID := make(map[uint]string, len(keys))

	for _, key := range keys {
		if key == nil || key.ID == 0 {
			continue
		}

		manualRawKey := redisPrefixedKey(redisKeyManualSleep(key.ID))
		wakeRawKey := redisPrefixedKey(redisKeySleepWake(key.ID))
		manualRawKeys = append(manualRawKeys, manualRawKey)
		wakeRawKeys = append(wakeRawKeys, wakeRawKey)
		manualRawKeyByID[key.ID] = manualRawKey
		wakeRawKeyByID[key.ID] = wakeRawKey
	}

	manualValues, err := conf.Redis.GetRawBatch(manualRawKeys)
	if err != nil {
		manualValues = map[string]string{}
	}
	wakeValues, err := conf.Redis.GetRawBatch(wakeRawKeys)
	if err != nil {
		wakeValues = map[string]string{}
	}

	now := time.Now().UTC()
	for _, key := range keys {
		if key == nil || key.ID == 0 {
			continue
		}

		if _, waking := wakeValues[wakeRawKeyByID[key.ID]]; waking {
			p.cancelKeySleepTimer(key.ID)
			continue
		}

		if rawUntil, ok := manualValues[manualRawKeyByID[key.ID]]; ok {
			until, valid := decodeKeySleepUntil(rawUntil)
			if valid && until.After(now) {
				p.registerKeySleepTimer(key, key.OID, until, keySleepModeManual)
				continue
			}

			_ = conf.Redis.DelKeys(redisKeyManualSleep(key.ID))
		}

		if p.local.Get(keySleepModeLocalKey(key.ID)) == keySleepModeManualLocal {
			p.cancelKeySleepTimer(key.ID)
		}
	}
}

func (p *ProxyHandler) reconcileKeySleepTimersForOwner(ownerID uint, keys []*models.Key) {
	if ownerID == 0 {
		return
	}

	keysByID := make(map[uint]*models.Key, len(keys))
	for _, k := range keys {
		keysByID[k.ID] = k
	}

	// Collect sleep timers to cancel (avoid holding locks while canceling).
	toCancel := make([]uint, 0)

	p.timersMu.RLock()
	keyTimers, ok := p.timers["key"]
	if ok {
		for keyID := range keyTimers {
			// Fast path: key is in the owner's key list.
			if current, exists := keysByID[keyID]; exists {
				sleepMode := p.local.Get(keySleepModeLocalKey(keyID))
				if !current.Status || (current.NoSleep && sleepMode != keySleepModeManualLocal) ||
					(sleepMode == keySleepModeAutoLocal && !sameSleepCredential(p.sleepingKeys[keyID], current)) {
					toCancel = append(toCancel, keyID)
				}
				continue
			}

			// Deleted key path: rely on local owner mapping (set on sleepKey / LoadKeysForOwner).
			if p.local.Get(keyOwnerLocalKey(keyID)) == int64(ownerID) {
				toCancel = append(toCancel, keyID)
			}
		}
	}
	p.timersMu.RUnlock()

	for _, keyID := range toCancel {
		p.cancelKeySleepTimer(keyID)
	}
}

// cancelOnCloseBody releases the retry request context when the response body
// is closed, so the body lifetime is not bound to a fixed deadline. Every
// consumer closes the body: ReverseProxy after streaming a 200 to the client,
// and the retry loop for non-200 responses.
type cancelOnCloseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelOnCloseBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

func (p *ProxyHandler) sendHTTPRequest(r *http.Response, key *models.Key, bodyBytes []byte, yModel string) (*http.Response, error) {
	if key == nil {
		return nil, fmt.Errorf("Key is nil")
	}

	// Cancel-on-close instead of a blanket 3-minute deadline: a retried
	// streaming response must remain streamable far beyond 3 minutes and must
	// not be buffered whole in memory. The context inherits the inbound
	// request context, so a client disconnect aborts the retry immediately;
	// conf.Client.Timeout still bounds the whole exchange.
	baseCtx := context.Background()
	if r.Request != nil {
		baseCtx = r.Request.Context()
	}
	ctx, cancel := context.WithCancel(baseCtx)
	handedOff := false
	defer func() {
		if !handedOff {
			cancel()
		}
	}()

	// 获取原始路径从 ContextData
	var originalPath string
	var originalRawQuery string
	var data *ContextData
	var bodyFields requestBodyFields
	if value := r.Request.Context().Value(contextDataKey); value != nil {
		if contextData, ok := value.(*ContextData); ok {
			data = contextData
			originalPath = data.OriginalPath
			originalRawQuery = data.OriginalRawQuery
			// bodyBytes is data.BodyBytes, which BodyFields describes.
			bodyFields = data.BodyFields
		}
	}

	// 如果无法获取 OriginalPath，使用请求的 URL.Path 作为后备
	if originalPath == "" {
		originalPath = r.Request.URL.Path
	}
	// What holds for a first attempt on a DeepSeek key holds for a retry onto
	// one: the path is taken as written, and files, which only the first
	// attempt checked against the caller's registry, go nowhere else.
	if isDeepSeekKey(key) && (misspelled(originalPath) || len(requestFileIDs(originalPath, bodyBytes, true)) > 0) {
		return nil, errFileUnavailable
	}

	// 创建新请求，使用完整的 URL（包含 scheme 和 host）
	// 先创建一个临时请求以设置正确的 URL
	retryURL := "http://placeholder" + originalPath
	if originalRawQuery != "" {
		retryURL += "?" + originalRawQuery
	}
	req, err := http.NewRequestWithContext(ctx, r.Request.Method, retryURL, bytes.NewReader(bodyBytes))
	if err != nil {
		log.Printf("Error creating new request: %v", err)
		return nil, err
	}

	// 复制请求头
	req.Header = r.Request.Header.Clone()
	req.Header.Del("Content-Encoding")
	req.Header.Del("Content-Length")
	authHeader := retryAuthHeader(req, data)
	sanitizeIPHeaders(req)
	sanitizeCredentialHeaders(req)
	setBodyBytes := func(nextBodyBytes []byte) {
		bodyBytes = nextBodyBytes
		bodyFields = requestBodyFields{}
		req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		req.ContentLength = int64(len(bodyBytes))
		req.Header.Set("Content-Length", strconv.Itoa(len(bodyBytes)))
	}
	normalizeCompactResponsesAccept(req, originalPath)

	// 先尝试应用动态配置
	bodyBeforeConfig := req.Body
	applied, err := ApplyDynamicConfig(req, key, authHeader)
	if err != nil {
		log.Printf("Failed to apply dynamic config in retry: %v", err)
	}
	if applied {
		if req.Body != nil && req.Body != bodyBeforeConfig {
			outgoingBody, readErr := io.ReadAll(req.Body)
			if readErr != nil {
				return nil, readErr
			}
			setBodyBytes(outgoingBody)
		}
		normalizeCompactResponsesAccept(req, originalPath)
	} else {
		// Same provider route as the first attempt (setProxyRewrite).
		keyProvider, err := getProviderURL(key)
		if err != nil {
			return nil, fmt.Errorf("invalid key provider URL: %w", err)
		}
		req.URL.Scheme = keyProvider.Scheme
		req.URL.Host = keyProvider.Host
		req.URL.Path = path.Join("/", keyProvider.Path, originalPath)
		req.Host = keyProvider.Host
		applyProviderRoute(req, key, authHeader, yModel, originalPath)
	}
	if data != nil {
		speed := bodyFields.requestedSpeed(bodyBytes)
		data.ForwardedSpeed = &speed
	}

	if data != nil {
		req = req.WithContext(context.WithValue(req.Context(), contextDataKey, data))
	}
	resp, err := conf.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.Body != nil {
		resp.Body = &cancelOnCloseBody{ReadCloser: resp.Body, cancel: cancel}
		handedOff = true
	}

	return resp, nil
}

func keyDisabledMarkerExists(keyID uint) bool {
	return conf.Redis != nil && conf.Redis.Exists(redisKeyDisabled(keyID))
}

// keySelectable reports whether a pooled key may serve a request.
func keySelectable(key *models.Key) bool {
	return key != nil && key.ID != 0 && key.Status
}

// invalidateOwnerRoundRobin drops only this process's owner view. The next
// request reloads from the database using that user's decrypted owner key.
func (p *ProxyHandler) invalidateOwnerRoundRobin(ownerID uint) {
	if p == nil || ownerID == 0 {
		return
	}
	MuK.Lock()
	p.ownerDataMu.Lock()
	delete(p.ownerRoundRobins, ownerID)
	delete(p.ownerKeyIndex, ownerID)
	delete(p.ownerLevels, ownerID)
	p.ownerDataMu.Unlock()
	MuK.Unlock()
}

func (p *ProxyHandler) removeKeyFromOwnerRoundRobin(key *models.Key) []*models.Key {
	if p == nil || key == nil {
		return nil
	}

	MuK.Lock()
	defer MuK.Unlock()

	p.ownerDataMu.Lock()
	defer func() {
		p.rebuildOwnerKeyIndexLocked(key.OID)
		p.ownerDataMu.Unlock()
	}()

	ownerRR, ok := p.ownerRoundRobins[key.OID]
	if !ok {
		return nil
	}

	removed := make([]*models.Key, 0, 1)
	levels := p.ownerLevels[key.OID]
	for level, rr := range ownerRR {
		if rr == nil {
			delete(ownerRR, level)
			if levels != nil {
				delete(levels, level)
			}
			continue
		}
		for {
			existing, _ := rr.Find(func(existing *models.Key) bool {
				return existing != nil && existing.ID == key.ID
			})
			if existing == nil {
				break
			}
			removed = append(removed, existing)
			_ = rr.Del(existing)
		}
		if rr.Len() == 0 {
			delete(ownerRR, level)
			if levels != nil {
				delete(levels, level)
			}
		}
	}
	return removed
}

func readBoundedResponseBody(r *http.Response, limit int64) ([]byte, bool) {
	if r == nil || r.Body == nil || limit <= 0 {
		return nil, false
	}

	original := r.Body
	consumed, err := io.ReadAll(io.LimitReader(original, limit+1))
	if err != nil || int64(len(consumed)) > limit {
		// Keep every byte available to the reverse proxy even when inspection is
		// abandoned. Closing the replacement still closes the original stream.
		r.Body = struct {
			io.Reader
			io.Closer
		}{
			Reader: io.MultiReader(bytes.NewReader(consumed), original),
			Closer: original,
		}
		return nil, false
	}

	_ = original.Close()
	r.Body = io.NopCloser(bytes.NewReader(consumed))
	return consumed, true
}

func isModelNotSupportedResponse(r *http.Response) bool {
	if r == nil || r.StatusCode != http.StatusBadRequest || r.Request == nil ||
		r.Request.Method != http.MethodPost || r.Body == nil {
		return false
	}

	requestPath := ""
	if data := requestContextData(r.Request); data != nil {
		requestPath = data.OriginalPath
	}
	if requestPath == "" && r.Request.URL != nil {
		requestPath = r.Request.URL.Path
	}
	if classifyResponsesRoute(requestPath).kind != responsesRouteCreate {
		return false
	}

	bodyBytes, ok := readBoundedResponseBody(r, maxRetryErrorBodySize)
	if !ok {
		return false
	}
	reader, _, err := newDecodedBodyReader(bytes.NewReader(bodyBytes), r.Header.Get("Content-Encoding"))
	if err != nil {
		return false
	}
	if closer, ok := reader.(io.Closer); ok {
		defer closer.Close()
	}
	decoded, err := io.ReadAll(io.LimitReader(reader, maxRetryErrorBodySize+1))
	if err != nil || len(decoded) > maxRetryErrorBodySize {
		return false
	}
	return bytes.Contains(bytes.ToLower(decoded), []byte(modelNotSupportedFragment))
}

func shouldRetryByStatus(r *http.Response) bool {
	if r == nil || r.Request == nil {
		return false
	}
	if conf.NoRetryStatus[r.StatusCode] {
		return false
	}
	if data := requestContextData(r.Request); data != nil && isDirectVideoGenerationPath(data.OriginalPath) {
		// Creating a video starts a job bound to the key that took it, and
		// answers 202 where the retry loop expects 200: it is not replayed.
		return false
	}
	return 400 < r.StatusCode && r.StatusCode < 600 && r.Request.Method == http.MethodPost
}

func shouldRetry(r *http.Response) bool {
	return isModelNotSupportedResponse(r) || shouldRetryByStatus(r)
}

// snapshotAndPruneRetryLevels keeps the user lock limited to in-memory state.
// Network retries run after this function returns because their success path
// updates the same live user under the same keyed lock.
func (p *ProxyHandler) snapshotAndPruneRetryLevels(request, user *models.User, activeLength uint32) []int {
	ownerLevels := p.getOwnerLevelsSnapshot(request.OID)
	userMu := p.getUserLock(request.ID)
	userMu.Lock()
	defer userMu.Unlock()

	if len(user.AllowLevels) <= 1 {
		return nil
	}

	levels := make([]int, 0, len(user.AllowLevels))
	for level := range user.AllowLevels {
		if _, ok := ownerLevels[level]; !ok && level != user.Level {
			delete(user.AllowLevels, level)
			continue
		}
		if level == user.VirtualLevel && activeLength == 1 {
			continue
		}
		levels = append(levels, level)
	}
	return levels
}

// cacheRetryResolvedLevel preserves the retry-specific AllowLevels gate for
// user-scoped level caches while keeping owner-scoped caches copy-on-write.
func (p *ProxyHandler) cacheRetryResolvedLevel(user *models.User, model string, fromLevel, toLevel int, ownerConfig *conf.OwnerConfig) {
	if p == nil || user == nil || user.ID == 0 || model == "" {
		return
	}

	liveUser, found := getUserFromCacheByID(user.ID, p)
	if !found && p.user != nil {
		liveUser, found = getMutableUserByID(user.ID, p)
	}
	if !found || liveUser == nil {
		if user.Gear > 0 && conf.OwnerConfigs != nil {
			conf.OwnerConfigs.ReplaceRuntimeLevelMapperValueForConfig(user.OID, ownerConfig, model, fromLevel, toLevel)
		}
		return
	}

	userMu := p.getUserLock(user.ID)
	userMu.Lock()
	liveGear := liveUser.Gear
	liveOID := liveUser.OID
	cachedForUser := false
	if liveGear <= 0 {
		if _, allowed := liveUser.AllowLevels[toLevel]; allowed {
			if liveUser.LevelMapper == nil {
				liveUser.LevelMapper = make(models.LevelMapper)
			}
			liveUser.LevelMapper[model] = toLevel
			cachedForUser = true
		}
	}
	userMu.Unlock()

	if liveGear > 0 {
		if conf.OwnerConfigs != nil {
			conf.OwnerConfigs.ReplaceRuntimeLevelMapperValueForConfig(liveOID, ownerConfig, model, fromLevel, toLevel)
		}
		return
	}
	if cachedForUser && user != liveUser {
		if user.LevelMapper == nil {
			user.LevelMapper = make(models.LevelMapper)
		}
		user.LevelMapper[model] = toLevel
	}
}

func (p *ProxyHandler) modifyResponse(r *http.Response) (err error) {
	if conf.MaskErrors {
		// Deferred so that a retry which replaces *r is masked as well.
		defer p.maskErrorResponse(r)
	}
	if err := p.rewriteVideoGenerationResponse(r); err != nil {
		return err
	}

	autoKeyActionTaken := autoKeyActionNone
	var autoKeyResult autoKeyManagementResult
	var autoKeyData *ContextData
	if r != nil {
		if autoKeyData = requestContextData(r.Request); autoKeyData != nil {
			autoKeyResult = p.autoManageKeyForStatus(autoKeyData.Key, autoKeyData.User, r.StatusCode)
			autoKeyActionTaken = autoKeyResult.Action
		}
	}
	// Deferred so that the response of a successful retry is the one recorded.
	defer func() {
		if err == nil {
			err = p.trackFiles(r, autoKeyData)
		}
	}()

	modelNotSupportedRetry := isModelNotSupportedResponse(r)
	if autoKeyResult.Applied && autoKeyData != nil && autoKeyData.Key != nil &&
		autoKeyData.Length == 1 && !modelNotSupportedRetry && xstring.Contains(conf.StatusCodes, r.StatusCode) {
		key := autoKeyData.Key
		if woke := p.wakeAutoSleepingKeysForOwnerLevel(key.OID, key.Level, key.ID); woke > 0 {
			log.Printf("Woke %d auto-sleeping key(s) for owner %d level %d after auto-%s key %d on status %d", woke, key.OID, key.Level, autoKeyActionTaken, key.ID, r.StatusCode)
		}
	}
	if modelNotSupportedRetry || shouldRetryByStatus(r) {
		// 安全地获取 ContextData
		var data *ContextData
		if value := r.Request.Context().Value(contextDataKey); value != nil {
			var ok bool
			if data, ok = value.(*ContextData); !ok {
				log.Printf("Warning: contextData type assertion failed in modifyResponse")
				return nil
			}
		} else {
			log.Printf("Warning: contextData is nil in modifyResponse")
			return nil
		}
		data.ModelNotSupportedRetry = modelNotSupportedRetry

		user := data.User
		key := data.Key
		userKey := data.UserKey
		index := data.Index
		length := data.Length
		bodyBytes := data.BodyBytes
		yModel := data.YModel
		sessionHash := data.SessionHash
		requestN := data.RequestN
		requestURL := data.RequestURL
		autoWakeLevel := 0
		autoWakeLevelSet := false
		var autoWakeExtraLevels map[int]struct{}

		wakeAutoSleepingPeers := func(failedKey *models.Key, activeLength uint32, statusCode int) int {
			if failedKey == nil || user == nil || activeLength != 1 || failedKey.Level <= 0 {
				return 0
			}
			if !xstring.Contains(conf.StatusCodes, statusCode) {
				return 0
			}
			if autoWakeLevelSet {
				if failedKey.Level == autoWakeLevel {
					return 0
				}
				if autoWakeExtraLevels != nil {
					if _, attempted := autoWakeExtraLevels[failedKey.Level]; attempted {
						return 0
					}
				} else {
					autoWakeExtraLevels = make(map[int]struct{}, 1)
				}
				autoWakeExtraLevels[failedKey.Level] = struct{}{}
			} else {
				autoWakeLevel = failedKey.Level
				autoWakeLevelSet = true
			}

			woke := p.wakeAutoSleepingKeysForOwnerLevel(user.OID, failedKey.Level, failedKey.ID)
			if woke > 0 {
				log.Printf("Woke %d auto-sleeping key(s) for owner %d level %d after last active key %d failed with %d", woke, user.OID, failedKey.Level, failedKey.ID, statusCode)
			}
			return woke
		}

		tryRound := func(level, maxTries int, triedKeyIDs map[uint]struct{}) bool {
			// 如果 Gear > 0 且不是同一个 level，仍然允许在当前 level 内重试其他 key
			// 只是不允许切换到其他 level
			if user.Gear > 0 && level != user.Level && level != data.Level {
				return false
			}
			stickyEnabled := p.stickyEnabledForLevel(user, level)
			// A sticky binding may point at the account that just reported this
			// model-specific capability miss. Select normally during the retry and
			// bind the session only after another account succeeds.
			preferSticky := stickyEnabled && !modelNotSupportedRetry
			excludeKeyID := key.ID
			for i := 0; i < maxTries; i++ {
				newKey, newIndex, newLength := p.getKeyByRoundRobinWithOptions(user, userKey, level, requestN, excludeKeyID, preferSticky, sessionHash)
				if newKey == nil {
					log.Printf("Retry %d/%d: No key available for level %d", i+1, maxTries, level)
					continue
				}
				if triedKeyIDs != nil {
					if _, tried := triedKeyIDs[newKey.ID]; tried {
						excludeKeyID = newKey.ID
						if len(triedKeyIDs) >= int(newLength) {
							break
						}
						continue
					}
					triedKeyIDs[newKey.ID] = struct{}{}
				}
				log.Printf("Retry %d/%d: Using key %d (index %d/%d) for level %d", i+1, maxTries, newKey.ID, newIndex, newLength, level)
				newResp, err := p.sendHTTPRequest(r, newKey, bodyBytes, yModel)
				if err != nil {
					log.Printf("Retry %d/%d: Error sending request with key %d: %v", i+1, maxTries, newKey.ID, err)
					excludeKeyID = newKey.ID
					if newLength == 1 {
						break
					}
					continue
				}
				newAutoKeyResult := p.autoManageKeyForStatus(newKey, user, newResp.StatusCode)
				newAutoKeyAction := newAutoKeyResult.Action
				if newResp.StatusCode == http.StatusOK {
					if r.Body != nil {
						// Do not synchronously drain a slow or unbounded 5xx body after the
						// retry has already succeeded; closing trades reuse for bounded latency.
						_ = r.Body.Close()
					}
					*r = *newResp
					// Preserve the route that actually produced the terminal response.
					// Billing/log attribution must not keep the initially selected level
					// after a same- or cross-level retry succeeds.
					previousLevel := data.Level
					data.Key = newKey
					data.Level = newKey.Level
					data.Index = newIndex
					data.Length = newLength
					if modelNotSupportedRetry && stickyEnabled && sessionHash != "" {
						p.setStickyKeyID(user, level, sessionHash, newKey.ID)
					}
					p.changeUserLevel(user, newKey)
					p.cacheRetryResolvedLevel(user, yModel, previousLevel, newKey.Level, data.OwnerConfig)
					p.cacheResolvedModel(user, data.XModel, yModel)
					return true
				} else {
					excludeKeyID = newKey.ID
					newModelNotSupported := isModelNotSupportedResponse(newResp)
					sleepStatus := newAutoKeyAction == autoKeyActionNone && !newModelNotSupported && xstring.Contains(conf.StatusCodes, newResp.StatusCode)
					// 对重试中返回错误状态码的 key 也进行休眠
					if !keyDisabledMarkerExists(newKey.ID) && newLength > 1 && newKey.Level > 0 && sleepStatus {
						p.sleepKey(newKey, user)
					}
					if newLength == 1 {
						woke := 0
						if !newModelNotSupported {
							woke = wakeAutoSleepingPeers(newKey, newLength, newResp.StatusCode)
						}
						if newResp.Body != nil {
							newResp.Body.Close()
						}
						if woke > 0 {
							continue
						}
						break
					}
				}
				if newResp.Body != nil {
					newResp.Body.Close()
				}
			}
			return false
		}

		log.Printf("\033[1;91m%d\033[0m %s Round-Robin: %d/%d [ %d-%d-%d ] %d [\033[0m\033[0;97m %s %d.%d %d \033[0m] %d %d %s", r.StatusCode, yModel, index%length, length, key.OID, index, p.switchOverCount, requestN, user.Name, user.PID, user.ID, user.Level, key.Level, key.ID, key.Provider)

		wakeStatus := !modelNotSupportedRetry && xstring.Contains(conf.StatusCodes, r.StatusCode)
		sleepStatus := autoKeyActionTaken == autoKeyActionNone && wakeStatus
		if length > 1 && !keyDisabledMarkerExists(key.ID) {
			if key.Level > 0 {
				if sleepStatus {
					p.sleepKey(key, user)
				}
			} else {
				if sleepStatus {
					if conf.SingleMode {
						p.local.IncrWithExpiry("OldKeyChange", 1, 5*time.Minute)
					} else {
						conf.Redis.IncrWithExpiry("OldKeyChange", 5*time.Minute)
					}
					p.userTime.Store("OldKeyChange", time.Now().Add(5*time.Minute))
				}
			}
		} else if length == 1 && wakeStatus && autoKeyActionTaken == autoKeyActionNone {
			wakeAutoSleepingPeers(key, length, r.StatusCode)
		}

		var triedKeyIDs map[uint]struct{}
		if modelNotSupportedRetry {
			triedKeyIDs = map[uint]struct{}{key.ID: {}}
		}
		if tryRound(data.Level, 7, triedKeyIDs) {
			return nil
		}
		if modelNotSupportedRetry {
			log.Printf("\033[1;91mModel: %s is not supported by available level %d accounts\033[0m Request URL: %s %d InitialKey: %d", yModel, data.Level, requestURL, requestN, key.ID)
			return nil
		}

		liveRetryUser, found := getMutableUserByID(user.ID, p)
		if !found || liveRetryUser == nil {
			liveRetryUser = user
		}
		for _, level := range p.snapshotAndPruneRetryLevels(user, liveRetryUser, length) {
			if tryRound(level, 3, nil) {
				return nil
			}
		}

		log.Printf("\033[1;91mModel: %s Retry Failed\033[0m Request URL: %s %d [\033[0;97m %s %d %d \033[0m] %d %d %s", yModel, requestURL, requestN, user.Name, user.ID, user.Level, key.Level, key.ID, key.Provider)
		userMu := p.getUserLock(user.ID)
		userMu.Lock()
		liveRetryUser.VirtualLevel = liveRetryUser.Level
		resetModelMapperFor(liveRetryUser.OID, liveRetryUser.ModelMapper)
		userMu.Unlock()
	}
	return nil
}

func (p *ProxyHandler) maskErrorResponse(r *http.Response) {
	if r == nil || r.StatusCode < http.StatusBadRequest || r.Body == nil {
		return
	}

	_, _ = io.Copy(io.Discard, r.Body)
	r.Body.Close()

	payload := map[string]interface{}{
		"error": map[string]interface{}{
			"message": maskedErrorMessage,
			"status":  r.StatusCode,
		},
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		bodyBytes = []byte(fmt.Sprintf(`{"error":{"message":"%s","status":%d}}`, maskedErrorMessage, r.StatusCode))
	}

	r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	r.ContentLength = int64(len(bodyBytes))
	r.Header.Set("Content-Length", strconv.Itoa(len(bodyBytes)))
	r.Header.Set("Content-Type", "application/json")
	// The replacement is plain JSON; an upstream gzip header would make the
	// client decode it as gzip and fail.
	r.Header.Del("Content-Encoding")
}

// maintainCachedUserForSaveLocked applies bounded cache maintenance. The
// caller must hold the user's keyed write lock.
func (p *ProxyHandler) maintainCachedUserForSaveLocked(user *models.User, date string) {
	if len(user.AllowIPs) > 256 {
		resetAllowIPs(user.AllowIPs)
	}
	if len(user.Resources) > 1024 {
		resetResources(user.Resources)
	}
	if len(user.ModelMapper) < 2048 {
		tidyModelMapperFor(user.OID, user.ModelMapper)
	} else {
		resetModelMapperFor(user.OID, user.ModelMapper)
	}

	currentDate, _ := p.currentUsagePeriod()
	if date != currentDate {
		if len(user.LevelMapper) > 0 {
			resetLevelMapperFor(user.OID, user.LevelMapper, p.getOwnerLevelsSnapshot(user.OID))
		}
		for model := range user.ModelLimits {
			if !modelExistsFor(user.OID, model) {
				delete(user.ModelLimits, model)
			}
		}
	}
	user.VirtualLevel = user.Level
}

func (p *ProxyHandler) cleanupUserCacheMaintenanceState(now time.Time) {
	MuK.Lock()
	for failureKey, lastTime := range modelCancelTime {
		if now.Sub(lastTime) > 8*time.Hour {
			delete(modelCancelCount, failureKey)
			delete(modelCancelTime, failureKey)
		}
	}
	MuK.Unlock()

	p.cleanupExpiredSwitchStacks(now.Add(-8 * time.Hour))
}

func (p *ProxyHandler) SaveUserCache(date, month string) {
	if err := p.SaveUserCacheContext(context.Background(), date, month); err != nil {
		log.Printf("SaveUserCache: %v", err)
	}
}

func (p *ProxyHandler) SaveUserCacheContext(ctx context.Context, date, month string) error {
	if p == nil {
		return nil
	}
	if conf.Redis == nil || p.usage == nil || p.usage.Updates == nil {
		return fmt.Errorf("user cache persistence is not initialized")
	}
	if !conf.SingleMode && p.userChan == nil {
		return fmt.Errorf("user persistence queue is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := p.acquireSaveUserCache(ctx); err != nil {
		return err
	}
	defer p.releaseSaveUserCache()

	p.cleanupExpiredMappings()
	currentDate, currentMonth := p.currentUsagePeriod()
	if date != currentDate {
		p.cleanupRuntimeOwnerLevelMappers()
	}
	var saveErrors boundedPersistenceErrors
	// FinalCheckpoint sets closing only after it has stopped new producers.
	// That quiesced path may safely persist an unconfirmed current-day counter
	// as a relative Redis increment; ordinary periodic saves remain strict.
	var dailyUsageErr error
	if p.closing.Load() {
		dailyUsageErr = p.persistFinalDailyUsage(ctx)
	} else {
		dailyUsageErr = p.persistCurrentDailyUsage(ctx)
	}
	if dailyUsageErr != nil {
		saveErrors.add(dailyUsageErr)
		if ctx.Err() != nil {
			return errors.Join(saveErrors.err(), ctx.Err())
		}
	}
	p.flushPastDailyUsageDeltas()
	p.retryPendingDailyUsage()

	now := time.Now()
	p.cleanupUserCacheMaintenanceState(now)

	// The usage worker owns pending writes, including users already evicted
	// from the account cache and late settlements for an earlier day.
	if err := p.enqueueMaintenanceUsage(ctx, repo.UsageMaintenance(currentDate, currentMonth)); err != nil {
		return errors.Join(saveErrors.err(), err)
	}

	if conf.SingleMode {
		var count int
		p.userCache.Range(func(key, value interface{}) bool {
			if ctx.Err() != nil {
				return false
			}
			id, validID := key.(uint)
			user, ok := value.(*models.User)
			if !validID || !ok || user == nil {
				return true
			}

			userMu := p.getUserLock(id)
			userMu.Lock()
			p.maintainCachedUserForSaveLocked(user, date)
			userMu.Unlock()

			lastUpdateTime, timeOk := p.userTime.Load(key)
			if !timeOk {
				return true
			}
			count++
			updateTime, updateTimeOk := lastUpdateTime.(time.Time)
			if !updateTimeOk {
				return true
			}
			timeSinceUpdate := now.Sub(updateTime)
			if timeSinceUpdate.Minutes() >= 150 && (count <= 100000 || timeSinceUpdate.Hours() <= 168) {
				return true
			}

			userMu.persist.Lock()
			defer userMu.persist.Unlock()
			if userMu.deleted.Load() {
				return true
			}
			userMu.Lock()
			creditsChanged := normalizeUserCredits(user)
			snapshot := cloneUserState(user)
			userMu.Unlock()

			balance := models.CalculateBalance(snapshot.CreditBalance)
			persisted := true
			if err := conf.Redis.UpdateUserContext(ctx, snapshot); err != nil {
				saveErrors.add(err)
				persisted = false
			}
			if ctx.Err() != nil {
				return false
			}
			if creditsChanged {
				if err := p.user.UpdateNormalizedUsage(ctx, snapshot, false); err != nil {
					log.Printf("SaveUserCache: failed to persist merged credits for user %d: %v", snapshot.ID, err)
					saveErrors.add(err)
					persisted = false
				}
			}
			if ctx.Err() != nil {
				return false
			}
			if !persisted {
				return true
			}
			if balance > 0 && ctx.Err() == nil && !p.closing.Load() {
				if balance < conf.UserMinBalance && now.Sub(snapshot.CreatedAt).Hours() > 7*24 && snapshot.CreditUsed > 1 {
					SendBalanceEmail(p, snapshot, balance)
				}
				if shouldSendSubAccountBalanceReminder(snapshot, balance) && now.Sub(snapshot.CreatedAt).Hours() > 7*24 {
					SendBalanceEmail(p, snapshot, balance)
				}
			}
			// A request that arrived during the write may already have
			// advanced this account beyond the saved snapshot.
			if count > 100000 && timeSinceUpdate.Hours() > 168 {
				userMu.Lock()
				if p.userTime.CompareAndDelete(key, updateTime) {
					p.userCache.CompareAndDelete(key, user)
				}
				userMu.Unlock()
			}
			return true
		})
		return errors.Join(saveErrors.err(), ctx.Err())
	}

	p.userCache.Range(func(key, value interface{}) bool {
		if ctx.Err() != nil {
			return false
		}
		id, validID := key.(uint)
		user, ok := value.(*models.User)
		if !validID || !ok || user == nil {
			return true
		}

		userMu := p.getUserLock(id)
		userMu.Lock()
		p.maintainCachedUserForSaveLocked(user, date)
		// After an outage, even an inactive account may still be dirty.
		if !userMu.hasPending() || userMu.deleted.Load() {
			userMu.Unlock()
			return true
		}
		_ = normalizeUserCredits(user)
		snapshot := cloneUserScalars(user)
		userMu.Unlock()

		if err := p.enqueueUserUpdate(ctx, userItem{ID: id}); err != nil {
			saveErrors.add(err)
			return false
		}
		balance := models.CalculateBalance(snapshot.CreditBalance)
		if balance > 0 && ctx.Err() == nil && !p.closing.Load() {
			if balance < conf.UserMinBalance && now.Sub(snapshot.CreatedAt).Hours() > 7*24 && snapshot.CreditUsed > 1 {
				SendBalanceEmail(p, snapshot, balance)
			}
			if shouldSendSubAccountBalanceReminder(snapshot, balance) && now.Sub(snapshot.CreatedAt).Hours() > 7*24 {
				SendBalanceEmail(p, snapshot, balance)
			}
		}
		return true
	})
	return errors.Join(saveErrors.err(), ctx.Err())
}

func (p *ProxyHandler) persistCurrentDailyUsage(ctx context.Context) error {
	return p.persistDailyUsage(ctx, false)
}

// persistFinalDailyUsage runs after FinalCheckpoint has stopped all producers.
// It gives Redis one last baseline read even when the ordinary retry backoff is
// active. If that read still fails, the in-memory value is known to be this
// process's relative delta, so it is detached and persisted with HINCRBYFLOAT
// rather than risking an absolute HSET over an unknown remote baseline.
func (p *ProxyHandler) persistFinalDailyUsage(ctx context.Context) error {
	return p.persistDailyUsage(ctx, true)
}

func (p *ProxyHandler) persistDailyUsage(ctx context.Context, final bool) error {
	if p == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if conf.Redis == nil {
		if !final {
			return nil
		}
		date, _ := p.currentUsagePeriod()
		return p.persistUnconfirmedFinalDailyUsage(ctx, date)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		date, _ := p.currentUsagePeriod()
		var baselineErr error
		if final {
			baselineErr = p.mergeDailyUsageBaselineForcedContext(ctx, date)
		} else {
			baselineErr = p.mergeDailyUsageBaselineContext(ctx, date)
		}
		if baselineErr != nil {
			if !final {
				return baselineErr
			}
			fallbackErr := p.persistUnconfirmedFinalDailyUsage(ctx, date)
			if errors.Is(fallbackErr, errDailyUsageBaselineUnconfirmed) {
				currentDate, _ := p.currentUsagePeriod()
				if currentDate != date {
					continue
				}
			}
			return fallbackErr
		}

		// Serialize the snapshot-and-write with rollover persistence. Otherwise
		// a save that captured the old date immediately before midnight could
		// finish after the rollover HSET and overwrite the newer detached total.
		p.dailyUsagePersistMu.Lock()
		p.usagePeriodMu.RLock()
		if p.date != date {
			p.usagePeriodMu.RUnlock()
			p.dailyUsagePersistMu.Unlock()
			continue
		}
		if !p.dailyUsageBaselineApplied(date) {
			p.usagePeriodMu.RUnlock()
			p.dailyUsagePersistMu.Unlock()
			return fmt.Errorf("%w for %s", errDailyUsageBaselineUnconfirmed, date)
		}
		total := usersDailyUsage.Load()
		p.usagePeriodMu.RUnlock()
		err := conf.Redis.HSetContext(ctx, "Usage", date, total)
		p.dailyUsagePersistMu.Unlock()
		return err
	}
}

// persistUnconfirmedFinalDailyUsage is only valid once FinalCheckpoint has
// quiesced usage producers. It detaches the local relative delta before the
// Redis write, so a repeated FinalCheckpoint retries pending work instead of
// incrementing the same value twice. The lock order intentionally matches
// rollover persistence: dailyUsagePersistMu, then usagePeriodMu.
func (p *ProxyHandler) persistUnconfirmedFinalDailyUsage(ctx context.Context, date string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.dailyUsagePersistMu.Lock()
	defer p.dailyUsagePersistMu.Unlock()

	p.usagePeriodMu.Lock()
	if p.date != date {
		p.usagePeriodMu.Unlock()
		return errDailyUsageBaselineUnconfirmed
	}
	delta := usersDailyUsage.Load()
	if delta == 0 {
		p.usagePeriodMu.Unlock()
		return nil
	}

	p.dailyUsagePendingMu.Lock()
	if current, ok := p.dailyUsagePending[date]; ok && current.absolute {
		// An absolute pending record can only be resolved after its own known
		// baseline write. Never turn this unconfirmed final snapshot into an
		// HSET merely to combine the two records.
		p.dailyUsagePendingMu.Unlock()
		p.usagePeriodMu.Unlock()
		return errDailyUsageBaselineUnconfirmed
	}
	// No producer remains after FinalCheckpoint's barriers. Detaching while
	// both maps are protected makes the relative increment retryable exactly
	// once across repeated shutdown checkpoints.
	usersDailyUsage.Swap(0)
	pending := dailyUsagePendingWrite{amount: delta}
	if p.dailyUsagePending == nil {
		p.dailyUsagePending = make(map[string]dailyUsagePendingWrite)
	}
	if current, ok := p.dailyUsagePending[date]; ok {
		pending.amount += current.amount
	}
	p.dailyUsagePending[date] = pending
	p.dailyUsagePendingMu.Unlock()
	p.usagePeriodMu.Unlock()

	if err := p.writePendingDailyUsage(date, pending); err != nil {
		return err
	}
	p.dailyUsagePendingMu.Lock()
	if current, ok := p.dailyUsagePending[date]; ok && current == pending {
		delete(p.dailyUsagePending, date)
	}
	p.dailyUsagePendingMu.Unlock()
	return nil
}

func (p *ProxyHandler) cleanupRuntimeOwnerLevelMappers() {
	if p == nil || conf.OwnerConfigs == nil {
		return
	}

	for _, oid := range conf.OwnerConfigs.LoadedConfigIDs() {
		config := conf.OwnerConfigs.GetOrLoadConfig(oid)
		if config == nil || len(config.RuntimeLevelMapper) == 0 {
			continue
		}

		// resetLevelMapperFor needs configured wildcard rules to recognize a
		// redundant exact entry. Compact a temporary effective view, then copy
		// back only entries that originated in the runtime cache.
		effective := make(models.LevelMapper, len(config.LevelMapper)+len(config.RuntimeLevelMapper))
		for model, level := range config.LevelMapper {
			effective[model] = level
		}
		for model, level := range config.RuntimeLevelMapper {
			effective[model] = level
		}
		resetLevelMapperFor(oid, effective, p.getOwnerLevelsSnapshot(oid))

		compacted := make(models.LevelMapper, len(config.RuntimeLevelMapper))
		for model, level := range config.RuntimeLevelMapper {
			// A temporary SwitchOver entry has its own lifetime and must not be
			// compacted merely because it currently equals a configured rule.
			if config.RuntimeLevelIsOverride(model) {
				compacted[model] = level
				continue
			}
			if configuredLevel, exists := config.LevelMapper[model]; exists && configuredLevel == level {
				continue
			}
			if effectiveLevel, exists := effective[model]; exists && effectiveLevel == level {
				compacted[model] = level
			}
		}
		if !reflect.DeepEqual(compacted, config.RuntimeLevelMapper) {
			conf.OwnerConfigs.ReplaceRuntimeLevelMapperForConfig(oid, config, compacted)
		}
	}
}

// Returns true if the user is allowed to make requests (RPM/RPH/RPD/TPM/TPH/TPD), false otherwise.
func (p *ProxyHandler) RateLimit(user *models.User, quota *requestQuotaState) (bool, string) {
	if quota != nil && !quota.businessQuotaEnabled() {
		return true, "ok"
	}
	if !userHasAnyRateLimit(user) {
		return true, "ok"
	}

	now := time.Now()
	date := p.limitDate()
	if conf.SingleMode && (hasRequestLimit(user.RPD) || hasTokenLimit(user.TPD)) {
		p.ensureSingleModeUserDayCountersLoaded(user, date, quota)
	}

	if reason, active := p.activeCooldown(userCooldownKey(user.ID), now, func(reason limitReasonCode) bool {
		return p.userCooldownStillActive(user, reason, date)
	}); active {
		if quota != nil && quota.switchToPayg(user) {
			return true, "ok"
		}
		return false, reason
	}

	if quota != nil && quota.Profile == quotaProfileSubscriptionWithAddonBypass && quota.fundingSource() == models.FundingSourceSubscription {
		return p.rateLimitSubscriptionChannel(user, quota, now, date)
	}

	if conf.SingleMode {
		if hasRequestLimit(user.RPM) {
			RPM, _ := p.local.IncrWithExpiry(fmt.Sprintf("RPM:%d", user.ID), 1, time.Minute)
			if RPM > user.RPM {
				p.touchCooldown(userCooldownKey(user.ID), limitReasonRPM, now)
				return false, "RPM"
			}
		}
		if hasRequestLimit(user.RPH) {
			RPH, _ := p.local.IncrWithExpiry(fmt.Sprintf("RPH:%d", user.ID), 1, time.Hour)
			if RPH > user.RPH {
				p.touchCooldown(userCooldownKey(user.ID), limitReasonRPH, now)
				return false, "RPH"
			}
		}
		if hasRequestLimit(user.RPD) {
			if allowed := p.tryConsumeDailyRequest(userDailyRequestKey(user.ID, date), user.RPD, now); !allowed {
				p.touchCooldown(userCooldownKey(user.ID), limitReasonRPD, now)
				return false, "RPD"
			}
		}
		if hasTokenLimit(user.TPM) {
			TPM := p.local.Get(fmt.Sprintf("TPM:%d", user.ID))
			if TPM > user.TPM {
				p.touchCooldown(userCooldownKey(user.ID), limitReasonTPM, now)
				return false, "TPM"
			}
		}
		if hasTokenLimit(user.TPH) {
			TPH := p.local.Get(fmt.Sprintf("TPH:%d", user.ID))
			if TPH > user.TPH {
				p.touchCooldown(userCooldownKey(user.ID), limitReasonTPH, now)
				return false, "TPH"
			}
		}
		if hasTokenLimit(user.TPD) {
			TPD := p.local.Get(userDailyTokenKey(user.ID, date))
			if TPD > user.TPD {
				p.touchCooldown(userCooldownKey(user.ID), limitReasonTPD, now)
				return false, "TPD"
			}
		}
		return true, "ok"
	} else {
		if hasRequestLimit(user.RPM) || hasRequestLimit(user.RPH) {
			allowed, reason := conf.Redis.RateLimit(user)
			if !allowed {
				p.touchCooldown(userCooldownKey(user.ID), limitReasonFromString(reason), now)
				return false, reason
			}
		}
		if hasRequestLimit(user.RPD) {
			if allowed := p.tryConsumeDailyRequest(userDailyRequestKey(user.ID, date), user.RPD, now); !allowed {
				p.touchCooldown(userCooldownKey(user.ID), limitReasonRPD, now)
				return false, "RPD"
			}
		}
		if hasTokenLimit(user.TPM) || hasTokenLimit(user.TPH) {
			allowed, reason := conf.Redis.TokenLimit(user, 0)
			if !allowed {
				p.touchCooldown(userCooldownKey(user.ID), limitReasonFromString(reason), now)
				return false, reason
			}
		}
		if hasTokenLimit(user.TPD) {
			TPD := p.getCounterValue(userDailyTokenKey(user.ID, date))
			if TPD > user.TPD {
				p.touchCooldown(userCooldownKey(user.ID), limitReasonTPD, now)
				return false, "TPD"
			}
		}
		return true, "ok"
	}
}

func (p *ProxyHandler) rateLimitSubscriptionChannel(user *models.User, quota *requestQuotaState, now time.Time, date string) (bool, string) {
	requestChecks := []struct {
		code  limitReasonCode
		limit int64
	}{
		{code: limitReasonRPM, limit: user.RPM},
		{code: limitReasonRPH, limit: user.RPH},
	}
	for _, check := range requestChecks {
		if !hasRequestLimit(check.limit) {
			continue
		}
		localKey, redisKey, _ := userRequestWindowKeys(user.ID, check.code)
		if current := p.getBackendCounterValue(localKey, redisKey); current >= check.limit {
			if quota.switchToPayg(user) {
				return true, "ok"
			}
			p.touchCooldown(userCooldownKey(user.ID), check.code, now)
			return false, limitReasonString(check.code)
		}
	}

	if hasRequestLimit(user.RPD) {
		if current := p.getCounterValue(userDailyRequestKey(user.ID, date)); current >= user.RPD {
			if quota.switchToPayg(user) {
				return true, "ok"
			}
			p.touchCooldown(userCooldownKey(user.ID), limitReasonRPD, now)
			return false, "RPD"
		}
	}

	tokenChecks := []struct {
		code  limitReasonCode
		limit int64
	}{
		{code: limitReasonTPM, limit: user.TPM},
		{code: limitReasonTPH, limit: user.TPH},
	}
	for _, check := range tokenChecks {
		if !hasTokenLimit(check.limit) {
			continue
		}
		localKey, redisKey := userTokenWindowKeys(user.ID, check.code)
		if current := p.getBackendCounterValue(localKey, redisKey); current > check.limit {
			if quota.switchToPayg(user) {
				return true, "ok"
			}
			p.touchCooldown(userCooldownKey(user.ID), check.code, now)
			return false, limitReasonString(check.code)
		}
	}

	if hasTokenLimit(user.TPD) {
		if current := p.getCounterValue(userDailyTokenKey(user.ID, date)); current > user.TPD {
			if quota.switchToPayg(user) {
				return true, "ok"
			}
			p.touchCooldown(userCooldownKey(user.ID), limitReasonTPD, now)
			return false, "TPD"
		}
	}

	consumed := make([]consumedWindowCounter, 0, 2)
	for _, check := range requestChecks {
		if !hasRequestLimit(check.limit) {
			continue
		}
		localKey, redisKey, ttl := userRequestWindowKeys(user.ID, check.code)
		if allowed := p.tryConsumeWindowCounter(localKey, redisKey, check.limit, ttl); !allowed {
			p.rollbackWindowCounters(consumed)
			if quota.switchToPayg(user) {
				return true, "ok"
			}
			p.touchCooldown(userCooldownKey(user.ID), check.code, now)
			return false, limitReasonString(check.code)
		}
		consumed = append(consumed, consumedWindowCounter{
			localKey: localKey,
			redisKey: redisKey,
		})
	}

	if hasRequestLimit(user.RPD) {
		if allowed := p.tryConsumeDailyRequest(userDailyRequestKey(user.ID, date), user.RPD, now); !allowed {
			p.rollbackWindowCounters(consumed)
			if quota.switchToPayg(user) {
				return true, "ok"
			}
			p.touchCooldown(userCooldownKey(user.ID), limitReasonRPD, now)
			return false, "RPD"
		}
	}

	return true, "ok"
}

func (p *ProxyHandler) updateUser(user *models.User) {
	if user == nil {
		return
	}

	liveUser, found := getMutableUserByID(user.ID, p)
	if !found || liveUser == nil {
		return
	}

	userMu := p.getUserLock(user.ID)
	userMu.Lock()
	if userMu.deleted.Load() {
		userMu.Unlock()
		return
	}
	shouldUpdate := liveUser.Requests%conf.StatsInterval == 0 || conf.SyncEnable
	if conf.SingleMode {
		liveUser.UpdatedAt = time.Now()
	} else {
		userMu.delta().count++
	}
	liveUser.Requests++
	if user != liveUser {
		user.Requests = liveUser.Requests
		user.UpdatedAt = liveUser.UpdatedAt
	}
	userMu.Unlock()
	if shouldUpdate {
		p.userChan <- userItem{ID: user.ID}
	}
}

// applyCommandCodeProvider 处理 Command Code Provider 固定的 /provider/v1
// 前缀。使用原始入口路径做映射，避免 Provider URL 已包含前缀时重复拼接。
func applyCommandCodeProvider(req *http.Request, key *models.Key, requestPath string) bool {
	if req == nil || req.URL == nil || key == nil || !strings.EqualFold(req.URL.Hostname(), commandCodeProviderHost) {
		return false
	}

	sanitizeCredentialHeaders(req)
	req.Header.Set("Authorization", "Bearer "+key.SecretKey)
	if strings.TrimSpace(requestPath) == "" {
		requestPath = req.URL.Path
	}
	if newPath, exists := mappedPathForProvider(commandCodePathMapperID, requestPath); exists {
		req.URL.Path = newPath
		req.URL.RawPath = ""
	}
	return true
}

func setRequestHeader(req *http.Request, yModel string, key *models.Key, authHeader string) {
	sanitizeCredentialHeaders(req)

	if cached, ok := headerCache.Load(yModel); ok {
		cached.(requestHeaderSetter)(req, key)
		return
	}

	switch {
	case strings.EqualFold(authHeader, "x-api-key"):
		req.Header.Set("x-api-key", key.SecretKey)
	case strings.EqualFold(authHeader, "x-goog-api-key"):
		req.Header.Set("x-goog-api-key", key.SecretKey)
	case strings.EqualFold(authHeader, "Authorization"):
		req.Header.Set("Authorization", "Bearer "+key.SecretKey)
	case xstring.Match(conf.ClaudePattern, yModel):
		req.Header.Set("x-api-key", key.SecretKey)
	default:
		req.Header.Set("Authorization", "Bearer "+key.SecretKey)
	}
}

func isIngressAuthHeader(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "authorization", "x-api-key", "x-goog-api-key":
		return true
	default:
		return false
	}
}

func retryAuthHeader(req *http.Request, data *ContextData) string {
	if req != nil {
		switch {
		case req.Header.Get("Authorization") != "":
			return "Authorization"
		case req.Header.Get("x-api-key") != "":
			return "x-api-key"
		case req.Header.Get("x-goog-api-key") != "":
			return "x-goog-api-key"
		}
	}
	if data != nil && isIngressAuthHeader(data.AuthHeader) {
		return data.AuthHeader
	}
	return "Authorization"
}

func isCredentialHeader(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "authorization",
		"proxy-authorization",
		"cookie",
		"x-api-key",
		"x-goog-api-key",
		"api-key",
		"cf-aig-authorization",
		"chatgpt-account-id",
		"x-openai-fedramp":
		return true
	default:
		return false
	}
}

func sanitizeCredentialHeaders(req *http.Request) {
	if req == nil {
		return
	}
	for header := range req.Header {
		if isCredentialHeader(header) {
			delete(req.Header, header)
		}
	}
}

func isClaudeMessagesPath(path string) bool {
	path = strings.TrimRight(path, "/")
	return path == "/v1/messages" || path == "/messages" || strings.HasSuffix(path, "/v1/messages") || strings.HasSuffix(path, "/messages")
}

func normalizeAuthHeaders(req *http.Request, secretKey string) {
	if !isClaudeMessagesPath(req.URL.Path) {
		return
	}

	// Claude Code may send both Authorization and x-api-key. For Anthropic-
	// compatible Messages endpoints we forward a single x-api-key so downstream
	// relays do not resolve against a stale secondary header.
	req.Header.Del("Authorization")
	req.Header.Set("x-api-key", secretKey)
}

func isForwardingIdentityHeader(name string) bool {
	normalized := strings.ToLower(strings.TrimSpace(name))
	if normalized == "forwarded" ||
		strings.HasPrefix(normalized, "forwarded-") ||
		normalized == "x-forwarded" ||
		strings.HasPrefix(normalized, "x-forwarded-") ||
		strings.HasPrefix(normalized, "x-original-forwarded-") {
		return true
	}

	switch normalized {
	case "x-real-ip",
		"x-client-ip",
		"x-cluster-client-ip",
		"x-originating-ip",
		"x-remote-ip",
		"x-remote-addr",
		"true-client-ip",
		"cf-connecting-ip",
		"cf-ipcountry",
		"cf-ray",
		"fastly-client-ip",
		"x-appengine-user-ip":
		return true
	}

	for header := range conf.ForwardHeaders {
		if strings.EqualFold(name, header) {
			return true
		}
	}
	for header := range conf.CfHeaders {
		if strings.EqualFold(name, header) {
			return true
		}
	}
	return false
}

func sanitizeIPHeaders(req *http.Request) {
	if req == nil {
		return
	}
	for header := range req.Header {
		if isForwardingIdentityHeader(header) {
			delete(req.Header, header)
		}
	}
}

func applyForwardedStrategy(preq *httputil.ProxyRequest) {
	sanitizeIPHeaders(preq.Out)
}

func getProviderURL(key *models.Key) (*url.URL, error) {
	if key == nil {
		return nil, fmt.Errorf("key is nil")
	}

	if key.ParsedURL != nil && key.ParsedURL.Scheme != "" && key.ParsedURL.Host != "" {
		return key.ParsedURL, nil
	}

	providerURL, err := xstring.ParseHTTPURL(key.Provider)
	if err != nil {
		return nil, err
	}

	key.ParsedURL = providerURL
	key.RefreshProviderPublicIP()
	return providerURL, nil
}

func applyAutoCompatPathMapper(req *http.Request, key *models.Key) {
	if !key.ProviderPublicIP {
		return
	}
	if newPath, exists := mappedPathForProvider(16, req.URL.Path); exists {
		req.URL.Path = newPath
	}
}

func mappedPathForProvider(mapperID int, requestPath string) (string, bool) {
	mapper, exists := conf.PathMappers[mapperID]
	if !exists {
		return "", false
	}
	if newPath, ok := mapper[requestPath]; ok {
		return newPath, true
	}

	for _, base := range []string{"/v1/responses", "/responses"} {
		suffix, ok := strings.CutPrefix(requestPath, base)
		if !ok || (suffix != "" && !strings.HasPrefix(suffix, "/")) {
			continue
		}
		for _, candidate := range []string{base, alternateResponsesBase(base)} {
			if mappedBase, ok := mapper[candidate]; ok {
				return mappedBase + suffix, true
			}
		}
	}

	return "", false
}

func alternateResponsesBase(base string) string {
	if base == "/v1/responses" {
		return "/responses"
	}
	return "/v1/responses"
}

// applyProviderRoute applies the provider-specific path mapping and credential
// header to a request whose URL already targets the key's Provider. The first
// attempt and every retry share it, so a failover reaches the same provider
// route as the original attempt.
func applyProviderRoute(req *http.Request, key *models.Key, authHeader, yModel, originalRequestPath string) {
	host := strings.ToLower(req.URL.Hostname())
	switch host {
	case commandCodeProviderHost:
		applyCommandCodeProvider(req, key, originalRequestPath)
	case "api.openai.com":
		req.Header.Set(authHeader, "Bearer "+key.SecretKey)
		if newPath, exists := mappedPathForProvider(0, req.URL.Path); exists {
			req.URL.Path = newPath
		}
	case "api.anthropic.com":
		// Anthropic 的 API key 走 x-api-key，与入口用哪个鉴权头无关。
		req.Header.Set("x-api-key", key.SecretKey)
		if newPath, exists := mappedPathForProvider(1, req.URL.Path); exists {
			req.URL.Path = newPath
		}
	case "api.x.ai":
		req.Header.Set(authHeader, "Bearer "+key.SecretKey)
	case "api.perplexity.ai":
		req.Header.Set(authHeader, "Bearer "+key.SecretKey)
		if newPath, exists := mappedPathForProvider(2, req.URL.Path); exists {
			req.URL.Path = newPath
		}
	case "generativelanguage.googleapis.com":
		if newPath, exists := mappedPathForProvider(3, req.URL.Path); exists {
			req.URL.Path = newPath
			req.Header.Set(authHeader, "Bearer "+key.SecretKey)
		} else {
			req.Header.Del("Authorization")
			req.Header.Set("x-goog-api-key", key.SecretKey)
		}
	case deepSeekHost:
		applyDeepSeekRoute(req, key, authHeader)
	case "aiplatform.googleapis.com":
		req.Header.Set("x-goog-api-key", key.SecretKey)
		if after, found := strings.CutPrefix(req.URL.Path, "/v1beta/models/"); found {
			req.URL.Path = "/v1/publishers/google/models/" + after
		}
	case "api.deepinfra.com":
		req.Header.Set(authHeader, "Bearer "+key.SecretKey)
		if newPath, exists := mappedPathForProvider(4, req.URL.Path); exists {
			req.URL.Path = newPath
		}
	case "open.bigmodel.cn", "api.z.ai":
		if newPath, exists := mappedPathForProvider(13, req.URL.Path); exists {
			req.URL.Path = newPath
			if authHeader == "x-api-key" {
				req.Header.Set("x-api-key", key.SecretKey)
			} else {
				req.Header.Set("Authorization", "Bearer "+key.SecretKey)
			}
		} else if newPath, exists := mappedPathForProvider(5, req.URL.Path); exists {
			req.URL.Path = newPath
			req.Header.Set(authHeader, "Bearer "+key.SecretKey)
		} else {
			req.Header.Set(authHeader, "Bearer "+key.SecretKey)
		}
	case "api.cohere.ai":
		req.Header.Set(authHeader, "Bearer "+key.SecretKey)
		if newPath, exists := mappedPathForProvider(6, req.URL.Path); exists {
			req.URL.Path = newPath
		}
	case "models.github.ai":
		req.Header.Set(authHeader, "Bearer "+key.SecretKey)
		if newPath, exists := mappedPathForProvider(7, req.URL.Path); exists {
			req.URL.Path = newPath
		}
	case "api.fireworks.ai":
		req.Header.Set(authHeader, "Bearer "+key.SecretKey)
		if newPath, exists := mappedPathForProvider(19, req.URL.Path); exists {
			req.URL.Path = newPath
		}
	case "coding.dashscope.aliyuncs.com":
		if newPath, exists := mappedPathForProvider(14, req.URL.Path); exists {
			if authHeader == "x-api-key" {
				req.Header.Set("x-api-key", key.SecretKey)
			} else {
				req.Header.Set("Authorization", "Bearer "+key.SecretKey)
			}
			req.URL.Path = newPath
		} else {
			req.Header.Set(authHeader, "Bearer "+key.SecretKey)
			if newPath, exists := mappedPathForProvider(0, req.URL.Path); exists {
				req.URL.Path = newPath
			}
		}
	case "ark.cn-beijing.volces.com":
		if yModel == "ark-code-latest" {
			if authHeader == "x-api-key" {
				req.Header.Set("x-api-key", key.SecretKey)
			} else {
				req.Header.Set("Authorization", "Bearer "+key.SecretKey)
			}
			if newPath, exists := mappedPathForProvider(15, req.URL.Path); exists {
				req.URL.Path = newPath
			}
		} else {
			req.Header.Set(authHeader, "Bearer "+key.SecretKey)
			if newPath, exists := mappedPathForProvider(10, req.URL.Path); exists {
				req.URL.Path = newPath
			}
		}
	case "api.lkeap.cloud.tencent.com":
		if newPath, exists := mappedPathForProvider(17, req.URL.Path); exists {
			if authHeader == "x-api-key" {
				req.Header.Set("x-api-key", key.SecretKey)
			} else {
				req.Header.Set("Authorization", "Bearer "+key.SecretKey)
			}
			req.URL.Path = newPath
		} else {
			req.Header.Set(authHeader, "Bearer "+key.SecretKey)
			if newPath, exists := mappedPathForProvider(18, req.URL.Path); exists {
				req.URL.Path = newPath
			}
		}
	case "api.longcat.chat":
		req.Header.Set(authHeader, "Bearer "+key.SecretKey)
		if newPath, exists := mappedPathForProvider(11, req.URL.Path); exists {
			req.URL.Path = newPath
		}
	case "api.moonshot.cn":
		if newPath, exists := mappedPathForProvider(12, req.URL.Path); exists {
			req.URL.Path = newPath
			if authHeader == "x-api-key" {
				req.Header.Set("x-api-key", key.SecretKey)
			} else {
				req.Header.Set("Authorization", "Bearer "+key.SecretKey)
			}
		} else {
			req.Header.Set(authHeader, "Bearer "+key.SecretKey)
		}
	case "api.minimaxi.com":
		if newPath, exists := mappedPathForProvider(0, req.URL.Path); exists {
			req.URL.Path = newPath
			req.Header.Set(authHeader, "Bearer "+key.SecretKey)
		} else if newPath, exists := mappedPathForProvider(12, req.URL.Path); exists {
			req.URL.Path = newPath
			req.Header.Set("x-api-key", key.SecretKey)
		} else {
			req.Header.Set(authHeader, "Bearer "+key.SecretKey)
		}
	case "api.groq.com", "api.cerebras.ai", "api.cohere.com", "ollama.com", "ai-gateway.vei.volces.com", "api.siliconflow.cn", "openrouter.ai", "api.deepbricks.ai":
		req.Header.Set(authHeader, "Bearer "+key.SecretKey)
	case "gateway.ai.cloudflare.com":
		req.Header.Del(authHeader)
		req.Header.Set("cf-aig-authorization", "Bearer "+key.SecretKey)
	default:
		// 精确域名规则优先，其余阿里云子域名复用 DashScope 映射。
		if strings.HasSuffix(host, ".aliyuncs.com") {
			req.Header.Set(authHeader, "Bearer "+key.SecretKey)
			if newPath, exists := mappedPathForProvider(9, req.URL.Path); exists {
				req.URL.Path = newPath
			}
			break
		}

		// 其余百度云子域名统一使用千帆映射。
		if strings.HasSuffix(host, ".bcevod.com") || strings.HasSuffix(host, ".baidubce.com") {
			req.Header.Set(authHeader, "Bearer "+key.SecretKey)
			if newPath, exists := mappedPathForProvider(8, req.URL.Path); exists {
				req.URL.Path = newPath
			}
			break
		}

		applyAutoCompatPathMapper(req, key)
		switch req.URL.Path {
		case "/v1/messages", "/messages":
			if authHeader == "x-api-key" {
				req.Header.Set("x-api-key", key.SecretKey)
			} else {
				req.Header.Set("Authorization", "Bearer "+key.SecretKey)
			}
		case "/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v2/chat/completions", "/chat/completions", "/responses", "/embeddings":
			req.Header.Set(authHeader, "Bearer "+key.SecretKey)
		default:
			switch {
			case xstring.Match(conf.OpenaiPattern, yModel):
				req.Header.Set(authHeader, "Bearer "+key.SecretKey)
				if newPath, exists := mappedPathForProvider(0, req.URL.Path); exists {
					req.URL.Path = newPath
				}
			case xstring.Match(conf.ClaudePattern, yModel):
				// 头名跟随入口：下游中转可能按它区分模式，不像官方域名那样统一成 x-api-key。
				// 但放进 Authorization 的必须是 Bearer 形式，裸 Key 上游不认。
				if authHeader == "Authorization" {
					req.Header.Set("Authorization", "Bearer "+key.SecretKey)
				} else {
					req.Header.Set(authHeader, key.SecretKey)
				}
			case xstring.Match(conf.CoherePattern, yModel):
				req.Header.Set(authHeader, "Bearer "+key.SecretKey)
			case xstring.Match(conf.GeminiPattern, yModel):
				if authHeader == "x-goog-api-key" {
					req.Header.Set(authHeader, key.SecretKey)
				} else {
					req.Header.Set(authHeader, "Bearer "+key.SecretKey)
				}
			default:
				setRequestHeader(req, yModel, key, authHeader)
			}
		}

	}
	normalizeAuthHeaders(req, key.SecretKey)
}

func (p *ProxyHandler) setProxyRewrite(r *http.Request, authHeader string, userKey string, level int, user *models.User, key *models.Key, index, length uint32, bodyBytes []byte, bodyFields requestBodyFields, xModel, yModel string, sessionHash string, requestN int64) (*httputil.ReverseProxy, *http.Request) {
	proxy := p.proxyPool.NewProxy(p.modifyResponse)
	providerURL, err := getProviderURL(key)
	if err != nil {
		log.Printf("Invalid key provider URL for key %d: %v", key.ID, err)
	}

	var data *ContextData
	originalRequestPath := r.URL.Path
	proxy.Rewrite = func(preq *httputil.ProxyRequest) {
		req := preq.Out
		outgoingBodyBytes := bodyBytes
		outgoingFields := bodyFields
		defer func() {
			if data != nil {
				speed := outgoingFields.requestedSpeed(outgoingBodyBytes)
				data.ForwardedSpeed = &speed
			}
		}()
		applyForwardedStrategy(preq)
		sanitizeCredentialHeaders(req)

		setOutgoingBodyBytes := func(nextBodyBytes []byte) {
			outgoingBodyBytes = nextBodyBytes
			outgoingFields = requestBodyFields{}
			req.Body = io.NopCloser(bytes.NewReader(outgoingBodyBytes))
			req.ContentLength = int64(len(outgoingBodyBytes))
			req.Header.Set("Content-Length", strconv.Itoa(len(outgoingBodyBytes)))
		}

		refreshOutgoingBodyBytes := func() {
			if req.Body == nil {
				outgoingBodyBytes = nil
				outgoingFields = requestBodyFields{}
				req.ContentLength = 0
				req.Header.Set("Content-Length", "0")
				return
			}

			latestBodyBytes, readErr := io.ReadAll(req.Body)
			if readErr != nil {
				log.Printf("Failed to refresh outgoing request body after dynamic provider rewrite: %v", readErr)
				return
			}

			setOutgoingBodyBytes(latestBodyBytes)
		}

		normalizeCompactResponsesAccept(req, originalRequestPath)

		// 尝试应用动态配置
		bodyBeforeConfig := req.Body
		applied, err := ApplyDynamicConfig(req, key, authHeader)
		if err != nil {
			log.Printf("Failed to apply dynamic config: %v", err)
		}

		if applied {
			// A config that never touched the body (Vertex) leaves the bytes as is.
			if req.Body != bodyBeforeConfig {
				refreshOutgoingBodyBytes()
			}
			normalizeCompactResponsesAccept(req, originalRequestPath)
			return
		}

		if providerURL == nil {
			return
		}

		// 没有动态配置，使用预解析的 Provider URL
		req.URL.Scheme = providerURL.Scheme
		req.URL.Host = providerURL.Host
		req.URL.Path = path.Join("/", providerURL.Path, req.URL.Path)
		req.Host = providerURL.Host

		applyProviderRoute(req, key, authHeader, yModel, originalRequestPath)
	}

	data = &ContextData{
		Level:            level,
		Key:              key,
		User:             user,
		UserKey:          userKey,
		AuthHeader:       authHeader,
		Index:            index,
		Length:           length,
		BodyBytes:        bodyBytes,
		BodyFields:       bodyFields,
		XModel:           xModel,
		YModel:           yModel,
		SessionHash:      sessionHash,
		UsageSessionHash: usageSessionHashForRequest(r, bodyFields),
		UsageStartedAt:   time.Now(),
		RequestN:         requestN,
		RequestURL:       r.URL.String(),
		OriginalPath:     r.URL.Path, // Save original path before proxy rewrite modifies it
		OriginalRawQuery: r.URL.RawQuery,
	}

	if user != nil {
		p.resetSessionUsageForCompaction(user.ID, data.UsageSessionHash, codexRequestKind(r.Header.Get("x-codex-turn-metadata")), bodyBytes, data.UsageStartedAt)
	}

	ctx := context.WithValue(r.Context(), contextDataKey, data)
	return proxy, r.WithContext(ctx)
}

func getSecretKey(r *http.Request) (string, string) {
	xkey, ok := getAuthHeader(r)
	if ok {
		return xkey, "Authorization"
	}

	for _, header := range []string{"x-api-key", "x-goog-api-key"} {
		if xkey := r.Header.Get(header); xkey != "" {
			return xkey, header
		}
	}

	// A browser cannot set headers on a WebSocket; DeepSeek's speech socket
	// takes the key as the subprotocol bearer.<key> instead. Its adapter keeps
	// that subprotocol from the upstream, so no other route may accept it.
	if deepSeekTool(r.URL.Path) == "tts" && isWebSocketRequest(r) {
		for _, subprotocol := range parseSubprotocols(r.Header.Get("Sec-WebSocket-Protocol")) {
			if xkey, ok := strings.CutPrefix(subprotocol, bearerSubprotocolPrefix); ok {
				return xkey, "Authorization"
			}
		}
	}

	return "", ""
}

func (p *ProxyHandler) getModelWithConfig(user *models.User, xModel string, config *conf.OwnerConfig) string {
	if fallback, ok := p.getFailoverModel(user.ID, xModel); ok {
		return fallback
	}

	if value, ok := user.ModelMapper[xModel]; ok {
		return value
	}

	if value, ok := findModel(user.ModelMapper, xModel); ok {
		p.cacheResolvedModel(user, xModel, value)
		return value
	}

	if config == nil {
		config = conf.OwnerConfigs.GetOrLoadConfig(user.OID)
	}
	value, ok := findModel(config.ModelMapper, xModel)

	if ok {
		p.cacheResolvedModel(user, xModel, value)
		return value
	}

	// 使用 Owner 级别的模糊匹配，支持自定义模型
	if value, ok := findOptimalFor(user.OID, xModel); ok {
		finalValue := value

		if mapped, ok := user.ModelMapper[value]; ok {
			finalValue = mapped
		} else if mapped, ok := findModel(user.ModelMapper, value); ok {
			finalValue = mapped
		} else {
			if mapped, ok := config.ModelMapper[value]; ok {
				finalValue = mapped
			} else if mapped, ok := findModel(config.ModelMapper, value); ok {
				finalValue = mapped
			}
		}

		p.cacheResolvedModel(user, xModel, finalValue)
		return finalValue
	}

	if xstring.Match(xstring.ValidModelRegex, xModel) {
		p.cacheResolvedModel(user, xModel, xModel)
	}

	return xModel
}

func (p *ProxyHandler) cacheResolvedModel(user *models.User, xModel, yModel string) {
	if p == nil || user == nil || user.ID == 0 || xModel == "" || yModel == "" {
		return
	}

	liveUser, found := getUserFromCacheByID(user.ID, p)
	if !found && p.user != nil {
		liveUser, found = getMutableUserByID(user.ID, p)
	}
	if found && liveUser != nil {
		userMu := p.getUserLock(user.ID)
		userMu.Lock()
		if liveUser.ModelMapper == nil {
			liveUser.ModelMapper = make(models.ModelMapper)
		}
		liveUser.ModelMapper[xModel] = yModel
		userMu.Unlock()

		if user != liveUser {
			if user.ModelMapper == nil {
				user.ModelMapper = make(models.ModelMapper)
			}
			user.ModelMapper[xModel] = yModel
		}
		return
	}

	if user.ModelMapper == nil {
		user.ModelMapper = make(models.ModelMapper)
	}
	user.ModelMapper[xModel] = yModel
}

func findModel(mapper map[string]string, xModel string) (string, bool) {
	if value, ok := mapper[xModel]; ok {
		return value, true
	}
	var bestPattern string
	var bestScore xstring.WildcardPatternScore
	var found bool
	for key := range mapper {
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

func (p *ProxyHandler) getLevelWithConfig(user *models.User, xModel string, config *conf.OwnerConfig) int {
	if xModel != "" {
		if config == nil {
			config = conf.OwnerConfigs.GetOrLoadConfig(user.OID)
		}
		if user.Gear > 0 {
			if config != nil {
				if value, ok := config.RuntimeLevelMapper[xModel]; ok {
					return value
				}
				if value, ok := config.LevelMapper[xModel]; ok {
					return value
				}
				value, found := findLevel(config.LevelMapper, xModel, user)
				if found {
					p.cacheResolvedLevel(user, xModel, value, config)
					return value
				}
				if xstring.Match(xstring.ValidModelRegex, xModel) {
					p.cacheResolvedLevel(user, xModel, user.VirtualLevel, config)
				}
			}
		} else {
			if value, ok := user.LevelMapper[xModel]; ok {
				return value
			}
			value, found := findLevel(user.LevelMapper, xModel, user)
			if found {
				p.cacheResolvedLevel(user, xModel, value, config)
				return value
			}
			if xstring.Match(xstring.ValidModelRegex, xModel) {
				p.cacheResolvedLevel(user, xModel, user.VirtualLevel, config)
			}
		}
	}
	return user.VirtualLevel
}

func findLevel(mapper map[string]int, xModel string, user *models.User) (int, bool) {
	if value, ok := mapper[xModel]; ok {
		return value, true
	}
	var bestMatch string
	var bestMatchLength int
	for key := range mapper {
		if strings.Contains(key, "*") && matchWildcard(key, xModel) {
			if len(key) > bestMatchLength {
				bestMatch = key
				bestMatchLength = len(key)
			}
		}
	}
	if bestMatch != "" {
		return mapper[bestMatch], true
	}
	return user.VirtualLevel, false
}

func (p *ProxyHandler) cacheResolvedLevel(user *models.User, xModel string, level int, ownerConfig *conf.OwnerConfig) {
	if p == nil || user == nil || user.ID == 0 || xModel == "" {
		return
	}

	if user.Gear > 0 {
		if conf.OwnerConfigs != nil {
			conf.OwnerConfigs.SetRuntimeLevelMapperValueForConfig(user.OID, ownerConfig, xModel, level)
		}
		return
	}

	liveUser, found := getUserFromCacheByID(user.ID, p)
	if !found && p.user != nil {
		liveUser, found = getMutableUserByID(user.ID, p)
	}
	if found && liveUser != nil {
		userMu := p.getUserLock(user.ID)
		userMu.Lock()
		if liveUser.LevelMapper == nil {
			liveUser.LevelMapper = make(models.LevelMapper)
		}
		liveUser.LevelMapper[xModel] = level
		userMu.Unlock()

		if user != liveUser {
			if user.LevelMapper == nil {
				user.LevelMapper = make(models.LevelMapper)
			}
			user.LevelMapper[xModel] = level
		}
		return
	}

	if user.LevelMapper == nil {
		user.LevelMapper = make(models.LevelMapper)
	}
	user.LevelMapper[xModel] = level
}

func shouldCaptureResponseBody(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.URL != nil && deepSeekTool(r.URL.Path) == "tts" {
		// Speech is billed from the request text; the audio is never held.
		return false
	}
	if r.Method == http.MethodPost && r.URL != nil && isDirectImageAPIPath(r.URL.Path) {
		if data := requestContextData(r); data != nil && data.User != nil {
			pricing := getEffectivePricing(data.User.OID)
			if pricing != nil {
				_, chatPriced := pricing.ChatPricing[data.YModel]
				_, requestPriced := pricing.ImgPricing[data.YModel]
				if requestPriced && !chatPriced {
					// Legacy image pricing is calculated entirely from the request;
					// retaining a potentially huge response cannot improve accuracy.
					return false
				}
			}
		}
	}
	if r.Method == http.MethodPost && r.URL != nil && isDirectVideoGenerationPath(r.URL.Path) {
		if data := requestContextData(r); data != nil && data.User != nil {
			if pricing := getEffectivePricing(data.User.OID); pricing != nil {
				if _, requestPriced := pricing.VideoPricing[data.YModel]; requestPriced {
					// Billing uses the request only. ModifyResponse still inspects the
					// small start response once to wrap request_id before forwarding it.
					return false
				}
			}
		}
	}
	if r.Method == http.MethodPost && r.URL != nil && !isDirectImageAPIPath(r.URL.Path) && !isDirectVideoGenerationPath(r.URL.Path) {
		if data := requestContextData(r); data != nil && data.User != nil && !isDeepSeekEndpointModel(data.YModel) {
			if pricing := getEffectivePricing(data.User.OID); pricing != nil && requestOrCallPriced(pricing, data.YModel) {
				// calculateUsage settles these from the request (audio) or per
				// call; the response body is never read.
				return false
			}
		}
	}
	return r.Method == http.MethodPost
}

// requestOrCallPriced mirrors calculateUsage's pricing order: the model reaches
// the audio or per-call branch only when no earlier table claims it.
func requestOrCallPriced(pricing *EffectivePricing, model string) bool {
	if _, ok := pricing.ChatPricing[model]; ok {
		return false
	}
	if _, ok := pricing.ImgPricing[model]; ok {
		return false
	}
	if _, ok := pricing.VideoPricing[model]; ok {
		return false
	}
	_, audio := pricing.AudioPricing[model]
	_, call := pricing.CallPricing[model]
	return audio || call
}

func requestContextData(r *http.Request) *ContextData {
	if r == nil {
		return nil
	}
	data, _ := r.Context().Value(contextDataKey).(*ContextData)
	return data
}

func splitGoogleModelPath(path string) (prefix, model, suffix string, ok bool) {
	for _, candidate := range []string{"/v1beta/models/", "/v1beta1/models/", "/v1/models/", "/v1alpha/models/"} {
		if !strings.HasPrefix(path, candidate) {
			continue
		}
		rest := path[len(candidate):]
		end := len(rest)
		if idx := strings.IndexAny(rest, ":/"); idx >= 0 {
			end = idx
		}
		model = rest[:end]
		if model == "" {
			return "", "", "", false
		}
		return candidate, model, rest[end:], true
	}

	const vertexMarker = "/publishers/google/models/"
	if idx := strings.Index(path, vertexMarker); idx >= 0 {
		prefix = path[:idx+len(vertexMarker)]
		rest := path[idx+len(vertexMarker):]
		end := len(rest)
		if pos := strings.IndexAny(rest, ":/"); pos >= 0 {
			end = pos
		}
		model = rest[:end]
		if model == "" {
			return "", "", "", false
		}
		return prefix, model, rest[end:], true
	}

	return "", "", "", false
}

func normalizeInputModel(model string) string {
	return strings.TrimSpace(model)
}

func googlePathModel(path string) (string, bool) {
	_, model, _, ok := splitGoogleModelPath(path)
	return model, ok
}

func resolveRequestedModel(bodyModel, urlModel string, urlOwnsModel bool) string {
	switch {
	case urlOwnsModel:
		return urlModel
	case bodyModel != "":
		return bodyModel
	default:
		return urlModel
	}
}

func rewriteRequestModelURL(r *http.Request, model string) bool {
	if prefix, _, suffix, ok := splitGoogleModelPath(r.URL.Path); ok {
		r.URL.Path = prefix + model + suffix
		r.URL.RawPath = r.URL.EscapedPath()
		return true
	}

	query := r.URL.Query()
	if _, ok := query["model"]; ok {
		query.Set("model", model)
		r.URL.RawQuery = query.Encode()
		return true
	}
	return false
}

func getModelFromUrl(r *http.Request) string {
	u := *r.URL

	// A tool is priced by its own pseudo model, whatever model the caller names.
	if tool := deepSeekTool(u.Path); tool != "" {
		return "deepseek-" + tool
	}
	if model, ok := googlePathModel(u.Path); ok {
		return model
	}

	query := u.Query()
	if model := normalizeInputModel(query.Get("model")); model != "" {
		return model
	}

	u.RawQuery = ""

	if id, ok := filePathID(u.Path); ok && id == "" {
		return "files"
	}

	switch u.Path {
	case "/v1/audio/translations", "/v1/audio/transcriptions":
		return "whisper-1"
	case "/v1/realtime/client_secrets":
		return "gpt-realtime"
	case "/v1/moderations":
		return "omni-moderation-latest"
	case "/v1/threads":
		return "thread"
	case "/search":
		return "perplexity-search"
	}

	pathParts := strings.Split(u.Path, "/")

	if len(pathParts) >= 4 {
		// /api/v1/...
		if pathParts[1] == "api" && len(pathParts) >= 5 && pathParts[2] == "v1" {
			switch pathParts[3] {
			case "tasks":
				return "dashscope-task"
			}
		}

		// /v1/...
		if pathParts[1] == "v1" {
			switch pathParts[2] {
			case "threads":
				if len(pathParts) >= 5 {
					return pathParts[3]
				}
				return "thread"
			case "engines":
				return pathParts[3]
			case "inference":
				return strings.Join(pathParts[3:], "/")
			}
		}
	}

	return ""
}

func (p *ProxyHandler) changeUserLevel(user *models.User, key *models.Key) {
	if user == nil || key == nil {
		return
	}

	liveUser, found := getMutableUserByID(user.ID, p)
	if !found || liveUser == nil {
		return
	}

	userMu := p.getUserLock(user.ID)
	userMu.Lock()
	defer userMu.Unlock()

	if liveUser.VirtualLevel == key.Level {
		return
	}

	_, allowed := liveUser.AllowLevels[key.Level]
	if allowed && liveUser.Gear > 0 {
		liveUser.Level = key.Level
		liveUser.VirtualLevel = key.Level
	} else if allowed || liveUser.Gear > 0 {
		liveUser.VirtualLevel = key.Level
		p.scheduleLevelResetLocked(liveUser, time.Duration(conf.KeyBack)*time.Minute)
	}

	if user != liveUser {
		user.Level = liveUser.Level
		user.VirtualLevel = liveUser.VirtualLevel
	}
}

// Both installation and expiry take the user lock before timersMu. Stop
// cannot cancel a callback that has already started waiting for that lock.
func (p *ProxyHandler) scheduleLevelResetLocked(user *models.User, duration time.Duration) {
	id := user.ID
	p.timersMu.Lock()
	defer p.timersMu.Unlock()
	if p.closing.Load() {
		return
	}
	timers := p.timers["user"]
	if timers == nil {
		timers = make(map[uint]*time.Timer)
		p.timers["user"] = timers
	}
	if old := timers[id]; old != nil {
		old.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(duration, func() {
		mu := p.getUserLock(id)
		mu.Lock()
		defer mu.Unlock()
		p.timersMu.Lock()
		defer p.timersMu.Unlock()
		if p.timers["user"][id] != timer {
			return
		}
		delete(timers, id)
		user.VirtualLevel = user.Level
	})
	timers[id] = timer
}

func requestAcceptsSSE(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, value := range r.Header.Values("Accept") {
		if strings.Contains(strings.ToLower(value), "text/event-stream") {
			return true
		}
	}
	return false
}

func isStreamRequest(r *http.Request, bodyStream bool) bool {
	if r == nil || r.URL == nil {
		return false
	}
	if bodyStream {
		return true
	}

	// Media type tokens are case-insensitive.  Keep GET/native SSE metadata
	// intact even when a client sends the conventional header in mixed case or
	// across multiple Accept fields; otherwise a headerless upstream response
	// could bypass the incremental usage tracker and identity safeguard.
	if requestAcceptsSSE(r) {
		return true
	}

	if strings.Contains(r.URL.Path, "streamGenerateContent") {
		return true
	}

	return r.URL.Query().Get("stream") == "true" || r.URL.Query().Get("alt") == "sse"
}

func newDecodedBodyReader(reader io.Reader, encoding string) (io.Reader, bool, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "gzip":
		decoded, err := gzip.NewReader(reader)
		if err != nil {
			return nil, false, err
		}
		return decoded, true, nil
	case "deflate":
		decoded, err := zlib.NewReader(reader)
		if err != nil {
			return nil, false, err
		}
		return decoded, true, nil
	case "br":
		return brotli.NewReader(reader), true, nil
	case "zstd":
		// The decoder reserves the window a frame declares before decoding a
		// byte, up to 512 MiB by default. RFC 9659 caps the window of the zstd
		// content coding at 8 MB.
		decoded, err := zstd.NewReader(reader, zstd.WithDecoderMaxWindow(8<<20))
		if err != nil {
			return nil, false, err
		}
		// Decoder.Close returns nothing, so the decoder itself is not an
		// io.Closer and the callers' Close would never reach it. A body that is
		// not read to its end, such as one over the size limit, would then keep
		// the decoder's goroutines and buffers.
		return decoded.IOReadCloser(), true, nil
	default:
		return reader, false, nil
	}
}

func requestContentLengthExceedsLimit(r *http.Request, limit int64) bool {
	return r != nil && r.Method != http.MethodGet && limit > 0 && r.ContentLength > limit
}

// requestBodyPresizeLimit caps the buffer a request's declared length may
// reserve before any of its body has arrived.
const requestBodyPresizeLimit = 1 << 20

// readBoundedRequestBody reads a request body of at most limit bytes; a limit
// of zero or less means no limit. sizeHint is the length the request declares,
// which for a compressed body is only a lower bound. Starting from a buffer of
// that size replaces the twenty-odd reallocations io.ReadAll makes on its way
// to a 200 KB body with one.
func readBoundedRequestBody(reader io.Reader, limit, sizeHint int64) ([]byte, error) {
	if limit > 0 {
		readLimit := limit
		if limit < math.MaxInt64 {
			readLimit++
		}
		reader = io.LimitReader(reader, readLimit)
	}

	var bodyBytes []byte
	var err error
	if sizeHint > 0 {
		// ReadFrom wants bytes.MinRead of room before each read, the last one included.
		buf := bytes.NewBuffer(make([]byte, 0, min(sizeHint, requestBodyPresizeLimit)+bytes.MinRead))
		_, err = buf.ReadFrom(reader)
		bodyBytes = buf.Bytes()
	} else {
		bodyBytes, err = io.ReadAll(reader)
	}
	if limit > 0 && int64(len(bodyBytes)) > limit {
		return nil, errRequestBodyTooLarge
	}
	return bodyBytes, err
}

func (p *ProxyHandler) processBody(r *http.Request, user *models.User, requestN int64, ownerConfig *conf.OwnerConfig) ([]byte, string, string, bool, requestBodyFields, error) {
	defer r.Body.Close()

	if r.Method == "GET" || r.ContentLength == 0 {
		xModel := getModelFromUrl(r)
		yModel := xModel
		if xModel != "" {
			yModel = p.getModelWithConfig(user, xModel, ownerConfig)
			if xModel != yModel {
				rewriteRequestModelURL(r, yModel)
			}
		}
		p.updateUser(user)
		return nil, xModel, yModel, false, requestBodyFields{}, nil
	}

	var needUpdateLength bool = false
	reader, decoded, err := newDecodedBodyReader(r.Body, r.Header.Get("Content-Encoding"))
	if err != nil {
		return nil, "", "", false, requestBodyFields{}, fmt.Errorf("Error creating %s reader: %w", r.Header.Get("Content-Encoding"), err)
	}
	if decoded {
		needUpdateLength = true
		r.Header.Del("Content-Encoding")
		if closer, ok := reader.(io.Closer); ok {
			defer closer.Close()
		}
	}

	bodyBytes, err := readBoundedRequestBody(reader, conf.RequestBodyLimitBytes, r.ContentLength)
	if err != nil {
		if errors.Is(err, errRequestBodyTooLarge) {
			return nil, "", "", false, requestBodyFields{}, err
		}
		return nil, "", "", false, requestBodyFields{}, fmt.Errorf("Error reading request body: %w", err)
	}
	if r.ContentLength != int64(len(bodyBytes)) {
		needUpdateLength = true
	}

	r.Body = io.NopCloser(bytes.NewReader(bodyBytes))

	// One pass over a JSON body serves every later reader. Rewriting the model
	// below leaves the other fields as they are. A body that starts as a JSON
	// object is read as JSON whatever Content-Type it declares; a body not in
	// UTF-8, or naming a field twice, is refused: model permissions, limits and
	// mapping must see the model the upstream decoder will see. No path is exempt:
	// path mapping may still turn any path into an inference endpoint.
	contentType := r.Header.Get("Content-Type")
	multipart := hasMediaType(contentType, "multipart/form-data")
	if !multipart && !readableEncoding(contentType, bodyBytes) {
		return nil, "", "", false, requestBodyFields{}, errUnreadableRequestBody
	}
	jsonBody := !multipart && (hasMediaType(contentType, "application/json") || jsonObjectBody(bodyBytes))
	var fields requestBodyFields
	if jsonBody {
		if fields = scanRequestBodyFields(bodyBytes); fields.ambiguous {
			return nil, "", "", false, requestBodyFields{}, errAmbiguousRequestBody
		}
	}

	var xModel, yModel string
	var stream bool
	urlModel := getModelFromUrl(r)
	_, urlOwnsModel := googlePathModel(r.URL.Path)
	urlOwnsModel = urlOwnsModel || deepSeekTool(r.URL.Path) != ""

	switch {
	case multipart:
		form, err := parseMultipartForm(r, bodyBytes)
		if err != nil {
			return nil, "", "", false, requestBodyFields{}, fmt.Errorf("error parsing multipart form: %w", err)
		}
		defer form.RemoveAll()

		bodyModel := normalizeInputModel(getValue(form, "model", ""))
		xModel = resolveRequestedModel(bodyModel, urlModel, urlOwnsModel)
		// Only DeepSeek parses an uploaded document, and bills it by the page.
		if _, isFiles := filePathID(r.URL.Path); isFiles && isDeepSeekParsePurpose(getValue(form, "purpose", "")) {
			xModel = deepSeekFilesModel
		}

		yModel = p.getModelWithConfig(user, xModel, ownerConfig)
		if xModel != yModel {
			if bodyModel != "" && !urlOwnsModel {
				newBodyBytes, newContentType, err := rewriteMultipartField(bodyBytes, contentType, "model", yModel, true)
				if err != nil {
					return nil, "", "", false, requestBodyFields{}, fmt.Errorf("error rewriting multipart model field: %w", err)
				}
				bodyBytes = newBodyBytes
				r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
				r.Header.Set("Content-Type", newContentType)
				r.Form = nil
				r.PostForm = nil
				r.MultipartForm = nil
				needUpdateLength = true
			} else {
				rewriteRequestModelURL(r, yModel)
			}
		}

	case jsonBody:
		bodyModel := normalizeInputModel(fields.model)
		xModel = resolveRequestedModel(bodyModel, urlModel, urlOwnsModel)

		yModel = p.getModelWithConfig(user, xModel, ownerConfig)
		if xModel != yModel {
			if bodyModel != "" && !urlOwnsModel {
				newBodyBytes, err := sjson.SetBytes(bodyBytes, "model", yModel)
				if err != nil {
					return nil, "", "", false, requestBodyFields{}, fmt.Errorf("error setting model using sjson: %w", err)
				}
				bodyBytes = newBodyBytes
				r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
				needUpdateLength = true
			} else {
				rewriteRequestModelURL(r, yModel)
			}
		}

		stream = isStreamRequest(r, fields.stream)
	default:
		xModel = getModelFromUrl(r)
		yModel = xModel
	}

	if needUpdateLength {
		bodyLen := len(bodyBytes)
		r.ContentLength = int64(bodyLen)
		r.Header.Set("Content-Length", strconv.Itoa(bodyLen))
	}
	p.updateUser(user)

	return bodyBytes, xModel, yModel, stream, fields, nil
}

func (rw *responseWriter) WriteHeader(statusCode int) {
	rw.prepareCapture(statusCode)
	rw.ResponseWriter.WriteHeader(statusCode)
}

func (rw *responseWriter) Write(b []byte) (int, error) {
	if !rw.captureReady {
		rw.prepareCapture(http.StatusOK)
	}

	n, err := rw.ResponseWriter.Write(b)
	// Account for every byte the upstream produced, not only the bytes the
	// client accepted. When the client has gone away the downstream write
	// returns n=0, yet the upstream already generated (and the provider already
	// bills) the tokens in this chunk; feeding only b[:n] would drop the whole
	// in-flight chunk from the settlement estimate.
	if len(b) > 0 {
		switch {
		case rw.captureBody:
			_, _ = rw.body.Write(b)
		case rw.streamTracker != nil:
			rw.streamTracker.WriteChunk(b)
		}
	}
	if err != nil && rw.contextData != nil && rw.contextData.OutlivesClient {
		// The client has gone, the upstream has not: keep reading what it bills.
		return len(b), nil
	}
	return n, err
}

func writeJSONResponse(w http.ResponseWriter, response interface{}) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(response); err != nil {
		http.Error(w, "Error encoding JSON", http.StatusInternalServerError)
		return
	}

	writeJSONBytes(w, buf.Bytes())
}

func writeJSONBytes(w http.ResponseWriter, payload []byte) {
	w.Header().Set("Content-Type", "application/json")
	if _, err := w.Write(payload); err != nil {
		log.Printf("Failed to write JSON response: %v", err)
	}
}

func (rw *responseWriter) Header() http.Header {
	if rw.header != nil {
		return rw.header
	}
	if rw.ResponseWriter != nil {
		return rw.ResponseWriter.Header()
	}
	return http.Header{}
}

func (rw *responseWriter) prepareCapture(statusCode int) {
	if rw.captureReady {
		if rw.statusCode == 0 {
			rw.statusCode = statusCode
		}
		return
	}

	rw.captureReady = true
	rw.statusCode = statusCode
	rw.captureBody = false
	rw.streamTracker = nil

	if !rw.trackUsage || statusCode != http.StatusOK {
		return
	}

	contentType := rw.Header().Get("Content-Type")
	if strings.Contains(contentType, "text/event-stream") && rw.Header().Get("Content-Encoding") == "" {
		rw.streamTracker = newSSEUsageTracker()
		if rw.contextData != nil {
			rw.streamTracker.imageModel.body = rw.contextData.BodyBytes
		}
		return
	}

	rw.captureBody = true
}

func (rw *responseWriter) Flush() {
	if flusher, ok := rw.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

func newResponseWriter(w http.ResponseWriter, trackUsage bool, data *ContextData) *responseWriter {
	rw := responseWriterPool.Get().(*responseWriter)
	rw.ResponseWriter = w
	rw.header = nil
	rw.contextData = data
	rw.statusCode = 0
	rw.trackUsage = trackUsage
	rw.captureBody = false
	rw.captureReady = false
	rw.streamTracker = nil
	rw.body.Reset()
	return rw
}

func releaseResponseWriter(rw *responseWriter) {
	rw.ResponseWriter = nil
	rw.header = nil
	rw.contextData = nil
	rw.statusCode = 0
	rw.trackUsage = false
	rw.captureBody = false
	rw.captureReady = false
	rw.streamTracker = nil
	if rw.body.Cap() > 1024*1024 {
		rw.body = &bytes.Buffer{}
	} else {
		rw.body.Reset()
	}
	responseWriterPool.Put(rw)
}

func detachResponseWriter(rw *responseWriter) *responseWriter {
	if rw == nil {
		return nil
	}

	snapshot := responseWriterPool.Get().(*responseWriter)
	replacementBody := snapshot.body
	if replacementBody == nil {
		replacementBody = &bytes.Buffer{}
	} else {
		replacementBody.Reset()
	}
	snapshot.ResponseWriter = nil
	snapshot.header = rw.Header().Clone()
	snapshot.body = rw.body
	snapshot.contextData = rw.contextData
	snapshot.statusCode = rw.statusCode
	snapshot.trackUsage = rw.trackUsage
	snapshot.captureBody = rw.captureBody
	snapshot.captureReady = rw.captureReady
	snapshot.streamTracker = rw.streamTracker
	// ServeHTTP has completed, so ownership can move to the asynchronous usage
	// worker instead of copying a potentially huge image response. Swap in the
	// snapshot writer's clean pooled buffer for the request writer.
	rw.body = replacementBody
	rw.streamTracker = nil

	return snapshot
}

func (p *ProxyHandler) suspendUser(user *models.User, balance float64) {
	if user == nil {
		return
	}

	liveUser, found := getMutableUserByID(user.ID, p)
	if !found || liveUser == nil {
		return
	}

	userMu := p.getUserLock(user.ID)
	userMu.lockForChange()
	if liveUser.Suspended || userMu.deleted.Load() {
		if user != liveUser {
			user.Suspended = liveUser.Suspended
		}
		userMu.unlockForChange()
		return
	}
	var shared *models.User
	if !conf.SingleMode {
		// A grant may have reached Redis before the notification. Keep the
		// memory lock free during the lookup and include intervening charges.
		userMu.Unlock()
		var err error
		shared, _, err = p.sharedUserForWrite(user.ID)
		if err != nil || shared == nil {
			userMu.persist.Unlock()
			if err != nil {
				log.Printf("failed to verify balance before suspending user %d: %v", user.ID, err)
			}
			return
		}
		userMu.Lock()
		userMu.mergeSharedUsage(liveUser, shared)
	}
	balance = models.CalculateBalance(liveUser.CreditBalance)
	if balance > conf.BalanceLimit {
		userMu.unlockForChange()
		return
	}
	liveUser.Suspended = true
	if user != liveUser {
		user.Suspended = true
	}
	updatedUser := userMu.takeUsageSnapshot(liveUser, shared)
	updatedUser.Suspended = true
	userMu.Unlock()
	if err := p.user.SuspendWithUsage(updatedUser); err != nil {
		if errors.Is(err, repo.ErrUserNotFound) {
			addInvalidUserByID(user.ID, p)
			userMu.persist.Unlock()
			return
		}
		log.Printf("failed to persist suspended user %d: %v", user.ID, err)
	}
	if err := userMu.writeSnapshot(updatedUser); err != nil {
		log.Printf("failed to cache suspended user %d: %v", user.ID, err)
	}
	userMu.persist.Unlock()

	// The other nodes decode a UserChange object, which a bare id is not.
	HandleUserChange(user.ID, p)

	news := &News{
		Title: "Account Suspended",
		Content: fmt.Sprintf(
			"Your API access has been suspended due to low balance.\nBalance: ¥%.2f\nMinimum required: ¥%.2f\nTime: %s",
			balance,
			conf.UserMinBalance,
			time.Now().Format(conf.DisplayFormat),
		),
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(24 * time.Hour),
		CreatedBy: "System",
	}
	newsKey := fmt.Sprintf("news:user:%d", user.ID)
	if err := p.addNews(newsKey, news); err != nil {
		log.Printf("Failed to add suspended news for user %d: %v", user.ID, err)
	}

	SendSuspendedEmail(p, user, balance)
}

type chatBillingQuantities struct {
	InputText   float64
	CachedText  float64
	InputAudio  float64
	CachedAudio float64
	InputImage  float64
	CachedImage float64
	// CacheWrite holds Anthropic-style writes, reported beside the input.
	CacheWrite float64
	// OpenAI-style writes are counted inside the input: 30-minute (or
	// unlabeled) and 12-hour retention.
	InputCacheWrite    float64
	InputCacheWrite12h float64
	OutputText         float64
	OutputAudio        float64
	OutputImage        float64
	Reasoning          float64
}

// resolveChatBillingQuantities normalizes usage totals into non-overlapping
// billable buckets so cached/audio/image tokens are not charged twice.
func resolveChatBillingQuantities(usage *Usage) chatBillingQuantities {
	q := chatBillingQuantities{}
	if usage == nil {
		return q
	}
	syncReasoningFromCompletionDetails(usage)

	q.CacheWrite = usage.CachedDetails["cache_creation_input_tokens"]
	if q.CacheWrite == 0 {
		// Claude normally includes the aggregate. If an intermediary preserves
		// only the TTL breakdown, sum it once and still price every token at the
		// configured unified CacheWrite (1h) rate.
		q.CacheWrite = usage.CachedDetails["cache_creation.ephemeral_5m_input_tokens"] +
			usage.CachedDetails["cache_creation.ephemeral_1h_input_tokens"]
	}
	q.CachedText = usage.CachedDetails["text_tokens"]
	q.CachedAudio = usage.CachedDetails["audio_tokens"]
	q.CachedImage = usage.CachedDetails["image_tokens"]
	if q.CachedText == 0 && q.CachedAudio == 0 && q.CachedImage == 0 {
		if cachedText := usage.CachedDetails["cached_tokens"]; cachedText > 0 {
			q.CachedText = cachedText
		} else {
			q.CachedText = usage.PromptDetails["cached_tokens"]
		}
	}

	q.InputAudio = usage.PromptDetails["audio_tokens"]
	q.InputImage = usage.PromptDetails["image_tokens"]
	if textTokens := usage.PromptDetails["text_tokens"]; textTokens > 0 {
		q.InputText = textTokens
	} else {
		q.InputText = max(usage.Prompt-q.InputAudio-q.InputImage, 0)
	}

	if q.CachedText > 0 {
		q.InputText = max(q.InputText-q.CachedText, 0)
	} else if cacheRead := usage.CachedDetails["cache_read_input_tokens"]; cacheRead > 0 {
		q.CachedText = cacheRead
	}
	if q.CachedAudio > 0 {
		q.InputAudio = max(q.InputAudio-q.CachedAudio, 0)
	}
	if q.CachedImage > 0 {
		q.InputImage = max(q.InputImage-q.CachedImage, 0)
	}
	// OpenAI reports cache writes in input_tokens_details; they are part of the
	// input total, and cached_tokens then counts reads only.
	if write := usage.PromptDetails["cache_write_tokens"]; write > 0 {
		q.InputCacheWrite12h = min(usage.PromptDetails["cache_write_tokens_details.ttl_12h_tokens"], write)
		q.InputCacheWrite = write - q.InputCacheWrite12h
		q.InputText = max(q.InputText-write, 0)
	} else if q.CacheWrite > 0 {
		// codex-cloud preserves Codex lifetimes on Messages. These writes
		// already sit outside input_tokens, so split the aggregate only.
		long, hasLong := usage.CachedDetails["cache_creation.ttl_12h_tokens"]
		_, hasShort := usage.CachedDetails["cache_creation.ttl_30m_tokens"]
		if hasLong || hasShort {
			q.InputCacheWrite12h = min(max(long, 0), q.CacheWrite)
			q.InputCacheWrite = q.CacheWrite - q.InputCacheWrite12h
			q.CacheWrite = 0
		}
	}

	q.Reasoning = usage.Reasoning
	q.OutputAudio = usage.CompletionDetails["audio_tokens"]
	q.OutputImage = usage.CompletionDetails["image_tokens"]
	if textTokens := usage.CompletionDetails["text_tokens"]; textTokens > 0 {
		q.OutputText = textTokens
	} else {
		q.OutputText = max(usage.Completion-q.OutputAudio-q.OutputImage, 0)
	}

	return q
}

func calculateChatCreditUsed(usage *Usage, m ChatModel) float64 {
	if usage == nil || usage.User == nil {
		return 0
	}

	q := resolveChatBillingQuantities(usage)
	if q.OutputImage == 0 &&
		q.OutputAudio == 0 &&
		usage.Completion > 0 &&
		usage.CompletionDetails["text_tokens"] == 0 &&
		m.OutputImage > 0 &&
		m.OutputText == 0 {
		q.OutputImage = usage.Completion
		q.OutputText = 0
	}
	outputText := q.OutputText
	if m.ReasonText > 0 && usage.CompletionDetails["text_tokens"] == 0 && q.Reasoning > 0 {
		outputText = max(outputText-q.Reasoning, 0)
	}

	// CacheWrite is the 30-minute write price, and 12-hour writes cost twice
	// that (2.5x versus 1.25x the input price). Models without a write price
	// bill OpenAI-style writes as ordinary input.
	writeRate, longWriteRate := m.CacheWrite, 2*m.CacheWrite
	if writeRate == 0 {
		writeRate, longWriteRate = m.InputText, m.InputText
	}

	tokenCost := q.InputText*m.InputText +
		q.InputAudio*m.InputAudio +
		q.InputImage*m.InputImage +
		q.CacheWrite*m.CacheWrite +
		q.InputCacheWrite*writeRate +
		q.InputCacheWrite12h*longWriteRate +
		q.CachedText*m.CachedText +
		q.CachedAudio*m.CachedAudio +
		q.CachedImage*m.CachedImage +
		q.Reasoning*m.ReasonText +
		outputText*m.OutputText +
		q.OutputAudio*m.OutputAudio +
		q.OutputImage*m.OutputImage

	unitCost := usage.Find*m.Find +
		usage.PageN*m.Page +
		usage.QueryN*m.Query +
		usage.SizeHigh*m.SizeHigh +
		usage.SizeMedium*m.SizeMedium +
		usage.SizeLow*m.SizeLow

	fastBilling := resolveFastBilling(usage, m)
	return (tokenCost*m.Rates*fastBilling.Multiplier/1000000 + unitCost*m.Rates + m.Call + usage.ImageCost) * usage.User.Rates * usage.User.Factor
}

func calculateAudioCreditUsed(usage *Usage, m AudioModel) float64 {
	if usage == nil || usage.User == nil {
		return 0
	}

	if durationSeconds := usage.PromptDetails["duration_seconds"]; durationSeconds > 0 {
		if usage.Continuation {
			m.Call = 0
		}
		// Paused seconds are included in the reported duration.
		paused := 0.0
		if m.Standby > 0 {
			paused = min(durationSeconds, max(0, usage.PromptDetails["paused_seconds"]))
		}
		minutesCost := ((durationSeconds-paused)*m.Input + paused*m.Standby) / 60
		return (minutesCost + m.Call) * m.Rates * usage.User.Rates * usage.User.Factor
	}
	if m.Unit == "per_minute" {
		return 0 // A minute rate has no token equivalent.
	}

	return (usage.Prompt*m.Input*m.Rates/1000000 + m.Call) * usage.User.Rates * usage.User.Factor
}

// calculateUsageCharge keeps failure status reporting separate from the
// billing decision. Most failed requests retain the historical fallback fee;
// only a terminal carrying authoritative usage opts into normal model pricing.
func calculateUsageCharge(usage *Usage, billingModel string, pricing *EffectivePricing) (creditUsed, modelRates, call float64) {
	if usage.UsageSource == usageSourceUnavailable {
		return 0, 1, 0
	}
	creditUsed = 0.24
	modelRates = 1
	if usage.StatusCode != http.StatusOK && !usage.BillableUsage {
		return creditUsed, modelRates, call
	}
	if usage.videoUsage {
		if m, ok := pricing.VideoPricing[billingModel]; ok {
			call = m.Call
			modelRates = m.Rates
			creditUsed = (usage.VideoCost + m.Call) * modelRates * usage.User.Rates * usage.User.Factor
			return creditUsed, modelRates, call
		}
	}

	if m, ok := pricing.ChatPricing[billingModel]; ok {
		if resolved, applied := resolveChatContextTierPricing(m, usage); applied {
			m = resolved
		}
		call = m.Call
		modelRates = m.Rates
		creditUsed = calculateChatCreditUsed(usage, m)
	} else if m, ok := pricing.ImgPricing[billingModel]; ok {
		call = m.Call
		modelRates = m.Rates
		creditUsed = (usage.ImageCost + m.Call) * modelRates * usage.User.Rates * usage.User.Factor
	} else if m, ok := pricing.VideoPricing[billingModel]; ok {
		call = m.Call
		modelRates = m.Rates
		creditUsed = (usage.VideoCost + m.Call) * modelRates * usage.User.Rates * usage.User.Factor
	} else if m, ok := pricing.AudioPricing[billingModel]; ok {
		call = m.Call
		if usage.Continuation {
			call = 0
		}
		modelRates = m.Rates
		creditUsed = calculateAudioCreditUsed(usage, m)
	} else if m, ok := pricing.CallPricing[billingModel]; ok {
		call = m.Call
		modelRates = m.Rates
		creditUsed = m.Call * modelRates * usage.User.Rates * usage.User.Factor
	} else if m, ok := pricing.RerankPricing[billingModel]; ok {
		call = m.Call
		modelRates = m.Rates
		creditUsed = calculateRerankCreditUsed(usage, m, usage.User)
	} else {
		fields := strings.Split(usage.XModel, ":")
		if len(fields) > 1 && fields[0] == "ft" {
			ft := pricing.FineTuningPricing[fields[1]]
			call = ft.Call
			modelRates = ft.Rates
			creditUsed = ((usage.Prompt*ft.InputText+usage.Completion*ft.OutputText)*modelRates/1000000 + ft.Call) * usage.User.Rates * usage.User.Factor
		} else if _, err := strconv.Atoi(billingModel); err == nil {
			creditUsed = 0.24 * usage.User.Rates * usage.User.Factor
		} else {
			creditUsed = 0.08 * usage.User.Rates * usage.User.Factor
		}
	}
	return creditUsed, modelRates, call
}

func (p *ProxyHandler) handleUsage() {
	// Shard billing by user: a single worker serially doing pricing, usage
	// projection and Redis I/O per record used to cap global throughput, and
	// once usageChan filled up billing silently degraded to the fixed
	// XAPIFee fallback. Records for the same user always land on the same
	// shard, so per-user balance ordering is unchanged.
	shardCount := max(2, min(8, runtime.GOMAXPROCS(0)))
	shards := make([]chan Usage, shardCount)
	shardCap := cap(p.usageChan)/shardCount + 1
	var shardWorkers sync.WaitGroup
	shardWorkers.Add(len(shards))
	for i := range shards {
		shards[i] = make(chan Usage, shardCap)
		go func(usages <-chan Usage) {
			defer shardWorkers.Done()
			p.usageShardWorker(usages)
		}(shards[i])
	}

	for usage := range p.usageChan {
		if usage.flush != nil {
			// flush is a full barrier: broadcast to every shard and wait for
			// each to drain before acknowledging. A timed-out caller cancels
			// both broadcast and acknowledgement waits so one blocked shard
			// cannot permanently stop the central dispatcher.
			acks := make([]chan struct{}, 0, len(shards))
			canceled := false
			for _, shard := range shards {
				ack := make(chan struct{})
				select {
				case shard <- Usage{flush: ack}:
					acks = append(acks, ack)
				case <-usage.flushCancel:
					canceled = true
				}
				if canceled {
					break
				}
			}
			if !canceled {
				for _, ack := range acks {
					select {
					case <-ack:
					case <-usage.flushCancel:
						canceled = true
					}
					if canceled {
						break
					}
				}
			}
			close(usage.flush)
			continue
		}
		if usage.Date == "" || usage.Month == "" {
			stampUsagePeriod(&usage, time.Now())
		}
		shard := 0
		if usage.User != nil {
			shard = int(usage.User.ID % uint(shardCount))
		}
		shards[shard] <- usage
	}
	for _, shard := range shards {
		close(shard)
	}
	shardWorkers.Wait()
}

func stampUsagePeriod(usage *Usage, at time.Time) {
	if usage == nil {
		return
	}
	if usage.Date == "" {
		usage.Date = at.Format(conf.DateFormat)
	}
	if usage.Month == "" {
		usage.Month = at.Format(conf.MonthFormat)
	}
}

func dailyUsageBaselineStateReady(state *dailyUsageBaselineState) bool {
	if state == nil || state.ready == nil {
		return false
	}
	select {
	case <-state.ready:
		return true
	default:
		return false
	}
}

func dailyUsageBaselineStateSucceeded(state *dailyUsageBaselineState) bool {
	return dailyUsageBaselineStateReady(state) && state.err == nil
}

func (p *ProxyHandler) dailyUsageBaselineRetryDelay(failures int) time.Duration {
	if p != nil && p.dailyUsageBaselineBackoff != nil {
		delay := p.dailyUsageBaselineBackoff(failures)
		if delay < 0 {
			return 0
		}
		return delay
	}
	if failures < 1 {
		failures = 1
	}
	delay := dailyUsageBaselineRetryBase
	for attempt := 1; attempt < failures && delay < dailyUsageBaselineRetryMax; attempt++ {
		if delay >= dailyUsageBaselineRetryMax/2 {
			return dailyUsageBaselineRetryMax
		}
		delay *= 2
	}
	return min(delay, dailyUsageBaselineRetryMax)
}

// claimDailyUsageBaseline returns the current state and whether the caller
// owns a new load attempt. Completed failures remain in the map until their
// backoff expires, preventing a Redis outage from turning each usage record
// into another synchronous HGET.
func (p *ProxyHandler) claimDailyUsageBaseline(date string, now time.Time, force bool) (*dailyUsageBaselineState, bool, error) {
	if p == nil || date == "" {
		return nil, false, errDailyUsageBaselineUnconfirmed
	}
	for {
		actual, loaded := p.dailyUsageBaselines.Load(date)
		if !loaded {
			candidate := &dailyUsageBaselineState{ready: make(chan struct{})}
			actual, loaded = p.dailyUsageBaselines.LoadOrStore(date, candidate)
			if !loaded {
				return candidate, true, nil
			}
		}

		state, ok := actual.(*dailyUsageBaselineState)
		if !ok || state == nil {
			return nil, false, errDailyUsageBaselineUnconfirmed
		}
		if !dailyUsageBaselineStateReady(state) || state.err == nil {
			return state, false, nil
		}
		if !force && now.Before(state.retryAt) {
			p.scheduleDailyUsageBaselineRetry(date, state)
			return state, false, nil
		}

		next := &dailyUsageBaselineState{
			ready:    make(chan struct{}),
			failures: state.failures,
		}
		if p.dailyUsageBaselines.CompareAndSwap(date, state, next) {
			return next, true, nil
		}
	}
}

func (p *ProxyHandler) completeDailyUsageBaselineFailure(date string, state *dailyUsageBaselineState, cause error) error {
	state.failures++
	state.retryAt = time.Now().Add(p.dailyUsageBaselineRetryDelay(state.failures))
	state.err = fmt.Errorf("%w: %w", errDailyUsageBaselineUnconfirmed, cause)
	close(state.ready)
	p.scheduleDailyUsageBaselineRetry(date, state)
	return state.err
}

func (p *ProxyHandler) loadDailyUsageBaseline(ctx context.Context, date string, state *dailyUsageBaselineState) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if conf.Redis == nil {
		return p.completeDailyUsageBaselineFailure(date, state, errors.New("Redis is unavailable"))
	}
	totalUsage, err := conf.Redis.HGetContext(ctx, "Usage", date)
	parsed := 0.0
	if errors.Is(err, redis.Nil) {
		err = nil
	} else if err == nil {
		parsed, err = strconv.ParseFloat(totalUsage, 64)
		if err == nil && (math.IsNaN(parsed) || math.IsInf(parsed, 0)) {
			err = fmt.Errorf("non-finite daily usage baseline %q", totalUsage)
		}
	}
	if err != nil {
		return p.completeDailyUsageBaselineFailure(date, state, err)
	}

	// Date-aware Add preserves charges that arrived while Redis was loading.
	// Historical Redis totals are already persisted and must not be treated as
	// late deltas, otherwise flushPastDailyUsageDeltas would count them twice.
	p.applyDailyUsageBaselineForDate(date, parsed, state)
	close(state.ready)
	return nil
}

func waitDailyUsageBaselineContext(ctx context.Context, value interface{}) error {
	state, ok := value.(*dailyUsageBaselineState)
	if !ok || state == nil || state.ready == nil {
		return errDailyUsageBaselineUnconfirmed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-state.ready:
		return state.err
	}
}

// mergeDailyUsageBaseline is the blocking compatibility entry point used at
// startup and by focused callers. Ordinary accounting paths use the trigger
// below so Redis latency never returns to a forwarding goroutine.
func (p *ProxyHandler) mergeDailyUsageBaseline(date string) error {
	return p.mergeDailyUsageBaselineContext(context.Background(), date)
}

func (p *ProxyHandler) mergeDailyUsageBaselineContext(ctx context.Context, date string) error {
	if value, ok := p.dailyUsageBaselines.Load(date); ok {
		if state, ok := value.(*dailyUsageBaselineState); ok && dailyUsageBaselineStateSucceeded(state) {
			return nil
		}
	}
	state, leader, err := p.claimDailyUsageBaseline(date, time.Now(), false)
	if err != nil {
		return err
	}
	if leader {
		return p.loadDailyUsageBaseline(ctx, date, state)
	}
	return waitDailyUsageBaselineContext(ctx, state)
}

// mergeDailyUsageBaselineForcedContext bypasses a retained retry delay for
// FinalCheckpoint. A currently running load is still shared and awaited; it
// is never replaced underneath its owner.
func (p *ProxyHandler) mergeDailyUsageBaselineForcedContext(ctx context.Context, date string) error {
	if value, ok := p.dailyUsageBaselines.Load(date); ok {
		if state, ok := value.(*dailyUsageBaselineState); ok && dailyUsageBaselineStateSucceeded(state) {
			return nil
		}
	}
	state, leader, err := p.claimDailyUsageBaseline(date, time.Now(), true)
	if err != nil {
		return err
	}
	if leader {
		return p.loadDailyUsageBaseline(ctx, date, state)
	}
	return waitDailyUsageBaselineContext(ctx, state)
}

// triggerDailyUsageBaseline starts at most one load for a date and returns
// immediately. Failed states keep a single scheduled retry; shutdown closes
// the start gate before FinalCheckpoint waits for already-started loads.
func (p *ProxyHandler) triggerDailyUsageBaseline(date string) {
	if p == nil || date == "" {
		return
	}
	if value, ok := p.dailyUsageBaselines.Load(date); ok {
		if state, ok := value.(*dailyUsageBaselineState); ok {
			if !dailyUsageBaselineStateReady(state) || state.err == nil {
				return
			}
			if time.Now().Before(state.retryAt) {
				p.scheduleDailyUsageBaselineRetry(date, state)
				return
			}
		}
	}
	// Claiming the state and registering the worker share the shutdown gate.
	// FinalCheckpoint can therefore never observe an empty WaitGroup between a
	// successful claim and its Add, nor can shutdown strand a fresh loading
	// state behind a synthetic backoff failure.
	p.dailyUsageBaselineWorkersMu.Lock()
	defer p.dailyUsageBaselineWorkersMu.Unlock()
	if p.closing.Load() {
		return
	}
	state, leader, err := p.claimDailyUsageBaseline(date, time.Now(), false)
	if err != nil || !leader {
		return
	}
	p.dailyUsageBaselineWorkers.Add(1)
	go func() {
		defer p.dailyUsageBaselineWorkers.Done()
		ctx, cancel := context.WithTimeout(context.Background(), dailyUsageBaselineLoadTimeout)
		defer cancel()
		_ = p.loadDailyUsageBaseline(ctx, date, state)
	}()
}

func (p *ProxyHandler) scheduleDailyUsageBaselineRetry(date string, state *dailyUsageBaselineState) {
	if p == nil || state == nil || state.err == nil || conf.Redis == nil || p.closing.Load() {
		return
	}
	if !state.retryScheduled.CompareAndSwap(false, true) {
		return
	}
	delay := time.Until(state.retryAt)
	if delay < 0 {
		delay = 0
	}

	p.dailyUsageBaselineWorkersMu.Lock()
	if p.closing.Load() {
		p.dailyUsageBaselineWorkersMu.Unlock()
		state.retryScheduled.Store(false)
		return
	}
	stop := p.dailyUsageBaselineRetryStopSignal()
	p.dailyUsageBaselineWorkers.Add(1)
	p.dailyUsageBaselineWorkersMu.Unlock()

	go func() {
		defer p.dailyUsageBaselineWorkers.Done()
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-stop:
			state.retryScheduled.Store(false)
			return
		}
		state.retryScheduled.Store(false)
		if p.closing.Load() {
			return
		}
		actual, ok := p.dailyUsageBaselines.Load(date)
		if !ok || actual != state {
			return
		}
		p.triggerDailyUsageBaseline(date)
	}()
}

func (p *ProxyHandler) usageShardWorker(usages <-chan Usage) {
	for usage := range usages {
		if usage.flush != nil {
			close(usage.flush)
			continue
		}
		if usage.User == nil {
			log.Printf("discarding usage record without user")
			continue
		}
		billingModel := resolveTrackedBillingModel(usage.User.OID, usage.XModel, usage.YModel, usage.ResponseModel)
		pricing := getEffectivePricing(usage.User.OID)

		p.triggerDailyUsageBaseline(usage.Date)
		creditUsed, modelRates, call := calculateUsageCharge(&usage, billingModel, pricing)
		p.addDailyUsageForDate(usage.Date, creditUsed)

		// Count completed upstream work globally even if the account was
		// deleted. Never turn an old request snapshot back into an account.
		id := usage.User.ID
		userMu := p.getUserLock(id)
		if userMu.deleted.Load() {
			continue
		}
		runtimeUser, found := getMutableUserByID(id, p)
		if !found {
			continue
		}

		// Log projection and balance reminders only need top-level figures;
		// the full per-model deep copy was pure GC pressure here.
		dailyUsage := p.usage.GetUserUsageTopLevel(conf.Redis, usage.User.ID, usage.Date)
		monthlyCreditUsed, monthlyRequests := p.usage.GetUserUsageTotals(conf.Redis, usage.User.ID, usage.Month)

		var fmtStatus string
		if usage.StatusCode != http.StatusOK {
			fmtStatus = fmt.Sprintf("\033[0;91m %d\033[0m", usage.StatusCode)
		}

		if conf.UserFilter {
			limitModel := usage.LimitModel
			if limitModel == "" {
				// incrUserTokenUsage counts a model only when it has a limit, so
				// YModel needs no limit lookup here.
				limitModel = usage.YModel
			}
			p.incrUserTokenUsage(&usage, limitModel)
		}

		usageUpdate := buildRequestUsageUpdate(&usage, billingModel, creditUsed)
		p.rememberSessionUsage(&usage)

		userMu.Lock()
		if userMu.deleted.Load() {
			userMu.Unlock()
			continue
		}
		usageUpdate.UserDeleted = &userMu.deleted
		userMu.recordCharge(creditUsed, usage.FundingSource)
		runtimeUser.VirtualLevel = usage.User.VirtualLevel
		runtimeUser.CreditUsed += creditUsed
		runtimeUser.CreditBalance = models.UpdateBalanceByFunding(runtimeUser.CreditBalance, -creditUsed, "Deduction", usage.FundingSource)
		usage.User = cloneUserScalars(runtimeUser)
		shouldUpdate := usage.User.Requests%(conf.StatsInterval*10) == 0 || conf.SyncEnable
		if shouldUpdate && conf.SingleMode {
			runtimeUser.UpdatedAt = time.Now()
		}
		userMu.Unlock()
		p.usage.Updates <- usageUpdate
		balance := models.CalculateBalance(usage.User.CreditBalance)
		totalDailyUsage := usersDailyUsage.Load()
		logProjection := projectUsageLogProjection(dailyUsage, monthlyCreditUsed, monthlyRequests, usageUpdate, totalDailyUsage)
		p.noteEstimatedUsage(&usage, creditUsed, logProjection.daily.CreditUsed)
		if balance > conf.BalanceLimit {
			if shouldSendBalanceReminder(balance, conf.UserMinBalance, logProjection.daily.CreditUsed) {
				SendBalanceEmail(p, usage.User, balance)
			}
		} else {
			p.suspendUser(usage.User, balance)
		}

		if shouldUpdate {
			p.userChan <- userItem{ID: id}
		}

		zModel := usage.YModel
		if usage.XModel != usage.YModel {
			zModel = strings.Join([]string{usage.XModel, "->", usage.YModel}, " ")
		}

		log.Printf("\033[1;95mModel:\033[0m\033[1;97m %s\033[0m%s stream: \033[0;97m%t\033[0m %s %s Prompt: %.0f Completion: %.0f Reasoning: %.0f ImageN: %.0f Find: %.0f PageN: %.0f QueryN: %.0f Call: %g ModelRates: %g Rates: %g Factor: %g Usage: ¥%.7f Used: ¥%.7f TPD: %.0f Day/Month: ¥\033[0;97m%.7f\033[0m/¥%.7f %.2f%% %d/%d %.2f%% %d [\033[0m\033[0;97m %d %s %d.%d %d->%d \033[0;92m%.2f\033[0m ] \033[0;93m%.3f\033[0m \033[0;92m%.3f\033[0m \033[0;96m%.2f%%\033[0m%s", zModel, fmtStatus, usage.Stream, usage.ProxyTime, usage.ResponseTime, usage.Prompt, usage.Completion, usage.Reasoning, usage.ImageN, usage.Find, usage.PageN, usage.QueryN, call, modelRates, usage.User.Rates, usage.User.Factor, creditUsed, usage.User.CreditUsed, logProjection.dailyTokenSummary.ProcessedTotal, logProjection.daily.CreditUsed, logProjection.monthlyCreditUsed, logProjection.usagePercentage, logProjection.daily.Requests, logProjection.monthlyRequests, logProjection.requestPercentage, usage.RequestN, usage.User.Role, usage.User.Name, usage.User.PID, usage.User.ID, usage.Level, usage.KeyID, balance, logProjection.daily.CreditUsed, totalDailyUsage, logProjection.dailyCostShare, usageLogSuffix(&usage))
	}
}

func shouldCalculateResponseUsage(statusCode int, r *http.Request) bool {
	return statusCode == http.StatusOK || isSuccessfulVideoGeneration(statusCode, r)
}

func imageUsageFromPayload(payload map[string]interface{}) *Usage {
	usage := &Usage{
		PromptDetails:     make(map[string]float64),
		CompletionDetails: make(map[string]float64),
		CachedDetails:     make(map[string]float64),
	}
	applyUsagePayload(usage, payload)
	return usage
}

func isUsableDirectImageUsage(usage *Usage) bool {
	if usage == nil || usage.Prompt < 0 || usage.Completion < 0 ||
		(usage.Prompt <= 0 && usage.Completion <= 0) ||
		math.IsNaN(usage.Prompt) || math.IsInf(usage.Prompt, 0) ||
		math.IsNaN(usage.Completion) || math.IsInf(usage.Completion, 0) ||
		!hasImageAPITokenDetails(usage) {
		return false
	}
	for _, details := range []map[string]float64{usage.PromptDetails, usage.CompletionDetails, usage.CachedDetails} {
		for _, value := range details {
			if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
				return false
			}
		}
	}
	return true
}

type directImageUsageResponse struct {
	Model string                 `json:"model,omitempty"`
	Usage map[string]interface{} `json:"usage,omitempty"`
	// Empty structs let encoding/json count returned images while skipping large
	// b64_json/url fields instead of materializing them for billing.
	Data []struct{} `json:"data,omitempty"`
}

func parseDirectImageResponseUsage(rw *responseWriter, bodyBytes []byte, usage *Usage) (bool, error) {
	if rw == nil || usage == nil || len(bodyBytes) == 0 {
		return false, nil
	}
	var response directImageUsageResponse
	if rw.Header().Get("Content-Encoding") == "" {
		// Unmarshal into a usage-only struct. Unknown data[].b64_json is scanned
		// but never materialized as a Go string or RawMessage.
		if err := json.Unmarshal(bodyBytes, &response); err != nil {
			return false, fmt.Errorf("image usage JSON decode error: %w", err)
		}
	} else {
		reader, err := decodeBodyBytes(rw, bodyBytes)
		if err != nil {
			return false, fmt.Errorf("image usage decode error: %w", err)
		}
		defer func() {
			if closer, ok := reader.(io.Closer); ok {
				_ = closer.Close()
			}
		}()
		if err := json.NewDecoder(reader).Decode(&response); err != nil {
			return false, fmt.Errorf("image usage JSON decode error: %w", err)
		}
	}
	if len(response.Data) > 0 {
		usage.ImageN = float64(len(response.Data))
	}
	if response.Usage == nil {
		return false, nil
	}
	probe := imageUsageFromPayload(response.Usage)
	if !isUsableDirectImageUsage(probe) || probe.Completion <= 0 {
		return false, nil
	}
	if response.Model != "" {
		usage.ResponseModel = response.Model
	}
	applyUsagePayload(usage, response.Usage)
	return true, nil
}

func (p *ProxyHandler) calculateUsage(rw *responseWriter, r *http.Request, stream bool, user *models.User, requestBody, bodyBytes []byte, secretKey, xModel, yModel string, requestN int64, proxyTime, responseTime time.Duration, level int) (Usage, error) {
	usage := Usage{
		SecretKey:         secretKey,
		XModel:            xModel,
		YModel:            yModel,
		User:              user,
		RequestN:          requestN,
		ProxyTime:         proxyTime,
		ResponseTime:      responseTime,
		Level:             level,
		StatusCode:        rw.statusCode,
		Stream:            stream,
		CachedDetails:     make(map[string]float64),
		PromptDetails:     make(map[string]float64),
		CompletionDetails: make(map[string]float64),
	}
	if data := requestContextData(r); data != nil && data.ForwardedSpeed != nil {
		usage.RequestedSpeed = *data.ForwardedSpeed
	} else {
		usage.RequestedSpeed = requestedSpeedFromBody(requestBody)
	}
	pricing := getEffectivePricing(user.OID)
	if isDeepSeekEndpointModel(yModel) {
		applyDeepSeekToolUsage(&usage, rw, requestBody, bodyBytes)
		return usage, nil
	}
	if r != nil && r.URL != nil && isDirectVideoGenerationPath(r.URL.Path) {
		if model, ok := pricing.VideoPricing[yModel]; ok {
			return calculateVideoUsage(requestBody, &usage, model)
		}
	}

	if r != nil && r.URL != nil && isDirectImageAPIPath(r.URL.Path) {
		if _, chatPriced := pricing.ChatPricing[yModel]; !chatPriced {
			if _, requestPriced := pricing.ImgPricing[yModel]; requestPriced {
				return calculateImageUsage(r, requestBody, &usage)
			}
		}

		if exact, err := parseDirectImageResponseUsage(rw, bodyBytes, &usage); exact {
			if usage.ImageN == 0 {
				usage.ImageN = 1
			}
			return usage, nil
		} else if err != nil {
			if applyDirectImageAPIUsageFallback(r, requestBody, &usage) {
				return usage, nil
			}
			return usage, err
		}
		if applyDirectImageAPIUsageFallback(r, requestBody, &usage) {
			return usage, nil
		}
		return usage, fmt.Errorf("image response did not contain usable accounting metadata")
	}

	if _, ok := pricing.ChatPricing[yModel]; ok {
		p.prepareChatUsage(&usage, r, requestBody)
		calculated, err := calculateChatUsage(rw, stream, requestBody, bodyBytes, &usage)
		return calculated, err
	} else if _, ok := pricing.ImgPricing[yModel]; ok {
		return calculateImageUsage(r, requestBody, &usage)
	} else if _, ok := pricing.VideoPricing[yModel]; ok {
		return usage, fmt.Errorf("video model requires the videos generation endpoint")
	} else if _, ok := pricing.AudioPricing[yModel]; ok {
		return calculateAudioUsage(r, requestBody, &usage)
	} else if _, ok := pricing.CallPricing[yModel]; ok {
		return usage, nil
	} else if _, ok := pricing.RerankPricing[yModel]; ok {
		return calculateRerankUsage(rw, requestBody, bodyBytes, &usage)
	} else {
		p.prepareChatUsage(&usage, r, requestBody)
		calculated, err := calculateChatUsage(rw, stream, requestBody, bodyBytes, &usage)
		return calculated, err
	}
}

func calculateRerankUsage(rw *responseWriter, requestBody, bodyBytes []byte, usage *Usage) (Usage, error) {
	reader, err := decodeBodyBytes(rw, bodyBytes)
	if err != nil {
		usage.Prompt = estimateRequestBodyFallbackTokens(requestBody)
		return *usage, fmt.Errorf("Decode error: %w", err)
	}
	defer func() {
		if closer, ok := reader.(io.Closer); ok {
			closer.Close()
		}
	}()

	var responseBody map[string]interface{}
	if err := json.NewDecoder(reader).Decode(&responseBody); err != nil {
		usage.Prompt = estimateRequestBodyFallbackTokens(requestBody)
		return *usage, fmt.Errorf("JSON decode error: %w", err)
	}

	if usageData, ok := responseBody["usage"].(map[string]interface{}); ok {
		applyRerankUsageData(usageData, usage)
		return *usage, nil
	}

	var requestBodyMap map[string]interface{}
	if err := json.Unmarshal(requestBody, &requestBodyMap); err == nil {
		if input, ok := requestBodyMap["input"].(map[string]interface{}); ok {
			totalLength := 0
			if query, ok := input["query"].(string); ok {
				totalLength += len(query)
			}
			if documents, ok := input["documents"].([]interface{}); ok {
				for _, doc := range documents {
					switch docVal := doc.(type) {
					case string:
						totalLength += len(docVal)
					case map[string]interface{}:
						for _, field := range []string{"text", "image", "video"} {
							if v, ok := docVal[field].(string); ok {
								totalLength += len(v)
							}
						}
					}
				}
			}
			usage.Prompt = float64(totalLength)
			return *usage, nil
		}
	}

	usage.Prompt = estimateRequestBodyFallbackTokens(requestBody)
	return *usage, nil
}

func applyRerankUsageData(usageData map[string]interface{}, usage *Usage) {
	if usageData == nil || usage == nil {
		return
	}

	// Rerank providers vary; normalize into text/image breakdown when possible.
	inputTokens := getValue(usageData, "input_tokens", 0.0)
	imageTokens := getValue(usageData, "image_tokens", 0.0)
	totalTokens := getValue(usageData, "total_tokens", 0.0)

	if inputTokens > 0 {
		usage.PromptDetails["text_tokens"] = inputTokens
	}
	if imageTokens > 0 {
		usage.PromptDetails["image_tokens"] = imageTokens
	}

	if totalTokens > 0 {
		usage.Prompt = totalTokens
		// Fill missing modality tokens when provider returns partial data.
		if usage.PromptDetails["text_tokens"] == 0 && usage.PromptDetails["image_tokens"] > 0 {
			usage.PromptDetails["text_tokens"] = max(totalTokens-usage.PromptDetails["image_tokens"], 0)
		}
		if usage.PromptDetails["image_tokens"] == 0 && usage.PromptDetails["text_tokens"] > 0 {
			usage.PromptDetails["image_tokens"] = max(totalTokens-usage.PromptDetails["text_tokens"], 0)
		}
		// If provider only returns total_tokens, attribute it to text by default.
		if usage.PromptDetails["text_tokens"] == 0 && usage.PromptDetails["image_tokens"] == 0 {
			usage.PromptDetails["text_tokens"] = totalTokens
		}
		return
	}

	if usage.PromptDetails["text_tokens"] > 0 || usage.PromptDetails["image_tokens"] > 0 {
		usage.Prompt = usage.PromptDetails["text_tokens"] + usage.PromptDetails["image_tokens"]
	}
}

func calculateRerankCreditUsed(usage *Usage, pricing RerankModel, user *models.User) float64 {
	if usage == nil || user == nil {
		return 0
	}

	modelRates := pricing.Rates
	inputText := usage.Prompt
	if usage.PromptDetails["text_tokens"] > 0 {
		inputText = usage.PromptDetails["text_tokens"]
	}
	inputImage := 0.0
	if usage.PromptDetails["image_tokens"] > 0 {
		inputImage = usage.PromptDetails["image_tokens"]
	}

	var creditUsed float64
	if pricing.InputText > 0 || pricing.InputImage > 0 {
		creditUsed = ((inputText*pricing.InputText+inputImage*pricing.InputImage)*modelRates/1000000 + pricing.Call) * user.Rates * user.Factor
		return creditUsed
	}

	inputCostPerM := pricing.Input
	creditUsed = ((inputText+inputImage)*inputCostPerM*modelRates/1000000 + pricing.Call) * user.Rates * user.Factor
	return creditUsed
}

func calculateChatUsage(rw *responseWriter, stream bool, requestBody, bodyBytes []byte, usage *Usage) (Usage, error) {
	if !stream && strings.Contains(rw.Header().Get("Content-Type"), "text/event-stream") {
		stream = true
	}
	usage.Stream = stream
	if stream {
		if rw.streamTracker != nil {
			return settleChatStreamUsage(rw.streamTracker, requestBody, usage), nil
		}

		return handleEventStreamResponse(rw, requestBody, bodyBytes, usage)
	} else {
		return handleJSONResponse(rw, requestBody, bodyBytes, usage)
	}
}

func calculateAudioUsage(r *http.Request, requestBody []byte, usage *Usage) (Usage, error) {
	var requestBodyMap map[string]interface{}
	if err := json.Unmarshal(requestBody, &requestBodyMap); err == nil {
		if input, ok := requestBodyMap["input"].(string); ok {
			usage.Prompt = float64(len(input))
		} else {
			usage.Prompt = estimateRequestBodyFallbackTokens(requestBody)
		}
	} else {
		usage.Prompt = estimatePositiveLengthFallbackTokens(r.ContentLength)
	}
	return *usage, nil
}

func estimateRequestBodyFallbackTokens(requestBody []byte) float64 {
	return estimatePositiveLengthFallbackTokens(int64(len(requestBody)))
}

func estimatePositiveLengthFallbackTokens(length int64) float64 {
	if length <= 0 {
		return 0
	}
	tokens := math.Floor(float64(length) / 10)
	if tokens < 1 {
		return 1
	}
	return tokens
}

func applyImageGenerationRequestFallback(usage *Usage, requestBody []byte) bool {
	if usage == nil || usage.CompletionDetails["image_count"] <= 0 {
		return false
	}

	spec, ok := imageGenerationToolSpecFromRequest(requestBody)
	if !ok {
		return false
	}

	// Text usage is settled afterwards like any chat response, so a missing
	// prompt count gets the same text and session-aware estimate.
	applyImageGenerationToolBilling(usage, spec)
	return true
}

func imageGenerationModelFromRequest(requestBody []byte) string {
	spec, ok := imageGenerationToolSpecFromRequest(requestBody)
	if !ok {
		return ""
	}
	return spec.model
}

// requestImageModel is the model that the image_generation tool of a request
// declares, read from the request body the first time a response needs it.
// Only an image generation item that reports no token count asks, and decoding
// a request body costs about a millisecond and half a megabyte of garbage per
// 200 KB, which a streaming response would otherwise pay before its first byte.
type requestImageModel struct {
	body     []byte
	model    string
	resolved bool
}

func (m *requestImageModel) resolve() string {
	if m == nil {
		return ""
	}
	if !m.resolved {
		m.model, m.resolved = imageGenerationModelFromRequest(m.body), true
	}
	return m.model
}

type imageGenerationToolSpec struct {
	model   string
	quality string
	size    string
}

func defaultImageGenerationToolSpec() imageGenerationToolSpec {
	return imageGenerationToolSpec{
		model:   gptImage2Model,
		quality: "medium",
		size:    "1024x1024",
	}
}

func imageGenerationToolSpecFromRequest(requestBody []byte) (imageGenerationToolSpec, bool) {
	var requestBodyMap map[string]interface{}
	if err := json.Unmarshal(requestBody, &requestBodyMap); err != nil {
		return imageGenerationToolSpec{}, false
	}

	if tools, ok := requestBodyMap["tools"].([]interface{}); ok {
		for _, rawTool := range tools {
			tool, ok := rawTool.(map[string]interface{})
			if !ok {
				continue
			}
			if toolType, _ := tool["type"].(string); toolType != "image_generation" {
				continue
			}
			spec := defaultImageGenerationToolSpec()
			spec.model = firstNonEmpty(getStringValue(tool, "model"), spec.model)
			spec.quality = firstNonEmpty(getStringValue(tool, "quality"), spec.quality)
			spec.size = firstNonEmpty(getStringValue(tool, "size"), spec.size)
			return spec, true
		}
	}

	return imageGenerationToolSpec{}, false
}

func applyImageGenerationToolBilling(usage *Usage, spec imageGenerationToolSpec) {
	if usage == nil || usage.CompletionDetails == nil || usage.ImageCost > 0 {
		return
	}

	imageCount := usage.CompletionDetails["image_count"]
	if imageCount <= 0 {
		return
	}

	outputTokens := usage.CompletionDetails["image_generation_output_tokens"]
	if outputTokens <= 0 {
		if !imageModelHasTokenFallback(spec.model) {
			return
		}
		outputTokens = estimateGPTImage2OutputTokens(spec.quality, spec.size) * imageCount
		usage.CompletionDetails["image_generation_output_tokens"] = outputTokens
	}
	if outputTokens <= 0 {
		return
	}

	usage.ImageCost = calculateImageGenerationOutputCost(usage, outputTokens, spec.model)
}

func calculateImageGenerationOutputCost(usage *Usage, outputTokens float64, imageModel string) float64 {
	if outputTokens <= 0 {
		return 0
	}

	oid := uint(0)
	if usage != nil && usage.User != nil {
		oid = usage.User.OID
	}
	pricing := getEffectivePricing(oid)
	if pricing == nil {
		return 0
	}
	model, ok := pricing.ChatPricing[imagePricingModel(imageModel)]
	if !ok || model.OutputImage <= 0 {
		return 0
	}
	return outputTokens * model.OutputImage * model.Rates / 1000000
}

type directImageAPIUsageSpec struct {
	prompt  string
	n       int
	quality string
	size    string
}

func applyDirectImageAPIUsageFallback(r *http.Request, requestBody []byte, usage *Usage) bool {
	if usage == nil || r == nil || r.URL == nil {
		return false
	}
	if !isDirectImageAPIPath(r.URL.Path) || !isGPTImageModel(usage.YModel) {
		return false
	}
	// Exact upstream/accounting token details always win. Check before parsing
	// JSON or multipart input so large image edits are not decoded a second time
	// merely to discover that no fallback is needed.
	if hasImageAPITokenDetails(usage) {
		if usage.ImageN == 0 {
			// Direct image endpoints return at least one image on a successful
			// response. Paired accounting and the usage-only response decoder set
			// the exact count when it is available.
			usage.ImageN = 1
		}
		return false
	}
	// Use the routed model, not the caller's model before mapping. In particular,
	// a GPT Image 2 request mapped to Sunburst/Flare cannot use the old estimator.
	if !imageModelHasTokenFallback(usage.YModel) {
		return false
	}
	spec, ok := parseDirectImageAPIUsageSpec(r, requestBody)
	if !ok {
		return false
	}
	outputCount := spec.n
	if usage.ImageN > 0 {
		outputCount = int(usage.ImageN)
	}
	if outputCount < 1 {
		outputCount = 1
	}
	if float64(outputCount) > usage.ImageN {
		usage.ImageN = float64(outputCount)
	}
	outputImageTokens := estimateGPTImage2OutputTokens(spec.quality, spec.size) * float64(outputCount)
	if outputImageTokens <= 0 {
		return false
	}
	inputTextTokens := estimateStringTokens(spec.prompt)

	usage.Prompt = inputTextTokens
	usage.Completion = outputImageTokens
	usage.Reasoning = 0
	usage.PromptDetails = map[string]float64{
		"image_tokens": 0,
		"text_tokens":  inputTextTokens,
	}
	usage.CompletionDetails = map[string]float64{
		"image_tokens": outputImageTokens,
	}
	usage.CachedDetails = map[string]float64{}
	return true
}

func isDirectImageAPIPath(requestPath string) bool {
	requestPath = strings.TrimRight(requestPath, "/")
	return strings.HasSuffix(requestPath, "/images/generations") || strings.HasSuffix(requestPath, "/images/edits")
}

func isDirectVideoGenerationPath(requestPath string) bool {
	return classifyVideoRoute(http.MethodPost, requestPath).kind == videoRouteCreate
}

func hasImageAPITokenDetails(usage *Usage) bool {
	if usage == nil {
		return false
	}
	if _, ok := usage.PromptDetails["text_tokens"]; ok {
		return true
	}
	if _, ok := usage.PromptDetails["image_tokens"]; ok {
		return true
	}
	return false
}

func parseDirectImageAPIUsageSpec(r *http.Request, requestBody []byte) (directImageAPIUsageSpec, bool) {
	spec := directImageAPIUsageSpec{
		n:       1,
		quality: "medium",
		size:    "1024x1024",
	}

	if hasMediaType(r.Header.Get("Content-Type"), "multipart/form-data") {
		form, err := parseMultipartForm(r, requestBody)
		if err != nil {
			return spec, false
		}
		defer form.RemoveAll()
		spec.prompt = firstMultipartValue(form, "prompt")
		spec.quality = firstNonEmpty(firstMultipartValue(form, "quality"), spec.quality)
		spec.size = firstNonEmpty(firstMultipartValue(form, "size"), spec.size)
		spec.n = parsePositiveInt(firstMultipartValue(form, "n"), spec.n)
		return spec, true
	}

	var requestBodyMap map[string]interface{}
	if err := json.Unmarshal(requestBody, &requestBodyMap); err != nil {
		return spec, false
	}
	if prompt, ok := requestBodyMap["prompt"].(string); ok {
		spec.prompt = prompt
	}
	spec.quality = firstNonEmpty(getStringValue(requestBodyMap, "quality"), spec.quality)
	spec.size = firstNonEmpty(getStringValue(requestBodyMap, "size"), spec.size)
	spec.n = parsePositiveInt(requestBodyMap["n"], spec.n)
	return spec, true
}

func firstMultipartValue(form *multipart.Form, key string) string {
	if form == nil {
		return ""
	}
	if values := form.Value[key]; len(values) > 0 {
		return values[0]
	}
	return ""
}

func getStringValue(source map[string]interface{}, key string) string {
	if source == nil {
		return ""
	}
	if value, ok := source[key].(string); ok {
		return value
	}
	return ""
}

func firstNonEmpty(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func parsePositiveInt(raw interface{}, fallback int) int {
	switch value := raw.(type) {
	case int:
		if value > 0 {
			return value
		}
	case int64:
		if value > 0 {
			return int(value)
		}
	case float64:
		if value > 0 {
			return int(value)
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && parsed > 0 {
			return parsed
		}
	}
	return fallback
}

func estimateStringTokens(text string) float64 {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0
	}
	return math.Ceil(float64(len(text)) / 4)
}

func estimateGPTImage2OutputTokens(quality, size string) float64 {
	qualityScale := int64(48)
	switch strings.ToLower(strings.TrimSpace(quality)) {
	case "", "auto", "medium":
		qualityScale = 48
	case "high":
		qualityScale = 96
	default:
		qualityScale = 16
	}

	width, height := parseImageSizeForUsage(size)
	longEdge := maxInt64(width, height)
	shortEdge := minInt64(width, height)
	scaledShort := ((qualityScale * shortEdge) + (longEdge / 2)) / longEdge
	outputWidth := qualityScale
	outputHeight := scaledShort
	if width < height {
		outputWidth = scaledShort
		outputHeight = qualityScale
	}
	latentPixels := outputWidth * outputHeight
	weightedPixels := latentPixels * (2_000_000 + width*height)
	return math.Ceil(float64(weightedPixels) / 4_000_000)
}

func parseImageSizeForUsage(size string) (int64, int64) {
	size = strings.TrimSpace(size)
	if size == "" || strings.EqualFold(size, "auto") {
		return 1024, 1024
	}
	parts := strings.Split(size, "x")
	if len(parts) != 2 {
		return 1024, 1024
	}
	width, errW := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
	height, errH := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	if errW != nil || errH != nil || width <= 0 || height <= 0 {
		return 1024, 1024
	}
	return width, height
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func handleJSONResponse(rw *responseWriter, requestBody, bodyBytes []byte, usage *Usage) (Usage, error) {
	reader, err := decodeBodyBytes(rw, bodyBytes)
	if err != nil {
		return unavailableChatUsage(usage, "response_decode_error"), nil
	}
	defer func() {
		if closer, ok := reader.(io.Closer); ok {
			closer.Close()
		}
	}()

	var responseBody interface{}
	if err := json.NewDecoder(reader).Decode(&responseBody); err != nil {
		return unavailableChatUsage(usage, "invalid_response"), nil
	}
	switch v := responseBody.(type) {
	case []interface{}:
		return handleJSONArrayResponse(v, requestBody, usage)
	case map[string]interface{}:
		return handleSingleJSONResponse(v, requestBody, usage)
	default:
		return unavailableChatUsage(usage, "invalid_response"), nil
	}
}

func handleJSONArrayResponse(responseArray []interface{}, requestBody []byte, usage *Usage) (Usage, error) {
	if len(responseArray) == 0 {
		return unavailableChatUsage(usage, "empty_response"), nil
	}
	lastElement := responseArray[len(responseArray)-1]
	lastObject, ok := lastElement.(map[string]interface{})
	if !ok {
		return unavailableChatUsage(usage, "invalid_response"), nil
	}

	updateUsageResponseModelFromResponse(lastObject, usage)
	applyResponseBillingSpeed(usage, lastObject)

	if usageData, owner, ok := firstCanonicalUsageEnvelope(lastObject); ok {
		return extractUsageFromJSON(usageData, requestBody, usage, owner)
	}

	if usageMetadata, ok := lastObject["usageMetadata"].(map[string]interface{}); ok {
		parseUsageMetadata(usageMetadata, usage)
		return *usage, nil
	}

	if inferenceStatus, ok := lastObject["inference_status"].(map[string]interface{}); ok {
		usage.Completion = getValue(inferenceStatus, "tokens_generated", 0.0)
		usage.Prompt = getValue(inferenceStatus, "tokens_input", 0.0)
		return *usage, nil
	}

	var fallback chatUsageFallback
	for _, item := range responseArray {
		fallback.observeJSONValue(item)
	}
	settleChatUsage(usage, requestBody, &fallback)

	return *usage, nil
}

func handleSingleJSONResponse(responseBody map[string]interface{}, requestBody []byte, usage *Usage) (Usage, error) {
	updateUsageResponseModelFromResponse(responseBody, usage)
	applyResponseBillingSpeed(usage, responseBody)

	if usageData, owner, ok := firstCanonicalUsageEnvelope(responseBody); ok {
		return extractUsageFromJSON(usageData, requestBody, usage, owner)
	} else if usageMetadata, ok := responseBody["usageMetadata"].(map[string]interface{}); ok {
		parseUsageMetadata(usageMetadata, usage)
		var fallback chatUsageFallback
		if !usage.inputUsageKnown || !usage.outputUsageKnown || (usage.Completion == 0 && usage.Reasoning == 0) {
			fallback.observeJSONValue(responseBody)
		}
		settleChatUsage(usage, requestBody, &fallback)
		return *usage, nil
	} else if inferenceStatus, ok := responseBody["inference_status"].(map[string]interface{}); ok {
		usage.Completion = getValue(inferenceStatus, "tokens_generated", 0.0)
		usage.Prompt = getValue(inferenceStatus, "tokens_input", 0.0)
		return *usage, nil
	} else if meta, ok := responseBody["meta"].(map[string]interface{}); ok {
		if billedUnits, ok := meta["billed_units"].(map[string]interface{}); ok {
			usage.Prompt = getValue(billedUnits, "input_tokens", 0.0)
			usage.Completion = getValue(billedUnits, "output_tokens", 0.0)
			usage.ImageN = getValue(billedUnits, "images", 0.0)
			return *usage, nil
		}
	} else if usageInfo, ok := responseBody["usage_info"].(map[string]interface{}); ok {
		usage.PageN = getValue(usageInfo, "pages_processed", 0.0)
		usage.Prompt = getValue(usageInfo, "doc_size_bytes", 0.0)
		return *usage, nil
	}

	applyResponseOutputToolUsage(usage, responseBody, &requestImageModel{body: requestBody})
	applyImageGenerationRequestFallback(usage, requestBody)

	var fallback chatUsageFallback
	fallback.observeJSONValue(responseBody)
	settleChatUsage(usage, requestBody, &fallback)
	return *usage, nil
}

func updateUsageResponseModelFromResponse(responseBody map[string]interface{}, usage *Usage) {
	if usage == nil || responseBody == nil {
		return
	}

	resolveModel := func(body map[string]interface{}) string {
		if body == nil {
			return ""
		}
		if modelVersion, ok := body["modelVersion"].(string); ok && strings.TrimSpace(modelVersion) != "" {
			return strings.TrimSpace(modelVersion)
		}
		if modelVersion, ok := body["model_version"].(string); ok && strings.TrimSpace(modelVersion) != "" {
			return strings.TrimSpace(modelVersion)
		}
		if model, ok := body["model"].(string); ok && strings.TrimSpace(model) != "" {
			return strings.TrimSpace(model)
		}
		return ""
	}

	if model := resolveModel(responseBody); model != "" {
		usage.ResponseModel = model
		return
	}

	if response, ok := responseBody["response"].(map[string]interface{}); ok {
		if model := resolveModel(response); model != "" {
			usage.ResponseModel = model
		}
	}
}

func handleEventStreamResponse(rw *responseWriter, requestBody, bodyBytes []byte, usage *Usage) (Usage, error) {
	// Some upstreams answer a stream request with ordinary JSON. Decode its
	// authoritative usage before considering a streaming estimate.
	if strings.Contains(rw.Header().Get("Content-Type"), "application/json") || gjson.ValidBytes(bodyBytes) {
		return handleJSONResponse(rw, requestBody, bodyBytes, usage)
	}
	reader, err := decodeBodyBytes(rw, bodyBytes)
	if err != nil {
		return unavailableChatUsage(usage, "response_decode_error"), nil
	}
	defer func() {
		if closer, ok := reader.(io.Closer); ok {
			closer.Close()
		}
	}()

	tracker := newSSEUsageTracker()
	tracker.imageModel.body = requestBody
	buf := make([]byte, 32*1024)
	for {
		n, readErr := reader.Read(buf)
		if n > 0 {
			tracker.WriteChunk(buf[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			break // Settle only the content or authoritative usage already seen.
		}
	}
	return settleChatStreamUsage(tracker, requestBody, usage), nil
}

func newSSEUsageTracker() *sseUsageTracker {
	return &sseUsageTracker{
		lineBuf: make([]byte, 0, 1024),
		usage: Usage{
			CachedDetails:     make(map[string]float64),
			PromptDetails:     make(map[string]float64),
			CompletionDetails: make(map[string]float64),
		},
	}
}

func cloneSSEUsageTracker(src *sseUsageTracker) *sseUsageTracker {
	if src == nil {
		return nil
	}

	tracker := &sseUsageTracker{
		lineBuf:                 append([]byte(nil), src.lineBuf...),
		eventBuf:                append([]byte(nil), src.eventBuf...),
		eventLines:              src.eventLines,
		responseBytes:           src.responseBytes,
		fallback:                src.fallback,
		imageModel:              src.imageModel,
		usageInfo:               cloneUsageInfoMap(src.usageInfo),
		hasReceivedInputTokens:  src.hasReceivedInputTokens,
		hasReceivedOutputTokens: src.hasReceivedOutputTokens,
		aborted:                 src.aborted,
		usage: Usage{
			UsageSource:       src.usage.UsageSource,
			FallbackReason:    src.usage.FallbackReason,
			inputUsageKnown:   src.usage.inputUsageKnown,
			outputUsageKnown:  src.usage.outputUsageKnown,
			XModel:            src.usage.XModel,
			YModel:            src.usage.YModel,
			ResponseModel:     src.usage.ResponseModel,
			ResponseSpeed:     src.usage.ResponseSpeed,
			Prompt:            src.usage.Prompt,
			Completion:        src.usage.Completion,
			Reasoning:         src.usage.Reasoning,
			Find:              src.usage.Find,
			PageN:             src.usage.PageN,
			QueryN:            src.usage.QueryN,
			ImageN:            src.usage.ImageN,
			ImageCost:         src.usage.ImageCost,
			SizeHigh:          src.usage.SizeHigh,
			SizeMedium:        src.usage.SizeMedium,
			SizeLow:           src.usage.SizeLow,
			CachedDetails:     cloneUsageFloatMap(src.usage.CachedDetails),
			PromptDetails:     cloneUsageFloatMap(src.usage.PromptDetails),
			CompletionDetails: cloneUsageFloatMap(src.usage.CompletionDetails),
		},
	}

	return tracker
}

func (t *sseUsageTracker) WriteChunk(chunk []byte) {
	if t == nil || len(chunk) == 0 {
		return
	}

	t.responseBytes += len(chunk)
	// Scan for line breaks instead of walking byte by byte: a streaming
	// response drives this for every chunk of every request. A trailing CR is
	// left in place because processLine trims the payload before decoding it.
	for len(chunk) > 0 {
		breakAt := bytes.IndexByte(chunk, '\n')
		if breakAt < 0 {
			t.lineBuf = append(t.lineBuf, chunk...)
			return
		}

		line := chunk[:breakAt]
		if len(t.lineBuf) > 0 {
			t.lineBuf = append(t.lineBuf, line...)
			line = t.lineBuf
		}
		chunk = chunk[breakAt+1:]
		t.processLine(line, chunk)
		t.lineBuf = t.lineBuf[:0]
	}
}

func (t *sseUsageTracker) Apply(usage *Usage) bool {
	if t == nil {
		return false
	}

	t.processPendingLine()
	applyTrackedStreamUsage(usage, &t.usage)

	if t.usageInfo != nil {
		snap := parseCanonicalUsageSnapshot(t.usageInfo)
		mergeUsageSnapshot(usage, snap, usageMergeOptions{
			overwriteInput:  !t.hasReceivedInputTokens || usage.Prompt == 0,
			overwriteOutput: !t.hasReceivedOutputTokens || usage.Completion == 0,
		})
	}
	if t.usage.ResponseSpeed != "" {
		usage.ResponseSpeed = t.usage.ResponseSpeed
	}

	// Output known only through merged early snapshots is a lower bound; a
	// final usage event (any provider) sets hasReceivedOutputTokens.
	usage.outputSnapshotOnly = usage.outputUsageKnown && !t.hasReceivedOutputTokens
	if t.hasReceivedInputTokens || t.hasReceivedOutputTokens || usage.inputUsageKnown || usage.outputUsageKnown {
		usage.inputUsageKnown = usage.inputUsageKnown || t.hasReceivedInputTokens
		usage.outputUsageKnown = usage.outputUsageKnown || t.hasReceivedOutputTokens
		usage.UsageSource = usageSourceUpstream
		return true
	}

	return usage.Prompt > 0 || usage.Completion > 0
}

func (t *sseUsageTracker) processPendingLine() {
	if len(t.lineBuf) > 0 {
		t.processLine(t.lineBuf, nil)
		t.lineBuf = t.lineBuf[:0]
	}
	t.flushEvent(true)
}

// Markers for every field processLine can actually consume. "usage" covers
// usage, usageMetadata, usage_metadata and the nested billed_units owner;
// "model" covers model, modelVersion and model_version.
var (
	sseUsageMarkerUsage = []byte(`"usage`)
	sseUsageMarkerModel = []byte(`"model`)
	// The TGI-style terminal event is only useful for its token counts.
	sseUsageMarkerOutputTokens = []byte(`"num_output_tokens"`)
	// The completed event also carries tool-call accounting in response.output
	// (web/file search, image generation) and a Responses-compatible upstream
	// may omit both usage and model from it.
	sseUsageMarkerCompleted = []byte("response.completed")
	// The billing speed of a response, which needs no decode to read.
	sseSpeedMarkerTier  = []byte(`"service_tier"`)
	sseSpeedMarkerSpeed = []byte(`"speed"`)
)

// indexSSEName is bytes.Index for markers starting with a double quote.
// JSON is full of quotes. Search for the name first so that each lookup
// skips unrelated keys and values instead of probing every quote.
func indexSSEName(data, marker []byte) int {
	for start := 1; start < len(data); {
		offset := bytes.Index(data[start:], marker[1:])
		if offset < 0 {
			return -1
		}
		name := start + offset
		if data[name-1] == '"' {
			return name - 1
		}
		start = name + 1
	}
	return -1
}

// eventMayCarryUsage reports whether an SSE payload can hold any field the
// tracker still needs. Content deltas dominate a streaming response and match
// none of the markers, so this byte probe keeps encoding/json off the hot path
// for the overwhelming majority of events. Two rules make the probe useful for
// Chat Completions as well, whose every chunk carries "model" and, with
// stream_options, a "usage":null placeholder:
//
//   - a "usage" key whose value is null carries nothing, so it does not count;
//   - "model" only matters until the response model has been captured once.
//
// A false positive (model output that happens to contain a marker) only costs
// the decode that used to happen unconditionally.
//
// A name like "\u0075sage" evades all literal markers, so decode these
// events even when there is no plain billing-speed marker either.
//
// The billing speed is not a reason to decode: Chat Completions repeats
// "service_tier" on every chunk, and processValidPayload reads it in place.
func (t *sseUsageTracker) eventMayCarryUsage(data []byte) bool {
	if hasNonNullUsageKey(data) || hasEscapedLetter(data) {
		return true
	}
	if indexSSEName(data, sseUsageMarkerOutputTokens) >= 0 || bytes.Contains(data, sseUsageMarkerCompleted) {
		return true
	}
	return t.usage.ResponseModel == "" && indexSSEName(data, sseUsageMarkerModel) >= 0
}

// eventMayCarryBillingSpeed reports whether an SSE payload can name the speed
// the response is billed at.
func eventMayCarryBillingSpeed(data []byte) bool {
	return indexSSEName(data, sseSpeedMarkerTier) >= 0 || indexSSEName(data, sseSpeedMarkerSpeed) >= 0
}

// hasNonNullUsageKey reports whether data contains a key starting with "usage
// (usage, usageMetadata, usage_metadata, ...) whose value is not the literal
// null. Anything that does not look like `"usage...": null` is treated as a
// real usage so the decode still runs.
func hasNonNullUsageKey(data []byte) bool {
	rest := data
	for {
		at := indexSSEName(rest, sseUsageMarkerUsage)
		if at < 0 {
			return false
		}
		key := rest[at+1:] // past the opening quote
		closeQuote := bytes.IndexByte(key, '"')
		if closeQuote < 0 {
			return true
		}
		value := bytes.TrimLeft(key[closeQuote+1:], " \t\r\n")
		if len(value) == 0 || value[0] != ':' {
			// Not a key at all (e.g. the word inside a string value): be
			// conservative and decode.
			return true
		}
		value = bytes.TrimLeft(value[1:], " \t\r\n")
		if !bytes.HasPrefix(value, []byte("null")) {
			return true
		}
		rest = key[closeQuote+1:]
	}
}

func (t *sseUsageTracker) processLine(line, rest []byte) {
	line = bytes.TrimSuffix(line, []byte("\r"))
	if len(line) == 0 {
		t.flushEvent(false)
		return
	}
	data, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok {
		return
	}
	data = bytes.TrimSpace(data)
	if bytes.Equal(data, []byte("[DONE]")) {
		t.fallback.completed = true
		return
	}
	// A blank line already in this chunk completes a single-line event.
	// Consume its data in place, especially large response.completed snapshots
	// that were just assembled in lineBuf.
	if len(t.eventBuf) == 0 && len(data) > 0 && (bytes.HasPrefix(rest, []byte("\n")) || bytes.HasPrefix(rest, []byte("\r\n"))) {
		t.processValidPayload(data)
		return
	}
	// SSE events end at a blank line; data lines of one event are joined with
	// newlines. Buffer them and settle the whole event at its end.
	if len(t.eventBuf) > 0 {
		switch {
		case t.eventLines == 0 && gjson.ValidBytes(t.eventBuf):
			// A whole document followed by another data line with no blank line
			// in between: an upstream that omits blank lines. Settle it now so
			// the buffer holds one event, not the stream.
			t.flushEvent(false)
		case len(t.eventBuf) >= sseEventBufferLimit:
			// Never hold an unbounded run of unparsable lines.
			t.flushEvent(false)
		default:
			t.eventBuf = append(t.eventBuf, '\n')
			t.eventLines++
		}
	}
	t.eventBuf = append(t.eventBuf, data...)
}

// flushEvent settles the buffered event. A blank line proves a single-line
// event complete, so the hot path needs no validation; only the stream's last,
// unterminated event (final) may be a truncated fragment and is validated.
// Multi-line data that is not one JSON document comes from an upstream that
// omits the blank line between events and sends one object per line.
// sseEventBufferLimit only guards against an upstream that streams unparsable
// lines with no blank line at all (parsable ones are settled one by one). It
// sits far above any real multi-line event, which must never be split.
const sseEventBufferLimit = 16 << 20

func (t *sseUsageTracker) flushEvent(final bool) {
	if len(t.eventBuf) == 0 {
		return
	}
	event, lines := t.eventBuf, t.eventLines
	t.eventBuf, t.eventLines = t.eventBuf[:0], 0
	switch {
	case lines == 0 && !final:
		t.processValidPayload(event)
	case gjson.ValidBytes(event):
		t.processValidPayload(event)
	case lines > 0:
		for _, part := range bytes.Split(event, []byte("\n")) {
			t.processPayload(part)
		}
	}
}

// processPayload settles one complete event payload from any transport.
func (t *sseUsageTracker) processPayload(data []byte) {
	if gjson.ValidBytes(data) {
		t.processValidPayload(data)
	}
}

func (t *sseUsageTracker) processValidPayload(data []byte) {
	t.fallback.observeValid(data)
	if !t.eventMayCarryUsage(data) {
		if eventMayCarryBillingSpeed(data) {
			applyStreamEventEnvelope(&t.usage, data)
		}
		return
	}

	// A line that does not decode carries no usage for this event. The common
	// cause is a stream that ended mid-event. Only previously parsed content may
	// contribute to an estimate; never count the partial JSON framing as output.
	var responseBody map[string]interface{}
	if err := json.Unmarshal(data, &responseBody); err != nil {
		return
	}

	usage := &t.usage
	updateUsageResponseModelFromResponse(responseBody, usage)
	applyResponseBillingSpeed(usage, responseBody)
	if eventType, ok := responseBody["type"].(string); ok {
		switch eventType {
		case "message_start":
			if message, ok := responseBody["message"].(map[string]interface{}); ok {
				if msgUsage, ok := message["usage"].(map[string]interface{}); ok {
					if inputTokens, ok := usageNumber(msgUsage["input_tokens"]); ok && validUsageNumber(inputTokens) {
						usage.Prompt = inputTokens
						t.hasReceivedInputTokens = true
					}
					if outputTokens := getValue(msgUsage, "output_tokens", 0.0); outputTokens > 0 {
						usage.Completion = outputTokens
					}
					usage.CachedDetails["cache_creation_input_tokens"] = getValue(msgUsage, "cache_creation_input_tokens", 0.0)
					usage.CachedDetails["cache_read_input_tokens"] = getValue(msgUsage, "cache_read_input_tokens", 0.0)
					t.usageInfo = mergeUsageMaps(t.usageInfo, msgUsage)
				}
			}

		// The error event ends a DeepSeek stream that failed midway; it still
		// carries the usage to bill, in the shape of message_delta.
		case "message_delta", "error":
			if msgUsage, ok := responseBody["usage"].(map[string]interface{}); ok {
				// Usage here is cumulative, while message_start has only the first
				// inference step of a turn that runs server tools. Cumulative
				// counts only grow, so a relay that zeroes a field changes nothing.
				usage.Prompt = max(usage.Prompt, getValue(msgUsage, "input_tokens", 0.0))
				if outputTokens := getValue(msgUsage, "output_tokens", 0.0); outputTokens > 0 {
					usage.Completion = max(usage.Completion, outputTokens)
					t.hasReceivedOutputTokens = true
				}
				t.usageInfo = mergeUsageMaps(t.usageInfo, msgUsage)
			}

		case "message_stop":
			if msgUsage, ok := responseBody["usage"].(map[string]interface{}); ok {
				if inputTokens := getValue(msgUsage, "input_tokens", -1.0); inputTokens >= 0 {
					usage.Prompt = inputTokens
					t.hasReceivedInputTokens = true
				}
				if outputTokens := getValue(msgUsage, "output_tokens", -1.0); outputTokens >= 0 {
					usage.Completion = outputTokens
					t.hasReceivedOutputTokens = true
				}
				t.usageInfo = mergeUsageMaps(t.usageInfo, msgUsage)
			}

		case "message-end":
			if delta, ok := responseBody["delta"].(map[string]interface{}); ok {
				if usageData, ok := delta["usage"].(map[string]interface{}); ok {
					if billedUnits, ok := usageData["billed_units"].(map[string]interface{}); ok {
						applyUsagePayload(usage, billedUnits)
						t.hasReceivedInputTokens = usage.inputUsageKnown
						t.hasReceivedOutputTokens = usage.outputUsageKnown
					}
				}
			}

		case "response.completed":
			if response, ok := responseBody["response"].(map[string]interface{}); ok {
				applyResponseOutputToolUsage(usage, response, &t.imageModel)
				// Token presence (including zero) is handled by the canonical
				// parser below. An empty usage object is not zero-token evidence.
			}
		}
	} else if usageData, ok := responseBody["usageMetadata"].(map[string]interface{}); ok {
		parseUsageMetadata(usageData, usage)
		if usage.inputUsageKnown {
			t.hasReceivedInputTokens = true
		}
		if usage.outputUsageKnown {
			t.hasReceivedOutputTokens = true
		}
		t.usageInfo = mergeUsageMaps(t.usageInfo, usageData)
	} else if details, ok := responseBody["details"].(map[string]interface{}); ok {
		if _, ok := details["finish_reason"]; ok {
			if numOutputTokens := getValue(responseBody, "num_output_tokens", 0.0); numOutputTokens > 0 {
				usage.Completion = numOutputTokens
				usage.Prompt = getValue(responseBody, "num_input_tokens", 0.0)
				t.hasReceivedInputTokens = true
				t.hasReceivedOutputTokens = true
			}
		}
	}

	if usageData, ok := responseBody["usage"].(map[string]interface{}); ok {
		t.usageInfo = mergeUsageMaps(t.usageInfo, usageData)
	}

	// Responses-compatible transports may wrap usage under response/data while
	// retaining the same canonical field names.  Merge this after event-specific
	// handling so terminal events remain authoritative for explicit zeroes.
	if usageData, _, ok := firstCanonicalUsageEnvelope(responseBody); ok {
		eventType, _ := responseBody["type"].(string)
		terminal := strings.EqualFold(eventType, "response.completed") ||
			strings.EqualFold(eventType, "response.done") ||
			strings.EqualFold(eventType, "response.failed") ||
			strings.EqualFold(eventType, "response.incomplete") ||
			strings.EqualFold(eventType, "response.cancelled") ||
			strings.EqualFold(eventType, "response.canceled")
		snap := parseCanonicalUsageSnapshot(usageData)
		mergeUsageSnapshot(usage, snap, usageMergeOptions{
			overwriteInput:  terminal || !t.hasReceivedInputTokens || usage.Prompt == 0,
			overwriteOutput: terminal || !t.hasReceivedOutputTokens || usage.Completion == 0,
		})
		if snap.input.set && validUsageNumber(snap.input.value) {
			t.hasReceivedInputTokens = true
		}
		if snap.output.set && validUsageNumber(snap.output.value) {
			t.hasReceivedOutputTokens = true
		}
		t.usageInfo = mergeUsageMaps(t.usageInfo, usageData)
	}
}

func applyTrackedStreamUsage(dst, src *Usage) {
	if src == nil {
		return
	}

	if src.LimitModel != "" {
		dst.LimitModel = src.LimitModel
	}
	if src.YModel != "" {
		dst.YModel = src.YModel
	}
	if src.ResponseModel != "" {
		dst.ResponseModel = src.ResponseModel
	}
	if src.ResponseSpeed != "" {
		dst.ResponseSpeed = src.ResponseSpeed
	}
	if src.inputUsageKnown {
		dst.Prompt = src.Prompt
		dst.inputUsageKnown = true
	}
	if src.outputUsageKnown {
		dst.Completion = src.Completion
		dst.outputUsageKnown = true
	}
	if src.Prompt > 0 {
		dst.Prompt = src.Prompt
	}
	if src.Completion > 0 {
		dst.Completion = src.Completion
	}
	if src.Reasoning > 0 {
		dst.Reasoning = src.Reasoning
	}
	if src.Find > 0 {
		dst.Find = src.Find
	}
	if src.PageN > 0 {
		dst.PageN = src.PageN
	}
	if src.QueryN > 0 {
		dst.QueryN = src.QueryN
	}
	if src.ImageN > 0 {
		dst.ImageN = src.ImageN
	}
	if src.ImageCost > 0 {
		dst.ImageCost = src.ImageCost
	}
	if src.SizeHigh > 0 {
		dst.SizeHigh = src.SizeHigh
	}
	if src.SizeMedium > 0 {
		dst.SizeMedium = src.SizeMedium
	}
	if src.SizeLow > 0 {
		dst.SizeLow = src.SizeLow
	}

	for k, v := range src.CachedDetails {
		dst.CachedDetails[k] = v
	}
	for k, v := range src.PromptDetails {
		dst.PromptDetails[k] = v
	}
	for k, v := range src.CompletionDetails {
		dst.CompletionDetails[k] = v
	}

	syncReasoningFromCompletionDetails(dst)
}

func mergeUsageMaps(dst, src map[string]interface{}) map[string]interface{} {
	if src == nil {
		return dst
	}
	if dst == nil {
		dst = make(map[string]interface{}, len(src))
	}
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func cloneUsageFloatMap(src map[string]float64) map[string]float64 {
	if len(src) == 0 {
		return make(map[string]float64)
	}
	dst := make(map[string]float64, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func cloneUsageInfoMap(src map[string]interface{}) map[string]interface{} {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]interface{}, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func calculateImageUsage(r *http.Request, requestBody []byte, usage *Usage) (Usage, error) {
	var n float64
	var size string
	var inputImages float64

	if usage.YModel == "" {
		usage.YModel = "gpt-image-2"
	}

	imageModel := getEffectivePricing(usage.User.OID).ImgPricing[usage.YModel]
	preferResolution := strings.HasPrefix(strings.ToLower(usage.YModel), "grok-imagine")
	defaultSize := "1024x1024"
	if _, ok := imageModel.Sizes["1k"]; preferResolution && ok {
		defaultSize = "1k"
	}

	if hasMediaType(r.Header.Get("Content-Type"), "multipart/form-data") {
		form, err := parseMultipartForm(r, requestBody)
		if err != nil {
			usage.ImageN = 1
			usage.ImageCost = 0.32
			return *usage, err
		}
		defer form.RemoveAll()
		n = getValue(form, "n", 1.0)
		size = imagePricingSize(form, defaultSize, preferResolution)
	} else {
		var requestBodyMap map[string]interface{}
		if err := json.Unmarshal(requestBody, &requestBodyMap); err != nil {
			usage.ImageN = 1
			usage.ImageCost = 0.32
			return *usage, err
		}

		size = imagePricingSize(requestBodyMap, defaultSize, preferResolution)
		n = getValue(requestBodyMap, "n", 1.0)
		inputImages = countDirectImageInputs(requestBodyMap)

		if requestBodyMap["parameters"] != nil {
			if params, ok := requestBodyMap["parameters"].(map[string]interface{}); ok {
				if preferResolution {
					// Grok uses top-level n/resolution; an unrelated parameters
					// object must not reset those fields.
					n = getValue(params, "n", n)
					size = imagePricingSize(params, size, true)
				} else {
					// Preserve the legacy nested-parameters defaults for existing
					// image providers.
					n = getValue(params, "n", 1.0)
					size = imagePricingSize(params, "1024*1024", false)
				}
			}
		}
	}

	price, ok := imageModel.Sizes[size]
	if !ok {
		price = imageModel.Call
		if preferResolution {
			for _, configuredPrice := range imageModel.Sizes {
				price = max(price, configuredPrice)
			}
		}
	}

	usage.ImageN = n
	usage.ImageCost = price*n + imageModel.InputImage*inputImages
	if inputImages > 0 {
		if usage.PromptDetails == nil {
			usage.PromptDetails = make(map[string]float64)
		}
		usage.PromptDetails["image_count"] = inputImages
	}
	return *usage, nil
}

func imagePricingSize(source interface{}, defaultValue string, preferResolution bool) string {
	size := strings.TrimSpace(getValue(source, "size", ""))
	if preferResolution {
		if resolution := strings.ToLower(strings.TrimSpace(getValue(source, "resolution", ""))); resolution != "" {
			return resolution
		}
		size = strings.ToLower(size)
	}
	if size != "" {
		return size
	}
	return defaultValue
}

func countDirectImageInputs(requestBody map[string]interface{}) float64 {
	if requestBody == nil {
		return 0
	}

	var count float64
	if isDirectImageInput(requestBody["image"]) {
		count++
	}

	switch images := requestBody["images"].(type) {
	case []interface{}:
		for _, image := range images {
			if isDirectImageInput(image) {
				count++
			}
		}
	case map[string]interface{}, string:
		if isDirectImageInput(images) {
			count++
		}
	}
	return count
}

func isDirectImageInput(value interface{}) bool {
	switch image := value.(type) {
	case string:
		return strings.TrimSpace(image) != ""
	case map[string]interface{}:
		for _, key := range []string{"url", "image_url", "data", "b64_json"} {
			if raw, ok := image[key].(string); ok && strings.TrimSpace(raw) != "" {
				return true
			}
		}
	}
	return false
}

func decodeBodyBytes(rw *responseWriter, bodyBytes []byte) (io.Reader, error) {
	if len(bodyBytes) == 0 {
		return nil, fmt.Errorf("Empty response body")
	}

	reader, _, err := newDecodedBodyReader(bytes.NewReader(bodyBytes), rw.Header().Get("Content-Encoding"))
	if err != nil {
		return nil, err
	}
	return reader, nil
}

func extractUsageFromJSON(usageData map[string]interface{}, requestBody []byte, usage *Usage, responseBody map[string]interface{}) (Usage, error) {
	if xstring.Match(conf.EmbeddingPattern, usage.YModel) {
		for _, field := range []string{"prompt_tokens", "total_tokens"} {
			if val, ok := usageNumber(usageData[field]); ok && validUsageNumber(val) {
				usage.Prompt = val
				usage.inputUsageKnown = true
				usage.UsageSource = usageSourceUpstream
				return *usage, nil
			}
		}
	}

	if billedUnits, ok := usageData["billed_units"].(map[string]interface{}); ok {
		applyUsagePayload(usage, billedUnits)
		if usage.inputUsageKnown || usage.outputUsageKnown {
			return *usage, nil
		}
	}

	snap := parseCanonicalUsageSnapshot(usageData)
	if hit, ok := usageNumber(usageData["prompt_cache_hit_tokens"]); ok {
		setFloatDetail(&snap.cacheDetails, "cached_tokens", hit)
	}
	mergeUsageSnapshot(usage, snap, usageMergeOptions{
		overwriteInput:  true,
		overwriteOutput: true,
	})

	if responseBody != nil {
		applyResponseOutputToolUsage(usage, responseBody, &requestImageModel{body: requestBody})
	}

	applyImageGenerationRequestFallback(usage, requestBody)

	if usage.UsageSource != usageSourceEstimated {
		var fallback chatUsageFallback
		// Content only matters when provider counts are missing or claim that
		// nothing was generated; complete counts skip the re-encode.
		if !usage.inputUsageKnown || !usage.outputUsageKnown || (usage.Completion == 0 && usage.Reasoning == 0) {
			fallback.observeJSONValue(responseBody)
		}
		settleChatUsage(usage, requestBody, &fallback)
	}

	return *usage, nil
}

func parseMultipartForm(r *http.Request, requestBody []byte) (*multipart.Form, error) {
	contentType := r.Header.Get("Content-Type")
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, fmt.Errorf("Invalid Content-Type header: %v", err)
	}
	boundary, ok := params["boundary"]
	if !ok {
		return nil, fmt.Errorf("No boundary found in Content-Type header")
	}

	reader := multipart.NewReader(bytes.NewReader(requestBody), boundary)
	return reader.ReadForm(32 << 20)
}

func rewriteMultipartField(bodyBytes []byte, contentType, fieldName, value string, addIfMissing bool) ([]byte, string, error) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, "", fmt.Errorf("invalid Content-Type header: %w", err)
	}
	boundary, ok := params["boundary"]
	if !ok {
		return nil, "", fmt.Errorf("no boundary found in Content-Type header")
	}

	reader := multipart.NewReader(bytes.NewReader(bodyBytes), boundary)
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	replaced := false

	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", err
		}

		partBytes, err := io.ReadAll(part)
		part.Close()
		if err != nil {
			return nil, "", err
		}

		header := make(textproto.MIMEHeader, len(part.Header))
		for key, values := range part.Header {
			header[key] = append([]string(nil), values...)
		}

		if part.FormName() == fieldName {
			replaced = true
			partBytes = []byte(value)
		}

		writerPart, err := writer.CreatePart(header)
		if err != nil {
			return nil, "", err
		}
		if _, err := writerPart.Write(partBytes); err != nil {
			return nil, "", err
		}
	}

	if addIfMissing && !replaced {
		if err := writer.WriteField(fieldName, value); err != nil {
			return nil, "", err
		}
	}

	if err := writer.Close(); err != nil {
		return nil, "", err
	}

	return buf.Bytes(), writer.FormDataContentType(), nil
}

func getValue[T any](source interface{}, key string, defaultValue T) T {
	switch s := source.(type) {
	case *multipart.Form:
		if values := s.Value[key]; len(values) > 0 {
			if v, ok := any(values[0]).(T); ok {
				return v
			}
		}
	case map[string]interface{}:
		if value, ok := s[key]; ok {
			if v, ok := value.(T); ok {
				return v
			}
		}
	}
	return defaultValue
}

func getValueWithKeys[T any](source interface{}, keys interface{}, defaultValue T) T {
	var keySlice []string
	switch k := keys.(type) {
	case string:
		keySlice = []string{k}
	case []string:
		keySlice = k
	default:
		return defaultValue
	}

	for _, key := range keySlice {
		switch s := source.(type) {
		case *multipart.Form:
			if values := s.Value[key]; len(values) > 0 {
				if v, ok := any(values[0]).(T); ok {
					return v
				}
			}
		case map[string]interface{}:
			if value, ok := s[key]; ok {
				if v, ok := value.(T); ok {
					return v
				}
			}
		}
	}
	return defaultValue
}

// parseUsageMetadata extracts token usage broken down by modality from Google Gemini responses.
func parseUsageMetadata(usageMetadata map[string]interface{}, usage *Usage) {
	if usageMetadata == nil {
		return
	}

	var completionImageCount float64

	// Totals
	if promptCount, ok := usageNumber(usageMetadata["promptTokenCount"]); ok && validUsageNumber(promptCount) {
		usage.Prompt = promptCount
		usage.inputUsageKnown = true
	}
	if completionCount, ok := usageNumber(usageMetadata["candidatesTokenCount"]); ok && validUsageNumber(completionCount) {
		usage.Completion = completionCount
		usage.outputUsageKnown = true
	}
	if totalCount := getValue(usageMetadata, "totalTokenCount", 0.0); totalCount > 0 && usage.inputUsageKnown && !usage.outputUsageKnown {
		usage.Completion = max(totalCount-usage.Prompt, 0.0)
		usage.outputUsageKnown = true
	}
	if usage.inputUsageKnown || usage.outputUsageKnown {
		usage.UsageSource = usageSourceUpstream
	}

	parseDetails := func(items []interface{}, isCompletion bool) {
		for _, item := range items {
			detail, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			modality := strings.ToUpper(getValue(detail, "modality", ""))
			tokenCount := getValue(detail, "tokenCount", 0.0)
			switch modality {
			case "TEXT":
				if isCompletion {
					usage.CompletionDetails["text_tokens"] = tokenCount
				} else {
					usage.PromptDetails["text_tokens"] = tokenCount
				}
			case "IMAGE":
				if isCompletion {
					usage.CompletionDetails["image_tokens"] = tokenCount
					if tokenCount > 0 && completionImageCount == 0 {
						completionImageCount = math.Ceil(tokenCount / 1120)
					}
				} else {
					usage.PromptDetails["image_tokens"] = tokenCount
				}
			case "AUDIO":
				if isCompletion {
					usage.CompletionDetails["audio_tokens"] = tokenCount
				} else {
					usage.PromptDetails["audio_tokens"] = tokenCount
				}
			default:
				if isCompletion {
					usage.CompletionDetails["text_tokens"] = tokenCount
				} else {
					usage.PromptDetails["text_tokens"] = tokenCount
				}
			}
		}
	}

	if details, ok := usageMetadata["promptTokensDetails"].([]interface{}); ok {
		parseDetails(details, false)
	}
	if details, ok := usageMetadata["toolUsePromptTokensDetails"].([]interface{}); ok {
		parseDetails(details, false)
	}
	if details, ok := usageMetadata["candidatesTokensDetails"].([]interface{}); ok {
		parseDetails(details, true)
	}
	if cacheDetails, ok := usageMetadata["cacheTokensDetails"].([]interface{}); ok {
		for _, item := range cacheDetails {
			if detail, ok := item.(map[string]interface{}); ok {
				if tokenCount := getValue(detail, "tokenCount", 0.0); tokenCount > 0 {
					usage.CachedDetails["cached_tokens"] += tokenCount
				}
			}
		}
	}
	if usage.CachedDetails["cached_tokens"] == 0 {
		if cachedCount := getValueWithKeys(usageMetadata, []string{"cachedContentTokenCount", "cached_content_token_count"}, 0.0); cachedCount > 0 {
			usage.CachedDetails["cached_tokens"] = cachedCount
		}
	}

	if completionImageCount > 0 && usage.CompletionDetails["image_count"] == 0 {
		usage.CompletionDetails["image_count"] = completionImageCount
	}
}

func (p *ProxyHandler) switchOver(xModel string, level int, oid uint, statusCode int, allowGroupSwitch bool, requestOwnerConfig *conf.OwnerConfig) (bool, bool, int, time.Duration) {
	// 排除不应计入模型故障的状态码（如 404, 400 等客户端错误）
	if conf.NoRetryStatus[statusCode] {
		return false, false, 0, 0
	}

	MuK.Lock()
	defer MuK.Unlock()

	config := conf.OwnerConfigs.GetOrLoadConfig(oid)
	if requestOwnerConfig == nil {
		requestOwnerConfig = config
	}
	now := time.Now()
	failureKey := ownerModelKey{OID: oid, XModel: xModel}
	triggered := recordModelFailureLocked(failureKey, now)
	ttl := conf.SwitchOverTTL
	if ttl <= 0 {
		ttl = time.Hour
	}

	switchTo, ok := config.SwitchOver[level]
	if !ok || !allowGroupSwitch {
		return triggered, false, 0, ttl
	}

	if triggered {
		if p.pushModelSwitchLocked(xModel, level, switchTo, oid, requestOwnerConfig, ttl, now) {
			delete(modelCancelCount, failureKey)
			delete(modelCancelTime, failureKey)
			return true, true, switchTo, ttl
		}
	}

	return triggered, false, 0, ttl
}

// ownerModelKey scopes per-model runtime state to one tenant. Both the
// SwitchOver failure counters and the SwitchOver stacks use it so a failing
// upstream in one owner can neither trip another owner's threshold nor disturb
// another owner's in-flight level switch for the same model name.
type ownerModelKey struct {
	OID    uint
	XModel string
}

func recordModelFailureLocked(key ownerModelKey, now time.Time) bool {
	if lastTime, ok := modelCancelTime[key]; ok {
		if now.Sub(lastTime) > time.Minute {
			modelCancelCount[key] = 1
		} else {
			modelCancelCount[key]++
		}
	} else {
		modelCancelCount[key] = 1
	}

	modelCancelTime[key] = now

	threshold := conf.ModelFailoverThreshold
	if threshold <= 0 {
		threshold = 5
	}

	return modelCancelCount[key] >= threshold
}

func (p *ProxyHandler) pushModelSwitchLocked(xModel string, fromLevel, toLevel int, oid uint, ownerConfig *conf.OwnerConfig, ttl time.Duration, now time.Time) bool {
	switchKey := ownerModelKey{OID: oid, XModel: xModel}
	state, ok := modelSwitchStacks[switchKey]
	if !ok {
		state = &modelSwitchStack{baseLevel: fromLevel}
		modelSwitchStacks[switchKey] = state
	}
	if state.baseLevel == 0 {
		state.baseLevel = fromLevel
	}

	p.syncSwitchStackWithLevelLocked(state, fromLevel)

	for _, session := range state.sessions {
		if session.fromLevel == fromLevel {
			return false
		}
	}

	session := &modelSwitchSession{
		id:          atomic.AddInt64(&modelSwitchSeq, 1),
		ownerConfig: ownerConfig,
		fromLevel:   fromLevel,
		toLevel:     toLevel,
		startedAt:   now,
	}
	if !p.switchModelLevel(xModel, fromLevel, toLevel, oid, ownerConfig) {
		if len(state.sessions) == 0 {
			delete(modelSwitchStacks, switchKey)
		}
		return false
	}
	state.sessions = append(state.sessions, session)
	conf.Redis.AddValueToListWithLimit("SwitchOver", fmt.Sprintf("%s %s %d -> %d", now.Format(conf.TimeFormat), xModel, fromLevel, toLevel), 1024)
	p.switchOverCount, _ = conf.Redis.GetListLength("SwitchOver")

	session.timer = time.AfterFunc(ttl, func() {
		if p.closing.Load() {
			return
		}
		p.finalizeModelSwitch(switchKey, session.id)
	})

	return true
}

func (p *ProxyHandler) finalizeModelSwitch(switchKey ownerModelKey, sessionID int64) {
	if p.closing.Load() {
		return
	}
	MuK.Lock()
	defer MuK.Unlock()

	state, ok := modelSwitchStacks[switchKey]
	if !ok {
		return
	}

	for i := len(state.sessions) - 1; i >= 0; i-- {
		session := state.sessions[i]
		if session.id == sessionID {
			session.ready = true
			break
		}
	}

	p.flushReadySwitchesLocked(switchKey, state)
}

// syncSwitchStackWithLevelLocked trims stale switch sessions when the owner
// manually overrides the model level so that future failovers aren't blocked.
func (p *ProxyHandler) syncSwitchStackWithLevelLocked(state *modelSwitchStack, actualLevel int) {
	if state == nil {
		return
	}

	if len(state.sessions) == 0 {
		if actualLevel != 0 && state.baseLevel != actualLevel {
			state.baseLevel = actualLevel
		}
		return
	}

	expectedLevel := state.sessions[len(state.sessions)-1].toLevel
	if expectedLevel == actualLevel {
		return
	}

	for _, session := range state.sessions {
		if session.timer != nil {
			session.timer.Stop()
		}
	}

	state.sessions = nil
	if actualLevel != 0 {
		state.baseLevel = actualLevel
	}
}

func (p *ProxyHandler) flushReadySwitchesLocked(switchKey ownerModelKey, state *modelSwitchStack) {
	for len(state.sessions) > 0 {
		top := state.sessions[len(state.sessions)-1]
		if !top.ready {
			break
		}
		for _, session := range state.sessions {
			if session.timer != nil {
				session.timer.Stop()
			}
		}
		baseLevel := state.baseLevel
		lastSession := state.sessions[len(state.sessions)-1]
		currentLevel := lastSession.toLevel
		delete(modelSwitchStacks, switchKey)
		if currentLevel != baseLevel {
			p.restoreModelLevel(switchKey.XModel, currentLevel, baseLevel, switchKey.OID, lastSession.ownerConfig)
		}
		return
	}
}

func (p *ProxyHandler) cleanupExpiredSwitchStacks(cutoff time.Time) {
	MuK.Lock()
	defer MuK.Unlock()

	for switchKey, state := range modelSwitchStacks {
		if state == nil || len(state.sessions) == 0 {
			delete(modelSwitchStacks, switchKey)
			continue
		}

		filtered := state.sessions[:0]
		reverted := false
		for _, session := range state.sessions {
			if session.startedAt.Before(cutoff) {
				if session.timer != nil {
					session.timer.Stop()
				}
				reverted = true
				continue
			}
			filtered = append(filtered, session)
		}

		if reverted {
			baseLevel := state.baseLevel
			lastSession := state.sessions[len(state.sessions)-1]
			currentLevel := lastSession.toLevel
			if currentLevel != baseLevel {
				p.restoreModelLevel(switchKey.XModel, currentLevel, baseLevel, switchKey.OID, lastSession.ownerConfig)
			}
			delete(modelSwitchStacks, switchKey)
			continue
		}

		if len(filtered) == 0 {
			delete(modelSwitchStacks, switchKey)
		} else {
			state.sessions = filtered
		}
	}
}

func resetModelFailureCounters(oid uint, xModel string) {
	failureKey := ownerModelKey{OID: oid, XModel: xModel}
	MuK.Lock()
	delete(modelCancelCount, failureKey)
	delete(modelCancelTime, failureKey)
	MuK.Unlock()
}

func (p *ProxyHandler) switchModelLevel(xModel string, fromLevel, toLevel int, oid uint, ownerConfig *conf.OwnerConfig) bool {
	MuL.Lock()
	defer MuL.Unlock()

	if !conf.OwnerConfigs.SwitchRuntimeLevelMapperValueForConfig(oid, ownerConfig, xModel, fromLevel, toLevel) {
		return false
	}

	log.Printf("\033[1;93mOwner %d: Model '%s' switched from level %d to level %d\033[0m", oid, xModel, fromLevel, toLevel)
	return true
}

func (p *ProxyHandler) restoreModelLevel(xModel string, fromLevel, toLevel int, oid uint, ownerConfig *conf.OwnerConfig) bool {
	MuL.Lock()
	defer MuL.Unlock()

	if !conf.OwnerConfigs.RestoreRuntimeLevelMapperValueForConfig(oid, ownerConfig, xModel, fromLevel, toLevel) {
		return false
	}

	log.Printf("\033[1;93mOwner %d: Model '%s' restored from level %d to level %d\033[0m", oid, xModel, fromLevel, toLevel)
	return true
}

func (p *ProxyHandler) applyModelFailover(user *models.User, xModel string) (bool, string, time.Duration) {
	config := conf.OwnerConfigs.GetOrLoadConfig(user.OID)
	if len(config.ModelFailover) == 0 {
		resetModelFailureCounters(user.OID, xModel)
		return false, "", 0
	}

	fallback, ok := config.ModelFailover[xModel]
	if !ok {
		fallback, ok = findModel(config.ModelFailover, xModel)
	}
	if !ok || fallback == "" {
		resetModelFailureCounters(user.OID, xModel)
		return false, "", 0
	}

	if !modelExistsFor(user.OID, fallback) {
		resetModelFailureCounters(user.OID, xModel)
		return false, "", 0
	}

	p.modelFailoverMu.Lock()
	if p.modelFailovers == nil {
		p.modelFailovers = make(map[uint]map[string]*modelFailoverState)
	}
	if _, ok := p.modelFailovers[user.ID]; !ok {
		p.modelFailovers[user.ID] = make(map[string]*modelFailoverState)
	}
	entry, exists := p.modelFailovers[user.ID][xModel]
	if exists && entry.Timer != nil {
		entry.Timer.Stop()
	} else {
		entry = &modelFailoverState{}
		p.modelFailovers[user.ID][xModel] = entry
	}
	entry.UserID = user.ID
	entry.Fallback = fallback
	entry.AppliedAt = time.Now()
	ttl := conf.ModelFailoverTTL
	if ttl <= 0 {
		ttl = time.Hour
	}

	entry.Timer = time.AfterFunc(ttl, func() {
		if p.closing.Load() {
			return
		}
		p.revertModelFailover(user.ID, xModel)
	})
	p.modelFailoverMu.Unlock()

	resetModelFailureCounters(user.OID, xModel)

	log.Printf("\033[1;95mUser %d: model '%s' temporarily mapped to '%s' for failover\033[0m", user.ID, xModel, fallback)
	conf.Redis.AddValueToListWithLimit("ModelFailover", fmt.Sprintf("%s %d %s -> %s", time.Now().Format(conf.TimeFormat), user.ID, xModel, fallback), 1024)

	return true, fallback, ttl
}

func (p *ProxyHandler) revertModelFailover(userID uint, xModel string) {
	if p.closing.Load() {
		return
	}
	p.modelFailoverMu.Lock()
	userEntries, ok := p.modelFailovers[userID]
	if !ok {
		p.modelFailoverMu.Unlock()
		return
	}

	if _, ok := userEntries[xModel]; !ok {
		p.modelFailoverMu.Unlock()
		return
	}

	delete(userEntries, xModel)
	if len(userEntries) == 0 {
		delete(p.modelFailovers, userID)
	}
	p.modelFailoverMu.Unlock()

	log.Printf("\033[1;95mUser %d: model '%s' failover restored\033[0m", userID, xModel)
	conf.Redis.AddValueToListWithLimit("ModelFailover", fmt.Sprintf("%s %d %s restored", time.Now().Format(conf.TimeFormat), userID, xModel), 1024)
}

func (p *ProxyHandler) getFailoverModel(userID uint, xModel string) (string, bool) {
	p.modelFailoverMu.RLock()
	defer p.modelFailoverMu.RUnlock()

	if userEntries, ok := p.modelFailovers[userID]; ok {
		if entry, ok := userEntries[xModel]; ok {
			return entry.Fallback, true
		}
	}
	return "", false
}

// refreshModelFailoverForUserLocked 是内部版本，要求调用者已持有 userMu 锁
func (p *ProxyHandler) refreshModelFailoverForUserLocked(user *models.User) {
	if user == nil {
		return
	}

	// 调用者已经持有锁，直接复制数据
	userMapperCopy := make(map[string]string, len(user.ModelMapper))
	if user.ModelMapper != nil {
		for k, v := range user.ModelMapper {
			userMapperCopy[k] = v
		}
	}

	config := conf.OwnerConfigs.GetOrLoadConfig(user.OID)
	var ownerMapper map[string]string
	var ownerFailover map[string]string
	if config != nil {
		if len(config.ModelMapper) > 0 {
			ownerMapper = config.ModelMapper
		}
		if len(config.ModelFailover) > 0 {
			ownerFailover = config.ModelFailover
		}
	}

	p.modelFailoverMu.Lock()
	userEntries, ok := p.modelFailovers[user.ID]
	if !ok || len(userEntries) == 0 {
		p.modelFailoverMu.Unlock()
		return
	}

	type failoverChange struct {
		model    string
		fallback string
		action   string
		at       time.Time
	}

	changes := make([]failoverChange, 0)

	for model, state := range userEntries {
		var (
			newFallback string
			found       bool
		)

		if ownerFailover != nil {
			if value, ok := ownerFailover[model]; ok {
				newFallback, found = value, true
			} else if value, ok := findModel(ownerFailover, model); ok {
				newFallback, found = value, true
			}
		}

		if found && (newFallback == "" || !modelExistsFor(user.OID, newFallback)) {
			found = false
			newFallback = ""
		}

		if len(userMapperCopy) > 0 {
			if !found {
				if value, ok := userMapperCopy[model]; ok {
					newFallback, found = value, true
				} else if value, ok := findModel(userMapperCopy, model); ok {
					newFallback, found = value, true
				}
				if found && (newFallback == "" || !modelExistsFor(user.OID, newFallback)) {
					found = false
					newFallback = ""
				}
			}
		}

		if !found && ownerMapper != nil {
			if value, ok := ownerMapper[model]; ok {
				newFallback, found = value, true
			} else if value, ok := findModel(ownerMapper, model); ok {
				newFallback, found = value, true
			}
			if found && (newFallback == "" || !modelExistsFor(user.OID, newFallback)) {
				found = false
				newFallback = ""
			}
		}

		if found && newFallback != "" {
			if state.Fallback != newFallback {
				now := time.Now()
				state.Fallback = newFallback
				state.AppliedAt = now
				changes = append(changes, failoverChange{
					model:    model,
					fallback: newFallback,
					action:   "updated",
					at:       now,
				})
			}
		} else {
			if state.Timer != nil {
				state.Timer.Stop()
			}
			delete(userEntries, model)
			changes = append(changes, failoverChange{
				model:  model,
				action: "cleared",
				at:     time.Now(),
			})
		}
	}

	if len(userEntries) == 0 {
		delete(p.modelFailovers, user.ID)
	}
	p.modelFailoverMu.Unlock()

	for _, change := range changes {
		switch change.action {
		case "updated":
			log.Printf("\033[1;95mUser %d: failover for model '%s' updated to '%s' due to mapping change\033[0m", user.ID, change.model, change.fallback)
			conf.Redis.AddValueToListWithLimit("ModelFailover", fmt.Sprintf("%s %d %s -> %s (sync)", change.at.Format(conf.TimeFormat), user.ID, change.model, change.fallback), 1024)
		case "cleared":
			log.Printf("\033[1;95mUser %d: failover for model '%s' cleared due to mapping change\033[0m", user.ID, change.model)
			conf.Redis.AddValueToListWithLimit("ModelFailover", fmt.Sprintf("%s %d %s cleared (sync)", change.at.Format(conf.TimeFormat), user.ID, change.model), 1024)
		}
	}
}

// refreshModelFailoverForUser 是公开版本，会自动获取锁
func (p *ProxyHandler) refreshModelFailoverForUser(user *models.User) {
	if user == nil {
		return
	}

	userMu := p.getUserLock(user.ID)
	userMu.RLock()
	defer userMu.RUnlock()

	p.refreshModelFailoverForUserLocked(user)
}

func (p *ProxyHandler) refreshModelFailoversForOwner(ownerID uint) {
	p.modelFailoverMu.RLock()
	if len(p.modelFailovers) == 0 {
		p.modelFailoverMu.RUnlock()
		return
	}

	userIDs := make([]uint, 0, len(p.modelFailovers))
	for userID := range p.modelFailovers {
		userIDs = append(userIDs, userID)
	}
	p.modelFailoverMu.RUnlock()

	for _, userID := range userIDs {
		user, ok := getUserByID(userID, p)
		if !ok || user == nil {
			continue
		}
		if user.OID != ownerID {
			continue
		}
		p.refreshModelFailoverForUser(user)
	}
}

func (p *ProxyHandler) notifyGroupFailover(user *models.User, model string, fromLevel, toLevel int, ttl time.Duration) {
	if user == nil {
		return
	}
	threshold := conf.ModelFailoverThreshold
	if threshold <= 0 {
		threshold = 5
	}
	if err := SendGroupFailoverEmail(p, user, model, fromLevel, toLevel, ttl, threshold); err != nil {
		log.Printf("Failed to enqueue group failover email: %v", err)
	}
}

func (p *ProxyHandler) notifyModelFailover(user *models.User, model, fallback string, ttl time.Duration) {
	if user == nil {
		return
	}
	threshold := conf.ModelFailoverThreshold
	if threshold <= 0 {
		threshold = 5
	}
	if err := SendModelFailoverEmail(p, user, model, fallback, ttl, threshold); err != nil {
		log.Printf("Failed to enqueue model failover email: %v", err)
	}
}

func (p *ProxyHandler) incrUserTokenUsage(usage *Usage, model string) {
	if usage == nil || !usage.TrackBusinessQuota {
		return
	}
	tokens := int64(tokenSummaryFromUsage(usage).ProcessedTotal)
	if tokens <= 0 {
		return
	}

	now := time.Now()
	date := p.limitDate()
	modelLimit, hasModelLimit := p.lockedModelLimit(usage.User, model)

	if conf.SingleMode {
		if hasTokenLimit(usage.User.TPM) {
			p.local.IncrWithExpiry(fmt.Sprintf("TPM:%d", usage.User.ID), tokens, time.Minute)
		}
		if hasTokenLimit(usage.User.TPH) {
			p.local.IncrWithExpiry(fmt.Sprintf("TPH:%d", usage.User.ID), tokens, time.Hour)
		}
		if hasTokenLimit(usage.User.TPD) {
			p.incrDayCounter(userDailyTokenKey(usage.User.ID, date), tokens, now)
		}

		if hasModelLimit {
			if hasTokenLimit(modelLimit.TPM) {
				p.local.IncrWithExpiry(fmt.Sprintf("TPM:%d:%s", usage.User.ID, model), tokens, time.Minute)
			}
			if hasTokenLimit(modelLimit.TPH) {
				p.local.IncrWithExpiry(fmt.Sprintf("TPH:%d:%s", usage.User.ID, model), tokens, time.Hour)
			}
			if hasTokenLimit(modelLimit.TPD) {
				p.incrDayCounter(modelDailyTokenKey(usage.User.ID, model, date), tokens, now)
			}
		}
	} else {
		if hasTokenLimit(usage.User.TPM) || hasTokenLimit(usage.User.TPH) {
			conf.Redis.TokenLimit(usage.User, tokens)
		}
		if hasTokenLimit(usage.User.TPD) {
			p.incrDayCounter(userDailyTokenKey(usage.User.ID, date), tokens, now)
		}

		if hasModelLimit {
			if hasTokenLimit(modelLimit.TPM) || hasTokenLimit(modelLimit.TPH) {
				conf.Redis.ModelTokenLimit(usage.User.ID, model, tokens, &modelLimit)
			}
			if hasTokenLimit(modelLimit.TPD) {
				p.incrDayCounter(modelDailyTokenKey(usage.User.ID, model, date), tokens, now)
			}
		}
	}
}

func (p *ProxyHandler) handleProxyResponse(w http.ResponseWriter, r *http.Request, secretKey, authHeader string, user *models.User, requestN int64, proxyStartTime time.Time, quota *requestQuotaState) {
	if quota == nil {
		quota = newRequestQuotaState(user)
	}
	if adapter := wsAdapterForPath(r.URL.Path); adapter != nil && isWebSocketRequest(r) {
		p.handleWebSocketProxy(w, r, secretKey, user, requestN, proxyStartTime, adapter, quota)
		return
	}
	if isLiveSessionPath(r.URL.Path) {
		p.handleLiveSession(w, r, secretKey, user, requestN, quota)
		return
	}
	if isRealtimeCallPath(r.URL.Path) {
		p.handleRealtimeCall(w, r, secretKey, authHeader, user, requestN, quota)
		return
	}

	switch r.URL.Path {
	case "/dashboard/status":
		// The console opens with this call.
		p.noteCaller(user.ID, r)
		balance := models.CalculateBalance(user.CreditBalance)
		manage, _ := canManageUserTree(user, balance)
		owner := user.ID == user.OID
		response := UserStatus{
			Object:         "user_status",
			ID:             user.ID,
			DNA:            user.DNA,
			Name:           user.Name,
			Email:          user.Email,
			Alias:          user.Alias,
			PublicKey:      user.PublicKey,
			Balance:        balance,
			Role:           user.Role,
			Factor:         user.Factor,
			Manage:         manage,
			Owner:          owner,
			PlanFollows:    planFollowsParent(user),
			Suspended:      user.Suspended,
			UserMinBalance: conf.UserMinBalance,
			UserApiBalance: conf.UserApiBalance,
			SupportQRCode:  resolveSupportQRCode(user),
		}
		writeJSONResponse(w, response)
		return
	case "/dashboard/info", "/dashboard/live":
		live := r.URL.Path == "/dashboard/live"
		response := p.userInfo(user, live)
		response.DNA = user.DNA
		response.InvoiceInfo = user.InvoiceInfo
		if live {
			response.Object = "user_live"
		}
		writeJSONResponse(w, response)
		return
	case "/dashboard/bill":
		query := r.URL.Query()
		var startDate, endDate string
		var startTime, endTime time.Time
		var ok bool

		endTime = time.Now()
		endDate = endTime.Format(conf.DateFormat)
		if days, err := strconv.Atoi(query.Get("days")); err == nil && days > 0 {
			startTime = time.Now().AddDate(0, 0, -days)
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

		if endTime.Sub(startTime) > 365*24*time.Hour*3 {
			startTime = endTime.AddDate(-3, 0, 0)
			p.deductUserCredit(user, conf.XAPIFee*5)
		}

		if endTime.Sub(startTime) > 30*24*time.Hour {
			p.deductUserCredit(user, conf.XAPIFee)
		}

		usageData, err := p.usage.GetUserUsageRange(user.ID, startTime, endTime, conf.Redis)
		if err != nil {
			log.Printf("Failed to load bill for user %d: %v", user.ID, err)
			http.Error(w, "Failed to get user usage", http.StatusInternalServerError)
			return
		}

		response := transformUsageData(usageData)
		writeJSONResponse(w, response)
		return
	case "/dashboard/logs":
		balance := models.CalculateBalance(user.CreditBalance)
		if allowed, reason := canManageUserTree(user, balance); !allowed {
			http.Error(w, reason, http.StatusForbidden)
			return
		}

		query := r.URL.Query()
		page, _ := strconv.Atoi(query.Get("page"))
		size, _ := strconv.Atoi(query.Get("size"))

		if page < 1 {
			page = 1
		}
		if size < 1 || size > 100 {
			size = 24
		}

		filters := map[string]string{
			"action":    query.Get("action"),
			"target_id": query.Get("target_id"),
			"status":    query.Get("status"),
		}

		var logs []OperationLog
		var total int64
		var err error

		logs, total, err = p.getOperation(user.ID, page, size, filters)

		if err != nil {
			http.Error(w, "Failed to get logs", http.StatusInternalServerError)
			return
		}

		response := map[string]interface{}{
			"logs":     logs,
			"total":    total,
			"page":     page,
			"size":     size,
			"has_more": int64(page*size) < total,
		}

		writeJSONResponse(w, response)
		return
	case "/dashboard/news":
		response, err := p.getAllNews(user)
		if err != nil {
			http.Error(w, "Failed to get news", http.StatusInternalServerError)
			return
		}

		writeJSONResponse(w, response)
		if len(response.UserNews) > 0 {
			if err := p.delAllNews(fmt.Sprintf("news:user:%d", user.ID)); err != nil {
				log.Printf("Failed to clear user news for user %d: %v", user.ID, err)
			}
		}
		return
	case "/dashboard/ips":
		response, err := p.callerIPsFor(user, time.Now())
		if err != nil {
			http.Error(w, "Failed to get caller addresses", http.StatusInternalServerError)
			return
		}
		writeJSONResponse(w, response)
		return
	case "/dashboard/models", "/v1/models", "/models":
		modelsJSON, err := buildModelListJSON(user)
		if err != nil {
			http.Error(w, "Failed to get models", http.StatusInternalServerError)
			return
		}
		writeJSONBytes(w, modelsJSON)
		return
	case "/user/balance", "/v1/user/balance":
		writeDeepSeekBalance(w, user)
		return
	}

	if strings.HasPrefix(r.URL.Path, "/dashboard/") {
		http.NotFound(w, r)
		return
	}

	videoRoute := classifyVideoRoute(r.Method, r.URL.Path)
	var videoJob *resolvedVideoJob
	switch videoRoute.kind {
	case videoRouteCreate:
		// The small JSON response must remain directly inspectable so request_id
		// can be replaced before any bytes reach the client.
		r.Header.Set("Accept-Encoding", "identity")
	case videoRoutePoll:
		var err error
		videoJob, err = p.resolveVideoJobID(user, secretKey, videoRoute.requestID)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errUnavailableVideoJob) {
				status = http.StatusServiceUnavailable
			}
			http.Error(w, err.Error(), status)
			return
		}
		r.URL.Path = videoRoute.basePath + videoJob.requestID
		r.URL.RawPath = ""
	}

	ownerConfig := conf.OwnerConfigs.GetOrLoadConfig(user.OID)
	bodyBytes, xModel, yModel, stream, bodyFields, err := p.processBody(r, user, requestN, ownerConfig)
	if err != nil {
		p.deductUserCreditWithFunding(user, conf.XAPIFee, quota.fundingSource(), quota.shouldTrackBusinessUsage())
		status := http.StatusBadRequest
		if errors.Is(err, errRequestBodyTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, err.Error(), status)
		return
	}

	// processBody derives stream from JSON request bodies.  GET/native provider
	// streaming routes (for example Gemini streamGenerateContent?alt=sse) can
	// have no JSON body, so use the same transport-level detector here as well.
	// Keeping those responses uncompressed lets the incremental usage tracker
	// see event text instead of encoded bytes.
	if stream || isStreamRequest(r, false) {
		// Force an uncompressed upstream response for streaming requests: a
		// compressed SSE stream cannot flow through the incremental usage
		// tracker and would be buffered whole in memory until the request
		// ends (see prepareCapture). SSE gains little from compression, and
		// clients are always allowed to receive identity.
		r.Header.Set("Accept-Encoding", "identity")
	}

	if (isDeepSeekEndpointModel(xModel) || isDeepSeekEndpointModel(yModel)) && (xModel != yModel || yModel != deepSeekEndpointModel(r.URL.Path)) {
		http.Error(w, fmt.Sprintf("The model `%s` is not available on this endpoint.", yModel), http.StatusBadRequest)
		return
	}

	level := p.getLevelWithConfig(user, yModel, ownerConfig)
	if videoJob != nil {
		level = videoJob.level
	}

	limitModel := ""
	if conf.UserFilter {
		authorized, status, resolvedLimitModel, err := modelAclWithConfig(user, xModel, yModel, p, quota, ownerConfig)
		if !authorized && r.Method == http.MethodPost {
			p.deductUserCreditWithFunding(user, conf.XAPIFee, quota.fundingSource(), quota.shouldTrackBusinessUsage())
			http.Error(w, err.Error(), status)
			return
		}
		limitModel = resolvedLimitModel
	}

	var sessionHash string
	var key *models.Key
	var index, length uint32
	if videoJob != nil {
		key, index, length = videoJob.key, videoJob.index, videoJob.length
	} else {
		sessionHash = p.stickySessionHashForRequest(user, level, r, bodyFields)
		key, index, length = p.getKeyByRoundRobin(user, secretKey, level, requestN, sessionHash)
	}
	deepSeek := isDeepSeekKey(key)
	if deepSeek && misspelled(r.URL.Path) {
		http.NotFound(w, r)
		return
	}
	if fileIDs := requestFileIDs(r.URL.Path, bodyBytes, deepSeek); len(fileIDs) > 0 {
		if key, index, length, err = p.fileKey(user, secretKey, fileIDs); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errFileUnavailable) {
				status = http.StatusServiceUnavailable
			}
			http.Error(w, err.Error(), status)
			return
		}
		level = key.Level
	}
	if key == nil {
		http.Error(w, "No available key", http.StatusInternalServerError)
		return
	}
	fileID, isFiles := filePathID(r.URL.Path)
	if isFiles && isDeepSeekKey(key) {
		switch {
		case fileID == "" && r.Method == http.MethodGet:
			serveFileList(w, r, user)
			return
		case fileID == "" && r.Method == http.MethodPost:
			if home, homeIndex, homeLength := p.fileHomeKey(user, secretKey); home != nil {
				key, index, length, level = home, homeIndex, homeLength, home.Level
			}
		}
		// trackFiles reads the upload response to record the new file.
		r.Header.Set("Accept-Encoding", "identity")
	}
	// DeepSeek finishes, stores and bills an upload or a recognition whether
	// or not the client waits for it. Stay with the upstream to the end, for
	// no longer than its own limits, to record and settle what it did.
	outlivesClient := deepSeek && r.Method == http.MethodPost && ((isFiles && fileID == "") || deepSeekTool(r.URL.Path) == "ocr")
	if outlivesClient {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), deepSeekParseTimeout)
		defer cancel()
		r = r.WithContext(ctx)
	}

	proxy, r := p.setProxyRewrite(r, authHeader, secretKey, level, user, key, index, length, bodyBytes, bodyFields, xModel, yModel, sessionHash, requestN)
	if data := requestContextData(r); data != nil {
		data.OwnerConfig = ownerConfig
		data.OutlivesClient = outlivesClient
	}

	// 创建自定义的 ResponseWriter
	rw := newResponseWriter(w, shouldCaptureResponseBody(r), requestContextData(r))
	defer releaseResponseWriter(rw)

	// 从代理接到请求到转发处理的时间
	proxyTime := time.Since(proxyStartTime)

	// Settlement is a deferred step, so it runs exactly once no matter how the
	// proxy returns: a normal end of stream, a client that disconnected
	// mid-response (httputil raises http.ErrAbortHandler), or any other panic. This is the single backstop for "the tail never ran": there is
	// no second billing path to race against, no timer and no assumed token
	// count — the estimate comes from what the tracker actually observed.
	//
	// Everything the settlement needs is captured before the proxy runs, so the
	// deferred step never reads state a panicking proxy could have left behind.
	settlement := proxySettlement{
		rw:             rw,
		r:              r,
		user:           user,
		key:            key,
		quota:          quota,
		bodyBytes:      bodyBytes,
		secretKey:      secretKey,
		xModel:         xModel,
		yModel:         yModel,
		limitModel:     limitModel,
		level:          level,
		poolLength:     length,
		stream:         stream,
		requestN:       requestN,
		proxyStartTime: proxyStartTime,
		proxyTime:      proxyTime,
	}
	serveThenSettle(func() { proxy.ServeHTTP(rw, r) }, func(aborted bool) {
		if aborted && rw.streamTracker != nil {
			rw.streamTracker.aborted = true
		}
		p.settleProxyRequest(settlement)
	})
}

// proxySettlement is the input contract of settleProxyRequest: the request,
// the route it was sent on and the timing the accounting needs. Assembled once,
// before the proxy runs.
type proxySettlement struct {
	rw             *responseWriter
	r              *http.Request
	user           *models.User
	key            *models.Key
	quota          *requestQuotaState
	bodyBytes      []byte
	secretKey      string
	xModel         string
	yModel         string
	limitModel     string
	level          int
	poolLength     uint32
	stream         bool
	requestN       int64
	proxyStartTime time.Time
	proxyTime      time.Duration
}

// settleProxyRequest is the post-proxy tail: usage capture and fallback
// charging, model/group failover and key health. It runs
// exactly once per proxied request via serveThenSettle, whatever way the proxy
// returned.
func (p *ProxyHandler) settleProxyRequest(s proxySettlement) {
	rw, r, user, key, quota := s.rw, s.r, s.user, s.key, s.quota
	bodyBytes, secretKey := s.bodyBytes, s.secretKey
	xModel, yModel, limitModel := s.xModel, s.yModel, s.limitModel
	level, length, stream := s.level, s.poolLength, s.stream
	requestN, proxyStartTime, proxyTime := s.requestN, s.proxyStartTime, s.proxyTime

	// 一次代理处理总时间
	responseTime := time.Since(proxyStartTime)

	p.noteSampledCaller(user, r)

	if r.Method == http.MethodPost {
		hasRequestBody := bodyBytes != nil && len(bodyBytes) > 0
		requestSucceeded := rw.statusCode == http.StatusOK || isSuccessfulVideoGeneration(rw.statusCode, r)
		if shouldCalculateResponseUsage(rw.statusCode, r) && hasRequestBody {
			if modelExistsFor(user.OID, yModel) {
				usageLevel, usageKeyID := level, uint(0)
				if data := requestContextData(r); data != nil {
					usageLevel, usageKeyID = data.Level, data.Key.ID
				}
				usageRW := detachResponseWriter(rw)
				p.asyncUsageWG.Add(1)
				go func(usageRW *responseWriter) {
					defer p.asyncUsageWG.Done()
					defer releaseResponseWriter(usageRW)
					usage, err := p.calculateUsage(usageRW, r, stream, user, bodyBytes, usageRW.body.Bytes(), secretKey, xModel, yModel, requestN, proxyTime, responseTime, usageLevel)
					usage.KeyID = usageKeyID
					usage.LimitModel = limitModel
					usage.FundingSource = quota.fundingSource()
					usage.TrackBusinessQuota = quota.shouldTrackBusinessUsage()
					if err != nil {
						p.deductUserCreditWithFunding(user, conf.XAPIFee, quota.fundingSource(), quota.shouldTrackBusinessUsage())
						log.Printf("Failed to calculate: %v. %d [ %d %s %d.%d %d ]", err, requestN, user.Role, user.Name, user.PID, user.ID, user.Level)
						// A failed usage parse is one terminal billing decision: charge the
						// configured fallback fee and do not enqueue a zero/partial Usage
						// record that could be charged a second time by handleUsage.
						return
					}
					stampUsagePeriod(&usage, time.Now())
					select {
					case p.usageChan <- usage:
					default:
						if usage.UsageSource != usageSourceUnavailable {
							p.deductUserCreditWithFunding(user, conf.XAPIFee, quota.fundingSource(), quota.shouldTrackBusinessUsage())
						}
						log.Printf("Warning: usageChan is full. %v [ %d %d %s %d.%d %d ]", err, requestN, user.Role, user.Name, user.PID, user.ID, user.Level)
					}
				}(usageRW)
			} else if requestSucceeded {
				if strings.Contains(r.URL.String(), "files") {
					SendInfoEmail(p, user, key, yModel, r.URL.String(), "XAI files", "")
				} else if strings.Contains(r.URL.String(), "fine_tuning") {
					SendInfoEmail(p, user, key, yModel, r.URL.String(), "XAI fine_tuning", "")
				} else {
					p.deductUserCreditWithFunding(user, conf.XAPIFee, quota.fundingSource(), quota.shouldTrackBusinessUsage())
					SendInfoEmail(p, user, key, yModel, r.URL.String(), "XAI Unknown Model", "")
					log.Printf("\033[1;91mUnknown \033[0m\033[1;97m%s\033[0m '%s' [\033[0;97m %s %d.%d %d \033[0m] %d %d %s", yModel, r.URL, user.Name, user.PID, user.ID, user.Level, key.Level, key.ID, key.Provider)
				}
			}
		}
		// A billable image error remains an error for failover and key health.
		// Video creation, however, may legitimately return any 2xx status.
		if !requestSucceeded || !hasRequestBody {
			// A model-specific capability miss blames neither the model nor the
			// key, and a client that left before the answer blames nobody.
			blameless := false
			var requestOwnerConfig *conf.OwnerConfig
			if data := requestContextData(r); data != nil {
				blameless = data.ModelNotSupportedRetry || data.ClientGone
				requestOwnerConfig = data.OwnerConfig
			}
			if !blameless {
				triggered, switchedGroup, targetLevel, groupTTL := p.switchOver(yModel, level, user.OID, rw.statusCode, user.Gear > 0, requestOwnerConfig)
				if triggered {
					if switchedGroup {
						p.notifyGroupFailover(user, yModel, level, targetLevel, groupTTL)
					} else {
						if applied, fallback, ttl := p.applyModelFailover(user, yModel); applied {
							p.notifyModelFailover(user, yModel, fallback, ttl)
						}
					}
				}
			}
			if !blameless && user.Gear > 0 && length > 1 && xstring.Contains(conf.StatusCodes, rw.statusCode) && !keyDisabledMarkerExists(key.ID) {
				p.sleepKey(key, user)
			}
			log.Printf("\033[1;93m%s\033[0m %d '%s' %s %d [\033[0;97m %s %d.%d %d \033[0m] %d %d %s", proxyStartTime.Format("15:04:05"), rw.statusCode, yModel, r.URL, requestN, user.Name, user.PID, user.ID, user.Level, key.Level, key.ID, key.Provider)
		}
	}
}

// serveThenSettle runs serve, then settle — with settle guaranteed to run
// exactly once even when serve panics, and told whether the proxy aborted the
// response. httputil.ReverseProxy panics with
// http.ErrAbortHandler whenever copying the upstream body to the client fails
// (for example a mid-stream disconnect) and net/http would recover that in the
// connection goroutine, unwinding past every usage, failover and key-health
// step. Tokens the upstream had already produced would then never be billed.
//
// Any panic is re-raised after settlement so net/http keeps its own abort
// semantics for ErrAbortHandler and its stack trace for real bugs.
func serveThenSettle(serve func(), settle func(aborted bool)) {
	defer func() {
		recovered := recover()
		settle(recovered == http.ErrAbortHandler)
		if recovered != nil {
			panic(recovered)
		}
	}()
	serve()
}

func modelAclWithConfig(user *models.User, requestedModel, upstreamModel string, p *ProxyHandler, quota *requestQuotaState, config *conf.OwnerConfig) (bool, int, string, error) {
	if requestedModel == "" && upstreamModel == "" {
		return true, http.StatusOK, "", nil
	}

	displayModel := displayModelName(requestedModel, upstreamModel, "")

	if len(user.AllowModels) > 0 {
		// None is the persisted deny-all sentinel, never a model identifier.
		// Check it before exact candidates so a request literally named "None"
		// (possibly mapped to a real upstream model) cannot bypass deny-all.
		if _, denyAll := user.AllowModels["None"]; denyAll {
			return false, http.StatusForbidden, "", fmt.Errorf("Access denied: You are not authorized to use the '%s' model", displayModel)
		}
		authorized := false
		for _, candidate := range modelCandidates(user, requestedModel, upstreamModel) {
			if _, ok := user.AllowModels[candidate]; ok {
				authorized = true
				break
			}
			for key := range user.AllowModels {
				if strings.Contains(key, "*") && matchWildcard(key, candidate) {
					authorized = true
					break
				}
			}
			if authorized {
				break
			}
		}
		if !authorized {
			return false, http.StatusForbidden, "", fmt.Errorf("Access denied: You are not authorized to use the '%s' model", displayModel)
		}
	}

	limitModel, modelLimit, ok := resolveModelLimitTargetWithConfig(user, requestedModel, upstreamModel, config)
	if !ok || !modelLimitEnabled(modelLimit) {
		return true, http.StatusOK, limitModel, nil
	}
	if quota != nil && !quota.businessQuotaEnabled() {
		return true, http.StatusOK, limitModel, nil
	}

	if displayModel == "" {
		displayModel = limitModel
	}

	now := time.Now()
	date := p.limitDate()
	if conf.SingleMode && (hasRequestLimit(modelLimit.RPD) || hasTokenLimit(modelLimit.TPD)) {
		p.ensureSingleModeModelDayCountersLoaded(user, limitModel, date, quota)
	}
	cooldownKey := modelCooldownKey(user.ID, limitModel)
	if reason, active := p.activeCooldown(cooldownKey, now, func(reason limitReasonCode) bool {
		return p.modelCooldownStillActive(user.ID, limitModel, modelLimit, reason, date)
	}); active {
		if quota != nil && quota.switchToPayg(user) {
			return true, http.StatusOK, limitModel, nil
		}
		switch reason {
		case "RPM":
			return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("Too many requests for model '%s', Rate limit RPM %d reached.", displayModel, modelLimit.RPM)
		case "RPH":
			return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("Too many requests for model '%s', Rate limit RPH %d reached.", displayModel, modelLimit.RPH)
		case "RPD":
			return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("Too many requests for model '%s', Rate limit RPD %d reached.", displayModel, modelLimit.RPD)
		case "TPM":
			return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("TPM exceeded for model '%s': %d.", displayModel, modelLimit.TPM)
		case "TPH":
			return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("TPH exceeded for model '%s': %d.", displayModel, modelLimit.TPH)
		case "TPD":
			return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("TPD exceeded for model '%s': %d.", displayModel, modelLimit.TPD)
		}
	}

	if quota != nil && quota.Profile == quotaProfileSubscriptionWithAddonBypass && quota.fundingSource() == models.FundingSourceSubscription {
		return p.modelAclSubscriptionChannel(user, limitModel, displayModel, modelLimit, quota, cooldownKey, now, date)
	}

	if conf.SingleMode {
		if hasRequestLimit(modelLimit.RPM) {
			rpm, _ := p.local.IncrWithExpiry(fmt.Sprintf("RPM:%d:%s", user.ID, limitModel), 1, time.Minute)
			if rpm > modelLimit.RPM {
				p.touchCooldown(cooldownKey, limitReasonRPM, now)
				return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("Too many requests for model '%s', Rate limit RPM %d reached.", displayModel, modelLimit.RPM)
			}
		}

		if hasRequestLimit(modelLimit.RPH) {
			rph, _ := p.local.IncrWithExpiry(fmt.Sprintf("RPH:%d:%s", user.ID, limitModel), 1, time.Hour)
			if rph > modelLimit.RPH {
				p.touchCooldown(cooldownKey, limitReasonRPH, now)
				return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("Too many requests for model '%s', Rate limit RPH %d reached.", displayModel, modelLimit.RPH)
			}
		}

		if hasRequestLimit(modelLimit.RPD) {
			if allowed := p.tryConsumeDailyRequest(modelDailyRequestKey(user.ID, limitModel, date), modelLimit.RPD, now); !allowed {
				p.touchCooldown(cooldownKey, limitReasonRPD, now)
				return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("Too many requests for model '%s', Rate limit RPD %d reached.", displayModel, modelLimit.RPD)
			}
		}

		if hasTokenLimit(modelLimit.TPM) {
			tpm := p.local.Get(fmt.Sprintf("TPM:%d:%s", user.ID, limitModel))
			if tpm > modelLimit.TPM {
				p.touchCooldown(cooldownKey, limitReasonTPM, now)
				return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("TPM exceeded for model '%s': %d.", displayModel, modelLimit.TPM)
			}
		}

		if hasTokenLimit(modelLimit.TPH) {
			tph := p.local.Get(fmt.Sprintf("TPH:%d:%s", user.ID, limitModel))
			if tph > modelLimit.TPH {
				p.touchCooldown(cooldownKey, limitReasonTPH, now)
				return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("TPH exceeded for model '%s': %d.", displayModel, modelLimit.TPH)
			}
		}

		if hasTokenLimit(modelLimit.TPD) {
			tpd := p.local.Get(modelDailyTokenKey(user.ID, limitModel, date))
			if tpd > modelLimit.TPD {
				p.touchCooldown(cooldownKey, limitReasonTPD, now)
				return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("TPD exceeded for model '%s': %d.", displayModel, modelLimit.TPD)
			}
		}
	} else {
		if hasRequestLimit(modelLimit.RPM) || hasRequestLimit(modelLimit.RPH) {
			allowed, reason := conf.Redis.ModelRateLimit(user.ID, limitModel, &modelLimit)
			if !allowed {
				p.touchCooldown(cooldownKey, limitReasonFromString(reason), now)
				switch reason {
				case "RPM":
					return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("Too many requests for model '%s', Rate limit RPM %d reached.", displayModel, modelLimit.RPM)
				case "RPH":
					return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("Too many requests for model '%s', Rate limit RPH %d reached.", displayModel, modelLimit.RPH)
				}
			}
		}

		if hasRequestLimit(modelLimit.RPD) {
			if allowed := p.tryConsumeDailyRequest(modelDailyRequestKey(user.ID, limitModel, date), modelLimit.RPD, now); !allowed {
				p.touchCooldown(cooldownKey, limitReasonRPD, now)
				return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("Too many requests for model '%s', Rate limit RPD %d reached.", displayModel, modelLimit.RPD)
			}
		}

		if hasTokenLimit(modelLimit.TPM) || hasTokenLimit(modelLimit.TPH) {
			allowed, reason := conf.Redis.ModelTokenLimit(user.ID, limitModel, 0, &modelLimit)
			if !allowed {
				p.touchCooldown(cooldownKey, limitReasonFromString(reason), now)
				switch reason {
				case "TPM":
					return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("TPM exceeded for model '%s': %d.", displayModel, modelLimit.TPM)
				case "TPH":
					return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("TPH exceeded for model '%s': %d.", displayModel, modelLimit.TPH)
				}
			}
		}

		if hasTokenLimit(modelLimit.TPD) {
			tpd := p.getCounterValue(modelDailyTokenKey(user.ID, limitModel, date))
			if tpd > modelLimit.TPD {
				p.touchCooldown(cooldownKey, limitReasonTPD, now)
				return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("TPD exceeded for model '%s': %d.", displayModel, modelLimit.TPD)
			}
		}
	}

	return true, http.StatusOK, limitModel, nil
}

func modelAcl(user *models.User, requestedModel, upstreamModel string, p *ProxyHandler, quota *requestQuotaState) (bool, int, string, error) {
	return modelAclWithConfig(user, requestedModel, upstreamModel, p, quota, conf.OwnerConfigs.GetOrLoadConfig(user.OID))
}

func (p *ProxyHandler) modelAclSubscriptionChannel(user *models.User, limitModel, displayModel string, modelLimit models.ModelLimit, quota *requestQuotaState, cooldownKey string, now time.Time, date string) (bool, int, string, error) {
	requestChecks := []struct {
		code  limitReasonCode
		limit int64
	}{
		{code: limitReasonRPM, limit: modelLimit.RPM},
		{code: limitReasonRPH, limit: modelLimit.RPH},
	}
	for _, check := range requestChecks {
		if !hasRequestLimit(check.limit) {
			continue
		}
		localKey, redisKey, _ := modelRequestWindowKeys(user.ID, limitModel, check.code)
		if current := p.getBackendCounterValue(localKey, redisKey); current >= check.limit {
			if quota.switchToPayg(user) {
				return true, http.StatusOK, limitModel, nil
			}
			p.touchCooldown(cooldownKey, check.code, now)
			return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("Too many requests for model '%s', Rate limit %s %d reached.", displayModel, limitReasonString(check.code), check.limit)
		}
	}

	if hasRequestLimit(modelLimit.RPD) {
		if current := p.getCounterValue(modelDailyRequestKey(user.ID, limitModel, date)); current >= modelLimit.RPD {
			if quota.switchToPayg(user) {
				return true, http.StatusOK, limitModel, nil
			}
			p.touchCooldown(cooldownKey, limitReasonRPD, now)
			return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("Too many requests for model '%s', Rate limit RPD %d reached.", displayModel, modelLimit.RPD)
		}
	}

	tokenChecks := []struct {
		code  limitReasonCode
		limit int64
	}{
		{code: limitReasonTPM, limit: modelLimit.TPM},
		{code: limitReasonTPH, limit: modelLimit.TPH},
	}
	for _, check := range tokenChecks {
		if !hasTokenLimit(check.limit) {
			continue
		}
		localKey, redisKey := modelTokenWindowKeys(user.ID, limitModel, check.code)
		if current := p.getBackendCounterValue(localKey, redisKey); current > check.limit {
			if quota.switchToPayg(user) {
				return true, http.StatusOK, limitModel, nil
			}
			p.touchCooldown(cooldownKey, check.code, now)
			return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("%s exceeded for model '%s': %d.", limitReasonString(check.code), displayModel, check.limit)
		}
	}

	if hasTokenLimit(modelLimit.TPD) {
		if current := p.getCounterValue(modelDailyTokenKey(user.ID, limitModel, date)); current > modelLimit.TPD {
			if quota.switchToPayg(user) {
				return true, http.StatusOK, limitModel, nil
			}
			p.touchCooldown(cooldownKey, limitReasonTPD, now)
			return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("TPD exceeded for model '%s': %d.", displayModel, modelLimit.TPD)
		}
	}

	consumed := make([]consumedWindowCounter, 0, 2)
	for _, check := range requestChecks {
		if !hasRequestLimit(check.limit) {
			continue
		}
		localKey, redisKey, ttl := modelRequestWindowKeys(user.ID, limitModel, check.code)
		if allowed := p.tryConsumeWindowCounter(localKey, redisKey, check.limit, ttl); !allowed {
			p.rollbackWindowCounters(consumed)
			if quota.switchToPayg(user) {
				return true, http.StatusOK, limitModel, nil
			}
			p.touchCooldown(cooldownKey, check.code, now)
			return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("Too many requests for model '%s', Rate limit %s %d reached.", displayModel, limitReasonString(check.code), check.limit)
		}
		consumed = append(consumed, consumedWindowCounter{
			localKey: localKey,
			redisKey: redisKey,
		})
	}

	if hasRequestLimit(modelLimit.RPD) {
		if allowed := p.tryConsumeDailyRequest(modelDailyRequestKey(user.ID, limitModel, date), modelLimit.RPD, now); !allowed {
			p.rollbackWindowCounters(consumed)
			if quota.switchToPayg(user) {
				return true, http.StatusOK, limitModel, nil
			}
			p.touchCooldown(cooldownKey, limitReasonRPD, now)
			return false, http.StatusTooManyRequests, limitModel, fmt.Errorf("Too many requests for model '%s', Rate limit RPD %d reached.", displayModel, modelLimit.RPD)
		}
	}

	return true, http.StatusOK, limitModel, nil
}

func resourcesAcl(resources map[string]struct{}, resource string, p *ProxyHandler, id uint) bool {
	_ = p
	_ = id
	if len(resources) == 0 {
		return true
	}
	if _, authorized := resources[resource]; authorized {
		return true
	}

	for r := range resources {
		if strings.HasPrefix(resource, r) {
			return true
		}
	}
	return false
}

func shouldEnforceResourcesAcl(path, method string, isWebSocket bool) bool {
	if isWebSocket {
		return true
	}
	if method == http.MethodOptions {
		return false
	}
	if method == http.MethodGet && isResourcesAclFreeGet(path) {
		return false
	}
	return true
}

func isResourcesAclFreeGet(path string) bool {
	if strings.HasPrefix(path, "/dashboard/") {
		return true
	}

	switch path {
	case "/models", "/v1/models", "/user/balance", "/v1/user/balance":
		return true
	default:
		return false
	}
}

func requestFilter(w http.ResponseWriter, r *http.Request) (string, string, error) {
	secretKey, authHeader := getSecretKey(r)

	if xstring.IsValidKey(secretKey, "sk-Xvs") {
		return secretKey, authHeader, nil
	} else {
		return "", "", fmt.Errorf("You didn't provide an API key. You need to provide your API key in an Authorization header using Bearer auth (i.e. Authorization: Bearer YOUR_KEY)")
	}
}

func getIP(r *http.Request) string {
	return conf.GetClientIP(r)
}

func netAcl(r *http.Request, user *models.User, p *ProxyHandler) (bool, string) {
	_ = p
	if len(user.AllowIPs) == 0 {
		return true, ""
	}

	ip := getIP(r)
	if _, authorized := user.AllowIPs[ip]; authorized {
		return true, ip
	}

	parsedIP := net.ParseIP(ip)
	if parsedIP == nil {
		return false, ip
	}

	for cidr := range user.AllowIPs {
		if _, ipNet, err := net.ParseCIDR(cidr); err == nil && ipNet.Contains(parsedIP) {
			return true, ip
		}
	}

	return false, ip
}

func userFilter(user *models.User, path, method string, isWebSocket bool, p *ProxyHandler, quota *requestQuotaState) (int, error) {
	if !user.Status {
		return http.StatusForbidden, fmt.Errorf("Your account is inactive. Please contact support.")
	}

	if quota == nil {
		quota = newRequestQuotaState(user)
	}

	dashboardAccess := method == http.MethodGet && (strings.HasPrefix(path, "/dashboard/") || trimV1(path) == "/user/balance")

	if user.Suspended {
		if dashboardAccess {
			return http.StatusOK, nil
		}
		return http.StatusTooManyRequests, fmt.Errorf("Your API access has been temporarily suspended, please check your plan and billing details.")
	}

	// Quota checks only read CreditUsed; copy no stats.
	getQuotaUsage := p.usage.GetUserUsageTotals
	if quota.Profile == quotaProfileSubscriptionWithAddonBypass {
		getQuotaUsage = p.usage.GetUserQuotaUsageTotalsStrict
	}

	if quota.businessQuotaEnabled() {
		date, month := p.currentUsagePeriod()
		dailyCreditUsed, _ := getQuotaUsage(conf.Redis, user.ID, date)
		if dailyCreditUsed > user.DailyLimit {
			if quota.switchToPayg(user) {
				goto balanceCheck
			}
			if dashboardAccess {
				return http.StatusOK, nil
			}
			return http.StatusTooManyRequests, fmt.Errorf("You exceeded your current daily quota, please check your plan and billing details. CreditUsedDaily / DailyLimit: %.2f/%.2f [ %s %d %d ]", dailyCreditUsed, user.DailyLimit, user.Name, user.ID, user.Level)
		}
		monthlyCreditUsed, _ := getQuotaUsage(conf.Redis, user.ID, month)
		if monthlyCreditUsed > user.HardLimit {
			if quota.switchToPayg(user) {
				goto balanceCheck
			}
			if dashboardAccess {
				return http.StatusOK, nil
			}
			return http.StatusTooManyRequests, fmt.Errorf("You exceeded your current quota, please check your plan and billing details. CreditUsed / HardLimit: %.2f/%.2f [ %s %d %d ]", monthlyCreditUsed, user.HardLimit, user.Name, user.ID, user.Level)
		}
	}

balanceCheck:
	if user.Requests%10 == 0 {
		balance := models.CalculateBalance(user.CreditBalance)
		if balance < conf.BalanceLimit && !user.Suspended {
			p.suspendUser(user, balance)
			if dashboardAccess {
				return http.StatusOK, nil
			}
			return http.StatusUnauthorized, fmt.Errorf("Insufficient balance. ¥%.2f [ %s %d %d ]", balance, user.Name, user.ID, user.Level)
		}
	}

	if !dashboardAccess && !isWebSocket && quota.businessQuotaEnabled() && userHasAnyRateLimit(user) {
		allowed, reason := p.RateLimit(user, quota)
		if !allowed {
			if xstring.Contains([]string{"RPM", "RPH", "RPD"}, reason) {
				return http.StatusTooManyRequests, fmt.Errorf("Too many requests, Rate limit %s reached, Limit: %d/%d/%d (RPM/RPH/RPD).", reason, user.RPM, user.RPH, user.RPD)
			} else {
				return http.StatusTooManyRequests, fmt.Errorf("Too many requests, Token limit %s reached, Limit: %d/%d/%d (TPM/TPH/TPD).", reason, user.TPM, user.TPH, user.TPD)
			}
		}
	}

	return http.StatusOK, nil
}

// Proxy is the main handler for the XAI Proxy.
func (p *ProxyHandler) Proxy(w http.ResponseWriter, r *http.Request) {
	proxyStartTime := time.Now()
	if requestContentLengthExceedsLimit(r, conf.RequestBodyLimitBytes) {
		http.Error(w, errRequestBodyTooLarge.Error(), http.StatusRequestEntityTooLarge)
		return
	}

	xkey, authHeader, err := requestFilter(w, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	user, status, err := p.precheckAuthRequest(r, xkey)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}

	cold := user == nil
	if cold {
		user, err = getUserByKeyErr(xkey, p)
		if err != nil || user == nil {
			if shouldRecordInvalidAuth(err) {
				p.recordInvalidAuthRequest(r, xkey)
			}
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		// A cached key is served before the negative cache is consulted, so
		// only a cold lookup has a stale entry worth dropping.
		p.clearRecentInvalidAuth(xkey)
	}

	quota := newRequestQuotaState(user)

	if conf.UserFilter {
		isWS := isWebSocketRequest(r)
		authorized, ip := netAcl(r, user, p)
		if !authorized {
			http.Error(w, fmt.Sprintf("Access denied: Your IP address %s is not authorized.", ip), http.StatusForbidden)
			return
		}

		status, err := userFilter(user, r.URL.Path, r.Method, isWS, p, quota)
		if err != nil {
			http.Error(w, err.Error(), status)
			return
		}

		authorized = resourcesAcl(conf.Resources, r.URL.Path, p, 0) && resourcesAcl(user.Resources, r.URL.Path, p, user.ID)
		if !authorized && shouldEnforceResourcesAcl(r.URL.Path, r.Method, isWS) {
			if r.Method == http.MethodPost || isWS {
				p.deductUserCreditWithFunding(user, conf.XAPIFee, quota.fundingSource(), quota.shouldTrackBusinessUsage())
			}
			http.Error(w, fmt.Sprintf("Permission restricted: You don't have access to the requested resource '%s'.", r.URL.Path), http.StatusForbidden)
			return
		}
	}

	if cold {
		// The account is coming back into memory and the request was let
		// through: see where from.
		p.noteCaller(user.ID, r)
	}
	p.handleProxyResponse(w, r, xkey, authHeader, user, atomic.AddInt64(&p.requestN, 1), proxyStartTime, quota)
}
