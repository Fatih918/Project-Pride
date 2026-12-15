package integration

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/anypb"

	"pride-ai-module/configuration"
	executioncontract "pride-ai-module/contracts/execution"
	"pride-ai-module/credential"
	"pride-ai-module/execution"
	"pride-ai-module/implementation"
	aiv1 "pride-ai-module/proto"
	"pride-ai-module/selection"
)

const (
	hostAcceptanceSecret = "host-issued-provider-secret"
	hostAcceptanceModel  = "acceptance-model"
)

type acceptanceHost struct {
	kek           []byte
	nextRef       int
	pending       map[string]string
	active        map[string]bool
	revoked       map[string]bool
	verifyPayload func(context.Context, string) error
	deletePayload func(context.Context, string) error
}

func newAcceptanceHost() *acceptanceHost {
	return &acceptanceHost{
		kek:     []byte("0123456789abcdef0123456789abcdef"),
		pending: make(map[string]string),
		active:  make(map[string]bool),
		revoked: make(map[string]bool),
	}
}

func (h *acceptanceHost) BeginCredentialProvisioning(_ context.Context, ttl time.Duration, requestID string) (credential.CredentialProvisioningSession, error) {
	if ttl <= 0 || requestID == "" {
		return credential.CredentialProvisioningSession{}, credential.ErrInvalidCredentialProvisioningSession
	}
	h.nextRef++
	ref := fmt.Sprintf("cred_host_acceptance_%d", h.nextRef)
	handle := fmt.Sprintf("one-time-handle-%d", h.nextRef)
	h.pending[ref] = handle
	return credential.CredentialProvisioningSession{
		CredentialRef: ref,
		State:         credential.CredentialProvisioningPending,
		Handle:        handle,
		ExpiresAt:     time.Now().Add(ttl),
	}, nil
}

func (h *acceptanceHost) ActivateCredentialProvisioning(ctx context.Context, ref, handle string) error {
	if h.pending[ref] == "" || h.pending[ref] != handle {
		return credential.ErrCredentialProvisioningRejected
	}
	if h.verifyPayload == nil {
		return credential.ErrPayloadVerificationUnavailable
	}
	if err := h.verifyPayload(ctx, ref); err != nil {
		return fmt.Errorf("Host payload verification: %w", err)
	}
	delete(h.pending, ref)
	h.active[ref] = true
	return nil
}

func (h *acceptanceHost) RevokeCredential(ctx context.Context, ref string) error {
	if h.revoked[ref] {
		return nil
	}
	if !h.active[ref] && h.pending[ref] == "" {
		return credential.ErrNotFound
	}
	delete(h.active, ref)
	delete(h.pending, ref)
	if h.deletePayload != nil {
		if err := h.deletePayload(ctx, ref); err != nil && !errors.Is(err, credential.ErrNotFound) {
			return err
		}
	}
	h.revoked[ref] = true
	return nil
}

func (h *acceptanceHost) GetCredentialProvisioningStatus(_ context.Context, ref string) (credential.CredentialProvisioningState, error) {
	switch {
	case h.active[ref]:
		return credential.CredentialProvisioningActive, nil
	case h.pending[ref] != "":
		return credential.CredentialProvisioningPending, nil
	case h.revoked[ref]:
		return credential.CredentialProvisioningRevoked, nil
	default:
		return "", credential.ErrNotFound
	}
}

func (h *acceptanceHost) WrapProvisioningDEK(_ context.Context, ref string, dek []byte, handle, operationID string) (credential.WrappedCredentialDEK, error) {
	if h.pending[ref] == "" || h.pending[ref] != handle || operationID == "" {
		return credential.WrappedCredentialDEK{}, credential.ErrCredentialProvisioningRejected
	}
	return h.wrap(ref, dek)
}

func (h *acceptanceHost) WrapDEK(_ context.Context, ref string, dek []byte) (credential.WrappedCredentialDEK, error) {
	if !h.active[ref] {
		return credential.WrappedCredentialDEK{}, credential.ErrCredentialKeyAuthorization
	}
	return h.wrap(ref, dek)
}

