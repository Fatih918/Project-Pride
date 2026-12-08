//go:build linux

package startup

import (
	"context"
	"errors"
	"reflect"
	"testing"

	containmentlinux "pride-plugin-module/host/containment/linux"
	"pride-plugin-module/registry"
)

func verifiedSystemdPlacement() containmentlinux.SystemdHostControlPlacement {
	return containmentlinux.SystemdHostControlPlacement{
		UnitName:             "pride-host.service",
		ServiceRoot:          "/sys/fs/cgroup/system.slice/pride-host.service",
		HostControl:          "/sys/fs/cgroup/system.slice/pride-host.service/host-control",
		HostPID:              1234,
		PlacementVerified:    true,
		ControllersEnabled:   true,
		EnabledControllers:   []string{"cpu", "memory", "pids", "io"},
		ActivationAuthorized: false,
	}
}

func TestSystemdStartupPlacesHostBeforeAnyPluginRecovery(t *testing.T) {
	var order []string
	place := func(context.Context) (containmentlinux.SystemdHostControlPlacement, error) {
		order = append(order, "placement")
		return verifiedSystemdPlacement(), nil
	}
	installation := recoveryFunc(func(context.Context) error {
		order = append(order, "installation")
		return nil
	})
	lifecycle := lifecycleRecoveryFunc(func(context.Context) error {
		order = append(order, "lifecycle")
		return nil
	})
	attachments := runtimeReconcilerFunc(func(context.Context) error {
		order = append(order, "attachments")
		return nil
	})
	runtime := runtimeReconcilerFunc(func(context.Context) error {
		order = append(order, "runtime")
		return nil
	})

	service, placement, err := initializeSystemdHostWithRuntimeAttachmentRecovery(
		context.Background(), installation, lifecycle, attachments, runtime,
		registry.NewMemoryRepository(), place,
	)
	if err != nil {
		t.Fatalf("initialize systemd Host: %v", err)
	}
	if service == nil {
		t.Fatal("expected discovery service")
	}
	if !placement.PlacementVerified || placement.ActivationAuthorized {
		t.Fatalf("unexpected placement result: %+v", placement)
	}
	want := []string{"placement", "installation", "lifecycle", "attachments", "runtime"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("startup order = %#v, want %#v", order, want)
	}
}

func TestSystemdStartupFailsClosedWhenPlacementFails(t *testing.T) {
	placementErr := errors.New("systemd unit is not delegated")
	var recoveryCalled bool
	recoverer := recoveryFunc(func(context.Context) error {
		recoveryCalled = true
		return nil
	})
	service, placement, err := initializeSystemdHostWithRuntimeAttachmentRecovery(
		context.Background(), recoverer,
		lifecycleRecoveryFunc(func(context.Context) error {
			recoveryCalled = true
			return nil
		}),
		runtimeReconcilerFunc(func(context.Context) error {
			recoveryCalled = true
			return nil
		}),
		runtimeReconcilerFunc(func(context.Context) error {
			recoveryCalled = true
			return nil
		}),
		registry.NewMemoryRepository(),
		func(context.Context) (containmentlinux.SystemdHostControlPlacement, error) {
			return containmentlinux.SystemdHostControlPlacement{}, placementErr
		},
	)
	if !errors.Is(err, ErrSystemdHostPlacementRequired) {
		t.Fatalf("expected placement gate error, got %v", err)
	}
	if service != nil {
		t.Fatal("discovery must remain unavailable")
	}
	if placement.PlacementVerified {
		t.Fatal("failed placement must not return verified evidence")
	}
	if recoveryCalled {
		t.Fatal("no Plugin recovery may run before Host placement")
	}
}

