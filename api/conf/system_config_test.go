package conf

import (
	"strings"
	"testing"
)

func TestPackageInitSkipsDeploymentStorageInTests(t *testing.T) {
	if Postgres != nil || Redis != nil || MailRedis != nil || OwnerConfigs.redis != nil {
		t.Fatal("tests must supply their own storage")
	}
}

func TestParseInitUsers(t *testing.T) {
	k1 := "sk-Xvs" + strings.Repeat("a", 45)
	k2 := "sk-Xvs" + strings.Repeat("b", 45)
	for _, sep := range []string{",", ";"} {
		users, err := parseInitUsers(" root::admin@example.org::" + k1 + sep + "\n alice :: a@example.org :: " + k2 + " ")
		if err != nil || len(users) != 2 {
			t.Fatalf("expected two users, got %d, %v", len(users), err)
		}
		if users[0].Name != "root" || users[0].SecretKey != k1 || users[1].Name != "alice" || users[1].Email != "a@example.org" || users[1].SecretKey != k2 {
			t.Fatal("unexpected account fields")
		}
	}
	if users, err := parseInitUsers("  "); err != nil || len(users) != 0 {
		t.Fatal("empty configuration should not provision accounts")
	}
}

func TestParseInitUsersRejectsIncompleteBatchWithoutLeakingCredentials(t *testing.T) {
	key := "sk-Xvs" + strings.Repeat("a", 45)
	for _, bad := range []string{"", "incomplete", "a::b", "a::b::" + key + "::extra", " ::b::" + key, "a:: ::" + key,
		"a::b::CHANGE_ME_ROOT_KEY", "a::b::" + key[:50], "a::b::" + strings.Repeat("x", 51)} {
		users, err := parseInitUsers("root::admin@example.org::" + key + "," + bad)
		if err == nil || users != nil || !strings.Contains(err.Error(), "entry 2") {
			t.Fatalf("expected an error at the second account, got %v", err)
		}
		if strings.Contains(err.Error(), "admin@example.org") || strings.Contains(err.Error(), key[:40]) || strings.Contains(err.Error(), "CHANGE_ME") {
			t.Fatal("error includes a credential or account detail")
		}
	}
}
