package configuration

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSQLiteStoreMigratesLegacyConfigurationSchema(t *testing.T) {
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "legacy-configuration.db")

	legacyDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}

	const legacySchema = `
	CREATE TABLE ai_configurations (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		ref TEXT NOT NULL,
		name TEXT NOT NULL,
		type TEXT NOT NULL,
		implementation_ref TEXT NOT NULL,
		connection_parameters BLOB,
		credential_ref TEXT,
		enabled INTEGER NOT NULL
	);
	`
	if _, err := legacyDB.ExecContext(ctx, legacySchema); err != nil {
		_ = legacyDB.Close()
		t.Fatalf("create legacy schema: %v", err)
	}

	const insertLegacyConfiguration = `
	INSERT INTO ai_configurations (
		id, ref, name, type, implementation_ref,
		connection_parameters, credential_ref, enabled
	) VALUES (1, ?, ?, ?, ?, ?, ?, ?);
	`
	_, err = legacyDB.ExecContext(
		ctx,
		insertLegacyConfiguration,
		"config_legacy",
		"legacy configuration",
		"gemini",
		"gemini.generate",
		[]byte(`{"model":"gemini-legacy","temperature":0.2}`),
		"credential_legacy",
		1,
	)
	if err != nil {
		_ = legacyDB.Close()
		t.Fatalf("insert legacy configuration: %v", err)
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	store, err := NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("NewSQLiteStore() should migrate the legacy schema: %v", err)
	}

	active, err := store.GetActive(ctx)
	if err != nil {
		_ = store.Close()
		t.Fatalf("GetActive() after migration: %v", err)
	}
	if active.Ref != "config_legacy" {
		_ = store.Close()
		t.Fatalf("active ref = %q, want config_legacy", active.Ref)
	}
	if !active.Enabled {
		_ = store.Close()
		t.Fatal("migrated active configuration must remain enabled")
	}
	if active.ImplementationRef != "gemini.generate" {
		_ = store.Close()
		t.Fatalf("implementation ref = %q, want gemini.generate", active.ImplementationRef)
	}
	if active.CredentialRef != "credential_legacy" {
		_ = store.Close()
		t.Fatalf("credential ref = %q, want credential_legacy", active.CredentialRef)
	}
	if active.ConnectionParameters["model"] != "gemini-legacy" {
		_ = store.Close()
		t.Fatalf("migrated model = %v, want gemini-legacy", active.ConnectionParameters["model"])
	}
	if active.ConnectionParameters["temperature"] != 0.2 {
		_ = store.Close()
		t.Fatalf("migrated temperature = %v, want 0.2", active.ConnectionParameters["temperature"])
	}

	if exists, err := store.tableExists(ctx, "ai_configurations_legacy"); err != nil {
		_ = store.Close()
		t.Fatalf("check legacy table: %v", err)
	} else if exists {
		_ = store.Close()
		t.Fatal("legacy table must be removed after successful migration")
	}

	if err := store.Close(); err != nil {
		t.Fatalf("close migrated store: %v", err)
	}

	reopened, err := NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("reopen migrated database: %v", err)
	}
	defer reopened.Close()

	reopenedActive, err := reopened.GetActive(ctx)
	if err != nil {
		t.Fatalf("GetActive() after reopening migrated database: %v", err)
	}
	if reopenedActive.Ref != active.Ref || !reopenedActive.Enabled {
		t.Fatalf("reopened active configuration = %+v, want migrated active configuration", reopenedActive)
	}
}

func TestSQLiteStoreRejectsCorruptDatabase(t *testing.T) {
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "corrupt-configuration.db")

	if err := os.WriteFile(dsn, []byte("this is not a SQLite database"), 0o600); err != nil {
		t.Fatalf("write corrupt database fixture: %v", err)
	}

	store, err := NewSQLiteStore(ctx, dsn)
	if err == nil {
		if store != nil {
			_ = store.Close()
		}
		t.Fatal("NewSQLiteStore() must fail closed for a corrupt database")
	}
	if store != nil {
		_ = store.Close()
		t.Fatal("NewSQLiteStore() returned a store for a corrupt database")
	}
}

func TestSQLiteStoreRejectsCorruptPersistedConfiguration(t *testing.T) {
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "corrupt-configuration-row.db")

	store, err := NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("NewSQLiteStore(): %v", err)
	}
	if err := store.Create(ctx, AIConfiguration{
		Ref:                  "config_corrupt_row",
		Name:                 "corrupt row",
		Type:                 "test",
		ImplementationRef:    "test.implementation",
		ConnectionParameters: map[string]any{"model": "valid-model"},
	}); err != nil {
		_ = store.Close()
		t.Fatalf("create configuration fixture: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close fixture store: %v", err)
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open database for corruption fixture: %v", err)
	}
	_, err = db.ExecContext(
		ctx,
		"UPDATE ai_configurations SET connection_parameters = ? WHERE ref = ?",
		[]byte("not-json"),
		"config_corrupt_row",
	)
	if err != nil {
		_ = db.Close()
		t.Fatalf("corrupt persisted connection parameters: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close corrupted database fixture: %v", err)
	}

	reopened, err := NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("reopen database with corrupt row: %v", err)
	}
	defer reopened.Close()

	_, err = reopened.GetByRef(ctx, "config_corrupt_row")
	if err == nil {
		t.Fatal("GetByRef() must fail for malformed persisted connection parameters")
	}
	if errors.Is(err, ErrConfigurationRefNotFound) {
		t.Fatalf("malformed persisted configuration must not be reported as missing: %v", err)
	}
}
