package modbus_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/modbus"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

// testTimeout is the per-call timeout for tests that do not exercise timing;
// it is long enough never to fire on a healthy fake.
const testTimeout = 5 * time.Second

// replyFunc returns the bytes the fake device writes back for one request
// frame.
type replyFunc func(req []byte) []byte

// fakeDevice records every request frame it reads from the client.
type fakeDevice struct {
	mu     sync.Mutex
	frames [][]byte
}

// record stores a copy of one request frame.
func (d *fakeDevice) record(req []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.frames = append(d.frames, bytes.Clone(req))
}

// received returns the request frames read so far.
func (d *fakeDevice) received() [][]byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.frames)
}

// newFake connects a Client (unit ID 1) to a fake device on the other end of
// net.Pipe. The device reads 12-byte request frames, answers the i-th with
// replies[i], and once the script is exhausted keeps reading without
// answering. Cleanup closes the client and waits for the device goroutine.
func newFake(t *testing.T, timeout time.Duration, replies ...replyFunc) (*modbus.Client, *fakeDevice) {
	t.Helper()
	clientEnd, deviceEnd := net.Pipe()
	c := modbus.NewClient(clientEnd, 1, timeout)
	d := &fakeDevice{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = deviceEnd.Close() }()
		for i := 0; ; i++ {
			req := make([]byte, 12)
			if _, err := io.ReadFull(deviceEnd, req); err != nil {
				return
			}
			d.record(req)
			if i >= len(replies) {
				continue
			}
			if _, err := deviceEnd.Write(replies[i](req)); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = c.Close()
		<-done
	})
	return c, d
}

// frame builds a Modbus TCP response: MBAP header with the given transaction
// ID, protocol ID and unit ID, a length matching pdu, then pdu.
func frame(tx, proto uint16, unit byte, pdu ...byte) []byte {
	out := binary.BigEndian.AppendUint16(nil, tx)
	out = binary.BigEndian.AppendUint16(out, proto)
	out = binary.BigEndian.AppendUint16(out, uint16(len(pdu)+1))
	out = append(out, unit)
	return append(out, pdu...)
}

// txOf returns the transaction ID of a request frame.
func txOf(req []byte) uint16 { return binary.BigEndian.Uint16(req) }

// ok answers a request with a well-formed function 03 response carrying data.
func ok(data ...byte) replyFunc {
	return func(req []byte) []byte {
		return frame(txOf(req), 0, req[6], append([]byte{0x03, byte(len(data))}, data...)...)
	}
}

// exception answers a request with a function 03 exception response.
func exception(code byte) replyFunc {
	return func(req []byte) []byte { return frame(txOf(req), 0, req[6], 0x83, code) }
}

// echo answers a request with its own 12 bytes: a well-formed function 06
// response.
func echo(req []byte) []byte { return bytes.Clone(req) }

// excWrite answers a request with a function 06 exception response.
func excWrite(code byte) replyFunc {
	return func(req []byte) []byte { return frame(txOf(req), 0, req[6], 0x86, code) }
}

func TestReadHoldingRequestFrame(t *testing.T) {
	c, d := newFake(t, testTimeout, ok(0x43, 0x6A, 0x80, 0x00))
	if _, err := c.ReadHolding(t.Context(), 40519, 2); err != nil {
		t.Fatalf("ReadHolding: %v", err)
	}
	got := d.received()
	want := []byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x06, 0x01, 0x03, 0x9E, 0x47, 0x00, 0x02}
	if len(got) != 1 || !bytes.Equal(got[0], want) {
		t.Fatalf("request frames = % X, want one frame % X", got, want)
	}
}

func TestReadHoldingDecodesWords(t *testing.T) {
	c, _ := newFake(t, testTimeout, ok(0x43, 0x6A, 0x80, 0x00))
	got, err := c.ReadHolding(t.Context(), 40519, 2)
	if err != nil {
		t.Fatalf("ReadHolding: %v", err)
	}
	want := []uint16{0x436A, 0x8000}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("ReadHolding = %#04x, want %#04x", got, want)
	}
}