func (h *acceptanceHost) wrap(ref string, dek []byte) (credential.WrappedCredentialDEK, error) {
	block, err := aes.NewCipher(h.kek)
	if err != nil {
		return credential.WrappedCredentialDEK{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return credential.WrappedCredentialDEK{}, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return credential.WrappedCredentialDEK{}, err
	}
	wrapped := aead.Seal(nil, nonce, dek, []byte("PRIDE-ACCEPTANCE-HOST:"+ref))
	return credential.WrappedCredentialDEK{
		KeyID:      "host-acceptance-key-v1",
		Nonce:      nonce,
		Ciphertext: wrapped,
	}, nil
}

func (h *acceptanceHost) UnwrapDEK(_ context.Context, ref, keyID string, nonce, wrapped []byte) ([]byte, error) {
	if !h.active[ref] {
		return nil, credential.ErrCredentialKeyAuthorization
	}
	if keyID != "host-acceptance-key-v1" {
		return nil, credential.ErrUnsupportedCredentialEnvelope
	}
	block, err := aes.NewCipher(h.kek)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return aead.Open(nil, nonce, wrapped, []byte("PRIDE-ACCEPTANCE-HOST:"+ref))
}

type acceptanceImplementation struct {
	expectedSecret string
	calls          int
}

func (i *acceptanceImplementation) Execute(_ context.Context, request executioncontract.AIExecutionRequest, executionContext executioncontract.AIExecutionContext) (executioncontract.AIExecutionResult, error) {
	if string(executionContext.Credential) != i.expectedSecret {
		return executioncontract.AIExecutionResult{}, errors.New("provider received an unexpected credential")
	}
	if executionContext.Configuration.ConnectionParameters["model"] != hostAcceptanceModel {
		return executioncontract.AIExecutionResult{}, errors.New("provider received an unexpected model")
	}
	i.calls++
	output, err := anypb.New(&aiv1.TextGenerateOutput{Text: "Host-provisioned credential reached provider execution"})
	if err != nil {
		return executioncontract.AIExecutionResult{}, err
	}
	return executioncontract.AIExecutionResult{
		RequestID:  request.RequestID,
		Capability: request.Capability,
		Output:     output,
		Metadata:   map[string]any{"provider": "acceptance"},
	}, nil
}

func TestHostProvisioningManagementToProviderExecutionAcceptance(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	dsn := "file:" + filepath.ToSlash(filepath.Join(t.TempDir(), "host-provisioning-acceptance.db"))
	host := newAcceptanceHost()

	rawCredentials, err := credential.NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("open credential payload store: %v", err)
	}
	t.Cleanup(func() {
		if err := rawCredentials.Close(); err != nil {
			t.Errorf("close credential payload store: %v", err)
		}
	})

	encryptor, err := credential.NewEnvelopeV1Encryptor(host)
	if err != nil {
		t.Fatalf("create Envelope v1 encryptor: %v", err)
	}
	encryptedStore := credential.NewEnvelopeEncryptedStore(rawCredentials, encryptor)
	credentialService := credential.NewService(encryptedStore)
	host.verifyPayload = func(ctx context.Context, ref string) error {
		stored, err := rawCredentials.Get(ctx, ref)
		if err != nil {
			return err
		}
		_, err = credential.ParseCredentialEnvelopeV1(stored.Value)
		return err
	}
	host.deletePayload = rawCredentials.Delete

	journal, err := credential.NewSQLiteProvisioningJournal(ctx, dsn)
	if err != nil {
		t.Fatalf("open provisioning recovery journal: %v", err)
	}
	t.Cleanup(func() {
		if err := journal.Close(); err != nil {
			t.Errorf("close provisioning journal: %v", err)
		}
	})

	provisioner, err := credential.NewCredentialProvisioningServiceWithJournal(
		host,
		encryptedStore,
		journal,
		credential.DefaultCredentialProvisioningTTL,
	)
	if err != nil {
		t.Fatalf("create Host credential provisioning service: %v", err)
	}

	configurationStore, err := configuration.NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("open configuration store: %v", err)
	}
	t.Cleanup(func() {
		if err := configurationStore.Close(); err != nil {
			t.Errorf("close configuration store: %v", err)
		}
	})

	management := configuration.NewConfigurationServiceWithProvisioner(
		configurationStore,
		credentialService,
		provisioner,
	)
	created, err := management.Create(ctx, configuration.CreateConfigurationRequest{
		Name:              "Host-backed acceptance configuration",
		Type:              "test",
		ImplementationRef: "acceptance-provider",
		ConnectionParameters: map[string]any{
			"model": hostAcceptanceModel,
		},
		Secret: []byte(hostAcceptanceSecret),
	})
	if err != nil {
		t.Fatalf("create configuration through management service: %v", err)
	}
	if created.CredentialRef == "" {
		t.Fatal("management service did not persist the Host-issued credential reference")
	}
	if !host.active[created.CredentialRef] {
		t.Fatal("Host did not activate the provisioned credential")
	}

	storedPayload, err := rawCredentials.Get(ctx, created.CredentialRef)
	if err != nil {
		t.Fatalf("read persisted credential envelope: %v", err)
	}
	if string(storedPayload.Value) == hostAcceptanceSecret {
		t.Fatal("credential payload store contains plaintext secret")
	}
	if _, err := credential.ParseCredentialEnvelopeV1(storedPayload.Value); err != nil {
		t.Fatalf("persisted credential is not a valid Envelope v1 payload: %v", err)
	}

	incomplete, err := journal.Incomplete(ctx)
	if err != nil {
		t.Fatalf("inspect provisioning journal: %v", err)
	}
	if len(incomplete) != 0 {
		t.Fatalf("successful management provisioning left incomplete journal records: %+v", incomplete)
	}

	if err := configurationStore.Select(ctx, created.Ref); err != nil {
		t.Fatalf("select created configuration: %v", err)
	}
	selectionStore := selection.NewMemoryStore()
	selectionService := selection.NewService(selectionStore)
	if err := selectionService.Select(ctx, created.Ref); err != nil {
		t.Fatalf("set executor configuration selection: %v", err)
	}

	providerImplementation := &acceptanceImplementation{expectedSecret: hostAcceptanceSecret}
	implementationResolver := implementation.NewResolver()
	if err := implementationResolver.Register("acceptance-provider", providerImplementation); err != nil {
		t.Fatalf("register acceptance provider: %v", err)
	}

	executor := execution.NewExecutor(
		configurationStore,
		selectionService,
		implementationResolver,
		credential.NewResolver(credentialService),
	)
	input, err := anypb.New(&aiv1.TextGenerateInput{Prompt: "exercise the Host-backed credential path"})
	if err != nil {
		t.Fatalf("encode execution input: %v", err)
	}
	result, err := executor.Execute(ctx, executioncontract.AIExecutionRequest{
		RequestID:  "host-provisioning-management-acceptance",
		Capability: "text.generate",
		Input:      input,
	})
	if err != nil {
		t.Fatalf("execute provider with Host-provisioned credential: %v", err)
	}
	if providerImplementation.calls != 1 {
		t.Fatalf("provider execution calls = %d, want 1", providerImplementation.calls)
	}
	if result.Output == nil || result.Metadata["provider"] != "acceptance" {
		t.Fatalf("unexpected provider execution result: %+v", result)
	}
	var output aiv1.TextGenerateOutput
	if err := result.Output.UnmarshalTo(&output); err != nil {
		t.Fatalf("decode provider output: %v", err)
	}
	if output.Text != "Host-provisioned credential reached provider execution" {
		t.Fatalf("provider output = %q", output.Text)
	}

	resolved, err := credentialService.Get(ctx, created.CredentialRef)
	if err != nil {
		t.Fatalf("resolve provisioned credential: %v", err)
	}
	if string(resolved.Value) != hostAcceptanceSecret {
		t.Fatal("resolved credential differs from the management request secret")
	}
	clear(resolved.Value)
}
