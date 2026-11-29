package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"pride-plugin-module/domain"
)

func setupWorkerExecutableStorage(t *testing.T) (*Adapter, string, string) {
	t.Helper()
	layout, err := NewLayout(Config{RootOverride: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := NewAdapter(layout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adapter.Close() })

	artifactDirectory := "installed/example.plugin/1.2.3"
	packageRoot := filepath.Join(layout.PluginStorageRoot(), filepath.FromSlash(artifactDirectory), "package")
	if err := os.MkdirAll(packageRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	return adapter, domain.PluginID("example.plugin"), "1.2.3", packageRoot
}

func workerExecutableName() string {
	if runtime.GOOS == "windows" {
		return "worker.exe"
	}
	return "worker"
}

func writeWorkerFixture(t *testing.T, packageRoot, relative string, mode os.FileMode) string {
	t.Helper()
	fullPath := filepath.Join(packageRoot, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o700); err != nil {
		t.Fatal(err)
	}
	data := []byte("PRIDE-WORKER-TEST-BINARY")
	if runtime.GOOS == "windows" || mode.Perm()&0o111 != 0 {
		executable, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		data, err = os.ReadFile(executable)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(fullPath, data, mode); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(fullPath, mode); err != nil {
			t.Fatal(err)
		}
	}
	return fullPath
}

func TestPrepareWorkerExecutableCopiesVerifiedPackageEntryPoint(t *testing.T) {
	adapter, _, packageRoot := setupWorkerExecutableStorage(t)
	mode := os.FileMode(0o600)
	entryPoint := "bin/" + workerExecutableName()
	if runtime.GOOS != "windows" {
		mode = 0o700
	}
	sourcePath := writeWorkerFixture(t, packageRoot, entryPoint, mode)
	runtimeDirectory, err := adapter.CreateRuntimeInstanceDirectory(context.Background(), "instance-123")
	if err != nil {
		t.Fatal(err)
	}

	prepared, err := adapter.PrepareWorkerExecutable(context.Background(), domain.PluginID("example.plugin"), "1.2.3", entryPoint, "instance-repeat")
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(adapter.layout.PluginStorageRoot(), filepath.FromSlash(runtimeDirectory), workerExecutableName())
	got, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(source) {
		t.Fatalf("prepared bytes = %q, want %q", got, source)
	}
	digest := sha256.Sum256(source)
	if prepared.SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatalf("prepared digest = %q, want %q", prepared.SHA256, hex.EncodeToString(digest[:]))
	}
	if prepared.Size != int64(len(source)) || prepared.RelativePath != filepath.ToSlash(filepath.Join(runtimeDirectory, workerExecutableName())) {
		t.Fatalf("unexpected prepared executable metadata: %+v", prepared)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(wantPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("prepared executable mode = %o, want 700", info.Mode().Perm())
		}
	}
}

func TestPrepareWorkerExecutableRejectsUnsafeEntryPoints(t *testing.T) {
	adapter, _, packageRoot := setupWorkerExecutableStorage(t)
	runtimeDirectory, err := adapter.CreateRuntimeInstanceDirectory(context.Background(), "instance-unsafe")
	if err != nil {
		t.Fatal(err)
	}
	for _, entryPoint := range []string{
		"", "../worker", "bin/../../worker", "/bin/worker", "C:/worker.exe",
		"bin\\worker", "bin//worker", "bin/./worker", "bin/worker?x=1",
	} {
		t.Run(entryPoint, func(t *testing.T) {
			_, err := adapter.PrepareWorkerExecutable(context.Background(), domain.PluginID("example.plugin"), "1.2.3", entryPoint, runtimeDirectory)
			if !errors.Is(err, ErrInvalidWorkerExecutable) {
				t.Fatalf("error = %v, want ErrInvalidWorkerExecutable", err)
			}
		})
	}
}

func TestPrepareWorkerExecutableRejectsSymlink(t *testing.T) {
	adapter, _, packageRoot := setupWorkerExecutableStorage(t)
	target := writeWorkerFixture(t, packageRoot, "bin/target"+filepath.Ext(workerExecutableName()), 0o700)
	link := filepath.Join(packageRoot, "bin", workerExecutableName())
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	runtimeDirectory, err := adapter.CreateRuntimeInstanceDirectory(context.Background(), "instance-symlink")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.PrepareWorkerExecutable(context.Background(), domain.PluginID("example.plugin"), "1.2.3", "bin/"+workerExecutableName(), "instance-symlink"); !errors.Is(err, ErrInvalidWorkerExecutable) {
		t.Fatalf("error = %v, want ErrInvalidWorkerExecutable", err)
	}
}

func TestPrepareWorkerExecutableRejectsNonExecutableAndWrongPlatform(t *testing.T) {
	adapter, domain.PluginID("example.plugin"), "1.2.3", packageRoot := setupWorkerExecutableStorage(t)
	runtimeDirectory, err := adapter.CreateRuntimeInstanceDirectory(context.Background(), "instance-mode")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		writeWorkerFixture(t, packageRoot, "bin/worker.dll", 0o600)
		if _, err := adapter.PrepareWorkerExecutable(context.Background(), domain.PluginID("example.plugin"), "1.2.3", "bin/worker.dll", "instance-mode"); !errors.Is(err, ErrInvalidWorkerExecutable) {
			t.Fatalf("wrong-platform error = %v, want ErrInvalidWorkerExecutable", err)
		}
		return
	}
	writeWorkerFixture(t, packageRoot, "bin/worker", 0o600)
	if _, err := adapter.PrepareWorkerExecutable(context.Background(), domain.PluginID("example.plugin"), "1.2.3", "bin/worker", "instance-mode"); !errors.Is(err, ErrInvalidWorkerExecutable) {
		t.Fatalf("non-executable error = %v, want ErrInvalidWorkerExecutable", err)
	}
}

