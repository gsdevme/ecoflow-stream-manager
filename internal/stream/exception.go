package stream

import "errors"

// ExceptionCode returns the Modbus exception code that err carries and true
// when err is, or wraps, an error exposing ExceptionCode() uint8 with a
// non-zero code: the device answered and refused the request, and the
// connection is still good. Only a non-zero code is an exception; a zero
// code, any other error and nil give 0 and false. Consumers recognise an
// exception through it without importing the Modbus client.
func ExceptionCode(err error) (uint8, bool) {
	var e interface{ ExceptionCode() uint8 }
	if !errors.As(err, &e) {
		return 0, false
	}
	code := e.ExceptionCode()
	return code, code != 0
}
