//go:build chromesmoke

package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	infrabrowser "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/infrabrowser"
)

func launchRealChromeForIntuition(t *testing.T) (uint16, infrabrowser.ChromeEnv) {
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
	m := infrabrowser.NewManager(infrabrowser.ManagerConfig{MaxConcurrent: 1, Chrome: env, ChildEnv: os.Environ()})
	if chromeBin := strings.TrimSpace(os.Getenv("CHROME_BIN")); chromeBin != "" {
		m.SetChromePath(&chromeBin)
	}
	t.Cleanup(m.TerminateAll)
	opts := infrabrowser.DefaultLaunchOptions(storage)
	opts.StorageDir = storage
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	h, err := m.Launch(ctx, "intuition-smoke", opts)
	if err != nil {
		t.Fatalf("launch chrome: %v", err)
	}
	return h.CdpPort, env
}

func intuitionTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/sub":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><title>intuition</title><p>ok</p>`))
		case "/echo":
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			enc := json.NewEncoder(w)
			enc.SetEscapeHTML(false)
			_ = enc.Encode(map[string]any{"received": string(body), "cookie": r.Header.Get("Cookie")})
		case "/binary":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0x01, 0x02, 0xff})
		case "/redirect":
			http.Redirect(w, r, "/", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func findNetworkIndex(t *testing.T, entries []any, suffix string) int64 {
	t.Helper()
	for _, item := range entries {
		m := item.(map[string]any)
		if strings.HasSuffix(m["url"].(string), suffix) {
			n, _ := m["index"].(json.Number).Int64()
			return n
		}
	}
	t.Fatalf("missing network entry for %s in %v", suffix, entries)
	return 0
}

func verifyNetworkBodyCapture(t *testing.T, bridge *Bridge) {
	t.Helper()
	if _, err := bridge.Call("browser_evaluate", map[string]any{
		"function": `async () => {
			await fetch('/echo', { method: 'POST', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: 'user=alice&role=tester' });
			await fetch('/binary');
			await fetch('/redirect');
			return true;
		}`,
	}); err != nil {
		t.Fatalf("evaluate fetch: %v", err)
	}
	rawReqs, err := bridge.Call("browser_network_requests", map[string]any{})
	if err != nil {
		t.Fatalf("browser_network_requests: %v", err)
	}
	entries := rawReqs.([]any)
	echoIdx := findNetworkIndex(t, entries, "/echo")
	echoRaw, err := bridge.Call("browser_network_request", map[string]any{"index": echoIdx, "part": "all"})
	if err != nil {
		t.Fatalf("browser_network_request(/echo): %v", err)
	}
	echo := echoRaw.(map[string]any)
	reqPart := echo["request"].(map[string]any)
	respPart := echo["response"].(map[string]any)
	if reqPart["body"] != "user=alice&role=tester" || reqPart["body_encoding"] != "utf-8" {
		t.Fatalf("unexpected request body: %+v", reqPart)
	}
	if !strings.Contains(respPart["body"].(string), `"received":"user=alice&role=tester"`) || respPart["body_encoding"] != "utf-8" {
		t.Fatalf("unexpected response body: %+v", respPart)
	}
	verifyNetworkBodyOptions(t, bridge, entries, echoIdx)
}

func verifyNetworkBodyOptions(t *testing.T, bridge *Bridge, entries []any, echoIdx int64) {
	t.Helper()
	truncRaw, err := bridge.Call("browser_network_request", map[string]any{"index": echoIdx, "max_body_bytes": 10})
	if err != nil {
		t.Fatalf("browser_network_request(truncated): %v", err)
	}
	truncReq := truncRaw.(map[string]any)["request"].(map[string]any)
	if truncReq["body"] != "user=alice" || truncReq["body_truncated"] != true {
		t.Fatalf("expected truncated body, got %+v", truncReq)
	}
	noBodyRaw, err := bridge.Call("browser_network_request", map[string]any{"index": echoIdx, "include_body": false})
	if err != nil {
		t.Fatalf("browser_network_request(include_body=false): %v", err)
	}
	if _, hasBody := noBodyRaw.(map[string]any)["request"].(map[string]any)["body"]; hasBody {
		t.Fatalf("expected no body when include_body=false: %+v", noBodyRaw)
	}
	binRaw, err := bridge.Call("browser_network_request", map[string]any{"index": findNetworkIndex(t, entries, "/binary"), "part": "response"})
	if err != nil {
		t.Fatalf("browser_network_request(/binary): %v", err)
	}
	binResp := binRaw.(map[string]any)["response"].(map[string]any)
	wantB64 := base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0x01, 0x02, 0xff})
	if binResp["body_encoding"] != "base64" || binResp["body"] != wantB64 {
		t.Fatalf("unexpected binary body: %+v", binResp)
	}
	redirRaw, err := bridge.Call("browser_network_request", map[string]any{"index": findNetworkIndex(t, entries, "/redirect"), "part": "response"})
	if err != nil {
		t.Fatalf("browser_network_request(/redirect): %v", err)
	}
	redirResp := redirRaw.(map[string]any)["response"].(map[string]any)
	if redirResp["body"] != nil || redirResp["body_unavailable_reason"] == "" {
		t.Fatalf("expected explicit unavailable reason for redirect, got %+v", redirResp)
	}
}