func TestTransactionIDIncrements(t *testing.T) {
	c, d := newFake(t, testTimeout, ok(0, 1), ok(0, 2))
	for range 2 {
		if _, err := c.ReadHolding(t.Context(), 40002, 1); err != nil {
			t.Fatalf("ReadHolding: %v", err)
		}
	}
	got := d.received()
	if len(got) != 2 {
		t.Fatalf("received %d frames, want 2", len(got))
	}
	for i, want := range []uint16{1, 2} {
		if tx := txOf(got[i]); tx != want {
			t.Errorf("frame %d transaction ID = %d, want %d", i, tx, want)
		}
	}
}

func TestExceptionResponse(t *testing.T) {
	c, _ := newFake(t, testTimeout, exception(0x02), ok(0x12, 0x34))
	_, err := c.ReadHolding(t.Context(), 40001, 1)
	var exc *modbus.ExceptionError
	if !errors.As(err, &exc) {
		t.Fatalf("ReadHolding error = %v, want *ExceptionError", err)
	}
	if exc.Function != 3 || exc.Code != 2 {
		t.Errorf("ExceptionError = %+v, want Function 3, Code 2", *exc)
	}
	if exc.ExceptionCode() != 2 {
		t.Errorf("ExceptionCode() = %d, want 2", exc.ExceptionCode())
	}
	got, err := c.ReadHolding(t.Context(), 40002, 1)
	if err != nil {
		t.Fatalf("ReadHolding after exception: %v", err)
	}
	if len(got) != 1 || got[0] != 0x1234 {
		t.Fatalf("ReadHolding after exception = %#04x, want [0x1234]", got)
	}
}

func TestExceptionErrorNamesCode(t *testing.T) {
	tests := []struct {
		code uint8
		want string
	}{
		{1, "illegal function"},
		{2, "illegal data address"},
		{3, "illegal data value"},
		{4, "device failure"},
		{11, "11"},
	}
	for _, tt := range tests {
		e := &modbus.ExceptionError{Function: 3, Code: tt.code}
		if !strings.Contains(e.Error(), tt.want) {
			t.Errorf("code %d: Error() = %q, want it to mention %q", tt.code, e.Error(), tt.want)
		}
	}
}

func TestRejectsBadCount(t *testing.T) {
	c, d := newFake(t, testTimeout, ok(0x00, 0x07))
	tests := []struct {
		name        string
		addr, count uint16
	}{
		{"count 0", 40002, 0},
		{"count 126", 40002, 126},
		{"addr plus count overflows", 65535, 2},
	}
	for _, tt := range tests {
		if _, err := c.ReadHolding(t.Context(), tt.addr, tt.count); !errors.Is(err, modbus.ErrCount) {
			t.Errorf("%s: error = %v, want ErrCount", tt.name, err)
		}
	}
	if _, err := c.ReadHolding(t.Context(), 65535, 1); err != nil {
		t.Fatalf("ReadHolding of the last register: %v", err)
	}
	got := d.received()
	if len(got) != 1 || binary.BigEndian.Uint16(got[0][8:]) != 65535 {
		t.Fatalf("received % X, want only the valid request for 65535", got)
	}
}

func TestRejectsMismatchedResponse(t *testing.T) {
	data := []byte{0x03, 0x04, 0x43, 0x6A, 0x80, 0x00}
	tests := []struct {
		name  string
		reply replyFunc
	}{
		{"wrong transaction ID", func(req []byte) []byte { return frame(txOf(req)+1, 0, 1, data...) }},
		{"wrong protocol ID", func(req []byte) []byte { return frame(txOf(req), 1, 1, data...) }},
		{"wrong unit ID", func(req []byte) []byte { return frame(txOf(req), 0, 2, data...) }},
		{"wrong function", func(req []byte) []byte {
			return frame(txOf(req), 0, 1, 0x04, 0x04, 0x43, 0x6A, 0x80, 0x00)
		}},
		{"byte count not twice count", func(req []byte) []byte {
			return frame(txOf(req), 0, 1, 0x03, 0x02, 0x43, 0x6A)
		}},
		{"MBAP length longer than payload", func(req []byte) []byte {
			return frame(txOf(req), 0, 1, append(bytes.Clone(data), 0xFF, 0xFF)...)
		}},
		{"MBAP length shorter than payload", func(req []byte) []byte {
			return frame(txOf(req), 0, 1, 0x03, 0x04, 0x43, 0x6A)
		}},
		{"MBAP length below minimum", func(req []byte) []byte { return frame(txOf(req), 0, 1, 0x83) }},
		{"exception with trailing bytes", func(req []byte) []byte {
			return frame(txOf(req), 0, 1, 0x83, 0x02, 0x00)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, d := newFake(t, testTimeout, tt.reply, ok(0x43, 0x6A, 0x80, 0x00))
			_, err := c.ReadHolding(t.Context(), 40519, 2)
			if !errors.Is(err, modbus.ErrProtocol) {
				t.Fatalf("ReadHolding error = %v, want ErrProtocol", err)
			}
			if _, err := c.ReadHolding(t.Context(), 40519, 2); err == nil {
				t.Fatal("ReadHolding after a protocol error succeeded, want the client unusable")
			}
			if n := len(d.received()); n != 1 {
				t.Fatalf("device received %d frames, want 1: no request after the protocol error", n)
			}
		})
	}
}

