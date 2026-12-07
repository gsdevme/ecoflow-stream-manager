package stream

import "fmt"

// Tier is how often a poll block is read: once per connection, on the fast
// interval, or on the slow interval.
type Tier uint8

const (
	// TierIdentity blocks are read once per connection.
	TierIdentity Tier = iota + 1
	// TierFast blocks are read every fast interval.
	TierFast
	// TierSlow blocks are read every slow interval.
	TierSlow
)

// String returns "identity", "fast" or "slow", or "tier(N)" for any other
// value.
func (t Tier) String() string {
	switch t {
	case TierIdentity:
		return "identity"
	case TierFast:
		return "fast"
	case TierSlow:
		return "slow"
	}
	return fmt.Sprintf("tier(%d)", uint8(t))
}

// PollBlock is one block of the poll plan: the span read in one request, its
// tier and the registers it covers, in address order.
type PollBlock struct {
	// Span is the range read in one request.
	Span Span
	// Tier is how often the block is read.
	Tier Tier
	// Registers are the registers the span covers, as [RegistersIn] gives.
	Registers []Register
}

// identityNames are the registers that cannot change while a connection
// stays up, so a block made only of them is read once per connection.
var identityNames = map[string]bool{
	"phase_type":       true,
	"serial_number":    true,
	"firmware_version": true,
}

// PollPlan returns every block of [Blocks], in address order, with its
// registers and tier. A block is fast if it holds any GroupLive register;
// identity if every register in it is phase_type, serial_number or
// firmware_version; slow otherwise.
//
// The tier is not the register's Group: utc_time sits in the identity group
// but is a clock, so it is slow, and the topology block at 44097 is slow too
// so that changes in device counts and the master flag are seen without a
// reconnect. Because Blocks merges contiguous registers across groups, three
// fast blocks carry one non-live register each (manufacturer, time_zone and
// bypass_ac1_switch), which costs nothing extra on the wire.
//
// An error wraps [ErrSpan] and means the table and Blocks disagree.
func PollPlan() ([]PollBlock, error) {
	spans := Blocks()
	plan := make([]PollBlock, 0, len(spans))
	for _, s := range spans {
		regs, err := RegistersIn(s)
		if err != nil {
			return nil, fmt.Errorf("stream: poll plan: %w", err)
		}
		plan = append(plan, PollBlock{Span: s, Tier: tierOf(regs), Registers: regs})
	}
	return plan, nil
}

// tierOf returns the tier of a block holding regs, by the rule in [PollPlan].
func tierOf(regs []Register) Tier {
	identity := true
	for _, r := range regs {
		if r.Group == GroupLive {
			return TierFast
		}
		identity = identity && identityNames[r.Name]
	}
	if identity {
		return TierIdentity
	}
	return TierSlow
}
