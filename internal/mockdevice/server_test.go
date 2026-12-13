// Tests for the mock device. Each test drives the server through a real
// modbus.Client on loopback, except where a frame the client cannot send is
// needed; those frames are built here and written to a plain net.Conn.
package mockdevice

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/modbus"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

const (
	testUnit    uint8 = 1
	testTimeout       = 2 * time.Second
)

// start starts s and closes it when the test ends, returning its address.
func start(t *testing.T, s *Server) string {
	t.Helper()
	addr, err := s.Start()
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return addr
}

// dial connects a modbus.Client to addr and closes it when the test ends.
func dial(t *testing.T, addr string) *modbus.Client {
	t.Helper()
	c, err := modbus.Dial(t.Context(), addr, testUnit, testTimeout)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// wantException fails the test unless err is a function 03 exception with
// code.
func wantException(t *testing.T, err error, code uint8) {
	t.Helper()
	var exc *modbus.ExceptionError
	if !errors.As(err, &exc) {
		t.Fatalf("error = %v, want exception %d", err, code)
	}
	if want := (modbus.ExceptionError{Function: modbus.FuncReadHolding, Code: code}); *exc != want {
		t.Fatalf("exception = %+v, want %+v", *exc, want)
	}
}

// rawConn opens a plain TCP connection to addr with a deadline, closed when
// the test ends.
func rawConn(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, testTimeout)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(testTimeout)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}
	return conn
}

// rawExchange writes a raw MBAP frame for unit 1 with transaction ID tx and
// the given PDU to a plain connection, and returns the response PDU after
// checking the echoed transaction and unit IDs.
func rawExchange(t *testing.T, addr string, tx uint16, pdu []byte) []byte {
	t.Helper()
	conn := rawConn(t, addr)
	frame := make([]byte, 7, 7+len(pdu))
	binary.BigEndian.PutUint16(frame[0:], tx)
	binary.BigEndian.PutUint16(frame[4:], uint16(1+len(pdu)))
	frame[6] = testUnit
	frame = append(frame, pdu...)
	if _, err := conn.Write(frame); err != nil {
		t.Fatalf("write: %v", err)
	}

	var hdr [7]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		t.Fatalf("read header: %v", err)
	}
	if got := binary.BigEndian.Uint16(hdr[0:]); got != tx {
		t.Fatalf("transaction ID = %#x, want %#x", got, tx)
	}
	if hdr[6] != testUnit {
		t.Fatalf("unit ID = %d, want %d", hdr[6], testUnit)
	}
	body := make([]byte, binary.BigEndian.Uint16(hdr[4:])-1)
	if _, err := io.ReadFull(conn, body); err != nil {
		t.Fatalf("read body: %v", err)
	}
	return body
}

func TestServesWords(t *testing.T) {
	addr := start(t, New(map[uint16]uint16{100: 0xAAAA, 101: 0xBBBB}))
	c := dial(t, addr)

	got, err := c.ReadHolding(t.Context(), 100, 2)
	if err != nil {
		t.Fatalf("ReadHolding: %v", err)
	}
	if want := []uint16{0xAAAA, 0xBBBB}; !slices.Equal(got, want) {
		t.Fatalf("words = %#04x, want %#04x", got, want)
	}
}

func TestGapIsException02(t *testing.T) {
	addr := start(t, New(map[uint16]uint16{100: 0xAAAA, 101: 0xBBBB}))
	c := dial(t, addr)

	_, err := c.ReadHolding(t.Context(), 100, 3)
	wantException(t, err, 2)
}

