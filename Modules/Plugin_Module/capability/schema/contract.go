package schema

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"pride-plugin-module/installation"
)

var (
	ErrInvalidContractSchema       = errors.New("invalid capability contract schema")
	ErrRequestContractViolation    = errors.New("capability request violates its contract")
	ErrResponseContractViolation   = errors.New("capability response violates its contract")
	ErrCapabilityContractNotFound  = errors.New("capability contract not found in verified artifact metadata")
	ErrAmbiguousCapabilityContract = errors.New("multiple capability contracts share the same identifier")
)

// CompiledContractSchemas contains the independently compiled request and
// response schemas for one capability declaration in one verified Plugin
// artifact. The validators are immutable and safe for concurrent validation.
type CompiledContractSchemas struct {
	request         *Validator
	response        *Validator
	capabilityID    string
	contractVersion string
	artifactPath    string
	artifactDigest  string
}

// CompileContract selects a capability declaration from the signed platform
// metadata carried by verified and compiles only the schema references in that
// declaration. Callers cannot supply arbitrary schema paths.
//
// Both documents are resolved using the same VerifiedArtifact value, binding
// the request and response schemas to the same installed Plugin version and
// artifact digest.
func (r *Resolver) CompileContract(
	ctx context.Context,
	verified installation.VerifiedArtifact,
	capabilityID string,
) (*CompiledContractSchemas, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateVerifiedArtifact(verified); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidContractSchema, err)
	}
	if strings.TrimSpace(capabilityID) == "" {
		return nil, fmt.Errorf("%w: capability identifier is required", ErrInvalidContractSchema)
	}

	var selected *struct {
		inputRef  string
		outputRef string
		version   string
	}
	for i := range verified.PlatformMetadata.Protected.CapabilityContracts {
		declaration := &verified.PlatformMetadata.Protected.CapabilityContracts[i]
		if declaration.ID != capabilityID {
			continue
		}
		if selected != nil {
			return nil, fmt.Errorf("%w: %q", ErrAmbiguousCapabilityContract, capabilityID)
		}
		selected = &struct {
			inputRef  string
			outputRef string
			version   string
		}{
			inputRef:  declaration.InputSchemaRef,
			outputRef: declaration.OutputSchemaRef,
			version:   declaration.ContractVersion,
		}
	}
	if selected == nil {
		return nil, fmt.Errorf("%w: %q", ErrCapabilityContractNotFound, capabilityID)
	}
	if err := ValidateReference(selected.inputRef); err != nil {
		return nil, fmt.Errorf("%w: invalid input schema reference: %w", ErrInvalidContractSchema, err)
	}
	if err := ValidateReference(selected.outputRef); err != nil {
		return nil, fmt.Errorf("%w: invalid output schema reference: %w", ErrInvalidContractSchema, err)
	}

	requestDocument, err := r.Resolve(ctx, verified, selected.inputRef)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve request schema: %w", ErrInvalidContractSchema, err)
	}
	requestValidator, err := Compile(requestDocument)
	if err != nil {
		return nil, fmt.Errorf("%w: compile request schema: %w", ErrInvalidContractSchema, err)
	}

	responseDocument, err := r.Resolve(ctx, verified, selected.outputRef)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve response schema: %w", ErrInvalidContractSchema, err)
	}
	responseValidator, err := Compile(responseDocument)
	if err != nil {
		return nil, fmt.Errorf("%w: compile response schema: %w", ErrInvalidContractSchema, err)
	}

	return &CompiledContractSchemas{
		request:         requestValidator,
		response:        responseValidator,
		capabilityID:    capabilityID,
		contractVersion: selected.version,
		artifactPath:    verified.FinalArtifactPath,
		artifactDigest:  verified.DigestValue,
	}, nil
}

// CapabilityID returns the identifier whose declaration supplied the schemas.
func (c *CompiledContractSchemas) CapabilityID() string {
	if c == nil {
		return ""
	}
	return c.capabilityID
}

// ContractVersion returns the declaration's immutable contract version.
func (c *CompiledContractSchemas) ContractVersion() string {
	if c == nil {
		return ""
	}
	return c.contractVersion
}

// ArtifactPath returns the installed artifact path used for both schema reads.
func (c *CompiledContractSchemas) ArtifactPath() string {
	if c == nil {
		return ""
	}
	return c.artifactPath
}

// ArtifactDigest returns the verified artifact digest used for both schema reads.
func (c *CompiledContractSchemas) ArtifactDigest() string {
	if c == nil {
		return ""
	}
	return c.artifactDigest
}

// ValidateRequest validates a serialized request against the capability's
// compiled input schema.
func (c *CompiledContractSchemas) ValidateRequest(document []byte) error {
	if c == nil || c.request == nil {
		return ErrInvalidContractSchema
	}
	if err := c.request.Validate(document); err != nil {
		return fmt.Errorf("%w: %w", ErrRequestContractViolation, err)
	}
	return nil
}

// ValidateResponse validates a serialized response against the capability's
// compiled output schema.
func (c *CompiledContractSchemas) ValidateResponse(document []byte) error {
	if c == nil || c.response == nil {
		return ErrInvalidContractSchema
	}
	if err := c.response.Validate(document); err != nil {
		return fmt.Errorf("%w: %w", ErrResponseContractViolation, err)
	}
	return nil
}
