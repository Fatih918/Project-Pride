package credentialtransport

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"unicode/utf8"

	"pride-host/credentialkeys"
	"pride-host/credentialledger"
	credentiallifecyclepb "pride-host/credentialtransport/gen/pride/credentials/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
)

const (
	LifecycleAddressEnv = "PRIDE_AI_LIFECYCLE_ADDR"
	LifecycleClientCertEnv = "PRIDE_AI_LIFECYCLE_CLIENT_CERT_FILE"
	LifecycleClientKeyEnv = "PRIDE_AI_LIFECYCLE_CLIENT_KEY_FILE"
	LifecycleServerCAEnv = "PRIDE_AI_LIFECYCLE_SERVER_CA_FILE"
	LifecycleServerNameEnv = "PRIDE_AI_LIFECYCLE_SERVER_NAME"
	LifecycleServerSPIFFEEnv = "PRIDE_AI_LIFECYCLE_SERVER_SPIFFE_ID"
	LifecycleHostSPIFFEEnv = "PRIDE_AI_LIFECYCLE_HOST_SPIFFE_ID"
)

var (
	ErrLifecycleClientConfig = errors.New("invalid AI credential lifecycle client configuration")
	ErrLifecycleRemoteAuth   = errors.New("AI Module credential lifecycle authentication failed")
	ErrLifecycleUnavailable  = errors.New("AI Module credential lifecycle service unavailable")
	ErrPayloadInUse          = errors.New("credential payload is still referenced by an AI configuration")
)

type LifecycleClientConfig struct {
	Address          string
	ServerName       string
	ServerSPIFFEID   string
	HostSPIFFEID     string
	ClientCertFile   string
	ClientKeyFile    string
	ServerCAFile     string
}

type LifecycleClient struct {
	conn   *grpc.ClientConn
	client credentiallifecyclepb.CredentialLifecycleServiceClient
}

// LifecycleClientConfigFromEnv reads the explicit Host-side mTLS configuration.
// It does not create certificates or infer identities from file names.
func LifecycleClientConfigFromEnv() (LifecycleClientConfig, error) {
	cfg := LifecycleClientConfig{
		Address: strings.TrimSpace(os.Getenv(LifecycleAddressEnv)),
		ClientCertFile: strings.TrimSpace(os.Getenv(LifecycleClientCertEnv)),
		ClientKeyFile: strings.TrimSpace(os.Getenv(LifecycleClientKeyEnv)),
		ServerCAFile: strings.TrimSpace(os.Getenv(LifecycleServerCAEnv)),
		ServerName: strings.TrimSpace(os.Getenv(LifecycleServerNameEnv)),
		ServerSPIFFEID: strings.TrimSpace(os.Getenv(LifecycleServerSPIFFEEnv)),
		HostSPIFFEID: strings.TrimSpace(os.Getenv(LifecycleHostSPIFFEEnv)),
	}
	if err := validateLifecycleClientConfig(cfg); err != nil { return LifecycleClientConfig{}, err }
	return cfg, nil
}

// NewLifecycleClientFromEnv constructs the Host control-plane client from the
// explicit environment contract. Callers remain responsible for closing it.
func NewLifecycleClientFromEnv(ctx context.Context) (*LifecycleClient, error) {
	cfg, err := LifecycleClientConfigFromEnv()
	if err != nil { return nil, err }
	return NewLifecycleClient(ctx, cfg)
}

