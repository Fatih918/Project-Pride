package runtimeattachment

// PIDProcessHandle adapts a process identifier obtained from a host-owned
// process handle to the platform identity port. The PID is only a lookup hint;
// implementations must independently verify process-generation identity.
type PIDProcessHandle int64

func (p PIDProcessHandle) PID() int64 { return int64(p) }

// NewPIDProcessHandle creates a lookup handle for a process whose lifecycle is
// already owned by the trusted host supervisor.
func NewPIDProcessHandle(pid int64) ProcessHandle {
	return PIDProcessHandle(pid)
}
