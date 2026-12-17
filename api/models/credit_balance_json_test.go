package models

import (
	"encoding/json"
	"testing"
)

func TestCreditBalanceMarshalNilAsEmptyArray(t *testing.T) {
	type payload struct {
		CreditBalance CreditBalance `json:"credit_balance"`
	}

	data, err := json.Marshal(payload{})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if string(data) != `{"credit_balance":[]}` {
		t.Fatalf("expected empty array, got %s", data)
	}
}

func TestCreditBalanceUnmarshalNullAsEmptyArray(t *testing.T) {
	type payload struct {
		CreditBalance CreditBalance `json:"credit_balance"`
	}

	var decoded payload
	if err := json.Unmarshal([]byte(`{"credit_balance":null}`), &decoded); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if decoded.CreditBalance == nil {
		t.Fatalf("expected empty slice, got nil")
	}
	if len(decoded.CreditBalance) != 0 {
		t.Fatalf("expected no credit buckets, got %d", len(decoded.CreditBalance))
	}
}

func TestUserMarshalNilCreditBalanceAsEmptyArray(t *testing.T) {
	var user User

	data, err := json.Marshal(user)
	if err != nil {
		t.Fatalf("marshal user: %v", err)
	}

	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal user json: %v", err)
	}

	value, ok := decoded["CreditBalance"]
	if !ok {
		t.Fatalf("expected CreditBalance field in user json")
	}
	credits, ok := value.([]any)
	if !ok {
		t.Fatalf("expected CreditBalance to be encoded as array, got %T", value)
	}
	if len(credits) != 0 {
		t.Fatalf("expected empty array, got %d entries", len(credits))
	}
}

func TestUserUnmarshalNullCreditBalanceAsEmptyArray(t *testing.T) {
	var user User
	if err := json.Unmarshal([]byte(`{"CreditBalance":null}`), &user); err != nil {
		t.Fatalf("unmarshal user: %v", err)
	}
	if user.CreditBalance == nil {
		t.Fatalf("expected empty slice, got nil")
	}
	if len(user.CreditBalance) != 0 {
		t.Fatalf("expected no credit buckets, got %d", len(user.CreditBalance))
	}
}

func TestCreditBalanceScanNilAsEmptyArray(t *testing.T) {
	var credits CreditBalance

	if err := credits.Scan(nil); err != nil {
		t.Fatalf("scan nil: %v", err)
	}
	if credits == nil {
		t.Fatalf("expected empty slice, got nil")
	}
	if len(credits) != 0 {
		t.Fatalf("expected no credit buckets, got %d", len(credits))
	}
}
