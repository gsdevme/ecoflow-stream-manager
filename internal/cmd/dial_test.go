package cmd

import (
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
