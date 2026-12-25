package browser

import (
	"os"
	"testing"
	"time"

	infrabrowser "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/infrabrowser"
)

// connectFakeBridge connects a bridge whose Node is this test binary, playing the fake bridge named by fakeMode (see
// TestMain). The environment comes from the ChromeEnv given here only.
func connectFakeBridge(t *testing.T, fakeMode string) *Bridge {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test binary: %v", err)
	}
	env := infrabrowser.ChromeEnv{
		LookupEnv: func(key string) (string, bool) {
			if key == "XSEC_BROWSER_NODE_PATH" {
				return executable, true
			}
			return "", false
		},
		Env:     []string{"XSEC_FAKE_BRIDGE=" + fakeMode},
		TempDir: t.TempDir(),
	}
	bridge, err := ConnectBridgeWithEnv(env, 9222, nil)
	if err != nil {
		t.Fatalf("connect bridge: %v", err)
	}
	return bridge
}

// closedNow reports whether ch is closed, without waiting.
func closedNow(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// While the process runs, Exited stays open. Closing the bridge closes it at once, without waiting for the output.
func TestBridgeExitedClosesWhenTheBridgeIsClosed(t *testing.T) {
	bridge := connectFakeBridge(t, "1")
	if closedNow(bridge.Exited()) {
		t.Fatal("Exited is closed while the bridge process runs")
	}
	bridge.Close()
	if !closedNow(bridge.Exited()) {
		t.Fatal("Exited is still open after the bridge was closed")
	}
}

// The process exits on its own right after the handshake: its output ends, Exited closes, and a later call fails
// instead of waiting.
func TestBridgeExitedClosesWhenTheProcessExits(t *testing.T) {
	bridge := connectFakeBridge(t, fakeBridgeExitAfterHandshake)
	defer bridge.Close()
	select {
	case <-bridge.Exited():
	case <-time.After(5 * time.Second):
		t.Fatal("Exited stayed open after the bridge process exited")
	}
	if _, err := bridge.Call("browser_tabs", map[string]any{}); err == nil {
		t.Fatal("a call after the bridge process exited succeeded")
	}
}
