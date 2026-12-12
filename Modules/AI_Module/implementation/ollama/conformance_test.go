package ollama

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"pride-ai-module/implementation/conformance"
	"pride-ai-module/provider"
)

func TestGenerationV1ProviderConformance(t *testing.T) {
	conformance.RunTextGenerate(t, "ollama", "conformance-model", func(t *testing.T) provider.Provider {
		t.Helper()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/api/generate" {
				t.Errorf("request = %s %s, want POST /api/generate", r.Method, r.URL.Path)
			}
			_, _ = w.Write([]byte(`{"response":"Hello from Ollama","done":true}`))
		}))
		t.Cleanup(server.Close)
		return providerForServer(t, server, "conformance-model")
	})
}
