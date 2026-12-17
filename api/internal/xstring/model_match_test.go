package xstring

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
)

// testModelCatalog is a snapshot of the yai model catalog (2026-11-06).
var testModelCatalog = []string{
	"amazon/nova-lite", "amazon/nova-micro", "amazon/nova-premier", "amazon/nova-pro",
	"anthropic/claude-fable", "anthropic/claude-haiku", "anthropic/claude-opus",
	"anthropic/claude-sonnet", "chat-latest", "claude-fable-5-1", "claude-haiku-5-5",
	"claude-opus-5-5", "claude-sonnet-5", "claude-sonnet-5-5", "codestral-latest",
	"codex-auto-review", "deepseek-flash", "doubao-embedding-large-text", "doubao-embedding-text",
	"doubao-embedding-vision", "doubao-seed-evolving", "doubao-seed-translation",
	"doubao-seedream-4-5", "gemini-3.8-flash", "glm-5.3", "glm-5.3-flash", "google/gemini-3.8-flash",
	"gpt-5.4-mini", "gpt-5.5", "gpt-5.6-luna", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-6-astra",
	"gpt-6-luna", "gpt-6-sol", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-audio", "gpt-audio-mini",
	"gpt-daybreak-blue-latest", "gpt-image-2", "gpt-image-2.6-flare", "gpt-image-2.6-sunburst",
	"gpt-live-1", "gpt-live-1-codex", "gpt-realtime-1.5", "gpt-realtime-mini", "grok-4.5", "grok-4.6",
	"grok-4.7", "grok-imagine-image-quality", "grok-imagine-video", "grok-imagine-video-1.5",
	"gte-rerank-v2", "jamba-large", "jamba-mini", "kimi-for-coding", "kimi-k3",
	"magistral-medium-latest", "magistral-small-latest", "mistral-large-latest",
	"mistral-medium-latest", "mistral-ocr-latest", "mistral-small-latest", "nova-lite", "nova-micro",
	"nova-premier", "nova-pro", "omni-moderation-latest", "palmyra-x4", "palmyra-x5",
	"pixtral-large-latest", "qwen-audio-asr", "qwen-audio-turbo", "qwen-flash", "qwen-image-plus",
	"qwen-mt-plus", "qwen-mt-turbo", "qwen-omni-turbo", "qwen-vl-ocr", "qwen3-rerank",
	"qwen3-vl-rerank", "qwen3.5-flash", "qwen3.5-omni-plus", "qwen3.5-omni-plus-realtime",
	"rerank-v3.5", "sonar", "sonar-deep-research", "sonar-pro", "sonar-reasoning",
	"sonar-reasoning-pro", "text-embedding-3-large", "text-embedding-3-small", "text-embedding-v3",
	"text-embedding-v4", "text-moderation-latest", "text-moderation-stable", "z-image-turbo",
}

