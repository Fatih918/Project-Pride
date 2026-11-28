package schema

import (
	"context"
	"errors"
	"testing"
)

func TestResolverCompilesAndValidatesRequestResponseContract(t *testing.T) {
	requestSchema := []byte(`{
		"$schema":"https://json-schema.org/draft/2020-12/schema",
		"type":"object",
		"required":["prompt"],
		"properties":{"prompt":{"type":"string","minLength":1}},
		"additionalProperties":false
	}`)
	responseSchema := []byte(`{
		"$schema":"https://json-schema.org/draft/2020-12/schema",
		"type":"object",
		"required":["text"],
		"properties":{"text":{"type":"string"}},
		"additionalProperties":false
	}`)
	reader := &contractPackageReader{documents: map[string][]byte{
		"schemas/request.json":  requestSchema,
		"schemas/response.json": responseSchema,
	}}
	resolver, err := NewResolver(reader)
	if err != nil {
		t.Fatal(err)
	}

	contract, err := resolver.CompileContract(
		context.Background(),
		verifiedArtifact(),
		"schemas/request.json",
		"schemas/response.json",
	)
	if err != nil {
		t.Fatalf("CompileContract() error = %v", err)
	}
	if err := contract.ValidateRequest([]byte(`{"prompt":"hello"}`)); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	if err := contract.ValidateResponse([]byte(`{"text":"world"}`)); err != nil {
		t.Fatalf("valid response rejected: %v", err)
	}
	if err := contract.ValidateRequest([]byte(`{"prompt":""}`)); !errors.Is(err, ErrRequestContractViolation) || !errors.Is(err, ErrInvalidInstance) {
		t.Fatalf("invalid request error = %v", err)
	}
	if err := contract.ValidateResponse([]byte(`{"text":false}`)); !errors.Is(err, ErrResponseContractViolation) || !errors.Is(err, ErrInvalidInstance) {
		t.Fatalf("invalid response error = %v", err)
	}
	if len(reader.reads) != 2 || reader.reads[0] != "schemas/request.json" || reader.reads[1] != "schemas/response.json" {
		t.Fatalf("schema reads = %v", reader.reads)
	}
}

func TestResolverCompileContractFailsClosedForInvalidSchema(t *testing.T) {
	reader := &contractPackageReader{documents: map[string][]byte{
		"schemas/request.json":  []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","pattern":"x"}`),
		"schemas/response.json": []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object"}`),
	}}
	resolver, _ := NewResolver(reader)
	_, err := resolver.CompileContract(context.Background(), verifiedArtifact(), "schemas/request.json", "schemas/response.json")
	if !errors.Is(err, ErrInvalidContractSchema) || !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("CompileContract() error = %v", err)
	}
	if len(reader.reads) != 1 {
		t.Fatalf("expected fail-fast after request schema, reads = %v", reader.reads)
	}
}

func TestCompiledContractSchemasRejectsNilReceiver(t *testing.T) {
	var contract *CompiledContractSchemas
	if err := contract.ValidateRequest([]byte(`{}`)); !errors.Is(err, ErrInvalidContractSchema) {
		t.Fatalf("ValidateRequest() error = %v", err)
	}
	if err := contract.ValidateResponse([]byte(`{}`)); !errors.Is(err, ErrInvalidContractSchema) {
		t.Fatalf("ValidateResponse() error = %v", err)
	}
}

type contractPackageReader struct {
	documents map[string][]byte
	reads     []string
}

func (r *contractPackageReader) ReadPackageFile(_ context.Context, _ string, reference string, maxBytes int64) ([]byte, error) {
	r.reads = append(r.reads, reference)
	document, ok := r.documents[reference]
	if !ok {
		return nil, ErrSchemaNotFound
	}
	if int64(len(document)) > maxBytes {
		return nil, ErrSchemaTooLarge
	}
	return append([]byte(nil), document...), nil
}