func TestPrepareWorkerExecutableDoesNotOverwritePreparedFile(t *testing.T) {
	adapter, domain.PluginID("example.plugin"), "1.2.3", packageRoot := setupWorkerExecutableStorage(t)
	entryPoint := "bin/" + workerExecutableName()
	mode := os.FileMode(0o600)
	if runtime.GOOS != "windows" {
		mode = 0o700
	}
	writeWorkerFixture(t, packageRoot, entryPoint, mode)
	runtimeDirectory, err := adapter.CreateRuntimeInstanceDirectory(context.Background(), "instance-repeat")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.PrepareWorkerExecutable(context.Background(), domain.PluginID("example.plugin"), "1.2.3", entryPoint, runtimeDirectory); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.PrepareWorkerExecutable(context.Background(), domain.PluginID("example.plugin"), "1.2.3", entryPoint, runtimeDirectory); !errors.Is(err, ErrWorkerExecutableExists) {
		t.Fatalf("second preparation error = %v, want ErrWorkerExecutableExists", err)
	}
}

func TestCreateRuntimeInstanceDirectoryIsPrivateAndExclusive(t *testing.T) {
	adapter, _, _ := setupWorkerExecutableStorage(t)
	ctx := context.Background()
	relative, err := adapter.CreateRuntimeInstanceDirectory(ctx, "private-instance")
	if err != nil {
		t.Fatal(err)
	}
	if relative != "runtime/private-instance" {
		t.Fatalf("runtime directory = %q", relative)
	}
	if _, err := adapter.CreateRuntimeInstanceDirectory(ctx, "private-instance"); !errors.Is(err, ErrWorkerExecutableExists) {
		t.Fatalf("duplicate creation error = %v, want ErrWorkerExecutableExists", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(adapter.layout.PluginStorageRoot(), filepath.FromSlash(relative)))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("runtime directory mode = %o, want 700", info.Mode().Perm())
		}
	}
}
