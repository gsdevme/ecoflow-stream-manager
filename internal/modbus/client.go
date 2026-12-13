// Package modbus is a Modbus TCP client for the STREAM device.
//
// It sends function 03 (read holding registers), and function 06 (write
// single register) only through WriteRegister. The package has exactly one
// place that builds a request frame, and that frame carries one of those two
// fixed function codes. There is no function 16 and no generic way to send
// another code. The package does not decide which registers may be written:
// a caller holds the allowlist (stream.ControlWritable).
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

// FuncReadHolding is the Modbus function code for reading holding registers.
const FuncReadHolding uint8 = 0x03

// FuncWriteSingle is the Modbus function code for writing a single holding
// register. Only WriteRegister sends it.
const FuncWriteSingle uint8 = 0x06

// MaxReadCount is the largest register count one function 03 request may ask
// for.
const MaxReadCount uint16 = 125

const (
	mbapLen       = 7
	requestLen    = mbapLen + 5
	exceptionBit  = 0x80
	minMBAPLength = 3
	maxMBAPLength = 3 + 2*int(MaxReadCount)
	echoPDULen    = 5
)

// aLongTimeAgo is a deadline in the past, used to abort blocked I/O.
var aLongTimeAgo = time.Unix(1, 0)

// request is one Modbus request. fn is FuncReadHolding or FuncWriteSingle and
// nothing else; word is the register count for a read and the value for a
// write.
type request struct {
	fn   uint8
	addr uint16
	word uint16
}

// String names the request for error text: a register address and count or
// value, never a network address.
func (r request) String() string {
	if r.fn == FuncWriteSingle {
		return fmt.Sprintf("write register %d value %d", r.addr, r.word)
	}
	return fmt.Sprintf("read holding %d count %d", r.addr, r.word)
}

// Client reads and writes holding registers over one Modbus TCP connection.
// It is safe for concurrent use; calls are serialised so one request is in
// flight at a time. After a transport or protocol error the client is
// unusable and every later call fails; the caller closes it and dials again.
// There is no retry or reconnect.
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
// call; ctx bounds the connection attempt only. The returned error names no
// network address.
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
// bounds each ReadHolding and WriteRegister call; zero or negative means
// calls are bounded by their context only.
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
	return c.do(ctx, request{fn: FuncReadHolding, addr: addr, word: count})
}

// WriteRegister writes value to the holding register at addr with function
// 06. addr and value go on the wire as given.
//
// The only accepted response is function 06 echoing the address and value
// exactly (MBAP length 6). A 0x86 exception is returned as *ExceptionError
// with Function FuncWriteSingle and leaves the client usable; any other
// response, including a 0x83 exception, is an error wrapping ErrProtocol and
// leaves the client unusable. The semaphore, timeout, cancellation and
// unusable-after-error rules of ReadHolding apply. The client checks nothing
// about which register is written: the caller must hold the allowlist
// (stream.ControlWritable) and the allowed values.
func (c *Client) WriteRegister(ctx context.Context, addr, value uint16) error {
	_, err := c.do(ctx, request{fn: FuncWriteSingle, addr: addr, word: value})
	return err
}