func verifyOptionalCookieGet(t *testing.T, bridge *Bridge, baseURL string) {
	t.Helper()
	if _, err := bridge.Call("browser_cookie_set", map[string]any{
		"cookie": map[string]any{"name": "sid", "value": "root-val", "url": baseURL + "/"},
	}); err != nil {
		t.Fatalf("cookie_set root: %v", err)
	}
	gotCookie, err := bridge.Call("browser_cookie_get", map[string]any{"name": "sid"})
	if err != nil {
		t.Fatalf("cookie_get without domain/path: %v", err)
	}
	cMap := gotCookie.(map[string]any)
	if cMap["found"] != true || cMap["value"].(map[string]any)["value"] != "root-val" {
		t.Fatalf("unexpected cookie_get result: %+v", cMap)
	}
	if _, err := bridge.Call("browser_cookie_set", map[string]any{
		"cookie": map[string]any{"name": "sid", "value": "sub-val", "domain": "127.0.0.1", "path": "/sub"},
	}); err != nil {
		t.Fatalf("cookie_set sub: %v", err)
	}
	if _, err := bridge.Call("browser_navigate", map[string]any{"url": baseURL + "/sub"}); err != nil {
		t.Fatalf("navigate /sub: %v", err)
	}
	if _, err := bridge.Call("browser_cookie_get", map[string]any{"name": "sid"}); err == nil || !strings.Contains(err.Error(), "ambiguous_cookie") {
		t.Fatalf("expected ambiguous_cookie error, got %v", err)
	}
	disambig, err := bridge.Call("browser_cookie_get", map[string]any{"name": "sid", "domain": "127.0.0.1", "path": "/sub"})
	if err != nil || disambig.(map[string]any)["value"].(map[string]any)["value"] != "sub-val" {
		t.Fatalf("disambiguated cookie_get failed: %v %+v", err, disambig)
	}
}

