//go:build linux

package linux

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var (
	ErrPayloadBrokerRequest = errors.New("invalid payload delegation broker request")
	ErrPayloadBrokerPeer    = errors.New("payload delegation broker peer is not authorized")
	ErrPayloadBrokerBinding = errors.New("payload delegation broker runtime binding is unavailable")
	ErrPayloadBrokerAction  = errors.New("payload delegation broker action failed")
)

const payloadBrokerProtocolVersion = 1

type PayloadBrokerAction string

const (
	PayloadBrokerCreatePayload PayloadBrokerAction = "create-payload"
	PayloadBrokerKillPayload   PayloadBrokerAction = "kill-payload"
)

// PayloadBrokerRequest intentionally contains identifiers, never cgroup paths,
// file descriptors, executable paths, or caller-selected resource policy.
type PayloadBrokerRequest struct {
	Version     int                 `json:"version"`
	Action      PayloadBrokerAction `json:"action"`
	InstanceID  string              `json:"instance_id"`
	OperationID string              `json:"operation_id"`
	Generation  int64               `json:"generation"`
}

func (r PayloadBrokerRequest) Validate() error {
	if r.Version != payloadBrokerProtocolVersion ||
		(r.Action != PayloadBrokerCreatePayload && r.Action != PayloadBrokerKillPayload) ||
		strings.TrimSpace(r.InstanceID) == "" || len(r.InstanceID) > 128 ||
		strings.TrimSpace(r.OperationID) == "" || len(r.OperationID) > 128 ||
		r.Generation < 1 {
		return ErrPayloadBrokerRequest
	}
	return nil
}

// PayloadBrokerRuntime is resolved from Host-owned durable state. Bootstrap
// and payload identities are provisioned by trusted Host composition, never
// by the request.
type PayloadBrokerRuntime struct {
	InstanceID     string
	OperationID    string
	HostSessionID  string
	Generation     int64
	DeploymentMode DeploymentMode
	ManagerUnit    string
	BootstrapPath  string
	BootstrapUID   uint32
	BootstrapGID   uint32
	PayloadUID     uint32
	PayloadGID     uint32
}

// PayloadBrokerBindingResolver must return only an exact, current, READY
// runtime generation. Implementations must reject revoked, removed, stale, or
// mismatched bindings.
type PayloadBrokerBindingResolver interface {
	ResolvePayloadBrokerRuntime(context.Context, PayloadBrokerRequest) (PayloadBrokerRuntime, error)
}

// PayloadBrokerOperations executes fixed operations against the resolved
// generation. Implementations derive all cgroup paths from Host-owned bindings.

type PayloadBrokerIdentity struct {
	BootstrapUID uint32
	// BootstrapGID is the account's primary GID returned by SO_PEERCRED.
	// Socket access is granted separately through pride-bootstrap membership.
	BootstrapGID uint32
	PayloadUID   uint32
	PayloadGID   uint32
}

func (i PayloadBrokerIdentity) Validate() error {
	if i.BootstrapUID == 0 || i.BootstrapGID == 0 || i.PayloadUID == 0 || i.PayloadGID == 0 ||
		i.BootstrapUID == i.PayloadUID {
		return ErrPayloadBrokerBinding
	}
	return nil
}

// PayloadBrokerIdentityProvider resolves separate trusted Bootstrap and
// payload credentials. A shared UID would let hostile payload code modify
// Bootstrap-owned delegated cgroup controls.
type PayloadBrokerIdentityProvider interface {
	ResolvePayloadBrokerIdentity(context.Context, CgroupBinding) (PayloadBrokerIdentity, error)
}

// SQLitePayloadBrokerBindingResolver authorizes only the latest durable READY
// systemd-service generation. The identity provider is trusted Host
// configuration; no peer identity is accepted from the wire request.
type PayloadBrokerHostSessionProvider interface {
	CurrentHostSessionID(context.Context) (string, error)
}

type staticPayloadBrokerHostSession string

func (s staticPayloadBrokerHostSession) CurrentHostSessionID(context.Context) (string, error) {
	return string(s), nil
}

type SQLitePayloadBrokerBindingResolver struct {
	store         CgroupBindingReader
	hostSession   PayloadBrokerHostSessionProvider
	systemdReader SystemdUnitReader
	identity      PayloadBrokerIdentityProvider
}

func NewSQLitePayloadBrokerBindingResolver(
	store CgroupBindingReader,
	hostSessionID string,
	systemdReader SystemdUnitReader,
	identity PayloadBrokerIdentityProvider,
) (*SQLitePayloadBrokerBindingResolver, error) {
	if strings.TrimSpace(hostSessionID) == "" || len(hostSessionID) > 128 {
		return nil, ErrPayloadBrokerBinding
	}
	return NewSQLitePayloadBrokerBindingResolverWithSessionProvider(
		store, staticPayloadBrokerHostSession(hostSessionID), systemdReader, identity,
	)
}

