package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"xsi/conf"
	"xsi/internal/queue"
	"xsi/models"
)

func TestAddInvoiceCompletedNewsCreatesTargetedUserNews(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:   "invoice-news-user",
		email:  "invoice-news-user@example.com",
		pid:    1,
		oid:    1,
		dna:    ".1.",
		rates:  1,
		level:  1,
		gear:   1,
		factor: 1,
		tpd:    1000,
		creditBalance: models.CreditBalance{{
			Amount:    100,
			Balance:   100,
			Reference: "seed",
			ExpiresAt: time.Now().AddDate(0, 1, 0),
		}},
		updatedAt: time.Now().Add(-time.Minute),
	})

	err := addInvoiceCompletedNews(env.p, user, invoiceCompletedNotifyRequest{
		InvoiceRequestID: 11,
		OrderID:          22,
		UserID:           int64(user.ID),
		OutTradeNo:       "PAY-<script>alert(1)</script>",
		AmountFen:        12345,
	}, "普通发票")
	if err != nil {
		t.Fatalf("expected invoice news to be created, got %v", err)
	}

	newsList, err := env.p.getNews(fmt.Sprintf("news:user:%d", user.ID))
	if err != nil {
		t.Fatalf("failed to load user news: %v", err)
	}
	if len(newsList) != 1 {
		t.Fatalf("expected one user news item, got %d", len(newsList))
	}

	news := newsList[0]
	if news.Title != "发票已开具 / Invoice Ready" {
		t.Fatalf("unexpected news title %q", news.Title)
	}
	if !strings.Contains(news.Content, "订单 PAY-＜script＞alert(1)＜/script＞ 的普通发票已开具") {
		t.Fatalf("expected sanitized order reference in content, got %q", news.Content)
	}
	if strings.Contains(news.Content, "<script>") {
		t.Fatalf("expected content to escape angle brackets, got %q", news.Content)
	}
	if !strings.Contains(news.Content, "¥123.45") {
		t.Fatalf("expected amount in content, got %q", news.Content)
	}
	if news.CreatedBy != "System" {
		t.Fatalf("expected system-created news, got %q", news.CreatedBy)
	}
	if time.Until(news.ExpiresAt) < 13*24*time.Hour {
		t.Fatalf("expected invoice news to live about two weeks, expires at %s", news.ExpiresAt)
	}
}

func TestAddDigitalDeliveryNewsCreatesTargetedUserNews(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:   "digital-news-user",
		email:  "digital-news-user@example.com",
		pid:    1,
		oid:    1,
		dna:    ".1.",
		rates:  1,
		level:  1,
		gear:   1,
		factor: 1,
		tpd:    1000,
		creditBalance: models.CreditBalance{{
			Amount:    100,
			Balance:   100,
			Reference: "seed",
			ExpiresAt: time.Now().AddDate(0, 1, 0),
		}},
		updatedAt: time.Now().Add(-time.Minute),
	})

	err := addDigitalDeliveryNews(env.p, user, digitalDeliveredNotifyRequest{
		OrderID:         33,
		UserID:          int64(user.ID),
		OutTradeNo:      "SP-<script>alert(1)</script>",
		AmountFen:       130000,
		ProductName:     "Codex <20x> Pro",
		DeliveryContent: "secret delivery body should not be stored",
	})
	if err != nil {
		t.Fatalf("expected digital delivery news to be created, got %v", err)
	}

	newsList, err := env.p.getNews(fmt.Sprintf("news:user:%d", user.ID))
	if err != nil {
		t.Fatalf("failed to load user news: %v", err)
	}
	if len(newsList) != 1 {
		t.Fatalf("expected one user news item, got %d", len(newsList))
	}

	news := newsList[0]
	if news.Title != "数字商品已交付 / Digital Goods Delivered" {
		t.Fatalf("unexpected news title %q", news.Title)
	}
	if !strings.Contains(news.Content, "订单 SP-＜script＞alert(1)＜/script＞ 的Codex ＜20x＞ Pro已完成邮件交付") {
		t.Fatalf("expected sanitized order and product in content, got %q", news.Content)
	}
	if strings.Contains(news.Content, "<script>") || strings.Contains(news.Content, "<20x>") {
		t.Fatalf("expected content to escape angle brackets, got %q", news.Content)
	}
	if strings.Contains(news.Content, "secret delivery body") {
		t.Fatalf("expected delivery content to stay out of station news, got %q", news.Content)
	}
	if !strings.Contains(news.Content, "¥1300.00") {
		t.Fatalf("expected amount in content, got %q", news.Content)
	}
	if news.CreatedBy != "System" {
		t.Fatalf("expected system-created news, got %q", news.CreatedBy)
	}
	if time.Until(news.ExpiresAt) < 13*24*time.Hour {
		t.Fatalf("expected digital delivery news to live about two weeks, expires at %s", news.ExpiresAt)
	}
}

