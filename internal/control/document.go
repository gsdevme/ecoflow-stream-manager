// The plan state document the daemon publishes, retained, on <base>/plan.
// It is encoded from typed structs with encoding/json, so the field order is
// fixed and two builds of the same view are byte-equal.

package control

import (
	"encoding/json"
	"time"
)

// Runtime is the reconcile state as the document shows it; a zero Since
// encodes null, and a zero LastReleaseAt encodes the two last_release fields
// as null.
type Runtime struct {
	State             string
	Since             time.Time
	LastReleaseReason string
	LastReleaseAt     time.Time
}

type document struct {
	Revision   uint64        `json:"revision"`
	AcceptedAt *string       `json:"accepted_at"`
	Source     Source        `json:"source"`
	Windows    []docWindow   `json:"windows"`
	Active     *docWindow    `json:"active"`
	Rejected   *docRejection `json:"rejected"`
	Control    docControl    `json:"control"`
}

type docWindow struct {
	Mode  Mode   `json:"mode"`
	Power int    `json:"power"`
	From  string `json:"from"`
	Until string `json:"until"`
}

type docRejection struct {
	At     string `json:"at"`
	Reason string `json:"reason"`
}

type docControl struct {
	State             string  `json:"state"`
	Since             *string `json:"since"`
	LastReleaseReason *string `json:"last_release_reason"`
	LastReleaseAt     *string `json:"last_release_at"`
}

// Document returns the plan state document for a view and the reconcile
// runtime: revision, accepted_at, source, the view's windows (those not yet
// ended), active, rejected and control, in that order.
func Document(v View, r Runtime) ([]byte, error) {
	d := document{
		Revision:   v.Plan.Revision,
		AcceptedAt: timeField(v.Plan.AcceptedAt),
		Source:     v.Plan.Source,
		Windows:    make([]docWindow, 0, len(v.Windows)),
		Control:    docControl{State: r.State, Since: timeField(r.Since)},
	}
	for _, w := range v.Windows {
		d.Windows = append(d.Windows, windowField(w))
	}
	if v.Active != nil {
		a := windowField(*v.Active)
		d.Active = &a
	}
	if v.Rejected != nil {
		d.Rejected = &docRejection{At: formatTime(v.Rejected.At), Reason: v.Rejected.Reason}
	}
	if !r.LastReleaseAt.IsZero() {
		reason := r.LastReleaseReason
		d.Control.LastReleaseReason = &reason
		d.Control.LastReleaseAt = timeField(r.LastReleaseAt)
	}
	return json.Marshal(d)
}

func windowField(w Window) docWindow {
	return docWindow{Mode: w.Mode, Power: w.PowerW, From: formatTime(w.From), Until: formatTime(w.Until)}
}

// timeField is nil, encoding null, for a zero time.
func timeField(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	s := formatTime(t)
	return &s
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }
