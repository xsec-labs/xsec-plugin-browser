package browser

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	infrabrowser "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/infrabrowser"
)

// fakeBridgeExitAfterHandshake makes the fake exit right after its handshake, the way a bridge that dies early does.
const fakeBridgeExitAfterHandshake = "exit-after-handshake"

// fakeBridgeWedgeAfterHandshake makes the fake answer its handshake and then read requests without answering any, the
// way a bridge whose Playwright connection hangs does.
const fakeBridgeWedgeAfterHandshake = "wedge-after-handshake"

// fakeLongNavigation is how long the fake's browser_navigate holds the serial bridge, like a page that loads slowly.
const fakeLongNavigation = 3 * time.Second

// TestMain lets this test binary stand in for the Node bridge process. The bridge runs `<node> <script> <url>`, so the
// fake answers on stdin and stdout when XSEC_FAKE_BRIDGE is set.
func TestMain(m *testing.M) {
	if os.Getenv("XSEC_FAKE_BRIDGE") != "" && os.Getenv("XSEC_FAKE_BRIDGE_ENTRY_CHECK") == "1" && len(os.Args) > 1 && strings.HasPrefix(os.Args[1], `\\?\`) {
		// Node cannot run a verbatim entry path on Windows (#1484); the check makes the fake refuse one the same way.
		os.Stderr.WriteString("verbatim entry path: " + os.Args[1] + "\n")
		os.Exit(3)
	}
	switch os.Getenv("XSEC_FAKE_BRIDGE") {
	case "1", fakeBridgeExitAfterHandshake, fakeBridgeWedgeAfterHandshake:
		runFakeBridge(os.Stdin, os.Stdout)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runFakeBridge(in io.Reader, out io.Writer) {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	encoder := json.NewEncoder(out)
	for scanner.Scan() {
		var request struct {
			ID     int64          `json:"id"`
			Method string         `json:"method"`
			Args   map[string]any `json:"args"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			continue
		}
		response := map[string]any{"id": request.ID}
		switch request.Method {
		case "browser_get_config":
			response["result"] = map[string]any{"browser_contract_version": ContractVersion}
		case "browser_tabs":
			response["result"] = map[string]any{"current_page_id": "page-2"}
			response["meta"] = map[string]any{"page_group_id": "group-1", "page_id": "page-2"}
		case "browser_fail":
			response["error"] = "boom"
		case "browser_navigate":
			time.Sleep(fakeLongNavigation)
			response["result"] = request.Args
		default:
			response["result"] = request.Args
		}
		_ = encoder.Encode(response)
		if request.Method == "browser_get_config" && os.Getenv("XSEC_FAKE_BRIDGE") == fakeBridgeExitAfterHandshake {
			return
		}
		if request.Method == "browser_get_config" && os.Getenv("XSEC_FAKE_BRIDGE") == fakeBridgeWedgeAfterHandshake {
			for scanner.Scan() {
			}
			return
		}
	}
}

func TestBridgeRoundTripsThroughAProcess(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test binary: %v", err)
	}
	t.Setenv("XSEC_FAKE_BRIDGE", "1")
	t.Setenv("XSEC_BROWSER_NODE_PATH", executable)
	t.Setenv("XSEC_BROWSER_BRIDGE_ROOT", "x")
	t.Setenv("XSEC_NODE_MODULE_ROOT", "x")
	os.Unsetenv("XSEC_BROWSER_BRIDGE_ROOT")
	os.Unsetenv("XSEC_NODE_MODULE_ROOT")

	bridge, err := ConnectBridge(9222, nil)
	if err != nil {
		t.Fatalf("connect bridge: %v", err)
	}
	defer bridge.Close()

	echoed, err := bridge.Call("browser_click", map[string]any{"browser_session_id": "s1"})
	if err != nil {
		t.Fatalf("browser_click: %v", err)
	}
	object := echoed.(map[string]any)
	if object["browser_session_id"] != "s1" || object["timeout_ms"] != json.Number("10000") {
		t.Fatalf("bridge got %v; want the session and the default 10000 ms deadline", object)
	}

	wrapped, err := bridge.Call("browser_tabs", map[string]any{})
	if err != nil {
		t.Fatalf("browser_tabs: %v", err)
	}
	routed := wrapped.(map[string]any)
	if routed["_xsec_page_group_id"] != "group-1" || routed["_xsec_page_id"] != "page-2" {
		t.Fatalf("meta not carried as routing keys: %v", routed)
	}

	if _, err := bridge.Call("browser_fail", map[string]any{}); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("browser_fail error = %v; want the bridge message", err)
	}
}

func TestContractRefusesRetiredAndUnknownNames(t *testing.T) {
	err := ValidateTool("xsec_browser_session_create", map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "contract_upgrade_required") {
		t.Fatalf("retired name error = %v; want contract_upgrade_required", err)
	}
	if err := ValidateTool("browser_nope", map[string]any{}); err == nil || !strings.Contains(err.Error(), "unknown browser tool") {
		t.Fatalf("unknown name error = %v", err)
	}
}

func TestContractValidatesRequiredAndUnknownFields(t *testing.T) {
	valid := map[string]any{"browser_session_id": "s1", "url": "https://example.com"}
	if err := ValidateTool("browser_navigate", valid); err != nil {
		t.Fatalf("valid navigate rejected: %v", err)
	}
	if err := ValidateTool("browser_navigate", map[string]any{"browser_session_id": "s1"}); err == nil {
		t.Fatal("navigate without url accepted")
	}
	extra := map[string]any{"browser_session_id": "s1", "url": "https://example.com", "surprise": true}
	if err := ValidateTool("browser_navigate", extra); err == nil {
		t.Fatal("unknown field accepted")
	}
	if err := ValidateTool("browser_click", map[string]any{"browser_session_id": "s1", "timeout_ms": json.Number("50")}); err == nil {
		t.Fatal("timeout below the 100 ms floor accepted")
	}
}

