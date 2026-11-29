//go:build windows

package runtimeprocess

import (
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type windowsJobBoundary struct {
	mu  sync.Mutex
	job windows.Handle
}

func configureProcess(command *exec.Cmd) error {
	if command == nil {
		return ErrInvalidLaunchRequest
	}
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	// Keep the primary thread suspended until it has been assigned to the
	// host-owned Job Object. This closes the child-process escape window.
	command.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	return nil
}

func attachProcessBoundary(command *exec.Cmd) (processBoundary, error) {
	if command == nil || command.Process == nil || command.Process.Pid <= 0 {
		return nil, ErrProcessNotRunning
	}

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	boundary := &windowsJobBoundary{job: job}

	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)),
		uint32(unsafe.Sizeof(limits)),
	); err != nil {
		_ = boundary.Close()
		return nil, err
	}

	processHandle, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(command.Process.Pid),
	)
	if err != nil {
		_ = boundary.Close()
		return nil, err
	}
	assignErr := windows.AssignProcessToJobObject(job, processHandle)
	_ = windows.CloseHandle(processHandle)
	if assignErr != nil {
		_ = boundary.Close()
		return nil, assignErr
	}

	thread, err := openPrimaryThread(uint32(command.Process.Pid))
	if err != nil {
		_ = windows.TerminateJobObject(job, 1)
		_ = boundary.Close()
		return nil, err
	}
	defer windows.CloseHandle(thread)

	previousSuspendCount, err := windows.ResumeThread(thread)
	if err != nil {
		_ = windows.TerminateJobObject(job, 1)
		_ = boundary.Close()
		return nil, err
	}
	if previousSuspendCount != 1 {
		_ = windows.TerminateJobObject(job, 1)
		_ = boundary.Close()
		return nil, errors.New("Plugin worker primary thread had an unexpected suspend count")
	}

	return boundary, nil
}

func openPrimaryThread(processID uint32) (windows.Handle, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(snapshot)

	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	if err := windows.Thread32First(snapshot, &entry); err != nil {
		return 0, err
	}

	var primaryThreadID uint32
	for {
		if entry.OwnerProcessID == processID {
			if primaryThreadID != 0 {
				return 0, errors.New("Plugin worker has an unexpected additional thread before resume")
			}
			primaryThreadID = entry.ThreadID
		}
		err := windows.Thread32Next(snapshot, &entry)
		if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
			break
		}
		if err != nil {
			return 0, err
		}
	}
	if primaryThreadID == 0 {
		return 0, errors.New("Plugin worker primary thread was not found")
	}
	return windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, primaryThreadID)
}

func (b *windowsJobBoundary) Terminate() error {
	if b == nil {
		return ErrProcessNotRunning
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.job == 0 {
		return ErrProcessNotRunning
	}
	return windows.TerminateJobObject(b.job, 1)
}

func (b *windowsJobBoundary) Close() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.job == 0 {
		return nil
	}
	err := windows.CloseHandle(b.job)
	b.job = 0
	return err
}
