package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"xsi/conf"
	"xsi/middleware"
)

func performConfigRequest(t *testing.T, p *ProxyHandler, method, actorKey, body string) *httptest.ResponseRecorder {
	t.Helper()

	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}

	req := httptest.NewRequest(method, "/x-config", reader)
	req.Header.Set("Authorization", "Bearer "+actorKey)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	rec := httptest.NewRecorder()
	ConfigHandler(p).ServeHTTP(rec, req)
	return rec
}

func promoteToOwner(t *testing.T, env *handlerTestEnv, userID uint, secretKey string) {
	t.Helper()

	if err := env.db.Model(&struct{}{}).Table("users").Where("id = ?", userID).Update("oid", userID).Error; err != nil {
		t.Fatalf("failed to promote user %d to owner: %v", userID, err)
	}

	user := env.mustGetUser(t, userID)
	user.OID = user.ID
	user.SecretKey = secretKey
	user.PartialKey = secretKey[len(secretKey)-20:]
	env.cacheUser(user)
	env.mustUpdateRedisUser(t, user)
}

func TestConfigHandlerKeepsSMTPPasswordWriteOnly(t *testing.T) {
	env := newHandlerTestEnv(t)
	owner := env.createUser(t, testUserSeed{name: "mailtenant", email: "mail@example.test", pid: 1, dna: ".1."})
	for _, tc := range []struct {
		method, body string
		success      bool
	}{
		{http.MethodPut, `{"EMAIL_PASS":"private-fixture","EMAIL_PORT":"465"}`, true},
		{http.MethodPost, `{"EMAIL_PASS":"private-fixture","EMAIL_PORT":"465","INVALID_FIELD":"bad"}`, false},
		{http.MethodGet, "", true},
	} {
		rec := performConfigRequest(t, env.p, tc.method, owner.SecretKey, tc.body)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "private-fixture") {
			t.Fatalf("%s returned status %d or echoed a credential", tc.method, rec.Code)
		}
		var result struct {
			Success bool
			Updated map[string]string
			Message string
			Errors  map[string]string
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Success != tc.success || (!tc.success && (result.Message != "" || result.Errors["INVALID_FIELD"] == "")) {
			t.Fatalf("%s did not report config validation accurately", tc.method)
		}
		if tc.method != http.MethodGet && result.Updated["EMAIL_PORT"] != "465" {
			t.Fatal("missing non-sensitive update")
		}
		if conf.OwnerConfigs.GetOrLoadConfig(owner.ID).EmailPass != "private-fixture" {
			t.Fatal("password was not stored")
		}
	}
}

