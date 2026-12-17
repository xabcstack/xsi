package pkg

import (
	"fmt"
	"strings"
	"testing"
)

func benchmarkOldFindModel(m *ModelMapper, model string) (string, bool) {
	var bestMatch string
	var bestMatchLength int
	var found bool

	for key, value := range m.Mapping {
		if key != "*" && strings.Contains(key, "*") && m.matchWildcard(key, model) {
			if len(key) > bestMatchLength {
				bestMatch = value
				bestMatchLength = len(key)
				found = true
			}
		}
	}

	return bestMatch, found
}

func buildLargeBenchmarkMapping() map[string]string {
	mapping := map[string]string{
		"gpt-*":                "gpt-default",
		"gpt-5*":               "gpt-5-family",
		"gpt-5.3*":             "gpt-5.3-family",
		"gpt-5.3-*":            "gpt-5.3-generic",
		"gpt-5.3-codex*":       "gpt-5.3-codex",
		"gpt-*-codex*":         "gpt-codex-family",
		"gpt-*-spark*":         "gpt-5.3-codex-spark",
		"gpt-5.*-codex*":       "gpt-5-codex-family",
		"gpt-5.*-spark*":       "gpt-5-spark-family",
		"gpt-*-codex-spark*":   "gpt-codex-spark-family",
		"gpt-5.3-*-spark*":     "gpt-5.3-spark-family",
		"gpt-5.3-codex-spark*": "gpt-5.3-codex-spark",
	}

	for i := 0; i < 256; i++ {
		mapping[fmt.Sprintf("other-%03d-*", i)] = fmt.Sprintf("deployment-%03d", i)
	}

	return mapping
}

func BenchmarkFindModelWeightedUserCase(b *testing.B) {
	mapper := NewModelMapper(map[string]string{
		"*":              "gpt-5.4",
		"gpt-*-spark*":   "gpt-5.3-codex-spark",
		"gpt-5.3-codex*": "gpt-5.3-codex",
		"gpt-5.4":        "gpt-5.4",
	})
	model := "gpt-5.3-codex-spark"

	_, _ = mapper.findModel(model)
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		_, _ = mapper.findModel(model)
	}
}

func BenchmarkFindModelLegacyUserCase(b *testing.B) {
	mapper := NewModelMapper(map[string]string{
		"*":              "gpt-5.4",
		"gpt-*-spark*":   "gpt-5.3-codex-spark",
		"gpt-5.3-codex*": "gpt-5.3-codex",
		"gpt-5.4":        "gpt-5.4",
	})
	model := "gpt-5.3-codex-spark"

	_, _ = benchmarkOldFindModel(mapper, model)
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		_, _ = benchmarkOldFindModel(mapper, model)
	}
}

func BenchmarkFindModelWeightedLargeMapper(b *testing.B) {
	mapper := NewModelMapper(buildLargeBenchmarkMapping())
	model := "gpt-5.3-codex-spark"

	_, _ = mapper.findModel(model)
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		_, _ = mapper.findModel(model)
	}
}

func BenchmarkFindModelLegacyLargeMapper(b *testing.B) {
	mapper := NewModelMapper(buildLargeBenchmarkMapping())
	model := "gpt-5.3-codex-spark"

	_, _ = benchmarkOldFindModel(mapper, model)
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		_, _ = benchmarkOldFindModel(mapper, model)
	}
}
