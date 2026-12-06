package stream_test

import (
	"errors"
	"math"
	"testing"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

// reg returns a synthetic register of type typ with the matching word count.
func reg(typ stream.Type) stream.Register {
	words := map[stream.Type]uint16{
		stream.U16: 1, stream.S16: 1,
		stream.U32: 2, stream.S32: 2, stream.Float32: 2,
		stream.String: 8,
	}[typ]
	return stream.Register{Name: "synthetic", Address: 1, Type: typ, Words: words}
}

// stringWords packs s into eight registers, high byte first, NUL padded.
func stringWords(t *testing.T, s string) []uint16 {
	t.Helper()
	if len(s) > 16 {
		t.Fatalf("string %q longer than 16 bytes", s)
	}
	b := make([]byte, 16)
	copy(b, s)
	words := make([]uint16, 8)
	for i := range words {
		words[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	return words
}

func mustByName(t *testing.T, name string) stream.Register {
	t.Helper()
	r, ok := stream.ByName(name)
	if !ok {
		t.Fatalf("register %q not in table", name)
	}
	return r
}

func TestDecodeIntegers(t *testing.T) {
	tests := []struct {
		name  string
		typ   stream.Type
		words []uint16
		want  int64
	}{
		{"u16 max", stream.U16, []uint16{0xFFFF}, 65535},
		{"u16 zero", stream.U16, []uint16{0x0000}, 0},
		{"s16 minus one", stream.S16, []uint16{0xFFFF}, -1},
		{"s16 min", stream.S16, []uint16{0x8000}, -32768},
		{"s16 max", stream.S16, []uint16{0x7FFF}, 32767},
		{"u32 high word first", stream.U32, []uint16{0x0627, 0x490C}, 0x0627490C},
		{"u32 max", stream.U32, []uint16{0xFFFF, 0xFFFF}, 4294967295},
		{"s32 minus two", stream.S32, []uint16{0xFFFF, 0xFFFE}, -2},
		{"s32 min", stream.S32, []uint16{0x8000, 0x0000}, math.MinInt32},
		{"s32 max", stream.S32, []uint16{0x7FFF, 0xFFFF}, math.MaxInt32},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := stream.Decode(reg(tt.typ), tt.words)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if v.Type != tt.typ || v.Int != tt.want {
				t.Errorf("Decode = %+v, want %v %d", v, tt.typ, tt.want)
			}
		})
	}
}

func TestDecodeFloat32(t *testing.T) {
	tests := []struct {
		name  string
		words []uint16
		check func(float64) bool
		want  string
	}{
		{"positive", []uint16{0x436A, 0x8000}, func(f float64) bool { return f == 234.5 }, "234.5"},
		{"negative", []uint16{0xC2C8, 0x0000}, func(f float64) bool { return f == -100.0 }, "-100"},
		{"NaN", []uint16{0x7FC0, 0x0000}, math.IsNaN, "NaN"},
		{"+Inf", []uint16{0x7F80, 0x0000}, func(f float64) bool { return math.IsInf(f, 1) }, "+Inf"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := stream.Decode(reg(stream.Float32), tt.words)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if v.Type != stream.Float32 || !tt.check(v.Float) {
				t.Errorf("Decode = %+v, want %s", v, tt.want)
			}
			if got := v.String(); got != tt.want {
				t.Errorf("String() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDecodeString(t *testing.T) {
	tests := []struct {
		name  string
		words []uint16
		want  string
	}{
		{"NUL padded", stringWords(t, "ES22ABCDEFGH\x00\x00\x00\x00"), "ES22ABCDEFGH"},
		{"space padded", stringWords(t, "ACME            "), "ACME"},
		{"spaces then NULs", stringWords(t, "ACME  \x00\x00"), "ACME"},
		{"high byte first", []uint16{0x4553, 0, 0, 0, 0, 0, 0, 0}, "ES"},
		{"all NUL", make([]uint16, 8), ""},
		{"full length", stringWords(t, "0123456789ABCDEF"), "0123456789ABCDEF"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := stream.Decode(reg(stream.String), tt.words)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if v.Type != stream.String || v.Text != tt.want {
				t.Errorf("Decode = %+v, want %q", v, tt.want)
			}
		})
	}
}

func TestDecodeWrongWordCount(t *testing.T) {
	tests := []struct {
		typ   stream.Type
		words []uint16
	}{
		{stream.U16, nil},
		{stream.U16, []uint16{1, 2}},
		{stream.S16, []uint16{}},
		{stream.S16, []uint16{1, 2}},
		{stream.U32, []uint16{1}},
		{stream.U32, []uint16{1, 2, 3}},
		{stream.S32, []uint16{1}},
		{stream.S32, []uint16{1, 2, 3}},
		{stream.Float32, []uint16{1}},
		{stream.Float32, []uint16{1, 2, 3}},
		{stream.String, make([]uint16, 7)},
		{stream.String, make([]uint16, 9)},
	}
	for _, tt := range tests {
		t.Run(tt.typ.String(), func(t *testing.T) {
			_, err := stream.Decode(reg(tt.typ), tt.words)
			if !errors.Is(err, stream.ErrWordCount) {
				t.Errorf("Decode(%v, %d words) error = %v, want ErrWordCount", tt.typ, len(tt.words), err)
			}
		})
	}
}

func TestDecodeUnknownType(t *testing.T) {
	r := stream.Register{Name: "synthetic", Type: stream.Type(0), Words: 1}
	if _, err := stream.Decode(r, []uint16{1}); err == nil {
		t.Error("Decode of an unknown type succeeded, want error")
	}
}

func TestValueStringSanitises(t *testing.T) {
	tests := []struct {
		name string
		v    stream.Value
		want string
	}{
		{"control bytes", stream.Value{Type: stream.String, Text: "AB\x01C\nD"}, "AB?C?D"},
		{"non-ASCII byte", stream.Value{Type: stream.String, Text: "A\xffB"}, "A?B"},
		{"NaN", stream.Value{Type: stream.Float32, Float: math.NaN()}, "NaN"},
		{"-Inf", stream.Value{Type: stream.Float32, Float: math.Inf(-1)}, "-Inf"},
		{"float32 shortest", stream.Value{Type: stream.Float32, Float: float64(float32(0.1))}, "0.1"},
		{"signed int", stream.Value{Type: stream.S16, Int: -32768}, "-32768"},
		{"unsigned int", stream.Value{Type: stream.U32, Int: 4294967295}, "4294967295"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.v.String(); got != tt.want {
				t.Errorf("String() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDecodedStringValueSanitises(t *testing.T) {
	v, err := stream.Decode(reg(stream.String), stringWords(t, "AB\x01C\nD"))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got := v.String(); got != "AB?C?D" {
		t.Errorf("String() = %q, want %q", got, "AB?C?D")
	}
}

func TestEncodeRoundTrips(t *testing.T) {
	tests := []struct {
		name string
		r    stream.Register
		v    stream.Value
	}{
		{"u16", mustByName(t, "system_soc"), stream.Value{Type: stream.U16, Int: 65535}},
		{"s16", mustByName(t, "battery_target_power"), stream.Value{Type: stream.S16, Int: -1500}},
		{"u32", mustByName(t, "firmware_version"), stream.Value{Type: stream.U32, Int: 0x0627490C}},
		{"s32", reg(stream.S32), stream.Value{Type: stream.S32, Int: -70000}},
		{"float32", mustByName(t, "grid_power"), stream.Value{Type: stream.Float32, Float: -234.5}},
		{"string", mustByName(t, "manufacturer"), stream.Value{Type: stream.String, Text: "ACME"}},
		{"string full length", mustByName(t, "serial_number"), stream.Value{Type: stream.String, Text: "ES22ABCDEFGHIJKL"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			words, err := stream.Encode(tt.r, tt.v)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if len(words) != int(tt.r.Words) {
				t.Fatalf("Encode gave %d words, want %d", len(words), tt.r.Words)
			}
			got, err := stream.Decode(tt.r, words)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if got != tt.v {
				t.Errorf("Decode(Encode(%+v)) = %+v", tt.v, got)
			}
		})
	}
}

func TestEncodeMatchesKnownWords(t *testing.T) {
	words, err := stream.Encode(reg(stream.Float32), stream.Value{Type: stream.Float32, Float: 234.5})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(words) != 2 || words[0] != 0x436A || words[1] != 0x8000 {
		t.Errorf("Encode(234.5) = %#04x, want [0x436a 0x8000]", words)
	}
	words, err = stream.Encode(reg(stream.String), stream.Value{Type: stream.String, Text: "ES"})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if words[0] != 0x4553 || words[1] != 0 {
		t.Errorf("Encode(\"ES\") = %#04x, want 0x4553 then NUL padding", words)
	}
}

func TestEncodeRejectsBadValues(t *testing.T) {
	tests := []struct {
		name string
		r    stream.Register
		v    stream.Value
	}{
		{"type mismatch", reg(stream.U16), stream.Value{Type: stream.S16, Int: 1}},
		{"u16 negative", reg(stream.U16), stream.Value{Type: stream.U16, Int: -1}},
		{"u16 too big", reg(stream.U16), stream.Value{Type: stream.U16, Int: 65536}},
		{"s16 too small", reg(stream.S16), stream.Value{Type: stream.S16, Int: -32769}},
		{"s16 too big", reg(stream.S16), stream.Value{Type: stream.S16, Int: 32768}},
		{"u32 negative", reg(stream.U32), stream.Value{Type: stream.U32, Int: -1}},
		{"u32 too big", reg(stream.U32), stream.Value{Type: stream.U32, Int: 1 << 32}},
		{"s32 too big", reg(stream.S32), stream.Value{Type: stream.S32, Int: math.MaxInt32 + 1}},
		{"string too long", reg(stream.String), stream.Value{Type: stream.String, Text: "0123456789ABCDEFG"}},
		{"unknown type", stream.Register{Type: stream.Type(0)}, stream.Value{Type: stream.Type(0)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if words, err := stream.Encode(tt.r, tt.v); err == nil {
				t.Errorf("Encode(%+v) = %v, want error", tt.v, words)
			}
		})
	}
}

func TestFirmwareVersion(t *testing.T) {
	if got := stream.FirmwareVersion(0x0627490C); got != "6.39.73.12" {
		t.Errorf("FirmwareVersion(0x0627490C) = %q, want %q", got, "6.39.73.12")
	}
}
