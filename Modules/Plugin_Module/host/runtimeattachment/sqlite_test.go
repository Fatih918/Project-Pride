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
	second := testRecord(StatePreparing, 2)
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

func TestSQLiteRepositoryMigratesV1PreservingAttachmentEvidence(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	statements := []string{
		`CREATE TABLE host_runtime_attachment_schema (singleton INTEGER PRIMARY KEY CHECK(singleton=1), version INTEGER NOT NULL CHECK(version>0))`,
		`INSERT INTO host_runtime_attachment_schema(singleton, version) VALUES(1, 1)`,
		`CREATE TABLE host_runtime_attachments (
			instance_id TEXT PRIMARY KEY NOT NULL, plugin_id TEXT NOT NULL, plugin_version TEXT NOT NULL,
			artifact_sha256 TEXT NOT NULL, state TEXT NOT NULL, generation INTEGER NOT NULL,
			platform TEXT NOT NULL, host_session_id TEXT NOT NULL, process_pid INTEGER,
			process_generation TEXT, os_identity TEXT, executable_identity TEXT,
			workspace_locator TEXT NOT NULL, endpoint_locator TEXT NOT NULL, launch_operation_id TEXT NOT NULL,
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL
		)`,
		`INSERT INTO host_runtime_attachments VALUES (
			'instance-01','io.example.worker','1.2.3','aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
			'PREPARING',7,'linux','host-session-01',NULL,NULL,NULL,NULL,
			'/private/runtime/instance-01','/private/runtime/instance-01/control.sock','operation-01',
			'2026-11-29T12:00:00Z','2026-11-29T12:00:00Z'
		)`,
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	repo, err := NewSQLiteRepository(ctx, db)
	if err != nil {
		t.Fatalf("migrate v1: %v", err)
	}
	got, err := repo.Get(ctx, "instance-01")
	if err != nil {
		t.Fatal(err)
	}
	if got.AttachmentGeneration != 7 || got.Revision != 1 ||
		got.Identity.PluginID != "io.example.worker" || got.WorkspaceLocator != "/private/runtime/instance-01" ||
		got.EndpointLocator != "/private/runtime/instance-01/control.sock" || got.LaunchOperationID != "operation-01" ||
		got.CreatedAt.Format(time.RFC3339Nano) != "2026-11-29T12:00:00Z" {
		t.Fatalf("migration did not preserve attachment evidence: %#v", got)
	}
	var version int
	if err := db.QueryRowContext(ctx, "SELECT version FROM host_runtime_attachment_schema WHERE singleton=1").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 2 {
		t.Fatalf("schema version = %d, want 2", version)
	}
}

func TestSQLiteRepositoryAllocatesMonotonicAttachmentGenerations(t *testing.T) {
	repo, db := testRepository(t)
	defer db.Close()
	ctx := context.Background()
	first := testRecord(StatePreparing, 1)
	if err := repo.Create(ctx, first); err != nil {
		t.Fatal(err)
	}
	released := testRecord(StateReleased, 1)
	released.Revision = 2
	released.UpdatedAt = first.UpdatedAt.Add(time.Second)
	if err := repo.CompareAndSwap(ctx, released, 1); err != nil {
		t.Fatal(err)
	}

	second := testRecord(StatePreparing, 2)
	second.Identity.InstanceID = "instance-02"
	second.LaunchOperationID = "operation-02"
	if err := repo.Create(ctx, second); err != nil {
		t.Fatalf("create next logical attachment: %v", err)
	}
	got, err := repo.Get(ctx, "instance-02")
	if err != nil {
		t.Fatal(err)
	}
	if got.AttachmentGeneration != 2 || got.Revision != 1 {
		t.Fatalf("new attachment = generation %d revision %d, want 2/1", got.AttachmentGeneration, got.Revision)
	}
}

func TestSQLiteRepositoryRejectsAttachmentGenerationMutation(t *testing.T) {
	repo, db := testRepository(t)
	defer db.Close()
	ctx := context.Background()
	initial := testRecord(StatePreparing, 1)
	if err := repo.Create(ctx, initial); err != nil {
		t.Fatal(err)
	}
	next := testRecord(StateUnknown, 2)
	next.Revision = 2
	next.UpdatedAt = initial.UpdatedAt.Add(time.Second)
	if err := repo.CompareAndSwap(ctx, next, 1); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("generation mutation error = %v, want ErrInvalidTransition", err)
	}
}
