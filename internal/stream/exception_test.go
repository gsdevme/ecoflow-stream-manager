package stream_test

import (
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

// codeErr is an error exposing a Modbus exception code, as the client's
// exception error does.
type codeErr uint8

func (e codeErr) Error() string        { return fmt.Sprintf("exception %d", uint8(e)) }
func (e codeErr) ExceptionCode() uint8 { return uint8(e) }

func TestExceptionCode(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		wantCode uint8
		wantOK   bool
	}{
		{"nil", nil, 0, false},
		{"exception", codeErr(2), 2, true},
		{"wrapped exception", fmt.Errorf("read 40015x9: %w", codeErr(4)), 4, true},
		{"zero code", codeErr(0), 0, false},
		{"wrapped zero code", fmt.Errorf("read: %w", codeErr(0)), 0, false},
		{"not an exception", io.EOF, 0, false},
		{"joined with an exception", errors.Join(io.EOF, codeErr(3)), 3, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, ok := stream.ExceptionCode(tc.err)
			if code != tc.wantCode || ok != tc.wantOK {
				t.Errorf("ExceptionCode(%v) = %d, %t; want %d, %t", tc.err, code, ok, tc.wantCode, tc.wantOK)
			}
		})
	}
}
