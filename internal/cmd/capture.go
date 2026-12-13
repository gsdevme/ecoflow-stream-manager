package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/buildinfo"
	"github.com/gsdevme/ecoflow-stream-manager/internal/config"
	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
	"github.com/gsdevme/ecoflow-stream-manager/internal/modbus"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/spf13/cobra"
)

// defaultPace is the default pause between capture reads.
const defaultPace = 100 * time.Millisecond

// errNothingRead is returned when a capture finished but no register read
// returned words. The fixture is still written, as evidence.
var errNothingRead = errors.New("capture: no register could be read")

// captureFlags holds the capture command's flags.
type captureFlags struct {
	out              string
	live             bool
	pace             time.Duration
	probeConnections bool
}

// captureCommand holds what the capture subcommand needs when it runs: where
// its configuration comes from, the test hooks, and the flags cobra parses
// into it before RunE is called.
type captureCommand struct {
	getenv func(string) string
	hooks  Hooks
	flags  captureFlags
}

// runE is the capture command's RunE. It hands the parsed flags and the
// command's context and writers to runCapture.
func (cc *captureCommand) runE(c *cobra.Command, _ []string) error {
	return runCapture(c.Context(), cc.getenv, c.OutOrStdout(), c.ErrOrStderr(), cc.flags, cc.hooks)
}

// newCaptureCommand returns the capture subcommand. getenv supplies the
// configuration and hooks the mock device.
func newCaptureCommand(getenv func(string) string, hooks Hooks) *cobra.Command {
	cc := &captureCommand{getenv: getenv, hooks: hooks}
	fl := &cc.flags
	c := &cobra.Command{
		Use:   "capture",
		Short: "Read every documented register once and write a redacted fixture",
		Long: `Capture reads the documented register map with Modbus function 03 only,
then writes a redacted JSON fixture to --out and a summary to stdout.

In MODE=mock it reads a synthetic device on loopback. Reading the real
device needs both MODE=live and the --live flag.`,
		Args: cobra.NoArgs,
		RunE: cc.runE,
	}
	f := c.Flags()
	f.StringVar(&fl.out, "out", "", "fixture file to write (required); its directory must exist")
	f.BoolVar(&fl.live, "live", false, "read the real device; also requires MODE=live")
	f.DurationVar(&fl.pace, "pace", defaultPace, "pause between reads; 0 means none, negative is refused")
	f.BoolVar(&fl.probeConnections, "probe-connections", false, "also read system_soc over a second connection")
	return c
}

// runCapture runs one capture, in this fixed order: load the config, apply
// the mode guard, validate --pace and --out, connect, capture, write the
// fixture, print the summary, and fail if no register could be read. The
// guard and the flag checks return before any listener or dial. If ctx ends, it returns
// the context error and writes nothing.
func runCapture(ctx context.Context, getenv func(string) string, stdout, stderr io.Writer, fl captureFlags, hooks Hooks) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return fmt.Errorf("capture: %w", err)
	}
	if err := checkMode("capture", cfg.Mode, fl.live); err != nil {
		return err
	}
	if fl.pace < 0 {
		return errors.New("capture: --pace must not be negative")
	}
	if err := checkOut(fl.out); err != nil {
		return err
	}
	log := newLogger(cfg, stderr)
	log.InfoContext(ctx, "capture starting", "config", cfg, "version", buildinfo.Version, "pace", fl.pace, "probe_connections", fl.probeConnections)

	synthetic := cfg.Mode == config.ModeMock
	var addr string
	if synthetic {
		srv, err := startMock("capture", hooks)
		if err != nil {
			return err
		}
		defer func() { _ = srv.Close() }()
		addr = srv.Addr()
	} else {
		addr = cfg.DeviceAddr()
	}

	sess := &session{addr: addr, unitID: cfg.DeviceUnitID, timeout: cfg.DeviceTimeout, log: log}
	defer sess.close()
	if err := sess.connect(ctx); err != nil {
		if ctx.Err() != nil {
			return interrupted(ctx.Err())
		}
		return fmt.Errorf("capture: connect: %w", err)
	}

	opts := stream.CaptureOptions{
		UnitID:    cfg.DeviceUnitID,
		Pace:      fl.pace,
		Synthetic: synthetic,
		Redial:    sess.redial,
	}
	if fl.probeConnections {
		opts.ProbeConnection = sess.probe
	}
	f, err := stream.Capture(ctx, sess.current, opts)
	if err != nil {
		return interrupted(err)
	}
	if err := ctx.Err(); err != nil {
		return interrupted(err)
	}

	if err := stream.WriteFile(fl.out, f); err != nil {
		return fmt.Errorf("capture: %w", err)
	}
	log.InfoContext(ctx, "capture written", "out", fl.out, "registers", len(f.Registers), "registers_read", f.Successes())
	if err := stream.WriteSummary(stdout, f); err != nil {
		return fmt.Errorf("capture: %w", err)
	}
	if f.Successes() == 0 {
		return errNothingRead
	}
	return nil
}

