package cmd_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/gsdevme/ecoflow-stream-manager/internal/cmd"
)

func TestRunHelpListsRootCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	err := cmd.Run(t.Context(), []string{"--help"}, func(string) string { return "" }, &out, &errOut)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.String(), "ecoflow-stream-manager") {
		t.Errorf("help missing binary name:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "mock-device") {
		t.Errorf("help does not list mock-device:\n%s", out.String())
	}
}

func TestRunUnknownCommandErrors(t *testing.T) {
	var out, errOut bytes.Buffer
	err := cmd.Run(t.Context(), []string{"nope"}, func(string) string { return "" }, &out, &errOut)
	if err == nil {
		t.Fatal("want error for unknown command")
	}
}