// NewLifecycleClient establishes a blocking mTLS connection to the private
// AI Module control-plane listener. Both the server certificate chain and its
// exact SPIFFE URI SAN are verified before the client is returned.
func NewLifecycleClient(ctx context.Context, cfg LifecycleClientConfig) (*LifecycleClient, error) {
	if ctx == nil || ctx.Err() != nil {
		if ctx == nil { return nil, fmt.Errorf("%w: context is nil", ErrLifecycleClientConfig) }
		return nil, ctx.Err()
	}
	if err := validateLifecycleClientConfig(cfg); err != nil { return nil, err }

	certificate, err := tls.LoadX509KeyPair(cfg.ClientCertFile, cfg.ClientKeyFile)
	if err != nil { return nil, fmt.Errorf("%w: load Host client certificate and key", ErrLifecycleClientConfig) }
	if len(certificate.Certificate) == 0 {
		return nil, fmt.Errorf("%w: Host client certificate chain is empty", ErrLifecycleClientConfig)
	}
	hostLeaf, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil { return nil, fmt.Errorf("%w: parse Host client certificate", ErrLifecycleClientConfig) }
	if !certificateHasSPIFFEIdentity(hostLeaf, cfg.HostSPIFFEID) {
		return nil, fmt.Errorf("%w: Host client certificate does not contain the configured Host SPIFFE identity", ErrLifecycleClientConfig)
	}
	caPEM, err := os.ReadFile(cfg.ServerCAFile)
	if err != nil { return nil, fmt.Errorf("%w: read AI Module server CA bundle", ErrLifecycleClientConfig) }
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("%w: AI Module server CA bundle has no valid certificates", ErrLifecycleClientConfig)
	}

	tlsConfig := &tls.Config{
		MinVersion: tls.VersionTLS13,
		ServerName: cfg.ServerName,
		RootCAs: roots,
		Certificates: []tls.Certificate{certificate},
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 {
				return errors.New("AI Module server certificate is missing")
			}
			for _, uri := range state.PeerCertificates[0].URIs {
				if uri.String() == cfg.ServerSPIFFEID { return nil }
			}
			return errors.New("AI Module server certificate does not contain the authorized SPIFFE identity")
		},
	}
	dialCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	conn, err := grpc.DialContext(
		dialCtx,
		cfg.Address,
		grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)),
		grpc.WithBlock(),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(16<<10), grpc.MaxCallSendMsgSize(16<<10)),
	)
	if err != nil {
		if ctx.Err() != nil { return nil, ctx.Err() }
		return nil, fmt.Errorf("%w: establish authenticated control-plane connection", ErrLifecycleUnavailable)
	}
	return &LifecycleClient{
		conn: conn,
		client: credentiallifecyclepb.NewCredentialLifecycleServiceClient(conn),
	}, nil
}

func validateLifecycleClientConfig(cfg LifecycleClientConfig) error {
	host, _, err := net.SplitHostPort(cfg.Address)
	if err != nil || host == "" {
		return fmt.Errorf("%w: address must contain an explicit loopback IP and port", ErrLifecycleClientConfig)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%w: address must use a loopback IP", ErrLifecycleClientConfig)
	}
	if strings.TrimSpace(cfg.ServerName) != cfg.ServerName || cfg.ServerName == "" || strings.ContainsAny(cfg.ServerName, " /\\\t\r\n") {
		return fmt.Errorf("%w: server name must be an explicit DNS name", ErrLifecycleClientConfig)
	}
	if !validAbsoluteSPIFFEID(cfg.ServerSPIFFEID) {
		return fmt.Errorf("%w: server SPIFFE identity must be an absolute spiffe://trust-domain/path URI", ErrLifecycleClientConfig)
	}
	if strings.TrimSpace(cfg.ClientCertFile) != cfg.ClientCertFile || cfg.ClientCertFile == "" ||
		strings.TrimSpace(cfg.ClientKeyFile) != cfg.ClientKeyFile || cfg.ClientKeyFile == "" ||
		strings.TrimSpace(cfg.ServerCAFile) != cfg.ServerCAFile || cfg.ServerCAFile == "" {
		return fmt.Errorf("%w: client certificate, key, and server CA paths are required", ErrLifecycleClientConfig)
	}
	return nil
}

func validAbsoluteSPIFFEID(value string) bool {
	identity, err := url.Parse(value)
	return err == nil && identity.Scheme == "spiffe" && identity.Host != "" &&
		identity.Path != "" && identity.RawQuery == "" && identity.Fragment == "" &&
		identity.User == nil && identity.Port() == ""
}

