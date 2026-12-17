package handler

import "strings"

const (
	gptImage2Model          = "gpt-image-2"
	gptImage26SunburstModel = "gpt-image-2.6-sunburst"
	gptImage26FlareModel    = "gpt-image-2.6-flare"
)

// isGPTImageModel reports whether model is one of the image models accepted by
// the native Images API relay. GPT Image 2 snapshots remain compatible with
// the GPT Image 2 pricing entry; Sunburst and Flare model IDs are exact because
// the upstream does not define a bare gpt-image-2.6 model.
func isGPTImageModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	return model == gptImage2Model ||
		model == gptImage26SunburstModel ||
		model == gptImage26FlareModel ||
		validGPTImage2Snapshot(model)
}

func validGPTImage2Snapshot(model string) bool {
	snapshot, ok := strings.CutPrefix(model, gptImage2Model+"-")
	if !ok || snapshot == "" {
		return false
	}
	for index, char := range snapshot {
		if !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-' || char == '_' || char == '.') {
			return false
		}
		if index == 0 && !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9') {
			return false
		}
	}
	last := snapshot[len(snapshot)-1]
	return (last >= 'a' && last <= 'z') || (last >= '0' && last <= '9')
}

func imagePricingModel(model string) string {
	model = strings.ToLower(strings.TrimSpace(model))
	if validGPTImage2Snapshot(model) {
		return gptImage2Model
	}
	return model
}

// imageModelHasTokenFallback keeps the legacy estimator scoped to GPT Image 2.
// GPT Image 2.6 consumes a model- and quality-dependent number of image
// tokens, so its billable usage must come from the upstream response.
func imageModelHasTokenFallback(model string) bool {
	return imagePricingModel(model) == gptImage2Model
}
