package homeassistant

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// BuildState returns the state document for snap at now on
// [Config.StateTopic]: one JSON object holding every entity key, in sorted
// key order, so two builds of one snapshot are byte-equal.
//
// A reading value is null when its field is nil (never read, or a float that
// was NaN or ±Inf) or when any of its source rows is stale at now; it is
// never replaced by a zero. Floats are the shortest float32 form, as the
// status page shows them, and powers keep the device's sign. Times are
// RFC 3339 in UTC. Fault and error codes are "none" or the codes joined with
// ", ", and null while their count has never been read and no code is set. snap must be
// non-nil.
func (c Config) BuildState(snap *telemetry.Snapshot, now time.Time) (Message, error) {
	doc := make(map[string]any, len(entities))
	for _, e := range entities {
		doc[e.Key] = value(e, snap, now)
	}
	payload, err := json.Marshal(doc)
	if err != nil {
		return Message{}, fmt.Errorf("homeassistant: state: %w", err)
	}
	return Message{Topic: c.StateTopic(), Payload: payload}, nil
}

// value returns e's state-document value for snap at now; nil is null.
func value(e Entity, snap *telemetry.Snapshot, now time.Time) any {
	if e.bridge != nil {
		return e.bridge(snap, now)
	}
	field := e.field(&snap.Reading)
	rows := snap.SourceRows(field)
	if e.count != nil {
		rows = append(rows, snap.SourceRows(e.count(&snap.Reading))...)
	}
	if slices.ContainsFunc(rows, func(r telemetry.Raw) bool { return snap.Stale(r, now) }) {
		return nil
	}
	switch p := field.(type) {
	case **int64:
		if *p != nil {
			return **p
		}
	case **float64:
		if *p != nil {
			return json.Number(strconv.FormatFloat(**p, 'f', -1, 32))
		}
	case **bool:
		if *p != nil {
			return **p
		}
	case **string:
		if *p != nil {
			return **p
		}
	case **time.Time:
		if *p != nil {
			return (*p).UTC().Format(time.RFC3339)
		}
	case *[]int64:
		return codeList(*e.count(&snap.Reading), *p)
	}
	return nil
}

// codeList formats fault or error codes as the status page does: nil while
// the count has never been read and no code is set, "none" when no code is
// set, otherwise the codes joined with ", ".
func codeList(count *int64, list []int64) any {
	if count == nil && len(list) == 0 {
		return nil
	}
	if len(list) == 0 {
		return "none"
	}
	s := make([]string, len(list))
	for i, c := range list {
		s[i] = strconv.FormatInt(c, 10)
	}
	return strings.Join(s, ", ")
}

// DeviceAvailable reports whether the readings in snap are current at now,
// by [telemetry.Snapshot.Ready]: the rule /readyz uses. snap must be
// non-nil.
func DeviceAvailable(snap *telemetry.Snapshot, now time.Time) bool {
	ok, _ := snap.Ready(now)
	return ok
}

// Availability returns the bridge availability message: [Online] or
// [Offline] on [Config.AvailabilityTopic].
func (c Config) Availability(online bool) Message {
	return Message{Topic: c.AvailabilityTopic(), Payload: availability(online)}
}

// DeviceAvailability returns the device availability message: [Online] or
// [Offline] on [Config.DeviceAvailabilityTopic].
func (c Config) DeviceAvailability(online bool) Message {
	return Message{Topic: c.DeviceAvailabilityTopic(), Payload: availability(online)}
}

// availability returns the plain-text payload [Online] or [Offline].
func availability(online bool) []byte {
	if online {
		return []byte(Online)
	}
	return []byte(Offline)
}

// Firmware returns the typed firmware version of snap, or "" while it has
// not been read. snap must be non-nil.
func Firmware(snap *telemetry.Snapshot) string {
	if v := snap.Reading.Identity.FirmwareVersion; v != nil {
		return *v
	}
	return ""
}