func TestProjectedSchemasHaveNoUnions(t *testing.T) {
	schemas, err := MCPSchemas()
	if err != nil {
		t.Fatalf("MCPSchemas: %v", err)
	}
	rawSchemas, err := Schemas()
	if err != nil {
		t.Fatalf("Schemas: %v", err)
	}
	if len(schemas) != len(rawSchemas) {
		t.Fatalf("projected %d tools; want %d", len(schemas), len(rawSchemas))
	}
	var walk func(value any, where string)
	walk = func(value any, where string) {
		switch v := value.(type) {
		case map[string]any:
			for _, key := range []string{"oneOf", "anyOf"} {
				if _, present := v[key]; present {
					t.Fatalf("%s still has %s", where, key)
				}
			}
			for key, child := range v {
				walk(child, where+"."+key)
			}
		case []any:
			for i, child := range v {
				walk(child, where)
				_ = i
			}
		}
	}
	walk(schemas, "tools")
	fields := schemas["browser_fill_form"].(map[string]any)["properties"].(map[string]any)["fields"].(map[string]any)
	if fields["description"] == nil {
		t.Fatal("browser_fill_form.fields lost its projected description")
	}
	fieldLocator := fields["items"].(map[string]any)["properties"].(map[string]any)["locator"].(map[string]any)
	if fieldLocator["description"] != locatorShapes {
		t.Fatalf("browser_fill_form field locator must state the accepted shapes, got %v", fieldLocator["description"])
	}
	drag := schemas["browser_drag"].(map[string]any)["properties"].(map[string]any)["end_locator"].(map[string]any)
	if drag["description"] != locatorShapes {
		t.Fatalf("browser_drag.end_locator must state the accepted shapes, got %v", drag["description"])
	}
}

func TestResolveRuntimeModeNeedsALoopbackHostEndpoint(t *testing.T) {
	endpoint := "http://127.0.0.1:4010/plugin-host-rpc"
	if mode, err := ResolveRuntimeMode("hosted", endpoint, true); err != nil || mode.Name() != "hosted" {
		t.Fatalf("hosted with loopback endpoint: mode=%v err=%v", mode.Name(), err)
	}
	if mode, err := ResolveRuntimeMode("standalone", "", false); err != nil || mode.Name() != "standalone" {
		t.Fatalf("standalone: mode=%v err=%v", mode.Name(), err)
	}
	if _, err := ResolveRuntimeMode("", "", false); err == nil {
		t.Fatal("default mode without an endpoint accepted")
	}
	for _, bad := range []string{
		"http://example.com/plugin-host-rpc",
		"http://127.0.0.1:4010/other",
		"https://127.0.0.1:4010/plugin-host-rpc",
	} {
		if _, err := ResolveRuntimeMode("hosted", bad, true); err == nil {
			t.Fatalf("endpoint %s accepted", bad)
		}
	}
	if _, err := ResolveRuntimeMode("bogus", "", false); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

// hostFailure, returned by a fakeHost handler, answers that call with a JSON-RPC error carrying this message.
type hostFailure string

// fakeHost serves the Host RPC route on loopback. Each method is answered by its handler, and the methods seen are
// recorded.
type fakeHost struct {
	server   *httptest.Server
	mu       sync.Mutex
	calls    []string
	handlers map[string]func(params map[string]any) any
}

func newFakeHost(t *testing.T, handlers map[string]func(params map[string]any) any) *fakeHost {
	t.Helper()
	host := &fakeHost{handlers: handlers}
	host.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/plugin-host-rpc" || r.Header.Get("Authorization") == "" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var request struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		host.mu.Lock()
		host.calls = append(host.calls, request.Method)
		host.mu.Unlock()
		handler, ok := host.handlers[request.Method]
		if !ok {
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"message": "no handler"}})
			return
		}
		result := handler(request.Params)
		if failure, failed := result.(hostFailure); failed {
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"message": string(failure)}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
	}))
	t.Cleanup(host.server.Close)
	return host
}

func (h *fakeHost) endpoint() string { return h.server.URL + "/plugin-host-rpc" }

func (h *fakeHost) called(method string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, call := range h.calls {
		if call == method {
			return true
		}
	}
	return false
}

// hostContext is the trusted identity the Host returns for one tool.
func hostContext(assignment, tool string) map[string]any {
	return map[string]any{
		"assignment_id":    assignment,
		"lease_generation": 4,
		"role":             "browser",
		"allowed_tools":    []string{tool},
		"artifact_sha256":  strings.Repeat("a", 64),
		"capability_hash":  "capability",
	}
}

func TestHostContextIsTrustedOnlyForAllowedTools(t *testing.T) {
	host := newFakeHost(t, map[string]func(map[string]any) any{
		"browser.context.resolve": func(params map[string]any) any {
			return hostContext("assign-1", params["tool"].(string))
		},
	})
	mode, err := ResolveRuntimeMode("hosted", host.endpoint(), true)
	if err != nil {
		t.Fatalf("resolve mode: %v", err)
	}
	got, err := mode.Context(context.Background(), "handle-1", "browser_navigate")
	if err != nil || got.AssignmentID != "assign-1" || got.LeaseGeneration != 4 {
		t.Fatalf("context = %+v err=%v", got, err)
	}
	if _, err := mode.Context(context.Background(), "", "browser_navigate"); err == nil {
		t.Fatal("context without a handle accepted")
	}
	// The Host answers for browser_click with the list that allows only browser_click, so a mismatch is a contract
	// fault, not a rejection.
	mismatched := newFakeHost(t, map[string]func(map[string]any) any{
		"browser.context.resolve": func(map[string]any) any { return hostContext("assign-1", "browser_navigate") },
	})
	mode, _ = ResolveRuntimeMode("hosted", mismatched.endpoint(), true)
	if _, err := mode.Context(context.Background(), "handle-1", "browser_click"); err == nil || !strings.Contains(err.Error(), "does not allow") {
		t.Fatalf("mismatched tool error = %v", err)
	}
}

