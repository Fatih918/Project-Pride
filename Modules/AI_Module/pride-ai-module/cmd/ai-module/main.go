package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"pride-ai-module/configuration"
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

	configurationStore, err := configuration.NewSQLiteStore(ctx, dsn)
	if err != nil {
		return fmt.Errorf("open AI configuration database: %w", err)
	}
	defer closeWithLog("AI configuration database", configurationStore.Close)

	encryptedCredentialStore, credentialDatabase, err := credential.NewSQLiteEncryptedStore(
		ctx,
		dsn,
		credential.NewEnvironmentKeySource("PRIDE_AI_CREDENTIAL_ENCRYPTION_KEY"),
	)
	if err != nil {
		return fmt.Errorf("initialize encrypted credential storage: %w", err)
	}
	defer closeWithLog("credential database", credentialDatabase.Close)

	credentialService := credential.NewService(encryptedCredentialStore)
	if err := ensureInitialAIConfiguration(ctx, configurationStore, credentialService); err != nil {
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

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- grpcServer.Serve()
	}()

	log.Printf("PRIDE AI Module listening on %s", grpcServer.Address())
	log.Printf("active AI configuration: %s", activeConfiguration.Ref)
	log.Printf("active implementation: %s", activeConfiguration.ImplementationRef)

	select {
	case <-ctx.Done():
		log.Printf("shutdown signal received")
	case err := <-serveErr:
		if err != nil {
			return fmt.Errorf("AI Module gRPC server stopped: %w", err)
		}
		return nil
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := grpcServer.Shutdown(shutdownCtx); err != nil {
		grpcServer.Stop()
		return fmt.Errorf("gracefully stop AI Module gRPC server: %w", err)
	}

	log.Printf("PRIDE AI Module stopped")
	return nil
}

func ensureInitialAIConfiguration(
	ctx context.Context,
	configurations *configuration.SQLiteStore,
	credentials *credential.Service,
) error {
	_, err := configurations.GetActive(ctx)
	if err == nil {
		return nil
	}
	if !errors.Is(err, configuration.ErrConfigurationNotFound) {
		return fmt.Errorf("inspect active AI configuration: %w", err)
	}

	implementationRef := envOrDefault("PRIDE_AI_IMPLEMENTATION", geminiImplementation)
	service := configuration.NewConfigurationService(configurations, credentials)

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
				credentials,
				created,
				fmt.Errorf("select initial Gemini configuration: %w", err),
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
				credentials,
				created,
				fmt.Errorf("select initial OpenAI configuration: %w", err),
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
				credentials,
				created,
				fmt.Errorf("select initial Ollama configuration: %w", err),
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
