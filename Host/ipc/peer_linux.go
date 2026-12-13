//go:build linux

// Package ipc captures kernel-authenticated Linux Unix-domain socket peer
// evidence. It does not resolve that evidence to a workload registration;
// that decision belongs to the Host identity registry.
package ipc

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const maxExecutableBytes int64 = 128 << 20

var (
	ErrPeerEvidence = errors.New("Linux IPC peer evidence is unavailable or inconsistent")
	ErrUnsupportedPeer = errors.New("IPC connection is not a Linux Unix-domain socket")
)

// PeerEvidence is a point-in-time snapshot derived from SO_PEERCRED and procfs.
// It is evidence for registration lookup, not an authorization decision.
type PeerEvidence struct {
	PID int
	UID uint32
	GID uint32
	ProcessGeneration string
	ExecutableIdentity string
	ExecutableSHA256 string
	CgroupPath string
	BootID string
}

// CaptureUnixPeer obtains immutable socket credentials from the kernel, then
// binds them to a stable process generation and independently observed
// executable, effective IDs, and unified cgroup membership.
func CaptureUnixPeer(conn *net.UnixConn) (PeerEvidence, error) {
	if conn == nil {
		return PeerEvidence{}, ErrUnsupportedPeer
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return PeerEvidence{}, fmt.Errorf("%w: obtain socket descriptor: %v", ErrPeerEvidence, err)
	}
	var cred *unix.Ucred
	var controlErr error
	if err := raw.Control(func(fd uintptr) {
		cred, controlErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return PeerEvidence{}, fmt.Errorf("%w: inspect socket peer: %v", ErrPeerEvidence, err)
	}
	if controlErr != nil || cred == nil || cred.Pid <= 0 {
		return PeerEvidence{}, ErrPeerEvidence
	}
	evidence, err := captureProcessEvidence("/proc", int(cred.Pid))
	if err != nil {
		return PeerEvidence{}, fmt.Errorf("%w: inspect peer process: %v", ErrPeerEvidence, err)
	}
	if evidence.UID != cred.Uid || evidence.GID != cred.Gid {
		return PeerEvidence{}, ErrPeerEvidence
	}
	evidence.UID = cred.Uid
	evidence.GID = cred.Gid
	return evidence, nil
}

func captureProcessEvidence(procRoot string, pid int) (PeerEvidence, error) {
	if pid <= 0 || procRoot == "" {
		return PeerEvidence{}, ErrPeerEvidence
	}
	generationBefore, bootID, err := readProcessGeneration(procRoot, pid)
	if err != nil { return PeerEvidence{}, err }
	uid, gid, err := readEffectiveIDs(procRoot, pid)
	if err != nil { return PeerEvidence{}, err }
	executable, digest, err := inspectExecutable(procRoot, pid)
	if err != nil { return PeerEvidence{}, err }
	cgroup, err := readUnifiedCgroup(procRoot, pid)
	if err != nil { return PeerEvidence{}, err }
	generationAfter, bootAfter, err := readProcessGeneration(procRoot, pid)
	if err != nil { return PeerEvidence{}, err }
	uidAfter, gidAfter, err := readEffectiveIDs(procRoot, pid)
	if err != nil { return PeerEvidence{}, err }
	executableAfter, _, err := inspectExecutable(procRoot, pid)
	if err != nil { return PeerEvidence{}, err }
	cgroupAfter, err := readUnifiedCgroup(procRoot, pid)
	if err != nil { return PeerEvidence{}, err }
	if generationBefore != generationAfter || bootID != bootAfter ||
		uid != uidAfter || gid != gidAfter ||
		executable != executableAfter || cgroup != cgroupAfter {
		return PeerEvidence{}, ErrPeerEvidence
	}
	return PeerEvidence{
		PID: pid, UID: uid, GID: gid,
		ProcessGeneration: generationBefore,
		ExecutableIdentity: executable,
		ExecutableSHA256: digest,
		CgroupPath: cgroup,
		BootID: bootID,
	}, nil
}

func readProcessGeneration(procRoot string, pid int) (string, string, error) {
	stat, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
	if err != nil { return "", "", err }
	text := string(stat)
	closeParen := strings.LastIndexByte(text, ')')
	if closeParen < 0 || closeParen+1 >= len(text) { return "", "", ErrPeerEvidence }
	fields := strings.Fields(text[closeParen+1:])
	// fields[0] is proc stat field 3; starttime is field 22.
	if len(fields) <= 19 { return "", "", ErrPeerEvidence }
	startTime := fields[19]
	if _, err := strconv.ParseUint(startTime, 10, 64); err != nil { return "", "", ErrPeerEvidence }
	bootBytes, err := os.ReadFile(filepath.Join(procRoot, "sys/kernel/random/boot_id"))
	if err != nil { return "", "", err }
	bootID := strings.TrimSpace(string(bootBytes))
	if bootID == "" || len(bootID) > 64 { return "", "", ErrPeerEvidence }
	return bootID + ":" + startTime, bootID, nil
}

func readEffectiveIDs(procRoot string, pid int) (uint32, uint32, error) {
	data, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "status"))
	if err != nil { return 0, 0, err }
	var uid, gid uint32
	var haveUID, haveGID bool
	for _, line := range strings.Split(string(data), "\n") {
		switch {
		case strings.HasPrefix(line, "Uid:"):
			fields := strings.Fields(strings.TrimPrefix(line, "Uid:"))
			if len(fields) < 2 { return 0, 0, ErrPeerEvidence }
			value, parseErr := strconv.ParseUint(fields[1], 10, 32)
			if parseErr != nil { return 0, 0, ErrPeerEvidence }
			uid, haveUID = uint32(value), true
		case strings.HasPrefix(line, "Gid:"):
			fields := strings.Fields(strings.TrimPrefix(line, "Gid:"))
			if len(fields) < 2 { return 0, 0, ErrPeerEvidence }
			value, parseErr := strconv.ParseUint(fields[1], 10, 32)
			if parseErr != nil { return 0, 0, ErrPeerEvidence }
			gid, haveGID = uint32(value), true
		}
	}
	if !haveUID || !haveGID { return 0, 0, ErrPeerEvidence }
	return uid, gid, nil
}

