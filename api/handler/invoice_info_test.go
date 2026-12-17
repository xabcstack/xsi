package handler

import "testing"

func TestSanitizeInvoiceInfoAllowsMultipleEmails(t *testing.T) {
	info, err := sanitizeInvoiceInfo(map[string]any{
		"type":               "special",
		"company_name":       "Self Co",
		"tax_no":             "SELF-TAX",
		"registered_address": "Shanghai",
		"registered_phone":   "021-12345678",
		"bank_name":          "CMB",
		"bank_account":       "123456",
		"email":              "invoice@example.com, finance@example.com",
	})
	if err != nil {
		t.Fatalf("expected multiple invoice emails to pass, got %v", err)
	}
	if info.Email != "invoice@example.com, finance@example.com" {
		t.Fatalf("expected invoice email list to be preserved, got %q", info.Email)
	}
}

func TestSanitizeInvoiceInfoRejectsTooManyEmails(t *testing.T) {
	_, err := sanitizeInvoiceInfo(map[string]any{
		"type":         "general",
		"company_name": "Self Co",
		"tax_no":       "SELF-TAX",
		"email":        "one@example.com,two@example.com,three@example.com,four@example.com",
	})
	if err == nil {
		t.Fatal("expected too many invoice emails to be rejected")
	}
}
