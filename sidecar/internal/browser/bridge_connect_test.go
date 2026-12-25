package browser

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// The bridge probes every page before it connects: a page that does not answer the probe, or has no committed document
// yet, is named in an error instead of letting connectOverCDP wait until the handshake times out. A navigation still in
// flight is stopped first, so a tab that already has a committed page goes through. The check runs connectOverCDPSafely
// against fake pages.
func TestConnectOverCDPSafelyProbesEveryPage(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH")
	}
	bridgeDir, err := filepath.Abs("bridge")
	if err != nil {
		t.Fatal(err)
	}
	check, err := filepath.Abs(filepath.Join("testdata", "connect_check.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, check, bridgeDir).CombinedOutput()
	if err != nil {
		t.Fatalf("connect check failed: %v\n%s", err, out)
	}
}
