package handler

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"
)

// Requests use only the RWMutex. Writers serialize per account, taking persist
// before the memory lock and releasing the latter before background I/O.
type userLock struct {
	sync.RWMutex
	persist sync.Mutex
	deleted atomic.Bool
	pending *usageDelta // multi-node only, protected by the memory lock
}

func (mu *userLock) lockForChange() {
	mu.persist.Lock()
	mu.Lock()
}

func (mu *userLock) unlockForChange() {
	mu.Unlock()
	mu.persist.Unlock()
}

type usageDelta struct {
	count         int64
	used          float64
	funding       fundingUsageBreakdown
	retrySnapshot bool
}

func (mu *userLock) delta() *usageDelta {
	if mu.pending == nil {
		mu.pending = new(usageDelta)
	}
	return mu.pending
}

func (mu *userLock) hasPending() bool {
	return mu.pending != nil && *mu.pending != (usageDelta{})
}

func (mu *userLock) recordCharge(amount float64, source models.FundingSource) {
	if !conf.SingleMode && amount != 0 {
		d := mu.delta()
		d.used += amount
		d.funding.add(source, amount)
	}
}

func (d usageDelta) apply(user *models.User) {
	user.Requests += d.count
	user.CreditUsed += d.used
	user.CreditBalance = applyFundingUsageBreakdown(user.CreditBalance, d.funding)
	if residual := d.used - d.funding.total(); residual > 0 {
		user.CreditBalance = models.UpdateBalance(user.CreditBalance, -residual, "Deduction")
	}
	user.UpdatedAt = time.Now()
}

// Shared data is a detached Redis baseline. Restore this node's pending
// charges before comparing it with the live account. The caller holds both
// account locks, so no local save can race the read or consume the delta.
func (mu *userLock) mergeSharedUsage(user, shared *models.User) {
	if mu.hasPending() && !mu.pending.retrySnapshot {
		mu.pending.apply(shared)
	}
	mergeUsageFromRedis(user, shared)
}

func (mu *userLock) refreshSharedUsage(user *models.User) error {
	shared, err := conf.Redis.GetUserByID(user.ID)
	if errors.Is(err, repo.ErrUserNotFound) {
		return nil
	}
	if err == nil {
		mu.mergeSharedUsage(user, shared)
	}
	return err
}

// Count-only changes use the locked parent row for configuration. Preserve
// live routing caches in single mode, and outstanding charges in both modes.
func (p *ProxyHandler) saveParentCountLocked(row *models.User, at time.Time) {
	live, found := getUserFromCacheByID(row.ID, p)
	if found && conf.SingleMode {
		live.Resources, live.AllowModels = row.Resources, row.AllowModels
		live.UserN = row.UserN
	} else {
		normalizeMutableUser(row)
		mergeUsageFromRedis(row, live)
		if err := p.getUserLock(row.ID).refreshSharedUsage(row); err != nil {
			log.Printf("refresh parent %d usage: %v", row.ID, err)
			return
		}
		if found {
			*live = *row
		} else {
			live, _ = publishMutableUser(row.ID, row, p)
		}
	}
	live.UpdatedAt = at
	p.userTime.Store(row.ID, at)
	if err := p.saveUserLocked(live); err != nil {
		log.Printf("save parent %d count: %v", row.ID, err)
	}
}

// A full write includes all pending usage. A queued ID cannot replay it.
// If Redis failed partway through the pipeline, retry the absolute snapshot
// instead of adding the same delta to a possibly successful SET.
func (p *ProxyHandler) saveUserLocked(user *models.User) error {
	return p.saveUserReplacingPartialLocked(user, "")
}

func (p *ProxyHandler) saveUserReplacingPartialLocked(user *models.User, oldPartial string) error {
	mu := p.getUserLock(user.ID)
	if mu.deleted.Load() {
		return repo.ErrUserNotFound
	}
	err := conf.Redis.UpdateUserReplacingPartial(user, oldPartial)
	if !conf.SingleMode {
		if err != nil {
			mu.delta().retrySnapshot = true
		} else {
			mu.pending = nil
		}
	}
	return err
}

func (p *ProxyHandler) userUpdateWorker() {
	var pendingErrors boundedPersistenceErrors
	for item := range p.userChan {
		if item.flush != nil {
			item.flush <- pendingErrors.take()
			continue
		}
		if err := p.persistUserUsage(item.ID); err != nil {
			log.Printf("userUpdateWorker: failed to persist user %d: %v", item.ID, err)
			pendingErrors.add(err)
		}
	}
}

