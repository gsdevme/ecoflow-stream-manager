// The mock-device subcommand serves the behavioural simulator on its own, so
// other local tools can be tried against it. It reads no configuration: it
// ignores MODE and every environment variable, logs text to stderr and
// listens on a loopback address only.

package cmd

import (
	"fmt"
	"log/slog"

	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
	"github.com/spf13/cobra"
)

// defaultMockListen is the address mock-device listens on without --listen.
const defaultMockListen = "127.0.0.1:5020"

// newMockDeviceCommand returns the mock-device command. It serves
// [mockdevice.Synthetic] on --listen, a loopback address, with
// --exclusive turning on [mockdevice.WithExclusiveClient], until its context
// is cancelled. A start failure is returned as "mock-device: <cause>".
func newMockDeviceCommand() *cobra.Command {
	var (
		listen    string
		exclusive bool
	)
	c := &cobra.Command{
		Use:   "mock-device",
		Short: "Serve the simulated device over Modbus TCP on loopback until interrupted",
		Long: `Serve the synthetic installation through the behavioural simulator over
Modbus TCP on a loopback address until interrupted, so other local tools can
be tried against it. It logs text to stderr, ignores MODE and every
environment variable, and refuses any listen address that is not localhost
or a literal loopback IP. Pointing serve at it needs MODE=live, which only
the owner runs.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return runMockDevice(c, listen, exclusive)
		},
	}
	c.Flags().StringVar(&listen, "listen", defaultMockListen, "loopback host:port to listen on")
	c.Flags().BoolVar(&exclusive, "exclusive", false, "answer only the newest open connection, as the device does under contention")
	return c
}

// runMockDevice is mock-device's RunE: it starts the simulator on listen,
// logs the address, waits for the command's context to end and closes it.
func runMockDevice(c *cobra.Command, listen string, exclusive bool) error {
	log := slog.New(slog.NewTextHandler(c.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
	var opts []mockdevice.Option
	if exclusive {
		opts = append(opts, mockdevice.WithExclusiveClient())
	}
	srv := mockdevice.New(mockdevice.Synthetic(), opts...)
	addr, err := srv.StartAt(listen)
	if err != nil {
		return fmt.Errorf("mock-device: %w", err)
	}
	log.Info("mock-device listening", "addr", addr)
	<-c.Context().Done()
	_ = srv.Close()
	log.Info("mock-device stopped")
	return nil
}