// TestShortFrameThenClose covers Review Focus 1: the device sends part of a
// response and closes. The bubble turns any hang into a deadlock failure, and
// the hour-long timeout makes a wait on the clock visible as elapsed time.
func TestShortFrameThenClose(t *testing.T) {
	full := []byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x07, 0x01, 0x03, 0x04, 0x43, 0x6A, 0x80, 0x00}
	for _, n := range []int{5, 9} {
		t.Run(fmt.Sprintf("%d of %d bytes", n, len(full)), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				clientEnd, deviceEnd := net.Pipe()
				c := modbus.NewClient(clientEnd, 1, time.Hour)
				done := make(chan struct{})
				go func() {
					defer close(done)
					defer func() { _ = deviceEnd.Close() }()
					if _, err := io.ReadFull(deviceEnd, make([]byte, 12)); err != nil {
						return
					}
					_, _ = deviceEnd.Write(full[:n])
				}()
				t.Cleanup(func() {
					_ = c.Close()
					<-done
				})
				start := time.Now()
				if _, err := c.ReadHolding(t.Context(), 40519, 2); err == nil {
					t.Fatal("ReadHolding of a short frame succeeded, want error")
				}
				if _, err := c.ReadHolding(t.Context(), 40519, 2); err == nil {
					t.Fatal("second ReadHolding succeeded, want error")
				}
				if elapsed := time.Since(start); elapsed != 0 {
					t.Fatalf("calls took %v of clock time, want 0", elapsed)
				}
			})
		})
	}
}

// TestTimeout runs inside a synctest bubble: net.Pipe deadlines use the
// bubble's fake clock, so the 50ms timeout elapses without a real wait.
func TestTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := newFake(t, 50*time.Millisecond)
		start := time.Now()
		_, err := c.ReadHolding(t.Context(), 40519, 2)
		if !errors.Is(err, os.ErrDeadlineExceeded) && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("ReadHolding error = %v, want a deadline error", err)
		}
		if elapsed := time.Since(start); elapsed != 50*time.Millisecond {
			t.Fatalf("ReadHolding returned after %v, want 50ms", elapsed)
		}
	})
}

func TestContextDeadlineEarlierThanTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := newFake(t, time.Hour)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := c.ReadHolding(ctx, 40519, 2)
		if !errors.Is(err, os.ErrDeadlineExceeded) && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("ReadHolding error = %v, want a deadline error", err)
		}
		if elapsed := time.Since(start); elapsed != 20*time.Millisecond {
			t.Fatalf("ReadHolding returned after %v, want 20ms", elapsed)
		}
	})
}

func TestContextCancelUnblocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := newFake(t, time.Hour)
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			time.Sleep(10 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		_, err := c.ReadHolding(ctx, 40519, 2)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ReadHolding error = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed != 10*time.Millisecond {
			t.Fatalf("ReadHolding returned after %v, want 10ms", elapsed)
		}
	})
}

