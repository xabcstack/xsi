package queue

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/maintnotifications"
)

var ErrIdempotencyConflict = errors.New("email idempotency key reused with different payload")

var enqueueIdempotentScript = redis.NewScript(`
local existing = redis.call('GET', KEYS[1])
if existing then
    if existing == ARGV[1] then
        return 0
    end
    return -1
end

redis.call(
    'XADD', KEYS[2], '*',
    'payload', ARGV[2],
    'enqueued_at', ARGV[3],
    'schema', 'v1',
    'idempotency_key', ARGV[4]
)
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[5])
return 1
`)

// Priority levels for email queue
type Priority string

const (
	PriorityCritical  Priority = "critical"
	PriorityImportant Priority = "important"
	PriorityDefault   Priority = "default"
)

func (p Priority) streamKey() string {
	return fmt.Sprintf("email:stream:%s", p)
}

// SMTPConfig - SMTP configuration for a tenant
type SMTPConfig struct {
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Auth   string `json:"auth"`
	Pass   string `json:"pass"`
	Sender string `json:"sender,omitempty"`
	TLS    bool   `json:"tls"`
}

// SendEmailPayload - Single email payload
type SendEmailPayload struct {
	OID        uint        `json:"oid"`
	To         []string    `json:"to"`
	Subject    string      `json:"subject"`
	HTML       string      `json:"html"`
	ReplyTo    string      `json:"reply_to,omitempty"`
	SMTPConfig *SMTPConfig `json:"smtp_config,omitempty"`
}

// EmailClient handles email queue operations
type EmailClient struct {
	redis *redis.Client
}

// NewEmailClient creates a new email queue client
func NewEmailClient(addr, pass string, db int) *EmailClient {
	opts := &redis.Options{
		Addr:     addr,
		Password: pass,
		DB:       db,
	}
	opts.MaintNotificationsConfig = &maintnotifications.Config{
		Mode: maintnotifications.ModeDisabled,
	}
	client := redis.NewClient(opts)

	return &EmailClient{
		redis: client,
	}
}

// Enqueue sends an email task to the queue
func (c *EmailClient) Enqueue(ctx context.Context, payload SendEmailPayload, priority Priority) error {
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal email payload: %w", err)
	}

	streamKey := priority.streamKey()
	err = c.redis.XAdd(ctx, &redis.XAddArgs{
		Stream: streamKey,
		ID:     "*",
		Values: map[string]interface{}{
			"payload":     string(payloadJSON),
			"enqueued_at": time.Now().UnixMilli(),
			"schema":      "v1",
		},
	}).Err()
	if err != nil {
		return fmt.Errorf("failed to append email to stream %s: %w", streamKey, err)
	}

	return nil
}

// EnqueueIdempotent atomically appends an email task and records its
// idempotency marker in the same Redis database. It returns true only when a
// new stream entry was created. Repeating the same key and payload digest is a
// successful no-op; reusing a key for a different payload is rejected.
func (c *EmailClient) EnqueueIdempotent(
	ctx context.Context,
	payload SendEmailPayload,
	priority Priority,
	idempotencyKey string,
	payloadDigest string,
	ttl time.Duration,
) (bool, error) {
	if c == nil || c.redis == nil {
		return false, fmt.Errorf("email queue is not configured")
	}
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	payloadDigest = strings.TrimSpace(payloadDigest)
	if idempotencyKey == "" {
		return false, fmt.Errorf("email idempotency key is required")
	}
	if payloadDigest == "" {
		return false, fmt.Errorf("email payload digest is required")
	}
	ttlMillis := ttl.Milliseconds()
	if ttlMillis <= 0 {
		return false, fmt.Errorf("email idempotency TTL must be positive")
	}

	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return false, fmt.Errorf("failed to marshal email payload: %w", err)
	}

	markerHash := sha256.Sum256([]byte(idempotencyKey))
	markerKey := fmt.Sprintf("email:idempotency:%x", markerHash)
	streamKey := priority.streamKey()
	result, err := enqueueIdempotentScript.Run(
		ctx,
		c.redis,
		[]string{markerKey, streamKey},
		payloadDigest,
		string(payloadJSON),
		time.Now().UnixMilli(),
		idempotencyKey,
		ttlMillis,
	).Int()
	if err != nil {
		return false, fmt.Errorf("failed to append idempotent email to stream %s: %w", streamKey, err)
	}

	switch result {
	case 1:
		return true, nil
	case 0:
		return false, nil
	case -1:
		return false, ErrIdempotencyConflict
	default:
		return false, fmt.Errorf("unexpected idempotent email enqueue result: %d", result)
	}
}

// GetQueueLengths returns queue lengths for monitoring
func (c *EmailClient) GetQueueLengths(ctx context.Context) (map[Priority]int64, error) {
	priorities := []Priority{PriorityCritical, PriorityImportant, PriorityDefault}
	lengths := make(map[Priority]int64)

	for _, priority := range priorities {
		streamLength, err := c.redis.XLen(ctx, priority.streamKey()).Result()
		if err != nil {
			return nil, fmt.Errorf("failed to get length of stream %s: %w", priority.streamKey(), err)
		}
		lengths[priority] = streamLength
	}

	return lengths, nil
}

// Close closes the Redis connection
func (c *EmailClient) Close() error {
	return c.redis.Close()
}