func TestSyntheticCoversEveryReadableRegister(t *testing.T) {
	addr := start(t, New(Synthetic()))
	c := dial(t, addr)

	got := make(map[string]stream.Value)
	for r := range stream.All() {
		if r.Access == stream.WriteOnly {
			continue
		}
		words, err := c.ReadHolding(t.Context(), stream.WireAddress(r), r.Words)
		if err != nil {
			t.Errorf("%s: %v", r.Name, err)
			continue
		}
		v, err := stream.Decode(r, words)
		if err != nil {
			t.Errorf("%s: decode: %v", r.Name, err)
			continue
		}
		got[r.Name] = v
	}

	wantInt := map[string]int64{
		"system_soc":            57,
		"battery_full_capacity": 5024,
		"firmware_version":      0x0101071C,
		"pv_power":              0,
		"pack2_soc":             0,
	}
	for name, want := range wantInt {
		if got[name].Int != want {
			t.Errorf("%s = %d, want %d", name, got[name].Int, want)
		}
	}
	wantFloat := map[string]float64{
		"grid_power":         312.5,
		"inverter_frequency": 50.01,
		"battery_power":      0,
	}
	for name, want := range wantFloat {
		if g := got[name].Float; math.Abs(g-want) > 1e-3 {
			t.Errorf("%s = %v, want %v", name, g, want)
		}
	}
	wantText := map[string]string{
		"serial_number":       "ES22SYNTH0000001",
		"pack1_serial_number": "P101SYNTH0000001",
		"manufacturer":        "EcoFlow",
		"pack2_serial_number": "",
	}
	for name, want := range wantText {
		if got[name].Text != want {
			t.Errorf("%s = %q, want %q", name, got[name].Text, want)
		}
	}
}

func TestHeartbeatNotReadable(t *testing.T) {
	words := Synthetic()
	words[40608] = 1
	addr := start(t, New(words))
	c := dial(t, addr)

	_, err := c.ReadHolding(t.Context(), 40608, 1)
	wantException(t, err, 2)
}

func TestCountsOtherFunctions(t *testing.T) {
	s := New(map[uint16]uint16{100: 0})
	addr := start(t, s)

	pdu := rawExchange(t, addr, 0x1234, []byte{0x10, 0x00, 0x64, 0x00, 0x01, 0x02, 0x00, 0x01})
	if want := []byte{0x90, 0x01}; !slices.Equal(pdu, want) {
		t.Fatalf("function 16 response PDU = % x, want % x", pdu, want)
	}
	pdu = rawExchange(t, addr, 0x1235, []byte{0x06, 0x00, 0x64, 0x00, 0x01})
	if want := []byte{0x86, 0x02}; !slices.Equal(pdu, want) {
		t.Fatalf("function 06 response PDU = % x, want % x", pdu, want)
	}
	if got, want := s.FunctionCounts(), map[uint8]int{16: 1, 6: 1}; !maps.Equal(got, want) {
		t.Fatalf("FunctionCounts = %v, want %v", got, want)
	}
}

func TestServerWriteEchoes(t *testing.T) {
	s := New(simWords())
	addr := start(t, s)

	req := []byte{0x06, 0xB2, 0x51, 0x00, 0x01}
	if pdu := rawExchange(t, addr, 9, req); !slices.Equal(pdu, req) {
		t.Fatalf("response PDU = % x, want the echo % x", pdu, req)
	}
	if got := s.Control().Point; got != 1 {
		t.Fatalf("Control().Point = %d, want 1", got)
	}
	if got := s.FunctionCounts()[6]; got != 1 {
		t.Fatalf("FunctionCounts()[6] = %d, want 1", got)
	}
}

func TestServerRefusedWriteIs0x86(t *testing.T) {
	addr := start(t, New(simWords()))
	tests := []struct {
		name     string
		req, out []byte
	}{
		{"heartbeat value 10", []byte{0x06, 0x9E, 0xA0, 0x00, 0x0A}, []byte{0x86, 0x03}},
		{"off the allowlist", []byte{0x06, 0x9E, 0x98, 0x00, 0x0A}, []byte{0x86, 0x02}},
		{"short PDU", []byte{0x06, 0xB2, 0x51}, []byte{0x86, 0x03}},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if pdu := rawExchange(t, addr, uint16(i+1), tt.req); !slices.Equal(pdu, tt.out) {
				t.Fatalf("response PDU = % x, want % x", pdu, tt.out)
			}
		})
	}
}

func TestServerReadExceptionKeeps0x83(t *testing.T) {
	addr := start(t, New(map[uint16]uint16{100: 0xAAAA, 101: 0xBBBB}))
	if pdu := rawExchange(t, addr, 3, []byte{0x03, 0x00, 0x64, 0x00, 0x03}); !slices.Equal(pdu, []byte{0x83, 0x02}) {
		t.Fatalf("gap read response PDU = % x, want 83 02", pdu)
	}
}

