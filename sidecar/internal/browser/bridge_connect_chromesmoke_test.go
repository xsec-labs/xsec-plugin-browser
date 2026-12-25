//go:build chromesmoke

package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	infrabrowser "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/infrabrowser"
)

// 真实 Chrome 复现（#1482）：不进默认测试，因为要机器上有真 Chrome 和 playwright-core。运行方式：
//
//	cd go && XSEC_NODE_MODULE_ROOT=<含 node_modules/playwright-core 的目录> \
//	  go test -tags chromesmoke -run TestBridgeConnect -count=1 -v ./internal/mcpsidecar/browser/
//
// 旧代码里，标签页的导航一直不结束时，connectOverCDP 不返回，握手在 12 秒后报 "playwright bridge connect timed out"。
// 现在连接前会对每个页面停止加载，并要求它有已提交的文档；做不到就快速报错、点名页面。
func launchChromeForBridgeConnect(t *testing.T) (*infrabrowser.Manager, uint16, infrabrowser.ChromeEnv) {
	t.Helper()
	root := os.Getenv("XSEC_NODE_MODULE_ROOT")
	if root == "" {
		t.Skip("set XSEC_NODE_MODULE_ROOT to a directory whose node_modules contains playwright-core")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH")
	}
	env := infrabrowser.ChromeEnv{
		LookupEnv: func(key string) (string, bool) {
			switch key {
			case "XSEC_BROWSER_NODE_PATH":
				return node, true
			case "XSEC_NODE_MODULE_ROOT":
				return root, true
			}
			return os.LookupEnv(key)
		},
		PathDirs: strings.Split(os.Getenv("PATH"), string(os.PathListSeparator)),
		Env:      os.Environ(),
		TempDir:  t.TempDir(),
	}
	storage := t.TempDir()
	m := infrabrowser.NewManager(infrabrowser.ManagerConfig{
		MaxConcurrent: 1,
		Chrome:        env,
		ChildEnv:      os.Environ(),
	})
	t.Cleanup(m.TerminateAll)
	opts := infrabrowser.DefaultLaunchOptions(storage)
	opts.StorageDir = storage
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	h, err := m.Launch(ctx, "bridge-connect", opts)
	if err != nil {
		t.Fatalf("launch chrome: %v", err)
	}
	return m, h.CdpPort, env
}