func TestFulfillmentDeadNotificationEnqueuesCriticalEmailExactlyOnce(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	eventKey := "fulfillment_dead:460:3057"
	body := fulfillmentDeadTestBody(eventKey, "fulfillment webhook returned 404 Not Found")

	first := performCriticalNotificationRequest(t, env, "/x-notify/fulfillment-dead", testSecretKey("root"), eventKey, body)
	if first.Code != http.StatusOK {
		t.Fatalf("first request returned %d: %s", first.Code, first.Body.String())
	}
	second := performCriticalNotificationRequest(t, env, "/x-notify/fulfillment-dead", testSecretKey("root"), eventKey, body)
	if second.Code != http.StatusOK {
		t.Fatalf("duplicate request returned %d: %s", second.Code, second.Body.String())
	}
	if !strings.Contains(second.Body.String(), `"duplicate":true`) {
		t.Fatalf("expected duplicate response, got %s", second.Body.String())
	}

	entries, err := env.mini.Stream("email:stream:critical")
	if err != nil {
		t.Fatalf("failed to read critical email stream: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected exactly one critical email, got %d", len(entries))
	}
	payload := emailPayloadFromStreamEntry(t, entries[0].Values)
	if payload.OID != 1 || len(payload.To) != 1 || payload.To[0] != "ops@example.com" {
		t.Fatalf("unexpected email destination: %#v", payload)
	}
	if !strings.Contains(payload.Subject, "支付履约失败告警") {
		t.Fatalf("unexpected subject %q", payload.Subject)
	}
	for _, want := range []string{"XN1783770703e0f4cb8de9", "404 Not Found", "31 / 32", eventKey} {
		if !strings.Contains(payload.HTML, want) {
			t.Fatalf("expected fulfillment email HTML to contain %q", want)
		}
	}
}

func TestRefundReconcileStaleNotificationEnqueuesCriticalEmailExactlyOnce(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "finance-ops@example.com"
	eventKey := "refund_reconcile_stale:460:81"
	body := refundReconcileStaleTestBody(eventKey)

	first := performCriticalNotificationRequest(t, env, "/x-notify/refund-reconcile-stale", testSecretKey("root"), eventKey, body)
	if first.Code != http.StatusOK {
		t.Fatalf("first request returned %d: %s", first.Code, first.Body.String())
	}
	second := performCriticalNotificationRequest(t, env, "/x-notify/refund-reconcile-stale", testSecretKey("root"), eventKey, body)
	if second.Code != http.StatusOK {
		t.Fatalf("duplicate request returned %d: %s", second.Code, second.Body.String())
	}
	if !strings.Contains(second.Body.String(), `"duplicate":true`) {
		t.Fatalf("expected duplicate response, got %s", second.Body.String())
	}

	entries, err := env.mini.Stream("email:stream:critical")
	if err != nil {
		t.Fatalf("failed to read critical email stream: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected exactly one critical email, got %d", len(entries))
	}
	payload := emailPayloadFromStreamEntry(t, entries[0].Values)
	if !strings.Contains(payload.Subject, "退款对账异常告警") {
		t.Fatalf("unexpected subject %q", payload.Subject)
	}
	for _, want := range []string{"RFD-20260711-81", "状态长期无法确认", "72 小时", eventKey} {
		if !strings.Contains(payload.HTML, want) {
			t.Fatalf("expected refund alert HTML to contain %q", want)
		}
	}
}

