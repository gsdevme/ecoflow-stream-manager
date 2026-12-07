package stream_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

func TestPollPlanGolden(t *testing.T) {
	type triple struct {
		start, count uint16
		tier         stream.Tier
	}
	I, F, S := stream.TierIdentity, stream.TierFast, stream.TierSlow
	want := []triple{
		{40002, 1, I}, {40004, 10, I}, {40015, 9, F}, {40514, 2, S}, {40518, 10, F},
		{40536, 1, S}, {40540, 2, S}, {40546, 4, S}, {40552, 2, S}, {40594, 2, F},
		{42049, 11, S}, {42081, 4, S}, {42161, 2, S}, {42177, 2, S}, {42225, 2, S},
		{42241, 2, S}, {42257, 2, S}, {44097, 6, S}, {44609, 2, S}, {44865, 6, F},
		{45121, 2, S}, {45633, 21, S}, {48209, 11, S}, {48453, 8, F}, {48705, 8, S},
		{48961, 3, S}, {48977, 24, S}, {49217, 4, F},
	}
	plan, err := stream.PollPlan()
	if err != nil {
		t.Fatalf("PollPlan: %v", err)
	}
	if len(plan) != len(want) {
		t.Fatalf("len(plan) = %d, want %d", len(plan), len(want))
	}
	for i, b := range plan {
		got := triple{b.Span.Start, b.Span.Count, b.Tier}
		if got != want[i] {
			t.Errorf("plan[%d] = %v %v, want %v", i, b.Span, b.Tier, want[i])
		}
	}
}

func TestPollPlanInvariants(t *testing.T) {
	plan, err := stream.PollPlan()
	if err != nil {
		t.Fatalf("PollPlan: %v", err)
	}

	var spans []stream.Span
	for _, b := range plan {
		spans = append(spans, b.Span)
	}
	if blocks := stream.Blocks(); !reflect.DeepEqual(spans, blocks) {
		t.Errorf("spans = %v, want Blocks() %v", spans, blocks)
	}

	seen := make(map[string]int)
	for _, b := range plan {
		regs, err := stream.RegistersIn(b.Span)
		if err != nil {
			t.Fatalf("RegistersIn(%v): %v", b.Span, err)
		}
		if !reflect.DeepEqual(b.Registers, regs) {
			t.Errorf("%v: Registers differ from RegistersIn", b.Span)
		}
		for _, r := range b.Registers {
			seen[r.Name]++
		}
		if end := int(b.Span.Start) + int(b.Span.Count); int(b.Span.Start) <= 40608 && 40608 < end {
			t.Errorf("%v covers the heartbeat 40608", b.Span)
		}
	}
	var readable int
	for r := range stream.All() {
		if r.Access == stream.WriteOnly {
			if seen[r.Name] != 0 {
				t.Errorf("write-only %s is in the plan", r.Name)
			}
			continue
		}
		readable++
		if seen[r.Name] != 1 {
			t.Errorf("%s appears %d times, want 1", r.Name, seen[r.Name])
		}
	}
	if readable != 93 || len(seen) != 93 {
		t.Errorf("readable = %d, planned = %d, want 93", readable, len(seen))
	}

	words := make(map[stream.Tier]int)
	for _, b := range plan {
		words[b.Tier] += int(b.Span.Count)
	}
	want := map[stream.Tier]int{stream.TierIdentity: 11, stream.TierFast: 39, stream.TierSlow: 113}
	if !reflect.DeepEqual(words, want) {
		t.Errorf("words per tier = %v, want %v", words, want)
	}
}

func TestTierString(t *testing.T) {
	got := []string{
		stream.TierIdentity.String(),
		stream.TierFast.String(),
		stream.TierSlow.String(),
		stream.Tier(9).String(),
	}
	if want := []string{"identity", "fast", "slow", "tier(9)"}; !slices.Equal(got, want) {
		t.Errorf("String() = %v, want %v", got, want)
	}
}
