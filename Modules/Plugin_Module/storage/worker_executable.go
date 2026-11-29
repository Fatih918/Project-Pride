package storage

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"pride-plugin-module/domain"
)

const MaxWorkerExecutableBytes int64 = 128 * 1024 * 1024

var (
	ErrInvalidWorkerExecutable = errors.New("invalid Plugin worker executable")
	ErrWorkerExecutableExists  = errors.New("Plugin worker executable already prepared")
)

// PreparedWorkerExecutable identifies a private per-instance copy of the
// executable bytes read from one immutable installed package.
type PreparedWorkerExecutable struct {
	RelativePath string
	SHA256       string
	Size         int64
}

// CreateRuntimeInstanceDirectory creates a fresh private workspace for one
// host-generated runtime instance and returns its Plugin_Storage-relative path.
func (a *Adapter) CreateRuntimeInstanceDirectory(ctx context.Context, instanceID string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if a == nil || a.layout == nil || a.root == nil {
		return "", ErrInvalidPath
	}
	if err := validateComponent(instanceID); err != nil {
		return "", err
	}
	if err := a.ensureRuntimeRoot(); err != nil {
		return "", err
	}
	relative := path.Join("runtime", instanceID)
	if err := a.root.Mkdir(filepath.FromSlash(relative), 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", ErrWorkerExecutableExists
		}
		return "", fmt.Errorf("create private Plugin runtime workspace: %w", err)
	}
	if runtime.GOOS != "windows" {
		if err := a.root.Chmod(filepath.FromSlash(relative), 0o700); err != nil {
			return "", fmt.Errorf("secure Plugin runtime workspace: %w", err)
		}
	}
	if err := a.validateRuntimeWorkspace(relative); err != nil {
		return "", err
	}
	return relative, nil
}

