// Command ecoflow-stream-manager is the process entry point. It loads .env if
// present, wires signals to a context and hands off to internal/cmd.Run; all
// behaviour lives below it.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"syscall"

	"github.com/gsdevme/ecoflow-stream-manager/internal/cmd"
	"github.com/joho/godotenv"
)

func main() {
	if err := loadEnv(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := cmd.Run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// loadEnv loads .env into the process environment. A missing file is not an
// error. A filesystem error is returned as is, since it holds only the path.
// Any other error is a parse error, and godotenv quotes the file's contents
// in those, so it is replaced with a fixed message that withholds them.
func loadEnv() error {
	err := godotenv.Load()
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if _, ok := errors.AsType[*fs.PathError](err); ok {
		return err
	}
	return errors.New(".env: parse failed (contents withheld)")
}