func TestCriticalNotificationRejectsMismatchedIdempotencyKeys(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	body := fulfillmentDeadTestBody("fulfillment_dead:460:3057", "not found")

	rec := performCriticalNotificationRequest(
		t,
		env,
		"/x-notify/fulfillment-dead",
		testSecretKey("root"),
		"fulfillment_dead:460:different",
		body,
	)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for mismatched keys, got %d: %s", rec.Code, rec.Body.String())
	}
	assertCriticalEmailCount(t, env, 0)
}

func TestCriticalNotificationRejectsUnauthorizedRequest(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	eventKey := "refund_reconcile_stale:460:81"

	rec := performCriticalNotificationRequest(
		t,
		env,
		"/x-notify/refund-reconcile-stale",
		"",
		eventKey,
		refundReconcileStaleTestBody(eventKey),
	)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d: %s", rec.Code, rec.Body.String())
	}
	assertCriticalEmailCount(t, env, 0)
}

func TestCriticalNotificationRejectsIdempotencyPayloadConflict(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	eventKey := "fulfillment_dead:460:3057"

	first := performCriticalNotificationRequest(
		t,
		env,
		"/x-notify/fulfillment-dead",
		testSecretKey("root"),
		eventKey,
		fulfillmentDeadTestBody(eventKey, "first terminal error"),
	)
	if first.Code != http.StatusOK {
		t.Fatalf("first request returned %d: %s", first.Code, first.Body.String())
	}
	conflict := performCriticalNotificationRequest(
		t,
		env,
		"/x-notify/fulfillment-dead",
		testSecretKey("root"),
		eventKey,
		fulfillmentDeadTestBody(eventKey, "different terminal error"),
	)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("expected 409 for conflicting payload, got %d: %s", conflict.Code, conflict.Body.String())
	}
	assertCriticalEmailCount(t, env, 1)
}

func TestCriticalNotificationQueueFailureDoesNotReturn2xx(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	workingQueue := emailQueue
	brokenQueue := queue.NewEmailClient("127.0.0.1:1", "", 0)
	emailQueue = brokenQueue
	defer func() {
		emailQueue = workingQueue
		_ = brokenQueue.Close()
	}()
	eventKey := "refund_reconcile_stale:460:queue-failure"

	rec := performCriticalNotificationRequest(
		t,
		env,
		"/x-notify/refund-reconcile-stale",
		testSecretKey("root"),
		eventKey,
		refundReconcileStaleTestBody(eventKey),
	)
	if rec.Code < 500 || rec.Code >= 600 {
		t.Fatalf("expected queue failure to return 5xx, got %d: %s", rec.Code, rec.Body.String())
	}
	assertCriticalEmailCount(t, env, 0)
}

func TestCriticalNotificationRejectsUnsafeAdminURL(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	eventKey := "fulfillment_dead:460:unsafe-url"
	var body map[string]interface{}
	if err := json.Unmarshal([]byte(fulfillmentDeadTestBody(eventKey, "not found")), &body); err != nil {
		t.Fatalf("failed to prepare test payload: %v", err)
	}
	body["admin_url"] = "javascript:alert(1)"
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("failed to encode test payload: %v", err)
	}

	rec := performCriticalNotificationRequest(
		t,
		env,
		"/x-notify/fulfillment-dead",
		testSecretKey("root"),
		eventKey,
		string(encoded),
	)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected unsafe admin_url to return 400, got %d: %s", rec.Code, rec.Body.String())
	}
	assertCriticalEmailCount(t, env, 0)
}

func performCriticalNotificationRequest(
	t *testing.T,
	env *handlerTestEnv,
	path string,
	bearer string,
	idempotencyKey string,
	body string,
) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	XPayNotificationHandler(env.p)(rec, req)
	return rec
}

func assertCriticalEmailCount(t *testing.T, env *handlerTestEnv, want int) {
	t.Helper()
	entries, err := env.mini.Stream("email:stream:critical")
	if err != nil {
		if want == 0 && strings.Contains(err.Error(), "no such key") {
			return
		}
		t.Fatalf("failed to read critical email stream: %v", err)
	}
	if len(entries) != want {
		t.Fatalf("expected %d critical emails, got %d", want, len(entries))
	}
}

