//go:build windows

package runtimeattachment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"
)

const (
	processIdentityAccess = windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.SYNCHRONIZE
	maxImagePathChars      = 32768
)

type windowsProcessIdentity struct{}

func NewProcessIdentityPort() ProcessIdentityPort {
	return windowsProcessIdentity{}
}

func (windowsProcessIdentity) Capture(ctx context.Context, handle ProcessHandle, expectedExecutableSHA256 string) (ProcessLocator, error) {
	if ctx == nil || handle == nil || handle.PID() <= 0 || handle.PID() > 1<<32-1 || !validSHA256(expectedExecutableSHA256) {
		return ProcessLocator{}, ErrInvalidRecord
	}
	if err := ctx.Err(); err != nil {
		return ProcessLocator{}, err
	}

	pid := uint32(handle.PID())
	process, err := windows.OpenProcess(processIdentityAccess, false, pid)
	if err != nil {
		return ProcessLocator{}, err
	}
	defer windows.CloseHandle(process)

	before, err := readWindowsProcessIdentity(process)
	if err != nil {
		return ProcessLocator{}, err
	}
	executable, err := inspectWindowsExecutable(ctx, before.path)
	if err != nil {
		return ProcessLocator{}, err
	}
	after, err := readWindowsProcessIdentity(process)
	if err != nil {
		return ProcessLocator{}, err
	}
	if before.generation != after.generation || before.sid != after.sid || before.path != after.path {
		return ProcessLocator{}, errors.New("process identity changed during capture")
	}
	if executable.digest != expectedExecutableSHA256 {
		return ProcessLocator{}, errors.New("process executable digest does not match verified artifact")
	}
	if err := ensureWindowsProcessAlive(process); err != nil {
		return ProcessLocator{}, err
	}
	if err := ctx.Err(); err != nil {
		return ProcessLocator{}, err
	}

	return ProcessLocator{
		PID:                int64(pid),
		ProcessGeneration:  before.generation,
		OSIdentity:         before.sid,
		ExecutableIdentity: executable.identity,
	}, nil
}

func (windowsProcessIdentity) Verify(ctx context.Context, locator ProcessLocator) (ProcessPresence, error) {
	if ctx == nil || locator.Validate(true) != nil {
		return ProcessUnknown, ErrInvalidRecord
	}
	if err := ctx.Err(); err != nil {
		return ProcessUnknown, err
	}

	process, err := windows.OpenProcess(processIdentityAccess, false, uint32(locator.PID))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return ProcessAbsent, nil
		}
		return ProcessUnknown, err
	}
	defer windows.CloseHandle(process)

	before, err := readWindowsProcessIdentity(process)
	if err != nil {
		return ProcessUnknown, err
	}
	if before.generation != locator.ProcessGeneration {
		return ProcessAbsent, nil
	}

	executable, err := inspectWindowsExecutable(ctx, before.path)
	if err != nil {
		return ProcessUnknown, err
	}
	after, err := readWindowsProcessIdentity(process)
	if err != nil {
		return ProcessUnknown, err
	}
	if before.generation != after.generation || before.sid != after.sid || before.path != after.path {
		return ProcessUnknown, errors.New("process identity changed during verification")
	}
	if before.sid != locator.OSIdentity || executable.identity != locator.ExecutableIdentity {
		return ProcessUnknown, errors.New("live process identity does not match attachment record")
	}
	if err := ensureWindowsProcessAlive(process); err != nil {
		if errors.Is(err, errWindowsProcessExited) {
			return ProcessAbsent, nil
		}
		return ProcessUnknown, err
	}
	if err := ctx.Err(); err != nil {
		return ProcessUnknown, err
	}
	return ProcessPresent, nil
}

type windowsProcessSnapshot struct {
	generation string
	sid        string
	path       string
}