// TestConcurrentCallsAreSerialised has the device, after reading each
// request, wait a second for any further byte before it answers. A second
// request arriving while the first is unanswered means the calls overlapped.
func TestConcurrentCallsAreSerialised(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clientEnd, deviceEnd := net.Pipe()
		c := modbus.NewClient(clientEnd, 1, time.Hour)
		d := &fakeDevice{}
		overlapped := make(chan bool, 1)
		go func() {
			defer func() { _ = deviceEnd.Close() }()
			for range 2 {
				req := make([]byte, 12)
				if _, err := io.ReadFull(deviceEnd, req); err != nil {
					overlapped <- false
					return
				}
				d.record(req)
				_ = deviceEnd.SetReadDeadline(time.Now().Add(time.Second))
				if n, _ := deviceEnd.Read(make([]byte, 1)); n > 0 {
					overlapped <- true
					return
				}
				_ = deviceEnd.SetReadDeadline(time.Time{})
				if _, err := deviceEnd.Write(ok(req[8], req[9])(req)); err != nil {
					overlapped <- false
					return
				}
			}
			overlapped <- false
		}()

		type result struct {
			addr uint16
			got  []uint16
			err  error
		}
		results := make(chan result, 2)
		for _, addr := range []uint16{100, 200} {
			go func() {
				got, err := c.ReadHolding(t.Context(), addr, 1)
				results <- result{addr, got, err}
			}()
		}
		for range 2 {
			r := <-results
			if r.err != nil {
				t.Errorf("ReadHolding(%d): %v", r.addr, r.err)
				continue
			}
			if len(r.got) != 1 || r.got[0] != r.addr {
				t.Errorf("ReadHolding(%d) = %v, want [%d]", r.addr, r.got, r.addr)
			}
		}
		_ = c.Close()
		if <-overlapped {
			t.Fatal("device read a second request before answering the first")
		}
		frames := d.received()
		if len(frames) != 2 {
			t.Fatalf("device received %d frames, want 2", len(frames))
		}
		seen := map[uint16]bool{}
		for i, f := range frames {
			if txOf(f) != uint16(i+1) || !bytes.Equal(f[2:8], []byte{0, 0, 0, 6, 1, 3}) {
				t.Errorf("frame %d = % X, want a whole function 03 request with transaction ID %d", i, f, i+1)
			}
			seen[binary.BigEndian.Uint16(f[8:])] = true
		}
		if !seen[100] || !seen[200] {
			t.Errorf("device saw addresses %v, want 100 and 200", seen)
		}
	})
}

// TestOnlyFunction03OnTheWire drives successful, failing and rejected calls
// through one session and checks the function code of every frame sent.
func TestOnlyFunction03OnTheWire(t *testing.T) {
	maxData := make([]byte, 2*modbus.MaxReadCount)
	c, d := newFake(t, testTimeout,
		ok(0x00, 0x01),
		exception(0x02),
		ok(maxData...),
		exception(0x01),
		func(req []byte) []byte { return frame(txOf(req), 0, 1, 0x04, 0x02, 0x00, 0x00) },
	)
	ctx := t.Context()
	if _, err := c.ReadHolding(ctx, 40002, 1); err != nil {
		t.Fatalf("ReadHolding: %v", err)
	}
	if _, err := c.ReadHolding(ctx, 40001, 1); err == nil {
		t.Fatal("ReadHolding of an exception succeeded")
	}
	if _, err := c.ReadHolding(ctx, 40000, modbus.MaxReadCount); err != nil {
		t.Fatalf("ReadHolding of %d registers: %v", modbus.MaxReadCount, err)
	}
	for _, count := range []uint16{0, modbus.MaxReadCount + 1} {
		if _, err := c.ReadHolding(ctx, 40002, count); err == nil {
			t.Fatalf("ReadHolding count %d succeeded", count)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.ReadHolding(cancelled, 40002, 1); err == nil {
		t.Fatal("ReadHolding with a cancelled context succeeded")
	}
	if _, err := c.ReadHolding(ctx, 50000, 1); err == nil {
		t.Fatal("ReadHolding of an exception succeeded")
	}
	if _, err := c.ReadHolding(ctx, 40002, 1); !errors.Is(err, modbus.ErrProtocol) {
		t.Fatalf("ReadHolding error = %v, want ErrProtocol", err)
	}
	if _, err := c.ReadHolding(ctx, 40002, 1); err == nil {
		t.Fatal("ReadHolding on an unusable client succeeded")
	}

	frames := d.received()
	if len(frames) != 5 {
		t.Fatalf("device received %d frames, want 5", len(frames))
	}
	for i, f := range frames {
		if len(f) != 12 || f[7] != modbus.FuncReadHolding {
			t.Errorf("frame %d = % X, want function 0x03 at byte 7", i, f)
		}
	}
}

func TestWriteRegisterRequestFrame(t *testing.T) {
	c, d := newFake(t, testTimeout, echo)
	if err := c.WriteRegister(t.Context(), 45650, 0xFF6A); err != nil {
		t.Fatalf("WriteRegister: %v", err)
	}
	got := d.received()
	want := []byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x06, 0x01, 0x06, 0xB2, 0x52, 0xFF, 0x6A}
	if len(got) != 1 || !bytes.Equal(got[0], want) {
		t.Fatalf("request frames = % X, want one frame % X", got, want)
	}
}

func TestWriteRegisterRejectsBadEcho(t *testing.T) {
	tests := []struct {
		name string
		pdu  []byte
	}{
		{"address", []byte{0x06, 0xB2, 0x53, 0xFF, 0x6A}},
		{"value", []byte{0x06, 0xB2, 0x52, 0xFF, 0x6B}},
		{"function 03", []byte{0x03, 0x02, 0xFF, 0x6A}},
		{"exception 0x83", []byte{0x83, 0x02}},
		{"short", []byte{0x06, 0xB2, 0x52, 0xFF}},
		{"long", []byte{0x06, 0xB2, 0x52, 0xFF, 0x6A, 0x00}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reply := func(req []byte) []byte { return frame(txOf(req), 0, req[6], tt.pdu...) }
			c, d := newFake(t, testTimeout, reply, ok(0x00, 0x01))
			err := c.WriteRegister(t.Context(), 45650, 0xFF6A)
			if !errors.Is(err, modbus.ErrProtocol) {
				t.Fatalf("WriteRegister error = %v, want ErrProtocol", err)
			}
			_, err = c.ReadHolding(t.Context(), 40002, 1)
			if err == nil || !strings.Contains(err.Error(), "unusable") {
				t.Fatalf("ReadHolding after a bad echo = %v, want the client unusable", err)
			}
			if n := len(d.received()); n != 1 {
				t.Fatalf("device received %d frames, want 1: no request after the protocol error", n)
			}
		})
	}
}

