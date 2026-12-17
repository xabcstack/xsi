package handler

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"xsi/conf"
	"xsi/internal/xload"
	"xsi/models"
)

// Isolate in-memory request counting between persistence samples.
func BenchmarkUserMemory(b *testing.B) {
	oldSingle, oldSync, oldInterval := conf.SingleMode, conf.SyncEnable, conf.StatsInterval
	defer func() { conf.SingleMode, conf.SyncEnable, conf.StatsInterval = oldSingle, oldSync, oldInterval }()
	conf.SyncEnable, conf.StatsInterval = false, 1<<60
	for _, single := range []bool{true, false} {
		conf.SingleMode = single
		for _, shared := range []bool{false, true} {
			b.Run(fmt.Sprintf("single=%t/shared=%t", single, shared), func(b *testing.B) {
				p := &ProxyHandler{}
				// Divide the loop up front so workers never contend on a test counter.
				workers := runtime.GOMAXPROCS(0)
				users := make([]*models.User, workers)
				for i := range workers {
					id := uint(1)
					if !shared {
						id += uint(i)
					}
					p.userCache.Store(id, &models.User{ID: id, Requests: 1})
					users[i] = &models.User{ID: id}
				}
				b.ReportAllocs()
				b.ResetTimer()
				var wg sync.WaitGroup
				for i, u := range users {
					n := (i+1)*b.N/workers - i*b.N/workers
					wg.Go(func() {
						for range n {
							p.updateUser(u)
						}
					})
				}
				wg.Wait()
			})
		}
	}
}

func BenchmarkCachedAuthentication(b *testing.B) {
	oldSingle := conf.SingleMode
	defer func() { conf.SingleMode = oldSingle }()
	conf.SingleMode = true
	p := &ProxyHandler{}
	key := testSecretKey("cached-auth")
	user := &models.User{
		ID: 1, PartialKey: invalidUserKey(key), EncryptionKey: "test-key-envelope",
		ModelMapper:   models.ModelMapper{"client": "upstream"},
		CreditBalance: models.CreditBalance{{Balance: 100}},
	}
	p.userCache.Store(user.ID, user)
	p.rememberUserKey(key, user)
	b.ReportAllocs()
	for b.Loop() {
		if _, ok := getUserFromCache(key, p); !ok {
			b.Fatal("unexpected cache miss")
		}
	}
}

// BenchmarkWarmRoute measures authentication, routing and request counting
// with one account per worker and one shared 16-key pool.
func BenchmarkWarmRoute(b *testing.B) {
	oldSingle, oldSync, oldInterval := conf.SingleMode, conf.SyncEnable, conf.StatsInterval
	defer func() { conf.SingleMode, conf.SyncEnable, conf.StatsInterval = oldSingle, oldSync, oldInterval }()
	conf.SingleMode, conf.SyncEnable, conf.StatsInterval = true, false, 1<<60
	keys := make([]*models.Key, 16)
	for i := range keys {
		keys[i] = &models.Key{ID: uint(i + 1), Status: true, OID: 1, Level: 1}
	}
	rr, _ := xload.NewRoundRobin(keys...)
	p := &ProxyHandler{ownerRoundRobins: map[uint]map[int]*xload.RoundRobin[models.Key]{1: {1: rr}}}
	workers := runtime.GOMAXPROCS(0)
	credentials := make([]string, workers)
	for i := range credentials {
		key := testSecretKey(fmt.Sprintf("warm-user-%d", i))
		credentials[i] = key
		user := &models.User{
			ID: uint(i + 1), OID: 1, Level: 1, Requests: 1, Status: true,
			PartialKey: invalidUserKey(key), EncryptionKey: "opaque",
			CreditBalance: models.CreditBalance{{Balance: 500}},
			ModelMapper:   models.ModelMapper{"client": "model"},
		}
		p.userCache.Store(user.ID, user)
		p.rememberUserKey(key, user)
	}
	b.ReportAllocs()
	b.ResetTimer()
	var wg sync.WaitGroup
	for i, key := range credentials {
		n := (i+1)*b.N/workers - i*b.N/workers
		wg.Go(func() {
			for range n {
				u, _, err := p.precheckAuthRequest(nil, key)
				if u == nil || err != nil {
					b.Errorf("authentication failed for worker %d: %v", i, err)
					return
				}
				request := atomic.AddInt64(&p.requestN, 1)
				k, idx, length := p.getKeyByRoundRobinWithOptions(u, key, 1, request, 0, false, "")
				if k == nil || length != 16 || keys[idx%length] != k {
					b.Errorf("incorrect selection at index %d of %d", idx, length)
					return
				}
				p.updateUser(u)
			}
		})
	}
	wg.Wait()
}