func (c *LifecycleClient) Close() error {
	if c == nil || c.conn == nil { return nil }
	return c.conn.Close()
}

// DeleteCredentialPayload is safe to retry. The Module treats an already
// absent payload as successful completion.
func (c *LifecycleClient) DeleteCredentialPayload(ctx context.Context, credentialRef string) error {
	if c == nil || c.client == nil { return ErrLifecycleUnavailable }
	if ctx == nil { return fmt.Errorf("%w: context is nil", ErrLifecycleClientConfig) }
	if err := ctx.Err(); err != nil { return err }
	if !validLifecycleCredentialRef(credentialRef) {
		return credentialledger.ErrInvalidRecord
	}
	_, err := c.client.DeleteCredentialPayload(ctx, &credentiallifecyclepb.DeleteCredentialPayloadRequest{
		CredentialRef: credentialRef,
	})
	return mapLifecycleRPCError(ctx, err)
}

type lifecycleRPC interface {
	DeleteCredentialPayload(context.Context, *credentiallifecyclepb.DeleteCredentialPayloadRequest, ...grpc.CallOption) (*credentiallifecyclepb.DeleteCredentialPayloadResponse, error)
}

type PayloadDeleter struct { client lifecycleRPC }

func NewPayloadDeleter(client lifecycleRPC) (*PayloadDeleter, error) {
	if client == nil { return nil, ErrLifecycleClientConfig }
	return &PayloadDeleter{client: client}, nil
}

// DeleteCredential adapts the authenticated Module RPC to the Host coordinator.
// The ownership key is validated before dispatch; the Module still owns and
// validates the actual payload and configuration-reference integrity.
func (d *PayloadDeleter) DeleteCredential(ctx context.Context, key credentialledger.Key) error {
	if d == nil || d.client == nil { return ErrLifecycleUnavailable }
	if ctx == nil { return fmt.Errorf("%w: context is nil", ErrLifecycleClientConfig) }
	if err := ctx.Err(); err != nil { return err }
	if !validLifecycleIdentifier(key.InstallationID, 256) ||
		!validLifecycleIdentifier(key.WorkloadID, 256) ||
		key.Purpose != credentialkeys.PurposeAICredentialStorage ||
		!validLifecycleCredentialRef(key.CredentialRef) {
		return credentialledger.ErrInvalidRecord
	}
	_, err := d.client.DeleteCredentialPayload(ctx, &credentiallifecyclepb.DeleteCredentialPayloadRequest{
		CredentialRef: key.CredentialRef,
	})
	return mapLifecycleRPCError(ctx, err)
}

func mapLifecycleRPCError(ctx context.Context, err error) error {
	if err == nil { return nil }
	if ctx != nil && ctx.Err() != nil { return ctx.Err() }
	switch status.Code(err) {
	case codes.Canceled:
		return context.Canceled
	case codes.DeadlineExceeded:
		return context.DeadlineExceeded
	case codes.FailedPrecondition:
		return ErrPayloadInUse
	case codes.InvalidArgument:
		return credentialledger.ErrInvalidRecord
	case codes.Unauthenticated, codes.PermissionDenied:
		return ErrLifecycleRemoteAuth
	case codes.Unavailable, codes.ResourceExhausted:
		return ErrLifecycleUnavailable
	default:
		return fmt.Errorf("AI Module credential payload deletion failed: %s", status.Code(err))
	}
}

func validLifecycleCredentialRef(value string) bool {
	return validLifecycleIdentifier(value, 65535)
}

func validLifecycleIdentifier(value string, maxBytes int) bool {
	return value != "" && len(value) <= maxBytes && utf8.ValidString(value) &&
		strings.TrimSpace(value) == value && !strings.ContainsRune(value, 0)
}

func certificateHasSPIFFEIdentity(cert *x509.Certificate, expected string) bool {
	if cert == nil { return false }
	for _, uri := range cert.URIs {
		if uri.String() == expected { return true }
	}
	return false
}
