package gemini

import (
	"testing"

	"google.golang.org/genai"

	"pride-ai-module/implementation/conformance"
	"pride-ai-module/provider"
	aiv1 "pride-ai-module/proto"
)

func TestGenerationV1ProviderConformance(t *testing.T) {
	conformance.RunTextGenerate(t, "gemini", "conformance-model", func(t *testing.T) provider.Provider {
		t.Helper()
		return &RealProvider{
			client: &fakeContentGenerator{
				response: &genai.GenerateContentResponse{
					Candidates: []*genai.Candidate{{
						Content: &genai.Content{Parts: []*genai.Part{{Text: "Hello from Gemini"}}},
					}},
				},
			},
			model: "conformance-model",
		}
	})
}

var _ = (*aiv1.TextGenerateOutput)(nil)
