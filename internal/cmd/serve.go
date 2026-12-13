// The serve command composes the daemon: it loads the config, guards the
// real device behind MODE=live plus --live, starts the mock device in mock
// mode, binds the HTTP listener, then runs the poller, the read-only status
// page and, unless MQTT is off, the MQTT bridge until the context is
// cancelled. With CONTROL_ENABLED on it also builds the plan store, dials
// through the control adapter, gives the store to the poller and to the
// bridge; with it off the connection cannot write. Once serving, every
// exit, clean or not, takes one teardown path: stop the MQTT bridge and
// wait for it, stop its connection-up hooks, publish device and bridge
// offline and disconnect; then stop the poller and wait for it (it releases
// the control point, then closes the device connection), shut down HTTP,
// close the mock; an exit before serving closes only what was started. The
// device address is never logged, rendered or put in an error.

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/buildinfo"
	"github.com/gsdevme/ecoflow-stream-manager/internal/config"
	"github.com/gsdevme/ecoflow-stream-manager/internal/control"
	"github.com/gsdevme/ecoflow-stream-manager/internal/modbus"
	"github.com/gsdevme/ecoflow-stream-manager/internal/poller"
	"github.com/gsdevme/ecoflow-stream-manager/internal/server"
	"github.com/spf13/cobra"
)

// httpShutdownTimeout bounds the graceful HTTP shutdown once serve stops.
const httpShutdownTimeout = 5 * time.Second

// serveFlags holds the serve command's flags.
type serveFlags struct {
	live bool
}

// serveCommand holds what the serve subcommand needs when it runs: where its
// configuration comes from, the test hooks, and the flags cobra parses into
// it before RunE is called.
type serveCommand struct {
	getenv func(string) string
	hooks  Hooks
	flags  serveFlags
}

// runE is the serve command's RunE. It hands the parsed flags and the
// command's context and writers to runServe.
func (sc *serveCommand) runE(c *cobra.Command, _ []string) error {
	return runServe(c.Context(), sc.getenv, c.OutOrStdout(), c.ErrOrStderr(), sc.flags, sc.hooks)
}

// newServeCommand returns the serve subcommand. getenv supplies the
// configuration and hooks the mock device and the HTTP bind.
func newServeCommand(getenv func(string) string, hooks Hooks) *cobra.Command {
	sc := &serveCommand{getenv: getenv, hooks: hooks}
	c := &cobra.Command{
		Use:   "serve",
		Short: "Poll the device and serve a read-only status page",
		Long: `Serve polls the device with Modbus function 03, tier by tier, and
serves a read-only status page on HTTP_ADDR until interrupted: / is the
status page, /healthz answers while the process runs and /readyz answers 200
once the identity has been read and the fast tier is fresh.

In MODE=mock it polls a synthetic device on loopback. Polling the real
device needs both MODE=live and the --live flag.

Once the device ID is known, with MODE=live and MQTT_BROKER_URL it publishes
Home Assistant discovery, availability and state to the broker; in MODE=mock
it publishes into a discarding publisher.

With CONTROL_ENABLED=true it also takes timed charge and discharge windows
from the MQTT plan topic and writes only the control point, battery target
and heartbeat, releasing at each window's end and on shutdown.`,
		Args: cobra.NoArgs,
		RunE: sc.runE,
	}
	c.Flags().BoolVar(&sc.flags.live, "live", false, "poll the real device; also requires MODE=live")
	return c
}

