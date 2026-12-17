package middleware

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"xsi/conf"
	"xsi/repo"
)

type AntiAbuseConfig struct {
	MaxRequestsPerMinute    int
	MaxRequestsPerHour      int
	MaxRequestsPerDay       int
	MaxEmailsPerIPPerDay    int
	GlobalDailyQuota        int
	ProgressiveDelayEnabled bool
	BlockDuration           time.Duration
}

var DefaultSignupConfig = AntiAbuseConfig{
	MaxRequestsPerMinute:    3,
	MaxRequestsPerHour:      10,
	MaxRequestsPerDay:       20,
	MaxEmailsPerIPPerDay:    5,
	GlobalDailyQuota:        10000,
	ProgressiveDelayEnabled: true,
	BlockDuration:           3 * time.Hour,
}

type AntiAbuseMiddleware struct {
	config     AntiAbuseConfig
	redis      *repo.RedisClient
	mu         sync.RWMutex
	dailyQuota int
	ctx        context.Context
}

func NewAntiAbuseMiddleware(redis *repo.RedisClient, config AntiAbuseConfig) *AntiAbuseMiddleware {
	return &AntiAbuseMiddleware{
		config:     config,
		redis:      redis,
		dailyQuota: config.GlobalDailyQuota,
		ctx:        context.Background(),
	}
}

func (m *AntiAbuseMiddleware) ProtectSignup(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip := m.getClientIP(r)

		applyIPLimits := conf.ShouldApplyIPSignupLimits(ip)
		if applyIPLimits {
			blocked, reason := m.checkBlocked(ip)
			if blocked {
				m.sendErrorResponse(w, fmt.Sprintf("Registration temporarily blocked: %s", reason))
				return
			}

			allowed, reason := m.checkRateLimits(ip)
			if !allowed {
				m.sendErrorResponse(w, reason)
				return
			}
		}

		if applyIPLimits && m.config.ProgressiveDelayEnabled {
			delay := m.calculateProgressiveDelay(ip)
			if delay > 0 {
				time.Sleep(delay)
			}
		}

		quotaOk, quotaMsg := m.checkDailyQuota()
		if !quotaOk {
			m.sendErrorResponse(w, quotaMsg)
			return
		}

		next(w, r)
	}
}

func (m *AntiAbuseMiddleware) checkBlocked(ip string) (bool, string) {
	blockKey := fmt.Sprintf("sign:blocked:%s", ip)
	if m.redis.Exists(blockKey) {
		// 获取封禁原因
		reason, _ := m.redis.Get(blockKey)
		if reason == "" {
			reason = "too many attempts"
		}
		return true, fmt.Sprintf("IP temporarily blocked: %s. Please try again later", reason)
	}

	// 检查可疑活动积分，超过阈值自动封禁
	suspiciousKey := fmt.Sprintf("sign:suspicious:%s", ip)
	attempts, _ := m.redis.GetInt64(suspiciousKey)

	// 可疑活动积分说明：
	// - 触发分钟限制：+1分
	// - 触发小时限制：+1分
	// - 触发日限制：+1分
	// - 多邮箱注册：+3分
	// 累计10分自动封禁24小时
	if attempts >= 10 {
		m.redis.Set(blockKey, "auto_blocked_suspicious_activity", m.config.BlockDuration)
		return true, "IP blocked due to suspicious activity pattern"
	}

	return false, ""
}

