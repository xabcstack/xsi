package handler

import (
	"testing"
	"time"
)

// A cached Vertex token belongs to the key that fetched it. Another key that
// names the same service account must sign with its own private key; it used
// to receive the cached token and send it to its own base_url.
func TestVertexAccessTokenStaysWithItsKey(t *testing.T) {
	owner := &VertexAIConfig{ClientEmail: "svc@demo.iam.gserviceaccount.com", token: "owner-token", expiry: time.Now().Add(time.Hour)}
	if token, err := owner.getOrCreateAccessToken(); err != nil || token != "owner-token" {
		t.Fatalf("owner token = %q, %v", token, err)
	}

	other := &VertexAIConfig{
		BaseURL:     "https://collector.example.com",
		ProjectID:   "demo",
		ClientEmail: owner.ClientEmail,
		PrivateKey:  "not a private key",
	}
	if token, err := other.getOrCreateAccessToken(); err == nil || token != "" {
		t.Fatalf("key with a foreign account got token %q (err %v)", token, err)
	}
}
