// Package control holds the device control plan: parsing and validating a
// plan command, recovering a retained plan, the active window, and the plan
// state document. It is pure: no I/O, no goroutines, no clock (callers pass
// now), and it imports no internal package.
//
// A plan is a list of timed charge and discharge windows that Home Assistant
// sends as JSON. ParseCommand and ParseRecovered decode it strictly with
// encoding/json/v2 and apply the validation rules of
// docs/specs/08-device-control.md, each failure carrying a fixed reason. The
// Store keeps the current plan as an immutable value swapped atomically, the
// last rejection and the recovery state, and answers Want(now) for the
// poller; Document encodes the plan state document the daemon publishes.
package control
