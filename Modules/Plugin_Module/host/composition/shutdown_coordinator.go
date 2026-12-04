package composition

import (
	"context"
	"errors"
	"fmt"
	"time"

	"pride-plugin-module/lifecycle"
)

const DefaultHostShutdownTimeout = 5 * time.Second

var ErrInvalidHostShutdown = errors.New("invalid Host shutdown configuration or request")

// HostShutdownAdmission stops new subsystem work and waits for in-flight work.
// Implementations must make StopAccepting idempotent.
type HostShutdownAdmission interface {
	StopAccepting() error
	Drain(context.Context) error
}

type HostShutdownSupervisor interface {
	GracefulShutdown(context.Context, lifecycle.RuntimeStopRequest) error
	TerminateAll(context.Context) error
}

type HostShutdownConnections interface {
	CloseAll()
}

type HostShutdownEndpoints interface {
	CloseAll()
}

type HostShutdownLock interface {
	Close() error
}

type HostShutdownReport struct {
	GracefulFailures   []error
	ForcedTermination bool
}

// HostShutdownCoordinator owns the ordered shutdown of host-side Plugin
// runtime resources. It does not own the process-wide signal handler or the
// application entrypoint; the Host must invoke it after receiving shutdown.
type HostShutdownCoordinator struct {
	admission   HostShutdownAdmission
	supervisor  HostShutdownSupervisor
	connections HostShutdownConnections
	endpoints   HostShutdownEndpoints
	lock        HostShutdownLock
	timeout     time.Duration
}

func NewHostShutdownCoordinator(
	admission HostShutdownAdmission,
	supervisor HostShutdownSupervisor,
	connections HostShutdownConnections,
	endpoints HostShutdownEndpoints,
	lock HostShutdownLock,
) (*HostShutdownCoordinator, error) {
	if admission == nil || supervisor == nil || connections == nil || endpoints == nil || lock == nil {
		return nil, ErrInvalidHostShutdown
	}
	return &HostShutdownCoordinator{
		admission: admission, supervisor: supervisor, connections: connections,
		endpoints: endpoints, lock: lock, timeout: DefaultHostShutdownTimeout,
	}, nil
}

// Shutdown first closes admission and drains in-flight operations, then closes
// bootstrap endpoints/sessions, attempts authenticated graceful worker stops,
// and finally force-terminates any process still owned by the supervisor.
// The recovery lock is released last so another Host cannot begin recovery
// while this Host is still cleaning up. Graceful-stop failures are reported
// separately when the forced fallback succeeds.
func (c *HostShutdownCoordinator) Shutdown(
	ctx context.Context,
	requests []lifecycle.RuntimeStopRequest,
) (HostShutdownReport, error) {
	if c == nil || ctx == nil || c.admission == nil || c.supervisor == nil ||
		c.connections == nil || c.endpoints == nil || c.lock == nil || c.timeout <= 0 {
		return HostShutdownReport{}, ErrInvalidHostShutdown
	}
	if err := validateHostShutdownRequests(requests); err != nil {
		return HostShutdownReport{}, err
	}

	report := HostShutdownReport{}
	var failures []error
	if err := c.admission.StopAccepting(); err != nil {
		failures = append(failures, fmt.Errorf("stop Plugin admission: %w", err))
	}
	if err := c.admission.Drain(ctx); err != nil {
		failures = append(failures, fmt.Errorf("drain in-flight Plugin operations: %w", err))
	}

	c.endpoints.CloseAll()
	c.connections.CloseAll()

	for _, request := range requests {
		gracefulCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.timeout)
		err := c.supervisor.GracefulShutdown(gracefulCtx, request)
		cancel()
		if err != nil {
			report.GracefulFailures = append(report.GracefulFailures,
				fmt.Errorf("gracefully stop runtime %s: %w", request.Identity.InstanceID, err))
		}
	}

	terminateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.timeout)
	terminateErr := c.supervisor.TerminateAll(terminateCtx)
	cancel()
	if terminateErr != nil {
		failures = append(failures, fmt.Errorf("terminate remaining Plugin workers: %w", terminateErr))
	} else if len(report.GracefulFailures) > 0 {
		report.ForcedTermination = true
	}

	if err := c.lock.Close(); err != nil {
		failures = append(failures, fmt.Errorf("release Plugin recovery lock: %w", err))
	}
	return report, errors.Join(failures...)
}

func validateHostShutdownRequests(requests []lifecycle.RuntimeStopRequest) error {
	identities := make(map[lifecycle.RuntimeIdentity]struct{}, len(requests))
	operations := make(map[string]struct{}, len(requests))
	for _, request := range requests {
		if request.Validate() != nil {
			return ErrInvalidHostShutdown
		}
		if _, exists := identities[request.Identity]; exists {
			return ErrInvalidHostShutdown
		}
		if _, exists := operations[request.OperationID]; exists {
			return ErrInvalidHostShutdown
		}
		identities[request.Identity] = struct{}{}
		operations[request.OperationID] = struct{}{}
	}
	return nil
}