// do runs one request under the client's rules: it waits for any call in
// progress, refuses to send on an unusable client or an ended context, and
// marks the client unusable after any failure but a Modbus exception.
func (c *Client) do(ctx context.Context, req request) ([]uint16, error) {
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("modbus: %s: %w", req, ctx.Err())
	}
	defer func() { <-c.sem }()

	if c.broken != nil {
		return nil, fmt.Errorf("modbus: client unusable after an earlier error: %w", c.broken)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("modbus: %s: %w", req, err)
	}

	words, err := c.exchange(ctx, req)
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
func (c *Client) exchange(ctx context.Context, req request) ([]uint16, error) {
	var deadline time.Time
	if c.timeout > 0 {
		deadline = time.Now().Add(c.timeout)
	}
	if d, ok := ctx.Deadline(); ok && (deadline.IsZero() || d.Before(deadline)) {
		deadline = d
	}
	if err := c.conn.SetDeadline(deadline); err != nil {
		return nil, fmt.Errorf("modbus: %s: set deadline: %w", req, scrub(err, ""))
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

	words, err := c.roundTrip(req)
	if err != nil {
		var exc *ExceptionError
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.As(err, &exc) {
			return nil, fmt.Errorf("modbus: %s: %w: %w", req, ctxErr, err)
		}
		if errors.Is(err, ErrProtocol) || errors.As(err, &exc) {
			return nil, err
		}
		return nil, fmt.Errorf("modbus: %s: %w", req, err)
	}
	return words, nil
}

// roundTrip writes one request and reads its response. It builds the only
// request frame this package can send; the function code comes from req.fn,
// which ReadHolding and WriteRegister set to their own fixed constant.
func (c *Client) roundTrip(req request) ([]uint16, error) {
	c.txID++
	tx := c.txID

	var out [requestLen]byte
	binary.BigEndian.PutUint16(out[0:], tx)
	binary.BigEndian.PutUint16(out[2:], 0)
	binary.BigEndian.PutUint16(out[4:], uint16(requestLen-6))
	out[6] = c.unitID
	out[7] = req.fn
	binary.BigEndian.PutUint16(out[8:], req.addr)
	binary.BigEndian.PutUint16(out[10:], req.word)
	if _, err := c.conn.Write(out[:]); err != nil {
		return nil, fmt.Errorf("send request: %w", scrub(err, ""))
	}

	var hdr [mbapLen]byte
	if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
		return nil, fmt.Errorf("receive header: %w", scrub(err, ""))
	}
	if got := binary.BigEndian.Uint16(hdr[0:]); got != tx {
		return nil, malformed(req, "transaction ID %d, want %d", got, tx)
	}
	if got := binary.BigEndian.Uint16(hdr[2:]); got != 0 {
		return nil, malformed(req, "protocol ID %d, want 0", got)
	}
	length := int(binary.BigEndian.Uint16(hdr[4:]))
	if length < minMBAPLength || length > maxMBAPLength {
		return nil, malformed(req, "MBAP length %d outside %d–%d", length, minMBAPLength, maxMBAPLength)
	}
	if hdr[6] != c.unitID {
		return nil, malformed(req, "unit ID %d, want %d", hdr[6], c.unitID)
	}

	pdu := make([]byte, length-1)
	if _, err := io.ReadFull(c.conn, pdu); err != nil {
		return nil, fmt.Errorf("receive body: %w", scrub(err, ""))
	}
	return decode(req, pdu)
}

// decode checks a response PDU against req and returns the words a read
// carries, or the exception the response carries.
func decode(req request, pdu []byte) ([]uint16, error) {
	if req.fn == FuncWriteSingle {
		return nil, decodeWrite(req, pdu)
	}
	count := req.word
	switch pdu[0] {
	case FuncReadHolding | exceptionBit:
		if len(pdu) != 2 {
			return nil, malformed(req, "exception PDU of %d bytes, want 2", len(pdu))
		}
		return nil, &ExceptionError{Function: FuncReadHolding, Code: pdu[1]}
	case FuncReadHolding:
	default:
		return nil, malformed(req, "function 0x%02x, want 0x%02x", pdu[0], FuncReadHolding)
	}

	byteCount := int(pdu[1])
	if byteCount != 2*int(count) {
		return nil, malformed(req, "byte count %d, want %d", byteCount, 2*int(count))
	}
	if len(pdu) != 2+byteCount {
		return nil, malformed(req, "MBAP length %d disagrees with byte count %d", len(pdu)+1, byteCount)
	}
	words := make([]uint16, count)
	for i := range words {
		words[i] = binary.BigEndian.Uint16(pdu[2+2*i:])
	}
	return words, nil
}

// decodeWrite checks a response PDU against a function 06 request. Only an
// exact echo of the function code, address and value, or a 0x86 exception,
// is accepted.
func decodeWrite(req request, pdu []byte) error {
	switch pdu[0] {
	case FuncWriteSingle | exceptionBit:
		if len(pdu) != 2 {
			return malformed(req, "exception PDU of %d bytes, want 2", len(pdu))
		}
		return &ExceptionError{Function: FuncWriteSingle, Code: pdu[1]}
	case FuncWriteSingle:
	default:
		return malformed(req, "function 0x%02x, want 0x%02x", pdu[0], FuncWriteSingle)
	}
	if len(pdu) != echoPDULen {
		return malformed(req, "MBAP length %d, want %d", len(pdu)+1, echoPDULen+1)
	}
	addr, value := binary.BigEndian.Uint16(pdu[1:]), binary.BigEndian.Uint16(pdu[3:])
	if addr != req.addr || value != req.word {
		return malformed(req, "echo of register %d value %d", addr, value)
	}
	return nil
}

// malformed returns ErrProtocol wrapped with the request and the specific
// mismatch.
func malformed(req request, format string, args ...any) error {
	return fmt.Errorf("%w: %s: %s", ErrProtocol, req, fmt.Sprintf(format, args...))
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
