package errors

import (
	"regexp"
	"strings"
)

const redactedValue = "[REDACTED]"

var (
	assignmentSecretPattern = regexp.MustCompile("(?i)\\b(api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|auth[_-]?token|authorization|password|passwd|secret|credential|private[_-]?key|client[_-]?secret)\\b(\\s*[:=]\\s*)(\"[^\"]*\"|'[^']*'|[^\\s,;]+)")
	bearerSecretPattern     = regexp.MustCompile("(?i)\\b(bearer)\\s+[A-Za-z0-9._~+/-]+=*")
	jwtPattern              = regexp.MustCompile("\\beyJ[A-Za-z0-9_-]{10,}\\.[A-Za-z0-9_-]{10,}\\.[A-Za-z0-9_-]{10,}\\b")
	openAIKeyPattern        = regexp.MustCompile("\\bsk-[A-Za-z0-9_-]{16,}\\b")
	googleAPIKeyPattern     = regexp.MustCompile("\\bAIza[A-Za-z0-9_-]{20,}\\b")
	privateKeyPEMPattern    = regexp.MustCompile("(?s)-----BEGIN [^-]*PRIVATE KEY-----.*?-----END [^-]*PRIVATE KEY-----")
)

// sanitizePublicMetadata returns a detached metadata tree safe to expose through
// the public gRPC error contract. It does not mutate caller-owned metadata.
func sanitizePublicMetadata(metadata map[string]any) map[string]any {
	if metadata == nil {
		return nil
	}

	sanitized := make(map[string]any, len(metadata))
	for key, value := range metadata {
		if isSensitiveMetadataKey(key) {
			sanitized[key] = redactedValue
			continue
		}
		sanitized[key] = sanitizeMetadataValue(value)
	}
	return sanitized
}

func sanitizeMetadataValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return sanitizePublicMetadata(typed)
	case []any:
		sanitized := make([]any, len(typed))
		for index, item := range typed {
			sanitized[index] = sanitizeMetadataValue(item)
		}
		return sanitized
	case []string:
		// structpb.NewStruct accepts []any for protobuf list values, not []string.
		sanitized := make([]any, len(typed))
		for index, item := range typed {
			sanitized[index] = sanitizeMetadataString(item)
		}
		return sanitized
	case string:
		return sanitizeMetadataString(typed)
	default:
		return value
	}
}

func sanitizeMetadataString(value string) string {
	value = privateKeyPEMPattern.ReplaceAllString(value, redactedValue)
	value = bearerSecretPattern.ReplaceAllString(value, "$1 "+redactedValue)
	value = assignmentSecretPattern.ReplaceAllString(value, "$1$2"+redactedValue)
	value = jwtPattern.ReplaceAllString(value, redactedValue)
	value = openAIKeyPattern.ReplaceAllString(value, redactedValue)
	value = googleAPIKeyPattern.ReplaceAllString(value, redactedValue)
	return value
}

func isSensitiveMetadataKey(key string) bool {
	normalized := strings.NewReplacer("_", "", "-", "", ".", "", " ", "").Replace(strings.ToLower(key))
	for _, marker := range []string{
		"apikey", "accesstoken", "refreshtoken", "idtoken", "authtoken",
		"authorization", "password", "passwd", "secret", "credential",
		"privatekey", "clientsecret", "masterkey", "signingkey",
		"encryptionkey", "bearer", "cookie",
	} {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return normalized == "key"
}