func TestSystemdStartupRejectsUnverifiedOrAuthorizingPlacement(t *testing.T) {
	for _, mutate := range []func(*containmentlinux.SystemdHostControlPlacement){
		func(p *containmentlinux.SystemdHostControlPlacement) { p.PlacementVerified = false },
		func(p *containmentlinux.SystemdHostControlPlacement) { p.ControllersEnabled = false },
		func(p *containmentlinux.SystemdHostControlPlacement) { p.EnabledControllers = nil },
		func(p *containmentlinux.SystemdHostControlPlacement) { p.ActivationAuthorized = true },
		func(p *containmentlinux.SystemdHostControlPlacement) { p.HostPID = 0 },
	} {
		placement := verifiedSystemdPlacement()
		mutate(&placement)
		called := false
		service, _, err := initializeSystemdHostWithRuntimeAttachmentRecovery(
			context.Background(),
			recoveryFunc(func(context.Context) error {
				called = true
				return nil
			}),
			lifecycleRecoveryFunc(func(context.Context) error {
				called = true
				return nil
			}),
			runtimeReconcilerFunc(func(context.Context) error {
				called = true
				return nil
			}),
			runtimeReconcilerFunc(func(context.Context) error {
				called = true
				return nil
			}),
			registry.NewMemoryRepository(),
			func(context.Context) (containmentlinux.SystemdHostControlPlacement, error) {
				return placement, nil
			},
		)
		if !errors.Is(err, ErrSystemdHostPlacementRequired) {
			t.Fatalf("expected fail-closed placement validation, got %v", err)
		}
		if service != nil || called {
			t.Fatal("invalid placement must not expose discovery or run recovery")
		}
	}
}

