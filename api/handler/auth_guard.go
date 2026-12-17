package handler

import (
	"container/list"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"xsi/models"
	"xsi/repo"
)

const (
	authRecentInvalidKeyTTL   = 90 * time.Second
	authRecentInvalidKeyLimit = 8192
	authInvalidIPLimit        = 8192
	authInvalidBurstWindow    = time.Minute
	authInvalidBurstLimit     = int64(12)
	authInvalidBurstBlock     = 2 * time.Minute
	authInvalidLongWindow     = 10 * time.Minute
	authInvalidLongLimit      = int64(48)
	authInvalidLongBlock      = 15 * time.Minute
)

type recentInvalidAuthEntry struct {
	key       string
	expiresAt time.Time
}

type invalidAuthIPEntry struct {
	ip             string
	burstCount     int64
	burstExpiresAt time.Time
	longCount      int64
	longExpiresAt  time.Time
	blockExpiresAt time.Time
}

type recentInvalidAuthCache struct {
	mu         sync.Mutex
	maxEntries int
	order      *list.List
	items      map[string]*list.Element
}

type invalidAuthIPCache struct {
	mu         sync.Mutex
	maxEntries int
	order      *list.List
	items      map[string]*list.Element
}

func newRecentInvalidAuthCache(maxEntries int) *recentInvalidAuthCache {
	if maxEntries <= 0 {
		maxEntries = authRecentInvalidKeyLimit
	}
	return &recentInvalidAuthCache{
		maxEntries: maxEntries,
		order:      list.New(),
		items:      make(map[string]*list.Element, maxEntries),
	}
}

func newInvalidAuthIPCache(maxEntries int) *invalidAuthIPCache {
	if maxEntries <= 0 {
		maxEntries = authInvalidIPLimit
	}
	return &invalidAuthIPCache{
		maxEntries: maxEntries,
		order:      list.New(),
		items:      make(map[string]*list.Element, maxEntries),
	}
}

func (c *recentInvalidAuthCache) Exists(key string) bool {
	if c == nil || key == "" {
		return false
	}

	now := time.Now()

	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[key]
	if !ok {
		return false
	}

	entry := elem.Value.(*recentInvalidAuthEntry)
	if now.After(entry.expiresAt) {
		c.deleteElementLocked(elem)
		return false
	}

	c.order.MoveToFront(elem)
	return true
}

func (c *recentInvalidAuthCache) Set(key string, ttl time.Duration) {
	if c == nil || key == "" || ttl <= 0 {
		return
	}

	now := time.Now()
	expiresAt := now.Add(ttl)

	c.mu.Lock()
	defer c.mu.Unlock()

	c.purgeExpiredLocked(now)

	if elem, ok := c.items[key]; ok {
		entry := elem.Value.(*recentInvalidAuthEntry)
		entry.expiresAt = expiresAt
		c.order.MoveToFront(elem)
		return
	}

	elem := c.order.PushFront(&recentInvalidAuthEntry{
		key:       key,
		expiresAt: expiresAt,
	})
	c.items[key] = elem

	for len(c.items) > c.maxEntries {
		c.deleteElementLocked(c.order.Back())
	}
}

