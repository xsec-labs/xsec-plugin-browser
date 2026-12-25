package browser

import (
	"errors"
	"os"
	"testing"

	infrabrowser "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/infrabrowser"
)

// 运行时给的环境里没有 Node 时，连接直接失败并报 BridgeErrNodeNotFound：守卫据此拒绝打开画面，不回落到别处找 Node。
func TestConnectBridgeWithEnvWithoutNodeFailsWithNodeNotFound(t *testing.T) {
	_, err := ConnectBridgeWithEnv(infrabrowser.ChromeEnv{}, 9222, nil)
	var be *BridgeError
	if !errors.As(err, &be) || be.Kind != BridgeErrNodeNotFound {
		t.Fatalf("got %v; want a node-not-found bridge error", err)
	}
}

// Node 与子进程环境都来自给出的 ChromeEnv：这里的 Node 是测试二进制（按 XSEC_FAKE_BRIDGE 扮演桥），
// XSEC_FAKE_BRIDGE 只放在 ChromeEnv.Env 里，测试进程自己的环境里没有它。
func TestConnectBridgeWithEnvRunsTheNodeFromTheGivenEnvironment(t *testing.T) {
	if os.Getenv("XSEC_FAKE_BRIDGE") != "" {
		t.Skip("the test binary is running as the fake bridge")
	}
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
		Env:     []string{"XSEC_FAKE_BRIDGE=1"},
		TempDir: t.TempDir(),
	}
	bridge, err := ConnectBridgeWithEnv(env, 9222, nil)
	if err != nil {
		t.Fatalf("connect bridge with the given environment: %v", err)
	}
	defer bridge.Close()
	if _, err := bridge.Call("browser_tabs", map[string]any{}); err != nil {
		t.Fatalf("browser_tabs through the bridge: %v", err)
	}
}
