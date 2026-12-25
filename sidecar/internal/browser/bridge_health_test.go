package browser

import (
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A navigation that takes seconds holds the serial bridge. Health must answer while it runs, from the bridge's own state,
// without waiting behind the navigation and without calling a busy bridge dead.
func TestBridgeHealthDoesNotReportALongNavigation(t *testing.T) {
	bridge := connectFakeBridge(t, "1")
	defer bridge.Close()

	done := make(chan error, 1)
	go func() {
		_, err := bridge.Call("browser_navigate", map[string]any{"url": "https://example.test/slow"})
		done <- err
	}()
	started := time.Now()
	for bridge.busyUntil.Load() == 0 {
		if time.Since(started) > 5*time.Second {
			t.Fatal("the navigation never took the bridge")
		}
		time.Sleep(10 * time.Millisecond)
	}
	probed := time.Now()
	if err := bridge.Health(); err != nil {
		t.Fatalf("Health reported a navigation within its deadline as dead: %v", err)
	}
	if waited := time.Since(probed); waited > time.Second {
		t.Fatalf("Health waited %v behind the navigation instead of answering from the bridge state", waited)
	}
	if err := <-done; err != nil {
		t.Fatalf("navigation failed: %v", err)
	}
	if err := bridge.Health(); err != nil {
		t.Fatalf("Health on the idle bridge after the navigation: %v", err)
	}
}

// An idle bridge whose process runs but stops answering is unhealthy: Health sends one probe and reports that no reply came.
// The probe does not close the bridge; the session decides that.
func TestBridgeHealthDetectsAnIdleBridgeThatStopsAnswering(t *testing.T) {
	bridge := connectFakeBridge(t, fakeBridgeWedgeAfterHandshake)
	defer bridge.Close()

	err := bridge.Health()
	if err == nil || !strings.Contains(err.Error(), "did not answer a browser_get_config probe") {
		t.Fatalf("Health on a bridge that stopped answering = %v, want the unanswered probe", err)
	}
	if closedNow(bridge.Exited()) {
		t.Fatal("the probe closed the bridge; a health read must not change the session")
	}
}

// A call that holds the bridge past its own deadline is unhealthy before it returns; one inside its deadline is not.
func TestBridgeHealthReportsACallPastItsDeadline(t *testing.T) {
	bridge := &Bridge{slot: make(chan struct{}, 1), exited: make(chan struct{})}
	bridge.slot <- struct{}{}
	defer func() { <-bridge.slot }()

	bridge.busyUntil.Store(time.Now().Add(-time.Second).UnixNano())
	if err := bridge.Health(); err == nil || !strings.Contains(err.Error(), "past its deadline") {
		t.Fatalf("Health with an overdue call = %v, want a past-deadline report", err)
	}
	bridge.busyUntil.Store(time.Now().Add(time.Minute).UnixNano())
	if err := bridge.Health(); err != nil {
		t.Fatalf("Health with a call inside its deadline = %v, want healthy", err)
	}
}

// stuckStdin takes no bytes until release is closed, as the input pipe of a bridge that stopped reading does.
type stuckStdin struct {
	writes  atomic.Int64
	release chan struct{}
}

func (s *stuckStdin) Write(p []byte) (int, error) {
	s.writes.Add(1)
	<-s.release
	return len(p), nil
}

func (s *stuckStdin) Close() error { return nil }

// stuckBridge returns a bridge whose process never reads its input, so the write of its first probe stays blocked.
func stuckBridge(t *testing.T) (*Bridge, *stuckStdin) {
	t.Helper()
	stdin := &stuckStdin{release: make(chan struct{})}
	t.Cleanup(func() { close(stdin.release) })
	process := &bridgeProcess{
		cmd:    &exec.Cmd{},
		stdin:  stdin,
		lines:  make(chan string),
		done:   make(chan struct{}),
		exited: make(chan struct{}),
	}
	return &Bridge{slot: make(chan struct{}, 1), exited: process.exited, process: process}, stdin
}

// A probe whose write cannot finish must not hold the check: Health reports the bridge unhealthy within the probe's
// deadline, and nothing is written behind the blocked write.
func TestBridgeHealthBoundsAProbeThatCannotBeWritten(t *testing.T) {
	bridge, stdin := stuckBridge(t)
	result := make(chan error, 1)
	go func() { result <- bridge.Health() }()
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), "did not answer a browser_get_config probe") {
			t.Fatalf("Health = %v, want the unanswered probe error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Health waited on a probe write that cannot finish")
	}
	if err := bridge.Health(); err == nil || !strings.Contains(err.Error(), "not reading its input") {
		t.Fatalf("second Health = %v, want the bridge reported as not reading its input", err)
	}
	if _, err := bridge.Call("browser_get_config", nil); err == nil || !strings.Contains(err.Error(), "not reading its input") {
		t.Fatalf("Call = %v, want it refused without a write", err)
	}
	if n := stdin.writes.Load(); n != 1 {
		t.Fatalf("stdin writes = %d, want 1: nothing may be written behind a blocked write", n)
	}
}

// Health checks that overlap an unanswered idle probe agree: the second waits for the probe's result instead of
// reading the bridge as busy.
func TestConcurrentBridgeHealthSharesAnUnansweredProbe(t *testing.T) {
	bridge := connectFakeBridge(t, fakeBridgeWedgeAfterHandshake)
	first := make(chan error, 1)
	go func() { first <- bridge.Health() }()
	waitForHealthProbe(t, bridge)
	second := bridge.Health()
	firstErr := <-first
	if firstErr == nil || second == nil || firstErr.Error() != second.Error() {
		t.Fatalf("overlapping Health checks disagree: first = %v, second = %v", firstErr, second)
	}
}

// waitForHealthProbe returns once an idle probe is in flight.
func waitForHealthProbe(t *testing.T, bridge *Bridge) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		bridge.healthMu.Lock()
		inFlight := bridge.probe != nil
		bridge.healthMu.Unlock()
		if inFlight {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no health probe started")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
