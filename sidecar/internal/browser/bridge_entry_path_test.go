package browser

import (
	"os"
	"testing"

	infrabrowser "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/infrabrowser"
)

// A verbatim temp directory (`\\?\C:\...`) must not reach Node as the bridge entry path: Node fails on it on Windows (#1484).
// The environment carries the Windows GOOS so the test runs on every OS. The fake bridge refuses a verbatim entry path when
// XSEC_FAKE_BRIDGE_ENTRY_CHECK is set, so the test fails when the prefix is not stripped.
func TestConnectBridgeWithEnvStripsWindowsVerbatimTempDir(t *testing.T) {
	if os.Getenv("XSEC_FAKE_BRIDGE") != "" {
		t.Skip("the test binary is running as the fake bridge")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test binary: %v", err)
	}
	env := infrabrowser.ChromeEnv{
		GOOS: "windows",
		LookupEnv: func(key string) (string, bool) {
			if key == "XSEC_BROWSER_NODE_PATH" {
				return executable, true
			}
			return "", false
		},
		Env:     []string{"XSEC_FAKE_BRIDGE=1", "XSEC_FAKE_BRIDGE_ENTRY_CHECK=1"},
		TempDir: `\\?\` + t.TempDir(),
	}
	bridge, err := ConnectBridgeWithEnv(env, 9222, nil)
	if err != nil {
		t.Fatalf("connect bridge with a verbatim temp dir: %v", err)
	}
	defer bridge.Close()
	if _, err := bridge.Call("browser_tabs", map[string]any{}); err != nil {
		t.Fatalf("browser_tabs through the bridge: %v", err)
	}
}
