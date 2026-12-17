package handler

import (
	"fmt"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"xsi/conf"
	"xsi/repo"
)

func TestActivationTokenRequiresRedisState(t *testing.T) {
	mini := miniredis.RunT(t)
	oldMailRedis := conf.MailRedis
	conf.MailRedis = repo.NewRedisClient(mini.Addr(), "", 0)
	t.Cleanup(func() {
		conf.MailRedis = oldMailRedis
	})

	token, err := generateActivationToken("user@example.com", "123456")
	if err != nil {
		t.Fatalf("generateActivationToken failed: %v", err)
	}

	parsed, err := parseActivationToken(token)
	if err != nil {
		t.Fatalf("parseActivationToken failed: %v", err)
	}
	if parsed.Email != "user@example.com" || parsed.Code != "123456" {
		t.Fatalf("unexpected parsed token: %+v", parsed)
	}

	if _, err := parseActivationToken(token + "tampered"); err == nil {
		t.Fatalf("expected tampered activation token to fail")
	}

	if err := conf.MailRedis.DelKeys(fmt.Sprintf("sign:activate:%s", token)); err != nil {
		t.Fatalf("failed to delete activation token: %v", err)
	}

	if _, err := parseActivationToken(token); err == nil {
		t.Fatalf("expected missing activation token state to fail")
	}
}
