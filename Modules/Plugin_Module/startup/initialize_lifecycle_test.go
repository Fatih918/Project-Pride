package startup

import (
	"context"
	"errors"
	"testing"

	"pride-plugin-module/registry"
)

type lifecycleRecoveryFunc func(context.Context) error

func (f lifecycleRecoveryFunc) Recover(ctx context.Context) error {
	return f(ctx)
}

func TestInitializeWithLifecycleRunsBothRecoveriesBeforeDiscovery(t *testing.T) {
	var order []string
	installation := recoveryFunc(func(context.Context) error {
		order = append(order, "installation")
		return nil
	})
	lifecycle := lifecycleRecoveryFunc(func(context.Context) error {
		order = append(order, "lifecycle")
		return nil
	})
	service, err := InitializeWithLifecycle(context.Background(), installation, lifecycle, registry.NewMemoryRepository())
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if service == nil {
		t.Fatal("expected discovery service")
	}
	if len(order) != 2 || order[0] != "installation" || order[1] != "lifecycle" {
		t.Fatalf("unexpected recovery order: %#v", order)
	}
}

func TestInitializeWithLifecycleFailsClosedWhenLifecycleRecoveryFails(t *testing.T) {
	recoveryErr := errors.New("lifecycle journal unavailable")
	service, err := InitializeWithLifecycle(
		context.Background(),
		recoveryFunc(func(context.Context) error { return nil }),
		lifecycleRecoveryFunc(func(context.Context) error { return recoveryErr }),
		registry.NewMemoryRepository(),
	)
	if !errors.Is(err, recoveryErr) {
		t.Fatalf("expected lifecycle recovery error, got %v", err)
	}
	if service != nil {
		t.Fatal("discovery must not be exposed after lifecycle recovery failure")
	}
}

func TestInitializeWithLifecycleRejectsMissingLifecycleRecoverer(t *testing.T) {
	service, err := InitializeWithLifecycle(context.Background(), recoveryFunc(func(context.Context) error { return nil }), nil, registry.NewMemoryRepository())
	if !errors.Is(err, ErrMissingDependency) {
		t.Fatalf("expected missing dependency error, got %v", err)
	}
	if service != nil {
		t.Fatal("expected nil service")
	}
}


type runtimeReconcilerFunc func(context.Context) error

func (f runtimeReconcilerFunc) Reconcile(ctx context.Context) error { return f(ctx) }

func TestInitializeWithRuntimeReconcilesBeforeExposingDiscovery(t *testing.T) {
	var order []string
	installation := recoveryFunc(func(context.Context) error {
		order = append(order, "installation")
		return nil
	})
	lifecycle := lifecycleRecoveryFunc(func(context.Context) error {
		order = append(order, "lifecycle")
		return nil
	})
	runtime := runtimeReconcilerFunc(func(context.Context) error {
		order = append(order, "runtime")
		return nil
	})
	service, err := InitializeWithRuntime(context.Background(), installation, lifecycle, runtime, registry.NewMemoryRepository())
	if err != nil {
		t.Fatalf("initialize with runtime: %v", err)
	}
	if service == nil {
		t.Fatal("expected discovery service")
	}
	if len(order) != 3 || order[0] != "installation" || order[1] != "lifecycle" || order[2] != "runtime" {
		t.Fatalf("unexpected startup order: %#v", order)
	}
}

func TestInitializeWithRuntimeFailsClosedWhenRuntimeIsAmbiguous(t *testing.T) {
	reconciliationErr := ErrRuntimeReconciliationRequired
	service, err := InitializeWithRuntime(
		context.Background(),
		recoveryFunc(func(context.Context) error { return nil }),
		lifecycleRecoveryFunc(func(context.Context) error { return nil }),
		runtimeReconcilerFunc(func(context.Context) error { return reconciliationErr }),
		registry.NewMemoryRepository(),
	)
	if !errors.Is(err, reconciliationErr) {
		t.Fatalf("expected runtime reconciliation error, got %v", err)
	}
	if service != nil {
		t.Fatal("discovery must not be exposed while runtime state is ambiguous")
	}
}
