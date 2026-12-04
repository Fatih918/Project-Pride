package runtimeprocess

import "pride-plugin-module/lifecycle"

// OwnsProcess confirms that the exact process pointer is still registered
// under the requested immutable identity and launch operation. It does not
// imply that the process is alive or authenticated.
func (s *Supervisor) OwnsProcess(process *Process, identity lifecycle.RuntimeIdentity, operationID string) bool {
	if s == nil || process == nil || identity.Validate() != nil || operationID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, exists := s.processes[identity]
	return exists && record.process == process && record.operationID == operationID &&
		process.identity == identity
}
