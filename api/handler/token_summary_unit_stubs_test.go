//go:build token_summary_unit

package handler

type Usage struct {
	Prompt            float64
	Completion        float64
	Reasoning         float64
	CachedDetails     map[string]float64
	PromptDetails     map[string]float64
	CompletionDetails map[string]float64
}

type TokenSummary struct {
	InputTotal      float64
	InputUncached   float64
	CacheRead       float64
	CacheWrite      float64
	CacheRelated    float64
	OutputTotal     float64
	ReasoningOutput float64
	ProcessedTotal  float64
}

type ChatContextPricing struct {
	InputThreshold float64
	CacheWrite     float64
	CachedText     float64
	CachedAudio    float64
	CachedImage    float64
	InputText      float64
	InputAudio     float64
	InputImage     float64
	ReasonText     float64
	OutputText     float64
	OutputAudio    float64
	OutputImage    float64
	Call           float64
	Find           float64
	Page           float64
	Query          float64
	Rates          float64
}

type ChatModel struct {
	CacheWrite   float64
	CachedText   float64
	CachedAudio  float64
	CachedImage  float64
	InputText    float64
	InputAudio   float64
	InputImage   float64
	ReasonText   float64
	OutputText   float64
	OutputAudio  float64
	OutputImage  float64
	SizeHigh     float64
	SizeMedium   float64
	SizeLow      float64
	Call         float64
	Find         float64
	Page         float64
	Query        float64
	Rates        float64
	ContextTiers []ChatContextPricing
}
