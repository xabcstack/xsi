package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"xsi/conf"
	"xsi/models"
)

func TestGPTImage26DirectUsageUsesReportedTokens(t *testing.T) {
	loadTestPricing(t)
	for _, model := range []string{gptImage26SunburstModel, gptImage26FlareModel} {
		for _, path := range []string{"/v1/images/generations", "/v1/images/edits"} {
			t.Run(model+path, func(t *testing.T) {
				requestBody := []byte(`{"model":"` + model + `","prompt":"draw","quality":"max","n":2}`)
				req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(requestBody))
				req.Header.Set("Content-Type", "application/json")
				rw := newResponseWriter(httptest.NewRecorder(), true, nil)
				defer releaseResponseWriter(rw)
				rw.WriteHeader(http.StatusOK)
				// Synthetic usage: token counts and returned images take precedence
				// over the requested quality, size, and number of images.
				responseBody := []byte(`{"model":"` + model + `","data":[{"b64_json":"Zm9v"}],"usage":{"input_tokens":120,"output_tokens":823,"input_tokens_details":{"text_tokens":20,"image_tokens":100},"output_tokens_details":{"image_tokens":823}}}`)
				user := &models.User{Rates: 1, Factor: 1}
				usage, err := (&ProxyHandler{}).calculateUsage(rw, req, false, user, requestBody, responseBody, "", model, model, 1, 0, 0, 0)
				if err != nil {
					t.Fatal(err)
				}
				requireFloatEqual(t, "input tokens", usage.Prompt, 120)
				requireFloatEqual(t, "output tokens", usage.Completion, 823)
				requireFloatEqual(t, "returned images", usage.ImageN, 1)
				pricing, ok := getEffectivePricing(0).ChatPricing[model]
				if !ok {
					t.Fatalf("missing pricing for %s", model)
				}
				wantCost := (20*5 + 100*8 + 823*30) * pricing.Rates / 1000000.0
				requireFloatEqual(t, "image cost", calculateChatCreditUsed(&usage, pricing), wantCost)
			})
		}
	}
}

func TestGPTImage26MissingUsageDoesNotEstimateLegacyTokens(t *testing.T) {
	loadTestPricing(t)
	for _, model := range []string{gptImage26SunburstModel, gptImage26FlareModel} {
		for _, requestModel := range []string{model, gptImage2Model} {
			t.Run(requestModel+"->"+model, func(t *testing.T) {
				requestBody := []byte(`{"model":"` + requestModel + `","prompt":"draw","quality":"high","size":"1024x1024"}`)
				req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(requestBody))
				req.Header.Set("Content-Type", "application/json")
				rw := newResponseWriter(httptest.NewRecorder(), true, nil)
				defer releaseResponseWriter(rw)
				rw.WriteHeader(http.StatusOK)
				usage, err := (&ProxyHandler{}).calculateUsage(rw, req, false, &models.User{}, requestBody, []byte(`{"data":[{"b64_json":"Zm9v"}],"usage":{}}`), "", requestModel, model, 1, 0, 0, 0)
				if err == nil {
					t.Fatal("missing upstream usage must be reported as an accounting error")
				}
				requireFloatEqual(t, "output tokens", usage.Completion, 0)
				requireFloatEqual(t, "returned images", usage.ImageN, 1)
			})
		}
	}
}

func TestGPTImage26GenerationParametersSurviveModelMapping(t *testing.T) {
	for _, model := range []string{gptImage26SunburstModel, gptImage26FlareModel} {
		for _, format := range []string{"png", "svg", "gif"} {
			t.Run(model+"/"+format, func(t *testing.T) {
				body := map[string]interface{}{
					"model": "image-alias", "prompt": "draw", "quality": "xhigh",
					"complexity": "medium", "size": "auto", "output_format": format,
				}
				if format == "gif" {
					body["frame_count"] = float64(9)
					body["frame_duration_ms"] = float64(200)
				}
				encoded, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(encoded))
				req.Header.Set("Content-Type", "application/json")
				user := &models.User{ModelMapper: models.ModelMapper{"image-alias": model}}
				forwarded, xModel, yModel, _, _, err := (&ProxyHandler{}).processBody(req, user, 1, &conf.OwnerConfig{})
				if err != nil {
					t.Fatal(err)
				}
				if xModel != "image-alias" || yModel != model {
					t.Fatalf("model mapping = %s -> %s", xModel, yModel)
				}
				var got map[string]interface{}
				if err := json.Unmarshal(forwarded, &got); err != nil {
					t.Fatal(err)
				}
				body["model"] = model
				if !reflect.DeepEqual(got, body) {
					t.Fatalf("forwarded parameters = %v, want %v", got, body)
				}
			})
		}
	}
}

func TestGPTImage26EditMarkupSurvivesModelMapping(t *testing.T) {
	for _, model := range []string{gptImage26SunburstModel, gptImage26FlareModel} {
		t.Run(model, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			fields := map[string]string{"model": "image-alias", "prompt": "recolor the circled vase", "complexity": "low", "quality": "high"}
			for name, value := range fields {
				if err := writer.WriteField(name, value); err != nil {
					t.Fatal(err)
				}
			}
			files := map[string]string{"image[]": "source\x00image", "markup": "transparent\x00overlay"}
			for name, content := range files {
				part, err := writer.CreateFormFile(name, "input.png")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := io.Copy(part, strings.NewReader(content)); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body.Bytes()))
			req.Header.Set("Content-Type", writer.FormDataContentType())
			user := &models.User{ModelMapper: models.ModelMapper{"image-alias": model}}
			forwarded, _, yModel, _, _, err := (&ProxyHandler{}).processBody(req, user, 1, &conf.OwnerConfig{})
			if err != nil {
				t.Fatal(err)
			}
			if yModel != model {
				t.Fatalf("routed model = %q, want %q", yModel, model)
			}
			form, err := parseMultipartForm(req, forwarded)
			if err != nil {
				t.Fatal(err)
			}
			defer form.RemoveAll()
			fields["model"] = model
			for name, want := range fields {
				if got := form.Value[name]; len(got) != 1 || got[0] != want {
					t.Fatalf("forwarded %s = %v, want %q", name, got, want)
				}
			}
			for name, want := range files {
				if len(form.File[name]) != 1 {
					t.Fatalf("forwarded file %s missing or duplicated", name)
				}
				file, err := form.File[name][0].Open()
				if err != nil {
					t.Fatal(err)
				}
				got, err := io.ReadAll(file)
				file.Close()
				if err != nil || string(got) != want {
					t.Fatalf("forwarded file %s = %q, error %v", name, got, err)
				}
			}
		})
	}
}