func NewSQLitePayloadBrokerBindingResolverWithSessionProvider(
	store CgroupBindingReader,
	hostSession PayloadBrokerHostSessionProvider,
	systemdReader SystemdUnitReader,
	identity PayloadBrokerIdentityProvider,
) (*SQLitePayloadBrokerBindingResolver, error) {
	if store == nil || hostSession == nil || systemdReader == nil || identity == nil {
		return nil, ErrPayloadBrokerBinding
	}
	return &SQLitePayloadBrokerBindingResolver{
		store: store, hostSession: hostSession, systemdReader: systemdReader, identity: identity,
	}, nil
}

func (r *SQLitePayloadBrokerBindingResolver) ResolvePayloadBrokerRuntime(
	ctx context.Context,
	request PayloadBrokerRequest,
) (PayloadBrokerRuntime, error) {
	if r == nil || ctx == nil || request.Validate() != nil {
		return PayloadBrokerRuntime{}, ErrPayloadBrokerBinding
	}
	binding, err := r.store.GetLatest(ctx, request.InstanceID)
	if err != nil {
		return PayloadBrokerRuntime{}, errors.Join(ErrPayloadBrokerBinding, err)
	}
	if binding.Validate() != nil || binding.State != CgroupBindingReady || binding.Removed ||
		binding.Identity.InstanceID != request.InstanceID ||
		binding.OperationID != request.OperationID || binding.Generation != request.Generation ||
		binding.DeploymentMode != DeploymentSystemdService ||
		!validSystemdServiceName(binding.ManagerUnit) {
		return PayloadBrokerRuntime{}, ErrPayloadBrokerBinding
	}
	hostSessionID, err := r.hostSession.CurrentHostSessionID(ctx)
	if err != nil || strings.TrimSpace(hostSessionID) == "" || len(hostSessionID) > 128 ||
		binding.HostSessionID != hostSessionID {
		return PayloadBrokerRuntime{}, errors.Join(ErrPayloadBrokerBinding, err)
	}
	snapshot, err := r.systemdReader.ReadUnit(ctx, binding.ManagerUnit)
	if err != nil || snapshot.Name != binding.ManagerUnit || snapshot.ActiveState != "active" ||
		!snapshot.Delegate || !validAbsoluteCleanPath(snapshot.ControlGroup) {
		return PayloadBrokerRuntime{}, errors.Join(ErrPayloadBrokerBinding, err)
	}
	available := make(map[string]struct{}, len(snapshot.DelegateControllers))
	for _, controller := range snapshot.DelegateControllers {
		if !validControllerName(controller) {
			return PayloadBrokerRuntime{}, ErrPayloadBrokerBinding
		}
		available[controller] = struct{}{}
	}
	for _, controller := range requiredControllers {
		if _, ok := available[controller]; !ok {
			return PayloadBrokerRuntime{}, ErrPayloadBrokerBinding
		}
	}
	unitRelative := strings.TrimPrefix(snapshot.ControlGroup, "/")
	expectedRuntimeName := runtimeCgroupName(CgroupProvisionRequest{
		Identity: binding.Identity, OperationID: binding.OperationID,
		HostSessionID: binding.HostSessionID, Generation: binding.Generation,
		DeploymentMode: binding.DeploymentMode, ManagerUnit: binding.ManagerUnit,
	})
	expectedBootstrapPath := strings.Join([]string{unitRelative, expectedRuntimeName, "bootstrap"}, "/")
	if binding.RelativePath != expectedBootstrapPath {
		return PayloadBrokerRuntime{}, ErrPayloadBrokerBinding
	}
	identity, err := r.identity.ResolvePayloadBrokerIdentity(ctx, binding)
	if err != nil {
		return PayloadBrokerRuntime{}, errors.Join(ErrPayloadBrokerBinding, err)
	}
	if identity.Validate() != nil {
		return PayloadBrokerRuntime{}, ErrPayloadBrokerBinding
	}
	if err := ctx.Err(); err != nil {
		return PayloadBrokerRuntime{}, err
	}
	return PayloadBrokerRuntime{
		InstanceID: binding.Identity.InstanceID, OperationID: binding.OperationID,
		HostSessionID: binding.HostSessionID, Generation: binding.Generation,
		DeploymentMode: binding.DeploymentMode, ManagerUnit: binding.ManagerUnit,
		BootstrapPath: binding.RelativePath, BootstrapUID: identity.BootstrapUID, BootstrapGID: identity.BootstrapGID,
		PayloadUID: identity.PayloadUID, PayloadGID: identity.PayloadGID,
	}, nil
}

type PayloadBrokerOperations interface {
	CreatePayload(context.Context, PayloadBrokerRuntime) error
	KillPayload(context.Context, PayloadBrokerRuntime) error
}

type PayloadDelegationBroker struct {
	resolver   PayloadBrokerBindingResolver
	operations PayloadBrokerOperations
	maxBytes   int64
}