func TestSimSeedsControlFromWords(t *testing.T) {
	words := Synthetic()
	words[stream.AddrControlPoint] = 1
	words[stream.AddrBatteryTargetPower] = 0xFF6A
	sim := NewSim(words, WithClock(newClock().now))
	if got, want := sim.Control(), (SimControl{Point: 1, TargetW: -150}); got != want {
		t.Fatalf("Sim.Control = %+v, want %+v", got, want)
	}

	s := New(words)
	if got := s.Control(); got.Point != 1 || got.TargetW != -150 || got.Active {
		t.Fatalf("Server.Control = %+v, want point 1, target -150, inactive", got)
	}
	s.SetWords(map[uint16]uint16{stream.AddrBatteryTargetPower: 100})
	if got := s.Control().TargetW; got != 100 {
		t.Fatalf("TargetW after SetWords = %d, want 100", got)
	}
}

func TestServerControl(t *testing.T) {
	c := newClock()
	s := New(simWords(), WithClock(c.now))
	m := dial(t, start(t, s))

	for _, w := range []struct{ addr, value uint16 }{
		{stream.AddrBatteryTargetPower, 150},
		{stream.AddrControlPoint, 1},
		{stream.AddrHeartbeat, 1},
	} {
		if err := m.WriteRegister(t.Context(), w.addr, w.value); err != nil {
			t.Fatalf("WriteRegister(%d, %d): %v", w.addr, w.value, err)
		}
	}
	want := SimControl{Point: 1, TargetW: 150, LastHeartbeat: c.now(), Active: true}
	if got := s.Control(); got != want {
		t.Fatalf("Control = %+v, want %+v", got, want)
	}

	c.advance(60 * time.Second)
	if s.Control().Active {
		t.Fatal("Active = true 60 s after the heartbeat, want false")
	}
}

func TestBadCountIsException03(t *testing.T) {
	tests := []struct {
		name string
		pdu  []byte
	}{
		{"count 0", []byte{0x03, 0x00, 0x64, 0x00, 0x00}},
		{"count 126", []byte{0x03, 0x00, 0x64, 0x00, 0x7E}},
		{"short PDU", []byte{0x03, 0x00, 0x64}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			addr := start(t, New(map[uint16]uint16{100: 0}))
			pdu := rawExchange(t, addr, 7, tt.pdu)
			if want := []byte{0x83, 0x03}; !slices.Equal(pdu, want) {
				t.Fatalf("response PDU = % x, want % x", pdu, want)
			}
		})
	}
}

func TestWithFailAddress(t *testing.T) {
	words := map[uint16]uint16{100: 1, 101: 2, 102: 3}
	addr := start(t, New(words, WithFailAddress(101, 4)))
	c := dial(t, addr)

	_, err := c.ReadHolding(t.Context(), 100, 3)
	wantException(t, err, 4)
	_, err = c.ReadHolding(t.Context(), 101, 1)
	wantException(t, err, 4)
	got, err := c.ReadHolding(t.Context(), 102, 1)
	if err != nil {
		t.Fatalf("read not covering the failing address: %v", err)
	}
	if !slices.Equal(got, []uint16{3}) {
		t.Fatalf("words = %v, want [3]", got)
	}
}

func TestWithDropAfter(t *testing.T) {
	s := New(map[uint16]uint16{100: 0xAAAA}, WithDropAfter(1))
	addr := start(t, s)
	c := dial(t, addr)

	if _, err := c.ReadHolding(t.Context(), 100, 1); err != nil {
		t.Fatalf("first read: %v", err)
	}
	if _, err := c.ReadHolding(t.Context(), 100, 1); err == nil {
		t.Fatal("second read succeeded, want an error from the dropped connection")
	}

	fresh := dial(t, addr)
	for i := range 3 {
		if _, err := fresh.ReadHolding(t.Context(), 100, 1); err != nil {
			t.Fatalf("read %d after reconnect: %v", i+1, err)
		}
	}
	if got := s.Connections(); got != 2 {
		t.Fatalf("Connections = %d, want 2", got)
	}
}

