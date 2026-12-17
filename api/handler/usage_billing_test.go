package handler

import (
	"bytes"
	"encoding/json"
	"math"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"xsi/models"
	"xsi/repo"
)

func TestTransformUsageDataClonesLineItemModelStats(t *testing.T) {
	input := map[string]*repo.UserStats{
		"2026-05-10": usageStatsForModel("gpt-5.5", 1, 1000, 100, 1, 5),
		"2026-05-11": usageStatsForModel("gpt-5.5", 1, 2000, 200, 2, 10),
	}

	got := transformUsageData(input)

	wantCachedByDate := map[string]float64{
		"2026-05-10": 5,
		"2026-05-11": 10,
	}
	for _, day := range got.DailyCosts {
		if len(day.LineItems) != 1 {
			t.Fatalf("expected one line item for %s, got %d", day.Date, len(day.LineItems))
		}
		if gotCached := day.LineItems[0].Usage.PromptDetails["cached_tokens"]; gotCached != wantCachedByDate[day.Date] {
			t.Fatalf("line item cached_tokens for %s = %v, want %v", day.Date, gotCached, wantCachedByDate[day.Date])
		}
	}

	summary := got.UsageSummary["gpt-5.5"]
	if summary == nil {
		t.Fatal("missing gpt-5.5 usage summary")
	}
	if gotCached := summary.PromptDetails["cached_tokens"]; gotCached != 15 {
		t.Fatalf("summary cached_tokens = %v, want 15", gotCached)
	}
}

func TestTransformUsageDataSharesEachLevelOfItsTotal(t *testing.T) {
	got := transformUsageData(map[string]*repo.UserStats{
		"2026-05-10": {ModelUsage: map[string]*repo.ModelStats{
			"model-a": {Requests: 1, CreditUsed: 1},
			"model-b": {Requests: 3, CreditUsed: 1},
			"model-c": {Requests: 0, CreditUsed: 2},
		}},
		"2026-05-11": {ModelUsage: map[string]*repo.ModelStats{
			"model-a": {Requests: 2, CreditUsed: 6},
			"model-b": {Requests: 14, CreditUsed: 2},
		}},
	})

	share := func(requests, cost float64) UsageAnalysis {
		return UsageAnalysis{RequestPercentage: requests, CostPercentage: cost}
	}
	// A line item is a share of its own day; days and models are shares of the range.
	wantItems := map[string]map[string]UsageAnalysis{
		"2026-05-10": {"model-a": share(25, 25), "model-b": share(75, 25), "model-c": share(0, 50)},
		"2026-05-11": {"model-a": share(12.5, 75), "model-b": share(87.5, 25)},
	}
	wantDays := map[string]UsageAnalysis{"2026-05-10": share(20, 33.33), "2026-05-11": share(80, 66.67)}
	wantModels := map[string]UsageAnalysis{"model-a": share(15, 58.33), "model-b": share(85, 25), "model-c": share(0, 16.67)}

	if len(got.DailyCosts) != len(wantDays) || len(got.UsageSummary) != len(wantModels) {
		t.Fatalf("bill has %d days and %d models, want %d and %d", len(got.DailyCosts), len(got.UsageSummary), len(wantDays), len(wantModels))
	}
	for _, day := range got.DailyCosts {
		if day.UsageAnalysis != wantDays[day.Date] {
			t.Errorf("%s shares = %+v, want %+v", day.Date, day.UsageAnalysis, wantDays[day.Date])
		}
		if len(day.LineItems) != len(wantItems[day.Date]) {
			t.Errorf("%s has %d line items, want %d", day.Date, len(day.LineItems), len(wantItems[day.Date]))
		}
		for _, item := range day.LineItems {
			if want := wantItems[day.Date][item.Name]; item.Usage.UsageAnalysis != want {
				t.Errorf("%s %s shares = %+v, want %+v", day.Date, item.Name, item.Usage.UsageAnalysis, want)
			}
		}
	}
	for name, model := range got.UsageSummary {
		if model.UsageAnalysis != wantModels[name] {
			t.Errorf("%s shares = %+v, want %+v", name, model.UsageAnalysis, wantModels[name])
		}
	}
}