func readWindowsProcessIdentity(process windows.Handle) (windowsProcessSnapshot, error) {
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(process, &creation, &exit, &kernel, &user); err != nil {
		return windowsProcessSnapshot{}, err
	}
	created := uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime)
	if created == 0 {
		return windowsProcessSnapshot{}, errors.New("invalid Windows process creation time")
	}

	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return windowsProcessSnapshot{}, err
	}
	defer token.Close()
	tokenUser, err := token.GetTokenUser()
	if err != nil {
		return windowsProcessSnapshot{}, err
	}
	sid, err := tokenUser.User.Sid.String()
	if err != nil {
		return windowsProcessSnapshot{}, err
	}
	if sid == "" || len(sid) > 256 {
		return windowsProcessSnapshot{}, errors.New("invalid Windows process user SID")
	}

	path, err := readWindowsExecutablePath(process)
	if err != nil {
		return windowsProcessSnapshot{}, err
	}
	return windowsProcessSnapshot{
		generation: strconv.FormatUint(created, 10),
		sid:        sid,
		path:       path,
	}, nil
}

func readWindowsExecutablePath(process windows.Handle) (string, error) {
	buffer := make([]uint16, maxImagePathChars)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(process, 0, &buffer[0], &size); err != nil {
		return "", err
	}
	if size == 0 || size >= uint32(len(buffer)) {
		return "", errors.New("invalid Windows process image path length")
	}
	path := windows.UTF16ToString(buffer[:size])
	if path == "" || !filepath.IsAbs(path) || strings.IndexByte(path, 0) >= 0 {
		return "", errors.New("invalid Windows process executable path")
	}
	return path, nil
}

type windowsExecutableIdentity struct {
	identity string
	digest   string
}

func inspectWindowsExecutable(ctx context.Context, path string) (windowsExecutableIdentity, error) {
	if ctx == nil || path == "" || !filepath.IsAbs(path) || strings.IndexByte(path, 0) >= 0 {
		return windowsExecutableIdentity{}, ErrInvalidRecord
	}
	handle, err := windows.CreateFile(
		windows.StringToUTF16Ptr(path),
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return windowsExecutableIdentity{}, err
	}
	file := os.NewFile(uintptr(handle), path)
	if file == nil {
		_ = windows.CloseHandle(handle)
		return windowsExecutableIdentity{}, errors.New("unable to wrap Windows executable handle")
	}
	defer file.Close()

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return windowsExecutableIdentity{}, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return windowsExecutableIdentity{}, errors.New("Windows process executable is not a regular file")
	}
	size := uint64(info.FileSizeHigh)<<32 | uint64(info.FileSizeLow)
	if size == 0 || size > uint64(maxExecutableBytes) {
		return windowsExecutableIdentity{}, errors.New("Windows process executable exceeds the inspection size limit")
	}

	hasher := sha256.New()
	buffer := make([]byte, 64*1024)
	var written uint64
	for {
		if err := ctx.Err(); err != nil {
			return windowsExecutableIdentity{}, err
		}
		n, readErr := file.Read(buffer)
		if n > 0 {
			written += uint64(n)
			if written > uint64(maxExecutableBytes) {
				return windowsExecutableIdentity{}, errors.New("Windows process executable exceeds the inspection size limit")
			}
			if _, err := hasher.Write(buffer[:n]); err != nil {
				return windowsExecutableIdentity{}, err
			}
		}
		if readErr != nil {
			if errors.Is(readErr, os.ErrClosed) {
				return windowsExecutableIdentity{}, readErr
			}
			if readErr.Error() == "EOF" {
				break
			}
			return windowsExecutableIdentity{}, readErr
		}
	}
	if written != size {
		return windowsExecutableIdentity{}, errors.New("Windows executable size changed during inspection")
	}

	digest := hex.EncodeToString(hasher.Sum(nil))
	fileID := uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)
	identity := fmt.Sprintf("%d:%d:%s", info.VolumeSerialNumber, fileID, digest)
	return windowsExecutableIdentity{identity: identity, digest: digest}, nil
}

var errWindowsProcessExited = errors.New("Windows process has exited")

func ensureWindowsProcessAlive(process windows.Handle) error {
	status, err := windows.WaitForSingleObject(process, 0)
	if err != nil {
		return err
	}
	switch status {
	case windows.WAIT_TIMEOUT:
		return nil
	case windows.WAIT_OBJECT_0:
		return errWindowsProcessExited
	default:
		return fmt.Errorf("unexpected Windows process wait status: %d", status)
	}
}