func TestWithMaxConnections(t *testing.T) {
	s := New(map[uint16]uint16{100: 0xAAAA}, WithMaxConnections(1))
	addr := start(t, s)
	first := dial(t, addr)
	if _, err := first.ReadHolding(t.Context(), 100, 1); err != nil {
		t.Fatalf("first connection: %v", err)
	}

	second := dial(t, addr)
	if _, err := second.ReadHolding(t.Context(), 100, 1); err == nil {
		t.Fatal("second concurrent connection read succeeded, want an error")
	}
	if _, err := first.ReadHolding(t.Context(), 100, 1); err != nil {
		t.Fatalf("first connection after refusal: %v", err)
	}
	if got := s.Connections(); got != 2 {
		t.Fatalf("Connections = %d, want 2", got)
	}
}

func TestWithDelay(t *testing.T) {
	const delay = 50 * time.Millisecond
	addr := start(t, New(map[uint16]uint16{100: 0xAAAA}, WithDelay(delay)))
	c := dial(t, addr)

	begin := time.Now()
	if _, err := c.ReadHolding(t.Context(), 100, 1); err != nil {
		t.Fatalf("ReadHolding: %v", err)
	}
	if took := time.Since(begin); took < delay {
		t.Fatalf("read took %v, want at least %v", took, delay)
	}
}

func TestFromFixtureRoundTrip(t *testing.T) {
	words := Synthetic()
	f := &stream.Fixture{Synthetic: true}
	for r := range stream.All() {
		if r.Access == stream.WriteOnly {
			continue
		}
		read := stream.Read{Name: r.Name, Address: r.Address}
		for i := range r.Words {
			read.Words = append(read.Words, fmt.Sprintf("0x%04X", words[stream.WireAddress(r)+i]))
		}
		f.Registers = append(f.Registers, read)
	}

	addr := start(t, FromFixture(f))
	c := dial(t, addr)
	r, ok := stream.ByName("grid_power")
	if !ok {
		t.Fatal("grid_power not in the table")
	}
	raw, err := c.ReadHolding(t.Context(), stream.WireAddress(r), r.Words)
	if err != nil {
		t.Fatalf("ReadHolding: %v", err)
	}
	v, err := stream.Decode(r, raw)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if v.Float != 312.5 {
		t.Fatalf("grid_power = %v, want 312.5", v.Float)
	}
}

func TestMalformedFrameClosesConnection(t *testing.T) {
	addr := start(t, New(map[uint16]uint16{100: 0xAAAA}))
	conn := rawConn(t, addr)
	if _, err := conn.Write([]byte{0, 1, 0, 0, 0xFF, 0xFF, testUnit, 0x03}); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("read after malformed frame succeeded, want the connection closed")
	}

	c := dial(t, addr)
	if _, err := c.ReadHolding(t.Context(), 100, 1); err != nil {
		t.Fatalf("server stopped serving after a malformed frame: %v", err)
	}
}

func TestCloseStopsEverything(t *testing.T) {
	s := New(map[uint16]uint16{100: 0xAAAA}, WithDelay(time.Hour))
	addr, err := s.Start()
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	idle := dial(t, addr)
	inFlight := make(chan error, 1)
	go func() {
		_, err := idle.ReadHolding(t.Context(), 100, 1)
		inFlight <- err
	}()
	waitForFunction(t, s, 3)

	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(testTimeout):
		t.Fatal("Close did not return: a connection handler is still running")
	}

	if err := <-inFlight; err == nil {
		t.Fatal("read in flight during Close succeeded, want an error")
	}
	if c, err := modbus.Dial(t.Context(), addr, testUnit, testTimeout); err == nil {
		_ = c.Close()
		t.Fatal("Dial after Close succeeded")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := s.Start(); err == nil {
		t.Fatal("Start after Close succeeded")
	}
}

