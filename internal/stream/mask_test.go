package stream_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

func TestMaskedSerial(t *testing.T) {
	reg := mustByName(t, "serial_number")
	got := stream.Masked(reg, stream.Value{Type: stream.String, Text: "ES22SYNTH0000001"})
	want := stream.Value{Type: stream.String, Text: "ES22XXXXXXXXXXXX"}
	if got != want {
		t.Errorf("Masked = %+v, want %+v", got, want)
	}
}

func TestMaskedShortSerial(t *testing.T) {
	reg := mustByName(t, "serial_number")
	for in, want := range map[string]string{
		"":           "",
		"ES2":        "ES2",
		"ES22":       "ES22",
		"ES22\x07ab": "ES22XXX",
	} {
		got := stream.Masked(reg, stream.Value{Type: stream.String, Text: in})
		if got.Text != want || got.Type != stream.String {
			t.Errorf("Masked(%q) = %+v, want text %q", in, got, want)
		}
	}
}

func TestMaskedGroupIDIsZeroOfType(t *testing.T) {
	reg := mustByName(t, "system_group_id")
	got := stream.Masked(reg, stream.Value{Type: stream.U32, Int: 123456})
	if want := (stream.Value{Type: stream.U32}); got != want {
		t.Fatalf("Masked = %+v, want %+v", got, want)
	}
	words, err := stream.Encode(reg, got)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if want := []uint16{0, 0}; !slices.Equal(words, want) {
		t.Errorf("words = %v, want %v", words, want)
	}
}

func TestMaskedLeavesNonSensitive(t *testing.T) {
	reg := mustByName(t, "manufacturer")
	v := stream.Value{Type: stream.String, Text: "EcoFlow"}
	if got := stream.Masked(reg, v); got != v {
		t.Errorf("Masked = %+v, want %+v unchanged", got, v)
	}
}

// sampleValue returns an identifying value of reg's type: a full-length
// serial for strings, 0xDEADBEEF clipped to the type for integers.
func sampleValue(t *testing.T, reg stream.Register) stream.Value {
	t.Helper()
	var n uint32 = 0xDEADBEEF
	v := stream.Value{Type: reg.Type}
	switch reg.Type {
	case stream.String:
		v.Text = "ES22SYNTH0000001"
	case stream.U16:
		v.Int = int64(uint16(n))
	case stream.S16:
		v.Int = int64(int16(uint16(n)))
	case stream.U32:
		v.Int = int64(n)
	case stream.S32:
		v.Int = int64(int32(n))
	case stream.Float32:
		v.Float = 1234.5
	default:
		t.Fatalf("%s: no sample for type %v", reg.Name, reg.Type)
	}
	return v
}

func TestMaskedMatchesRedact(t *testing.T) {
	var checked int
	for reg := range stream.All() {
		if !reg.Sensitive {
			continue
		}
		checked++
		t.Run(reg.Name, func(t *testing.T) {
			words, err := stream.Encode(reg, sampleValue(t, reg))
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			hex := make([]string, len(words))
			for i, w := range words {
				hex[i] = fmt.Sprintf("0x%04X", w)
			}
			f := &stream.Fixture{Registers: []stream.Read{{Name: reg.Name, Address: reg.Address, Words: hex}}}
			f.Redact()
			redacted, ok := f.Registers[0].Raw()
			if !ok {
				t.Fatalf("redacted read has no words: %+v", f.Registers[0])
			}

			v, err := stream.Decode(reg, words)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			masked, err := stream.Encode(reg, stream.Masked(reg, v))
			if err != nil {
				t.Fatalf("Encode masked: %v", err)
			}
			if !slices.Equal(redacted, masked) {
				t.Errorf("Redact words = %04X, Masked words = %04X", redacted, masked)
			}
		})
	}
	if checked == 0 {
		t.Fatal("no sensitive registers in All()")
	}
}
