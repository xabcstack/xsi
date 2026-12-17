package handler

import (
	"testing"

	"xsi/conf"
	"xsi/internal/queue"
	"xsi/middleware"
	"xsi/repo"

	"github.com/alicebob/miniredis/v2"
)

// Tests that exercise request parsing can still read the user cache or
// enqueue mail. Keep these defaults local to this test binary. Stateful
// tests install their own fixtures and restore these clients on cleanup.
func TestMain(m *testing.M) {
	mini, err := miniredis.Run()
	if err != nil {
		panic(err)
	}
	defer mini.Close()
	conf.Redis = repo.NewRedisClient(mini.Addr(), "", 0)
	conf.MailRedis = repo.NewRedisClient(mini.Addr(), "", 1)
	conf.OwnerConfigs = conf.InitOwnerConfigManagerWithOptions(conf.Redis, false)
	if conf.SafeEnable {
		antiAbuse = middleware.NewAntiAbuseMiddleware(conf.MailRedis, middleware.DefaultSignupConfig)
	}
	emailQueue = queue.NewEmailClient(mini.Addr(), "", 1)
	defer emailQueue.Close()
	m.Run()
}
