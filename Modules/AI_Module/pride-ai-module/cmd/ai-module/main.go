package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"


	"pride-ai-module/configuration"
	credentiallifecycle "pride-ai-module/credentiallifecycle"
	"pride-ai-module/credential"
	"pride-ai-module/execution"
	"pride-ai-module/implementation"
	"pride-ai-module/implementation/gemini"
	"pride-ai-module/implementation/local"
	"pride-ai-module/implementation/openai"
	"pride-ai-module/implementation/ollama"
	"pride-ai-module/selection"
	"pride-ai-module/server"
	grpcsecurity "pride-ai-module/transport/grpc"
)

const (
	defaultServerAddress = "127.0.0.1:50052"
	defaultDatabasePath  = "pride-ai-module.db"
	geminiImplementation = "gemini"
	openaiImplementation = "openai"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	address := envOrDefault("PRIDE_AI_MODULE_ADDR", defaultServerAddress)
	databasePath := envOrDefault("PRIDE_AI_MODULE_DB", defaultDatabasePath)
	dsn := "file:" + databasePath

	// Validate transport policy before opening databases or bootstrapping
	// credentials so an invalid deployment profile has no startup side effects.
	transportCredentials, err := grpcsecurity.ServerTransportCredentialsFromEnv()
	if err != nil {
		return fmt.Errorf("configure AI Module transport security: %w", err)
	}
	if transportCredentials == nil {
		if err := grpcsecurity.ValidateInsecureLocalAddress(address); err != nil {
			return err
		}
	}

	lifecycleAddress := strings.TrimSpace(os.Getenv("PRIDE_AI_LIFECYCLE_ADDR"))
	var lifecycleTransportCredentials *grpcsecurity.LifecycleTransportCredentials
	if lifecycleAddress != "" {
		if err := grpcsecurity.ValidateLifecycleAddress(lifecycleAddress); err != nil {
			return err
		}
		lifecycleTransportCredentials, err = grpcsecurity.LifecycleServerTransportCredentialsFromEnv()
		if err != nil {
			return fmt.Errorf("configure Host credential lifecycle transport: %w", err)
		}
	}

	configurationStore, err := configuration.NewSQLiteStore(ctx, dsn)
	if err != nil {
		return fmt.Errorf("open AI configuration database: %w", err)
	}
	defer closeWithLog("AI configuration database", configurationStore.Close)

	encryptedCredentialStore, credentialDatabase, credentialKeyProvider, err := newEncryptedCredentialStore(ctx, dsn)
	if err != nil {
		return fmt.Errorf("initialize encrypted credential storage: %w", err)
	}
	if credentialKeyProvider != nil {
		defer closeWithLog("Host credential key provider", credentialKeyProvider.Close)
	}
	defer closeWithLog("credential database", credentialDatabase.Close)

	credentialService := credential.NewService(encryptedCredentialStore)
	var hostProvisioner credential.CredentialProvisioner
	if credentialKeyProvider != nil {
		hostProvisioner = credentialKeyProvider
	}
	var provisioningJournal *credential.SQLiteProvisioningJournal
	if hostProvisioner != nil {
		provisioningJournal, err = credential.NewSQLiteProvisioningJournal(ctx, dsn)
		if err != nil { return fmt.Errorf("open credential provisioning recovery journal: %w",err) }
		defer closeWithLog("credential provisioning journal",provisioningJournal.Close)
	}
	configurationService, credentialProvisioner, err := newConfigurationManagementServiceWithJournal(
		configurationStore,
		credentialService,
		hostProvisioner,
		encryptedCredentialStore,
		provisioningJournal,
	)
	if err != nil {
		return fmt.Errorf("configure AI credential management: %w", err)
	}
	credentialCleanup := bootstrapCredentialCleanupFor(credentialProvisioner, credentialService)
	if credentialProvisioner != nil {
		if err := credentialProvisioner.Recover(ctx); err != nil {
			return fmt.Errorf("recover Host credential provisioning before accepting work: %w",err)
		}
	}
	if err := ensureInitialAIConfiguration(ctx, configurationStore, configurationService, credentialCleanup); err != nil {
		return err
	}

	activeConfiguration, err := configurationStore.GetActive(ctx)
	if err != nil {
		return fmt.Errorf("resolve active AI configuration: %w", err)
	}
	if activeConfiguration.ImplementationRef != geminiImplementation && activeConfiguration.ImplementationRef != "ollama" && activeConfiguration.ImplementationRef != openaiImplementation {
		return fmt.Errorf(
			"active AI configuration %q uses unsupported implementation %q; supported implementations are %q, %q, and %q",
			activeConfiguration.Ref,
			activeConfiguration.ImplementationRef,
			geminiImplementation,
			"ollama",
			openaiImplementation,
		)
	}

	selectionService := selection.NewService(
		selection.NewConfigurationStoreAdapter(configurationStore),
	)

	resolver := implementation.NewResolver()
	geminiAdapter, err := gemini.NewAdapterWithFactory(gemini.NewRealProviderFactory())
	if err != nil {
		return fmt.Errorf("create Gemini adapter: %w", err)
	}
	defer closeWithLog("Gemini provider cache", geminiAdapter.Close)

	if err := resolver.Register(geminiImplementation, geminiAdapter); err != nil {
		return fmt.Errorf("register Gemini implementation: %w", err)
	}

	ollamaAdapter, err := local.NewAdapterWithFactory(ollama.NewRealProviderFactory())
	if err != nil {
		return fmt.Errorf("create Ollama adapter: %w", err)
	}
	if err := resolver.Register("ollama", ollamaAdapter); err != nil {
		return fmt.Errorf("register Ollama implementation: %w", err)
	}

	openaiAdapter, err := openai.NewAdapterWithFactory(openai.NewRealProviderFactory())
	if err != nil {
		return fmt.Errorf("create OpenAI adapter: %w", err)
	}
	if err := resolver.Register(openaiImplementation, openaiAdapter); err != nil {
		return fmt.Errorf("register OpenAI implementation: %w", err)
	}

	credentialResolver := execution.NewCredentialServiceResolver(credentialService)
	executor := execution.NewExecutor(
		configurationStore,
		selectionService,
		resolver,
		credentialResolver,
	)

	grpcServer, err := server.NewGRPCServerWithCredentials(executor, address, transportCredentials)
	if err != nil {
		return fmt.Errorf("create AI Module gRPC server: %w", err)
	}

	// The Host control plane is optional, but when enabled it is always a
	// separate mTLS-only listener with an exact Host SPIFFE identity.
	var lifecycleServer *server.CredentialLifecycleGRPCServer
	if lifecycleAddress != "" {
		if credentialProvisioner == nil {
			return fmt.Errorf("private Host management control plane requires Host-backed credential provisioning; legacy credential mode is not permitted")
		}
		payloadService, err := credentiallifecycle.NewPayloadService(credentialService)
		if err != nil {
			return fmt.Errorf("create Host credential lifecycle payload service: %w", err)
		}
		lifecycleServer, err = server.NewCredentialLifecycleGRPCServer(
			payloadService, configurationStore, configurationService, lifecycleAddress, lifecycleTransportCredentials,
		)
		if err != nil {
			return fmt.Errorf("create Host credential lifecycle gRPC server: %w", err)
		}
	}

	serveErr := make(chan error, 2)
	go func() { serveErr <- grpcServer.Serve() }()
	if lifecycleServer != nil {
		go func() { serveErr <- lifecycleServer.Serve() }()
		log.Printf("PRIDE AI Module Host credential lifecycle listener on %s", lifecycleServer.Address())
	}

	log.Printf("PRIDE AI Module listening on %s", grpcServer.Address())
	log.Printf("active AI configuration: %s", activeConfiguration.Ref)
	log.Printf("active implementation: %s", activeConfiguration.ImplementationRef)

	select {
	case <-ctx.Done():
		log.Printf("shutdown signal received")
	case err := <-serveErr:
		if err != nil {
			grpcServer.Stop()
			if lifecycleServer != nil { lifecycleServer.Stop() }
			return fmt.Errorf("AI Module gRPC listener stopped: %w", err)
		}
		return nil
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var shutdownErrors []error
	if err := grpcServer.Shutdown(shutdownCtx); err != nil {
		grpcServer.Stop()
		shutdownErrors = append(shutdownErrors, fmt.Errorf("stop AI SDK gRPC server: %w", err))
	}
	if lifecycleServer != nil {
		if err := lifecycleServer.Shutdown(shutdownCtx); err != nil {
			lifecycleServer.Stop()
			shutdownErrors = append(shutdownErrors, fmt.Errorf("stop Host credential lifecycle gRPC server: %w", err))
		}
	}
	if len(shutdownErrors) != 0 {
		return errors.Join(shutdownErrors...)
	}

	log.Printf("PRIDE AI Module stopped")
	return nil
}

func ensureInitialAIConfiguration(
	ctx context.Context,
	configurations *configuration.SQLiteStore,
	service *configuration.ConfigurationService,
	cleanupCredential bootstrapCredentialCleanup,
) error {
	_, err := configurations.GetActive(ctx)
	if err == nil {
		return nil
	}
	if !errors.Is(err, configuration.ErrConfigurationNotFound) {
		return fmt.Errorf("inspect active AI configuration: %w", err)
	}

	implementationRef := envOrDefault("PRIDE_AI_IMPLEMENTATION", geminiImplementation)

	switch implementationRef {
	case geminiImplementation:
		apiKey := []byte(os.Getenv("GEMINI_API_KEY"))
		defer clear(apiKey)
		if len(apiKey) == 0 {
			return fmt.Errorf(
				"no active AI configuration exists; set GEMINI_API_KEY and PRIDE_AI_GEMINI_MODEL, set PRIDE_AI_IMPLEMENTATION=openai with OPENAI_API_KEY and PRIDE_AI_OPENAI_MODEL, or select PRIDE_AI_IMPLEMENTATION=ollama",
			)
		}
		model := os.Getenv("PRIDE_AI_GEMINI_MODEL")
		if model == "" {
			return fmt.Errorf("PRIDE_AI_GEMINI_MODEL must be set for Gemini first-run bootstrap")
		}
		created, err := service.Create(ctx, configuration.CreateConfigurationRequest{
			Name: "Gemini", Type: "remote", ImplementationRef: geminiImplementation,
			ConnectionParameters: map[string]any{gemini.ConnectionParameterModel: model},
			Secret: apiKey,
		})
		if err != nil {
			return fmt.Errorf("create initial Gemini configuration: %w", err)
		}
		if err := configurations.Select(ctx, created.Ref); err != nil {
			return rollbackInitialConfiguration(
				configurations,
				created,
				fmt.Errorf("select initial Gemini configuration: %w", err),
				cleanupCredential,
			)
		}
		log.Printf("created initial Gemini configuration %s", created.Ref)
		return nil

	case openaiImplementation:
		apiKey := []byte(os.Getenv("OPENAI_API_KEY"))
		defer clear(apiKey)
		if len(apiKey) == 0 {
			return fmt.Errorf("OPENAI_API_KEY must be set when bootstrapping an OpenAI configuration")
		}
		model := os.Getenv("PRIDE_AI_OPENAI_MODEL")
		if model == "" {
			return fmt.Errorf("PRIDE_AI_OPENAI_MODEL must be set for OpenAI first-run bootstrap")
		}
		parameters := map[string]any{openai.ConnectionParameterModel: model}
		if endpoint := os.Getenv("PRIDE_AI_OPENAI_ENDPOINT"); endpoint != "" {
			parameters[openai.ConnectionParameterEndpoint] = endpoint
		}
		created, err := service.Create(ctx, configuration.CreateConfigurationRequest{
			Name: "OpenAI", Type: "remote", ImplementationRef: openaiImplementation,
			ConnectionParameters: parameters,
			Secret: apiKey,
		})
		if err != nil {
			return fmt.Errorf("create initial OpenAI configuration: %w", err)
		}
		if err := configurations.Select(ctx, created.Ref); err != nil {
			return rollbackInitialConfiguration(
				configurations,
				created,
				fmt.Errorf("select initial OpenAI configuration: %w", err),
				cleanupCredential,
			)
		}
		log.Printf("created initial OpenAI configuration %s", created.Ref)
		return nil

	case "ollama":
		model := os.Getenv("PRIDE_AI_OLLAMA_MODEL")
		if model == "" {
			return fmt.Errorf("PRIDE_AI_OLLAMA_MODEL must be set for Ollama first-run bootstrap")
		}
		parameters := map[string]any{ollama.ConnectionParameterModel: model}
		if endpoint := os.Getenv("PRIDE_AI_OLLAMA_ENDPOINT"); endpoint != "" {
			parameters[ollama.ConnectionParameterURL] = endpoint
		}
		created, err := service.Create(ctx, configuration.CreateConfigurationRequest{
			Name: "Ollama", Type: "local", ImplementationRef: "ollama",
			ConnectionParameters: parameters,
		})
		if err != nil {
			return fmt.Errorf("create initial Ollama configuration: %w", err)
		}
		if err := configurations.Select(ctx, created.Ref); err != nil {
			return rollbackInitialConfiguration(
				configurations,
				created,
				fmt.Errorf("select initial Ollama configuration: %w", err),
				cleanupCredential,
			)
		}
		log.Printf("created initial Ollama configuration %s", created.Ref)
		return nil

	default:
		return fmt.Errorf("unsupported PRIDE_AI_IMPLEMENTATION %q; supported values are %q, %q, and %q", implementationRef, geminiImplementation, "ollama", openaiImplementation)
	}
}

func envOrDefault(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func closeWithLog(name string, close func() error) {
	if err := close(); err != nil {
		log.Printf("close %s: %v", name, err)
	}
}
