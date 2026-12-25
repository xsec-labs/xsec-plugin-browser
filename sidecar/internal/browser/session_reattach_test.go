package browser

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	infrabrowser "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/infrabrowser"
)

// hostProbe is the Host's copy of the sidecar's bridge probe: the endpoint and secret of the latest allocate or reattach. status asks
// it the way the Host's live check does, so a session reads "active" only while the sidecar's bridge answers the probe.
type hostProbe struct {
	mu       sync.Mutex
	endpoint string
	secret   string
}

func (p *hostProbe) install(params map[string]any) {
	probe, _ := params["bridge_probe"].(map[string]any)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.endpoint, _ = probe["endpoint"].(string)
	p.secret, _ = probe["secret"].(string)
}

func (p *hostProbe) status() string {
	p.mu.Lock()
	endpoint, secret := p.endpoint, p.secret
	p.mu.Unlock()
	if endpoint == "" {
		return "unknown"
	}
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return "unknown"
	}
	req.Header.Set(bridgeProbeHeader, secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "unreachable"
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "unhealthy"
	}
	return "active"
}

// reattachedAllocation is the Host's answer to browser.session.reattach: the session's Chrome and the run it belongs to.
func reattachedAllocation(id, run string) map[string]any {
	out := hostedAllocation(id)
	out["run_id"] = run
	return out
}

func fakeBridgeDial(int, *infrabrowser.ProxyAuth) (bridgeConn, error) { return &fakeBridge{}, nil }

// browser-mcp 重启后，新 sidecar 没有旧会话的记录。旧 id 的状态查询先向宿主接管：宿主回同一个 Chrome 与同一个运行，不另起会话。
// 宿主的存活检查打的是 sidecar 的新探测，探测只在桥接上之后答 200，所以接管时必须先接上桥。
// 去掉接管（旧 id 报 browser_session_not_found），或者接管时不接桥（探测答 503、会话读作不健康），这个测试就会失败。
func TestRestartedSidecarReattachesTheHostSessionOnStatus(t *testing.T) {
	var allocations atomic.Int32
	probe := &hostProbe{}
	host := newFakeHost(t, map[string]func(map[string]any) any{
		"browser.context.resolve": func(params map[string]any) any { return hostContext("assign-1", params["tool"].(string)) },
		"browser.session.allocate": func(params map[string]any) any {
			allocations.Add(1)
			probe.install(params)
			return hostedAllocation("sess-1")
		},
		"browser.session.reattach": func(params map[string]any) any {
			probe.install(params)
			return reattachedAllocation("sess-1", "assign-1")
		},
		"browser.session.status": func(map[string]any) any {
			return map[string]any{"status": probe.status(), "process_alive": true}
		},
		"browser.session.close": func(map[string]any) any { return map[string]any{} },
	})

	before := newHostedHealthSession(t, host, fakeBridgeDial)
	if created, isError := invoke(t, before, "browser_session_create", map[string]any{"viewport_width": 800}, "handle-1"); isError {
		t.Fatalf("create failed: %v", created)
	}
	after := newHostedHealthSession(t, host, fakeBridgeDial)
	got, isError := invoke(t, after, "browser_session_get", map[string]any{"browser_session_id": "sess-1"}, "handle-1")
	if isError {
		t.Fatalf("status after the sidecar restarted = %v, want the Host session reattached and active", got)
	}
	result, _ := got["result"].(map[string]any)
	if result["status"] != "active" || result["run_id"] != "assign-1" {
		t.Fatalf("status after the restart = %v, want active for assign-1", got)
	}
	if !host.called("browser.session.reattach") {
		t.Fatal("the restarted sidecar did not reattach the Host session")
	}
	if n := allocations.Load(); n != 1 {
		t.Fatalf("%d allocations, want the one session the Host already owned", n)
	}
}

