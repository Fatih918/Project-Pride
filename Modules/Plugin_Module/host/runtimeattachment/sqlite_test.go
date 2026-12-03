package runtimeattachment

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func testRepository(t *testing.T) (*SQLiteRepository, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	repo, err := NewSQLiteRepository(context.Background(), db)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	return repo, db
}

func testRecord(state string, generation int64) Record {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	return Record{
		Identity: RuntimeIdentity{
			InstanceID: "instance-01", PluginID: "io.example.worker",
			PluginVersion:  "1.2.3",
			ArtifactSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
		State: state, AttachmentGeneration: generation, Revision: 1, Platform: "linux",
		HostSessionID:     "host-session-01",
		WorkspaceLocator:  "/private/runtime/instance-01",
		EndpointLocator:   "/private/runtime/instance-01/control.sock",
		LaunchOperationID: "operation-01",
		CreatedAt:         now, UpdatedAt: now,
	}
}

func TestSQLiteRepositoryCreateAndCompareAndSwap(t *testing.T) {
	repo, db := testRepository(t)
	defer db.Close()
	ctx := context.Background()

	preparing := testRecord(StatePreparing, 1)
	if err := repo.Create(ctx, preparing); err != nil {
		t.Fatal(err)
	}

	spawned := testRecord(StateSpawned, 1)
	spawned.Revision = 2
	spawned.Process = ProcessLocator{
		PID: 4321, ProcessGeneration: "start-seq-77",
		OSIdentity: "uid:1000", ExecutableIdentity: "sha256:bbbbbbbbbbbbbbbb",
	}
	spawned.UpdatedAt = preparing.UpdatedAt.Add(time.Second)
	if err := repo.CompareAndSwap(ctx, spawned, 1); err != nil {
		t.Fatal(err)
	}

	got, err := repo.Get(ctx, preparing.Identity.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateSpawned || got.AttachmentGeneration != 1 || got.Revision != 2 || got.Process.PID != 4321 {
		t.Fatalf("unexpected persisted attachment: %#v", got)
	}
	if err := repo.CompareAndSwap(ctx, spawned, 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected revision conflict, got %v", err)
	}
}

func TestSQLiteRepositoryRejectsSecondActiveRuntimeForPlugin(t *testing.T) {
	repo, db := testRepository(t)
	defer db.Close()
	ctx := context.Background()
	first := testRecord(StatePreparing, 1)
	if err := repo.Create(ctx, first); err != nil {
		t.Fatal(err)
	}
	second := testRecord(StatePreparing, 1)
	second.Identity.InstanceID = "instance-02"
	second.LaunchOperationID = "operation-02"
	if err := repo.Create(ctx, second); err == nil {
		t.Fatal("expected unique active Plugin constraint")
	}
}

func TestSQLiteRepositoryListsBoundedActiveRecords(t *testing.T) {
	repo, db := testRepository(t)
	defer db.Close()
	ctx := context.Background()
	record := testRecord(StatePreparing, 1)
	if err := repo.Create(ctx, record); err != nil {
		t.Fatal(err)
	}
	records, err := repo.ListActive(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Identity != record.Identity {
		t.Fatalf("unexpected active records: %#v", records)
	}
	if _, err := repo.ListActive(ctx, MaxActiveRecords+1); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("expected bounded list limit error, got %v", err)
	}
}

func TestSQLiteRepositoryUnknownStateMayHaveNoProcessLocator(t *testing.T) {
	repo, db := testRepository(t)
	defer db.Close()
	ctx := context.Background()
	preparing := testRecord(StatePreparing, 1)
	if err := repo.Create(ctx, preparing); err != nil {
		t.Fatal(err)
	}
	unknown := testRecord(StateUnknown, 1)
	unknown.Revision = 2
	unknown.UpdatedAt = preparing.UpdatedAt.Add(time.Second)
	if err := repo.CompareAndSwap(ctx, unknown, 1); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteRepositoryRejectsNewerSchema(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE host_runtime_attachment_schema (
		singleton INTEGER PRIMARY KEY CHECK(singleton = 1), version INTEGER NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO host_runtime_attachment_schema(singleton, version) VALUES(1, 99)"); err != nil {
		t.Fatal(err)
	}
	_, err = NewSQLiteRepository(context.Background(), db)
	if !errors.Is(err, ErrSchemaVersion) {
		t.Fatalf("expected schema version error, got %v", err)
	}
}
