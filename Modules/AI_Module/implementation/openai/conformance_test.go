package openai

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"pride-ai-module/implementation/conformance"
	"pride-ai-module/provider"
)

func TestGenerationV1ProviderConformance(t *testing.T) {
	conformance.RunTextGenerate(t, "openai", "gpt-conformance-model", func(t *testing.T) provider.Provider {
		t.Helper()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
				t.Errorf("request = %s %s, want POST /v1/responses", r.Method, r.URL.Path)
			}
			if r.Header.Get("Authorization") != "Bearer sk-test-secret" {
				t.Errorf("unexpected Authorization header")
			}
			_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"Hello from OpenAI"}]}]}`))
		}))
		t.Cleanup(server.Close)
		instance, err := newRealProvider(t.Context(), testExecutionContext(), server.URL, server.Client())
		if err != nil {
			t.Fatalf("newRealProvider: %v", err)
		}
		return instance
	})
}
