package telemetry

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

// OddityKind names the rule an odd value broke.
type OddityKind string

const (
	// OddNotFinite is a Float32 register that decoded to NaN or ±Inf.
	OddNotFinite OddityKind = "not_finite"
	// OddSOCRange is system_soc or pack1_soc outside 0–100.
	OddSOCRange OddityKind = "soc_out_of_range"
	// OddGridStatus is grid_status other than 0 or 1.
	OddGridStatus OddityKind = "grid_status_unknown"
	// OddFrequencyRange is inverter_frequency outside 45–65 Hz; the bounds
	// themselves are fine.
	OddFrequencyRange OddityKind = "frequency_out_of_range"
	// OddEnergyDecrease is an energy_* counter lower than the previous value
	// the log saw for it.
	OddEnergyDecrease OddityKind = "energy_decreased"
)

// Oddity is one (register, kind) pair seen at least once, with its latest
// value formatted by [stream.Value.String].
type Oddity struct {
	Register  string
	Kind      OddityKind
	Value     string
	FirstSeen time.Time
	LastSeen  time.Time
	Count     int
}

// OddityLog checks decoded, unmasked fields for odd values and keeps the
// most recent oddities, at most [MaxOddities]. It remembers the last finite
// value of every energy counter for the life of the log, so a decrease is
// caught across reconnects. It is not safe for concurrent use.
type OddityLog struct {
	entries []Oddity
	last    map[string]float64
}

// NewOddityLog returns an empty log.
func NewOddityLog() *OddityLog {
	return &OddityLog{last: make(map[string]float64)}
}

// Check records the oddities among fields, read at at, and returns those
// whose (register, kind) the log did not already hold. A new pair arriving
// at the cap evicts the entry with the oldest LastSeen.
func (l *OddityLog) Check(fields []stream.Field, at time.Time) []Oddity {
	var first []Oddity
	for _, f := range fields {
		for _, kind := range l.kinds(f) {
			if o, isNew := l.record(f.Register.Name, kind, f.Value.String(), at); isNew {
				first = append(first, o)
			}
		}
	}
	return first
}

// kinds returns the rules f breaks and, for an energy counter with a finite
// value, remembers that value for the next comparison.
func (l *OddityLog) kinds(f stream.Field) []OddityKind {
	var ks []OddityKind
	name, v := f.Register.Name, f.Value
	finite := !math.IsNaN(v.Float) && !math.IsInf(v.Float, 0)
	if f.Register.Type == stream.Float32 && !finite {
		ks = append(ks, OddNotFinite)
	}
	switch {
	case name == "system_soc" || name == "pack1_soc":
		if v.Int < 0 || v.Int > 100 {
			ks = append(ks, OddSOCRange)
		}
	case name == "grid_status":
		if v.Int != 0 && v.Int != 1 {
			ks = append(ks, OddGridStatus)
		}
	case name == "inverter_frequency":
		if finite && (v.Float < 45 || v.Float > 65) {
			ks = append(ks, OddFrequencyRange)
		}
	case strings.HasPrefix(name, "energy_") && finite:
		if prev, ok := l.last[name]; ok && v.Float < prev {
			ks = append(ks, OddEnergyDecrease)
		}
		l.last[name] = v.Float
	}
	return ks
}

// record updates or adds the entry for (register, kind) and reports whether
// it is new.
func (l *OddityLog) record(register string, kind OddityKind, value string, at time.Time) (Oddity, bool) {
	i := slices.IndexFunc(l.entries, func(o Oddity) bool {
		return o.Register == register && o.Kind == kind
	})
	if i >= 0 {
		o := &l.entries[i]
		o.Value, o.LastSeen = value, at
		o.Count++
		return *o, false
	}
	if len(l.entries) >= MaxOddities {
		oldest := 0
		for j, o := range l.entries {
			if o.LastSeen.Before(l.entries[oldest].LastSeen) {
				oldest = j
			}
		}
		l.entries = slices.Delete(l.entries, oldest, oldest+1)
	}
	o := Oddity{Register: register, Kind: kind, Value: value, FirstSeen: at, LastSeen: at, Count: 1}
	l.entries = append(l.entries, o)
	return o, true
}

// Recent returns a copy of the kept oddities, oldest FirstSeen first.
func (l *OddityLog) Recent() []Oddity {
	out := slices.Clone(l.entries)
	slices.SortStableFunc(out, func(a, b Oddity) int { return a.FirstSeen.Compare(b.FirstSeen) })
	return out
}
