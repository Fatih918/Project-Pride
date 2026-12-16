package integration

import (
	"context"
	"errors"
	"fmt"
	"os"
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

type realProcessProvider struct {
	expectedSecret string
	expectedModel string
	calls int
}
func (p *realProcessProvider) Execute(_ context.Context, request executioncontract.AIExecutionRequest, executionContext executioncontract.AIExecutionContext) (executioncontract.AIExecutionResult, error) {
	if string(executionContext.Credential) != p.expectedSecret { return executioncontract.AIExecutionResult{}, errors.New("provider received unexpected credential") }
	if executionContext.Configuration.ConnectionParameters["model"] != p.expectedModel { return executioncontract.AIExecutionResult{}, errors.New("provider received unexpected model") }
	p.calls++
	output, err := anypb.New(&aiv1.TextGenerateOutput{Text:"cross-process Host credential reached provider execution"})
	if err != nil { return executioncontract.AIExecutionResult{}, err }
	return executioncontract.AIExecutionResult{RequestID:request.RequestID, Capability:request.Capability, Output:output, Metadata:map[string]any{"provider":"real-process-acceptance"}}, nil
}

func TestRealProcessHostProvisioningToProviderExecutionHelper(t *testing.T) {
	if os.Getenv("PRIDE_REAL_EXECUTION_PROCESS_HELPER") != "1" { return }
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	uid, gid, err := parseHostPeerIDs()
	if err != nil { t.Fatal(err) }
	provider, err := credential.NewHostKeyProvider(ctx, credential.HostKeyProviderConfig{
		UnixSocketPath:os.Getenv("PRIDE_REAL_PAYLOAD_HOST_SOCKET"),
		ExpectedHostUID:&uid, ExpectedHostGID:&gid,
	})
	if err != nil { t.Fatalf("create production HostKeyProvider: %v", err) }
	defer provider.Close()

	dsn := "file:" + os.Getenv("PRIDE_REAL_PAYLOAD_DB")
	raw, err := credential.NewSQLiteStore(ctx, dsn)
	if err != nil { t.Fatalf("open AI Module credential SQLite: %v", err) }
	defer raw.Close()
	journal, err := credential.NewSQLiteProvisioningJournal(ctx, dsn)
	if err != nil { t.Fatalf("open provisioning journal: %v", err) }
	defer journal.Close()
	encryptor, err := credential.NewEnvelopeV1Encryptor(provider)
	if err != nil { t.Fatalf("create Envelope v1 encryptor: %v", err) }
	encrypted := credential.NewEnvelopeEncryptedStore(raw, encryptor)
	credentialService := credential.NewService(encrypted)
	provisioner, err := credential.NewCredentialProvisioningServiceWithJournal(provider, encrypted, journal, time.Minute)
	if err != nil { t.Fatalf("create Host credential provisioner: %v", err) }

	configStore, err := configuration.NewSQLiteStore(ctx, dsn)
	if err != nil { t.Fatalf("open configuration SQLite: %v", err) }
	defer configStore.Close()
	management := configuration.NewConfigurationServiceWithProvisioner(configStore, credentialService, provisioner)
	secret := []byte(os.Getenv("PRIDE_REAL_PAYLOAD_SECRET"))
	if len(secret)==0 { t.Fatal("provider secret missing") }
	const model = "real-process-acceptance-model"
	created, err := management.Create(ctx, configuration.CreateConfigurationRequest{
		Name:"Real-process Host acceptance", Type:"test", ImplementationRef:"real-process-provider",
		ConnectionParameters:map[string]any{"model":model}, Secret:secret,
	})
	if err != nil { t.Fatalf("create configuration through production management service: %v", err) }
	if created.CredentialRef=="" { t.Fatal("configuration has no Host-issued credential reference") }
	state, err := provider.GetCredentialProvisioningStatus(ctx, created.CredentialRef)
	if err != nil || state!=credential.CredentialProvisioningActive { t.Fatalf("Host credential state=%q, err=%v", state, err) }
	incomplete, err := journal.Incomplete(ctx)
	if err != nil || len(incomplete)!=0 { t.Fatalf("management provisioning left journal records: %v (%v)", incomplete, err) }

	if err := configStore.Select(ctx, created.Ref); err != nil { t.Fatalf("persist selected configuration: %v", err) }
	selected := selection.NewService(selection.NewMemoryStore())
	if err := selected.Select(ctx, created.Ref); err != nil { t.Fatalf("select configuration for executor: %v", err) }
	implementationResolver := implementation.NewResolver()
	impl := &realProcessProvider{expectedSecret:string(secret), expectedModel:model}
	if err := implementationResolver.Register("real-process-provider", impl); err != nil { t.Fatalf("register provider implementation: %v", err) }
	executor := execution.NewExecutor(configStore, selected, implementationResolver, credential.NewResolver(credentialService))
	input, err := anypb.New(&aiv1.TextGenerateInput{Prompt:"verify Host-backed credential reaches provider"})
	if err != nil { t.Fatalf("encode execution input: %v", err) }
	result, err := executor.Execute(ctx, executioncontract.AIExecutionRequest{
		RequestID:"real-process-host-provider-execution", Capability:"text.generate", Input:input,
	})
	if err != nil { t.Fatalf("execute provider through production executor: %v", err) }
	if impl.calls!=1 { t.Fatalf("provider calls=%d, want 1", impl.calls) }
	if result.Output==nil || result.Metadata["provider"]!="real-process-acceptance" { t.Fatalf("unexpected execution result: %+v", result) }
	var output aiv1.TextGenerateOutput
	if err:=result.Output.UnmarshalTo(&output); err!=nil { t.Fatalf("decode provider output: %v",err) }
	if output.Text!="cross-process Host credential reached provider execution" { t.Fatalf("provider output=%q",output.Text) }
	resolved,err:=credentialService.Get(ctx,created.CredentialRef)
	if err!=nil { t.Fatalf("resolve provisioned credential: %v",err) }
	if string(resolved.Value)!=string(secret) { t.Fatal(fmt.Sprintf("resolved credential differs from management secret")) }
	clear(resolved.Value)
	if err:=os.WriteFile(os.Getenv("PRIDE_REAL_PAYLOAD_RESULT"),[]byte(created.CredentialRef),0o600);err!=nil { t.Fatalf("write execution acceptance result: %v",err) }
}
