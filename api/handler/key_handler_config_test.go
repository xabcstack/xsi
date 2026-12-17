package handler

import "testing"

func TestProcessKeyConfigDropsRequestBodyCompression(t *testing.T) {
	t.Parallel()

	config := processKeyConfig(map[string]interface{}{
		"provider_type": "  Azure ",
	}, "")
	if got := config["provider_type"]; got != "azure" {
		t.Fatalf("expected canonical provider_type azure, got %#v", got)
	}

	for _, value := range []interface{}{" ZSTD ", "off", "gzip", 1} {
		config = processKeyConfig(map[string]interface{}{
			"request_body_compression": value,
			"provider_type":            "standard",
		}, "")
		if _, exists := config["request_body_compression"]; exists {
			t.Fatalf("expected request_body_compression %#v to be dropped, got %#v", value, config["request_body_compression"])
		}
	}
}

func TestProcessKeyConfigRemovesInvalidProviderType(t *testing.T) {
	t.Parallel()

	for _, value := range []interface{}{nil, "", "  ", true, float64(7792), map[string]interface{}{"name": "codex"}} {
		config := processKeyConfig(map[string]interface{}{"provider_type": value}, "")
		if _, exists := config["provider_type"]; exists {
			t.Fatalf("provider_type=%#v should be removed, got %#v", value, config["provider_type"])
		}
	}

	config := processKeyConfig(map[string]interface{}{"provider_type": "  CODEX  "}, "")
	if got := config["provider_type"]; got != "codex" {
		t.Fatalf("expected canonical provider_type codex, got %#v", got)
	}
}

func TestValidateKeyConfigRejectsInvalidProviderType(t *testing.T) {
	t.Parallel()

	if err := validateKeyConfig(map[string]interface{}{
		"provider_type": true,
	}); err == nil {
		t.Fatal("expected non-string provider_type to be rejected")
	}

	if err := validateKeyConfig(map[string]interface{}{
		"provider_type": nil,
	}); err != nil {
		t.Fatalf("expected nil provider_type to clear the marker: %v", err)
	}
}

func TestIsSelfReferenceProvider(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		requestHost string
		provider    string
		want        bool
	}{
		{
			name:        "same host and same explicit port",
			requestHost: "10.4.0.16:3443",
			provider:    "http://10.4.0.16:3443",
			want:        true,
		},
		{
			name:        "same host and different explicit ports",
			requestHost: "10.4.0.16:3443",
			provider:    "http://10.4.0.16:7792",
			want:        false,
		},
		{
			name:        "same host with missing port remains protected",
			requestHost: "api-xai.ainaibahub.com",
			provider:    "https://api-xai.ainaibahub.com",
			want:        true,
		},
		{
			name:        "different host",
			requestHost: "api-xai.ainaibahub.com",
			provider:    "https://api.anthropic.com",
			want:        false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isSelfReferenceProvider(tt.requestHost, tt.provider); got != tt.want {
				t.Fatalf("isSelfReferenceProvider(%q, %q) = %v, want %v", tt.requestHost, tt.provider, got, tt.want)
			}
		})
	}
}
