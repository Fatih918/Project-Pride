//go:build linux

package linux

import (
	"errors"
	"testing"
)

func TestPayloadBrokerRecoveryProcessConfigValidatesRequiredTrustedPaths(t *testing.T) {
	config := PayloadBrokerRecoveryProcessConfig{
		Version: 1, DatabasePath: "/var/lib/pride/plugin-runtime.sqlite",
		CgroupRoot: "/sys/fs/cgroup", HostUnit: "pride-host.service",
		LockPath: "/var/lib/pride/Plugin_Storage/startup-recovery.lock",
	}
	if err := config.Validate(); err != nil {
		t.Fatalf("valid recovery config rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*PayloadBrokerRecoveryProcessConfig)
	}{
		{"unsupported-version", func(c *PayloadBrokerRecoveryProcessConfig) { c.Version = 2 }},
		{"relative-database", func(c *PayloadBrokerRecoveryProcessConfig) { c.DatabasePath = "runtime.db" }},
		{"root-cgroup", func(c *PayloadBrokerRecoveryProcessConfig) { c.CgroupRoot = "/" }},
		{"invalid-unit", func(c *PayloadBrokerRecoveryProcessConfig) { c.HostUnit = "../host.service" }},
		{"relative-lock", func(c *PayloadBrokerRecoveryProcessConfig) { c.LockPath = "lock" }},
		{"database-lock-alias", func(c *PayloadBrokerRecoveryProcessConfig) { c.LockPath = c.DatabasePath }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			candidate := config
			tc.mutate(&candidate)
			if err := candidate.Validate(); !errors.Is(err, ErrPayloadBrokerRecoveryProcess) {
				t.Fatalf("expected invalid recovery config, got %v", err)
			}
		})
	}
}
