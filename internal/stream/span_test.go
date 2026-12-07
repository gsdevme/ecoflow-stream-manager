package stream_test

import (
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

func TestRegistersInTilesSpan(t *testing.T) {
	regs, err := stream.RegistersIn(stream.Span{Start: 40015, Count: 9})
	if err != nil {
		t.Fatalf("RegistersIn: %v", err)
	}
	var names []string
	for _, r := range regs {
		names = append(names, r.Name)
	}
	if want := []string{"manufacturer", "inverter_active_power"}; !slices.Equal(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
}

func TestRegistersInRejects(t *testing.T) {
	for name, s := range map[string]stream.Span{
		"splits serial":       {Start: 40004, Count: 4},
		"starts mid-register": {Start: 40005, Count: 1},
		"covers gap 40003":    {Start: 40002, Count: 2},
		"write-only":          {Start: 40608, Count: 1},
		"runs past end":       {Start: 40594, Count: 3},
		"empty":               {Start: 40002, Count: 0},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := stream.RegistersIn(s); !errors.Is(err, stream.ErrSpan) {
				t.Errorf("err = %v, want ErrSpan", err)
			}
		})
	}
}

func TestDecodeSpanBypassBlock(t *testing.T) {
	fields, err := stream.DecodeSpan(stream.Span{Start: 49217, Count: 4}, []uint16{1, 0xC30B, 0x7422, 1})
	if err != nil {
		t.Fatalf("DecodeSpan: %v", err)
	}
	if len(fields) != 3 {
		t.Fatalf("got %d fields, want 3", len(fields))
	}
	if f := fields[0]; f.Register.Name != "grid_status" || f.Value.Type != stream.U16 || f.Value.Int != 1 {
		t.Errorf("fields[0] = %s %v, want grid_status 1", f.Register.Name, f.Value)
	}
	if f := fields[1]; f.Register.Name != "bypass_ac1_power" || f.Value.Type != stream.Float32 || math.Abs(f.Value.Float-(-139.45)) > 0.01 {
		t.Errorf("fields[1] = %s %v, want bypass_ac1_power ≈ -139.45", f.Register.Name, f.Value)
	}
	if f := fields[2]; f.Register.Name != "bypass_ac1_switch" || f.Value.Type != stream.U16 || f.Value.Int != 1 {
		t.Errorf("fields[2] = %s %v, want bypass_ac1_switch 1", f.Register.Name, f.Value)
	}
}

func TestDecodeSpanWordCount(t *testing.T) {
	_, err := stream.DecodeSpan(stream.Span{Start: 40594, Count: 2}, []uint16{1, 2, 3})
	if !errors.Is(err, stream.ErrWordCount) {
		t.Errorf("err = %v, want ErrWordCount", err)
	}
}

func TestDecodeSpanBadSpan(t *testing.T) {
	_, err := stream.DecodeSpan(stream.Span{Start: 40004, Count: 4}, make([]uint16, 4))
	if !errors.Is(err, stream.ErrSpan) {
		t.Errorf("err = %v, want ErrSpan", err)
	}
}

func TestSpanString(t *testing.T) {
	if got, want := (stream.Span{Start: 40594, Count: 2}).String(), "40594x2"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}