// waitForFunction waits until s has received a request with function code
// fn.
func waitForFunction(t *testing.T, s *Server, fn uint8) {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for s.FunctionCounts()[fn] == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("server never received function %d", fn)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAddr(t *testing.T) {
	s := New(nil)
	if got := s.Addr(); got != "" {
		t.Errorf("Addr before Start = %q, want empty", got)
	}
	addr := start(t, s)
	if got := s.Addr(); got != addr {
		t.Errorf("Addr = %q, want %q from Start", got, addr)
	}
}

// dialWith connects a modbus.Client to addr with the given exchange timeout
// and closes it when the test ends.
func dialWith(t *testing.T, addr string, timeout time.Duration) *modbus.Client {
	t.Helper()
	c, err := modbus.Dial(t.Context(), addr, testUnit, timeout)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// readOne reads one register at addr and fails the test on error.
func readOne(t *testing.T, c *modbus.Client, addr uint16) uint16 {
	t.Helper()
	got, err := c.ReadHolding(t.Context(), addr, 1)
	if err != nil {
		t.Fatalf("ReadHolding(%d): %v", addr, err)
	}
	return got[0]
}

func TestSetWordsMerges(t *testing.T) {
	const soc uint16 = 40527
	freq, ok := stream.ByName("inverter_frequency")
	if !ok {
		t.Fatal("inverter_frequency not in the table")
	}
	other := stream.WireAddress(freq)
	words := Synthetic()
	s := New(words)
	c := dial(t, start(t, s))

	if got := readOne(t, c, soc); got != 57 {
		t.Fatalf("system_soc = %d, want 57", got)
	}
	s.SetWords(map[uint16]uint16{soc: 80})
	if got := readOne(t, c, soc); got != 80 {
		t.Fatalf("system_soc after SetWords = %d, want 80", got)
	}
	if got := readOne(t, c, other); got != words[other] {
		t.Fatalf("word %d = %#04x, want unchanged %#04x", other, got, words[other])
	}

	s.SetWords(map[uint16]uint16{40608: 1})
	_, err := c.ReadHolding(t.Context(), 40608, 1)
	wantException(t, err, 2)
}

func TestSetDelay(t *testing.T) {
	const timeout = 100 * time.Millisecond
	s := New(map[uint16]uint16{100: 0xAAAA})
	addr := start(t, s)

	s.SetDelay(300 * time.Millisecond)
	slow := dialWith(t, addr, timeout)
	if _, err := slow.ReadHolding(t.Context(), 100, 1); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("delayed read error = %v, want os.ErrDeadlineExceeded", err)
	}

	s.SetDelay(0)
	fast := dialWith(t, addr, timeout)
	if got := readOne(t, fast, 100); got != 0xAAAA {
		t.Fatalf("read after SetDelay(0) = %#04x, want 0xaaaa", got)
	}
}

func TestDropNext(t *testing.T) {
	s := New(map[uint16]uint16{100: 0xAAAA})
	addr := start(t, s)
	c := dial(t, addr)
	readOne(t, c, 100)

	s.DropNext()
	if _, err := c.ReadHolding(t.Context(), 100, 1); err == nil {
		t.Fatal("read after DropNext succeeded, want an error from the dropped connection")
	}

	fresh := dial(t, addr)
	for range 3 {
		readOne(t, fresh, 100)
	}
	if got := s.Connections(); got != 2 {
		t.Fatalf("Connections = %d, want 2", got)
	}
}

func TestSetRefuse(t *testing.T) {
	s := New(map[uint16]uint16{100: 0xAAAA})
	addr := start(t, s)

	s.SetRefuse(true)
	refused := dial(t, addr)
	if _, err := refused.ReadHolding(t.Context(), 100, 1); err == nil {
		t.Fatal("read on a refused connection succeeded, want an error")
	}
	if got := s.Connections(); got != 1 {
		t.Fatalf("Connections = %d, want 1", got)
	}

	s.SetRefuse(false)
	readOne(t, dial(t, addr), 100)
	if got := s.Connections(); got != 2 {
		t.Fatalf("Connections = %d, want 2", got)
	}
}

func TestControlsConcurrent(t *testing.T) {
	s := New(map[uint16]uint16{100: 0xAAAA})
	addr := start(t, s)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := uint16(0); ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			s.SetWords(map[uint16]uint16{100: i})
			s.SetDelay(time.Duration(i%2) * time.Millisecond)
			s.SetRefuse(i%5 == 0)
			if i%7 == 0 {
				s.DropNext()
			}
		}
	})

	for range 50 {
		c, err := modbus.Dial(t.Context(), addr, testUnit, testTimeout)
		if err != nil {
			continue
		}
		_, _ = c.ReadHolding(t.Context(), 100, 1)
		_ = c.Close()
	}
	close(stop)
	wg.Wait()

	s.SetRefuse(false)
	s.SetDelay(0)
	s.SetWords(map[uint16]uint16{100: 0xBBBB})
	c := dial(t, addr)
	got, err := c.ReadHolding(t.Context(), 100, 1)
	if err != nil {
		got, err = dial(t, addr).ReadHolding(t.Context(), 100, 1)
	}
	if err != nil || got[0] != 0xBBBB {
		t.Fatalf("read after the controls settled = %v, %v; want [0xbbbb]", got, err)
	}
}

