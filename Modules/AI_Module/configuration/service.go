package configuration

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"pride-ai-module/credential"
)

var ErrHostCredentialProvisionerUnavailable = errors.New("Host credential provisioner is unavailable")

type ConfigurationService struct {
	store             ConfigurationStore
	credentialService *credential.Service
	credentialProvisioner interface {
		Create(context.Context, []byte) (string, error)
		RevokeCredential(context.Context, string) error
	}
}

func NewConfigurationService(
	store ConfigurationStore,
	credentialService *credential.Service,
) *ConfigurationService {
	return &ConfigurationService{
		store:             store,
		credentialService: credentialService,
	}
}

type CreateConfigurationRequest struct {
	Name string
	Type string

	ImplementationRef string

	ConnectionParameters map[string]any

	CredentialRef string

	Secret []byte
}

func (s *ConfigurationService) Create(
	ctx context.Context,
	request CreateConfigurationRequest,
) (AIConfiguration, error) {
	if s == nil {
		return AIConfiguration{}, fmt.Errorf(
			"configuration service must not be nil",
		)
	}

	if s.store == nil {
		return AIConfiguration{}, fmt.Errorf(
			"configuration store must not be nil",
		)
	}

	if err := ctx.Err(); err != nil {
		return AIConfiguration{}, err
	}

	if request.Name == "" {
		return AIConfiguration{}, fmt.Errorf(
			"configuration name must not be empty",
		)
	}

	if request.Type == "" {
		return AIConfiguration{}, fmt.Errorf(
			"configuration type must not be empty",
		)
	}

	if request.ImplementationRef == "" {
		return AIConfiguration{}, fmt.Errorf(
			"configuration implementation reference must not be empty",
		)
	}

	if request.CredentialRef != "" &&
		len(request.Secret) > 0 {
		return AIConfiguration{}, fmt.Errorf(
			"credential reference and secret must not both be provided",
		)
	}

	credentialRef := request.CredentialRef
	createdCredential := false

	if credentialRef != "" {
		if s.credentialService == nil {
			return AIConfiguration{}, fmt.Errorf(
				"credential service must not be nil when a credential reference is provided",
			)
		}

		resolved, err := s.credentialService.Get(ctx, credentialRef)
		if err != nil {
			return AIConfiguration{}, fmt.Errorf(
				"validate credential reference: %w",
				err,
			)
		}
		clear(resolved.Value)
	}

	if len(request.Secret) > 0 {
		if s.credentialProvisioner == nil && s.credentialService == nil {
			return AIConfiguration{}, fmt.Errorf("credential creation service must not be nil")
		}

		var ref string
		var err error
		if s.credentialProvisioner != nil {
			ref, err = s.credentialProvisioner.Create(ctx, request.Secret)
		} else {
			ref, err = s.credentialService.Create(ctx, request.Secret)
		}
		if err != nil {
			createErr := fmt.Errorf("create credential: %w", err)
			if s.credentialProvisioner != nil && ref != "" {
				if revokeErr := s.revokeProvisionedCredential(ref); revokeErr != nil {
					createErr = errors.Join(createErr, fmt.Errorf("rollback partially provisioned credential %q: %w", ref, revokeErr))
				}
			}
			return AIConfiguration{}, createErr
		}

		credentialRef = ref
		createdCredential = true
	}

	rollbackCredential := func(cause error) error {
		if !createdCredential {
			return cause
		}

		if s.credentialProvisioner != nil {
			if err := s.revokeProvisionedCredential(credentialRef); err != nil {
				return errors.Join(cause, fmt.Errorf("revoke Host-owned credential %q: %w", credentialRef, err))
			}
		} else if err := s.credentialService.Delete(context.Background(), credentialRef); err != nil {
			return errors.Join(cause, fmt.Errorf("rollback created credential %q: %w", credentialRef, err))
		}

		return cause
	}

	configuration := AIConfiguration{
		Ref: uuid.NewString(),

		Name: request.Name,

		Type: request.Type,

		ImplementationRef: request.ImplementationRef,

		ConnectionParameters: cloneMap(
			request.ConnectionParameters,
		),

		CredentialRef: credentialRef,

		Enabled: false,
	}

	if err := configuration.Validate(); err != nil {
		return AIConfiguration{}, rollbackCredential(err)
	}

	if err := s.store.Create(
		ctx,
		configuration,
	); err != nil {
		return AIConfiguration{}, rollbackCredential(fmt.Errorf(
			"create AI configuration: %w",
			err,
		))
	}

	return configuration, nil
}


// CreateHostManaged is the management-plane entry point. When a secret is
 // supplied it fails closed unless Host-backed provisioning is configured;
 // it never falls back to the Module's legacy credential store.
func (s *ConfigurationService) CreateHostManaged(
	ctx context.Context,
	request CreateConfigurationRequest,
) (AIConfiguration, error) {
	if s == nil {
		return AIConfiguration{}, fmt.Errorf("configuration service must not be nil")
	}
	if (len(request.Secret) > 0 || request.CredentialRef != "") && s.credentialProvisioner == nil {
		return AIConfiguration{}, ErrHostCredentialProvisionerUnavailable
	}
	return s.Create(ctx, request)
}

func (s *ConfigurationService) Select(
	ctx context.Context,
	configurationRef string,
) (AIConfiguration, error) {
	if s == nil {
		return AIConfiguration{}, fmt.Errorf(
			"configuration service must not be nil",
		)
	}

	if s.store == nil {
		return AIConfiguration{}, fmt.Errorf(
			"configuration store must not be nil",
		)
	}

	if err := ctx.Err(); err != nil {
		return AIConfiguration{}, err
	}

	if configurationRef == "" {
		return AIConfiguration{}, ErrConfigurationRefNotFound
	}

	if err := s.store.Select(
		ctx,
		configurationRef,
	); err != nil {
		return AIConfiguration{}, fmt.Errorf(
			"select AI configuration: %w",
			err,
		)
	}

	configuration, err := s.store.GetByRef(
		ctx,
		configurationRef,
	)
	if err != nil {
		return AIConfiguration{}, fmt.Errorf(
			"get selected AI configuration: %w",
			err,
		)
	}

	return configuration, nil
}

func cloneMap(
	value map[string]any,
) map[string]any {
	if value == nil {
		return nil
	}

	result := make(
		map[string]any,
		len(value),
	)

	for key, item := range value {
		result[key] = item
	}

	return result
}


// NewConfigurationServiceWithProvisioner uses Host-issued credential
// provisioning for newly supplied secrets while retaining the Module
// credential service for resolving existing references. Host provisioning
// must be supplied explicitly; the legacy constructor remains for tests and
// non-Host development compositions.
func NewConfigurationServiceWithProvisioner(
	store ConfigurationStore,
	credentialService *credential.Service,
	provisioner interface {
		Create(context.Context, []byte) (string, error)
		RevokeCredential(context.Context, string) error
	},
) *ConfigurationService {
	return &ConfigurationService{
		store: store,
		credentialService: credentialService,
		credentialProvisioner: provisioner,
	}
}


func (s *ConfigurationService) revokeProvisionedCredential(ref string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.credentialProvisioner.RevokeCredential(ctx, ref)
}
