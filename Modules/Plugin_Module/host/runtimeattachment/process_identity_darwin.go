//go:build darwin

package runtimeattachment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

type darwinProcessIdentity struct{}

func NewProcessIdentityPort() ProcessIdentityPort {
	return darwinProcessIdentity{}
}

func (darwinProcessIdentity) Capture(ctx context.Context, handle ProcessHandle, expectedExecutableSHA256 string) (ProcessLocator, error) {
	if ctx == nil || handle == nil || handle.PID() <= 0 || handle.PID() > 1<<31-1 || !validSHA256(expectedExecutableSHA256) {
		return ProcessLocator{}, ErrInvalidRecord
	}
	if err := ctx.Err(); err != nil {
		return ProcessLocator{}, err
	}

	pid := int(handle.PID())
	before, err := readDarwinProcessIdentity(pid)
	if err != nil {
		return ProcessLocator{}, err
	}
	executable, err := inspectDarwinExecutable(pid)
	if err != nil {
		return ProcessLocator{}, err
	}
	after, err := readDarwinProcessIdentity(pid)
	if err != nil {
		return ProcessLocator{}, err
	}
	if before.generation != after.generation || before.uid != after.uid || before.path != after.path {
		return ProcessLocator{}, errors.New("process identity changed during capture")
	}
	if executable.digest != expectedExecutableSHA256 {
		return ProcessLocator{}, errors.New("process executable digest does not match verified artifact")
	}

	return ProcessLocator{
		PID:                int64(pid),
		ProcessGeneration:  before.generation,
		OSIdentity:         strconv.FormatUint(uint64(before.uid), 10),
		ExecutableIdentity: executable.identity,
	}, nil
}

func (darwinProcessIdentity) Verify(ctx context.Context, locator ProcessLocator) (ProcessPresence, error) {
	if ctx == nil || locator.Validate(true) != nil {
		return ProcessUnknown, ErrInvalidRecord
	}
	if err := ctx.Err(); err != nil {
		return ProcessUnknown, err
	}

	pid := int(locator.PID)
	before, err := readDarwinProcessIdentity(pid)
	if err != nil {
		if errors.Is(err, unix.ESRCH) || errors.Is(err, os.ErrNotExist) {
			return ProcessAbsent, nil
		}
		return ProcessUnknown, err
	}
	if before.generation != locator.ProcessGeneration {
		return ProcessAbsent, nil
	}

	executable, err := inspectDarwinExecutable(pid)
	if err != nil {
		return ProcessUnknown, err
	}
	after, err := readDarwinProcessIdentity(pid)
	if err != nil {
		if errors.Is(err, unix.ESRCH) || errors.Is(err, os.ErrNotExist) {
			return ProcessAbsent, nil
		}
		return ProcessUnknown, err
	}
	if before.generation != after.generation || before.uid != after.uid || before.path != after.path {
		return ProcessUnknown, errors.New("process identity changed during verification")
	}
	if strconv.FormatUint(uint64(before.uid), 10) != locator.OSIdentity ||
		executable.identity != locator.ExecutableIdentity {
		return ProcessUnknown, errors.New("live process identity does not match attachment record")
	}
	return ProcessPresent, nil
}

type darwinProcessSnapshot struct {
	generation string
	uid        uint32
	path       string
}

func readDarwinProcessIdentity(pid int) (darwinProcessSnapshot, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return darwinProcessSnapshot{}, err
	}
	if int(info.Proc.P_pid) != pid || info.Proc.P_starttime.Sec <= 0 || info.Proc.P_starttime.Usec < 0 || info.Proc.P_starttime.Usec >= 1_000_000 {
		return darwinProcessSnapshot{}, errors.New("invalid Darwin process information")
	}
	boot, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return darwinProcessSnapshot{}, err
	}
	if boot.Sec <= 0 || boot.Usec < 0 || boot.Usec >= 1_000_000 {
		return darwinProcessSnapshot{}, errors.New("invalid Darwin boot time")
	}

	rawPath, err := unix.SysctlRaw("kern.proc.pathname", pid)
	if err != nil {
		return darwinProcessSnapshot{}, err
	}
	path := strings.TrimRight(string(rawPath), "\x00")
	if path == "" || !filepath.IsAbs(path) || strings.IndexByte(path, 0) >= 0 {
		return darwinProcessSnapshot{}, errors.New("invalid Darwin process executable path")
	}

	generation := fmt.Sprintf("%d.%06d:%d.%06d",
		boot.Sec, boot.Usec, info.Proc.P_starttime.Sec, info.Proc.P_starttime.Usec)
	return darwinProcessSnapshot{
		generation: generation,
		uid:        info.Eproc.Ucred.Uid,
		path:       path,
	}, nil
}

type darwinExecutableIdentity struct {
	identity string
	digest   string
}

func inspectDarwinExecutable(pid int) (darwinExecutableIdentity, error) {
	rawPath, err := unix.SysctlRaw("kern.proc.pathname", pid)
	if err != nil {
		return darwinExecutableIdentity{}, err
	}
	path := strings.TrimRight(string(rawPath), "\x00")
	if path == "" || !filepath.IsAbs(path) || strings.IndexByte(path, 0) >= 0 {
		return darwinExecutableIdentity{}, errors.New("invalid Darwin process executable path")
	}

	var pathStat unix.Stat_t
	if err := unix.Stat(path, &pathStat); err != nil {
		return darwinExecutableIdentity{}, err
	}
	if pathStat.Mode&unix.S_IFMT != unix.S_IFREG || pathStat.Size <= 0 || pathStat.Size > maxExecutableBytes {
		return darwinExecutableIdentity{}, errors.New("Darwin process executable is not a bounded regular file")
	}

	file, err := os.Open(path)
	if err != nil {
		return darwinExecutableIdentity{}, err
	}
	defer file.Close()

	var openedStat unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &openedStat); err != nil {
		return darwinExecutableIdentity{}, err
	}
	if openedStat.Dev != pathStat.Dev || openedStat.Ino != pathStat.Ino ||
		openedStat.Gen != pathStat.Gen || openedStat.Size != pathStat.Size {
		return darwinExecutableIdentity{}, errors.New("Darwin executable changed while opening")
	}

	hasher := sha256.New()
	written, err := io.Copy(hasher, io.LimitReader(file, maxExecutableBytes+1))
	if err != nil {
		return darwinExecutableIdentity{}, err
	}
	if written != pathStat.Size || written > maxExecutableBytes {
		return darwinExecutableIdentity{}, errors.New("Darwin executable size changed during inspection")
	}
	digest := hex.EncodeToString(hasher.Sum(nil))
	identity := fmt.Sprintf("%d:%d:%d:%s", pathStat.Dev, pathStat.Ino, pathStat.Gen, digest)
	return darwinExecutableIdentity{identity: identity, digest: digest}, nil
}