func TestModelMatcherMatch(t *testing.T) {
	m := NewModelMatcher(testModelCatalog)
	tests := []struct {
		input string
		want  string // "" means no match
	}{
		// Variant words the caller wrote are kept; the version moves to the nearest one.
		{"gpt-image-2.5-flare", "gpt-image-2.6-flare"},
		{"gpt-image-2.5-sunburst", "gpt-image-2.6-sunburst"},
		{"gpt-image-2-flare", "gpt-image-2.6-flare"},
		{"gpt-image-flare", "gpt-image-2.6-flare"},
		{"gpt-6-terra", "gpt-6.1-terra"},
		{"gpt-6.1-luna", "gpt-6-luna"},
		{"gpt-5.5-mini", "gpt-5.4-mini"},
		{"gpt-4o-mini-2024-07-18", "gpt-5.4-mini"},

		// No variant is invented while the same major has a plain model.
		{"gpt-5.4", "gpt-5.5"},
		{"gpt-5.6", "gpt-5.5"},
		{"gpt-image-2.6", "gpt-image-2"},
		{"gpt-image-3", "gpt-image-2"},
		{"gpt-6", "gpt-6-astra"},

		// Versions: exact, newest under a prefix, nearest in the major, nearest major.
		{"gpt-6.1", "gpt-6.1-sol"},
		{"grok-4", "grok-4.7"},
		{"grok-4.8", "grok-4.7"},
		{"grok-5", "grok-4.7"},
		{"gpt-7-sol", "gpt-6.1-sol"},
		{"claude-opus-5", "claude-opus-5-5"},
		{"claude-sonnet-4-5", "claude-sonnet-5-5"},
		{"claude-3-5-sonnet-20241022", "claude-sonnet-5-5"},
		{"doubao-seedream-4-0", "doubao-seedream-4-5"},
		{"kimi-k3.1", "kimi-k3"},
		{"qwen3.6-flash", "qwen3.5-flash"},
		{"glm-5.4", "glm-5.3"},

		// Snapshots and case are normalized; effort suffixes and context markers
		// are ordinary words.
		{"gpt-image-2.6-flare-preview", "gpt-image-2.6-flare"},
		{"GPT-Image-2.6-Flare", "gpt-image-2.6-flare"},
		{"claude-sonnet-5-5-20261001", "claude-sonnet-5-5"},
		{"gemini-2.5-flash-preview-05-20", "gemini-3.8-flash"},
		{"mistral-large-2411", "mistral-large-latest"},
		{"gpt-5.5-xhigh", "gpt-5.5"},
		{"gpt-3.5-turbo-16k", "gpt-5.5"},
		{"gemini-3.8-flash-lite", "gemini-3.8-flash"},

		// Namespaces: vendor/model and Bedrock-style vendor.model.
		{"openai/gpt-image-2.5-flare", "gpt-image-2.6-flare"},
		{"us.anthropic.claude-sonnet-5-5-20261001-v1:0", "claude-sonnet-5-5"},
		{"us-east-1.anthropic.claude-sonnet-4-5-20250929-v1:0", "claude-sonnet-5-5"},
		{"amazon/nova-pro-v2", "amazon/nova-pro"},
		{"claude-opus", "claude-opus-5-5"},

		// Digits glued to the head, and a head glued to a modality word.
		{"gpt4o", "gpt-5.5"},
		{"gpt4o-mini", "gpt-5.4-mini"},
		{"gptaudio-mini", "gpt-audio-mini"},
		{"gptimage-2.5-flare", "gpt-image-2.6-flare"},
		{"gptrealtime-1.5", "gpt-realtime-1.5"},
		{"qwenreranker-chat", "qwen3-rerank"},

		// Within the family and modality, a missing variant is replaced.
		{"gemini-3.8-pro", "gemini-3.8-flash"},
		{"deepseek-chat", "deepseek-flash"},
		{"qwen3-max", "qwen3.5-flash"},

		// Modality words must agree.
		{"gpt-4o-realtime-preview", "gpt-realtime-1.5"},
		{"gpt-4o-audio-preview", "gpt-audio"},
		{"gpt-4o-2024-08-06", "gpt-5.5"},
		{"grok-4-fast-reasoning", "grok-4.7"},
		{"grok-imagine-video-2", "grok-imagine-video-1.5"},
		{"omni-moderation-2024-09-26", "omni-moderation-latest"},
		{"qwen3-reranker-8b", "qwen3-rerank"},
		{"Qwen/Qwen3-Reranker-8B", "qwen3-rerank"},
		{"text-embedding-3", "text-embedding-3-large"},
		{"gpt-4o-mini-tts", ""},
		{"gemini-2.0-flash-preview-image-generation", ""},
		{"doubao-seededit-3-0-i2i-250628", ""},
		{"zai-org/GLM-4-Voice", ""},

		// Other families are never borrowed.
		{"o4-mini", ""},
		{"minimax-2.5", ""},
		{"llama-3.1-70b-instruct", ""},
		{"TheBloke/Llama-2-7B-GPTQ", ""},
		{"TheBloke/Llama-2-7B-Chat-GPTQ", ""},
		{"Alibaba-NLP/gte-Qwen2-7B-instruct", ""},
		{"intfloat/e5-mistral-7b-instruct", ""},
		{"THUDM/chatglm3-6b", ""},
		{"qwen3-embedding-chat", ""},
		{"audio-gpt-5.5", ""},

		// Dash-joined deployment names and glued legacy aliases need an explicit
		// MODEL_MAPPER entry.
		{"azure-gpt-5.5", ""},
		{"chatgpt-4o-latest", ""},

		{strings.Repeat("z-", 127) + "z", ""},
		{"gpt-5.5-" + strings.Repeat("x", 248), "gpt-5.5"}, // 256 bytes, the longest input matched
		{"gpt-5.5-" + strings.Repeat("x", 249), ""},
	}
	for _, tc := range tests {
		got, ok := m.Match(tc.input)
		if again, againOK := m.Match(tc.input); again != got || againOK != ok {
			t.Errorf("Match(%q) = %q, %v from the cache, want %q, %v", tc.input, again, againOK, got, ok)
		}
		if tc.want == "" {
			if ok {
				t.Errorf("Match(%q) = %q, want no match", tc.input, got)
			}
			continue
		}
		if !ok || got != tc.want {
			t.Errorf("Match(%q) = %q, %v, want %q", tc.input, got, ok, tc.want)
		}
	}
}