func TestAwaitAuthorizationReportsCancelAndTimeout(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := AwaitAuthorization(cancelled, time.Second, func(context.Context) (int, error) { return 1, nil }); !errors.Is(err, ErrAuthorizationCancelled) {
		t.Fatalf("cancelled error = %v", err)
	}
	_, err := AwaitAuthorization(context.Background(), 10*time.Millisecond, func(ctx context.Context) (int, error) {
		<-ctx.Done()
		return 0, ctx.Err()
	})
	if !errors.Is(err, ErrAuthorizationTimedOut) {
		t.Fatalf("timeout error = %v", err)
	}
}

func TestActionTimeoutFollowsMethodAndClamps(t *testing.T) {
	cases := []struct {
		method string
		args   map[string]any
		want   uint64
	}{
		{"browser_click", map[string]any{}, 10_000},
		{"browser_navigate", map[string]any{}, 15_000},
		{"browser_click", map[string]any{"timeout_ms": json.Number("50")}, 100},
		{"browser_click", map[string]any{"timeout": json.Number("30000")}, 25_000},
		{"browser_click", map[string]any{"timeout_ms": json.Number("20000"), "timeout": json.Number("5000")}, 20_000},
		{"browser_wait", map[string]any{"time": json.Number("12")}, 12_000},
		{"browser_wait_for", map[string]any{"time": json.Number("2")}, 10_000},
	}
	for _, tc := range cases {
		if got := normalizedActionTimeoutMS(tc.method, tc.args); got != tc.want {
			t.Errorf("%s %v = %d; want %d", tc.method, tc.args, got, tc.want)
		}
	}
}

func envOf(values map[string]string) envLookup {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}

func TestEnvPoliciesRejectUnknownValues(t *testing.T) {
	if _, err := envBool(envOf(map[string]string{"X": "yes"}), "X", true); err == nil {
		t.Error("envBool accepted yes")
	}
	if value, err := envBool(envOf(nil), "X", true); err != nil || !value {
		t.Errorf("envBool default = %v %v", value, err)
	}
	if err := requireStrictTLSPolicy(envOf(map[string]string{"XSEC_BROWSER_TLS_POLICY": "insecure"})); err == nil {
		t.Error("TLS policy insecure accepted")
	}
	if _, err := downloadPolicyFromEnv(envOf(map[string]string{"XSEC_BROWSER_DOWNLOAD_POLICY": "maybe"})); err == nil {
		t.Error("download policy maybe accepted")
	}
	if _, err := maxSessionsFromEnv(envOf(map[string]string{"XSEC_BROWSER_MAX_SESSIONS": "0"})); err == nil {
		t.Error("max sessions 0 accepted")
	}
	if n, err := maxSessionsFromEnv(envOf(map[string]string{"XSEC_BROWSER_MAX_SESSIONS": "32"})); err != nil || n != 32 {
		t.Errorf("max sessions 32 = %d %v", n, err)
	}
	for _, bad := range []string{"http://user:pw@proxy.local:8080", "http://proxy.local:8080/path", "socks5://proxy.local:1080"} {
		if _, err := standaloneProxyFromEnv(envOf(map[string]string{"XSEC_BROWSER_PROXY": bad})); err == nil {
			t.Errorf("proxy %s accepted", bad)
		}
	}
	if proxy, err := standaloneProxyFromEnv(envOf(map[string]string{"XSEC_BROWSER_PROXY": "http://proxy.local:8080"})); err != nil || proxy == nil {
		t.Errorf("plain proxy = %v %v", proxy, err)
	}
}

func TestLoadRuntimeConfigNeedsAnAbsolutePluginData(t *testing.T) {
	_, err := LoadRuntimeConfig("standalone", envOf(map[string]string{"PLUGIN_DATA": "relative"}))
	if err == nil || !strings.Contains(err.Error(), "PLUGIN_DATA must be an absolute non-empty path") {
		t.Fatalf("relative PLUGIN_DATA error = %v", err)
	}
	if _, err := LoadRuntimeConfig("standalone", envOf(nil)); err == nil || !strings.Contains(err.Error(), "PLUGIN_DATA is required") {
		t.Fatalf("missing PLUGIN_DATA error = %v", err)
	}
}

func TestEvidenceFilenameIsOneComponent(t *testing.T) {
	if name, err := evidenceFilename("browser_take_screenshot", map[string]any{}); err != nil || name != "screenshot.png" {
		t.Errorf("default screenshot name = %q %v", name, err)
	}
	if name, err := evidenceFilename("browser_pdf_save", map[string]any{}); err != nil || name != "page.pdf" {
		t.Errorf("default pdf name = %q %v", name, err)
	}
	for _, bad := range []string{"", ".", "..", "dir/shot.png", `dir\shot.png`} {
		if _, err := evidenceFilename("browser_take_screenshot", map[string]any{"evidence_filename": bad}); err == nil {
			t.Errorf("filename %q accepted", bad)
		}
	}
}