// sendRead writes a raw function 03 request for unit 1 with transaction ID
// tx on conn.
func sendRead(t *testing.T, conn net.Conn, tx, addr, count uint16) {
	t.Helper()
	frame := make([]byte, 12)
	binary.BigEndian.PutUint16(frame[0:], tx)
	binary.BigEndian.PutUint16(frame[4:], 6)
	frame[6] = testUnit
	frame[7] = funcReadHolding
	binary.BigEndian.PutUint16(frame[8:], addr)
	binary.BigEndian.PutUint16(frame[10:], count)
	if _, err := conn.Write(frame); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// readFrame reads one response frame from conn within d and returns its
// transaction ID and PDU, or the read error.
func readFrame(conn net.Conn, d time.Duration) (uint16, []byte, error) {
	if err := conn.SetReadDeadline(time.Now().Add(d)); err != nil {
		return 0, nil, err
	}
	var hdr [mbapLen]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return 0, nil, err
	}
	body := make([]byte, binary.BigEndian.Uint16(hdr[4:])-1)
	if _, err := io.ReadFull(conn, body); err != nil {
		return 0, nil, err
	}
	return binary.BigEndian.Uint16(hdr[0:]), body, nil
}

// wantAnswer fails the test unless conn's next response has transaction ID
// tx and carries the synthetic state of charge.
func wantAnswer(t *testing.T, conn net.Conn, tx uint16) {
	t.Helper()
	gotTx, pdu, err := readFrame(conn, testTimeout)
	if err != nil {
		t.Fatalf("tx %d: %v", tx, err)
	}
	if gotTx != tx {
		t.Fatalf("transaction ID = %d, want %d", gotTx, tx)
	}
	if want := []byte{funcReadHolding, 2, 0, 57}; !slices.Equal(pdu, want) {
		t.Fatalf("tx %d PDU = % x, want % x", tx, pdu, want)
	}
}

// openConnections returns how many connections s is serving.
func openConnections(s *Server) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns)
}

func TestWithExclusiveClient(t *testing.T) {
	s := New(Synthetic(), WithExclusiveClient())
	addr := start(t, s)

	a := rawConn(t, addr)
	sendRead(t, a, 1, stream.AddrSystemSOC, 1)
	wantAnswer(t, a, 1)

	b := rawConn(t, addr)
	sendRead(t, b, 1, stream.AddrSystemSOC, 1)
	wantAnswer(t, b, 1)

	sendRead(t, a, 2, stream.AddrSystemSOC, 1)
	var ne net.Error
	if _, _, err := readFrame(a, 200*time.Millisecond); !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("read on the older connection = %v, want a timeout", err)
	}
	if got := s.FunctionCounts()[funcReadHolding]; got != 3 {
		t.Fatalf("function 03 count = %d, want 3 (the unanswered read counted)", got)
	}

	if err := b.Close(); err != nil {
		t.Fatalf("close b: %v", err)
	}
	deadline := time.Now().Add(testTimeout)
	for openConnections(s) != 1 {
		if time.Now().After(deadline) {
			t.Fatal("server never noticed the newer connection close")
		}
		time.Sleep(time.Millisecond)
	}

	sendRead(t, a, 3, stream.AddrSystemSOC, 1)
	wantAnswer(t, a, 3)
}

func TestWithoutExclusiveClientAnswersEveryone(t *testing.T) {
	addr := start(t, New(Synthetic()))
	a := rawConn(t, addr)
	b := rawConn(t, addr)
	sendRead(t, b, 1, stream.AddrSystemSOC, 1)
	wantAnswer(t, b, 1)
	sendRead(t, a, 1, stream.AddrSystemSOC, 1)
	wantAnswer(t, a, 1)
}

