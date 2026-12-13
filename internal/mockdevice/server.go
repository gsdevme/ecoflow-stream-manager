// Package mockdevice is a loopback Modbus TCP server that stands in for the
// STREAM device in tests, end-to-end tests and MODE=mock.
//
// It is backed by a map of register address to word. Function 03 returns
// the words when every address in the requested range is in the map and
// exception 02 otherwise; write-only registers, such as the heartbeat, are
// never in the map. Exception 02 on a read that covers an unassigned (gap)
// address matches the real device: the owner's capture of 2026-12-06 saw it
// on each of the three reads that bridge a gap between documented registers.
// The capture never read the heartbeat, so its behaviour stays unconfirmed.
// Function 06 is answered with an exact echo on the three registers
// stream.ControlWritable allows and with a 0x86 exception elsewhere; any
// other function code is answered with exception 01 and counted, never acted
// on, so tests can prove which functions were sent.
//
// The server listens on loopback only: Start on 127.0.0.1 at a free port,
// StartAt on a given loopback address. Options inject the failures tests
// need: a delay, a dropped connection, an exception at an address and a
// limit on concurrent connections. WithExclusiveClient reproduces the
// device's connection contention by answering only the newest open
// connection. Runtime controls change a running server:
// SetWords merges new words into the map, SetDelay changes the delay,
// DropNext drops the connection that sends the next request, and SetRefuse
// closes every new connection at once.
//
// A Sim behind the server simulates the control point, the 60 s heartbeat
// watchdog and the ramp of battery, grid and inverter power, all on an
// injectable clock. Until something writes, reads return exactly the words
// the server was given.
package mockdevice

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

const (
	funcReadHolding uint8 = 0x03
	funcWriteSingle uint8 = 0x06
	exceptionBit    uint8 = 0x80
	maxReadCount          = 125

	excIllegalFunction uint8 = 0x01
	excIllegalAddress  uint8 = 0x02
	excIllegalValue    uint8 = 0x03

	mbapLen = 7
	// minFrameLength and maxFrameLength bound the MBAP length field: the
	// unit ID plus a PDU of 1 to 253 bytes.
	minFrameLength = 2
	maxFrameLength = 254
)

// Server is a mock Modbus TCP device. Configure it with New or FromFixture,
// call Start, and Close it when done. Its methods are safe for concurrent
// use.
type Server struct {
	dropAfter int
	failAt    map[uint16]uint8
	maxConns  int
	exclusive bool
	sim       *Sim
	// listenTCP is net.Listen, replaced in tests.
	listenTCP func(network, addr string) (net.Listener, error)

	done chan struct{}
	wg   sync.WaitGroup

	mu          sync.Mutex
	delay       time.Duration
	dropNext    bool
	refuse      bool
	ln          net.Listener
	started     bool
	closed      bool
	conns       map[net.Conn]int
	connections int
	requests    int
	dropped     bool
	functions   map[uint8]int
}

// Option configures a Server or a Sim. New applies every option; NewSim
// applies the simulator's (WithClock, WithWatchdog, WithRamp) and ignores the
// rest.
type Option func(*options)

// options holds every setting an Option can change.
type options struct {
	dropAfter int
	failAt    map[uint16]uint8
	maxConns  int
	exclusive bool
	delay     time.Duration
	clock     func() time.Time
	watchdog  time.Duration
	ramp      time.Duration
}

