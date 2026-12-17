package handler

import (
	"fmt"
	"math"
	"net/http"
	"strings"

	"xsi/pkg/gjson"
)

const (
	defaultVideoDurationSeconds = 6.0
	defaultVideoResolution      = "480p"
)

func calculateVideoUsage(requestBody []byte, usage *Usage, model VideoModel) (Usage, error) {
	if usage == nil || !gjson.ValidBytes(requestBody) {
		return Usage{}, fmt.Errorf("invalid video generation request")
	}

	duration := defaultVideoDurationSeconds
	if value := gjson.GetBytes(requestBody, "duration"); value.Exists() {
		if value.Type != gjson.Number {
			return *usage, fmt.Errorf("invalid video duration")
		}
		duration = value.Float()
	}
	if duration < 1 || duration > 15 || duration != math.Trunc(duration) || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return *usage, fmt.Errorf("invalid video duration")
	}

	resolution := defaultVideoResolution
	if value := gjson.GetBytes(requestBody, "resolution"); value.Exists() {
		if value.Type != gjson.String || strings.TrimSpace(value.Str) == "" {
			return *usage, fmt.Errorf("invalid video resolution")
		}
		resolution = strings.ToLower(strings.TrimSpace(value.Str))
	}

	inputImages := 0.0
	if image := gjson.GetBytes(requestBody, "image"); image.Exists() && image.Type != gjson.Null {
		inputImages++
	}
	if references := gjson.GetBytes(requestBody, "reference_images"); references.Exists() {
		if !references.IsArray() {
			return *usage, fmt.Errorf("invalid video reference_images")
		}
		inputImages += float64(references.Get("#").Int())
	}

	outputRate, configured := model.Resolutions[resolution]
	if !configured {
		// Keep an unknown successful resolution from becoming zero-priced while
		// configuration catches up; use the highest currently known output rate.
		for _, rate := range model.Resolutions {
			outputRate = max(outputRate, rate)
		}
	}
	usage.VideoCost = duration*outputRate + inputImages*model.InputImage
	if usage.VideoCost < 0 || math.IsNaN(usage.VideoCost) || math.IsInf(usage.VideoCost, 0) {
		return *usage, fmt.Errorf("invalid video cost")
	}
	usage.videoUsage = true
	if usage.PromptDetails == nil {
		usage.PromptDetails = make(map[string]float64)
	}
	if usage.CompletionDetails == nil {
		usage.CompletionDetails = make(map[string]float64)
	}
	usage.PromptDetails["duration_seconds"] = duration
	usage.PromptDetails["image_count"] = inputImages
	usage.CompletionDetails["video_seconds"] = duration
	if usage.StatusCode >= http.StatusOK && usage.StatusCode < http.StatusMultipleChoices {
		usage.BillableUsage = usage.StatusCode != http.StatusOK
	}
	return *usage, nil
}

func isSuccessfulVideoGeneration(statusCode int, r *http.Request) bool {
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices || r == nil {
		return false
	}
	data := requestContextData(r)
	return data != nil && isDirectVideoGenerationPath(data.OriginalPath)
}