func TestTransformUsageDataEncodesBillWithoutCountedRequests(t *testing.T) {
	// Free requests are left out of a bill, so cost that arrived without a
	// counted request leaves no request total to take a share of.
	got := transformUsageData(map[string]*repo.UserStats{
		"2026-05-10": {ModelUsage: map[string]*repo.ModelStats{
			"model-free": {Requests: 5},
			"model-a":    {CreditUsed: 2},
		}},
	})

	if _, err := json.Marshal(got); err != nil {
		t.Fatalf("bill cannot be encoded: %v", err)
	}
	want := UsageAnalysis{RequestPercentage: 0, CostPercentage: 100}
	if len(got.DailyCosts) != 1 || len(got.DailyCosts[0].LineItems) != 1 || got.UsageSummary["model-a"] == nil {
		t.Fatalf("bill = %+v, want one day with model-a only", got)
	}
	day := got.DailyCosts[0]
	if day.UsageAnalysis != want || day.LineItems[0].Usage.UsageAnalysis != want || got.UsageSummary["model-a"].UsageAnalysis != want {
		t.Fatalf("shares = day %+v, line item %+v, summary %+v; want %+v each",
			day.UsageAnalysis, day.LineItems[0].Usage.UsageAnalysis, got.UsageSummary["model-a"].UsageAnalysis, want)
	}
}

