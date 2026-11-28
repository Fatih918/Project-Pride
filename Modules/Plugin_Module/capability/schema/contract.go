package schema

import (
	"context"
	"errors"
	"fmt"

	"pride-plugin-module/installation"
)

var (
	ErrInvalidContractSchema     = errors.New("invalid capability contract schema")
	ErrRequestContractViolation  = errors.New("capability request violates its contract")
	ErrResponseContractViolation = errors.New("capability response violates its contract")
)

// CompiledContractSchemas contains the independently compiled request and
// response schemas for one immutable, verified Plugin artifact.
type CompiledContractSchemas struct {
	request  *Validator
	response *Validator
}

// CompileContract resolves and compiles both schema documents from the same
// verified installed artifact. References must come from the capability
// declaration contained in that artifact's verified signed metadata.
//
// The returned validators are immutable and safe for concurrent validation.
func (r *Resolver) CompileContract(
	ctx context.Context,
	verified installation.VerifiedArtifact,
	requestReference string,
	responseReference string,
) (*CompiledContractSchemas, error) {
	requestDocument, err := r.Resolve(ctx, verified, requestReference)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve request schema: %w", ErrInvalidContractSchema, err)
	}
	requestValidator, err := Compile(requestDocument)
	if err != nil {
		return nil, fmt.Errorf("%w: compile request schema: %w", ErrInvalidContractSchema, err)
	}

	responseDocument, err := r.Resolve(ctx, verified, responseReference)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve response schema: %w", ErrInvalidContractSchema, err)
	}
	responseValidator, err := Compile(responseDocument)
	if err != nil {
		return nil, fmt.Errorf("%w: compile response schema: %w", ErrInvalidContractSchema, err)
	}

	return &CompiledContractSchemas{
		request:  requestValidator,
		response: responseValidator,
	}, nil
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
