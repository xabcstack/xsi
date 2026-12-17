package models

import "testing"

func TestConfigMapProviderTypeIsCanonicalAcrossConsumers(t *testing.T) {
	t.Parallel()

	if got := (ConfigMap{"provider_type": "  CoDeX "}).ProviderType(); got != "codex" {
		t.Fatalf("ProviderType() = %q, want codex", got)
	}
	if got := (ConfigMap{"provider_type": " AZURE "}).IsAzure(); !got {
		t.Fatal("IsAzure() = false for normalized provider type")
	}
	if got := (ConfigMap{"provider_type": " Vertex "}).IsVertex(); !got {
		t.Fatal("IsVertex() = false for normalized provider type")
	}
}