func (c *recentInvalidAuthCache) Delete(key string) {
	if c == nil || key == "" {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, ok := c.items[key]; ok {
		c.deleteElementLocked(elem)
	}
}

func (c *recentInvalidAuthCache) Len() int {
	if c == nil {
		return 0
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.purgeExpiredLocked(time.Now())
	return len(c.items)
}

func (c *recentInvalidAuthCache) purgeExpiredLocked(now time.Time) {
	for elem := c.order.Back(); elem != nil; {
		prev := elem.Prev()
		entry := elem.Value.(*recentInvalidAuthEntry)
		if now.After(entry.expiresAt) {
			c.deleteElementLocked(elem)
		}
		elem = prev
	}
}

func (c *recentInvalidAuthCache) deleteElementLocked(elem *list.Element) {
	if c == nil || elem == nil {
		return
	}
	entry := elem.Value.(*recentInvalidAuthEntry)
	delete(c.items, entry.key)
	c.order.Remove(elem)
}

func (c *invalidAuthIPCache) IsBlocked(ip string) bool {
	if c == nil || ip == "" {
		return false
	}

	now := time.Now()

	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[ip]
	if !ok {
		return false
	}

	entry := elem.Value.(*invalidAuthIPEntry)
	entry.resetExpiredLocked(now)
	if entry.isEmpty() {
		c.deleteElementLocked(elem)
		return false
	}

	c.order.MoveToFront(elem)
	return !entry.blockExpiresAt.IsZero()
}

func (c *invalidAuthIPCache) RecordInvalid(ip string) {
	if c == nil || ip == "" {
		return
	}

	now := time.Now()

	c.mu.Lock()
	defer c.mu.Unlock()

	c.purgeExpiredLocked(now)

	var entry *invalidAuthIPEntry
	if elem, ok := c.items[ip]; ok {
		entry = elem.Value.(*invalidAuthIPEntry)
		entry.resetExpiredLocked(now)
		c.order.MoveToFront(elem)
	} else {
		elem := c.order.PushFront(&invalidAuthIPEntry{ip: ip})
		c.items[ip] = elem
		entry = elem.Value.(*invalidAuthIPEntry)
	}

	entry.burstCount++
	entry.burstExpiresAt = now.Add(authInvalidBurstWindow)

	entry.longCount++
	entry.longExpiresAt = now.Add(authInvalidLongWindow)

	if entry.burstCount >= authInvalidBurstLimit {
		blockUntil := now.Add(authInvalidBurstBlock)
		if blockUntil.After(entry.blockExpiresAt) {
			entry.blockExpiresAt = blockUntil
		}
	}

	if entry.longCount >= authInvalidLongLimit {
		blockUntil := now.Add(authInvalidLongBlock)
		if blockUntil.After(entry.blockExpiresAt) {
			entry.blockExpiresAt = blockUntil
		}
	}

	for len(c.items) > c.maxEntries {
		c.deleteElementLocked(c.order.Back())
	}
}

func (c *invalidAuthIPCache) Stats(ip string) (burst int64, long int64, blocked bool) {
	if c == nil || ip == "" {
		return 0, 0, false
	}

	now := time.Now()

	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[ip]
	if !ok {
		return 0, 0, false
	}

	entry := elem.Value.(*invalidAuthIPEntry)
	entry.resetExpiredLocked(now)
	if entry.isEmpty() {
		c.deleteElementLocked(elem)
		return 0, 0, false
	}

	c.order.MoveToFront(elem)
	return entry.burstCount, entry.longCount, !entry.blockExpiresAt.IsZero()
}

func (c *invalidAuthIPCache) Len() int {
	if c == nil {
		return 0
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.purgeExpiredLocked(time.Now())
	return len(c.items)
}

func (c *invalidAuthIPCache) purgeExpiredLocked(now time.Time) {
	for elem := c.order.Back(); elem != nil; {
		prev := elem.Prev()
		entry := elem.Value.(*invalidAuthIPEntry)
		entry.resetExpiredLocked(now)
		if entry.isEmpty() {
			c.deleteElementLocked(elem)
		}
		elem = prev
	}
}

func (c *invalidAuthIPCache) deleteElementLocked(elem *list.Element) {
	if c == nil || elem == nil {
		return
	}
	entry := elem.Value.(*invalidAuthIPEntry)
	delete(c.items, entry.ip)
	c.order.Remove(elem)
}

func (e *invalidAuthIPEntry) resetExpiredLocked(now time.Time) {
	if e == nil {
		return
	}
	if !e.burstExpiresAt.IsZero() && now.After(e.burstExpiresAt) {
		e.burstCount = 0
		e.burstExpiresAt = time.Time{}
	}
	if !e.longExpiresAt.IsZero() && now.After(e.longExpiresAt) {
		e.longCount = 0
		e.longExpiresAt = time.Time{}
	}
	if !e.blockExpiresAt.IsZero() && now.After(e.blockExpiresAt) {
		e.blockExpiresAt = time.Time{}
	}
}

func (e *invalidAuthIPEntry) isEmpty() bool {
	if e == nil {
		return true
	}
	return e.burstCount == 0 && e.longCount == 0 && e.blockExpiresAt.IsZero()
}

func shouldRecordInvalidAuth(err error) bool {
	return errors.Is(err, repo.ErrUserNotFound) || errors.Is(err, repo.ErrSecretKeyMismatch)
}

func (p *ProxyHandler) precheckAuthRequest(r *http.Request, secretKey string) (*models.User, int, error) {
	if p == nil {
		return nil, 0, nil
	}

	// Allow already-cached valid users to proceed even if the source IP was
	// recently noisy, so normal hot paths stay unaffected.
	if secretKey != "" {
		if user, found := getUserFromCache(secretKey, p); found && user != nil {
			return user, 0, nil
		}
		if p.hasRecentInvalidAuth(secretKey) {
			return nil, http.StatusUnauthorized, fmt.Errorf("Unauthorized")
		}
	}

	ip := getIP(r)
	if ip == "" {
		return nil, 0, nil
	}

	if p.hasInvalidAuthIPBlock(ip) {
		return nil, http.StatusTooManyRequests, fmt.Errorf("Too many unauthorized requests. Please try again later.")
	}

	return nil, 0, nil
}

func (p *ProxyHandler) recordInvalidAuthRequest(r *http.Request, secretKey string) {
	if p == nil {
		return
	}

	p.setRecentInvalidAuth(secretKey)

	ip := getIP(r)
	if ip == "" {
		return
	}

	if p.invalidAuthIPs != nil {
		p.invalidAuthIPs.RecordInvalid(ip)
	}
}

func (p *ProxyHandler) clearRecentInvalidAuth(secretKey string) {
	if p == nil || secretKey == "" {
		return
	}
	if p.recentInvalidAuth != nil {
		p.recentInvalidAuth.Delete(secretKey)
	}
}

func (p *ProxyHandler) hasRecentInvalidAuth(secretKey string) bool {
	if p == nil || p.recentInvalidAuth == nil {
		return false
	}
	return p.recentInvalidAuth.Exists(secretKey)
}

func (p *ProxyHandler) setRecentInvalidAuth(secretKey string) {
	if p == nil || p.recentInvalidAuth == nil || secretKey == "" {
		return
	}
	p.recentInvalidAuth.Set(secretKey, authRecentInvalidKeyTTL)
}

func (p *ProxyHandler) hasInvalidAuthIPBlock(ip string) bool {
	if p == nil || p.invalidAuthIPs == nil || ip == "" {
		return false
	}
	return p.invalidAuthIPs.IsBlocked(ip)
}

func (p *ProxyHandler) invalidAuthIPStats(ip string) (burst int64, long int64, blocked bool) {
	if p == nil || p.invalidAuthIPs == nil || ip == "" {
		return 0, 0, false
	}
	return p.invalidAuthIPs.Stats(ip)
}
