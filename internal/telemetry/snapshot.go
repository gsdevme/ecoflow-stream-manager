package telemetry

import (
	"fmt"
	"slices"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

const (
	// StaleFactor is how many tier intervals a value may age before it is
	// stale; readiness applies the same factor to the fast tier.
	StaleFactor = 3
	// SlowReadThreshold is the duration from which a successful read counts
	// as slow.
	SlowReadThreshold = time.Second
	// MaxOddities caps the recent oddities kept by an [OddityLog].
	MaxOddities = 32
)

// LinkState is the state of the poller's connection to the device.
type LinkState uint8

const (
	// LinkConnecting is dialling, or not yet started.
	LinkConnecting LinkState = iota + 1
	// LinkConnected holds an open connection.
	LinkConnected
	// LinkBackoff waits before the next dial.
	LinkBackoff
)

// String returns "connecting", "connected" or "backoff", and
// "link_state(N)" for any other value.
func (s LinkState) String() string {
	switch s {
	case LinkConnecting:
		return "connecting"
	case LinkConnected:
		return "connected"
	case LinkBackoff:
		return "backoff"
	}
	return fmt.Sprintf("link_state(%d)", uint8(s))
}

// SlowRead is one read and how long it took.
type SlowRead struct {
	Span     stream.Span
	Duration time.Duration
	At       time.Time
}

// Link is the connection state and its counters since process start.
type Link struct {
	State LinkState
	// Since is when State was entered.
	Since time.Time
	// NextRetry is the next dial time, set only in LinkBackoff.
	NextRetry time.Time
	// Connections counts successful dials; see [Link.Reconnects].
	Connections  int
	DialFailures int
	// Reads counts successful reads.
	Reads           int
	Exceptions      int
	Timeouts        int
	TransportErrors int
	SlowReads       int
	// Slowest is the slowest successful read.
	Slowest     SlowRead
	LastError   string
	LastErrorAt time.Time
}

// Reconnects returns the successful dials after the first: Connections − 1,
// and 0 before any connection.
func (l Link) Reconnects() int {
	return max(l.Connections-1, 0)
}

// TierStatus is the pass history of one tier. A pass is complete when every
// block in it was attempted without losing the connection, and partial only
// when a lost connection abandoned it; a Modbus exception adds to
// Exceptions but leaves the pass complete.
type TierStatus struct {
	Tier stream.Tier
	// Interval is the tier's poll interval; 0 for identity.
	Interval     time.Duration
	LastComplete time.Time
	LastDuration time.Duration
	Passes       int
	Partial      int
	Exceptions   int
	Overruns     int
}

// MinuteBucket counts the slow successful reads (at least
// [SlowReadThreshold]) and the failures (timeouts, transport and protocol
// errors) whose request started in one UTC minute past the hour. Modbus
// exceptions and dial failures are never bucketed.
type MinuteBucket struct {
	Slow     int
	Failures int
}

// The reconcile states of [Control.State].
const (
	// ControlOff is control disabled, or a connection that cannot write.
	ControlOff = "off"
	// ControlIdle is no hold wanted with the control point read back as 0,
	// or nothing owed.
	ControlIdle = "idle"
	// ControlHolding is a hold wanted: taking, holding, repairing or
	// retrying.
	ControlHolding = "holding"
	// ControlReleasing is a release owed: the control point not yet read
	// back as 0, including at start-up.
	ControlReleasing = "releasing"
	// ControlFault is the current window after three consecutive failed
	// writes.
	ControlFault = "fault"
)

// Control is the poller's reconcile status. The zero Control means control
// is off; it is not part of the typed core.
type Control struct {
	// Enabled is true when the poller has a controller.
	Enabled bool
	// State is one of the Control* states, Reason a short explanation where
	// the state needs one ("" otherwise), and Since when State was entered.
	State, Reason string
	Since         time.Time

	// PointRead and TargetRead are the control point and battery target the
	// last control read returned, and ReadAt when; zero ReadAt means never
	// read.
	PointRead, TargetRead int64
	ReadAt                time.Time

	// WantHold, WantTargetW and Until are what the plan wanted at the last
	// decision: whether to hold, the battery target in watts and the active
	// window's end.
	WantHold    bool
	WantTargetW int64
	Until       time.Time

	// LastHeartbeat is when the last heartbeat was acknowledged, and
	// Heartbeats how many have been since process start.
	LastHeartbeat time.Time
	Heartbeats    int

	// Writes counts every write sent, WriteFailures those that failed, and
	// Streak the consecutive failures; LastError and LastErrorAt describe the
	// last failure.
	Writes, WriteFailures int
	Streak                int
	LastError             string
	LastErrorAt           time.Time

	// LastReleaseReason and LastReleaseAt describe the last acknowledged
	// release; the reason is "" until the first release.
	LastReleaseReason ReleaseReason
	LastReleaseAt     time.Time
}

// ReleaseReason is why the poller wrote the control point to 0.
type ReleaseReason string

// The release reasons, in the order [ReleaseReasons] gives them.
const (
	// ReleaseWindowEnded is the active window ending with no window holding.
	ReleaseWindowEnded ReleaseReason = "window_ended"
	// ReleasePlanChanged is a new plan or a cancel leaving no window holding.
	ReleasePlanChanged ReleaseReason = "plan_changed"
	// ReleaseStartUp is the first cycle of the process finding a non-zero
	// control point.
	ReleaseStartUp ReleaseReason = "start_up"
	// ReleaseStaleOverride is the first cycle after a reconnect finding
	// registers that do not match what the plan wants now.
	ReleaseStaleOverride ReleaseReason = "stale_override"
	// ReleaseFault is the third consecutive failed write.
	ReleaseFault ReleaseReason = "fault"
	// ReleaseTargetNotHeld is the device changing the target past the
	// rewrite cap.
	ReleaseTargetNotHeld ReleaseReason = "target_not_held"
	// ReleaseShutdown is the context ending.
	ReleaseShutdown ReleaseReason = "shutdown"
)

// ReleaseReasons returns every release reason in a fixed order, as a new
// slice on each call. It is the one list of the reasons.
func ReleaseReasons() []ReleaseReason {
	return []ReleaseReason{
		ReleaseWindowEnded, ReleasePlanChanged, ReleaseStartUp, ReleaseStaleOverride,
		ReleaseFault, ReleaseTargetNotHeld, ReleaseShutdown,
	}
}

// Snapshot is everything the poller knows at one moment. It is immutable once
// published: consumers may read it from any goroutine and must not modify
// it.
type Snapshot struct {
	At time.Time
	// Rows is the raw table, in address order.
	Rows []Raw
	// Reading is the typed core built from Rows.
	Reading Reading
	// Tiers is always three: identity, fast, slow.
	Tiers []TierStatus
	// IdentityRead is true once every identity block has read successfully
	// at least once since process start; a reconnect does not reset it.
	IdentityRead bool
	// DeviceID is the first 12 hex characters of sha256 of the serial
	// number, "" until it has been read or when it reads empty. It is the
	// only form of the serial a snapshot carries besides the masked raw row.
	DeviceID string
	Link     Link
	// Control is the poller's reconcile status; zero when control is off.
	// It is not part of the typed core.
	Control Control
	// Minutes is indexed by the UTC minute past the hour of the request
	// start.
	Minutes  [60]MinuteBucket
	Oddities []Oddity
}

// Tier returns the status of tier t, or the zero TierStatus when s has none.
func (s *Snapshot) Tier(t stream.Tier) TierStatus {
	for _, ts := range s.Tiers {
		if ts.Tier == t {
			return ts
		}
	}
	return TierStatus{}
}

// Ready reports whether s is fit to serve at now, with the reason: identity
// must have been read and the fast tier must have completed a pass no more
// than [StaleFactor] fast intervals ago. Link state, the slow tier and
// Modbus exceptions do not count.
func (s *Snapshot) Ready(now time.Time) (bool, string) {
	if !s.IdentityRead {
		return false, "identity not read"
	}
	fast := s.Tier(stream.TierFast)
	if fast.LastComplete.IsZero() {
		return false, "fast tier never completed"
	}
	if age := now.Sub(fast.LastComplete); age > StaleFactor*fast.Interval {
		return false, "fast tier stale " + age.Truncate(time.Second).String()
	}
	return true, "ready"
}

// Readiness returns [Snapshot.Ready] at now as one line of text: "ready",
// or "not ready: " and the reason. /readyz and the status page both report
// it.
func (s *Snapshot) Readiness(now time.Time) (bool, string) {
	ok, reason := s.Ready(now)
	if !ok {
		return false, "not ready: " + reason
	}
	return true, reason
}

// SourceRows returns the rows of s, in address order, of the registers that
// the typed field field points at is built from (see [SourcesOf]); field
// must point into s.Reading, such as &s.Reading.Battery.SOC. Rows absent
// from s are left out, and any other pointer gives none.
func (s *Snapshot) SourceRows(field any) []Raw {
	names := SourcesOf(&s.Reading, field)
	var out []Raw
	for _, r := range s.Rows {
		if slices.Contains(names, r.Register.Name) {
			out = append(out, r)
		}
	}
	return out
}

// Stale reports whether r's value is older than [StaleFactor] intervals of
// its tier at now. A never-read value and an identity value (interval 0)
// are never stale.
func (s *Snapshot) Stale(r Raw, now time.Time) bool {
	interval := s.Tier(r.Tier).Interval
	if r.ReadAt.IsZero() || interval == 0 {
		return false
	}
	return now.Sub(r.ReadAt) > StaleFactor*interval
}