func inspectExecutable(procRoot string, pid int) (string, string, error) {
	path := filepath.Join(procRoot, strconv.Itoa(pid), "exe")
	info, err := os.Stat(path)
	if err != nil { return "", "", err }
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxExecutableBytes {
		return "", "", ErrPeerEvidence
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok { return "", "", ErrPeerEvidence }
	file, err := os.Open(path)
	if err != nil { return "", "", err }
	defer file.Close()
	opened, err := file.Stat()
	if err != nil { return "", "", err }
	openedStat, ok := opened.Sys().(*syscall.Stat_t)
	if !ok || openedStat.Dev != stat.Dev || openedStat.Ino != stat.Ino {
		return "", "", ErrPeerEvidence
	}
	hash := sha256.New()
	written, err := io.Copy(hash, io.LimitReader(file, maxExecutableBytes+1))
	if err != nil { return "", "", err }
	if written != info.Size() || written > maxExecutableBytes { return "", "", ErrPeerEvidence }
	digest := hex.EncodeToString(hash.Sum(nil))
	identity := fmt.Sprintf("%d:%d:%s", uint64(stat.Dev), stat.Ino, digest)
	return identity, digest, nil
}

func readUnifiedCgroup(procRoot string, pid int) (string, error) {
	data, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "cgroup"))
	if err != nil { return "", err }
	var unified string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 { return "", ErrPeerEvidence }
		if parts[0] != "0" || parts[1] != "" { continue }
		if unified != "" { return "", ErrPeerEvidence }
		unified = parts[2]
	}
	if unified == "" || !filepath.IsAbs(unified) || filepath.Clean(unified) != unified || strings.Contains(unified, "\\") {
		return "", ErrPeerEvidence
	}
	return unified, nil
}
