// Package cmd holds the cobra command tree for ecoflow-stream-manager. Run is
// its only entry point: main calls it with the process environment and
// standard streams, and tests call it with fakes, so nothing below main
// touches os.Args, os.Getenv, os.Stdout or .env directly.
package cmd

import (
	"context"
	"io"
	"log/slog"

	"github.com/gsdevme/ecoflow-stream-manager/internal/config"
	"github.com/spf13/cobra"
)

// binaryName is the command name shown in help and usage output.
const binaryName = "ecoflow-stream-manager"

// Run builds a fresh command tree, executes it with args and returns the
// error from the selected command. getenv supplies environment lookups and
// all output goes to stdout and stderr. Usage and errors are not printed by
// cobra; the caller decides how to report a returned error.
func Run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	root := newRootCommand(getenv)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	return root.ExecuteContext(ctx)
}

// newRootCommand returns the root command. getenv is threaded through to
// subcommands as they are added. Run bare, the root prints its help; any
// positional argument that is not a subcommand is an error.
func newRootCommand(_ func(string) string) *cobra.Command {
	return &cobra.Command{
		Use:           binaryName,
		Short:         "Read-only tooling for the EcoFlow Stream AC 5000 over local Modbus TCP (MQTT bridge planned)",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(c *cobra.Command, _ []string) error {
			return c.Help()
		},
	}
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
