package main

import (
	"testing"
)

func TestHostKeyProviderConfigFromEnvRequiresPinnedPeerIdentity(t *testing.T) {
	t.Setenv(hostCredentialSocketEnv, "/run/pride/credential-key.sock")
	t.Setenv(hostCredentialUIDEnv, "")
	t.Setenv(hostCredentialGIDEnv, "2000")
	if _, err := hostKeyProviderConfigFromEnv(); err == nil {
		t.Fatal("missing expected Host UID was accepted")
	}

	t.Setenv(hostCredentialUIDEnv, "1000")
	t.Setenv(hostCredentialGIDEnv, "not-a-number")
	if _, err := hostKeyProviderConfigFromEnv(); err == nil {
		t.Fatal("invalid expected Host GID was accepted")
	}

	t.Setenv(hostCredentialGIDEnv, "2000")
	cfg, err := hostKeyProviderConfigFromEnv()
	if err != nil {
		t.Fatalf("valid Host key provider config rejected: %v", err)
	}
	if cfg.UnixSocketPath != "/run/pride/credential-key.sock" ||
		cfg.ExpectedHostUID == nil || *cfg.ExpectedHostUID != 1000 ||
		cfg.ExpectedHostGID == nil || *cfg.ExpectedHostGID != 2000 {
		t.Fatalf("unexpected Host key provider config: %#v", cfg)
	}
}

func TestCredentialKeyProviderModeDefaultsToHost(t *testing.T) {
	t.Setenv(credentialKeyProviderEnv, "")
	if got := selectedCredentialKeyProviderMode(); got != "host" {
		t.Fatalf("selected provider mode = %q, want host", got)
	}
}

func TestCredentialKeyProviderModeDoesNotTreatUnknownAsLegacy(t *testing.T) {
	t.Setenv(credentialKeyProviderEnv, "automatic")
	if got := selectedCredentialKeyProviderMode(); got != "automatic" {
		t.Fatalf("selected provider mode = %q, want automatic", got)
	}
}
