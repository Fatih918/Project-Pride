package configuration

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

func TestSQLiteStoreSupportsConcurrentCreates(t *testing.T) {
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "concurrent-creates.db")

	store, err := NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("NewSQLiteStore(): %v", err)
	}
	defer store.Close()

	const (
		workers             = 12
		createsPerWorker    = 10
		expectedConfigurations = workers * createsPerWorker
	)

	errors := make(chan error, expectedConfigurations)
	var wait sync.WaitGroup
	wait.Add(workers)

	for worker := 0; worker < workers; worker++ {
		worker := worker
		go func() {
			defer wait.Done()

			for index := 0; index < createsPerWorker; index++ {
				ref := fmt.Sprintf("config_writer_%02d_%02d", worker, index)
				configuration := AIConfiguration{
					Ref:               ref,
					Name:              ref,
					Type:              "test",
					ImplementationRef: "test.concurrent",
					ConnectionParameters: map[string]any{
						"writer": worker,
						"index":  index,
					},
				}
				if err := store.Create(ctx, configuration); err != nil {
					errors <- fmt.Errorf("Create(%q): %w", ref, err)
					return
				}
			}
		}()
	}

	wait.Wait()
	close(errors)

	for err := range errors {
		t.Errorf("concurrent create failed: %v", err)
	}

	for worker := 0; worker < workers; worker++ {
		for index := 0; index < createsPerWorker; index++ {
			ref := fmt.Sprintf("config_writer_%02d_%02d", worker, index)
			actual, err := store.GetByRef(ctx, ref)
			if err != nil {
				t.Errorf("GetByRef(%q) after concurrent create: %v", ref, err)
				continue
			}
			if actual.ConnectionParameters["writer"] != float64(worker) {
				t.Errorf("configuration %q writer = %v, want %d", ref, actual.ConnectionParameters["writer"], worker)
			}
			if actual.ConnectionParameters["index"] != float64(index) {
				t.Errorf("configuration %q index = %v, want %d", ref, actual.ConnectionParameters["index"], index)
			}
		}
	}
}

func TestSQLiteStoreSupportsConcurrentSelectionWrites(t *testing.T) {
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "concurrent-selection.db")

	store, err := NewSQLiteStore(ctx, dsn)
	if err != nil {
		t.Fatalf("NewSQLiteStore(): %v", err)
	}
	defer store.Close()

	const (
		workers              = 8
		selectionsPerWorker  = 10
	)

	configurations := make([]AIConfiguration, workers)
	for index := range configurations {
		ref := fmt.Sprintf("config_select_%02d", index)
		configurations[index] = AIConfiguration{
			Ref:               ref,
			Name:              ref,
			Type:              "test",
			ImplementationRef: "test.concurrent",
		}
		if err := store.Create(ctx, configurations[index]); err != nil {
			t.Fatalf("Create(%q): %v", ref, err)
		}
	}

	errors := make(chan error, workers)
	var wait sync.WaitGroup
	wait.Add(workers)

	for worker := range configurations {
		worker := worker
		go func() {
			defer wait.Done()

			for index := 0; index < selectionsPerWorker; index++ {
				ref := configurations[worker].Ref
				if err := store.Select(ctx, ref); err != nil {
					errors <- fmt.Errorf("Select(%q): %w", ref, err)
					return
				}
			}
		}()
	}

	wait.Wait()
	close(errors)

	for err := range errors {
		t.Errorf("concurrent selection failed: %v", err)
	}

	active, err := store.GetActive(ctx)
	if err != nil {
		t.Fatalf("GetActive() after concurrent selection: %v", err)
	}

	enabledCount := 0
	for _, expected := range configurations {
		actual, err := store.GetByRef(ctx, expected.Ref)
		if err != nil {
			t.Errorf("GetByRef(%q): %v", expected.Ref, err)
			continue
		}
		if actual.Enabled {
			enabledCount++
			if actual.Ref != active.Ref {
				t.Errorf("enabled configuration %q differs from active reference %q", actual.Ref, active.Ref)
			}
		}
	}
	if enabledCount != 1 {
		t.Errorf("enabled configuration count = %d, want exactly one", enabledCount)
	}
}
