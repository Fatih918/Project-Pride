//go:build linux

package runtimeattachment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
)

const maxExecutableBytes = 128 * 1024 * 1024

type linuxProcessIdentity struct{}

func NewProcessIdentityPort() ProcessIdentityPort {
	return linuxProcessIdentity{}
}

func (linuxProcessIdentity) Capture(ctx context.Context, handle ProcessHandle, expectedExecutableSHA256 string) (ProcessLocator, error) {
	if ctx == nil || handle == nil || handle.PID() <= 0 || handle.PID() > 1<<31-1 || !validSHA256(expectedExecutableSHA256) {
		return ProcessLocator{}, ErrInvalidRecord
	}
	if err := ctx.Err(); err != nil {
		return ProcessLocator{}, err
	}

	pid := int(handle.PID())
	before, err := readLinuxProcessGeneration(pid)
	if err != nil {
		return ProcessLocator{}, err
	}
	uid, err := readLinuxEffectiveUID(pid)
	if err != nil {
		return ProcessLocator{}, err
	}
	executable, err := inspectLinuxExecutable(pid)
	if err != nil {
		return ProcessLocator{}, err
	}
	after, err := readLinuxProcessGeneration(pid)
	if err != nil {
		return ProcessLocator{}, err
	}
	if before != after {
		return ProcessLocator{}, errors.New("process identity changed during capture")
	}
	if executable.digest != expectedExecutableSHA256 {
		return ProcessLocator{}, errors.New("process executable digest does not match verified artifact")
	}

	return ProcessLocator{
		PID:                int64(pid),
		ProcessGeneration:  before,
		OSIdentity:         strconv.FormatUint(uint64(uid), 10),
		ExecutableIdentity: executable.identity,
	}, nil
}

func (linuxProcessIdentity) Verify(ctx context.Context, locator ProcessLocator) (ProcessPresence, error) {
	if ctx == nil || locator.Validate(true) != nil {
		return ProcessUnknown, ErrInvalidRecord
	}
	if err := ctx.Err(); err != nil {
		return ProcessUnknown, err
	}

	pid := int(locator.PID)
	before, err := readLinuxProcessGeneration(pid)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			return ProcessAbsent, nil
		}
		return ProcessUnknown, err
	}
	if before != locator.ProcessGeneration {
		// The PID now identifies a different process generation.
		return ProcessAbsent, nil
	}

	uid, err := readLinuxEffectiveUID(pid)
	if err != nil {
		return ProcessUnknown, err
	}
	executable, err := inspectLinuxExecutable(pid)
	if err != nil {
		return ProcessUnknown, err
	}
	after, err := readLinuxProcessGeneration(pid)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			return ProcessAbsent, nil
		}
		return ProcessUnknown, err
	}
	if before != after {
		return ProcessUnknown, errors.New("process identity changed during verification")
	}
	if strconv.FormatUint(uint64(uid), 10) != locator.OSIdentity ||
		executable.identity != locator.ExecutableIdentity {
		return ProcessUnknown, errors.New("live process identity does not match attachment record")
	}
	return ProcessPresent, nil
}

type linuxExecutableIdentity struct {
	identity string
	digest   string
}

func readLinuxProcessGeneration(pid int) (string, error) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", err
	}
	// The comm field is parenthesized and may itself contain spaces or ')'.
	closeParen := strings.LastIndexByte(string(stat), ')')
	if closeParen < 0 || closeParen+1 >= len(stat) {
		return "", errors.New("invalid Linux proc stat record")
	}
	fields := strings.Fields(string(stat[closeParen+1:]))
	// fields[0] is field 3 (state); starttime is field 22.
	if len(fields) <= 19 {
		return "", errors.New("Linux proc stat record lacks start time")
	}
	startTime := fields[19]
	if _, err := strconv.ParseUint(startTime, 10, 64); err != nil {
		return "", errors.New("invalid Linux process start time")
	}
	bootID, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	boot := strings.TrimSpace(string(bootID))
	if boot == "" || len(boot) > 64 {
		return "", errors.New("invalid Linux boot identifier")
	}
	return boot + ":" + startTime, nil
}

func readLinuxEffectiveUID(pid int) (uint32, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "Uid:") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "Uid:"))
		if len(fields) < 2 {
			return 0, errors.New("invalid Linux process UID record")
		}
		uid, err := strconv.ParseUint(fields[1], 10, 32)
		if err != nil {
			return 0, errors.New("invalid Linux effective UID")
		}
		return uint32(uid), nil
	}
	return 0, errors.New("Linux process effective UID is unavailable")
}

func inspectLinuxExecutable(pid int) (linuxExecutableIdentity, error) {
	path := fmt.Sprintf("/proc/%d/exe", pid)
	info, err := os.Stat(path)
	if err != nil {
		return linuxExecutableIdentity{}, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxExecutableBytes {
		return linuxExecutableIdentity{}, errors.New("Linux process executable is not a bounded regular file")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return linuxExecutableIdentity{}, errors.New("Linux executable file identity is unavailable")
	}

	file, err := os.Open(path)
	if err != nil {
		return linuxExecutableIdentity{}, err
	}
	defer file.Close()

	openedInfo, err := file.Stat()
	if err != nil {
		return linuxExecutableIdentity{}, err
	}
	openedStat, ok := openedInfo.Sys().(*syscall.Stat_t)
	if !ok || openedStat.Dev != stat.Dev || openedStat.Ino != stat.Ino {
		return linuxExecutableIdentity{}, errors.New("Linux executable changed while opening")
	}

	hasher := sha256.New()
	written, err := io.Copy(hasher, io.LimitReader(file, maxExecutableBytes+1))
	if err != nil {
		return linuxExecutableIdentity{}, err
	}
	if written != info.Size() || written > maxExecutableBytes {
		return linuxExecutableIdentity{}, errors.New("Linux executable size changed during inspection")
	}
	digest := hex.EncodeToString(hasher.Sum(nil))
	identity := fmt.Sprintf("%d:%d:%s", uint64(stat.Dev), stat.Ino, digest)
	return linuxExecutableIdentity{identity: identity, digest: digest}, nil
}

func validSHA256(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
