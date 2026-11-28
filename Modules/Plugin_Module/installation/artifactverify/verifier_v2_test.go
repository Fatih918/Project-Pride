package artifactverify

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"

	"pride-plugin-module/domain"
	"pride-plugin-module/installation"
)

func TestVerifierAcceptsVersionedCapabilityMetadata(t *testing.T) {
	verifier, staged, plugin, _, privateKey := fixture(t, false)
	staged.DescriptorJSON = versionedDescriptor(t, staged.DescriptorJSON, privateKey, "1.4.2", false)

	got, err := verifier.Verify(context.Background(), staged, installation.InspectedPackage{}, plugin)
	if err != nil {
		t.Fatal(err)
	}
	if got.PlatformMetadata.Type != domain.PluginTypePassive {
		t.Fatalf("unexpected Plugin type: %v", got.PlatformMetadata.Type)
	}
	contracts := got.PlatformMetadata.Protected.CapabilityContracts
	if len(contracts) != 1 {
		t.Fatalf("expected one verified capability contract, got %d", len(contracts))
	}
	contract := contracts[0]
	if contract.ID != "com.example/text.generate" ||
		contract.ContractVersion != "1.4.2" ||
		contract.InvocationMode != "io.pride.invocation/request-response" ||
		contract.InputSchemaRef != "schemas/text-input.schema.json" ||
		contract.OutputSchemaRef != "schemas/text-output.schema.json" {
		t.Fatalf("versioned capability metadata was not preserved: %#v", contract)
	}
	if len(got.PlatformMetadata.Protected.Capabilities) != 0 {
		t.Fatal("v2 declarations must not be silently projected into the legacy unversioned capability list")
	}
}

func TestVerifierRejectsInvalidVersionedCapabilityAfterSignatureAndDigest(t *testing.T) {
	verifier, staged, plugin, _, privateKey := fixture(t, false)
	staged.DescriptorJSON = versionedDescriptor(t, staged.DescriptorJSON, privateKey, "not-semver", false)

	_, err := verifier.Verify(context.Background(), staged, installation.InspectedPackage{}, plugin)
	if !errors.Is(err, ErrInvalidDescriptor) {
		t.Fatalf("expected invalid descriptor for malformed capability contract, got %v", err)
	}
	if errors.Is(err, ErrSignatureInvalid) || errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("descriptor was rejected before cryptographic checks: %v", err)
	}
}

func TestVerifierChecksV2SignatureBeforeCapabilitySemantics(t *testing.T) {
	verifier, staged, plugin, _, privateKey := fixture(t, false)
	staged.DescriptorJSON = versionedDescriptor(t, staged.DescriptorJSON, privateKey, "1.4.2", false)

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(staged.DescriptorJSON, &fields); err != nil {
		t.Fatal(err)
	}
	fields["platform_metadata"] = json.RawMessage(`{
		"$schema":"urn:pride:platform-metadata:2",
		"schema_version":"2.0.0",
		"plugin_type":"passive",
		"capabilities":[{
			"id":"invalid",
			"name":"Text",
			"description":"",
			"contract_version":"not-semver",
			"invocation_mode":"io.pride.invocation/request-response",
			"input_schema_ref":"schemas/input.json",
			"output_schema_ref":"schemas/output.json"
		}],
		"permission_ids":[],
		"compatibility_status":"verified"
	}`)
	staged.DescriptorJSON, _ = json.Marshal(fields)

	_, err := verifier.Verify(context.Background(), staged, installation.InspectedPackage{}, plugin)
	if !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected signature verification to fail before semantic validation, got %v", err)
	}
}

func versionedDescriptor(t *testing.T, legacy []byte, privateKey []byte, contractVersion string, _ bool) []byte {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(legacy, &fields); err != nil {
		t.Fatal(err)
	}
	fields["$schema"] = json.RawMessage(`"urn:pride:registry-artifact-descriptor:2"`)
	fields["schema_version"] = json.RawMessage(`"2.0.0"`)
	fields["platform_metadata"] = json.RawMessage(`{
		"$schema":"urn:pride:platform-metadata:2",
		"schema_version":"2.0.0",
		"plugin_type":"passive",
		"capabilities":[{
			"id":"com.example/text.generate",
			"name":"Text Generation",
			"description":"Generate text",
			"contract_version":"` + contractVersion + `",
			"invocation_mode":"io.pride.invocation/request-response",
			"input_schema_ref":"schemas/text-input.schema.json",
			"output_schema_ref":"schemas/text-output.schema.json",
			"dependencies":[{
				"capability_id":"io.pride/text.generate",
				"version_requirement":">=1.0.0 <2.0.0",
				"kind":"required"
			}]
		}],
		"permission_ids":[],
		"compatibility_status":"verified"
	}`)
	delete(fields, "signature")

	payload, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := (JCSCanonicalizer{}).Canonicalize(payload)
	if err != nil {
		t.Fatal(err)
	}
	signature := ed25519.Sign(ed25519.PrivateKey(privateKey), canonical)
	fields["signature"], _ = json.Marshal(map[string]string{
		"algorithm": "Ed25519",
		"key_id": "marketplace-2026",
		"value": base64.StdEncoding.EncodeToString(signature),
	})
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