// 宿主说会话已失效：旧 id 的状态查询把 browser_session_expired 原样交给模型，让它重新创建；不能改说成 browser_session_not_found。
// 去掉接管里对过期错误的透传，这个测试就会失败。
func TestRestartedSidecarReportsAnExpiredHostSession(t *testing.T) {
	host := newFakeHost(t, map[string]func(map[string]any) any{
		"browser.context.resolve": func(params map[string]any) any { return hostContext("assign-1", params["tool"].(string)) },
		"browser.session.reattach": func(map[string]any) any {
			return hostFailure("browser_session_expired: 浏览器会话已失效（原因：健康检查未通过，已关闭）；页面与登录态不保留，请调用 browser_session_create 重建。")
		},
	})
	session := newHostedHealthSession(t, host, fakeBridgeDial)

	got, isError := invoke(t, session, "browser_session_get", map[string]any{"browser_session_id": "sess-1"}, "handle-1")
	text := fmt.Sprint(got)
	if !isError || !strings.Contains(text, "browser_session_expired") || strings.Contains(text, "browser_session_not_found") {
		t.Fatalf("status of an expired host session = %v, want browser_session_expired", got)
	}
}

// 宿主说这个会话不属于本次任务：旧 id 报 browser_session_not_found，不冒充成过期，也不把别人的会话接过来。
// 去掉接管里对其余拒绝的归并，这个测试就会失败。
func TestRestartedSidecarReportsAnUnownedHostSessionAsNotFound(t *testing.T) {
	host := newFakeHost(t, map[string]func(map[string]any) any{
		"browser.context.resolve":  func(params map[string]any) any { return hostContext("assign-1", params["tool"].(string)) },
		"browser.session.reattach": func(map[string]any) any { return hostFailure("browser session is not active for this task generation") },
	})
	session := newHostedHealthSession(t, host, fakeBridgeDial)

	got, isError := invoke(t, session, "browser_session_get", map[string]any{"browser_session_id": "sess-1"}, "handle-1")
	text := fmt.Sprint(got)
	if !isError || !strings.Contains(text, "browser_session_not_found") || strings.Contains(text, "browser_session_expired") {
		t.Fatalf("status of an unowned host session = %v, want browser_session_not_found", got)
	}
}

// 页面调用也要先接管：browser-mcp 重启后第一次调用页面工具，先向宿主接管，再解析页面组，最后调用。
// 去掉 pageCall 里的接管，这个调用会报 browser_session_not_found，而宿主不会收到 browser.session.reattach。
func TestRestartedSidecarReattachesBeforeAPageCall(t *testing.T) {
	probe := &hostProbe{}
	host := newFakeHost(t, map[string]func(map[string]any) any{
		"browser.context.resolve": func(params map[string]any) any { return hostContext("assign-1", params["tool"].(string)) },
		"browser.session.allocate": func(params map[string]any) any {
			probe.install(params)
			return hostedAllocation("sess-1")
		},
		"browser.session.reattach": func(params map[string]any) any {
			probe.install(params)
			return reattachedAllocation("sess-1", "assign-1")
		},
		"browser.session.status": func(map[string]any) any {
			return map[string]any{"status": probe.status(), "process_alive": true}
		},
		"browser.page-group.resolve": func(map[string]any) any { return map[string]any{"page_group_id": "pg-1"} },
		"browser.session.close":      func(map[string]any) any { return map[string]any{} },
	})

	before := newHostedHealthSession(t, host, fakeBridgeDial)
	if created, isError := invoke(t, before, "browser_session_create", map[string]any{"viewport_width": 800}, "handle-1"); isError {
		t.Fatalf("create failed: %v", created)
	}
	after := newHostedHealthSession(t, host, fakeBridgeDial)
	got, isError := invoke(t, after, "browser_wait_for", map[string]any{"browser_session_id": "sess-1", "time": 0}, "handle-1")
	if isError {
		t.Fatalf("page call after the restart = %v, want the session reattached and the call run", got)
	}
	if !host.called("browser.session.reattach") {
		t.Fatal("the page call after the restart did not reattach the Host session")
	}
}