// interrupted wraps the context error that stopped a capture.
func interrupted(err error) error {
	return fmt.Errorf("capture: interrupted, nothing written: %w", err)
}

// checkMode is the two-key guard on the real device: MODE=live and --live
// must be given together. cmd is the command name that prefixes the error.
func checkMode(cmd string, mode config.Mode, live bool) error {
	switch {
	case mode == config.ModeLive && !live:
		return fmt.Errorf("%s: MODE=live also requires the --live flag", cmd)
	case live && mode != config.ModeLive:
		return fmt.Errorf("%s: --live requires MODE=live", cmd)
	}
	return nil
}

// checkOut validates --out before anything connects: it must be given, must
// not be a directory, and its parent must be an existing, writable
// directory. Writability is tested by creating and removing a hidden file
// next to out.
func checkOut(out string) error {
	if out == "" {
		return errors.New("capture: --out is required")
	}
	if fi, err := os.Stat(out); err == nil && fi.IsDir() {
		return fmt.Errorf("capture: --out %s is a directory", out)
	}
	dir := filepath.Dir(out)
	fi, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("capture: --out directory %s does not exist", dir)
	case err != nil:
		return fmt.Errorf("capture: --out directory: %w", err)
	case !fi.IsDir():
		return fmt.Errorf("capture: --out directory %s is not a directory", dir)
	}
	probe, err := os.CreateTemp(dir, "."+filepath.Base(out)+".*.check")
	if err != nil {
		return fmt.Errorf("capture: --out directory %s is not writable: %w", dir, err)
	}
	name := probe.Name()
	_ = probe.Close()
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("capture: --out write check: %w", err)
	}
	return nil
}

// startMock starts the mock device that hooks describe on loopback and
// passes it to hooks.OnMock. cmd is the command name that prefixes the
// error.
func startMock(cmd string, hooks Hooks) (*mockdevice.Server, error) {
	words := hooks.MockWords
	if words == nil {
		words = mockdevice.Synthetic()
	}
	srv := mockdevice.New(words, hooks.MockOptions...)
	if _, err := srv.Start(); err != nil {
		return nil, fmt.Errorf("%s: start mock device: %w", cmd, err)
	}
	if hooks.OnMock != nil {
		hooks.OnMock(srv)
	}
	return srv, nil
}

// readCloser is how capture holds a connection: reads and Close only, so
// nothing in capture can reach a write method.
type readCloser interface {
	stream.Reader
	io.Closer
}

// session owns every connection one capture opens to its target. Each goes
// through modbus.Dial, whose errors never name the address, and nothing here
// adds the address to an error or a log record. Every connection is held
// behind readOnlyConn, so capture cannot write.
type session struct {
	addr    string
	unitID  uint8
	timeout time.Duration
	log     *slog.Logger
	current readCloser
}

// dial opens a new read-only connection to the target. On error the result
// is a literal nil.
func (s *session) dial(ctx context.Context) (readCloser, error) {
	c, err := modbus.Dial(ctx, s.addr, s.unitID, s.timeout)
	if err != nil {
		return nil, err
	}
	return readOnlyConn{r: c, c: c}, nil
}

// connect opens the main connection.
func (s *session) connect(ctx context.Context) error {
	c, err := s.dial(ctx)
	if err != nil {
		return err
	}
	s.current = c
	return nil
}

// redial is the capture's Redial: it closes the broken main connection and
// opens a new one, which becomes the main connection. A failure is logged
// here because the capture discards it.
func (s *session) redial(ctx context.Context) (stream.Reader, error) {
	s.close()
	c, err := s.dial(ctx)
	if err != nil {
		s.log.WarnContext(ctx, "capture reconnect failed", "err", err)
		return nil, err
	}
	s.log.InfoContext(ctx, "capture reconnected after a transport error")
	s.current = c
	return c, nil
}

// probe is the capture's ProbeConnection: it opens a second connection while
// the main one is open, reads system_soc and closes it.
func (s *session) probe(ctx context.Context) error {
	c, err := s.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	_, err = c.ReadHolding(ctx, stream.AddrSystemSOC, 1)
	return err
}

// close closes the main connection, if one is open.
func (s *session) close() {
	if s.current != nil {
		_ = s.current.Close()
		s.current = nil
	}
}