// TestModelMatcherRules covers rules the yai catalog does not exercise.
func TestModelMatcherRules(t *testing.T) {
	tests := []struct {
		catalog     []string
		input, want string // want "" means no match
	}{
		{[]string{"embed-english-v3.0", "embed-multilingual-v3.0"}, "cohere.embed-english-v3", "embed-english-v3.0"},
		{[]string{"embed-english-v3.0", "qwen3.5-flash"}, "qwen3-embeddings", ""},
		{[]string{"qwen3.5-flash"}, "Alibaba-NLP/gte-Qwen2-7B-instruct", ""},
		{[]string{"gpt-5.5"}, "gptaudio-mini", ""},
		{[]string{"gptaudio-custom", "gpt-audio"}, "gptaudio-custom-v2", "gptaudio-custom"},
		{[]string{"gpt-3.5-turbo", "gpt-3.5-turbo-16k"}, "gpt-3.5-turbo-16k-0613", "gpt-3.5-turbo-16k"},
		{[]string{"claude-sonnet", "claude-sonnet-4-5", "claude-sonnet-4-6"}, "claude-sonnet[1m]", "claude-sonnet"},
		{[]string{"acme-2.1.1", "acme-2.1.9"}, "acme-2.1.8", "acme-2.1.9"},
		{[]string{"gemma-3", "gemma-3n"}, "gemma3n-it", "gemma-3n"},
		{[]string{"zeta-2", "ZETA-2"}, "Zeta-2", "ZETA-2"},
		{[]string{"ZETA-2", "zeta-2"}, "zeta-2.1", "ZETA-2"},
	}
	for _, tc := range tests {
		got, ok := NewModelMatcher(tc.catalog).Match(tc.input)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("catalog %v: Match(%q) = %q, %v, want %q", tc.catalog, tc.input, got, ok, tc.want)
		}
	}
}

func TestModelMatcherIgnoresCatalogOrder(t *testing.T) {
	inputs := []string{"gpt-6", "grok-4.8", "text-embedding-ada-002", "claude-instant-1.2", "gpt-5.3-codex", "qwen-max", "nova-2-lite"}
	want := NewModelMatcher(testModelCatalog)
	r := rand.New(rand.NewPCG(1, 2))
	for range 20 {
		catalog := slices.Clone(testModelCatalog)
		r.Shuffle(len(catalog), func(i, j int) { catalog[i], catalog[j] = catalog[j], catalog[i] })
		m := NewModelMatcher(catalog)
		for _, input := range inputs {
			a, aok := want.Match(input)
			b, bok := m.Match(input)
			if a != b || aok != bok {
				t.Fatalf("Match(%q) depends on catalog order: %q vs %q", input, a, b)
			}
		}
	}
}

func TestModelMatcherCacheStaysBounded(t *testing.T) {
	m := NewModelMatcher(testModelCatalog)
	var wg sync.WaitGroup
	for g := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 300 {
				m.Match(fmt.Sprintf("grok-4.%d-%d", g, i))
			}
		}()
	}
	wg.Wait()

	entries := 0
	m.cache.Load().entries.Range(func(_, _ any) bool {
		entries++
		return true
	})
	if entries > modelMatchCacheLimit {
		t.Fatalf("cache holds %d entries, want at most %d", entries, modelMatchCacheLimit)
	}
	if got, ok := m.Match("gpt-image-2.5-flare"); !ok || got != "gpt-image-2.6-flare" {
		t.Fatalf("Match after cache rotation = %q, %v", got, ok)
	}
}
