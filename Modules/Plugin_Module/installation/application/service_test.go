package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"pride-plugin-module/domain"
	"pride-plugin-module/installation"
)

type testRepository struct {
	selected        installation.InstalledVersion
	selectedErr     error
	operation       installation.InstallationOperation
	phases          []installation.Phase
	committed       bool
	committedPlugin domain.Plugin
	markedFailed    string
	commitErr       error
}

func (r *testRepository) BeginOperation(_ context.Context, op installation.InstallationOperation) error {
	r.operation = op
	r.phases = append(r.phases, op.Phase)
	return nil
}
func (r *testRepository) RecordStaged(_ context.Context, _ installation.OperationID, _ installation.StagedArtifact) error {
	r.phases = append(r.phases, installation.PhaseStaged)
	return nil
}
func (r *testRepository) RecordVerified(_ context.Context, _ installation.OperationID, _ installation.VerifiedArtifact) error {
	r.phases = append(r.phases, installation.PhaseVerified)
	return nil
}
func (r *testRepository) RecordPromoted(_ context.Context, _ installation.OperationID, _ string) error {
	r.phases = append(r.phases, installation.PhasePromoted)
	return nil
}
func (r *testRepository) CommitInstallation(_ context.Context, _ installation.OperationID, plugin domain.Plugin, _ installation.InstalledVersion) error {
	if r.commitErr != nil {
		return r.commitErr
	}
	r.committed = true
	r.committedPlugin = plugin.Clone()
	r.phases = append(r.phases, installation.PhaseCommitted)
	return nil
}
func (r *testRepository) GetOperation(context.Context, installation.OperationID) (installation.InstallationOperation, error) {
	return installation.InstallationOperation{}, installation.ErrOperationNotFound
}
func (r *testRepository) ListIncompleteOperations(context.Context) ([]installation.InstallationOperation, error) {
	return nil, nil
}
func (r *testRepository) MarkRolledBack(context.Context, installation.OperationID, string) error {
	return nil
}
func (r *testRepository) MarkFailed(_ context.Context, _ installation.OperationID, code string) error {
	r.markedFailed = code
	return nil
}
func (r *testRepository) ListInstalledVersions(context.Context, domain.PluginID) ([]installation.InstalledVersion, error) {
	return nil, nil
}
func (r *testRepository) GetSelectedVersion(context.Context, domain.PluginID) (installation.InstalledVersion, error) {
	if r.selectedErr != nil {
		return installation.InstalledVersion{}, r.selectedErr
	}
	return r.selected, nil
}

type testOperationLock struct {
	acquireErr error
	releaseErr error
	calls      *[]string
}

func (l testOperationLock) Acquire(context.Context) (func() error, error) {
	if l.calls != nil {
		*l.calls = append(*l.calls, "lock")
	}
	if l.acquireErr != nil {
		return nil, l.acquireErr
	}
	return func() error {
		if l.calls != nil {
			*l.calls = append(*l.calls, "unlock")
		}
		return l.releaseErr
	}, nil
}

type testIDs struct{}

func (testIDs) NewOperationID(context.Context) (installation.OperationID, error) {
	return "op-test-1", nil
}

type testOperationStorage struct{ err error }

func (s testOperationStorage) CreateTemporaryOperationDirectory(_ context.Context, id string) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	return "temporary/" + string(id), nil
}

type testAcquirer struct {
	err  error
	path string
}

func (a testAcquirer) Acquire(_ context.Context, _ string, _ domain.PluginID, _ string, target string) (installation.StagedArtifact, error) {
	if a.err != nil {
		return installation.StagedArtifact{}, a.err
	}
	if a.path != "" {
		return installation.StagedArtifact{StagingPath: a.path, DescriptorJSON: []byte(`{"schema_version":"1.0.0"}`)}, nil
	}
	return installation.StagedArtifact{StagingPath: target, DescriptorJSON: []byte(`{"schema_version":"1.0.0"}`)}, nil
}

type testInspector struct {
	pkg installation.InspectedPackage
	err error
}

func (i testInspector) Inspect(context.Context, string) (installation.InspectedPackage, error) {
	return i.pkg, i.err
}

type testExtractor struct {
	err   error
	path  string
	order *[]string
}

func (e testExtractor) Extract(_ context.Context, stagingPath string) (string, error) {
	if e.order != nil {
		*e.order = append(*e.order, "extract")
	}
	if e.err != nil {
		return "", e.err
	}
	if e.path != "" {
		return e.path, nil
	}
	return stagingPath + "/package", nil
}

type testVerifier struct {
	result installation.VerifiedArtifact
	err    error
	order  *[]string
}