func TestResponsesImageGenerationWithoutUsageDoesNotFallbackToBodyBytes(t *testing.T) {
	loadTestPricing(t)

	requestBody := []byte(`{"model":"gpt-5.5","input":"Generate a small product icon.","tools":[{"type":"image_generation","model":"gpt-image-2","size":"1024x1024"}]}`)
	responseBody := map[string]interface{}{
		"id":    "resp_test",
		"model": "gpt-5.5",
		"output": []interface{}{
			map[string]interface{}{
				"type":   "image_generation_call",
				"result": strings.Repeat("a", 20000),
			},
		},
	}
	usage := Usage{
		YModel:            "gpt-5.5",
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	got, err := handleSingleJSONResponse(responseBody, requestBody, &usage)
	if err != nil {
		t.Fatalf("handleSingleJSONResponse returned error: %v", err)
	}
	if got.YModel != "gpt-5.5" {
		t.Fatalf("billing model = %q, want gpt-5.5", got.YModel)
	}
	if got.ImageN != 1 || got.CompletionDetails["image_count"] != 1 {
		t.Fatalf("image generation count = ImageN:%v image_count:%v, want 1", got.ImageN, got.CompletionDetails["image_count"])
	}
	if got.Prompt <= 0 || got.Prompt >= float64(len(requestBody)) {
		t.Fatalf("prompt fallback = %v, want text-token estimate below request bytes %d", got.Prompt, len(requestBody))
	}
	if got.Completion != 0 {
		t.Fatalf("completion fallback = %v, want 0 without usage tokens", got.Completion)
	}
}

func TestStreamResponsesImageGenerationWithoutUsageDoesNotFallbackToBodyBytes(t *testing.T) {
	requestBody := []byte(`{"model":"gpt-5.5","input":"Generate a small product icon.","tools":[{"type":"image_generation","model":"gpt-image-2","size":"1024x1024"}],"stream":true}`)
	tracker := newSSEUsageTracker()
	tracker.WriteChunk([]byte(`data: {"type":"response.completed","response":{"id":"resp_test","model":"gpt-5.5","output":[{"type":"image_generation_call","result":"` + strings.Repeat("a", 20000) + `"}]}}` + "\n\n"))

	usage := Usage{
		YModel:            "gpt-5.5",
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}
	rw := &responseWriter{
		header:        http.Header{},
		streamTracker: tracker,
	}

	got, err := calculateChatUsage(rw, true, requestBody, nil, &usage)
	if err != nil {
		t.Fatalf("calculateChatUsage returned error: %v", err)
	}
	if got.YModel != "gpt-5.5" {
		t.Fatalf("billing model = %q, want gpt-5.5", got.YModel)
	}
	if got.ImageN != 1 || got.CompletionDetails["image_count"] != 1 {
		t.Fatalf("image generation count = ImageN:%v image_count:%v, want 1", got.ImageN, got.CompletionDetails["image_count"])
	}
	if got.Prompt <= 0 || got.Prompt >= float64(len(requestBody))/2 {
		t.Fatalf("prompt fallback = %v, want text-token estimate below stream body fallback %.0f", got.Prompt, float64(len(requestBody))/2)
	}
	if got.Completion != 0 {
		t.Fatalf("completion fallback = %v, want 0 without usage tokens", got.Completion)
	}
}

func TestResponsesImageGenerationWithMainUsageKeepsMainModel(t *testing.T) {
	requestBody := []byte(`{"model":"gpt-5.5","input":"Generate one tiny simple blue square icon. No text.","tools":[{"type":"image_generation","model":"gpt-image-2","quality":"low","size":"1024x1024"}]}`)
	responseBody := map[string]interface{}{
		"id":    "resp_test",
		"model": "gpt-5.5",
		"usage": map[string]interface{}{
			"input_tokens":  3088.0,
			"output_tokens": 53.0,
			"total_tokens":  3141.0,
			"input_tokens_details": map[string]interface{}{
				"cached_tokens": 0.0,
			},
			"output_tokens_details": map[string]interface{}{
				"reasoning_tokens": 0.0,
			},
		},
		"output": []interface{}{
			map[string]interface{}{
				"type":    "image_generation_call",
				"quality": "medium",
				"size":    "1024x1024",
				"result":  "Zm9v",
			},
		},
	}
	usage := Usage{
		XModel:             "gpt-5.5",
		YModel:             "gpt-5.5",
		CachedDetails:      map[string]float64{},
		PromptDetails:      map[string]float64{},
		CompletionDetails:  map[string]float64{},
		User:               &models.User{ID: 7, Rates: 1, Factor: 1},
		TrackBusinessQuota: true,
	}

	got, err := handleSingleJSONResponse(responseBody, requestBody, &usage)
	if err != nil {
		t.Fatalf("handleSingleJSONResponse returned error: %v", err)
	}
	if got.YModel != "gpt-5.5" {
		t.Fatalf("main billing model = %q, want gpt-5.5", got.YModel)
	}
	if got.Prompt != 3088 || got.Completion != 53 {
		t.Fatalf("main usage = prompt:%v completion:%v, want 3088/53", got.Prompt, got.Completion)
	}
	if got.ImageN != 1 || got.CompletionDetails["image_count"] != 1 {
		t.Fatalf("image generation count = ImageN:%v image_count:%v, want 1", got.ImageN, got.CompletionDetails["image_count"])
	}
	wantToolTokens := estimateGPTImage2OutputTokens("medium", "1024x1024")
	requireFloatEqual(t, "image_generation_output_tokens", got.CompletionDetails["image_generation_output_tokens"], wantToolTokens)
	imagePricing := getEffectivePricing(0).ChatPricing["gpt-image-2"]
	wantImageCost := wantToolTokens * imagePricing.OutputImage * imagePricing.Rates / 1000000
	if math.Abs(got.ImageCost-wantImageCost) > 1e-9 {
		t.Fatalf("image generation cost = %.8f, want %.8f", got.ImageCost, wantImageCost)
	}
	mainPricing := ChatModel{InputText: 5, OutputText: 30, Rates: 1}
	wantMainCost := (3088*5 + 53*30) / 1000000.0
	if gotCost := calculateChatCreditUsed(&got, mainPricing); math.Abs(gotCost-(wantMainCost+wantImageCost)) > 1e-9 {
		t.Fatalf("chat cost with image generation = %.8f, want %.8f", gotCost, wantMainCost+wantImageCost)
	}
}

func TestResponsesImageGenerationGPTImage26UsesSelectedModelPricing(t *testing.T) {
	loadTestPricing(t)

	usage := &Usage{
		CompletionDetails: map[string]float64{
			"image_count":                    1,
			"image_generation_output_tokens": 196,
		},
		User: &models.User{Rates: 1, Factor: 1},
	}
	spec := imageGenerationToolSpec{
		model: gptImage26FlareModel,
	}
	applyImageGenerationToolBilling(usage, spec)

	pricing, ok := getEffectivePricing(0).ChatPricing[gptImage26FlareModel]
	if !ok {
		t.Fatalf("missing pricing for %s", gptImage26FlareModel)
	}
	want := 196 * pricing.OutputImage * pricing.Rates / 1000000
	if math.Abs(usage.ImageCost-want) > 1e-9 {
		t.Fatalf("GPT Image 2.6 image cost = %.8f, want %.8f", usage.ImageCost, want)
	}
}

func TestRequestBodyLengthFallbackDividesBytesByTen(t *testing.T) {
	if got := estimateRequestBodyFallbackTokens([]byte(strings.Repeat("x", 123))); got != 12 {
		t.Fatalf("request body fallback tokens = %v, want 12", got)
	}
	if got := estimateRequestBodyFallbackTokens([]byte("x")); got != 1 {
		t.Fatalf("small request body fallback tokens = %v, want 1", got)
	}
	if got := estimateRequestBodyFallbackTokens(nil); got != 0 {
		t.Fatalf("empty request body fallback tokens = %v, want 0", got)
	}
}

func TestDirectImageEditReplacesMainModelUsageWithImageFallback(t *testing.T) {
	const prompt = "Turn this into a tiny simple blue square app icon. No text."
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("model", "gpt-image-2"); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("prompt", prompt); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("quality", "low"); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("size", "1024x1024"); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("image", "input.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("fake-png")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	usage := &Usage{
		YModel:     "gpt-image-2",
		Prompt:     3100,
		Completion: 60,
		PromptDetails: map[string]float64{
			"cached_tokens": 0,
		},
		CompletionDetails: map[string]float64{
			"reasoning_tokens": 0,
		},
		CachedDetails: map[string]float64{},
	}

	if !applyDirectImageAPIUsageFallback(req, body.Bytes(), usage) {
		t.Fatal("expected direct image API fallback to apply")
	}
	wantPrompt := math.Ceil(float64(len(prompt)) / 4)
	if usage.Prompt != wantPrompt {
		t.Fatalf("prompt tokens = %v, want %v", usage.Prompt, wantPrompt)
	}
	if usage.Completion != 196 {
		t.Fatalf("output image tokens = %v, want 196", usage.Completion)
	}
	if usage.PromptDetails["text_tokens"] != wantPrompt || usage.PromptDetails["image_tokens"] != 0 {
		t.Fatalf("prompt details = %v, want text:%v image:0", usage.PromptDetails, wantPrompt)
	}
	if usage.CompletionDetails["image_tokens"] != 196 {
		t.Fatalf("completion details = %v, want image_tokens:196", usage.CompletionDetails)
	}
	if usage.ImageN != 1 {
		t.Fatalf("image count = %v, want 1", usage.ImageN)
	}
}

func TestDirectImageGenerationKeepsOfficialImageUsageDetails(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2","prompt":"draw","quality":"low","size":"1024x1024"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	usage := &Usage{
		YModel:     "gpt-image-2",
		Prompt:     13,
		Completion: 196,
		PromptDetails: map[string]float64{
			"image_tokens": 0,
			"text_tokens":  13,
		},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
	}

	if applyDirectImageAPIUsageFallback(req, []byte(`{"model":"gpt-image-2","prompt":"draw","quality":"low","size":"1024x1024"}`), usage) {
		t.Fatal("did not expect fallback when official image token details exist")
	}
	if usage.Prompt != 13 || usage.Completion != 196 {
		t.Fatalf("usage = prompt:%v completion:%v, want 13/196", usage.Prompt, usage.Completion)
	}
	if usage.ImageN != 1 {
		t.Fatalf("image count = %v, want 1", usage.ImageN)
	}
}

