package handler

import (
	"encoding/json"
	"testing"

	"xsi/internal/queue"
)

func emailPayloadFromStreamEntry(t *testing.T, values []string) queue.SendEmailPayload {
	t.Helper()

	var rawPayload string
	for i := 0; i+1 < len(values); i += 2 {
		if values[i] == "payload" {
			rawPayload = values[i+1]
			break
		}
	}
	if rawPayload == "" {
		t.Fatalf("email stream entry did not contain payload: %#v", values)
	}

	var payload queue.SendEmailPayload
	if err := json.Unmarshal([]byte(rawPayload), &payload); err != nil {
		t.Fatalf("failed to decode email stream payload: %v", err)
	}
	return payload
}
