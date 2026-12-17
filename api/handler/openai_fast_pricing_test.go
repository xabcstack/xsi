package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"testing"

	"xsi/conf"
	"xsi/models"
	"xsi/pkg/gjson"
)

func TestOpenAIFastPricingUsesResponseTierAcrossTransports(t *testing.T) {
	for _, tt := range []struct {
		name, request, response string
		multiplier              float64
	}{
		{"priority fallback", `{"service_tier":"priority"}`, ``, 2},
		{"legacy fast fallback", `{"service_tier":"fast"}`, ``, 2},
		{"automatic tier", `{"service_tier":"auto"}`, ``, 1},
		{"actual priority", `{}`, `"service_tier":"priority",`, 2},
		{"actual default overrides fast", `{"service_tier":"priority"}`, `"service_tier":"default",`, 1},
		{"actual fast overrides standard", `{"service_tier":"default"}`, `"service_tier":"fast",`, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte(`{"type":"response.completed","response":{"id":"r1",` + tt.response + `"usage":{"input_tokens":1000,"output_tokens":200}}}`)
			for _, transport := range []string{"json", "sse", "websocket"} {
				t.Run(transport, func(t *testing.T) {
					usage := Usage{RequestedSpeed: requestedSpeedFromBody([]byte(tt.request)), User: &models.User{Rates: 1, Factor: 1}, PromptDetails: map[string]float64{}, CompletionDetails: map[string]float64{}, CachedDetails: map[string]float64{}}
					var decoded map[string]interface{}
					if err := json.Unmarshal(body, &decoded); err != nil {
						t.Fatal(err)
					}
					switch transport {
					case "json":
						var err error
						usage, err = handleSingleJSONResponse(decoded, []byte(tt.request), &usage)
						if err != nil {
							t.Fatal(err)
						}
					case "sse":
						tracker := newSSEUsageTracker()
						tracker.WriteChunk(append(append([]byte("data: "), body...), '\n'))
						if !cloneSSEUsageTracker(tracker).Apply(&usage) {
							t.Fatal("missing stream usage")
						}
					case "websocket":
						rt := &openAIResponsesRuntime{key: &models.Key{}, session: &wsSession{}, current: &wsResponsesTurn{RequestedSpeed: usage.RequestedSpeed, UserSnapshot: usage.User}}
						var ok bool
						usage, ok = rt.finalizeTurn(decoded)
						if !ok {
							t.Fatal("missing websocket usage")
						}
					}
					model := ChatModel{InputText: 10, OutputText: 50, Rates: 1, FastTokenMultiplier: 2}
					requireFloatEqual(t, "token charge", calculateChatCreditUsed(&usage, model), 0.02*tt.multiplier)
				})
			}
		})
	}
}

func TestOpenAIFastPricingStreamPreservesLatestObservedSpeed(t *testing.T) {
	tracker := newSSEUsageTracker()
	for _, event := range []string{
		`{"type":"response.created","response":{"model":"gpt-6-astra","usage":{"speed":"fast"}}}`,
		`{"type":"response.in_progress","response":{"service_tier":"default"}}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":1000,"output_tokens":200}}}`,
	} {
		tracker.WriteChunk([]byte("data: " + event + "\n\n"))
	}
	usage := Usage{RequestedSpeed: billingSpeedFast, PromptDetails: map[string]float64{}, CompletionDetails: map[string]float64{}, CachedDetails: map[string]float64{}}
	if !cloneSSEUsageTracker(tracker).Apply(&usage) || usage.ResponseSpeed != billingSpeedStandard {
		t.Fatalf("latest tier was lost: %+v", usage)
	}
}

func TestOpenAIFastPricingFollowsActualHTTPRouteIncludingRetries(t *testing.T) {
	for _, levels := range [][2]int{{1, 10}, {10, 1}} {
		t.Run(fmt.Sprint(levels), func(t *testing.T) {
			body := []byte(`{"model":"gpt-6-astra","service_tier":"priority","input":"hello"}`)
			user := &models.User{Rates: 1, Factor: 1}
			key := &models.Key{ID: 1, Level: levels[0], Provider: "https://api.openai.com", SecretKey: "test-key"}
			p := &ProxyHandler{proxyPool: NewProxyPool(conf.Transport)}
			in := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
			in.Header.Set("Content-Type", "application/json")
			proxy, req := p.setProxyRewrite(in, "Authorization", "test-user", levels[0], user, key, 0, 1, body, scanRequestBodyFields(body), "gpt-6-astra", "gpt-6-astra", "", 1)
			out := req.Clone(req.Context())
			proxy.Rewrite(&httputil.ProxyRequest{In: req, Out: out})
			data := requestContextData(req)
			assertCharge := func(forwarded *http.Request, level int) {
				t.Helper()
				sent, err := io.ReadAll(forwarded.Body)
				if err != nil {
					t.Fatal(err)
				}
				if got := gjson.GetBytes(sent, "service_tier").String(); got != "priority" {
					t.Fatalf("level %d forwarded incorrect tier: %s", level, sent)
				}
				rw := &responseWriter{ResponseWriter: httptest.NewRecorder(), statusCode: http.StatusOK}
				usage, err := p.calculateUsage(rw, req, false, user, body, []byte(`{"usage":{"input_tokens":1000,"output_tokens":200}}`), "test", "gpt-6-astra", "gpt-6-astra", 1, 0, 0, level)
				if err != nil {
					t.Fatal(err)
				}
				requireFloatEqual(t, "actual-route charge", calculateChatCreditUsed(&usage, ChatModel{InputText: 10, OutputText: 50, Rates: 1, FastTokenMultiplier: 2}), 0.04)
			}
			assertCharge(out, levels[0])
			installRetryLifecycleClient(t, retryLifecycleRoundTripper(func(retry *http.Request) (*http.Response, error) {
				assertCharge(retry, levels[1])
				return successfulRetryLifecycleResponse(retry, io.NopCloser(bytes.NewReader(nil))), nil
			}))
			retryKey := *key
			retryKey.Level = levels[1]
			resp, err := p.sendHTTPRequest(&http.Response{Request: out.WithContext(context.WithValue(out.Context(), contextDataKey, data))}, &retryKey, data.BodyBytes, "gpt-6-astra")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if !bytes.Equal(data.BodyBytes, body) {
				t.Fatal("retry source body was changed")
			}
		})
	}
}