func fulfillmentDeadTestBody(eventKey, lastError string) string {
	payload := map[string]interface{}{
		"idempotency_key":    eventKey,
		"source":             "ypay",
		"tenant_code":        "xnet",
		"tenant_name":        "XNet",
		"fulfillment_job_id": 3057,
		"job_type":           "apply_order",
		"order_id":           23164,
		"user_id":            1,
		"out_trade_no":       "XN1783770703e0f4cb8de9",
		"amount_fen":         300,
		"product_code":       "annual-360",
		"attempt":            31,
		"max_attempts":       32,
		"last_error":         lastError,
		"dead_at":            "2026-07-11T12:05:01.607962Z",
		"admin_url":          "https://admin.example.com/orders/23164",
	}
	encoded, _ := json.Marshal(payload)
	return string(encoded)
}

func refundReconcileStaleTestBody(eventKey string) string {
	payload := map[string]interface{}{
		"idempotency_key":      eventKey,
		"source":               "ypay",
		"tenant_code":          "xnet",
		"tenant_name":          "XNet",
		"refund_id":            81,
		"order_id":             23164,
		"user_id":              1,
		"out_trade_no":         "XN1783770703e0f4cb8de9",
		"out_refund_no":        "RFD-20260711-81",
		"requested_refund_fen": 300,
		"actual_refund_fen":    240,
		"requested_at":         "2026-07-08T12:05:01Z",
		"reconcile_attempt":    9,
		"stale_after_hours":    72,
		"last_error":           "状态长期无法确认",
		"detected_at":          "2026-07-11T12:05:01Z",
		"admin_url":            "https://admin.example.com/refunds/81",
	}
	encoded, _ := json.Marshal(payload)
	return string(encoded)
}