func TestDirectImageGenerationHighPortraitBillsPerGeneratedImageByTokens(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2","prompt":"","quality":"high","size":"1024x1536","n":2}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	usage := &Usage{
		YModel:            "gpt-image-2",
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
		User:              &models.User{Rates: 1, Factor: 1},
	}

	if !applyDirectImageAPIUsageFallback(req, []byte(`{"model":"gpt-image-2","prompt":"","quality":"high","size":"1024x1536","n":2}`), usage) {
		t.Fatal("expected direct image API fallback to apply")
	}

	wantTokensPerImage := estimateGPTImage2OutputTokens("high", "1024x1536")
	requireFloatEqual(t, "image_count", usage.ImageN, 2)
	requireFloatEqual(t, "output_image_tokens", usage.CompletionDetails["image_tokens"], wantTokensPerImage*2)

	m := getEffectivePricing(0).ChatPricing["gpt-image-2"]
	wantCost := wantTokensPerImage * 2 * m.OutputImage * m.Rates / 1000000
	if gotCost := calculateChatCreditUsed(usage, m); math.Abs(gotCost-wantCost) > 1e-9 {
		t.Fatalf("high portrait image cost = %.8f, want %.8f", gotCost, wantCost)
	}
}

func usageStatsForModel(model string, requests int, prompt, completion, creditUsed, cachedTokens float64) *repo.UserStats {
	modelStats := &repo.ModelStats{
		Requests:          requests,
		Prompt:            prompt,
		Completion:        completion,
		CreditUsed:        creditUsed,
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{"cached_tokens": cachedTokens},
		CompletionDetails: map[string]float64{},
	}
	return &repo.UserStats{
		ModelStats: repo.ModelStats{
			Requests:          requests,
			Prompt:            prompt,
			Completion:        completion,
			CreditUsed:        creditUsed,
			CachedDetails:     map[string]float64{},
			PromptDetails:     map[string]float64{"cached_tokens": cachedTokens},
			CompletionDetails: map[string]float64{},
		},
		ModelUsage: map[string]*repo.ModelStats{
			model: modelStats,
		},
	}
}
