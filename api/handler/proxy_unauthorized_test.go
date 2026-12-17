package handler

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"xsi/conf"
	"xsi/internal/queue"
)

func TestModifyResponsePreservesTerminalUnauthorized(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "terminal-unauthorized")
	key, _, _ := mustCreateProviderKey(t, env, owner)
	setAutoKeyTestPolicy(t, nil, nil, map[int]bool{http.StatusUnauthorized: true}, nil)

	oldMaskErrors := conf.MaskErrors
	conf.MaskErrors = false
	t.Cleanup(func() { conf.MaskErrors = oldMaskErrors })
	oldEmailQueue := emailQueue
	testEmailQueue := queue.NewEmailClient(env.mini.Addr(), "", 0)
	emailQueue = testEmailQueue
	conf.XAIMail = "admin@example.com"
	t.Cleanup(func() {
		emailQueue = oldEmailQueue
		_ = testEmailQueue.Close()
	})

	req, data := autoDeleteResponseRequest(owner, key, []byte(`{"model":"test-model","messages":[]}`))
	data.Length = 1
	const responseBody = `{"error":{"message":"token rejected","code":"invalid_api_key"}}`
	resp := &http.Response{
		StatusCode:    http.StatusUnauthorized,
		Header:        http.Header{"Content-Type": {"application/json"}},
		Body:          io.NopCloser(strings.NewReader(responseBody)),
		ContentLength: int64(len(responseBody)),
		Request:       req,
	}
	if err := env.p.modifyResponse(resp); err != nil {
		t.Fatalf("modifyResponse: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("response status = %d, want 401", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != responseBody {
		t.Fatalf("response body = %s, err = %v; want original upstream error", body, err)
	}
	stored, err := env.p.key.Get(key.ID)
	if err != nil || stored == nil || !stored.Status {
		t.Fatalf("terminal 401 changed provider key: key = %v, err = %v", stored, err)
	}
	// A terminal authentication error must not recreate the retired dashboard
	// records or their notification cooldown.
	for _, prefix := range []string{"unauthorized_keys", "unauthorized_keys_email_cooldown"} {
		if env.mini.Exists(fmt.Sprintf("XAI:%s:%d", prefix, owner.ID)) {
			t.Fatalf("terminal 401 created retired %s state", prefix)
		}
	}
	lengths, err := testEmailQueue.GetQueueLengths(context.Background())
	if err != nil {
		t.Fatalf("read email queues: %v", err)
	}
	for priority, count := range lengths {
		if count != 0 {
			t.Fatalf("terminal 401 queued %d emails at priority %v", count, priority)
		}
	}
}
