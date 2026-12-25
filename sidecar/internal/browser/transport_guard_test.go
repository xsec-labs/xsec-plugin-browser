package browser

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// The page-side transport guard must be idempotent and must never throw: a page that already carries it, or a browser
// whose Worker global cannot be redefined, used to make the bridge process exit with "Cannot redefine property: Worker"
// and left the live view empty.
func TestTransportGuardIsIdempotentAndNeverThrows(t *testing.T) {
	runNodeCheck(t, "transport_guard_check.mjs", "transport guard check")
}

// The Service Worker guard runs in every document of a context that several bridges share. A second copy must not
// redefine the methods the first copy locked, which used to throw "Cannot redefine property: register" in each document.
func TestServiceWorkerGuardIsIdempotentAndNeverThrows(t *testing.T) {
	runNodeCheck(t, "service_worker_guard_check.mjs", "service worker guard check")
}

// The transport policy install checks in testdata/transport_install_check.mjs: a service worker reported during auto-attach
// is closed through the browser control; installing twice on one context adds no second init script, CDP session or
// WebSocket route; and an install that failed part way completes on the next call.
func TestTransportPolicyInstallChecks(t *testing.T) {
	runNodeCheck(t, "transport_install_check.mjs", "transport policy install check")
}

// runNodeCheck runs one Node check from testdata with the bridge directory as its argument; what names the check in the
// failure message.
func runNodeCheck(t *testing.T, script, what string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH")
	}
	bridgeDir, err := filepath.Abs("bridge")
	if err != nil {
		t.Fatal(err)
	}
	check, err := filepath.Abs(filepath.Join("testdata", script))
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, check, bridgeDir).CombinedOutput()
	if err != nil {
		t.Fatalf("%s failed: %v\n%s", what, err, out)
	}
}