func TestStartAtLoopbackOnly(t *testing.T) {
	ipv6 := true
	if ln, err := net.Listen("tcp", "[::1]:0"); err != nil {
		ipv6 = false
	} else {
		_ = ln.Close()
	}
	for _, tc := range []struct {
		addr    string
		ok      bool
		prefix  string
		needsV6 bool
	}{
		{addr: "127.0.0.1:0", ok: true, prefix: "127.0.0.1:"},
		{addr: "localhost:0", ok: true},
		{addr: "[::1]:0", ok: true, prefix: "[::1]:", needsV6: true},
		{addr: "0.0.0.0:0"},
		{addr: ":0"},
		{addr: "192.0.2.1:5020"},
		{addr: "example.com:0"},
		{addr: "[::]:0"},
	} {
		t.Run(tc.addr, func(t *testing.T) {
			if tc.needsV6 && !ipv6 {
				t.Skip("no IPv6 loopback")
			}
			s := New(Synthetic())
			t.Cleanup(func() { _ = s.Close() })
			got, err := s.StartAt(tc.addr)
			if !tc.ok {
				if err == nil {
					t.Fatalf("StartAt(%q) = %q, want an error", tc.addr, got)
				}
				if !strings.Contains(err.Error(), "loopback") {
					t.Errorf("error = %q, want it to name loopback", err)
				}
				if s.Addr() != "" {
					t.Errorf("Addr after a refused StartAt = %q, want empty", s.Addr())
				}
				addr, err := s.Start()
				if err != nil {
					t.Fatalf("Start after a refused StartAt: %v", err)
				}
				if !strings.HasPrefix(addr, "127.0.0.1:") {
					t.Errorf("Start = %q, want 127.0.0.1", addr)
				}
				return
			}
			if err != nil {
				t.Fatalf("StartAt(%q): %v", tc.addr, err)
			}
			if !strings.HasPrefix(got, tc.prefix) {
				t.Errorf("StartAt(%q) = %q, want prefix %q", tc.addr, got, tc.prefix)
			}
			if got != s.Addr() {
				t.Errorf("StartAt = %q, Addr = %q", got, s.Addr())
			}
			v, err := dial(t, got).ReadHolding(t.Context(), stream.AddrSystemSOC, 1)
			if err != nil || v[0] != 57 {
				t.Fatalf("read via StartAt address = %v, %v; want [57]", v, err)
			}
			if _, err := s.StartAt(tc.addr); err == nil {
				t.Error("second StartAt succeeded, want already started")
			}
		})
	}
}

// fakeListener is a net.Listener bound, as far as its Addr says, to addr;
// it accepts nothing and records Close.
type fakeListener struct {
	addr   net.Addr
	closed chan struct{}
}

func (l *fakeListener) Accept() (net.Conn, error) {
	<-l.closed
	return nil, net.ErrClosed
}

func (l *fakeListener) Close() error {
	select {
	case <-l.closed:
	default:
		close(l.closed)
	}
	return nil
}

func (l *fakeListener) Addr() net.Addr { return l.addr }

func TestStartAtRefusesNonLoopbackBind(t *testing.T) {
	s := New(Synthetic())
	t.Cleanup(func() { _ = s.Close() })
	fake := &fakeListener{addr: &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 5020}, closed: make(chan struct{})}
	s.listenTCP = func(network, addr string) (net.Listener, error) { return fake, nil }

	got, err := s.StartAt("localhost:5020")
	if err == nil || err.Error() != "mockdevice: listen address must be loopback" {
		t.Fatalf("StartAt(localhost) bound to 192.0.2.1 = %q, %v; want the loopback error", got, err)
	}
	select {
	case <-fake.closed:
	default:
		t.Error("the non-loopback listener was left open")
	}
	if s.Addr() != "" {
		t.Errorf("Addr after a refused bind = %q, want empty", s.Addr())
	}
	s.listenTCP = net.Listen
	if addr, err := s.Start(); err != nil || !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Errorf("Start after a refused bind = %q, %v; want a 127.0.0.1 address", addr, err)
	}
}

func TestStartAtAfterClose(t *testing.T) {
	s := New(nil)
	_ = s.Close()
	if _, err := s.StartAt("127.0.0.1:0"); err == nil {
		t.Fatal("StartAt after Close succeeded, want an error")
	}
}
