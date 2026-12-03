package bootstrapendpoint

import (
	"net"
	"sync"
)

// trackedConn lets an endpoint revoke accepted streams when its owner closes.
type trackedConn struct {
	net.Conn
	closeOnce sync.Once
	onClose   func()
	closeErr  error
}

func (c *trackedConn) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.closeErr = c.Conn.Close()
		if c.onClose != nil {
			c.onClose()
		}
	})
	return c.closeErr
}