// writePackedRuntime lays out a runtime with one bridge file, the node version file, and a fake Node executable, then
// writes a manifest that matches it.
func writePackedRuntime(t *testing.T, platform string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string][]byte{
		"node/" + platform + "/node":   []byte("#!/bin/sh\necho " + browserNodeVersion + "\n"),
		"bridge/playwright_bridge.mjs": []byte("export {}\n"),
		"node-version.txt":             []byte(browserNodeVersion + "\n"),
	}
	manifest := packedRuntimeManifest{SchemaVersion: 1, Platform: platform, NodeVersion: browserNodeVersion}
	for rel, data := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(rel, "/node") {
			mode = 0o755
		}
		if err := os.WriteFile(full, data, mode); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		manifest.Files = append(manifest.Files, packedRuntimeFile{Path: rel, SHA256: hex.EncodeToString(sum[:]), Size: uint64(len(data))})
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestVerifyPackedRuntimeChecksDigestsAndFileSet(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake Node executable is a shell script")
	}
	const platform = "linux-x86_64"
	root := writePackedRuntime(t, platform)
	if err := verifyPackedRuntime(root, platform); err != nil {
		t.Fatalf("valid runtime rejected: %v", err)
	}

	bridge := filepath.Join(root, "bridge", "playwright_bridge.mjs")
	if err := os.WriteFile(bridge, []byte("exporT {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyPackedRuntime(root, platform); err == nil || !strings.Contains(err.Error(), "digest") {
		t.Fatalf("tampered bridge error = %v; want a digest mismatch", err)
	}
	if err := os.WriteFile(bridge, []byte("export {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(root, "bridge", "extra.mjs"), []byte("export {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyPackedRuntime(root, platform); err == nil || !strings.Contains(err.Error(), "do not match") {
		t.Fatalf("extra file error = %v; want a file-set mismatch", err)
	}
}

// fakeManager stands in for the Chrome manager. Its handles have no live process, so status reports them as failed.
type fakeManager struct {
	mu      sync.Mutex
	handles map[string]*infrabrowser.Handle
}

func newFakeManager() *fakeManager {
	return &fakeManager{handles: map[string]*infrabrowser.Handle{}}
}

func (m *fakeManager) Launch(_ context.Context, sessionID string, opts infrabrowser.LaunchOptions) (*infrabrowser.Handle, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	handle := &infrabrowser.Handle{SessionID: sessionID, ChromePID: 4242, CdpPort: opts.CdpPort, ProfilePath: filepath.Join(opts.StorageDir, sessionID)}
	m.handles[sessionID] = handle
	return handle, nil
}

func (m *fakeManager) Get(sessionID string) (*infrabrowser.Handle, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	handle, ok := m.handles[sessionID]
	if !ok {
		return nil, errors.New("session not found: " + sessionID)
	}
	return handle, nil
}

func (m *fakeManager) CloseChecked(sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.handles, sessionID)
	return nil
}

func (m *fakeManager) TerminateAll() {}

// fakeBridge answers page calls with handle, or with an empty object when handle is nil.
type fakeBridge struct {
	handle func(method string, args map[string]any) (any, error)
}

func (b *fakeBridge) Call(method string, args map[string]any) (any, error) {
	if b.handle == nil {
		return map[string]any{}, nil
	}
	return b.handle(method, args)
}

// Health is nil: a fake bridge answers its calls, and the bridge-state tests use the real Bridge.
func (b *fakeBridge) Health() error { return nil }

func (b *fakeBridge) Close()                  {}
func (b *fakeBridge) CloseChecked() error     { return nil }
func (b *fakeBridge) Exited() <-chan struct{} { return nil }

func standaloneConfig(t *testing.T) RuntimeConfig {
	t.Helper()
	root := t.TempDir()
	cfg := RuntimeConfig{
		Mode:             StandaloneMode(),
		ProfileRoot:      filepath.Join(root, "sessions"),
		DownloadRoot:     filepath.Join(root, "downloads"),
		UploadRoot:       filepath.Join(root, "uploads"),
		EvidenceRoot:     filepath.Join(root, "evidence"),
		Headless:         true,
		DownloadsAllowed: true,
		MaxSessions:      8,
	}
	for _, dir := range []string{cfg.ProfileRoot, cfg.DownloadRoot, cfg.UploadRoot, cfg.EvidenceRoot} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return cfg
}

func newTestServer(t *testing.T, manager sessionManager, bridge bridgeConn, cfg RuntimeConfig) *Server {
	t.Helper()
	dial := func(int, *infrabrowser.ProxyAuth) (bridgeConn, error) { return bridge, nil }
	server, err := newServer(cfg, manager, dial)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	return server
}

// connectTestClient runs the server over the in-memory transport and connects an MCP client to it.
func connectTestClient(t *testing.T, server *Server) *sdk.ClientSession {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	clientTransport, serverTransport := sdk.NewInMemoryTransports()
	go func() { _ = server.Run(ctx, serverTransport) }()
	client := sdk.NewClient(&sdk.Implementation{Name: "browser-test", Version: "0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// invoke calls a tool and returns its decoded payload and whether the result was a tool error.
func invoke(t *testing.T, session *sdk.ClientSession, name string, args map[string]any, handle string) (map[string]any, bool) {
	t.Helper()
	params := &sdk.CallToolParams{Name: name, Arguments: args}
	if handle != "" {
		params.Meta = sdk.Meta{contextHandleMetaKey: handle}
	}
	result, err := session.CallTool(context.Background(), params)
	if err != nil {
		t.Fatalf("%s protocol error: %v", name, err)
	}
	if len(result.Content) != 1 {
		t.Fatalf("%s returned %d content blocks", name, len(result.Content))
	}
	text, ok := result.Content[0].(*sdk.TextContent)
	if !ok {
		t.Fatalf("%s returned non-text content", name)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(text.Text), &payload); err != nil {
		t.Fatalf("%s payload is not JSON: %v", name, err)
	}
	return payload, result.IsError
}

func TestServerPublishesExactlyTheContractTools(t *testing.T) {
	server := newTestServer(t, newFakeManager(), &fakeBridge{}, standaloneConfig(t))
	session := connectTestClient(t, server)
	tools, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	contractSchemas, err := Schemas()
	if err != nil {
		t.Fatalf("Schemas: %v", err)
	}
	if len(tools.Tools) != len(contractSchemas) {
		t.Fatalf("published %d tools; want %d", len(tools.Tools), len(contractSchemas))
	}
	for _, tool := range tools.Tools {
		if strings.HasPrefix(tool.Name, "xsec_browser_") {
			t.Fatalf("retired name %s is published", tool.Name)
		}
	}
}

func TestRetiredNameIsAToolErrorWithUpgradeCode(t *testing.T) {
	server := newTestServer(t, newFakeManager(), &fakeBridge{}, standaloneConfig(t))
	session := connectTestClient(t, server)
	payload, isError := invoke(t, session, "xsec_browser_session_create", map[string]any{}, "")
	if !isError {
		t.Fatal("retired name succeeded")
	}
	errorPayload := payload["error"].(map[string]any)
	if errorPayload["code"] != "contract_upgrade_required" {
		t.Fatalf("code = %v", errorPayload["code"])
	}
}

func TestStandaloneScreenshotIsStoredAsEvidence(t *testing.T) {
	cfg := standaloneConfig(t)
	bridge := &fakeBridge{handle: func(method string, args map[string]any) (any, error) {
		if method == "browser_take_screenshot" {
			return map[string]any{"screenshot_b64": base64.StdEncoding.EncodeToString([]byte("PNGDATA"))}, nil
		}
		return map[string]any{}, nil
	}}
	server := newTestServer(t, newFakeManager(), bridge, cfg)
	session := connectTestClient(t, server)

	created, isError := invoke(t, session, "browser_session_create", map[string]any{}, "")
	if isError {
		t.Fatalf("session create failed: %v", created)
	}
	sessionID := created["result"].(map[string]any)["browser_session_id"].(string)

	shot, isError := invoke(t, session, "browser_take_screenshot", map[string]any{
		"browser_session_id": sessionID,
		"save_as_evidence":   true,
		"evidence_filename":  "shot.png",
	}, "")
	if isError {
		t.Fatalf("screenshot failed: %v", shot)
	}
	result := shot["result"].(map[string]any)
	if result["data_omitted"] != true {
		t.Fatalf("data_omitted = %v; want true when the caller did not ask for inline data", result["data_omitted"])
	}
	if _, present := result["screenshot_b64"]; present {
		t.Fatal("inline screenshot data leaked into the result")
	}
	evidence := result["evidence"].(map[string]any)
	path := evidence["path"].(string)
	stored, err := os.ReadFile(path)
	if err != nil || string(stored) != "PNGDATA" {
		t.Fatalf("stored evidence = %q %v", stored, err)
	}
	realRoot, err := filepath.EvalSymlinks(cfg.EvidenceRoot)
	if err != nil || !strings.HasPrefix(path, realRoot+string(filepath.Separator)) {
		t.Fatalf("evidence path %s is outside %s", path, realRoot)
	}
}

// hostedAllocation is what the Host returns for a Host-owned session: its CDP port and process, the proxy it runs through,
// and the proxy credentials the bridge answers with.
func hostedAllocation(id string) map[string]any {
	return map[string]any{
		"browser_session_id": id,
		"cdp_port":           9222,
		"chrome_pid":         4242,
		"proxy_port":         4010,
		"proxy_username":     "user",
		"proxy_password":     "secret",
	}
}

func TestHostedCreateReleasesItsAllocationWhenSetupFails(t *testing.T) {
	cases := map[string]map[string]any{
		// Without a CDP port the sidecar cannot reach the Chrome the Host owns.
		"cdp port": {"browser_session_id": "sess-1", "chrome_pid": 4242, "proxy_port": 4010, "proxy_username": "user", "proxy_password": "secret"},
		// Without a Chrome pid the Host's process cannot be checked.
		"chrome pid": {"browser_session_id": "sess-1", "cdp_port": 9222, "proxy_port": 4010, "proxy_username": "user", "proxy_password": "secret"},
		// The bridge cannot answer the proxy's challenge without credentials.
		"proxy credentials": {"browser_session_id": "sess-1", "cdp_port": 9222, "chrome_pid": 4242, "proxy_port": 4010},
	}
	for name, allocated := range cases {
		t.Run(name, func(t *testing.T) {
			host := newFakeHost(t, map[string]func(map[string]any) any{
				"browser.context.resolve":  func(params map[string]any) any { return hostContext("assign-1", params["tool"].(string)) },
				"browser.session.allocate": func(map[string]any) any { return allocated },
				"browser.session.close":    func(map[string]any) any { return map[string]any{} },
			})
			cfg := standaloneConfig(t)
			mode, err := ResolveRuntimeMode("hosted", host.endpoint(), true)
			if err != nil {
				t.Fatalf("resolve mode: %v", err)
			}
			cfg.Mode = mode
			manager := newFakeManager()
			server := newTestServer(t, manager, &fakeBridge{}, cfg)
			session := connectTestClient(t, server)

			if _, isError := invoke(t, session, "browser_session_create", map[string]any{"viewport_width": 800}, "handle-1"); !isError {
				t.Fatal("create succeeded although its setup failed")
			}
			if !host.called("browser.session.close") {
				t.Fatal("the Host allocation was not released")
			}
			if len(manager.handles) != 0 {
				t.Fatal("the sidecar launched a Chrome for a Host-owned session")
			}
		})
	}
}

func TestHostedCreateCleansUpItsHostRecordWhenStatusFails(t *testing.T) {
	host := newFakeHost(t, map[string]func(map[string]any) any{
		"browser.context.resolve":  func(params map[string]any) any { return hostContext("assign-1", params["tool"].(string)) },
		"browser.session.allocate": func(map[string]any) any { return hostedAllocation("sess-1") },
		"browser.session.status":   func(map[string]any) any { return map[string]any{"status": "failed"} },
		"browser.session.close":    func(map[string]any) any { return map[string]any{} },
	})
	cfg := standaloneConfig(t)
	mode, err := ResolveRuntimeMode("hosted", host.endpoint(), true)
	if err != nil {
		t.Fatalf("resolve mode: %v", err)
	}
	cfg.Mode = mode
	server := newTestServer(t, newFakeManager(), &fakeBridge{}, cfg)
	session := connectTestClient(t, server)

	payload, isError := invoke(t, session, "browser_session_create", map[string]any{"viewport_width": 800}, "handle-1")
	if !isError {
		t.Fatalf("create succeeded although the Host reports the session unhealthy: %v", payload)
	}
	message := payload["error"].(map[string]any)["message"].(string)
	if !strings.Contains(message, "browser_session_unhealthy") {
		t.Fatalf("message = %q; want the unhealthy status", message)
	}
	for _, method := range []string{"browser.session.allocate", "browser.session.status", "browser.session.close"} {
		if !host.called(method) {
			t.Fatalf("%s was never called", method)
		}
	}
}

// A Host-owned session is driven through the Host's CDP port with the Host's proxy credentials: the sidecar launches no
// Chrome, attaches nothing, and closes only its bridge and the Host's record.
func TestHostedSessionDrivesTheHostChromeWithoutLaunchingOne(t *testing.T) {
	host := newFakeHost(t, map[string]func(map[string]any) any{
		"browser.context.resolve":  func(params map[string]any) any { return hostContext("assign-1", params["tool"].(string)) },
		"browser.session.allocate": func(map[string]any) any { return hostedAllocation("sess-1") },
		"browser.session.status":   func(map[string]any) any { return map[string]any{"status": "active", "process_alive": true} },
		"browser.session.close":    func(map[string]any) any { return map[string]any{} },
	})
	cfg := standaloneConfig(t)
	mode, err := ResolveRuntimeMode("hosted", host.endpoint(), true)
	if err != nil {
		t.Fatalf("resolve mode: %v", err)
	}
	cfg.Mode = mode
	manager := newFakeManager()
	var dialedPort int
	var dialedAuth *infrabrowser.ProxyAuth
	dial := func(port int, auth *infrabrowser.ProxyAuth) (bridgeConn, error) {
		dialedPort, dialedAuth = port, auth
		return &fakeBridge{}, nil
	}
	server, err := newServer(cfg, manager, dial)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	session := connectTestClient(t, server)

	created, isError := invoke(t, session, "browser_session_create", map[string]any{"viewport_width": 800}, "handle-1")
	if isError {
		t.Fatalf("create failed: %v", created)
	}
	// 每次创建和查询的结果都要说明过期后的处理：报 browser_session_expired，模型重新创建，不拿旧 id 当作仍然打开。
	if note, _ := created["result"].(map[string]any)["lifecycle_note"].(string); !strings.Contains(note, "browser_session_expired") {
		t.Fatalf("create result lifecycle_note = %q; want the browser_session_expired notice", note)
	}
	got, isError := invoke(t, session, "browser_session_get", map[string]any{"browser_session_id": "sess-1"}, "handle-1")
	if isError {
		t.Fatalf("get failed: %v", got)
	}
	if note, _ := got["result"].(map[string]any)["lifecycle_note"].(string); !strings.Contains(note, "browser_session_expired") {
		t.Fatalf("get result lifecycle_note = %q; want the browser_session_expired notice", note)
	}
	if len(manager.handles) != 0 {
		t.Fatal("the sidecar launched a Chrome for a Host-owned session")
	}
	if host.called("browser.session.attach") {
		t.Fatal("a Host-owned session was attached")
	}
	if _, err := server.bridgeFor("sess-1"); err != nil {
		t.Fatalf("bridge: %v", err)
	}
	if dialedPort != 9222 || dialedAuth == nil || dialedAuth.Username != "user" || dialedAuth.Password != "secret" {
		t.Fatalf("bridge dialed port %d with %+v; want the Host's CDP port and proxy credentials", dialedPort, dialedAuth)
	}
	if _, isError := invoke(t, session, "browser_session_close", map[string]any{"browser_session_id": "sess-1"}, "handle-1"); isError {
		t.Fatal("close failed")
	}
	if !host.called("browser.session.close") {
		t.Fatal("the Host's record was not closed")
	}
}

// 桌面端的 save_as_evidence（截图与 PDF 两个工具）：文档先执行，再经宿主的证据三步（begin、write、commit）保存；
// 模型拿到 evidence_id，文档字节不内联。
func TestHostedDocumentSavesAsEvidenceOnTheDesktop(t *testing.T) {
	cases := []struct {
		tool, dataKey, contentType, filename string
		data                                 []byte
	}{
		{"browser_take_screenshot", "screenshot_b64", "image/png", "screenshot.png", []byte("PNGDATA")},
		{"browser_pdf_save", "pdf_b64", "application/pdf", "page.pdf", []byte("%PDF-1.4")},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			host := newFakeHost(t, map[string]func(map[string]any) any{
				"browser.context.resolve":    func(params map[string]any) any { return hostContext("assign-1", params["tool"].(string)) },
				"browser.session.allocate":   func(map[string]any) any { return hostedAllocation("sess-1") },
				"browser.session.status":     func(map[string]any) any { return map[string]any{"status": "active", "process_alive": true} },
				"browser.session.close":      func(map[string]any) any { return map[string]any{} },
				"browser.page-group.resolve": func(map[string]any) any { return map[string]any{"page_group_id": "pg-1"} },
				"browser.evidence.begin": func(map[string]any) any {
					return map[string]any{"evidence_id": "evi-1", "max_chunk_bytes": 512 << 10}
				},
				"browser.evidence.write": func(map[string]any) any { return map[string]any{"evidence_id": "evi-1"} },
				"browser.evidence.commit": func(map[string]any) any {
					return map[string]any{"evidence_id": "evi-1", "path": "/evidence/evi-1/" + tc.filename, "content_type": tc.contentType, "size_bytes": len(tc.data)}
				},
			})
			cfg := standaloneConfig(t)
			mode, err := ResolveRuntimeMode("hosted", host.endpoint(), true)
			if err != nil {
				t.Fatalf("resolve mode: %v", err)
			}
			cfg.Mode = mode
			var captured []string
			bridge := &fakeBridge{handle: func(method string, _ map[string]any) (any, error) {
				captured = append(captured, method)
				return map[string]any{tc.dataKey: base64.StdEncoding.EncodeToString(tc.data)}, nil
			}}
			dial := func(int, *infrabrowser.ProxyAuth) (bridgeConn, error) { return bridge, nil }
			server, err := newServer(cfg, newFakeManager(), dial)
			if err != nil {
				t.Fatalf("newServer: %v", err)
			}
			session := connectTestClient(t, server)

			if _, isError := invoke(t, session, "browser_session_create", map[string]any{}, "handle-1"); isError {
				t.Fatal("session create failed")
			}
			captured = nil
			out, isError := invoke(t, session, tc.tool, map[string]any{
				"browser_session_id": "sess-1",
				"save_as_evidence":   true,
			}, "handle-1")
			if isError {
				t.Fatalf("%s with save_as_evidence failed: %v", tc.tool, out)
			}
			if len(captured) != 1 {
				t.Fatalf("bridge calls %v; want exactly one capture", captured)
			}
			for _, method := range []string{"browser.page-group.resolve", "browser.evidence.begin", "browser.evidence.write", "browser.evidence.commit"} {
				if !host.called(method) {
					t.Fatalf("host was not asked for %s", method)
				}
			}
			raw, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), `"evidence_id":"evi-1"`) {
				t.Fatalf("result = %s; want the saved evidence_id", raw)
			}
			if strings.Contains(string(raw), tc.dataKey) || strings.Contains(string(raw), base64.StdEncoding.EncodeToString(tc.data)) {
				t.Fatalf("result = %s; the document bytes should be omitted without include_data", raw)
			}
		})
	}
}

// 宿主每个浏览器会话只保留一份待上传的证据，后一次 begin 会取代前一次。同一会话上同时发起的三次保存，必须各自
// 完成 begin、write、commit 后才轮到下一次；否则被取代的那次会在 write 时失败。
func TestOverlappingSavesOnOneSessionRunOneAtATime(t *testing.T) {
	var (
		mu      sync.Mutex
		pending string
		issued  int
		events  []string
	)
	host := newFakeHost(t, map[string]func(map[string]any) any{
		"browser.context.resolve":    func(params map[string]any) any { return hostContext("assign-1", params["tool"].(string)) },
		"browser.session.allocate":   func(map[string]any) any { return hostedAllocation("sess-1") },
		"browser.session.status":     func(map[string]any) any { return map[string]any{"status": "active", "process_alive": true} },
		"browser.session.close":      func(map[string]any) any { return map[string]any{} },
		"browser.page-group.resolve": func(map[string]any) any { return map[string]any{"page_group_id": "pg-1"} },
		"browser.evidence.begin": func(map[string]any) any {
			mu.Lock()
			issued++
			pending = fmt.Sprintf("evi-%d", issued)
			id := pending
			events = append(events, "begin "+id)
			mu.Unlock()
			// 留出窗口：不加锁时，另一次保存的 begin 会在这里取代这一次的待上传证据。
			time.Sleep(20 * time.Millisecond)
			return map[string]any{"evidence_id": id, "max_chunk_bytes": 512 << 10}
		},
		"browser.evidence.write": func(params map[string]any) any {
			id := params["evidence_id"].(string)
			mu.Lock()
			defer mu.Unlock()
			if id != pending {
				return hostFailure("browser evidence upload is not pending")
			}
			events = append(events, "write "+id)
			return map[string]any{"evidence_id": id}
		},
		"browser.evidence.commit": func(params map[string]any) any {
			id := params["evidence_id"].(string)
			mu.Lock()
			defer mu.Unlock()
			if id != pending {
				return hostFailure("browser evidence upload is not pending")
			}
			pending = ""
			events = append(events, "commit "+id)
			return map[string]any{"evidence_id": id}
		},
	})
	cfg := standaloneConfig(t)
	mode, err := ResolveRuntimeMode("hosted", host.endpoint(), true)
	if err != nil {
		t.Fatalf("resolve mode: %v", err)
	}
	cfg.Mode = mode
	bridge := &fakeBridge{handle: func(string, map[string]any) (any, error) {
		return map[string]any{"screenshot_b64": base64.StdEncoding.EncodeToString([]byte("PNGDATA"))}, nil
	}}
	dial := func(int, *infrabrowser.ProxyAuth) (bridgeConn, error) { return bridge, nil }
	server, err := newServer(cfg, newFakeManager(), dial)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	client := connectTestClient(t, server)
	if _, isError := invoke(t, client, "browser_session_create", map[string]any{}, "handle-1"); isError {
		t.Fatal("session create failed")
	}

	// 直接调用 pageCall：并发的 MCP 请求不在这里测，这里要的是同一会话上的保存顺序。
	const saves = 3
	start := make(chan struct{})
	errs := make(chan error, saves)
	var wg sync.WaitGroup
	for range saves {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := server.pageCall(context.Background(), "handle-1", "browser_take_screenshot", map[string]any{
				"browser_session_id": "sess-1",
				"save_as_evidence":   true,
			})
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("a save_as_evidence on the same session failed: %v", err)
		}
	}
	mu.Lock()
	got := append([]string(nil), events...)
	mu.Unlock()
	if len(got) != 3*saves {
		t.Fatalf("evidence events %v; want %d begin, write, commit triples", got, saves)
	}
	for i := 0; i < len(got); i += 3 {
		id := strings.TrimPrefix(got[i], "begin ")
		if got[i] != "begin "+id || got[i+1] != "write "+id || got[i+2] != "commit "+id {
			t.Fatalf("saves interleaved on one session: %v", got)
		}
	}
}

