package installation

import (
	"context"
	"errors"
)

var ErrInvalidOperationLock = errors.New("invalid installation operation lock")

// OperationLock serializes installer mutations and Linux identity reconciliation
// across processes. Install/update and identity provisioning must use the same
// dedicated lock path. It is separate from the Host's process-lifetime startup
// recovery lock.
type OperationLock interface {
	Acquire(context.Context) (func() error, error)
}
