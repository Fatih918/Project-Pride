package errors

import (
	"strings"
	"testing"

	"google.golang.org/grpc/status"
)

func TestGRPCStatusRedactsSensitiveMetadataRecursively(t *testing.T) {
	original := map[string]any{
		"provider":  "openai",
		"retryable": true,
		"api_key":   "sk-test-secret-value-123456",
		"nested": map[string]any{
			"Authorization": "Bearer nested-secret-token",
			"details": []any{
				"request failed with password=hunter2",
				map[string]any{"private-key": "do-not-expose"},
			},
		},
		"messages": []string{"access_token=opaque-value", "ordinary diagnostic"},
	}

	grpcErr := GRPCStatus(New(CodeRuntimeError, "execution failed").WithMetadata(original))
	st, ok := status.FromError(grpcErr)
	if !ok {
		t.Fatal("expected gRPC status")
	}
	detail, ok := FromGRPCStatus(grpcErr)
	if !ok {
		t.Fatal("expected AI error detail")
	}
	if got := detail.Metadata["api_key"]; got != redactedValue {
		t.Fatalf("api_key = %#v, want redacted", got)
	}
	if got := detail.Metadata["provider"]; got != "openai" {
		t.Fatalf("provider = %#v, want openai", got)
	}
	if got := detail.Metadata["retryable"]; got != true {
		t.Fatalf("retryable = %#v, want true", got)
	}

	nested := detail.Metadata["nested"].(map[string]any)
	if got := nested["Authorization"]; got != redactedValue {
		t.Fatalf("nested authorization = %#v, want redacted", got)
	}
	details := nested["details"].([]any)
	if got := details[0].(string); strings.Contains(got, "hunter2") {
		t.Fatalf("nested string leaked password: %q", got)
	}
	privateKey := details[1].(map[string]any)
	if got := privateKey["private-key"]; got != redactedValue {
		t.Fatalf("nested private key = %#v, want redacted", got)
	}

	messages := detail.Metadata["messages"].([]any)
	if strings.Contains(messages[0].(string), "opaque-value") {
		t.Fatalf("string slice leaked access token: %q", messages[0])
	}
	if messages[1] != "ordinary diagnostic" {
		t.Fatalf("ordinary diagnostic changed: %#v", messages[1])
	}
	if st.Message() != "execution failed" {
		t.Fatalf("status message unexpectedly changed: %q", st.Message())
	}
}

func TestGRPCStatusRedactsCommonSecretFormatsInMetadataStrings(t *testing.T) {
	metadata := map[string]any{
		"diagnostic": "authorization: Bearer abc.def.ghi api-key=sk-12345678901234567890 google=AIza123456789012345678901234",
		"pem":        "-----BEGIN PRIVATE KEY-----\nprivate-material\n-----END PRIVATE KEY-----",
	}
	got := sanitizePublicMetadata(metadata)
	serialized := got["diagnostic"].(string) + got["pem"].(string)

	for _, secret := range []string{
		"abc.def.ghi",
		"sk-12345678901234567890",
		"AIza123456789012345678901234",
		"private-material",
	} {
		if strings.Contains(serialized, secret) {
			t.Fatalf("metadata still contains secret %q: %s", secret, serialized)
		}
	}
}

func TestSanitizePublicMetadataDoesNotMutateInput(t *testing.T) {
	original := map[string]any{
		"nested": map[string]any{"apiKey": "original-secret"},
	}
	_ = sanitizePublicMetadata(original)

	nested := original["nested"].(map[string]any)
	if nested["apiKey"] != "original-secret" {
		t.Fatal("sanitization mutated caller-owned metadata")
	}
}