func verifyStorageStateRoundTrip(t *testing.T, bridge *Bridge, baseURL, otherURL string) {
	t.Helper()
	if _, err := bridge.Call("browser_navigate", map[string]any{"url": baseURL + "/"}); err != nil {
		t.Fatalf("navigate /: %v", err)
	}
	if _, err := bridge.Call("browser_localstorage_set", map[string]any{"key": "theme", "value": "dark"}); err != nil {
		t.Fatalf("localstorage_set: %v", err)
	}
	exportedRaw, err := bridge.Call("browser_storage_state", map[string]any{})
	if err != nil {
		t.Fatalf("storage_state: %v", err)
	}
	exported := exportedRaw.(map[string]any)
	if _, err := bridge.Call("browser_cookie_clear", map[string]any{}); err != nil {
		t.Fatalf("cookie_clear: %v", err)
	}
	if _, err := bridge.Call("browser_localstorage_clear", map[string]any{}); err != nil {
		t.Fatalf("localstorage_clear: %v", err)
	}
	origins := append([]any{}, exported["origins"].([]any)...)
	origins = append(origins, map[string]any{
		"origin":       otherURL,
		"localStorage": []any{map[string]any{"name": "cross", "value": "origin-ok"}},
	})
	importRes, err := bridge.Call("browser_storage_state_import", map[string]any{
		"cookies": exported["cookies"], "origins": origins, "clear_existing": true,
	})
	if err != nil || importRes.(map[string]any)["completed"] != true {
		t.Fatalf("storage_state_import failed: %v %+v", err, importRes)
	}
	restoredLS, err := bridge.Call("browser_localstorage_get", map[string]any{"key": "theme"})
	if err != nil || restoredLS.(map[string]any)["value"] != "dark" {
		t.Fatalf("localStorage not restored: %v %+v", err, restoredLS)
	}
	restoredCookie, err := bridge.Call("browser_cookie_get", map[string]any{"name": "sid"})
	if err != nil || restoredCookie.(map[string]any)["value"].(map[string]any)["value"] != "root-val" {
		t.Fatalf("cookie not restored: %v %+v", err, restoredCookie)
	}
	verifyCrossOriginStorage(t, bridge, baseURL, otherURL)
}

func verifyCrossOriginStorage(t *testing.T, bridge *Bridge, baseURL, otherURL string) {
	t.Helper()
	if _, err := bridge.Call("browser_navigate", map[string]any{"url": otherURL + "/"}); err != nil {
		t.Fatalf("navigate srv2: %v", err)
	}
	crossLS, err := bridge.Call("browser_localstorage_get", map[string]any{"key": "cross"})
	if err != nil || crossLS.(map[string]any)["value"] != "origin-ok" {
		t.Fatalf("cross-origin localStorage not restored: %v %+v", err, crossLS)
	}
	rawReqs, err := bridge.Call("browser_network_requests", map[string]any{"include_headers": false})
	if err != nil {
		t.Fatalf("browser_network_requests after cross-origin import: %v", err)
	}
	for _, item := range rawReqs.([]any) {
		if urlStr, _ := item.(map[string]any)["url"].(string); strings.Contains(urlStr, "__xsec_storage_state_import") {
			t.Fatalf("internal storage import probe polluted network requests: %s", urlStr)
		}
	}
	for _, items := range [][]any{{map[string]any{"name": "k", "value": "v"}}, {}} {
		if _, err := bridge.Call("browser_storage_state_import", map[string]any{
			"clear_existing": true,
			"origins":        []any{map[string]any{"origin": baseURL, "sessionStorage": items}},
		}); err == nil || !strings.Contains(err.Error(), "sessionStorage import requires") {
			t.Fatalf("expected fail-fast for cross-origin sessionStorage=%v, got %v", items, err)
		}
	}
}

func TestBridgeNetworkBodiesCookieGetAndStorageStateImport(t *testing.T) {
	port, env := launchRealChromeForIntuition(t)
	srv := intuitionTestServer(t)
	srv2 := intuitionTestServer(t)

	bridge, err := ConnectBridgeWithEnv(env, int(port), nil)
	if err != nil {
		t.Fatalf("connect bridge: %v", err)
	}
	t.Cleanup(bridge.Close)

	if _, err := bridge.Call("browser_navigate", map[string]any{"url": srv.URL + "/"}); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	verifyNetworkBodyCapture(t, bridge)
	verifyOptionalCookieGet(t, bridge, srv.URL)
	verifyStorageStateRoundTrip(t, bridge, srv.URL, srv2.URL)
}
