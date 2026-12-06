package modbus

import (
	"errors"
	"fmt"
)

// ErrCount reports a register count of 0 or above MaxReadCount, or an
// address and count that run past register 65535. The request is never sent.
var ErrCount = errors.New("modbus: count out of range")

// ErrProtocol reports a response that does not match its request or is not a
// well-formed Modbus TCP frame. The returned error wraps it with the specific
// mismatch, and the client is unusable afterwards.
var ErrProtocol = errors.New("modbus: malformed response")

// ExceptionError is a Modbus exception response: the device understood the
// request and refused it. It is always returned as *ExceptionError, and the
// client stays usable.
type ExceptionError struct {
	// Function is the function code of the refused request, without the
	// exception bit.
	Function uint8
	// Code is the Modbus exception code.
	Code uint8
}

// Error names the function and the exception code, with the standard name of
// the code where it has one.
func (e *ExceptionError) Error() string {
	if name := exceptionName(e.Code); name != "" {
		return fmt.Sprintf("modbus: function 0x%02x exception %d (%s)", e.Function, e.Code, name)
	}
	return fmt.Sprintf("modbus: function 0x%02x exception %d", e.Function, e.Code)
}

// ExceptionCode returns Code. It lets a consumer read the code through
// interface{ ExceptionCode() uint8 } without importing this package.
func (e *ExceptionError) ExceptionCode() uint8 { return e.Code }

// exceptionName returns the standard name of a Modbus exception code, or ""
// for a code outside 1–4.
func exceptionName(code uint8) string {
	switch code {
	case 1:
		return "illegal function"
	case 2:
		return "illegal data address"
	case 3:
		return "illegal data value"
	case 4:
		return "device failure"
	}
	return ""
}
