// Package cmd holds the cobra command tree for ecoflow-stream-manager. Run is
// its entry point: main calls it with the process environment and standard
// streams, and tests call it, or RunWith with hooks, with fakes, so nothing
// below main touches os.Args, os.Getenv, os.Stdout or .env directly.
package cmd

import (
	"context"
	"io"
	"log/slog"

	"github.com/gsdevme/ecoflow-stream-manager/internal/buildinfo"
	"github.com/gsdevme/ecoflow-stream-manager/internal/config"
	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
	"github.com/gsdevme/ecoflow-stream-manager/internal/publisher"
	"github.com/spf13/cobra"
)

// binaryName is the command name shown in help and usage output.
const binaryName = "ecoflow-stream-manager"

// Run builds a fresh command tree, executes it with args and returns the
// error from the selected command. getenv supplies environment lookups and
// all output goes to stdout and stderr. Usage and errors are not printed by
// cobra; the caller decides how to report a returned error.
func Run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	return RunWith(ctx, args, getenv, stdout, stderr, Hooks{})
}

// Hooks are test seams into the command tree. The zero Hooks is what Run
// uses: the mock device serves [mockdevice.Synthetic] with no options and
// serve's MQTT bridge publishes into a discarding publisher. MockWords,
// MockOptions, OnMock, MQTTPublisher and OnInbound apply to MODE=mock only;
// OnServe is called in both modes with the bound HTTP address, after the
// bind and before serving.
type Hooks struct {
	// MockWords replaces the words the mock device serves; nil means
	// [mockdevice.Synthetic], and a non-nil empty map serves nothing.
	MockWords map[uint16]uint16
	// MockOptions are passed to [mockdevice.New].
	MockOptions []mockdevice.Option
	// OnMock, when set, is called with the mock device once it is listening
	// and before anything dials it.
	OnMock func(*mockdevice.Server)
	// OnServe, when set, is called by serve with the address its HTTP
	// listener is bound to.
	OnServe func(httpAddr string)
	// MQTTPublisher, when set, receives everything serve would publish in
	// MODE=mock instead of the discarding publisher.
	MQTTPublisher publisher.Publisher
	// OnInbound, when set, is called by serve's mock-mode MQTT bridge, once
	// its service exists and only with device control on, with a deliver
	// function standing in for the broker: deliver dispatches a message on
	// the plan command topic or the plan topic to the bridge's plan
	// handlers, with its retain flag, and ignores any other topic.
	OnInbound func(deliver func(topic string, payload []byte, retained bool))
}

// RunWith is Run with test hooks. It exists for tests; main calls Run.
func RunWith(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer, hooks Hooks) error {
	root := newRootCommand(getenv, hooks)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	return root.ExecuteContext(ctx)
}

// newRootCommand returns the root command with its subcommands: capture and
// serve are given getenv and hooks, and mock-device reads neither. Run
// bare, the root prints its help; any positional argument that is not a
// subcommand is an error. --version (or -v) prints "ecoflow-stream-manager
// version <buildinfo.Version>".
func newRootCommand(getenv func(string) string, hooks Hooks) *cobra.Command {
	root := &cobra.Command{
		Use:           binaryName,
		Short:         "Tooling, status page and MQTT bridge for the EcoFlow Stream AC 5000 over local Modbus TCP, with Home Assistant discovery and optional timed control",
		Version:       buildinfo.Version,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          runRoot,
	}
	root.AddCommand(newCaptureCommand(getenv, hooks))
	root.AddCommand(newMockDeviceCommand())
	root.AddCommand(newServeCommand(getenv, hooks))
	return root
}

// runRoot is the root command's RunE: run with no subcommand, it prints the
// help text.
func runRoot(c *cobra.Command, _ []string) error {
	return c.Help()
}

// newLogger returns a logger writing to w at cfg.LogLevel, with a JSON handler
// when cfg.LogFormat is "json" and a text handler otherwise.
func newLogger(cfg *config.Config, w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.LogFormat == "json" {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}
