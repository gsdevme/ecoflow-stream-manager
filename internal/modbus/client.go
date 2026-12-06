// Package modbus is a read-only Modbus TCP client for the STREAM device.
//
// It implements function 03 (read holding registers) and nothing else: the
// package has exactly one place that builds a request frame, and that frame
// always carries function code 0x03. There is no write function and no
// generic way to send another function code. A binary built on this package
// cannot change a register on the device.
//
// Errors never contain the device's network address: the host must not leave
// the configuration, and capture errors are logged and written to fixtures.
package modbus

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// FuncReadHolding is the Modbus function code for reading holding registers,
// the only function this package sends.
const FuncReadHolding uint8 = 0x03

// MaxReadCount is the largest register count one function 03 request may ask
// for.
const MaxReadCount uint16 = 125

const (
	mbapLen       = 7
	requestLen    = mbapLen + 5
	exceptionBit  = 0x80
	minMBAPLength = 3
	maxMBAPLength = 3 + 2*int(MaxReadCount)
)

// aLongTimeAgo is a deadline in the past, used to abort blocked I/O.
var aLongTimeAgo = time.Unix(1, 0)

// Client reads holding registers over one Modbus TCP connection. It is safe
// for concurrent use; calls are serialised so one request is in flight at a
// time. After a transport or protocol error the client is unusable and every
// later call fails; the caller closes it and dials again. There is no retry
// or reconnect.
type Client struct {
	conn    net.Conn
	unitID  uint8
	timeout time.Duration

	sem    chan struct{}
	txID   uint16
	broken error
}

// Dial connects to the Modbus TCP server at addr (host:port) and returns a
// Client for unitID. timeout bounds the connection attempt and each later
// ReadHolding call; ctx bounds the connection attempt only. The returned
// error names no network address.
func Dial(ctx context.Context, addr string, unitID uint8, timeout time.Duration) (*Client, error) {
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		host, _, splitErr := net.SplitHostPort(addr)
		if splitErr != nil {
			host = addr
		}
		return nil, fmt.Errorf("modbus: %w", scrub(err, host))
	}
	return NewClient(conn, unitID, timeout), nil
}

// NewClient returns a Client that owns conn and addresses unitID. timeout
// bounds each ReadHolding call; zero or negative means calls are bounded by
// their context only.
func NewClient(conn net.Conn, unitID uint8, timeout time.Duration) *Client {
	return &Client{
		conn:    conn,
		unitID:  unitID,
		timeout: timeout,
		sem:     make(chan struct{}, 1),
	}
}

// ReadHolding reads count holding registers starting at addr with function
// 03 and returns them as big-endian words. addr goes on the wire as given.
//
// count must be 1–MaxReadCount and addr+count must not pass register 65535,
// or ErrCount is returned and nothing is sent. The call waits for any call in
// progress, then is bounded by the earlier of ctx's deadline and the client
// timeout; cancelling ctx unblocks it. A Modbus exception is returned as
// *ExceptionError and leaves the client usable. Any other failure, including
// cancellation mid-request, leaves the client unusable.
func (c *Client) ReadHolding(ctx context.Context, addr, count uint16) ([]uint16, error) {
	if count == 0 || count > MaxReadCount || uint32(addr)+uint32(count) > 1<<16 {
		return nil, fmt.Errorf("%w: address %d count %d", ErrCount, addr, count)
	}
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("modbus: read holding %d count %d: %w", addr, count, ctx.Err())
	}
	defer func() { <-c.sem }()

	if c.broken != nil {
		return nil, fmt.Errorf("modbus: client unusable after an earlier error: %w", c.broken)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("modbus: read holding %d count %d: %w", addr, count, err)
	}

	words, err := c.exchange(ctx, addr, count)
	if err != nil {
		var exc *ExceptionError
		if !errors.As(err, &exc) {
			c.broken = err
		}
		return nil, err
	}
	return words, nil
}

// Close closes the connection, unblocking any call in progress.
func (c *Client) Close() error {
	if err := c.conn.Close(); err != nil {
		return fmt.Errorf("modbus: close: %w", scrub(err, ""))
	}
	return nil
}

// exchange applies the call's deadline and cancellation to the connection,
// then performs one request and response. The caller holds the semaphore.
func (c *Client) exchange(ctx context.Context, addr, count uint16) ([]uint16, error) {
	var deadline time.Time
	if c.timeout > 0 {
		deadline = time.Now().Add(c.timeout)
	}
	if d, ok := ctx.Deadline(); ok && (deadline.IsZero() || d.Before(deadline)) {
		deadline = d
	}
	if err := c.conn.SetDeadline(deadline); err != nil {
		return nil, fmt.Errorf("modbus: read holding %d count %d: set deadline: %w", addr, count, scrub(err, ""))
	}

	aborted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = c.conn.SetDeadline(aLongTimeAgo)
		close(aborted)
	})
	defer func() {
		if !stop() {
			<-aborted
		}
	}()

	words, err := c.roundTrip(addr, count)
	if err != nil {
		var exc *ExceptionError
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.As(err, &exc) {
			return nil, fmt.Errorf("modbus: read holding %d count %d: %w: %w", addr, count, ctxErr, err)
		}
		if errors.Is(err, ErrProtocol) || errors.As(err, &exc) {
			return nil, err
		}
		return nil, fmt.Errorf("modbus: read holding %d count %d: %w", addr, count, err)
	}
	return words, nil
}

