package stream

import (
	"bufio"
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// summarise runs WriteSummary on f and returns its output.
func summarise(t *testing.T, f *Fixture) string {
	t.Helper()
	var b strings.Builder
	if err := WriteSummary(&b, f); err != nil {
		t.Fatalf("WriteSummary: %v", err)
	}
	return b.String()
}

// lineWith returns the first line of out that contains every part, or fails
// the test.
func lineWith(t *testing.T, out string, parts ...string) string {
	t.Helper()
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		ok := true
		for _, p := range parts {
			ok = ok && strings.Contains(line, p)
		}
		if ok {
			return line
		}
	}
	t.Fatalf("no line containing %q in:\n%s", parts, out)
	return ""
}

func TestSummary(t *testing.T) {
	f := sampleFixture(t)
	nan := mustRegister(t, "grid_power")
	nanWords, err := Encode(nan, Value{Type: Float32, Float: math.NaN()})
	if err != nil {
		t.Fatal(err)
	}
	for i, rd := range f.Registers {
		switch rd.Name {
		case "grid_power":
			f.Registers[i].Words = hexWords(nanWords)
		case "manufacturer":
			f.Registers[i] = textRead(t, "manufacturer", "Eco\x1b[31m\tFl\x07\x7fw\xff")
		case "system_group_id":
			f.Registers[i].Words = f.Registers[i].Words[:1]
		}
	}
	f.Registers = append(f.Registers, Read{Name: "pv1_power", Address: AddrPV1Power, Error: "read: \x1b[2Jboom\r"})
	f.Topology.Error = "master_flag: \x00bad"
	f.Redact()

	out := summarise(t, f)
	if !strings.Contains(out, "NaN") {
		t.Errorf("summary has no NaN:\n%s", out)
	}
	for _, r := range out {
		if r != '\n' && unicode.IsControl(r) {
			t.Errorf("summary contains control character %U:\n%q", r, out)
		}
	}
	if !strings.Contains(out, "ES22XXXX") {
		t.Errorf("summary lacks the masked serial:\n%s", out)
	}
	for _, secret := range []string{"ES22ABCDEFGH", "ABCDEFGH", "P101ZZZZ9999", "ZZZZ9999"} {
		if strings.Contains(out, secret) {
			t.Errorf("summary contains unmasked %q:\n%s", secret, out)
		}
	}
	if !strings.Contains(out, "\nOpen questions") {
		t.Errorf("summary has no Open questions line:\n%s", out)
	}
	lineWith(t, out, "40521", "grid_power", "NaN W")
	lineWith(t, out, "manufacturer", "Eco?[31m?Fl??w?")
	lineWith(t, out, "48985", "pack2_serial_number", "exception 2")
	lineWith(t, out, "pv1_power", "error: read: ?[2Jboom?")
	lineWith(t, out, "44101", "system_group_id", "no words")
}

func TestSummarySynthetic(t *testing.T) {
	f := sampleFixture(t)
	f.Synthetic = true
	out := summarise(t, f)
	first, _, _ := strings.Cut(out, "\n")
	if !strings.Contains(first, "SYNTHETIC") {
		t.Errorf("first line %q lacks SYNTHETIC", first)
	}

	f.Synthetic = false
	first, _, _ = strings.Cut(summarise(t, f), "\n")
	if strings.Contains(first, "SYNTHETIC") {
		t.Errorf("first line %q says SYNTHETIC for a live fixture", first)
	}
}

func TestSummaryAnswersOpenQuestions(t *testing.T) {
	words := syntheticWords(t)
	delete(words, AddrPV1Power)
	f := mustCapture(t, &fakeReader{words: words}, CaptureOptions{
		ProbeConnection: func(context.Context) error { return nil },
	})
	f.Redact()
	out := summarise(t, f)

	lineWith(t, out, "Topology", "system devices 1", "master flag 1", "online devices 1", "online packs 1")
	lineWith(t, out, "Address as-is", "grid_power 312.5 W", "system_soc 57 %")
	lineWith(t, out, "PV registers", "pv_power 0 W", "pv1_power exception 2")
	lineWith(t, out, "Phase type", "2")
	n := len(Blocks())
	lineWith(t, out, "Block reads accepted", "of "+strconv.Itoa(n))
	lineWith(t, out, "Gap reads accepted", "0 of 3")
	lineWith(t, out, "String decoding", `manufacturer "EcoFlow"`)
	lineWith(t, out, "SunSpec answered", "none")
	lineWith(t, out, "Slowest read", "ms")
	lineWith(t, out, "Second connection", "accepted")
	lineWith(t, out, "40004", "serial_number", "ES22XXXXXXXXXXXX")
}

func TestSummaryOmitsSecondConnectionWhenNotProbed(t *testing.T) {
	f := mustCapture(t, &fakeReader{words: syntheticWords(t)}, CaptureOptions{})
	if out := summarise(t, f); strings.Contains(out, "Second connection") {
		t.Errorf("summary mentions a second connection that was not probed:\n%s", out)
	}
}

func TestSummaryNilFixture(t *testing.T) {
	var b strings.Builder
	if err := WriteSummary(&b, nil); err == nil {
		t.Error("WriteSummary(nil) succeeded")
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestSummaryWriteError(t *testing.T) {
	if err := WriteSummary(failWriter{}, sampleFixture(t)); err == nil {
		t.Error("WriteSummary to a failing writer succeeded")
	}
}