// stallServer serves /start, a page that navigates to /stall, and /stall, which does not answer until the test ends.
// The returned channel closes when /stall is first requested.
func stallServer(t *testing.T) (*httptest.Server, <-chan struct{}) {
	t.Helper()
	requested := make(chan struct{})
	var once sync.Once
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<script>location.href = "/stall";</script>`))
		case "/stall":
			once.Do(func() { close(requested) })
			select {
			case <-release:
			case <-r.Context().Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	return srv, requested
}

// 标签页已经提交了 /start，再跳转到一直不结束的 /stall：连接前停止加载，连接应当成功。
func TestBridgeConnectSurvivesANavigationThatNeverFinishes(t *testing.T) {
	m, port, env := launchChromeForBridgeConnect(t)
	srv, requested := stallServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := srv.URL + "/start"
	if _, err := m.CreatePage(ctx, "bridge-connect", &start); err != nil {
		t.Fatalf("create the page that starts a navigation: %v", err)
	}
	select {
	case <-requested:
	case <-time.After(15 * time.Second):
		t.Fatal("the navigation from the committed page never reached the server")
	}

	began := time.Now()
	bridge, err := ConnectBridgeWithEnv(env, int(port), nil)
	if err != nil {
		t.Fatalf("connect while a committed tab navigates forever (after %s): %v", time.Since(began), err)
	}
	t.Cleanup(bridge.Close)
	if _, err := bridge.Call("browser_tabs", map[string]any{}); err != nil {
		t.Fatalf("browser_tabs after connect: %v", err)
	}
}

// 新标签页直接打开一直不结束的地址，没有任何已提交的文档：连接应当快速报错并点名这个标签页，而不是等到握手超时。
func TestBridgeConnectNamesATabWhoseFirstNavigationNeverFinishes(t *testing.T) {
	m, port, env := launchChromeForBridgeConnect(t)
	srv, _ := stallServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stalled := srv.URL + "/stall"
	if _, err := m.CreatePage(ctx, "bridge-connect", &stalled); err != nil {
		t.Fatalf("create the stalled page: %v", err)
	}

	began := time.Now()
	bridge, err := ConnectBridgeWithEnv(env, int(port), nil)
	if err == nil {
		bridge.Close()
		t.Fatal("connect succeeded although a tab has no committed document")
	}
	if !strings.Contains(err.Error(), "no loaded document") || !strings.Contains(err.Error(), "/stall") {
		t.Fatalf("the error does not name the stuck tab: %v", err)
	}
	if elapsed := time.Since(began); elapsed > 11*time.Second {
		t.Fatalf("the failure took %s; it must come before the 12 s handshake limit", elapsed)
	}
}

func TestBridgeConnectNamesAPageThatCannotAnswer(t *testing.T) {
	m, port, env := launchChromeForBridgeConnect(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	busy := "data:text/html,<script>while(true){}</script>"
	if _, err := m.CreatePage(ctx, "bridge-connect", &busy); err != nil {
		t.Fatalf("create the busy page: %v", err)
	}

	start := time.Now()
	bridge, err := ConnectBridgeWithEnv(env, int(port), nil)
	if err == nil {
		bridge.Close()
		t.Fatal("connect succeeded although a page never answers")
	}
	if !strings.Contains(err.Error(), "did not answer within 5000 ms") || !strings.Contains(err.Error(), "data:text/html") {
		t.Fatalf("the error does not name the stuck page: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 11*time.Second {
		t.Fatalf("the failure took %s; it must come before the 12 s handshake limit", elapsed)
	}
}

// serviceWorkerRegisterProbe reports how navigator.serviceWorker.register ends in the page: the Service Worker guard
// rejects it with SecurityError.
const serviceWorkerRegisterProbe = `async () => {
  try { await navigator.serviceWorker.register('/sw.js'); return 'resolved'; } catch (error) { return error.name; }
}`

// 两个桥接到同一个 Chrome：每个桥都会把 transport policy 和 Service Worker 守卫加进同一个浏览器上下文，所以同一个
// 文档会执行两次。两个桥在多次导航后都应当继续应答，并且 register 仍被拦截。页面里重复定义的报错桥看不到，由
// service_worker_guard_check.mjs 覆盖。
func TestTwoBridgesOnOneBrowserKeepAnsweringAcrossNavigations(t *testing.T) {
	m, port, env := launchChromeForBridgeConnect(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><title>page</title><p>" + r.URL.Path + "</p>"))
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	first := srv.URL + "/0"
	if _, err := m.CreatePage(ctx, "bridge-connect", &first); err != nil {
		t.Fatalf("create the page: %v", err)
	}
	bridges := make([]*Bridge, 0, 2)
	for i := 1; i <= 2; i++ {
		bridge, err := ConnectBridgeWithEnv(env, int(port), nil)
		if err != nil {
			t.Fatalf("connect bridge %d to the shared browser: %v", i, err)
		}
		t.Cleanup(bridge.Close)
		bridges = append(bridges, bridge)
	}
	for step := 1; step <= 3; step++ {
		url := fmt.Sprintf("%s/%d", srv.URL, step)
		for i, bridge := range bridges {
			if _, err := bridge.Call("browser_navigate", map[string]any{"url": url}); err != nil {
				t.Fatalf("bridge %d navigate to %s: %v", i+1, url, err)
			}
			got, err := bridge.Call("browser_evaluate", map[string]any{"function": serviceWorkerRegisterProbe})
			if err != nil {
				t.Fatalf("bridge %d evaluate after navigating to %s: %v", i+1, url, err)
			}
			if got != "SecurityError" {
				t.Fatalf("bridge %d: register ended with %v on %s, want the Service Worker guard's SecurityError", i+1, got, url)
			}
		}
	}
	for i, bridge := range bridges {
		select {
		case <-bridge.Exited():
			t.Fatalf("bridge %d exited while another bridge shared its browser", i+1)
		default:
		}
	}
}