// roundTrip writes one function 03 request and reads its response. It builds
// the only request frame this package can send: the function code is fixed
// to FuncReadHolding.
func (c *Client) roundTrip(addr, count uint16) ([]uint16, error) {
	c.txID++
	tx := c.txID

	var req [requestLen]byte
	binary.BigEndian.PutUint16(req[0:], tx)
	binary.BigEndian.PutUint16(req[2:], 0)
	binary.BigEndian.PutUint16(req[4:], uint16(requestLen-6))
	req[6] = c.unitID
	req[7] = FuncReadHolding
	binary.BigEndian.PutUint16(req[8:], addr)
	binary.BigEndian.PutUint16(req[10:], count)
	if _, err := c.conn.Write(req[:]); err != nil {
		return nil, fmt.Errorf("send request: %w", scrub(err, ""))
	}

	var hdr [mbapLen]byte
	if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
		return nil, fmt.Errorf("receive header: %w", scrub(err, ""))
	}
	if got := binary.BigEndian.Uint16(hdr[0:]); got != tx {
		return nil, malformed(addr, count, "transaction ID %d, want %d", got, tx)
	}
	if got := binary.BigEndian.Uint16(hdr[2:]); got != 0 {
		return nil, malformed(addr, count, "protocol ID %d, want 0", got)
	}
	length := int(binary.BigEndian.Uint16(hdr[4:]))
	if length < minMBAPLength || length > maxMBAPLength {
		return nil, malformed(addr, count, "MBAP length %d outside %d–%d", length, minMBAPLength, maxMBAPLength)
	}
	if hdr[6] != c.unitID {
		return nil, malformed(addr, count, "unit ID %d, want %d", hdr[6], c.unitID)
	}

	pdu := make([]byte, length-1)
	if _, err := io.ReadFull(c.conn, pdu); err != nil {
		return nil, fmt.Errorf("receive body: %w", scrub(err, ""))
	}
	return decode(addr, count, pdu)
}

// decode checks a response PDU against a function 03 request for count
// registers at addr and returns its words, or the exception it carries.
func decode(addr, count uint16, pdu []byte) ([]uint16, error) {
	switch pdu[0] {
	case FuncReadHolding | exceptionBit:
		if len(pdu) != 2 {
			return nil, malformed(addr, count, "exception PDU of %d bytes, want 2", len(pdu))
		}
		return nil, &ExceptionError{Function: FuncReadHolding, Code: pdu[1]}
	case FuncReadHolding:
	default:
		return nil, malformed(addr, count, "function 0x%02x, want 0x%02x", pdu[0], FuncReadHolding)
	}

	byteCount := int(pdu[1])
	if byteCount != 2*int(count) {
		return nil, malformed(addr, count, "byte count %d, want %d", byteCount, 2*int(count))
	}
	if len(pdu) != 2+byteCount {
		return nil, malformed(addr, count, "MBAP length %d disagrees with byte count %d", len(pdu)+1, byteCount)
	}
	words := make([]uint16, count)
	for i := range words {
		words[i] = binary.BigEndian.Uint16(pdu[2+2*i:])
	}
	return words, nil
}

// malformed returns ErrProtocol wrapped with the request and the specific
// mismatch.
func malformed(addr, count uint16, format string, args ...any) error {
	return fmt.Errorf("%w: read holding %d count %d: %s", ErrProtocol, addr, count, fmt.Sprintf(format, args...))
}

// scrubbedError carries an error's chain unchanged with text that names no
// network address.
type scrubbedError struct {
	msg string
	err error
}

func (e *scrubbedError) Error() string { return e.msg }
func (e *scrubbedError) Unwrap() error { return e.err }

// scrub returns err with its text cleared of network addresses: a
// *net.OpError is reduced to its operation and cause, a *net.DNSError is
// reduced to a fixed reason (see dnsReason), and every occurrence of host is
// replaced with REDACTED. errors.Is and errors.As still see the original
// chain.
func scrub(err error, host string) error {
	msg := err.Error()
	var op *net.OpError
	hasOp := errors.As(err, &op) && op.Err != nil
	var dns *net.DNSError
	switch {
	case errors.As(err, &dns):
		msg = "lookup REDACTED: " + dnsReason(dns)
		if hasOp {
			msg = op.Op + ": " + msg
		}
	case hasOp:
		msg = op.Op + ": " + op.Err.Error()
	}
	if host != "" {
		msg = strings.ReplaceAll(msg, host, "REDACTED")
	}
	return &scrubbedError{msg: msg, err: err}
}

// dnsReason returns a fixed description of a failed lookup taken from its
// flags. The error's own Err text is never used: the resolver can fill it
// with a socket error naming the DNS server and the local address.
func dnsReason(dns *net.DNSError) string {
	switch {
	case dns.IsNotFound:
		return "no such host"
	case dns.IsTimeout:
		return "i/o timeout"
	}
	return "lookup failed"
}