// runServe runs the daemon until ctx is cancelled, then returns nil; it
// returns an error if the config or mode guard fails, the poller cannot be
// built, the HTTP address cannot be bound, or the HTTP server fails. The
// config and the guard are checked before any listener or dial, and the
// HTTP address is bound before the poller starts. In live mode without a
// broker URL it logs mqtt off after serve starting. Unless MQTT is off, the
// MQTT bridge starts after the poller, in its own goroutine, and a broker
// that is down never stops start-up. On exit the bridge's deferred teardown
// runs before the poller's: stop and await the bridge, then stop hooks,
// publish offline and disconnect, so offline goes out while the poller and
// page still run; MQTT failures never change the result. stdout is unused:
// serve writes only log lines, to stderr.
//
// With control on ([config.Config.ControlEnabled]) start-up adds:
//  1. log control on with the two caps, after serve starting;
//  2. dial through controlDialFunc rather than the read-only dialFunc;
//  3. build the plan store with the caps and, in mock mode, close its
//     recovery at once with no plan (there is no broker to recover from);
//  4. give the poller the store as its Controller, so its first cycle
//     releases any stale override before MQTT has connected;
//  5. give the bridge the store, for the plan subscriptions and the plan
//     document, or in mock mode for Hooks.OnInbound.
//
// The poller's context derives from ctx, so on a signal its shutdown
// release runs at once, concurrently with the MQTT teardown; the deferred
// poller wait then waits for it, and the mock (or the device connection,
// which the poller closes last) outlives the release.
func runServe(ctx context.Context, getenv func(string) string, _, stderr io.Writer, fl serveFlags, hooks Hooks) error {
	cfg, err := config.LoadServe(getenv)
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	if err := checkMode("serve", cfg.Mode, fl.live); err != nil {
		return err
	}
	log := newLogger(cfg, stderr)
	log.InfoContext(ctx, "serve starting", "config", cfg, "version", buildinfo.Version)
	controlOn := cfg.ControlEnabled()
	if controlOn {
		log.InfoContext(ctx, "control on", "max_charge_w", cfg.ControlMaxChargeW, "max_discharge_w", cfg.ControlMaxDischargeW)
	}
	mode := mqttModeOf(cfg)
	if mode == mqttModeOff {
		log.InfoContext(ctx, "mqtt off")
	}

	var addr string
	if cfg.Mode == config.ModeMock {
		mock, err := startMock("serve", hooks)
		if err != nil {
			return err
		}
		defer func() { _ = mock.Close() }()
		addr = mock.Addr()
	} else {
		addr = cfg.DeviceAddr()
	}

	opts := poller.Options{
		Dial:         dialFunc(addr, cfg.DeviceUnitID, cfg.DeviceTimeout),
		FastInterval: cfg.PollFastInterval,
		SlowInterval: cfg.PollSlowInterval,
		Pace:         cfg.PollPace,
		Log:          log,
	}
	var plans *control.Store
	var ctlStatus func() server.ControlStatus
	if controlOn {
		plans = buildPlanStore(ctx, cfg, log)
		opts.Dial = controlDialFunc(addr, cfg.DeviceUnitID, cfg.DeviceTimeout)
		opts.Control = storeController{plans}
		ctlStatus = controlStatus(plans)
	}
	p, err := poller.New(opts)
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	bridge := newMQTTBridge(cfg, mode, log, p, hooks, plans)
	var mqttStatus func() server.MQTTStatus
	if bridge != nil {
		mqttStatus = bridge.status
	}

	ln, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("serve: listen: %w", err)
	}
	log.InfoContext(ctx, "serve listening", "http_addr", ln.Addr().String())
	if hooks.OnServe != nil {
		hooks.OnServe(ln.Addr().String())
	}

	srv := newHTTPServer(ctx, server.NewServer(log, p, server.Options{
		Mode: string(cfg.Mode), Version: buildinfo.Version, Started: time.Now(), MQTT: mqttStatus, Control: ctlStatus,
	}), log)
	serveErr := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
	}()
	defer shutdownHTTP(ctx, srv, log)

	pollCtx, stopPoll := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { p.Run(pollCtx) })
	defer func() {
		stopPoll()
		wg.Wait()
	}()

	if bridge != nil {
		mqttCtx, stopMQTT := context.WithCancel(ctx)
		var mwg sync.WaitGroup
		mwg.Go(func() { bridge.run(mqttCtx) })
		defer func() {
			stopMQTT()
			mwg.Wait()
			bridge.teardown(ctx)
		}()
	}

	select {
	case <-ctx.Done():
		log.InfoContext(ctx, "serve stopping")
		return nil
	case err := <-serveErr:
		return fmt.Errorf("serve: http: %w", err)
	}
}

// buildPlanStore returns the plan store for cfg's power caps. In mock mode
// there is no broker to recover a retained plan from, so it closes recovery
// at once with no plan and logs that.
func buildPlanStore(ctx context.Context, cfg *config.Config, log *slog.Logger) *control.Store {
	s := control.NewStore(control.DefaultLimits(cfg.ControlMaxChargeW, cfg.ControlMaxDischargeW))
	if cfg.Mode == config.ModeMock && s.CloseRecovery(time.Now()) {
		log.InfoContext(ctx, "control plan recovery: none")
	}
	return s
}

// newHTTPServer returns an HTTP server for h with bounded timeouts and
// header size, whose request contexts derive from ctx and whose internal
// errors go to log at Warn.
func newHTTPServer(ctx context.Context, h http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// shutdownHTTP shuts srv down gracefully within httpShutdownTimeout. ctx is
// usually already cancelled, so the timeout derives from it without its
// cancellation. If the graceful shutdown fails, srv is closed and the
// failure logged; serve's result does not change.
func shutdownHTTP(ctx context.Context, srv *http.Server, log *slog.Logger) {
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), httpShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		_ = srv.Close()
		log.WarnContext(ctx, "http shutdown failed", "err", err)
	}
}

// dialFunc returns the poller's DialFunc: each call opens a Modbus TCP
// connection to addr with unitID and timeout. modbus.Dial's errors and the
// client's read errors never name addr. The Conn is a readOnlyConn, which
// has no write method, so no type assertion on it reaches the client's
// WriteRegister. On error the Conn is a literal nil.
func dialFunc(addr string, unitID uint8, timeout time.Duration) poller.DialFunc {
	return func(ctx context.Context) (poller.Conn, error) {
		c, err := modbus.Dial(ctx, addr, unitID, timeout)
		if err != nil {
			return nil, err
		}
		return readOnlyConn{r: c, c: c}, nil
	}
}