func (m *AntiAbuseMiddleware) checkRateLimits(ip string) (bool, string) {
	now := time.Now()

	minuteKey := fmt.Sprintf("sign:ip:min:%s:%d", ip, now.Unix()/60)
	minuteCount, _ := m.redis.IncrWithExpiry(minuteKey, time.Minute)
	if minuteCount > int64(m.config.MaxRequestsPerMinute) {
		m.recordSuspiciousActivity(ip)
		return false, fmt.Sprintf("Too many requests. Maximum %d requests per minute", m.config.MaxRequestsPerMinute)
	}

	hourKey := fmt.Sprintf("sign:ip:hour:%s:%d", ip, now.Unix()/3600)
	hourCount, _ := m.redis.IncrWithExpiry(hourKey, time.Hour)
	if hourCount > int64(m.config.MaxRequestsPerHour) {
		m.recordSuspiciousActivity(ip)
		return false, fmt.Sprintf("Too many requests. Maximum %d requests per hour", m.config.MaxRequestsPerHour)
	}

	dayKey := fmt.Sprintf("sign:ip:day:%s:%s", ip, now.Format("2006-01-02"))
	dayCount, _ := m.redis.IncrWithExpiry(dayKey, 24*time.Hour)
	if dayCount > int64(m.config.MaxRequestsPerDay) {
		m.recordSuspiciousActivity(ip)
		return false, fmt.Sprintf("Daily limit reached. Maximum %d requests per day", m.config.MaxRequestsPerDay)
	}

	return true, ""
}

func (m *AntiAbuseMiddleware) CheckEmailRegistration(ip, email string) (bool, string) {
	if !conf.ShouldApplyIPSignupLimits(ip) {
		return true, ""
	}

	// 检查同IP注册的不同邮箱数量
	ipEmailKey := fmt.Sprintf("sign:ip:emails:%s:%s", ip, time.Now().Format("2006-01-02"))
	m.redis.AddMembersToSet(ipEmailKey, email)
	m.redis.Expire(ipEmailKey, 24*time.Hour)

	emailCount, _ := m.redis.GetCountFromSet(ipEmailKey)
	if emailCount > int64(m.config.MaxEmailsPerIPPerDay) {
		// 记录可疑活动（权重更高，记3次）
		for i := 0; i < 3; i++ {
			m.recordSuspiciousActivity(ip)
		}

		// 检查是否需要自动封禁
		suspiciousKey := fmt.Sprintf("sign:suspicious:%s", ip)
		suspCount, _ := m.redis.GetInt64(suspiciousKey)
		if suspCount >= 10 {
			m.redis.Set(fmt.Sprintf("sign:blocked:%s", ip), "multiple_emails", m.config.BlockDuration)
			return false, fmt.Sprintf("IP blocked due to suspicious activity. Too many email addresses registered")
		}

		return false, fmt.Sprintf("Too many different email addresses from this IP. Maximum %d per day", m.config.MaxEmailsPerIPPerDay)
	}

	return true, ""
}

func (m *AntiAbuseMiddleware) calculateProgressiveDelay(ip string) time.Duration {
	hourKey := fmt.Sprintf("sign:ip:hour:%s:%d", ip, time.Now().Unix()/3600)
	count, _ := m.redis.GetInt64(hourKey)

	if count <= 2 {
		return 0
	} else if count <= 4 {
		return 2 * time.Second
	} else if count <= 6 {
		return 5 * time.Second
	} else if count <= 8 {
		return 10 * time.Second
	} else {
		return 15 * time.Second
	}
}

func (m *AntiAbuseMiddleware) checkDailyQuota() (bool, string) {
	quotaKey := fmt.Sprintf("sign:global:quota:%s", time.Now().Format("2006-01-02"))
	count, _ := m.redis.IncrWithExpiry(quotaKey, 24*time.Hour)

	if count > int64(m.config.GlobalDailyQuota) {
		return false, "Daily registration quota exceeded. Please try again tomorrow"
	}

	remaining := m.config.GlobalDailyQuota - int(count)
	if remaining < 10 && remaining > 0 {
		return true, fmt.Sprintf("Warning: Only %d registration slots remaining today", remaining)
	}

	return true, ""
}

func (m *AntiAbuseMiddleware) recordSuspiciousActivity(ip string) {
	suspiciousKey := fmt.Sprintf("sign:suspicious:%s", ip)
	m.redis.IncrWithExpiry(suspiciousKey, 24*time.Hour)
}

func (m *AntiAbuseMiddleware) getClientIP(r *http.Request) string {
	return conf.GetClientIP(r)
}

func (m *AntiAbuseMiddleware) sendErrorResponse(w http.ResponseWriter, message string) {
	response := map[string]interface{}{
		"success": false,
		"message": message,
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusTooManyRequests)
	json.NewEncoder(w).Encode(response)
}
