// Package e2e_test drives the same entry point that main calls, end to end,
// with no hardware, no network beyond loopback and no .env.
package e2e_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/gsdevme/ecoflow-stream-manager/internal/cmd"
)

func TestHelpListsRootCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	err := cmd.Run(t.Context(), []string{"--help"}, func(string) string { return "" }, &out, &errOut)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.String(), "ecoflow-stream-manager") {
		t.Errorf("help missing binary name:\n%s", out.String())
	}
}

func TestHelpListsCapture(t *testing.T) {
	var out, errOut bytes.Buffer
	err := cmd.Run(t.Context(), []string{"--help"}, func(string) string { return "" }, &out, &errOut)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.String(), "capture") {
		t.Errorf("help does not list capture:\n%s", out.String())
	}
}

func TestHelpListsServe(t *testing.T) {
	var out, errOut bytes.Buffer
	err := cmd.Run(t.Context(), []string{"--help"}, func(string) string { return "" }, &out, &errOut)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.String(), "serve") {
		t.Errorf("help does not list serve:\n%s", out.String())
	}
}

func TestHelpListsMockDevice(t *testing.T) {
	var out, errOut bytes.Buffer
	err := cmd.Run(t.Context(), []string{"--help"}, func(string) string { return "" }, &out, &errOut)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.String(), "mock-device") {
		t.Errorf("help does not list mock-device:\n%s", out.String())
	}
}
