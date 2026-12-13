// Connection holders outside device control are read-only. The Modbus client
// can write a register, so capture's session and serve's dial adapter never
// hand out the client itself: they wrap it in readOnlyConn, which has only
// ReadHolding and Close, so no type assertion on what they hold can reach a
// write method.

package cmd

import (
	"context"
	"io"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

// readOnlyConn exposes a connection's reads and its Close and nothing else.
// r and c are normally the same *modbus.Client.
type readOnlyConn struct {
	r stream.Reader
	c io.Closer
}

// ReadHolding reads count holding registers starting at addr through the
// wrapped connection.
func (r readOnlyConn) ReadHolding(ctx context.Context, addr, count uint16) ([]uint16, error) {
	return r.r.ReadHolding(ctx, addr, count)
}

// Close closes the wrapped connection.
func (r readOnlyConn) Close() error {
	return r.c.Close()
}