// PrepareWorkerExecutable validates Manifest.EntryPoint as a package-relative
// native executable, then copies its bytes through the confined storage root
// into the caller-owned private per-instance workspace. It never executes
// package metadata and never overwrites an existing prepared executable.
func (a *Adapter) PrepareWorkerExecutable(
	ctx context.Context,
	pluginID domain.PluginID,
	pluginVersion string,
	entryPoint string,
	runtimeInstanceID string,
) (PreparedWorkerExecutable, error) {
	if err := ctx.Err(); err != nil {
		return PreparedWorkerExecutable{}, err
	}
	if a == nil || a.layout == nil || a.root == nil {
		return PreparedWorkerExecutable{}, ErrInvalidPath
	}
	artifactDirectory, err := a.layout.RelativeInstalledVersionPath(string(pluginID), pluginVersion)
	if err != nil {
		return PreparedWorkerExecutable{}, err
	}
	if err := a.validateInstalledArtifactDirectory(artifactDirectory); err != nil {
		return PreparedWorkerExecutable{}, err
	}
	if err := validateWorkerEntryPoint(entryPoint); err != nil {
		return PreparedWorkerExecutable{}, err
	}
	if err := validateComponent(runtimeInstanceID); err != nil {
		return PreparedWorkerExecutable{}, err
	}
	runtimeDirectory := path.Join("runtime", runtimeInstanceID)
	if err := a.validateRuntimeWorkspace(runtimeDirectory); err != nil {
		return PreparedWorkerExecutable{}, err
	}

	packagePath := path.Join(artifactDirectory, "package")
	packageInfo, err := a.root.Lstat(filepath.FromSlash(packagePath))
	if err != nil || !packageInfo.IsDir() || packageInfo.Mode()&fs.ModeSymlink != 0 {
		return PreparedWorkerExecutable{}, ErrInvalidWorkerExecutable
	}
	packageRoot, err := a.root.OpenRoot(filepath.FromSlash(packagePath))
	if err != nil {
		return PreparedWorkerExecutable{}, fmt.Errorf("open confined installed Plugin package: %w", err)
	}
	defer packageRoot.Close()

	parts := strings.Split(entryPoint, "/")
	current := ""
	for index, part := range parts {
		if err := ctx.Err(); err != nil {
			return PreparedWorkerExecutable{}, err
		}
		if current == "" {
			current = part
		} else {
			current = path.Join(current, part)
		}
		info, statErr := packageRoot.Lstat(filepath.FromSlash(current))
		if statErr != nil {
			return PreparedWorkerExecutable{}, fmt.Errorf("%w: entrypoint component is unavailable", ErrInvalidWorkerExecutable)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return PreparedWorkerExecutable{}, ErrInvalidWorkerExecutable
		}
		if index < len(parts)-1 && !info.IsDir() {
			return PreparedWorkerExecutable{}, ErrInvalidWorkerExecutable
		}
		if index == len(parts)-1 && !info.Mode().IsRegular() {
			return PreparedWorkerExecutable{}, ErrInvalidWorkerExecutable
		}
	}

	source, err := packageRoot.OpenFile(filepath.FromSlash(entryPoint), os.O_RDONLY, 0)
	if err != nil {
		return PreparedWorkerExecutable{}, fmt.Errorf("%w: cannot open entrypoint", ErrInvalidWorkerExecutable)
	}
	defer source.Close()
	sourceInfo, err := source.Stat()
	if err != nil || !sourceInfo.Mode().IsRegular() || sourceInfo.Size() <= 0 || sourceInfo.Size() > MaxWorkerExecutableBytes {
		return PreparedWorkerExecutable{}, ErrInvalidWorkerExecutable
	}
	if err := validateNativeExecutable(entryPoint, sourceInfo.Mode(), source); err != nil {
		return PreparedWorkerExecutable{}, err
	}

	fileName := "worker"
	if runtime.GOOS == "windows" {
		fileName += ".exe"
	}
	relativePath := path.Join(runtimeDirectory, fileName)
	destination, err := a.root.OpenFile(filepath.FromSlash(relativePath), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return PreparedWorkerExecutable{}, ErrWorkerExecutableExists
		}
		return PreparedWorkerExecutable{}, fmt.Errorf("create private worker executable: %w", err)
	}
	removeDestination := true
	defer func() {
		_ = destination.Close()
		if removeDestination {
			_ = a.root.Remove(filepath.FromSlash(relativePath))
		}
	}()

	hasher := sha256.New()
	writer := io.MultiWriter(destination, hasher)
	buffer := make([]byte, 32*1024)
	var copied int64
	for {
		if err := ctx.Err(); err != nil {
			return PreparedWorkerExecutable{}, err
		}
		n, readErr := source.Read(buffer)
		if n > 0 {
			copied += int64(n)
			if copied > MaxWorkerExecutableBytes {
				return PreparedWorkerExecutable{}, ErrInvalidWorkerExecutable
			}
			if _, err := writer.Write(buffer[:n]); err != nil {
				return PreparedWorkerExecutable{}, fmt.Errorf("copy verified worker executable: %w", err)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return PreparedWorkerExecutable{}, fmt.Errorf("read verified worker executable: %w", readErr)
		}
		if n == 0 {
			return PreparedWorkerExecutable{}, io.ErrNoProgress
		}
	}
	if copied != sourceInfo.Size() || copied == 0 {
		return PreparedWorkerExecutable{}, ErrInvalidWorkerExecutable
	}
	if err := destination.Sync(); err != nil {
		return PreparedWorkerExecutable{}, fmt.Errorf("sync private worker executable: %w", err)
	}
	if err := destination.Close(); err != nil {
		return PreparedWorkerExecutable{}, fmt.Errorf("close private worker executable: %w", err)
	}
	if runtime.GOOS != "windows" {
		if err := a.root.Chmod(filepath.FromSlash(relativePath), 0o700); err != nil {
			return PreparedWorkerExecutable{}, fmt.Errorf("set private worker executable mode: %w", err)
		}
	}
	info, err := a.root.Lstat(filepath.FromSlash(relativePath))
	if err != nil || !info.Mode().IsRegular() || info.Mode()&fs.ModeSymlink != 0 || info.Size() != copied {
		return PreparedWorkerExecutable{}, ErrInvalidWorkerExecutable
	}
	removeDestination = false
	return PreparedWorkerExecutable{
		RelativePath: relativePath,
		SHA256:       hex.EncodeToString(hasher.Sum(nil)),
		Size:         copied,
	}, nil
}

func (a *Adapter) ensureRuntimeRoot() error {
	info, err := a.root.Lstat("runtime")
	if errors.Is(err, os.ErrNotExist) {
		if err := a.root.Mkdir("runtime", 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("create Plugin runtime root: %w", err)
		}
		info, err = a.root.Lstat("runtime")
	}
	if err != nil || !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return ErrInvalidPath
	}
	if runtime.GOOS != "windows" {
		if err := a.root.Chmod("runtime", 0o700); err != nil {
			return fmt.Errorf("secure Plugin runtime root: %w", err)
		}
	}
	return nil
}

func (a *Adapter) validateRuntimeWorkspace(value string) error {
	if a == nil || a.layout == nil || a.root == nil || value == "" ||
		strings.Contains(value, "\\") || path.Clean(value) != value {
		return ErrInvalidPath
	}
	parts := strings.Split(value, "/")
	if len(parts) != 2 || parts[0] != "runtime" || validateComponent(parts[1]) != nil {
		return ErrInvalidPath
	}
	if err := a.ensureRuntimeRoot(); err != nil {
		return err
	}
	info, err := a.root.Lstat(filepath.FromSlash(value))
	if err != nil || !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return ErrInvalidPath
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return ErrInvalidPath
	}
	return nil
}