// buildOptions returns the defaults with opts applied in order.
func buildOptions(opts []Option) options {
	o := options{
		dropAfter: -1,
		failAt:    make(map[uint16]uint8),
		clock:     time.Now,
		watchdog:  defaultWatchdog,
		ramp:      defaultRamp,
	}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// WithDelay makes the server wait d before every response. Close interrupts
// the wait.
func WithDelay(d time.Duration) Option {
	return func(o *options) { o.delay = d }
}

// WithDropAfter makes the server answer the first n requests it receives,
// counted across all connections, then close the connection that sends
// request n+1 without answering it. The drop happens once; later requests on
// new connections are answered. A negative n disables the drop.
func WithDropAfter(n int) Option {
	return func(o *options) { o.dropAfter = n }
}

// WithFailAddress makes any function 03 read whose range covers addr fail
// with exception code. It may be given more than once.
func WithFailAddress(addr uint16, code uint8) Option {
	return func(o *options) { o.failAt[addr] = code }
}

// WithMaxConnections makes the server close, without reading from it, any
// connection that arrives while n are already open. Zero or negative means
// no limit.
func WithMaxConnections(n int) Option {
	return func(o *options) { o.maxConns = n }
}

// WithExclusiveClient makes the newest open connection own the device, as on
// the real device under contention: a request on any other connection is
// read and counted but never answered, so that client times out, until its
// connection is the newest open one again. A request skipped this way is
// never answered later. Off by default, so tests that open several
// connections are unaffected.
func WithExclusiveClient() Option {
	return func(o *options) { o.exclusive = true }
}

// WithClock makes the simulator read the time from now instead of time.Now,
// so a test can advance a fake clock past the watchdog without sleeping.
// time.Now is already fake inside a synctest bubble.
func WithClock(now func() time.Time) Option {
	return func(o *options) { o.clock = now }
}

// WithWatchdog sets how long after the last heartbeat the override stays
// active; the default is 60 s, as on the device.
func WithWatchdog(d time.Duration) Option {
	return func(o *options) { o.watchdog = d }
}

// WithRamp sets how long battery power takes to reach a new target; the
// default is 6 s. Zero or negative moves it at once.
func WithRamp(d time.Duration) Option {
	return func(o *options) { o.ramp = d }
}

// New returns a Server that serves a copy of words, keyed by wire address,
// through a Sim built from the same options. Addresses of write-only
// registers are removed from the copy. The server is not listening until
// Start.
func New(words map[uint16]uint16, opts ...Option) *Server {
	o := buildOptions(opts)
	return &Server{
		dropAfter: o.dropAfter,
		failAt:    o.failAt,
		maxConns:  o.maxConns,
		exclusive: o.exclusive,
		delay:     o.delay,
		sim:       newSim(words, o),
		listenTCP: net.Listen,
		done:      make(chan struct{}),
		conns:     make(map[net.Conn]int),
		functions: make(map[uint8]int),
	}
}

// dropWriteOnly deletes the addresses of write-only registers from words.
func dropWriteOnly(words map[uint16]uint16) {
	for r := range stream.All() {
		if r.Access != stream.WriteOnly {
			continue
		}
		for i := range r.Words {
			delete(words, stream.WireAddress(r)+i)
		}
	}
}

// FromFixture returns a Server that serves the words of every successful
// register read in f. A nil fixture serves nothing.
func FromFixture(f *stream.Fixture, opts ...Option) *Server {
	var words map[uint16]uint16
	if f != nil {
		words = f.WordMap()
	}
	return New(words, opts...)
}

// Start listens on 127.0.0.1 at a free port and serves connections in the
// background until Close. It returns the host:port to dial. Start or StartAt
// may be called once between them, and not after Close.
func (s *Server) Start() (string, error) {
	return s.listen("127.0.0.1:0")
}

// StartAt is Start on addr, a host:port whose host is localhost or a literal
// loopback IP (127.0.0.0/8 or ::1). Any other address is refused before
// anything listens; since localhost is resolved by the listen, an address
// it binds that is not loopback is closed and refused too. A refused call
// leaves the server startable. It shares Start's once-only rules.
func (s *Server) StartAt(addr string) (string, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return "", errors.New("mockdevice: listen address must be host:port")
	}
	if !isLoopback(host) {
		return "", errLoopback
	}
	return s.listen(addr)
}