func NewPayloadDelegationBroker(
	resolver PayloadBrokerBindingResolver,
	operations PayloadBrokerOperations,
) (*PayloadDelegationBroker, error) {
	if resolver == nil || operations == nil {
		return nil, ErrPayloadBrokerRequest
	}
	return &PayloadDelegationBroker{resolver: resolver, operations: operations, maxBytes: 4096}, nil
}

type payloadBrokerResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// ServeConn handles exactly one request on an already accepted Unix stream
// connection. Peer credentials are obtained from the kernel with SO_PEERCRED;
// request fields cannot override the authenticated UID/GID.
func (b *PayloadDelegationBroker) ServeConn(ctx context.Context, conn *net.UnixConn) error {
	if b == nil || b.resolver == nil || b.operations == nil || ctx == nil || conn == nil {
		return ErrPayloadBrokerRequest
	}
	defer conn.Close()
	deadline := time.Now().Add(5 * time.Second)
	if contextDeadline, ok := ctx.Deadline(); ok && contextDeadline.Before(deadline) {
		deadline = contextDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}

	uid, gid, err := unixPeerCredentials(conn)
	if err != nil {
		return b.writeResponse(conn, payloadBrokerResponse{Error: ErrPayloadBrokerPeer.Error()}, errors.Join(ErrPayloadBrokerPeer, err))
	}

	limit := b.maxBytes
	if limit <= 0 || limit > 4096 {
		limit = 4096
	}
	rawRequest, readErr := io.ReadAll(io.LimitReader(conn, limit+1))
	if readErr != nil || int64(len(rawRequest)) > limit {
		return b.writeResponse(conn, payloadBrokerResponse{Error: ErrPayloadBrokerRequest.Error()}, fmt.Errorf("%w: request exceeds protocol limit or cannot be read", ErrPayloadBrokerRequest))
	}
	decoder := json.NewDecoder(strings.NewReader(string(rawRequest)))
	decoder.DisallowUnknownFields()
	var request PayloadBrokerRequest
	if err := decoder.Decode(&request); err != nil {
		return b.writeResponse(conn, payloadBrokerResponse{Error: ErrPayloadBrokerRequest.Error()}, fmt.Errorf("%w: decode: %v", ErrPayloadBrokerRequest, err))
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return b.writeResponse(conn, payloadBrokerResponse{Error: ErrPayloadBrokerRequest.Error()}, fmt.Errorf("%w: trailing JSON data", ErrPayloadBrokerRequest))
	}
	if request.Validate() != nil {
		return b.writeResponse(conn, payloadBrokerResponse{Error: ErrPayloadBrokerRequest.Error()}, ErrPayloadBrokerRequest)
	}
	if err := ctx.Err(); err != nil {
		return b.writeResponse(conn, payloadBrokerResponse{Error: ErrPayloadBrokerRequest.Error()}, err)
	}

	runtime, err := b.resolver.ResolvePayloadBrokerRuntime(ctx, request)
	if err != nil || runtime.InstanceID != request.InstanceID ||
		runtime.OperationID != request.OperationID || runtime.Generation != request.Generation {
		return b.writeResponse(conn, payloadBrokerResponse{Error: ErrPayloadBrokerBinding.Error()}, errors.Join(ErrPayloadBrokerBinding, err))
	}
	if uid != runtime.BootstrapUID || gid != runtime.BootstrapGID {
		return b.writeResponse(conn, payloadBrokerResponse{Error: ErrPayloadBrokerPeer.Error()}, ErrPayloadBrokerPeer)
	}

	switch request.Action {
	case PayloadBrokerCreatePayload:
		err = b.operations.CreatePayload(ctx, runtime)
	case PayloadBrokerKillPayload:
		err = b.operations.KillPayload(ctx, runtime)
	default:
		err = ErrPayloadBrokerRequest
	}
	if err != nil {
		return b.writeResponse(conn, payloadBrokerResponse{Error: ErrPayloadBrokerAction.Error()}, fmt.Errorf("%w: %v", ErrPayloadBrokerAction, err))
	}
	return b.writeResponse(conn, payloadBrokerResponse{OK: true}, nil)
}

func (b *PayloadDelegationBroker) writeResponse(conn *net.UnixConn, response payloadBrokerResponse, resultErr error) error {
	encodeErr := json.NewEncoder(conn).Encode(response)
	return errors.Join(resultErr, encodeErr)
}

func unixPeerCredentials(conn *net.UnixConn) (uint32, uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, 0, err
	}
	var credentials *unix.Ucred
	var controlErr error
	if err := raw.Control(func(fd uintptr) {
		credentials, controlErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, 0, err
	}
	if controlErr != nil {
		return 0, 0, controlErr
	}
	if credentials == nil {
		return 0, 0, ErrPayloadBrokerPeer
	}
	return credentials.Uid, credentials.Gid, nil
}