// 宿主说会话早已结束（空闲超时、对话关闭等）时，close 成功，并告诉模型会话已结束、需要重新创建。
func TestCloseOfAnAlreadyEndedHostSessionReportsItHasEnded(t *testing.T) {
	host := newFakeHost(t, map[string]func(map[string]any) any{
		"browser.context.resolve": func(params map[string]any) any { return hostContext("assign-1", params["tool"].(string)) },
		"browser.session.close": func(map[string]any) any {
			return map[string]any{"browser_session_id": "sess-gone", "closed": true, "already_closed": true}
		},
	})
	cfg := standaloneConfig(t)
	mode, err := ResolveRuntimeMode("hosted", host.endpoint(), true)
	if err != nil {
		t.Fatalf("resolve mode: %v", err)
	}
	cfg.Mode = mode
	server := newTestServer(t, newFakeManager(), &fakeBridge{}, cfg)
	session := connectTestClient(t, server)

	payload, isError := invoke(t, session, "browser_session_close", map[string]any{"browser_session_id": "sess-gone"}, "handle-1")
	if isError {
		t.Fatalf("close of an ended session failed: %v", payload)
	}
	result, _ := payload["result"].(map[string]any)
	if result["closed"] != true || result["already_closed"] != true {
		t.Fatalf("payload = %v; want closed and already_closed", payload)
	}
	message, _ := result["message"].(string)
	if !strings.Contains(message, "会话已结束") || !strings.Contains(message, "调用 browser_session_create 重新创建") {
		t.Fatalf("message = %q; want the session-ended notice with the re-create hint", message)
	}
}