func validateWorkerEntryPoint(value string) error {
	if value == "" || len([]byte(value)) > 240 || strings.ContainsAny(value, "\\\x00:?#") ||
		strings.HasPrefix(value, "/") || path.Clean(value) != value {
		return ErrInvalidWorkerExecutable
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." {
			return ErrInvalidWorkerExecutable
		}
	}
	return nil
}

func validateNativeExecutable(entryPoint string, mode fs.FileMode, source *os.File) error {
	if runtime.GOOS != "windows" && mode.Perm()&0o111 == 0 {
		return ErrInvalidWorkerExecutable
	}
	if runtime.GOOS == "windows" && !strings.EqualFold(path.Ext(entryPoint), ".exe") {
		return ErrInvalidWorkerExecutable
	}
	machine, err := readNativeMachine(source)
	if err != nil || !nativeArchitectureMatches(machine) {
		return ErrInvalidWorkerExecutable
	}
	return nil
}

// readNativeMachine reads only the bounded executable header needed to confirm
// the host OS format and machine type. It deliberately avoids general-purpose
// object-file parsers on untrusted Marketplace package bytes.
func readNativeMachine(source *os.File) (uint16, error) {
	info, err := source.Stat()
	if err != nil || info.Size() < 20 {
		return 0, ErrInvalidWorkerExecutable
	}
	switch runtime.GOOS {
	case "linux":
		var header [20]byte
		if _, err := source.ReadAt(header[:], 0); err != nil ||
			string(header[:4]) != "\\x7fELF" {
			return 0, ErrInvalidWorkerExecutable
		}
		var order binary.ByteOrder
		switch header[5] {
		case 1:
			order = binary.LittleEndian
		case 2:
			order = binary.BigEndian
		default:
			return 0, ErrInvalidWorkerExecutable
		}
		return order.Uint16(header[18:20]), nil
	case "darwin":
		var header [8]byte
		if _, err := source.ReadAt(header[:], 0); err != nil {
			return 0, ErrInvalidWorkerExecutable
		}
		var order binary.ByteOrder
		switch binary.BigEndian.Uint32(header[:4]) {
		case 0xfeedface, 0xfeedfacf:
			order = binary.BigEndian
		case 0xcefaedfe, 0xcffaedfe:
			order = binary.LittleEndian
		default:
			return 0, ErrInvalidWorkerExecutable
		}
		return uint16(order.Uint32(header[4:8]) & 0xffff), nil
	case "windows":
		if info.Size() < 64 {
			return 0, ErrInvalidWorkerExecutable
		}
		var dosHeader [64]byte
		if _, err := source.ReadAt(dosHeader[:], 0); err != nil ||
			string(dosHeader[:2]) != "MZ" {
			return 0, ErrInvalidWorkerExecutable
		}
		offset := int64(binary.LittleEndian.Uint32(dosHeader[0x3c:0x40]))
		if offset < 64 || offset > 1<<20 || offset+6 > info.Size() {
			return 0, ErrInvalidWorkerExecutable
		}
		var peHeader [6]byte
		if _, err := source.ReadAt(peHeader[:], offset); err != nil ||
			string(peHeader[:4]) != "PE\\x00\\x00" {
			return 0, ErrInvalidWorkerExecutable
		}
		return binary.LittleEndian.Uint16(peHeader[4:6]), nil
	default:
		return 0, ErrInvalidWorkerExecutable
	}
}

func nativeArchitectureMatches(machine uint16) bool {
	switch runtime.GOOS {
	case "linux":
		switch runtime.GOARCH {
		case "amd64":
			return machine == 62 // EM_X86_64
		case "arm64":
			return machine == 183 // EM_AARCH64
		case "386":
			return machine == 3 // EM_386
		case "arm":
			return machine == 40 // EM_ARM
		case "riscv64":
			return machine == 243 // EM_RISCV
		case "ppc64", "ppc64le":
			return machine == 21 // EM_PPC64
		case "s390x":
			return machine == 22 // EM_S390
		}
	case "darwin":
		switch runtime.GOARCH {
		case "amd64":
			return machine == 0x0007 // CPU_TYPE_X86_64 low 16 bits
		case "arm64":
			return machine == 0x000c // CPU_TYPE_ARM64 low 16 bits
		case "386":
			return machine == 7 // CPU_TYPE_I386
		case "arm":
			return machine == 12 // CPU_TYPE_ARM
		}
	case "windows":
		switch runtime.GOARCH {
		case "amd64":
			return machine == 0x8664 // IMAGE_FILE_MACHINE_AMD64
		case "arm64":
			return machine == 0xaa64 // IMAGE_FILE_MACHINE_ARM64
		case "386":
			return machine == 0x014c // IMAGE_FILE_MACHINE_I386
		case "arm":
			return machine == 0x01c4 // IMAGE_FILE_MACHINE_ARMNT
		}
	}
	return false
}
