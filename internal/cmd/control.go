// Device control's adapters in serve. With CONTROL_ENABLED on, serve dials
// through controlDialFunc, whose controlConn is the only connection holder
// with a write method, and that method refuses, before anything is sent,
// every write outside the three control registers and their values. The
// plan store reaches the poller through storeController, the publisher
// through planDocument and the status page through controlStatus, so none
// of those packages imports internal/control.

package cmd

import (
	"context"
	"fmt"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/control"
	"github.com/gsdevme/ecoflow-stream-manager/internal/modbus"
	"github.com/gsdevme/ecoflow-stream-manager/internal/poller"
	"github.com/gsdevme/ecoflow-stream-manager/internal/publisher"
	"github.com/gsdevme/ecoflow-stream-manager/internal/server"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// errNotWritable is controlConn's refusal of a write it does not allow; it
// wraps [poller.ErrWriteRefused], so the poller counts it as a failed write
// and keeps the connection. It would mean a bug.
var errNotWritable = fmt.Errorf("control: write refused by the control adapter: %w", poller.ErrWriteRefused)

// maxTargetW is the largest battery target, in watts either way, that
// controlConn forwards.
const maxTargetW = 2500

// controlConn adds WriteRegister to readOnlyConn and refuses, before
// sending, any address outside stream.ControlWritable, a control point
// other than 0 or 1, a heartbeat other than 1 and a target beyond ±2500 W.
// w is normally the same *modbus.Client the readOnlyConn wraps.
type controlConn struct {
	readOnlyConn
	w poller.RegisterWriter
}

// WriteRegister writes value to addr through the wrapped connection with
// function 06, or returns errNotWritable without sending when the write is
// not allowed.
func (c controlConn) WriteRegister(ctx context.Context, addr, value uint16) error {
	if !allowedWrite(addr, value) {
		return errNotWritable
	}
	return c.w.WriteRegister(ctx, addr, value)
}

// allowedWrite reports whether controlConn may send value to addr: the
// control point 0 or 1, the heartbeat 1, or a signed battery target within
// ±maxTargetW, and nothing at any other address.
func allowedWrite(addr, value uint16) bool {
	if !stream.ControlWritable(addr) {
		return false
	}
	switch addr {
	case stream.AddrControlPoint:
		return value == 0 || value == 1
	case stream.AddrHeartbeat:
		return value == 1
	case stream.AddrBatteryTargetPower:
		w := int16(value)
		return w >= -maxTargetW && w <= maxTargetW
	}
	return false
}

// controlDialFunc returns the poller's DialFunc with control on: each call
// opens a Modbus TCP connection to addr with unitID and timeout and returns
// it as a controlConn. Errors never name addr; on error the Conn is a
// literal nil.
func controlDialFunc(addr string, unitID uint8, timeout time.Duration) poller.DialFunc {
	return func(ctx context.Context) (poller.Conn, error) {
		c, err := modbus.Dial(ctx, addr, unitID, timeout)
		if err != nil {
			return nil, err
		}
		return controlConn{readOnlyConn: readOnlyConn{r: c, c: c}, w: c}, nil
	}
}

// storeController adapts *control.Store to poller.Controller.
type storeController struct{ s *control.Store }

// Want returns the store's Want at now, field for field.
func (c storeController) Want(now time.Time) poller.Want {
	w := c.s.Want(now)
	return poller.Want{Hold: w.Hold, TargetW: w.TargetW, Window: w.Window, Until: w.Until, Next: w.Next}
}

// Changed returns the store's change channel.
func (c storeController) Changed() <-chan struct{} { return c.s.Changed() }

// runtimeOf returns the plan document's view of the poller's reconcile
// status: the state, since when, and the last release.
func runtimeOf(c telemetry.Control) control.Runtime {
	return control.Runtime{
		State:             c.State,
		Since:             c.Since,
		LastReleaseReason: string(c.LastReleaseReason),
		LastReleaseAt:     c.LastReleaseAt,
	}
}

// planDocument returns the publisher's Plan function for s: not ok while
// recovery is open (pending or unavailable), so nothing can overwrite the
// retained plan before it was read; afterwards the plan state document of
// s's view at now with the reconcile status of src's current snapshot.
func planDocument(s *control.Store, src publisher.SnapshotSource) func(time.Time) ([]byte, bool) {
	return func(now time.Time) ([]byte, bool) {
		if !s.RecoveryClosed() {
			return nil, false
		}
		var c telemetry.Control
		if snap := src.Snapshot(); snap != nil {
			c = snap.Control
		}
		doc, err := control.Document(s.View(now), runtimeOf(c))
		if err != nil {
			return nil, false
		}
		return doc, true
	}
}

// controlStatus returns the status page's Control function for s: each call
// copies s's view at the current time into a server.ControlStatus.
func controlStatus(s *control.Store) func() server.ControlStatus {
	return func() server.ControlStatus {
		v := s.View(time.Now())
		st := server.ControlStatus{
			Recovery:      string(v.Recovery),
			Revision:      v.Plan.Revision,
			Source:        string(v.Plan.Source),
			AcceptedAt:    v.Plan.AcceptedAt,
			MaxChargeW:    v.Limits.MaxChargeW,
			MaxDischargeW: v.Limits.MaxDischargeW,
		}
		for _, w := range v.Windows {
			st.Windows = append(st.Windows, controlWindow(w))
		}
		if v.Active != nil {
			a := controlWindow(*v.Active)
			st.Active = &a
		}
		if v.Rejected != nil {
			st.LastRejection, st.LastRejectionAt = v.Rejected.Reason, v.Rejected.At
		}
		return st
	}
}

// controlWindow copies w's mode, power and times into a server.ControlWindow.
func controlWindow(w control.Window) server.ControlWindow {
	return server.ControlWindow{Mode: string(w.Mode), PowerW: w.PowerW, From: w.From, Until: w.Until}
}