func TestWriteRegisterException(t *testing.T) {
	c, _ := newFake(t, testTimeout, excWrite(0x02), ok(0x12, 0x34))
	err := c.WriteRegister(t.Context(), 45649, 1)
	var exc *modbus.ExceptionError
	if !errors.As(err, &exc) {
		t.Fatalf("WriteRegister error = %v, want *ExceptionError", err)
	}
	if exc.Function != modbus.FuncWriteSingle || exc.Code != 2 {
		t.Errorf("ExceptionError = %+v, want Function 6, Code 2", *exc)
	}
	if code, ok := stream.ExceptionCode(err); code != 2 || !ok {
		t.Errorf("stream.ExceptionCode = (%d, %t), want (2, true)", code, ok)
	}
	got, err := c.ReadHolding(t.Context(), 40002, 1)
	if err != nil {
		t.Fatalf("ReadHolding after a write exception: %v", err)
	}
	if len(got) != 1 || got[0] != 0x1234 {
		t.Fatalf("ReadHolding after a write exception = %#04x, want [0x1234]", got)
	}
}

func TestWriteRegisterTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := newFake(t, 50*time.Millisecond)
		start := time.Now()
		err := c.WriteRegister(t.Context(), 40608, 1)
		if !errors.Is(err, os.ErrDeadlineExceeded) && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("WriteRegister error = %v, want a deadline error", err)
		}
		if elapsed := time.Since(start); elapsed != 50*time.Millisecond {
			t.Fatalf("WriteRegister returned after %v, want 50ms", elapsed)
		}
		if _, err := c.ReadHolding(t.Context(), 40002, 1); err == nil || !strings.Contains(err.Error(), "unusable") {
			t.Fatalf("ReadHolding after a write timeout = %v, want the client unusable", err)
		}
	})
}

func TestWriteRegisterContextCancelUnblocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := newFake(t, time.Hour)
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			time.Sleep(10 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		err := c.WriteRegister(ctx, 40608, 1)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("WriteRegister error = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed != 10*time.Millisecond {
			t.Fatalf("WriteRegister returned after %v, want 10ms", elapsed)
		}
		if _, err := c.ReadHolding(t.Context(), 40002, 1); err == nil || !strings.Contains(err.Error(), "unusable") {
			t.Fatalf("ReadHolding after a cancelled write = %v, want the client unusable", err)
		}
	})
}