// errLoopback refuses a listen address, or a bound address, that is not
// loopback.
var errLoopback = errors.New("mockdevice: listen address must be loopback")

// isLoopback reports whether host is localhost or a literal loopback IP.
func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

// listen starts serving on addr unless the server is closed or already
// started. A listener bound to anything but a loopback IP is closed and
// refused with the same error as StartAt's check.
func (s *Server) listen(addr string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", errors.New("mockdevice: server closed")
	}
	if s.started {
		return "", errors.New("mockdevice: server already started")
	}
	ln, err := s.listenTCP("tcp", addr)
	if err != nil {
		return "", fmt.Errorf("mockdevice: listen: %w", err)
	}
	if bound, err := netip.ParseAddrPort(ln.Addr().String()); err != nil || !bound.Addr().IsLoopback() {
		_ = ln.Close()
		return "", errLoopback
	}
	s.ln = ln
	s.started = true
	s.wg.Go(s.accept)
	return ln.Addr().String(), nil
}

// Addr returns the host:port the server listens on, as Start returned it,
// or "" before Start.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Close stops accepting connections, closes every open connection and
// returns once every goroutine the server started has exited. It is safe to
// call more than once and before Start.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.done)
	var err error
	if s.ln != nil {
		err = s.ln.Close()
	}
	for c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()

	s.wg.Wait()
	return err
}

// FunctionCounts returns how many requests the server has received with
// each function code, including requests it refused or dropped.
func (s *Server) FunctionCounts() map[uint8]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.functions)
}

// Connections returns how many connections the server has accepted in
// total, including those closed by WithMaxConnections or SetRefuse.
func (s *Server) Connections() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connections
}

// SetWords merges words into the served map, keyed by wire address, so later
// reads see them. Addresses of write-only registers are skipped, as in New.
// Words for the control point or the battery target change the simulated
// registers, as a write would.
func (s *Server) SetWords(words map[uint16]uint16) {
	s.sim.setWords(words)
}

// Control returns the simulated control state.
func (s *Server) Control() SimControl {
	return s.sim.Control()
}

// SetDelay makes the server wait d before every later response; zero or
// negative means no wait. A wait already in progress keeps its duration.
func (s *Server) SetDelay(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delay = d
}

// DropNext makes the server close, without answering, the connection that
// sends the next request. The drop happens once and is independent of
// WithDropAfter.
func (s *Server) DropNext() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropNext = true
}

// SetRefuse with on true makes the server close every newly accepted
// connection at once, without reading from it; each still counts in
// Connections. False serves new connections again; open ones are untouched.
func (s *Server) SetRefuse(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuse = on
}

// accept accepts connections until the listener is closed, handing each one
// to its own goroutine.
func (s *Server) accept() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		if !s.track(conn) {
			_ = conn.Close()
			continue
		}
		s.wg.Go(func() {
			defer s.untrack(conn)
			s.serve(conn)
		})
	}
}

// track counts conn and records it as open with its accept sequence number,
// unless the server is closed, refusing connections or at its connection
// limit. It returns whether conn should be served.
func (s *Server) track(conn net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.connections++
	if s.closed || s.refuse || (s.maxConns > 0 && len(s.conns) >= s.maxConns) {
		return false
	}
	s.conns[conn] = s.connections
	return true
}

// untrack closes conn and forgets it.
func (s *Server) untrack(conn net.Conn) {
	_ = conn.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.conns, conn)
}

// serve answers requests on conn one at a time until the client closes it,
// a frame is malformed, a drop is due or the server closes. In exclusive
// mode a request on a connection that is not the newest open one is counted
// and skipped, and conn keeps reading.
func (s *Server) serve(conn net.Conn) {
	var hdr [mbapLen]byte
	for {
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			return
		}
		length := int(binary.BigEndian.Uint16(hdr[4:]))
		if binary.BigEndian.Uint16(hdr[2:]) != 0 || length < minFrameLength || length > maxFrameLength {
			return
		}
		pdu := make([]byte, length-1)
		if _, err := io.ReadFull(conn, pdu); err != nil {
			return
		}
		if s.record(pdu[0]) {
			return
		}
		if !s.owns(conn) {
			continue
		}
		if !s.wait() {
			return
		}
		if _, err := conn.Write(frame(hdr, s.respond(pdu))); err != nil {
			return
		}
	}
}