func TestSystemdStartupHonorsCancellationBeforePlacement(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	service, _, err := initializeSystemdHostWithRuntimeAttachmentRecovery(
		ctx,
		recoveryFunc(func(context.Context) error { return nil }),
		lifecycleRecoveryFunc(func(context.Context) error { return nil }),
		runtimeReconcilerFunc(func(context.Context) error { return nil }),
		runtimeReconcilerFunc(func(context.Context) error { return nil }),
		registry.NewMemoryRepository(),
		func(context.Context) (containmentlinux.SystemdHostControlPlacement, error) {
			called = true
			return verifiedSystemdPlacement(), nil
		},
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if service != nil || called {
		t.Fatal("canceled startup must not place Host or expose discovery")
	}
}

func TestSystemdStartupPublishesFreshBrokerSessionAfterRecoveryBeforeDiscovery(t *testing.T) {
	var order []string
	place := func(context.Context) (containmentlinux.SystemdHostControlPlacement, error) {
		order = append(order, "placement")
		return verifiedSystemdPlacement(), nil
	}
	installation := recoveryFunc(func(context.Context) error { order = append(order, "installation"); return nil })
	lifecycle := lifecycleRecoveryFunc(func(context.Context) error { order = append(order, "lifecycle"); return nil })
	attachments := runtimeReconcilerFunc(func(context.Context) error { order = append(order, "attachments"); return nil })
	runtime := runtimeReconcilerFunc(func(context.Context) error { order = append(order, "runtime"); return nil })
	brokerStart := func(context.Context) error { order = append(order, "broker-session"); return nil }

	service, placement, err := initializeSystemdHostWithPayloadBrokerRuntime(
		context.Background(), installation, lifecycle, attachments, runtime,
		registry.NewMemoryRepository(), place, brokerStart,
	)
	if err != nil {
		t.Fatalf("initialize systemd Host with broker session: %v", err)
	}
	if service == nil || !placement.PlacementVerified || placement.ActivationAuthorized {
		t.Fatalf("service/placement = %v/%+v", service, placement)
	}
	want := []string{"placement", "installation", "lifecycle", "attachments", "runtime", "broker-session"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("startup order = %#v, want %#v", order, want)
	}
}

func TestSystemdStartupFailsClosedWhenFreshBrokerSessionPublicationFails(t *testing.T) {
	brokerErr := errors.New("broker session file publication failed")
	var discoveryShouldRemainHidden bool
	service, placement, err := initializeSystemdHostWithPayloadBrokerRuntime(
		context.Background(),
		recoveryFunc(func(context.Context) error { return nil }),
		lifecycleRecoveryFunc(func(context.Context) error { return nil }),
		runtimeReconcilerFunc(func(context.Context) error { return nil }),
		runtimeReconcilerFunc(func(context.Context) error { return nil }),
		registry.NewMemoryRepository(),
		func(context.Context) (containmentlinux.SystemdHostControlPlacement, error) {
			return verifiedSystemdPlacement(), nil
		},
		func(context.Context) error { discoveryShouldRemainHidden = true; return brokerErr },
	)
	if !errors.Is(err, brokerErr) {
		t.Fatalf("startup error = %v, want broker publication failure", err)
	}
	if service != nil || placement.PlacementVerified || !discoveryShouldRemainHidden {
		t.Fatalf("service/placement/start callback = %v/%+v/%v; startup must fail closed", service, placement, discoveryShouldRemainHidden)
	}
}

func TestSystemdStartupDoesNotStartBrokerSessionWhenRecoveryFails(t *testing.T) {
	installationErr := errors.New("installation recovery failed")
	brokerStarted := false
	service, _, err := initializeSystemdHostWithPayloadBrokerRuntime(
		context.Background(),
		recoveryFunc(func(context.Context) error { return installationErr }),
		lifecycleRecoveryFunc(func(context.Context) error { return nil }),
		runtimeReconcilerFunc(func(context.Context) error { return nil }),
		runtimeReconcilerFunc(func(context.Context) error { return nil }),
		registry.NewMemoryRepository(),
		func(context.Context) (containmentlinux.SystemdHostControlPlacement, error) {
			return verifiedSystemdPlacement(), nil
		},
		func(context.Context) error { brokerStarted = true; return nil },
	)
	if !errors.Is(err, installationErr) || service != nil || brokerStarted {
		t.Fatalf("error/service/brokerStarted = %v/%v/%v; expected recovery failure before broker start", err, service, brokerStarted)
	}
}

type identityStartupFunc func(context.Context) error

func (f identityStartupFunc) ReconcileForStartup(ctx context.Context) error {
	return f(ctx)
}

func TestSystemdStartupReconcilesOSIdentitiesBeforeFreshBrokerSession(t *testing.T) {
	var order []string
	place := func(context.Context) (containmentlinux.SystemdHostControlPlacement, error) {
		order = append(order, "placement")
		return verifiedSystemdPlacement(), nil
	}
	installation := recoveryFunc(func(context.Context) error { order = append(order, "installation"); return nil })
	lifecycle := lifecycleRecoveryFunc(func(context.Context) error { order = append(order, "lifecycle"); return nil })
	attachments := runtimeReconcilerFunc(func(context.Context) error { order = append(order, "attachments"); return nil })
	runtime := runtimeReconcilerFunc(func(context.Context) error { order = append(order, "runtime"); return nil })
	identities := identityStartupFunc(func(context.Context) error { order = append(order, "identities"); return nil })
	broker := func(context.Context) error { order = append(order, "broker-session"); return nil }

	service, placement, err := initializeSystemdHostWithPayloadBrokerRuntimeAndIdentity(
		context.Background(), installation, lifecycle, attachments, runtime,
		registry.NewMemoryRepository(), place, identities.ReconcileForStartup, broker,
	)
	if err != nil {
		t.Fatalf("initialize integrated systemd Host: %v", err)
	}
	if service == nil || !placement.PlacementVerified || placement.ActivationAuthorized {
		t.Fatalf("service/placement = %v/%+v", service, placement)
	}
	want := []string{"placement", "installation", "lifecycle", "attachments", "runtime", "identities", "broker-session"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("startup order = %#v, want %#v", order, want)
	}
}

func TestSystemdStartupFailsClosedWhenOSIdentityReconciliationFails(t *testing.T) {
	identityErr := errors.New("OS identity assignment publication failed")
	brokerStarted := false
	service, placement, err := initializeSystemdHostWithPayloadBrokerRuntimeAndIdentity(
		context.Background(),
		recoveryFunc(func(context.Context) error { return nil }),
		lifecycleRecoveryFunc(func(context.Context) error { return nil }),
		runtimeReconcilerFunc(func(context.Context) error { return nil }),
		runtimeReconcilerFunc(func(context.Context) error { return nil }),
		registry.NewMemoryRepository(),
		func(context.Context) (containmentlinux.SystemdHostControlPlacement, error) {
			return verifiedSystemdPlacement(), nil
		},
		func(context.Context) error { return identityErr },
		func(context.Context) error { brokerStarted = true; return nil },
	)
	if !errors.Is(err, identityErr) {
		t.Fatalf("startup error=%v, want identity reconciliation failure", err)
	}
	if service != nil || placement.PlacementVerified || brokerStarted {
		t.Fatalf("startup did not fail closed: service=%v placement=%+v brokerStarted=%v", service, placement, brokerStarted)
	}
}
