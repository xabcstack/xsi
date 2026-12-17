package pkg

import (
	"fmt"
	"sync"
	"testing"
)

func TestModelMapperPrefersHigherWeightedWildcard(t *testing.T) {
	mapper := NewModelMapper(map[string]string{
		"gpt-*-spark*":   "gpt-5.3-codex-spark",
		"gpt-5.3-codex*": "gpt-5.3-codex",
		"gpt-5.4":        "gpt-5.4",
	})

	got, ok := mapper.GetModel("gpt-5.3-codex-spark")
	if !ok {
		t.Fatal("expected wildcard mapping to match")
	}
	if got != "gpt-5.3-codex-spark" {
		t.Fatalf("expected spark mapping, got %q", got)
	}
}

// Requests share a mapper, and a wildcard hit writes into the map the others
// are reading. Run with -race to see an unlocked read.
func TestModelMapperServesConcurrentRequests(t *testing.T) {
	mapper := NewModelMapper(map[string]string{"gpt-*": "deployment"})

	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				model := fmt.Sprintf("gpt-%d-%d", worker, i)
				if got, ok := mapper.GetModel(model); !ok || got != "deployment" {
					t.Errorf("GetModel(%q) = %q, %t", model, got, ok)
					return
				}
			}
		}(worker)
	}
	wg.Wait()
}
