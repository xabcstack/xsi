package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"xsi/conf"
	"xsi/internal/xstring"
	"xsi/models"
)

func TestGenerateSystemNameUsesConfiguredPrefix(t *testing.T) {
	env := newHandlerTestEnv(t)

	for _, prefix := range []string{ownerAccountNamePrefix, userAccountNamePrefix, childAccountNamePrefix} {
		username := generateSystemName(prefix, env.p)
		if !xstring.IsValidName(username) {
			t.Fatalf("expected generated username to be valid, got %q", username)
		}
		if !strings.HasPrefix(username, prefix) {
			t.Fatalf("expected generated username to start with %q, got %q", prefix, username)
		}
		if len(username) != len(prefix)+systemNameLength {
			t.Fatalf("expected generated username length %d, got %d (%q)", len(prefix)+systemNameLength, len(username), username)
		}
	}
}

func TestAddUserAutoGeneratesNameWhenMissing(t *testing.T) {
	env := newHandlerTestEnv(t)

	parent := env.createUser(t, testUserSeed{
		name:          "auto-name-parent",
		email:         "auto-name-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     80,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(parent)

	rec := env.performAdd(t, parent.SecretKey, `{"Email":"child-email-can-change@example.com","CreditGranted":120}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected add request to succeed, got %d: %s", rec.Code, rec.Body.String())
	}

	var result struct {
		Action string `json:"Action"`
		User   struct {
			ID        uint   `json:"ID"`
			SecretKey string `json:"SecretKey"`
			Updates   struct {
				Name          string  `json:"Name"`
				Email         string  `json:"Email"`
				CreditGranted float64 `json:"CreditGranted"`
			} `json:"Updates"`
		} `json:"User"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if result.Action != "add" {
		t.Fatalf("expected add action, got %q", result.Action)
	}
	if result.User.ID == 0 {
		t.Fatalf("expected created user id in response")
	}
	if result.User.SecretKey == "" {
		t.Fatalf("expected created user secret key in response")
	}
	if !xstring.IsValidName(result.User.Updates.Name) {
		t.Fatalf("expected generated name to be valid, got %q", result.User.Updates.Name)
	}
	if !strings.HasPrefix(result.User.Updates.Name, childAccountNamePrefix) {
		t.Fatalf("expected generated name to start with %q, got %q", childAccountNamePrefix, result.User.Updates.Name)
	}
	if len(result.User.Updates.Name) != len(childAccountNamePrefix)+systemNameLength {
		t.Fatalf("expected generated name length %d, got %d (%q)", len(childAccountNamePrefix)+systemNameLength, len(result.User.Updates.Name), result.User.Updates.Name)
	}
	if result.User.Updates.Email != "child-email-can-change@example.com" {
		t.Fatalf("expected response email to match request, got %q", result.User.Updates.Email)
	}
	if result.User.Updates.CreditGranted != 120 {
		t.Fatalf("expected credit granted 120, got %.2f", result.User.Updates.CreditGranted)
	}

	child, err := env.p.user.GetByName(result.User.Updates.Name)
	if err != nil {
		t.Fatalf("failed to load created child by generated name: %v", err)
	}
	if child == nil {
		t.Fatalf("expected created child to exist")
	}
	if child.Email != "child-email-can-change@example.com" {
		t.Fatalf("expected persisted child email to match request, got %q", child.Email)
	}
}

func TestAddUserDoesNotCarryInvoiceInfo(t *testing.T) {
	env := newHandlerTestEnv(t)

	parent := env.createUser(t, testUserSeed{
		name:          "invoice-independent-parent",
		email:         "invoice-independent-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     80,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	parent.InvoiceInfo = models.InvoiceInfo{Type: "general", CompanyName: "Parent Co", TaxNo: "PARENT-TAX"}
	if err := env.db.Model(&models.User{}).Where("id = ?", parent.ID).Update("invoice_info", parent.InvoiceInfo).Error; err != nil {
		t.Fatalf("failed to seed parent invoice info: %v", err)
	}
	env.cacheUser(parent)

	rec := env.performAdd(t, parent.SecretKey, `{"Name":"invoice-independent-child","Email":"invoice-independent-child@example.com","CreditGranted":120,"InvoiceInfo":{"type":"special","company_name":"Request Co","tax_no":"REQUEST-TAX","registered_address":"Shanghai","registered_phone":"021-12345678","bank_name":"CMB","bank_account":"123456","email":"invoice@example.com"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected add request to succeed, got %d: %s", rec.Code, rec.Body.String())
	}

	var result struct {
		User struct {
			Updates map[string]interface{} `json:"Updates"`
		} `json:"User"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if _, ok := result.User.Updates["InvoiceInfo"]; ok {
		t.Fatalf("expected add response not to include InvoiceInfo, got %v", result.User.Updates["InvoiceInfo"])
	}

	child, err := env.p.user.GetByName("invoice-independent-child")
	if err != nil {
		t.Fatalf("failed to load created child: %v", err)
	}
	if child == nil {
		t.Fatalf("expected created child to exist")
	}
	if child.InvoiceInfo.CompanyName != "" || child.InvoiceInfo.TaxNo != "" || child.InvoiceInfo.Email != "" {
		t.Fatalf("expected created child invoice info to start empty, got %+v", child.InvoiceInfo)
	}
}

func TestUpdateUserRejectsNameChange(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	parent := env.createUser(t, testUserSeed{
		name:          "readonly-name-parent",
		email:         "readonly-name-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "c_abcd123456",
		email:         "readonly-child@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     0,
		creditBalance: models.CreditBalance{},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"Name":"c_zzzzzzzzzz"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Unknown field: Name") {
		t.Fatalf("expected unknown field error, got %s", rec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	if childDB.Name != "c_abcd123456" {
		t.Fatalf("expected child name unchanged, got %q", childDB.Name)
	}
}
