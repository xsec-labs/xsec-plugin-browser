package browser

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	infrabrowser "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/infrabrowser"
)

// exitingBridge is a bridge whose Node process the test can make exit, the way a broken Playwright bridge does.
type exitingBridge struct {
	fakeBridge
	exited chan struct{}
}

func newExitingBridge() *exitingBridge { return &exitingBridge{exited: make(chan struct{})} }

func (b *exitingBridge) Exited() <-chan struct{} { return b.exited }

// newHostedHealthHost is a Host whose session is active and stays active: only the sidecar's bridge can tell the truth.
func newHostedHealthHost(t *testing.T) *fakeHost {
	t.Helper()
	return newFakeHost(t, map[string]func(map[string]any) any{
		"browser.context.resolve":  func(params map[string]any) any { return hostContext("assign-1", params["tool"].(string)) },
		"browser.session.allocate": func(map[string]any) any { return hostedAllocation("sess-1") },
		"browser.session.status": func(map[string]any) any {
			return map[string]any{"status": "active", "process_alive": true, "healthy": true}
		},
		"browser.session.close": func(map[string]any) any { return map[string]any{} },
	})
}

func newHostedHealthSession(t *testing.T, host *fakeHost, dial bridgeDialer) *sdk.ClientSession {
	t.Helper()
	cfg := standaloneConfig(t)
	mode, err := ResolveRuntimeMode("hosted", host.endpoint(), true)
	if err != nil {
		t.Fatalf("resolve mode: %v", err)
	}
	cfg.Mode = mode
	server, err := newServer(cfg, newFakeManager(), dial)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	return connectTestClient(t, server)
}

// The Host reports the session active, but the sidecar cannot attach the Playwright bridge that every tab call needs.
// Create must fail and release the Host session instead of handing the model a session it cannot drive.
func TestHostedCreateFailsWhenTheBridgeCannotConnect(t *testing.T) {
	host := newHostedHealthHost(t)
	dial := func(int, *infrabrowser.ProxyAuth) (bridgeConn, error) {
		return nil, errors.New("playwright bridge connect timed out after 12000 ms")
	}
	session := newHostedHealthSession(t, host, dial)

	created, isError := invoke(t, session, "browser_session_create", map[string]any{"viewport_width": 800}, "handle-1")
	if !isError {
		t.Fatalf("create succeeded with an unreachable bridge: %v", created)
	}
	if !strings.Contains(fmt.Sprint(created), "playwright bridge connect timed out") {
		t.Fatalf("create error %v does not name the bridge failure", created)
	}
	if !host.called("browser.session.close") {
		t.Fatal("the Host session was not released after the bridge failed to connect")
	}
}

// A bridge that exits after create is not healthy: session_get must say so, whatever the Host reports.
func TestHostedSessionStatusReportsAnExitedBridge(t *testing.T) {
	host := newHostedHealthHost(t)
	bridge := newExitingBridge()
	dial := func(int, *infrabrowser.ProxyAuth) (bridgeConn, error) { return bridge, nil }
	session := newHostedHealthSession(t, host, dial)

	if created, isError := invoke(t, session, "browser_session_create", map[string]any{"viewport_width": 800}, "handle-1"); isError {
		t.Fatalf("create failed with a connected bridge: %v", created)
	}
	close(bridge.exited)

	got, isError := invoke(t, session, "browser_session_get", map[string]any{"browser_session_id": "sess-1"}, "handle-1")
	if !isError {
		t.Fatalf("session_get reported healthy after its bridge exited: %v", got)
	}
	if !strings.Contains(fmt.Sprint(got), "browser_bridge_unavailable") {
		t.Fatalf("session_get error %v does not name the unavailable bridge", got)
	}
}

// wedgingBridge is a bridge whose process still runs and answers its health probe until the test makes it stop, the way a
// bridge whose Playwright connection hangs does after create.
type wedgingBridge struct {
	fakeBridge
	wedged atomic.Bool
}

func (b *wedgingBridge) Health() error {
	if b.wedged.Load() {
		return errors.New("bridge did not answer a browser_get_config probe within 2000 ms while idle")
	}
	return nil
}

// A bridge that is still running but stops answering is not healthy: session_get must say so, as for an exited bridge.
func TestHostedSessionStatusReportsAnUnansweringBridge(t *testing.T) {
	host := newHostedHealthHost(t)
	bridge := &wedgingBridge{}
	dial := func(int, *infrabrowser.ProxyAuth) (bridgeConn, error) { return bridge, nil }
	session := newHostedHealthSession(t, host, dial)

	if created, isError := invoke(t, session, "browser_session_create", map[string]any{"viewport_width": 800}, "handle-1"); isError {
		t.Fatalf("create failed with a connected bridge: %v", created)
	}
	bridge.wedged.Store(true)
	got, isError := invoke(t, session, "browser_session_get", map[string]any{"browser_session_id": "sess-1"}, "handle-1")
	if !isError {
		t.Fatalf("session_get reported healthy while the bridge did not answer: %v", got)
	}
	if !strings.Contains(fmt.Sprint(got), "browser_bridge_unavailable") {
		t.Fatalf("session_get error %v does not name the unavailable bridge", got)
	}
}
