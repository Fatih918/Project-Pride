package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"pride-ai-module/credential"
)

const (
	credentialKeyProviderEnv = "PRIDE_AI_CREDENTIAL_KEY_PROVIDER"
	hostCredentialSocketEnv  = "PRIDE_HOST_CREDENTIAL_KEY_SOCKET"
	hostCredentialUIDEnv     = "PRIDE_HOST_CREDENTIAL_KEY_UID"
	hostCredentialGIDEnv     = "PRIDE_HOST_CREDENTIAL_KEY_GID"
	legacyCredentialKeyEnv   = "PRIDE_AI_CREDENTIAL_ENCRYPTION_KEY"
)

func newEncryptedCredentialStore(
	ctx context.Context,
	dsn string,
) (*credential.EncryptedStore, *credential.SQLiteStore, *credential.HostKeyProvider, error) {
	providerMode := selectedCredentialKeyProviderMode()

	switch providerMode {
	case "host":
		cfg, err := hostKeyProviderConfigFromEnv()
		if err != nil {
			return nil, nil, nil, err
		}
		provider, err := credential.NewHostKeyProvider(ctx, cfg)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("connect to Host credential key service: %w", err)
		}
		store, db, err := credential.NewSQLiteEnvelopeEncryptedStore(ctx, dsn, provider)
		if err != nil {
			_ = provider.Close()
			return nil, nil, nil, fmt.Errorf("initialize Host-backed Envelope v1 credential storage: %w", err)
		}
		return store, db, provider, nil

	case "legacy":
		store, db, err := credential.NewSQLiteEncryptedStore(
			ctx,
			dsn,
			credential.NewEnvironmentKeySource(legacyCredentialKeyEnv),
		)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("initialize explicitly selected legacy credential storage: %w", err)
		}
		return store, db, nil, nil

	default:
		return nil, nil, nil, fmt.Errorf(
			"%s must be either %q or %q, got %q",
			credentialKeyProviderEnv, "host", "legacy", providerMode,
		)
	}
}

func hostKeyProviderConfigFromEnv() (credential.HostKeyProviderConfig, error) {
	socketPath := strings.TrimSpace(os.Getenv(hostCredentialSocketEnv))
	uid, err := parseRequiredUint32Env(hostCredentialUIDEnv)
	if err != nil {
		return credential.HostKeyProviderConfig{}, err
	}
	gid, err := parseRequiredUint32Env(hostCredentialGIDEnv)
	if err != nil {
		return credential.HostKeyProviderConfig{}, err
	}
	return credential.HostKeyProviderConfig{
		UnixSocketPath: socketPath,
		ExpectedHostUID: &uid,
		ExpectedHostGID: &gid,
	}, nil
}

func parseRequiredUint32Env(name string) (uint32, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return 0, fmt.Errorf("%s must be set for the Host credential key provider", name)
	}
	parsed, err := strconv.ParseUint(value, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("%s must be an unsigned 32-bit integer: %w", name, err)
	}
	return uint32(parsed), nil
}

func selectedCredentialKeyProviderMode() string {
	mode := strings.TrimSpace(os.Getenv(credentialKeyProviderEnv))
	if mode == "" {
		return "host"
	}
	return mode
}
