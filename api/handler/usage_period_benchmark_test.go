package handler

import (
	"testing"

	"xsi/conf"
	"xsi/models"
)

const benchmarkDailyUsageDate = "2026-07-28"

func newReadyDailyUsageBaselineBenchmarkProxy() *ProxyHandler {
	state := &dailyUsageBaselineState{ready: make(chan struct{})}
	close(state.ready)
	p := &ProxyHandler{}
	p.dailyUsageBaselines.Store(benchmarkDailyUsageDate, state)
	return p
}

func BenchmarkMergeDailyUsageBaselineWarmHit(b *testing.B) {
	p := newReadyDailyUsageBaselineBenchmarkProxy()

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if err := p.mergeDailyUsageBaseline(benchmarkDailyUsageDate); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTriggerDailyUsageBaselineWarmHit(b *testing.B) {
	p := newReadyDailyUsageBaselineBenchmarkProxy()

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		p.triggerDailyUsageBaseline(benchmarkDailyUsageDate)
	}
}

func BenchmarkTriggerDailyUsageBaselineWarmHitParallel(b *testing.B) {
	p := newReadyDailyUsageBaselineBenchmarkProxy()

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			p.triggerDailyUsageBaseline(benchmarkDailyUsageDate)
		}
	})
}

func BenchmarkGetLevelOwnerRuntimeCacheHit(b *testing.B) {
	p := &ProxyHandler{}
	user := &models.User{ID: 1, OID: 1, Gear: 1, VirtualLevel: 1}
	config := &conf.OwnerConfig{
		RuntimeLevelMapper: models.LevelMapper{"gpt-4o": 2},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if level := p.getLevelWithConfig(user, "gpt-4o", config); level != 2 {
			b.Fatalf("level = %d, want 2", level)
		}
	}
}