func TestBridgeResetRemovesTheScriptsDirectory(t *testing.T) {
	scripts := filepath.Join(t.TempDir(), "xsec-browser-bridge-test")
	if err := os.MkdirAll(scripts, 0o700); err != nil {
		t.Fatal(err)
	}
	bridge := &Bridge{process: &bridgeProcess{cmd: &exec.Cmd{}, done: make(chan struct{}), exited: make(chan struct{}), scripts: scripts}}
	bridge.reset()
	if _, err := os.Stat(scripts); !os.IsNotExist(err) {
		t.Fatalf("scripts directory survived reset: %v", err)
	}
}

// browser_tabs with action new and a url loads that url, so the Host authorizes it like browser_navigate. The other
// tabs actions ignore the url and need no navigation check.
func TestTabsNewWithURLIsAuthorizedAsNavigation(t *testing.T) {
	cases := []struct {
		name    string
		args    map[string]any
		allowed bool // whether the Host authorizes the navigation
		asked   bool // whether the Host is asked to authorize it
		refused bool
	}{
		{"new with a denied url is refused by the Host", map[string]any{"action": "new", "url": "https://denied.example/"}, false, true, true},
		{"new with an allowed url passes", map[string]any{"action": "new", "url": "https://allowed.example/"}, true, true, false},
		{"new with a non-HTTP url is refused locally", map[string]any{"action": "new", "url": "file:///etc/passwd"}, true, false, true},
		{"new without a url opens a blank tab", map[string]any{"action": "new"}, false, false, false},
		{"list ignores the url", map[string]any{"action": "list", "url": "https://denied.example/"}, false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handlers := map[string]func(map[string]any) any{
				"browser.context.resolve": func(params map[string]any) any {
					return hostContext("assign-1", params["tool"].(string))
				},
			}
			if tc.allowed {
				handlers["browser.navigation.authorize"] = func(map[string]any) any { return map[string]any{"authorized": true} }
			}
			host := newFakeHost(t, handlers)
			mode, err := ResolveRuntimeMode("hosted", host.endpoint(), true)
			if err != nil {
				t.Fatalf("resolve mode: %v", err)
			}
			s := &Server{cfg: RuntimeConfig{Mode: mode}}
			args := map[string]any{"browser_session_id": "s1"}
			for k, v := range tc.args {
				args[k] = v
			}
			_, err = s.authorize(context.Background(), "handle-1", "browser_tabs", args)
			if (err != nil) != tc.refused {
				t.Fatalf("authorize error = %v; refused = %v", err, tc.refused)
			}
			if got := host.called("browser.navigation.authorize"); got != tc.asked {
				t.Fatalf("Host asked to authorize navigation = %v; want %v", got, tc.asked)
			}
		})
	}
}
