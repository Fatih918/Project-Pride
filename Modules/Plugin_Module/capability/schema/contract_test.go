package schema

import (
	"context"
	"errors"
	"testing"

	"pride-plugin-module/domain"
	"pride-plugin-module/installation"
)

const testCapabilityID = "acme.text/generate"

func TestResolverCompilesAndValidatesDeclaredRequestResponseContract(t *testing.T) {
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
		"schemas/forged.json":   []byte(`{"type":"null"}`),
	}}
	resolver, err := NewResolver(reader)
	if err != nil {
		t.Fatal(err)
	}

	verified := verifiedArtifactWithCapabilityContract("schemas/request.json", "schemas/response.json")
	contract, err := resolver.CompileContract(context.Background(), verified, testCapabilityID)
	if err != nil {
		t.Fatalf("CompileContract() error = %v", err)
	}
	if contract.CapabilityID() != testCapabilityID || contract.ContractVersion() != "1.2.0" {
		t.Fatalf("compiled contract identity = %q@%q", contract.CapabilityID(), contract.ContractVersion())
	}
	if contract.ArtifactPath() != verified.FinalArtifactPath || contract.ArtifactDigest() != verified.DigestValue {
		t.Fatal("compiled request/response schemas must retain the same verified artifact identity")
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

func TestResolverCompileContractRejectsUnknownCapabilityBeforeReading(t *testing.T) {
	reader := &contractPackageReader{documents: map[string][]byte{}}
	resolver, _ := NewResolver(reader)
	_, err := resolver.CompileContract(context.Background(), verifiedArtifact(), testCapabilityID)
	if !errors.Is(err, ErrCapabilityContractNotFound) {
		t.Fatalf("CompileContract() error = %v, want ErrCapabilityContractNotFound", err)
	}
	if len(reader.reads) != 0 {
		t.Fatalf("reader must not be called for an undeclared capability: %v", reader.reads)
	}
}

func TestResolverCompileContractRejectsAmbiguousCapabilityMetadata(t *testing.T) {
	verified := verifiedArtifactWithCapabilityContract("schemas/request.json", "schemas/response.json")
	verified.PlatformMetadata.Protected.CapabilityContracts = append(
		verified.PlatformMetadata.Protected.CapabilityContracts,
		verified.PlatformMetadata.Protected.CapabilityContracts[0],
	)
	reader := &contractPackageReader{documents: map[string][]byte{}}
	resolver, _ := NewResolver(reader)
	_, err := resolver.CompileContract(context.Background(), verified, testCapabilityID)
	if !errors.Is(err, ErrAmbiguousCapabilityContract) {
		t.Fatalf("CompileContract() error = %v, want ErrAmbiguousCapabilityContract", err)
	}
	if len(reader.reads) != 0 {
		t.Fatalf("reader must not be called for ambiguous capability metadata: %v", reader.reads)
	}
}

func TestResolverCompileContractUsesOnlyDeclarationSchemaReferences(t *testing.T) {
	reader := &contractPackageReader{documents: map[string][]byte{
		"schemas/declared-input.json":  []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","required":["declared"],"properties":{"declared":{"type":"string"}},"additionalProperties":false}`),
		"schemas/declared-output.json": []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","required":["result"],"properties":{"result":{"type":"string"}},"additionalProperties":false}`),
		"schemas/forged.json":          []byte(`{"type":"null"}`),
	}}
	resolver, _ := NewResolver(reader)
	verified := verifiedArtifactWithCapabilityContract("schemas/declared-input.json", "schemas/declared-output.json")
	contract, err := resolver.CompileContract(context.Background(), verified, testCapabilityID)
	if err != nil {
		t.Fatal(err)
	}
	if err := contract.ValidateRequest([]byte(`{"declared":"ok"}`)); err != nil {
		t.Fatalf("declared request schema was not used: %v", err)
	}
	if err := contract.ValidateRequest([]byte(`null`)); !errors.Is(err, ErrRequestContractViolation) {
		t.Fatalf("request accepted outside its declared schema: %v", err)
	}
	if len(reader.reads) != 2 || reader.reads[0] != "schemas/declared-input.json" || reader.reads[1] != "schemas/declared-output.json" {
		t.Fatalf("schema reads = %v", reader.reads)
	}
}

func TestResolverCompileContractFailsClosedForInvalidSchema(t *testing.T) {
	reader := &contractPackageReader{documents: map[string][]byte{
		"schemas/request.json":  []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","pattern":"x"}`),
		"schemas/response.json": []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object"}`),
	}}
	resolver, _ := NewResolver(reader)
	_, err := resolver.CompileContract(context.Background(), verifiedArtifactWithCapabilityContract("schemas/request.json", "schemas/response.json"), testCapabilityID)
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

func verifiedArtifactWithCapabilityContract(inputRef, outputRef string) installation.VerifiedArtifact {
	verified := verifiedArtifact()
	verified.PlatformMetadata = installation.PlatformMetadata{
		Protected: domain.ProtectedMetadata{
			CapabilityContracts: []domain.CapabilityContract{{
				ID:              testCapabilityID,
				ContractVersion: "1.2.0",
				InputSchemaRef:  inputRef,
				OutputSchemaRef: outputRef,
			}},
		},
	}
	return verified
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
