package configuration

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestSQLiteStoreSupportsConcurrentReads(t *testing.T) {
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "concurrent-reads.db")

	store, err := NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("NewSQLiteStore(): %v", err)
	}
	defer store.Close()

	configurations := []AIConfiguration{
		{
			Ref:               "config_concurrent_a",
			Name:              "concurrent-a",
			Type:              "test",
			ImplementationRef: "test.a",
			ConnectionParameters: map[string]any{
				"model": "model-a",
			},
		},
		{
			Ref:               "config_concurrent_b",
			Name:              "concurrent-b",
			Type:              "test",
			ImplementationRef: "test.b",
			ConnectionParameters: map[string]any{
				"model": "model-b",
			},
		},
	}

	for _, configuration := range configurations {
		if err := store.Create(ctx, configuration); err != nil {
			t.Fatalf("Create(%q): %v", configuration.Ref, err)
		}
	}
	if err := store.Select(ctx, configurations[0].Ref); err != nil {
		t.Fatalf("Select(%q): %v", configurations[0].Ref, err)
	}

	const (
		workers        = 16
		readsPerWorker = 25
	)

	errors := make(chan error, workers)
	var wait sync.WaitGroup
	wait.Add(workers)

	for worker := 0; worker < workers; worker++ {
		go func() {
			defer wait.Done()

			for read := 0; read < readsPerWorker; read++ {
				active, err := store.GetActive(ctx)
				if err != nil {
					errors <- err
					return
				}
				if active.Ref != configurations[0].Ref {
					errors <- fmt.Errorf("active reference = %q, want %q", active.Ref, configurations[0].Ref)
					return
				}

				for _, expected := range configurations {
					actual, err := store.GetByRef(ctx, expected.Ref)
					if err != nil {
						errors <- err
						return
					}
					if actual.Ref != expected.Ref {
						errors <- fmt.Errorf("configuration reference = %q, want %q", actual.Ref, expected.Ref)
						return
					}
					if actual.ConnectionParameters["model"] != expected.ConnectionParameters["model"] {
						errors <- fmt.Errorf("configuration %q model = %v, want %v", actual.Ref, actual.ConnectionParameters["model"], expected.ConnectionParameters["model"])
						return
					}
				}
			}
		}()
	}

	wait.Wait()
	close(errors)

	for err := range errors {
		t.Errorf("concurrent SQLite read failed: %v", err)
	}
}

func TestSQLiteStoreWaitsForWriteLockAcrossInstances(t *testing.T) {
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "cross-instance-lock.db")

	first, err := NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("open first store: %v", err)
	}
	defer first.Close()

	second, err := NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("open second store: %v", err)
	}
	defer second.Close()

	tx, err := first.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin first transaction: %v", err)
	}
	defer tx.Rollback()

	_, err = tx.ExecContext(ctx, `
	INSERT INTO ai_configurations (
		ref, name, type, implementation_ref, connection_parameters, credential_ref, enabled
	) VALUES (?, ?, ?, ?, ?, ?, ?);
	`, "config_lock_holder", "lock holder", "test", "test.concurrent", []byte("{}"), nil, 0)
	if err != nil {
		t.Fatalf("acquire write lock: %v", err)
	}

	started := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		close(started)
		result <- second.Create(ctx, AIConfiguration{
			Ref:               "config_waiting_writer",
			Name:              "waiting writer",
			Type:              "test",
			ImplementationRef: "test.concurrent",
		})
	}()
	<-started

	// Keep the first transaction open long enough for the second instance to
	// encounter the lock, then release it well inside the configured timeout.
	time.Sleep(150 * time.Millisecond)
	if err := tx.Commit(); err != nil {
		t.Fatalf("release first write transaction: %v", err)
	}

	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("second instance Create() should wait for the lock: %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("second instance Create() did not finish within the busy-timeout bound")
	}

	created, err := first.GetByRef(ctx, "config_waiting_writer")
	if err != nil {
		t.Fatalf("read configuration created by second instance: %v", err)
	}
	if created.Ref != "config_waiting_writer" {
		t.Fatalf("created ref = %q, want config_waiting_writer", created.Ref)
	}
}

func TestWithBusyTimeoutPreservesExistingQuery(t *testing.T) {
	got := withBusyTimeout("file:config.db?mode=rwc", 5000)
	want := "file:config.db?mode=rwc&_pragma=busy_timeout(5000)"
	if got != want {
		t.Fatalf("withBusyTimeout() = %q, want %q", got, want)
	}
}

func TestWithBusyTimeoutAddsQueryToPlainPath(t *testing.T) {
	got := withBusyTimeout("config.db", 5000)
	want := "config.db?_pragma=busy_timeout(5000)"
	if got != want {
		t.Fatalf("withBusyTimeout() = %q, want %q", got, want)
	}
}