// seedNotificationUser creates a manager-capable account; oid 0 makes it the
// owner of its own tenant.
func seedNotificationUser(t *testing.T, env *handlerTestEnv, name string, pid, oid uint, dna string, userLimit int64) *models.User {
	t.Helper()
	user := env.createUser(t, testUserSeed{
		name: name, email: name + "@example.com", pid: pid, oid: oid, dna: dna,
		rates: 1, level: 1, gear: 1, role: 1, factor: 1, tpd: conf.TPDThreshold + 1, userLimit: userLimit,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	if oid == 0 {
		user.OID = user.ID
		if err := env.db.Model(&models.User{}).Where("id = ?", user.ID).Update("oid", user.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	env.cacheUser(user)
	env.mustUpdateRedisUser(t, user)
	return user
}

// A user notification reaches only the caller's own account tree; otherwise an
// owner could mail and post official notices to another tenant's users by ID.
func TestUserNotificationsStayInsideCallerTree(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0
	owner := seedNotificationUser(t, env, "notify-owner", 1, 0, ".1.", 8)
	customer := seedNotificationUser(t, env, "notify-customer", owner.ID, owner.ID, fmt.Sprintf(".1.%d.", owner.ID), 0)
	outsider := seedNotificationUser(t, env, "notify-outsider", 1, 1, ".1.", 0)

	send := func(path string, target *models.User, n int) int {
		t.Helper()
		body := fmt.Sprintf(`{"order_id":%d,"user_id":%d,"out_trade_no":"SP-%d","amount_fen":100,"delivery_content":"code"}`, n, target.ID, n)
		if path == "/x-notify/invoice-completed" {
			body = fmt.Sprintf(`{"invoice_request_id":%d,"order_id":%d,"user_id":%d,"out_trade_no":"PAY-%d","amount_fen":100,"invoice_url":"https://pay.example.com/invoice/%d"}`, n, n, target.ID, n, n)
		}
		return performCriticalNotificationRequest(t, env, path, owner.SecretKey, "", body).Code
	}
	for i, path := range []string{"/x-notify/invoice-completed", "/x-notify/digital-delivered"} {
		if code := send(path, outsider, 10+i); code != http.StatusForbidden {
			t.Fatalf("%s to a user outside the caller's tree: got %d, want 403", path, code)
		}
		if code := send(path, customer, 20+i); code != http.StatusOK {
			t.Fatalf("%s to the caller's descendant: got %d, want 200", path, code)
		}
	}
	if news, _ := env.p.getNews(fmt.Sprintf("news:user:%d", outsider.ID)); len(news) != 0 {
		t.Fatalf("outsider received %d notices", len(news))
	}
	if news, _ := env.p.getNews(fmt.Sprintf("news:user:%d", customer.ID)); len(news) != 2 {
		t.Fatalf("descendant received %d notices, want 2", len(news))
	}
}

// Only the payment gateways call /x-notify, with the tenant's root key. A
// reseller that may manage sub-users is not an owner (on 2026-11-24 such a key
// mailed forged group-buy and revenue reports to the platform inbox), and an
// owner without sub-user capability is not a manager.
func TestNotificationsRequireManagingOwner(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0
	reseller := seedNotificationUser(t, env, "notify-reseller", 1, 1, ".1.", 8)
	plainOwner := seedNotificationUser(t, env, "notify-plain-owner", 1, 0, ".1.", 0)
	if allowed, reason := canManageUserTree(reseller, 100); !allowed {
		t.Fatalf("seeded reseller must be a manager: %s", reason)
	}
	for _, caller := range []*models.User{reseller, plainOwner} {
		for _, path := range []string{
			"/x-notify/group-buy-formed",
			"/x-notify/group-buy-auto-refund",
			"/x-notify/invoice-completed",
			"/x-notify/digital-delivered",
			"/x-notify/revenue-daily-report",
			"/x-notify/fulfillment-dead",
			"/x-notify/refund-reconcile-stale",
		} {
			if code := performCriticalNotificationRequest(t, env, path, caller.SecretKey, "", `{}`).Code; code != http.StatusForbidden {
				t.Fatalf("%s with %s's key: got %d, want 403", path, caller.Name, code)
			}
		}
	}
}

// Event keys are chosen by the caller, so they are only unique per owner and
// endpoint; one tenant's key must not mark another tenant's event as sent.
func TestNotificationIdempotencyIsScopedToOwner(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0
	newTenant := func(name string) (*models.User, *models.User) {
		t.Helper()
		owner := env.createUser(t, testUserSeed{
			name: name, email: name + "@example.com", pid: 1, oid: 0, dna: ".1.",
			rates: 1, level: 1, gear: 1, role: 1, factor: 1, tpd: conf.TPDThreshold + 1, userLimit: 8,
			creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		})
		owner.OID = owner.ID
		if err := env.db.Model(&models.User{}).Where("id = ?", owner.ID).Update("oid", owner.ID).Error; err != nil {
			t.Fatal(err)
		}
		customer := env.createUser(t, testUserSeed{
			name: name + "-customer", email: name + "-customer@example.com", pid: owner.ID, oid: owner.ID,
			dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1, tpd: conf.TPDThreshold + 1,
		})
		for _, user := range []*models.User{owner, customer} {
			env.cacheUser(user)
			env.mustUpdateRedisUser(t, user)
		}
		return owner, customer
	}
	ownerA, customerA := newTenant("idem-tenant-a")
	ownerB, customerB := newTenant("idem-tenant-b")

	deliver := func(owner, customer *models.User) string {
		t.Helper()
		body := fmt.Sprintf(`{"idempotency_key":"shared-event","order_id":7,"user_id":%d,"out_trade_no":"SP-7","amount_fen":100,"delivery_content":"code"}`, customer.ID)
		rec := performCriticalNotificationRequest(t, env, "/x-notify/digital-delivered", owner.SecretKey, "", body)
		if rec.Code != http.StatusOK {
			t.Fatalf("delivery for owner %d: got %d %s", owner.ID, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if body := deliver(ownerA, customerA); strings.Contains(body, "duplicate") {
		t.Fatalf("first delivery reported duplicate: %s", body)
	}
	if body := deliver(ownerB, customerB); strings.Contains(body, "duplicate") {
		t.Fatalf("another tenant's event was treated as a duplicate: %s", body)
	}
	if body := deliver(ownerA, customerA); !strings.Contains(body, `"duplicate":true`) {
		t.Fatalf("repeated event was not deduplicated: %s", body)
	}
}
