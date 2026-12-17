package repo

import (
	"fmt"
	"sync"
	"time"
)

type LocalItem struct {
	mu         sync.Mutex
	Value      int64
	expireTime time.Time
}

type Local struct {
	data sync.Map
}

const rateLimitDateFormat = "2006-01-02"

func NewLocal() *Local {
	return &Local{}
}

func currentLimitDate() string {
	return time.Now().Format(rateLimitDateFormat)
}

func userDailyRequestCounterKey(userID uint, date string) string {
	return fmt.Sprintf("rpd_day:%s:%d", date, userID)
}

func userDailyTokenCounterKey(userID uint, date string) string {
	return fmt.Sprintf("tpd_day:%s:%d", date, userID)
}

func modelDailyRequestCounterKey(userID uint, model, date string) string {
	return fmt.Sprintf("rpd_day:%s:%d:%s", date, userID, model)
}

func modelDailyTokenCounterKey(userID uint, model, date string) string {
	return fmt.Sprintf("tpd_day:%s:%d:%s", date, userID, model)
}

// item returns the counter for key, allocating one only on a miss.
func (l *Local) item(key interface{}) *LocalItem {
	if it, ok := l.data.Load(key); ok {
		return it.(*LocalItem)
	}
	it, _ := l.data.LoadOrStore(key, &LocalItem{})
	return it.(*LocalItem)
}

func (l *Local) Incr(key interface{}) int64 {
	item := l.item(key)

	item.mu.Lock()
	defer item.mu.Unlock()

	item.Value++
	return item.Value
}

func (l *Local) IncrWithExpiry(key interface{}, increment int64, expire time.Duration) (int64, bool) {
	item := l.item(key)

	item.mu.Lock()
	defer item.mu.Unlock()

	now := time.Now()
	expired := now.After(item.expireTime)
	if expired {
		item.Value = increment
		// Fixed window, aligned with the Redis scripts ("if count == 1 then
		// EXPIRE"): the expiry is set once at window start and never renewed
		// mid-window — otherwise sustained traffic slides the window forward
		// and the counter can never reset.
		item.expireTime = now.Add(expire)
	} else {
		item.Value += increment
	}
	return item.Value, expired
}

func (l *Local) TryIncrWithCapAndExpiry(key interface{}, increment int64, limit int64, expire time.Duration) (int64, bool, bool) {
	item := l.item(key)

	item.mu.Lock()
	defer item.mu.Unlock()

	now := time.Now()
	expired := now.After(item.expireTime)
	if expired {
		item.Value = 0
	}

	next := item.Value + increment
	if next > limit {
		return item.Value, false, expired
	}

	item.Value = next
	if expired {
		// Fixed window, mirroring the Redis script ("if next == delta then
		// EXPIRE"): the window starts at the first accepted increment and is
		// never renewed by later traffic.
		item.expireTime = now.Add(expire)
	}
	return item.Value, true, expired
}

func (l *Local) SetWithExpiry(key interface{}, increment int64, expire time.Duration) (int64, bool) {
	item := l.item(key)

	item.mu.Lock()
	defer item.mu.Unlock()

	now := time.Now()
	expired := now.After(item.expireTime)
	item.Value = increment
	item.expireTime = now.Add(expire)
	return item.Value, expired
}

func (l *Local) DelKeys(keys ...interface{}) {
	for _, key := range keys {
		l.data.Delete(key)
	}
}

func (l *Local) Range(f func(key, value interface{}) bool) {
	l.data.Range(func(key, value interface{}) bool {
		item := value.(*LocalItem)

		item.mu.Lock()
		expired := time.Now().After(item.expireTime)
		itemValue := item.Value
		item.mu.Unlock()

		if expired {
			l.data.Delete(key)
			return true
		}
		return f(key, itemValue)
	})
}

func (l *Local) Set(key interface{}, value int64, expire ...time.Duration) {
	var expiration time.Duration
	if len(expire) > 0 {
		expiration = expire[0]
	} else {
		expiration = 100 * 366 * 24 * time.Hour
	}
	l.data.Store(key, &LocalItem{Value: value, expireTime: time.Now().Add(expiration)})
}

func (l *Local) Exists(key interface{}) bool {
	it, ok := l.data.Load(key)
	if !ok {
		return false
	}
	item := it.(*LocalItem)

	item.mu.Lock()
	expired := time.Now().After(item.expireTime)
	item.mu.Unlock()

	if expired {
		l.data.Delete(key)
		return false
	}
	return true
}

func (l *Local) Get(key interface{}) int64 {
	it, ok := l.data.Load(key)
	if !ok {
		return 0
	}
	item := it.(*LocalItem)

	item.mu.Lock()
	expired := time.Now().After(item.expireTime)
	value := item.Value
	item.mu.Unlock()

	if expired {
		l.data.Delete(key)
		return 0
	}
	return value
}

func (l *Local) Add(key interface{}, delta int64) int64 {
	item := l.item(key)

	item.mu.Lock()
	defer item.mu.Unlock()

	if time.Now().After(item.expireTime) {
		item.Value = 0
	}
	item.Value += delta
	return item.Value
}

func (l *Local) IsIncrKeyTwo(key interface{}) bool {
	count := l.Get(key)
	switch {
	case count == 0:
		return false
	case count == 2, count%10 == 0:
		return true
	default:
		return false
	}
}

func (l *Local) ResetLimits(id uint) {
	date := currentLimitDate()
	l.DelKeys(
		fmt.Sprintf("RPM:%d", id),
		fmt.Sprintf("RPH:%d", id),
		fmt.Sprintf("RPD:%d", id),
		fmt.Sprintf("TPM:%d", id),
		fmt.Sprintf("TPH:%d", id),
		fmt.Sprintf("TPD:%d", id),
		userDailyRequestCounterKey(id, date),
		userDailyTokenCounterKey(id, date),
		fmt.Sprintf("seed_day:%s:%d", date, id),
		fmt.Sprintf("cooldown:%d", id),
	)
}

func (l *Local) ResetModelLimits(id uint, model string) {
	date := currentLimitDate()
	l.DelKeys(
		fmt.Sprintf("RPM:%d:%s", id, model),
		fmt.Sprintf("RPH:%d:%s", id, model),
		fmt.Sprintf("RPD:%d:%s", id, model),
		fmt.Sprintf("TPM:%d:%s", id, model),
		fmt.Sprintf("TPH:%d:%s", id, model),
		fmt.Sprintf("TPD:%d:%s", id, model),
		modelDailyRequestCounterKey(id, model, date),
		modelDailyTokenCounterKey(id, model, date),
		fmt.Sprintf("seed_day:%s:%d:%s", date, id, model),
		fmt.Sprintf("cooldown:%d:%s", id, model),
	)
}
