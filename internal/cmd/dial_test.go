package cmd

import (
	"context"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
)

// closedAddr returns a loopback host:port that nothing listens on.
func closedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// assertNoAddress fails the test if msg names addr, its host or ":port".
// The bare port is not checked because a register address in the message
// could share its digits.
func assertNoAddress(t *testing.T, msg, addr string) {
	t.Helper()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(msg, host) || strings.Contains(msg, ":"+port) {
		t.Errorf("error %q names the device address %s", msg, addr)
	}
}

func TestDialFuncReturnsNilConnOnError(t *testing.T) {
	addr := closedAddr(t)
	conn, err := dialFunc(addr, 1, time.Second)(t.Context())
	if err == nil {
		t.Fatal("err = nil, want a dial error")
	}
	if conn != nil {
		t.Errorf("conn = %#v, want a nil poller.Conn", conn)
	}
	assertNoAddress(t, err.Error(), addr)
}

func TestDialFuncReadErrorNamesNoAddress(t *testing.T) {
	mock := mockdevice.New(mockdevice.Synthetic())
	addr, err := mock.Start()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := dialFunc(addr, 1, time.Second)(t.Context())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := mock.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = conn.ReadHolding(t.Context(), 40594, 2)
	if err == nil {
		t.Fatal("err = nil, want a read error after the device closed")
	}
	assertNoAddress(t, err.Error(), addr)
}

// registerWriter is the write method the poller's control seam will assert
// for; a connection held outside control must never satisfy it.
type registerWriter interface {
	WriteRegister(ctx context.Context, addr, value uint16) error
}

func TestDialFuncConnCannotWrite(t *testing.T) {
	mock := mockdevice.New(mockdevice.Synthetic())
	addr, err := mock.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mock.Close() })
	conn, err := dialFunc(addr, 1, time.Second)(t.Context())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, ok := conn.(registerWriter); ok {
		t.Fatalf("dialFunc returned %T, which has a WriteRegister method", conn)
	}
}

func TestCaptureSessionCannotWrite(t *testing.T) {
	mock := mockdevice.New(mockdevice.Synthetic())
	addr, err := mock.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mock.Close() })
	s := &session{addr: addr, unitID: 1, timeout: time.Second, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := s.connect(t.Context()); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer s.close()
	if _, ok := any(s.current).(registerWriter); ok {
		t.Fatalf("session holds %T, which has a WriteRegister method", s.current)
	}
}
