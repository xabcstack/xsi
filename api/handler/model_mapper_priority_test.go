package handler

import "testing"

func TestFindModelPrefersHigherWeightedWildcard(t *testing.T) {
	mapper := map[string]string{
		"*":              "gpt-5.4",
		"gpt-*-spark*":   "gpt-5.3-codex-spark",
		"gpt-5.3-codex*": "gpt-5.3-codex",
		"gpt-5.4":        "gpt-5.4",
	}

	got, ok := findModel(mapper, "gpt-5.3-codex-spark")
	if !ok {
		t.Fatal("expected weighted wildcard mapping to match")
	}
	if got != "gpt-5.3-codex-spark" {
		t.Fatalf("expected spark mapping, got %q", got)
	}
}