// record counts a request with function code fn and reports whether its
// connection is to be dropped instead of answered, by DropNext or
// WithDropAfter.
func (s *Server) record(fn uint8) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.functions[fn]++
	s.requests++
	if s.dropNext {
		s.dropNext = false
		return true
	}
	if !s.dropped && s.dropAfter >= 0 && s.requests > s.dropAfter {
		s.dropped = true
		return true
	}
	return false
}

// owns reports whether conn may be answered: always, unless exclusive mode
// is on and a newer connection is open.
func (s *Server) owns(conn net.Conn) bool {
	if !s.exclusive {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	seq := s.conns[conn]
	for _, other := range s.conns {
		if other > seq {
			return false
		}
	}
	return true
}

// wait sleeps for the delay set when it is called and reports false if the
// server closed first.
func (s *Server) wait() bool {
	s.mu.Lock()
	d := s.delay
	s.mu.Unlock()
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-s.done:
		return false
	}
}

// respond returns the response PDU for a request PDU.
func (s *Server) respond(pdu []byte) []byte {
	switch fn := pdu[0]; fn {
	case funcReadHolding:
		return s.read(pdu)
	case funcWriteSingle:
		return s.write(pdu)
	default:
		return exception(fn, excIllegalFunction)
	}
}

// read answers a function 03 request: an address set by WithFailAddress
// fails first, then the Sim answers.
func (s *Server) read(pdu []byte) []byte {
	if len(pdu) != 5 {
		return exception(funcReadHolding, excIllegalValue)
	}
	addr := binary.BigEndian.Uint16(pdu[1:])
	count := binary.BigEndian.Uint16(pdu[3:])
	if count == 0 || count > maxReadCount {
		return exception(funcReadHolding, excIllegalValue)
	}
	if int(addr)+int(count) > 1<<16 {
		return exception(funcReadHolding, excIllegalAddress)
	}
	for i := range count {
		if code, ok := s.failAt[addr+i]; ok {
			return exception(funcReadHolding, code)
		}
	}
	words, code := s.sim.Read(addr, count)
	if code != 0 {
		return exception(funcReadHolding, code)
	}
	out := make([]byte, 2, 2+2*len(words))
	out[0] = funcReadHolding
	out[1] = byte(2 * len(words))
	for _, w := range words {
		out = binary.BigEndian.AppendUint16(out, w)
	}
	return out
}

// write answers a function 06 request with the request's own PDU when the
// Sim accepts it, and a 0x86 exception otherwise.
func (s *Server) write(pdu []byte) []byte {
	if len(pdu) != 5 {
		return exception(funcWriteSingle, excIllegalValue)
	}
	if code := s.sim.Write(binary.BigEndian.Uint16(pdu[1:]), binary.BigEndian.Uint16(pdu[3:])); code != 0 {
		return exception(funcWriteSingle, code)
	}
	return pdu
}

// exception returns an exception PDU for function fn with code: fn with the
// exception bit set, then the code.
func exception(fn, code uint8) []byte {
	return []byte{fn | exceptionBit, code}
}

// frame wraps pdu in an MBAP header that echoes the request's transaction
// and unit IDs.
func frame(req [mbapLen]byte, pdu []byte) []byte {
	out := make([]byte, mbapLen, mbapLen+len(pdu))
	copy(out[0:2], req[0:2])
	binary.BigEndian.PutUint16(out[4:], uint16(1+len(pdu)))
	out[6] = req[6]
	return append(out, pdu...)
}
