package configuration

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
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
