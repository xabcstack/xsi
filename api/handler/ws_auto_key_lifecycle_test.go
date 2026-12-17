package handler

import (
	"net/http"
	"testing"

	"github.com/gorilla/websocket"
)

func TestClassifyWSUpstreamPayloadFailureMarksExplicitStatus(t *testing.T) {
	tests := []struct {
		name    string
		payload string
	}{
		{
			name:    "status",
			payload: `{"type":"error","status":402,"error":{"message":"payment required"}}`,
		},
		{
			name:    "status_code",
			payload: `{"type":"error","status_code":402,"error":{"message":"payment required"}}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			failure, classified := classifyWSUpstreamPayloadFailure([]byte(test.payload))
			if !classified {
				t.Fatal("expected payload to be classified")
			}
			if failure.StatusCode != http.StatusPaymentRequired {
				t.Fatalf("status = %d, want %d", failure.StatusCode, http.StatusPaymentRequired)
			}
			if !failure.StatusExplicit {
				t.Fatal("expected payload status to be marked explicit")
			}
		})
	}
}

func TestClassifyWSUpstreamPayloadFailureKeepsInferred503Implicit(t *testing.T) {
	tests := []struct {
		name    string
		payload string
	}{
		{
			name:    "server_error_type",
			payload: `{"type":"error","error":{"message":"upstream failed","type":"server_error"}}`,
		},
		{
			name:    "retryable_message",
			payload: `{"type":"error","error":{"message":"temporary upstream failure","retryable":true}}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			failure, classified := classifyWSUpstreamPayloadFailure([]byte(test.payload))
			if !classified {
				t.Fatal("expected payload to be classified")
			}
			if failure.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want %d", failure.StatusCode, http.StatusServiceUnavailable)
			}
			if failure.StatusExplicit {
				t.Fatal("inferred status must not be marked explicit")
			}
		})
	}
}

func TestClassifyWSPassthroughReadFailureKeepsSynthetic503Implicit(t *testing.T) {
	failure, classified := classifyWSPassthroughRetryableReadFailure(&websocket.CloseError{
		Code: websocket.CloseTryAgainLater,
		Text: "temporary upstream failure",
	})
	if !classified {
		t.Fatal("expected close 1013 to be classified")
	}
	if failure.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", failure.StatusCode, http.StatusServiceUnavailable)
	}
	if failure.StatusExplicit {
		t.Fatal("synthetic close status must not be marked explicit")
	}
}