func TestConfigHandlerRestrictsSignupDomainListsToRoot(t *testing.T) {
	env := newHandlerTestEnv(t)

	root := env.mustGetUser(t, 1)
	root.SecretKey = testSecretKey("root")
	root.PartialKey = root.SecretKey[len(root.SecretKey)-20:]
	env.cacheUser(root)
	env.mustUpdateRedisUser(t, root)

	owner := env.createUser(t, testUserSeed{
		name:          "ownerdenycfg",
		email:         "ownerdenycfg@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 100,
		userLimit:     10,
		creditBalance: nil,
	})
	promoteToOwner(t, env, owner.ID, owner.SecretKey)

	rec := performConfigRequest(t, env.p, http.MethodPost, owner.SecretKey, `{"SIGNUP_DENY_DOMAINS":"api64.top"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected non-root update to fail with 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Only root can modify this config") {
		t.Fatalf("expected root-only error, got %s", rec.Body.String())
	}

	rec = performConfigRequest(t, env.p, http.MethodPost, owner.SecretKey, `{"SIGNUP_ALLOW_DOMAINS":"company.com"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected non-root allowlist update to fail with 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Only root can modify this config") {
		t.Fatalf("expected root-only error for allowlist, got %s", rec.Body.String())
	}

	rec = performConfigRequest(t, env.p, http.MethodPost, root.SecretKey, `{"SIGNUP_DENY_DOMAINS":"cc"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected bare TLD denylist update to fail with 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Invalid domain rules: cc") {
		t.Fatalf("expected invalid bare TLD error, got %s", rec.Body.String())
	}

	rec = performConfigRequest(t, env.p, http.MethodPost, root.SecretKey, `{"SIGNUP_ALLOW_DOMAINS":"company.com\n*.school.edu.cn\n*.edu","SIGNUP_DENY_DOMAINS":"api64.top\n*.mailinator.com\n*.cc"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected root update to succeed, got %d: %s", rec.Code, rec.Body.String())
	}

	cfg := conf.OwnerConfigs.GetOrLoadConfig(1)
	if got := strings.Join(cfg.SignupAllowDomains, ","); got != "*.edu,*.school.edu.cn,company.com" {
		t.Fatalf("unexpected stored allow domains: %q", got)
	}
	if got := strings.Join(cfg.SignupDenyDomains, ","); got != "*.cc,*.mailinator.com,api64.top" {
		t.Fatalf("unexpected stored deny domains: %q", got)
	}

	rec = performConfigRequest(t, env.p, http.MethodGet, root.SecretKey, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected root config get to succeed, got %d: %s", rec.Code, rec.Body.String())
	}

	var payload struct {
		Success bool                   `json:"success"`
		Configs map[string]interface{} `json:"configs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to parse config response: %v", err)
	}
	if got := payload.Configs["SIGNUP_ALLOW_DOMAINS"]; got != "*.edu\n*.school.edu.cn\ncompany.com" {
		t.Fatalf("expected root config response to include allow domains, got %#v", got)
	}
	if got := payload.Configs["SIGNUP_DENY_DOMAINS"]; got != "*.cc\n*.mailinator.com\napi64.top" {
		t.Fatalf("expected root config response to include deny domains, got %#v", got)
	}
}

func TestSendVerificationCodeRejectsSignupDomainOutsideRootAllowlist(t *testing.T) {
	env := newHandlerTestEnv(t)

	root := env.mustGetUser(t, 1)
	root.SecretKey = testSecretKey("root")
	root.PartialKey = root.SecretKey[len(root.SecretKey)-20:]
	env.cacheUser(root)
	env.mustUpdateRedisUser(t, root)

	if err := conf.OwnerConfigs.UpdateConfig(1, "SIGNUP_ALLOW_DOMAINS", "company.com"); err != nil {
		t.Fatalf("failed to set signup allow domains: %v", err)
	}

	oldSafeEnable := conf.SafeEnable
	oldAntiAbuse := antiAbuse
	conf.SafeEnable = true
	antiAbuse = middleware.NewAntiAbuseMiddleware(conf.MailRedis, middleware.DefaultSignupConfig)
	t.Cleanup(func() {
		conf.SafeEnable = oldSafeEnable
		antiAbuse = oldAntiAbuse
	})

	req := httptest.NewRequest(http.MethodPost, "/x-sign", strings.NewReader(`{"email":"user@example.com"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "198.51.100.10:1234"
	rec := httptest.NewRecorder()

	sendVerificationCode(rec, req, env.p)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected allowlist miss to fail with 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Email domain is not allowed for self-registration") {
		t.Fatalf("expected allowlist error, got %s", rec.Body.String())
	}
	if conf.MailRedis.Exists("sign:code:user@example.com") {
		t.Fatalf("expected verification code not to be created for allowlist miss")
	}
}

func TestSendVerificationCodeRejectsRootDeniedSignupDomain(t *testing.T) {
	env := newHandlerTestEnv(t)

	root := env.mustGetUser(t, 1)
	root.SecretKey = testSecretKey("root")
	root.PartialKey = root.SecretKey[len(root.SecretKey)-20:]
	env.cacheUser(root)
	env.mustUpdateRedisUser(t, root)

	if err := conf.OwnerConfigs.UpdateConfig(1, "SIGNUP_DENY_DOMAINS", "api64.top"); err != nil {
		t.Fatalf("failed to set signup deny domains: %v", err)
	}

	oldSafeEnable := conf.SafeEnable
	oldAntiAbuse := antiAbuse
	conf.SafeEnable = true
	antiAbuse = middleware.NewAntiAbuseMiddleware(conf.MailRedis, middleware.DefaultSignupConfig)
	t.Cleanup(func() {
		conf.SafeEnable = oldSafeEnable
		antiAbuse = oldAntiAbuse
	})

	req := httptest.NewRequest(http.MethodPost, "/x-sign", strings.NewReader(`{"email":"user@api64.top"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "198.51.100.10:1234"
	rec := httptest.NewRecorder()

	sendVerificationCode(rec, req, env.p)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected denylisted signup to fail with 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Email domain is not allowed for self-registration") {
		t.Fatalf("expected denylist error, got %s", rec.Body.String())
	}
	if conf.MailRedis.Exists("sign:code:user@api64.top") {
		t.Fatalf("expected verification code not to be created for denylisted domain")
	}
}

func TestSendVerificationCodeUsesDenylistWhenDomainMatchesAllowAndDeny(t *testing.T) {
	env := newHandlerTestEnv(t)

	root := env.mustGetUser(t, 1)
	root.SecretKey = testSecretKey("root")
	root.PartialKey = root.SecretKey[len(root.SecretKey)-20:]
	env.cacheUser(root)
	env.mustUpdateRedisUser(t, root)

	if err := conf.OwnerConfigs.UpdateConfig(1, "SIGNUP_ALLOW_DOMAINS", "api64.top"); err != nil {
		t.Fatalf("failed to set signup allow domains: %v", err)
	}
	if err := conf.OwnerConfigs.UpdateConfig(1, "SIGNUP_DENY_DOMAINS", "api64.top"); err != nil {
		t.Fatalf("failed to set signup deny domains: %v", err)
	}

	oldSafeEnable := conf.SafeEnable
	oldAntiAbuse := antiAbuse
	conf.SafeEnable = true
	antiAbuse = middleware.NewAntiAbuseMiddleware(conf.MailRedis, middleware.DefaultSignupConfig)
	t.Cleanup(func() {
		conf.SafeEnable = oldSafeEnable
		antiAbuse = oldAntiAbuse
	})

	req := httptest.NewRequest(http.MethodPost, "/x-sign", strings.NewReader(`{"email":"user@api64.top"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "198.51.100.11:1234"
	rec := httptest.NewRecorder()

	sendVerificationCode(rec, req, env.p)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected denylisted signup to fail with 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Email domain is not allowed for self-registration") {
		t.Fatalf("expected denylist error, got %s", rec.Body.String())
	}
}
