package mqtt

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// newHooked returns a client whose connection-up hook is hook, and a
// function that fires autopaho's OnConnectionUp callback.
func newHooked(t *testing.T, hook func(ctx context.Context)) (*Client, func()) {
	t.Helper()
	c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm", OnConnectionUp: hook})
	if err != nil {
		t.Fatal(err)
	}
	return c, func() { c.cfg.OnConnectionUp(nil, nil) }
}

func TestHookRunsOnEveryConnectionUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		_, up := newHooked(t, func(context.Context) { calls.Add(1) })
		up()
		up()
		synctest.Wait()
		if n := calls.Load(); n != 2 {
			t.Errorf("hook ran %d times, want 2", n)
		}
	})
}

func TestStopHooksCancelsAndDrains(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var returned, sawCancel atomic.Bool
		c, up := newHooked(t, func(ctx context.Context) {
			<-ctx.Done()
			sawCancel.Store(ctx.Err() != nil)
			returned.Store(true)
		})
		up()
		synctest.Wait()
		c.StopHooks(t.Context())
		if !returned.Load() {
			t.Error("StopHooks returned before the hook did")
		}
		if !sawCancel.Load() {
			t.Error("the hook's context was not cancelled")
		}
	})
}

func TestStopHooksBoundedByContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		c, up := newHooked(t, func(context.Context) { <-release })
		up()
		synctest.Wait()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		start := time.Now()
		c.StopHooks(ctx)
		if got := time.Since(start); got != 5*time.Second {
			t.Errorf("StopHooks returned after %v, want 5s", got)
		}
		close(release)
		synctest.Wait()
	})
}

func TestHooksRefusedAfterStopHooks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ran atomic.Bool
		c, up := newHooked(t, func(context.Context) { ran.Store(true) })
		c.StopHooks(t.Context())
		up()
		synctest.Wait()
		if ran.Load() {
			t.Error("a hook ran after StopHooks")
		}
		start := time.Now()
		c.StopHooks(t.Context())
		if got := time.Since(start); got != 0 {
			t.Errorf("second StopHooks took %v, want an immediate return", got)
		}
	})
}

func TestDisconnectWithoutConnectStopsHooks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ran atomic.Bool
		c, up := newHooked(t, func(context.Context) { ran.Store(true) })
		if err := c.Disconnect(t.Context()); err != nil {
			t.Errorf("Disconnect = %v, want nil", err)
		}
		up()
		synctest.Wait()
		if ran.Load() {
			t.Error("a hook ran after Disconnect")
		}
	})
}