// The caller holds persist but not the memory lock. A missing Redis entry
// can mean a remote deletion whose notification has not arrived yet.
func (p *ProxyHandler) sharedUserForWrite(id uint) (*models.User, string, error) {
	user, previous, err := conf.Redis.GetUserForUpdate(id)
	if errors.Is(err, repo.ErrUserNotFound) {
		user, err = p.user.Get(id)
		if errors.Is(err, repo.ErrUserNotFound) {
			addInvalidUserByID(id, p)
			return nil, "", nil
		}
	}
	return user, previous, err
}

// mergeSharedUsage has already rebased live on the shared credit buckets.
// Keep the shared configuration unless retrying a newer local full write.
// Detach the balance before releasing the memory lock for serialization.
func (mu *userLock) takeUsageSnapshot(live, shared *models.User) *models.User {
	if shared == nil || live.UpdatedAt.After(shared.UpdatedAt) {
		return mu.takeSnapshot(live)
	}
	shared.CreditBalance = slices.Clone(live.CreditBalance)
	shared.CreditUsed, shared.Requests = live.CreditUsed, live.Requests
	if mu.pending != nil {
		*mu.pending = usageDelta{}
	}
	return shared
}

// The queue only signals work. No increments leave memory until the worker
// has a baseline, so a canceled enqueue or a failed read needs no rollback.
func (p *ProxyHandler) persistUserUsage(id uint) error {
	mu := p.getUserLock(id)
	mu.persist.Lock()
	defer mu.persist.Unlock()
	if mu.deleted.Load() {
		return nil
	}
	value, ok := p.userCache.Load(id)
	if !ok {
		return nil
	}
	live := value.(*models.User)
	var user *models.User
	if conf.SingleMode {
		mu.RLock()
		user = cloneUserState(live)
		mu.RUnlock()
		if err := conf.Redis.UpdateUser(user); err != nil {
			return err
		}
	} else {
		var err error
		user, err = p.saveSharedAccount(id, live, mu, "")
		if err != nil || user == nil {
			return err
		}
	}
	if user.Requests%(conf.StatsInterval*10) == 0 || models.CalculateBalance(user.CreditBalance) < 1 {
		return p.user.UpdateUsage(id, user.CreditBalance, user.CreditUsed, user.Requests)
	}
	return nil
}

// The caller holds persist. A peer may settle this account between GET
// and SET. On a definite conflict, restore only the increments we took,
// alongside any that arrived during I/O, then rebase on the new account.
// A notification can reuse the baseline it just merged into live.
func (p *ProxyHandler) saveSharedAccount(id uint, live *models.User, mu *userLock, previous string) (*models.User, error) {
	mu.RLock()
	pending := mu.hasPending()
	mu.RUnlock()
	if !pending {
		return nil, nil
	}
	for attempt := range 3 {
		var shared *models.User
		if previous == "" || attempt != 0 {
			var err error
			shared, previous, err = p.sharedUserForWrite(id)
			if err != nil || shared == nil {
				return nil, err
			}
		}
		mu.Lock()
		included := *mu.pending
		if shared != nil {
			mu.mergeSharedUsage(live, shared)
		}
		user := mu.takeUsageSnapshot(live, shared)
		mu.Unlock()
		saved, err := conf.Redis.UpdateUserIfUnchanged(user, previous)
		if err != nil {
			// The account SET may have succeeded before an index failed.
			mu.Lock()
			mu.delta().retrySnapshot = true
			mu.Unlock()
			return nil, err
		}
		if saved {
			return user, nil
		}
		mu.Lock()
		d := mu.delta()
		d.count += included.count
		d.used += included.used
		d.funding.Subscription += included.funding.Subscription
		d.funding.Payg += included.funding.Payg
		d.retrySnapshot = d.retrySnapshot || included.retrySnapshot
		mu.Unlock()
	}
	return nil, fmt.Errorf("shared account %d changed during all save attempts", id)
}

// Take the included increments out of circulation while holding both locks.
// Persist the clone under persist alone, leaving requests free to advance.
func (mu *userLock) takeSnapshot(user *models.User) *models.User {
	mu.pending = nil
	return cloneUserState(user)
}

func (mu *userLock) writeSnapshot(user *models.User) error {
	err := conf.Redis.UpdateUser(user)
	if err != nil && !conf.SingleMode {
		mu.Lock()
		mu.delta().retrySnapshot = true
		mu.Unlock()
	}
	return err
}