// TestOnlyFunctions03And06OnTheWire drives reads and writes, accepted and
// refused, through one session and checks that every frame carries function
// 03 or 06, and that the function 06 frames are exactly the writes made.
func TestOnlyFunctions03And06OnTheWire(t *testing.T) {
	c, d := newFake(t, testTimeout,
		ok(0x00, 0x01),
		echo,
		excWrite(0x02),
		exception(0x02),
		echo,
		ok(0x00, 0x00, 0x00, 0x96),
		echo,
	)
	ctx := t.Context()
	if _, err := c.ReadHolding(ctx, 40002, 1); err != nil {
		t.Fatalf("ReadHolding: %v", err)
	}
	if err := c.WriteRegister(ctx, 45650, 150); err != nil {
		t.Fatalf("WriteRegister target: %v", err)
	}
	if err := c.WriteRegister(ctx, 45649, 7); err == nil {
		t.Fatal("refused WriteRegister succeeded")
	}
	if _, err := c.ReadHolding(ctx, 50000, 1); err == nil {
		t.Fatal("ReadHolding of an exception succeeded")
	}
	if err := c.WriteRegister(ctx, 45649, 1); err != nil {
		t.Fatalf("WriteRegister control point: %v", err)
	}
	if _, err := c.ReadHolding(ctx, 45649, 2); err != nil {
		t.Fatalf("ReadHolding control registers: %v", err)
	}
	if err := c.WriteRegister(ctx, 40608, 1); err != nil {
		t.Fatalf("WriteRegister heartbeat: %v", err)
	}

	frames := d.received()
	if len(frames) != 7 {
		t.Fatalf("device received %d frames, want 7", len(frames))
	}
	writes := map[int]bool{1: true, 2: true, 4: true, 6: true}
	for i, f := range frames {
		switch {
		case len(f) != 12:
			t.Errorf("frame %d = % X, want 12 bytes", i, f)
		case f[7] == modbus.FuncWriteSingle && !writes[i]:
			t.Errorf("frame %d = % X carries function 0x06 but was not a WriteRegister", i, f)
		case f[7] == modbus.FuncReadHolding && writes[i]:
			t.Errorf("frame %d = % X carries function 0x03 but was a WriteRegister", i, f)
		case f[7] != modbus.FuncReadHolding && f[7] != modbus.FuncWriteSingle:
			t.Errorf("frame %d = % X, want function 0x03 or 0x06 at byte 7", i, f)
		}
	}
}

// TestHostNeverInErrors dials real loopback sockets: the device host must
// never appear in error text, which the capture logs and records.
func TestHostNeverInErrors(t *testing.T) {
	t.Run("dial", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Listen: %v", err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		_, err = modbus.Dial(t.Context(), addr, 1, time.Second)
		if err == nil {
			t.Fatal("Dial of a closed port succeeded")
		}
		if strings.Contains(err.Error(), "127.0.0.1") {
			t.Fatalf("Dial error %q contains the host", err)
		}
	})
	t.Run("read timeout", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Listen: %v", err)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			_, _ = io.Copy(io.Discard, conn)
		}()
		t.Cleanup(func() {
			_ = ln.Close()
			<-done
		})
		c, err := modbus.Dial(t.Context(), ln.Addr().String(), 1, 50*time.Millisecond)
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		_, err = c.ReadHolding(t.Context(), 40519, 2)
		_ = c.Close()
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("ReadHolding error = %v, want os.ErrDeadlineExceeded", err)
		}
		if strings.Contains(err.Error(), "127.0.0.1") {
			t.Fatalf("ReadHolding error %q contains the host", err)
		}
	})
	t.Run("write", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Listen: %v", err)
		}
		addr := ln.Addr().String()
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatalf("SplitHostPort: %v", err)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}()
		t.Cleanup(func() {
			_ = ln.Close()
			<-done
		})
		c, err := modbus.Dial(t.Context(), addr, 1, time.Second)
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		<-done
		err = c.WriteRegister(t.Context(), 40608, 1)
		_ = c.Close()
		if err == nil {
			t.Fatal("WriteRegister to a closed peer succeeded")
		}
		if strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), ":"+port) {
			t.Fatalf("WriteRegister error %q names the host or port", err)
		}
	})
}