func (v testVerifier) Verify(context.Context, installation.StagedArtifact, installation.InspectedPackage, domain.Plugin) (installation.VerifiedArtifact, error) {
	if v.result.PlatformMetadata.Type == domain.PluginTypeUnspecified {
		v.result.PlatformMetadata = installation.PlatformMetadata{Type: domain.PluginTypePassive, Protected: domain.ProtectedMetadata{Capabilities: []domain.Capability{}}}
	}
	if v.order != nil {
		*v.order = append(*v.order, "verify")
	}
	return v.result, v.err
}

type testPromoter struct{ err error }

func (p testPromoter) Promote(context.Context, string, string) error {
	return p.err
}

func validPlugin() domain.Plugin {
	id := domain.PluginID("example.plugin")
	return domain.Plugin{
		ID:        id,
		Manifest:  domain.Manifest{PluginID: id, Name: "Example", Version: "1.2.0", Description: "Example plugin", Author: "PRIDE", License: "MIT", EntryPoint: "main", MinimumPRIDEVersion: "1.0.0"},
		Type:      domain.PluginTypePassive,
		State:     domain.PluginStateInstalled,
		Protected: domain.ProtectedMetadata{Capabilities: []domain.Capability{}},
		CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func newTestService(t *testing.T, repo *testRepository, acquirer ArtifactAcquirer, inspector PackageInspector, verifier ArtifactVerifier, promoter ArtifactPromoter) *Service {
	t.Helper()
	service, err := NewService(repo, testIDs{}, testOperationStorage{}, acquirer, inspector, testExtractor{}, verifier, promoter, testOperationLock{})
	if err != nil {
		t.Fatal(err)
	}
	service.now = func() time.Time { return time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC) }
	return service
}

func TestInstallCoordinatesSuccessfulCommit(t *testing.T) {
	repo := &testRepository{selectedErr: installation.ErrVersionNotFound}
	plugin := validPlugin()
	manifest := `{"plugin":"opaque-to-application-layer"}`
	verified := installation.VerifiedArtifact{FinalArtifactPath: "installed/example.plugin/1.2.0", DigestAlgorithm: "sha256", DigestValue: "abc", VerificationPolicy: "policy-v1", ManifestJSON: manifest}
	service := newTestService(t, repo, testAcquirer{}, testInspector{pkg: installation.InspectedPackage{Manifest: plugin.Manifest, ManifestJSON: []byte(`{"plugin":"opaque"}`)}}, testVerifier{result: verified}, testPromoter{})
	err := service.Install(context.Background(), Request{PluginID: plugin.ID, Version: "1.2.0", SourceReference: "registry-release:opaque", Kind: installation.KindInstall})
	if err != nil {
		t.Fatal(err)
	}
	if !repo.committed {
		t.Fatal("expected atomic installation commit")
	}
	if repo.committedPlugin.Type != domain.PluginTypePassive {
		t.Fatalf("Plugin type was not sourced from verified descriptor metadata: %#v", repo.committedPlugin)
	}
	if len(repo.phases) != 5 || repo.phases[4] != installation.PhaseCommitted {
		t.Fatalf("unexpected phases: %#v", repo.phases)
	}
}

func TestInstallMarksPrePromotionFailure(t *testing.T) {
	repo := &testRepository{selectedErr: installation.ErrVersionNotFound}
	service := newTestService(t, repo, testAcquirer{err: errors.New("offline")}, testInspector{}, testVerifier{}, testPromoter{})
	err := service.Install(context.Background(), Request{PluginID: "example.plugin", Version: "1.2.0", SourceReference: "release:1.2.0", Kind: installation.KindInstall})
	if err == nil {
		t.Fatal("expected acquisition error")
	}
	if repo.markedFailed != "ARTIFACT_ACQUISITION_FAILED" {
		t.Fatalf("unexpected failure code: %q", repo.markedFailed)
	}
}

func TestInstallMarksPackageExtractionFailure(t *testing.T) {
	repo := &testRepository{selectedErr: installation.ErrVersionNotFound}
	plugin := validPlugin()
	service := newTestService(t, repo, testAcquirer{}, testInspector{pkg: installation.InspectedPackage{Manifest: plugin.Manifest}}, testVerifier{}, testPromoter{})
	service.extractor = testExtractor{err: errors.New("unsafe archive payload")}
	err := service.Install(context.Background(), Request{PluginID: plugin.ID, Version: "1.2.0", SourceReference: "release:1.2.0", Kind: installation.KindInstall})
	if err == nil {
		t.Fatal("expected extraction failure")
	}
	if repo.markedFailed != "PACKAGE_EXTRACTION_FAILED" {
		t.Fatalf("unexpected failure code: %q", repo.markedFailed)
	}
}

func TestUpdateRequiresExistingSelectedVersion(t *testing.T) {
	repo := &testRepository{selectedErr: installation.ErrVersionNotFound}
	service := newTestService(t, repo, testAcquirer{}, testInspector{}, testVerifier{}, testPromoter{})
	err := service.Install(context.Background(), Request{PluginID: "example.plugin", Version: "2.0.0", SourceReference: "release:2.0.0", Kind: installation.KindUpdate})
	if err == nil {
		t.Fatal("expected update to require an existing selected version")
	}
	if repo.operation.OperationID != "" {
		t.Fatal("operation must not start when update precondition fails")
	}
}

func TestCommitFailureLeavesPromotedOperationRecoverable(t *testing.T) {
	repo := &testRepository{selectedErr: installation.ErrVersionNotFound, commitErr: errors.New("database unavailable")}
	plugin := validPlugin()
	verified := installation.VerifiedArtifact{FinalArtifactPath: "installed/example.plugin/1.2.0", DigestAlgorithm: "sha256", DigestValue: "abc", VerificationPolicy: "policy-v1", ManifestJSON: `{"plugin":"opaque"}`}
	service := newTestService(t, repo, testAcquirer{}, testInspector{pkg: installation.InspectedPackage{Manifest: plugin.Manifest, ManifestJSON: []byte(`{"plugin":"opaque"}`)}}, testVerifier{result: verified}, testPromoter{})
	err := service.Install(context.Background(), Request{PluginID: plugin.ID, Version: "1.2.0", SourceReference: "release:1.2.0", Kind: installation.KindInstall})
	if err == nil {
		t.Fatal("expected commit failure")
	}
	if repo.markedFailed != "" {
		t.Fatalf("PROMOTED operation must remain recoverable, got failure code %q", repo.markedFailed)
	}
}

func TestInstallVerifiesArtifactBeforeExtraction(t *testing.T) {
	repo := &testRepository{selectedErr: installation.ErrVersionNotFound}
	plugin := validPlugin()
	order := []string{}
	service := newTestService(t, repo, testAcquirer{},
		testInspector{pkg: installation.InspectedPackage{Manifest: plugin.Manifest}},
		testVerifier{result: installation.VerifiedArtifact{FinalArtifactPath: "installed/example.plugin/1.2.0", DigestAlgorithm: "sha-256", DigestValue: "abc", VerificationPolicy: "policy-v1", ManifestJSON: `{"plugin":"opaque"}`}, order: &order},
		testPromoter{})
	service.extractor = testExtractor{order: &order}
	if err := service.Install(context.Background(), Request{PluginID: plugin.ID, Version: "1.2.0", SourceReference: "release:1.2.0", Kind: installation.KindInstall}); err != nil {
		t.Fatal(err)
	}
	if len(order) != 3 || order[0] != "verify" || order[1] != "extract" || order[2] != "verify" {
		t.Fatalf("expected verification, extraction, then verification again, got %#v", order)
	}
}

func TestInstallAcquiresConfiguredCrossProcessOperationLock(t *testing.T) {
	repo := &testRepository{selectedErr: installation.ErrVersionNotFound}
	plugin := validPlugin()
	calls := []string{}
	lock := testOperationLock{calls: &calls}
	service, err := NewService(
		repo, testIDs{}, testOperationStorage{}, testAcquirer{},
		testInspector{pkg: installation.InspectedPackage{Manifest: plugin.Manifest}},
		testExtractor{}, testVerifier{result: installation.VerifiedArtifact{
			FinalArtifactPath: "installed/example.plugin/1.2.0",
			DigestAlgorithm:   "SHA-256", DigestValue: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			VerificationPolicy: "policy-v1", ManifestJSON: `{"plugin":"opaque"}`,
		}}, testPromoter{}, lock,
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Install(context.Background(), Request{
		PluginID: plugin.ID, Version: "1.2.0", SourceReference: "release:1.2.0", Kind: installation.KindInstall,
	}); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[0] != "lock" || calls[1] != "unlock" {
		t.Fatalf("operation lock calls=%v, want lock then unlock", calls)
	}
}

func TestInstallDoesNotBeginWhenOperationLockCannotBeAcquired(t *testing.T) {
	repo := &testRepository{selectedErr: installation.ErrVersionNotFound}
	plugin := validPlugin()
	service, err := NewService(
		repo, testIDs{}, testOperationStorage{}, testAcquirer{},
		testInspector{pkg: installation.InspectedPackage{Manifest: plugin.Manifest}},
		testExtractor{}, testVerifier{}, testPromoter{},
		testOperationLock{acquireErr: errors.New("installer is busy")},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Install(context.Background(), Request{
		PluginID: plugin.ID, Version: "1.2.0", SourceReference: "release:1.2.0", Kind: installation.KindInstall,
	}); err == nil {
		t.Fatal("expected lock acquisition failure")
	}
	if repo.operation.OperationID != "" {
		t.Fatal("installation journal began despite lock acquisition failure")
	}
}
