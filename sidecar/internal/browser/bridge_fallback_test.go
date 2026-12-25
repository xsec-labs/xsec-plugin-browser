//go:build !windows

package browser

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// 组的页面不在了时，桥接新开一个页面给这个组，而不是借用全局当前页或 pages[0]：借来的页面可能属于别的页组。
// 驱动真实的 Chromium 与真实的桥接进程；需要 XSEC_TEST_CHROME 指向 Chromium 可执行文件（可选 XSEC_TEST_NODE_MODULE_ROOT 指向含 playwright-core 的目录），未设置时跳过。
func TestBridgeOpensAFreshPageInsteadOfBorrowingAnother(t *testing.T) {
	bridge := realBrowserBridge(t)
	initialPage := tabsCall(t, bridge, map[string]any{"action": "list"}).pages[0]
	// 另一个页组（或父 Agent 自己）新开的页面成为全局当前页。
	tabsCall(t, bridge, map[string]any{"action": "new"})
	before := len(tabsCall(t, bridge, map[string]any{"action": "list"}).pages)

	// 页组记录的页面已经不存在，且允许使用现有页面：旧实现会借用全局当前页。
	got := tabsCall(t, bridge, map[string]any{
		"action":                  "list",
		"_xsec_page_group_id":     "pg-gone",
		"_xsec_page_id":           "page-that-no-longer-exists",
		"_xsec_use_existing_page": true,
	})
	if got.pageID == initialPage {
		t.Fatal("the action ran on the context's first page, which another group may own")
	}
	if len(got.pages) <= before {
		t.Fatalf("pages after the group call = %d; want a new page opened for the group (before %d)", len(got.pages), before)
	}
	if got.groupID != "pg-gone" {
		t.Fatalf("the result is not routed to the group: %+v", got)
	}
}

// 组关闭自己的最后一个页面后，落点不能是 pages[0]（别的组可能拥有它）；之后这个组的调用也不能落到别的组的页面上。
func TestBridgeClosingAGroupsLastPageNeverLandsOnAnothersPage(t *testing.T) {
	bridge := realBrowserBridge(t)
	initialPage := tabsCall(t, bridge, map[string]any{"action": "list"}).pages[0]

	groupB := tabsCall(t, bridge, map[string]any{"action": "list", "_xsec_page_group_id": "pg-b"})
	if groupB.pageID == initialPage {
		t.Fatal("group B's first call ran on the context's first page")
	}
	closedB := tabsCall(t, bridge, map[string]any{"action": "close", "page_id": groupB.pageID, "_xsec_page_group_id": "pg-b"})
	if closedB.pageID == initialPage || closedB.pageID == groupB.pageID {
		t.Fatalf("group B's close landed on %s; want a fresh page of its own (not the first page %s)", closedB.pageID, initialPage)
	}

	groupC := tabsCall(t, bridge, map[string]any{"action": "list", "_xsec_page_group_id": "pg-c"})
	closedC := tabsCall(t, bridge, map[string]any{"action": "close", "page_id": groupC.pageID, "_xsec_page_group_id": "pg-c"})
	if closedC.pageID == initialPage || closedC.pageID == closedB.pageID {
		t.Fatalf("group C's close landed on %s; want a page of its own, not the first page or group B's", closedC.pageID)
	}

	// 之后组 B 的调用仍然落在组 B 自己的页面上，不能被 C 的落点或 pages[0] 带走。
	again := tabsCall(t, bridge, map[string]any{"action": "list", "_xsec_page_group_id": "pg-b"})
	if again.pageID != closedB.pageID {
		t.Fatalf("group B's next call landed on %s; want its own page %s", again.pageID, closedB.pageID)
	}
}

// realBrowserBridge 启动真实的 Chromium 并连上真实的桥接进程，测试结束时一并清理。
func realBrowserBridge(t *testing.T) *Bridge {
	t.Helper()
	chromePath := os.Getenv("XSEC_TEST_CHROME")
	if chromePath == "" {
		t.Skip("XSEC_TEST_CHROME is not set; the real-browser bridge check needs a Chromium binary")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH")
	}
	t.Setenv("XSEC_BROWSER_NODE_PATH", node)
	if root := os.Getenv("XSEC_TEST_NODE_MODULE_ROOT"); root != "" {
		t.Setenv("XSEC_NODE_MODULE_ROOT", root)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()

	chrome := exec.Command(chromePath, "--headless=new", "--no-sandbox", "--disable-gpu", "--use-mock-keychain",
		fmt.Sprintf("--remote-debugging-port=%d", port), "--user-data-dir="+t.TempDir(), "about:blank")
	// 独立进程组：清理时整组结束，包括渲染进程，否则它们还会往临时资料目录里写。
	chrome.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := chrome.Start(); err != nil {
		t.Fatalf("start chromium: %v", err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-chrome.Process.Pid, syscall.SIGKILL)
		_ = chrome.Wait()
	})
	waitForDevTools(t, port)

	bridge, err := ConnectBridge(port, nil)
	if err != nil {
		t.Fatalf("connect bridge: %v", err)
	}
	t.Cleanup(bridge.Close)
	return bridge
}

type tabsResult struct {
	pages   []string
	pageID  string
	groupID string
}

func tabsCall(t *testing.T, bridge *Bridge, args map[string]any) tabsResult {
	t.Helper()
	raw, err := bridge.Call("browser_tabs", args)
	if err != nil {
		t.Fatalf("browser_tabs %v: %v", args, err)
	}
	routed, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("browser_tabs result = %T; want an object", raw)
	}
	var out tabsResult
	out.groupID, _ = routed["_xsec_page_group_id"].(string)
	out.pageID, _ = routed["_xsec_page_id"].(string)
	// 带路由信息时结果包在 _xsec_wrapped_value 里。
	body, ok := routed["_xsec_wrapped_value"].(map[string]any)
	if !ok {
		body = routed
	}
	tabs, _ := body["tabs"].([]any)
	for _, tab := range tabs {
		if object, ok := tab.(map[string]any); ok {
			if id, ok := object["page_id"].(string); ok {
				out.pages = append(out.pages, id)
			}
		}
	}
	return out
}

func waitForDevTools(t *testing.T, port int) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", port))
		if err == nil {
			resp.Body.Close()
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("chromium did not open its DevTools port")
}
