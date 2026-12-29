package browser

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	mcpsdk "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/mcpsdk"

	infrabrowser "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/infrabrowser"
)

const (
	serverName = "xsec-browser-mcp"
	// Version is the sidecar version reported in the MCP initialize result. It follows the plugin's own
	// version (com.xsec.workspace.browser), not the app version.
	Version = "3.2.7"
)

// errCreateCancelled is the failure a session creation reports when its request was cancelled.
var errCreateCancelled = errors.New("browser request cancelled during session creation")

// sessionManager is the slice of the Chrome manager this sidecar drives. *infrabrowser.Manager satisfies it.
type sessionManager interface {
	Launch(ctx context.Context, sessionID string, opts infrabrowser.LaunchOptions) (*infrabrowser.Handle, error)
	Get(sessionID string) (*infrabrowser.Handle, error)
	CloseChecked(sessionID string) error
	TerminateAll()
}

// bridgeConn is one live Playwright bridge. The Chrome handle owns it once attached, so a checked close reaches it.
type bridgeConn interface {
	Call(method string, args map[string]any) (any, error)
	// Health reports whether the bridge can still serve calls; see Bridge.Health.
	Health() error
	infrabrowser.Bridge
}

// bridgeDialer attaches a Playwright bridge to the Chrome instance on cdpPort.
type bridgeDialer func(cdpPort int, proxy *infrabrowser.ProxyAuth) (bridgeConn, error)

// browserSession is one session this sidecar created and still owns.
type browserSession struct {
	runID     string
	proxyPort uint16

	// hostOwned sessions run in Chrome the Host owns. The sidecar drives it through the CDP port and proxy credentials
	// that browser.session.allocate returned, and never launched or closed that Chrome itself.
	hostOwned bool
	cdpPort   int
	chromePID int64
	proxyAuth *infrabrowser.ProxyAuth

	// probe answers the Host's live health check for a hosted session. Its endpoint and secret went to the Host at allocate.
	probe *bridgeProbe

	// bridgeMu guards the lazily attached bridge.
	bridgeMu sync.Mutex
	bridge   bridgeConn

	// evidenceMu runs one document's evidence begin, write, and commit at a time on this session; see pageCall.
	evidenceMu sync.Mutex
}

// Server is the browser MCP sidecar: the contract's tools over one Chrome manager, with a Playwright bridge per session.
type Server struct {
	cfg     RuntimeConfig
	manager sessionManager
	dial    bridgeDialer
	mcp     *mcpsdk.StdioServer
	// tools is the set of contract tools the server publishes. Other names are answered as tool errors.
	tools map[string]bool
	// createSem admits one session creation at a time: a completed allocation stays owned until it is attached or
	// cleaned up, and the next create must wait for that owner.
	createSem chan struct{}

	mu       sync.Mutex
	sessions map[string]*browserSession
}

// NewServer builds the production sidecar. It publishes the packed runtime's paths in the process environment first,
// as the Rust sidecar did, so Chrome and bridge resolution see them.
func NewServer(cfg RuntimeConfig) (*Server, error) {
	if err := publishRuntimeEnv(cfg); err != nil {
		return nil, err
	}
	manager := infrabrowser.NewManager(infrabrowser.ManagerConfig{
		MaxConcurrent: cfg.MaxSessions,
		Chrome:        chromeEnv(),
		ChildEnv:      os.Environ(),
	})
	manager.SetChromePath(cfg.ChromePath)
	return newServer(cfg, manager, dialBridge)
}

func newServer(cfg RuntimeConfig, manager sessionManager, dial bridgeDialer) (*Server, error) {
	schemas, err := MCPSchemas()
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:       cfg,
		manager:   manager,
		dial:      dial,
		tools:     map[string]bool{},
		createSem: make(chan struct{}, 1),
		sessions:  map[string]*browserSession{},
	}
	s.mcp = mcpsdk.NewStdioServer(&mcpsdk.Implementation{Name: serverName, Version: Version}, &mcpsdk.ServerOptions{
		Capabilities: &mcpsdk.ServerCapabilities{Tools: &mcpsdk.ToolCapabilities{}},
	})
	names := make([]string, 0, len(schemas))
	for name := range schemas {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		schema, ok := schemas[name].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("browser contract tool %s is not an object", name)
		}
		description, ok := schema["description"].(string)
		if !ok {
			description = "Browser action"
		}
		s.tools[name] = true
		s.mcp.AddTool(&mcpsdk.Tool{Name: name, Description: description, InputSchema: schema}, s.handleCall)
	}
	return s, nil
}

// publishRuntimeEnv sets the packed runtime's locations where the bridge and Chrome discovery read them.
func publishRuntimeEnv(cfg RuntimeConfig) error {
	values := map[string]string{
		"XSEC_BROWSER_NODE_PATH":   cfg.NodePath,
		"XSEC_NODE_MODULE_ROOT":    cfg.NodeModuleRoot,
		"XSEC_BROWSER_BRIDGE_ROOT": filepath.Join(cfg.NodeModuleRoot, "bridge"),
	}
	for key, value := range values {
		if err := os.Setenv(key, value); err != nil {
			return fmt.Errorf("publish %s: %w", key, err)
		}
	}
	return nil
}

// chromeEnv is the process view that Chrome and Node discovery read.
func chromeEnv() infrabrowser.ChromeEnv {
	return infrabrowser.ChromeEnv{LookupEnv: os.LookupEnv, Env: os.Environ(), TempDir: os.TempDir()}
}

// Run serves MCP over transport until the peer disconnects. Calls to names the contract does not publish are answered
// before the SDK sees them.
func (s *Server) Run(ctx context.Context, transport mcpsdk.Transport) error {
	return s.mcp.Run(ctx, unpublishedToolTransport{inner: transport, server: s})
}

// Close stops every session's Chrome and bridge.
func (s *Server) Close() {
	s.manager.TerminateAll()
}

// handleCall runs one published tool. Every outcome is a tool result: success carries the payload, and a failure is an
// error result whose text names the code.
func (s *Server) handleCall(ctx context.Context, request *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
	name := request.Params.Name
	requestID := newUUID()
	result, err := s.execute(ctx, name, request.Params.Arguments, request.Params.Meta)
	if err != nil {
		return callErrorResult(requestID, name, err)
	}
	return textResult(map[string]any{"request_id": requestID, "result": result}, false)
}

// execute validates a call against the contract, authorizes it, and dispatches it.
func (s *Server) execute(ctx context.Context, tool string, rawArguments json.RawMessage, meta map[string]any) (any, error) {
	args, err := decodeToolArguments(rawArguments)
	if err != nil {
		return nil, err
	}
	if err := ValidateTool(tool, args); err != nil {
		return nil, err
	}
	handle := ContextHandleFrom(meta)
	host, err := AwaitAuthorization(ctx, AuthorizationTimeout, func(authCtx context.Context) (*HostContext, error) {
		return s.authorize(authCtx, handle, tool, args)
	})
	if err != nil {
		return nil, err
	}
	// Authorization and resource operations have different cancellation owners: check once more before committing.
	if ctx.Err() != nil {
		return nil, ErrAuthorizationCancelled
	}
	switch tool {
	case "browser_session_create":
		return s.createSessionSerialized(ctx, handle, args, host)
	case "browser_session_get":
		return s.sessionStatus(ctx, handle, args)
	case "browser_session_close":
		return s.closeSession(ctx, handle, args)
	}
	return s.pageCall(ctx, handle, tool, args)
}

// authorize resolves the Host identity for one call and performs the navigation check. It runs under the
// authorization timeout, so it must not start resource work.
func (s *Server) authorize(ctx context.Context, handle, tool string, args map[string]any) (*HostContext, error) {
	host, err := s.cfg.Mode.Context(ctx, handle, tool)
	if err != nil {
		return nil, err
	}
	if err := s.validateArguments(tool, args); err != nil {
		return nil, err
	}
	if loadsURL(tool, args) {
		rawURL, ok := args["url"].(string)
		if !ok {
			return nil, fmt.Errorf("%s url required", tool)
		}
		if err := validateHTTPURL(rawURL); err != nil {
			return nil, err
		}
		if host != nil {
			if _, err := s.cfg.Mode.Call(ctx, handle, "browser.navigation.authorize", map[string]any{
				"browser_session_id": args["browser_session_id"], "url": rawURL,
			}); err != nil {
				return nil, err
			}
		}
	}
	return host, nil
}

// loadsURL reports whether a call loads a URL in the browser: browser_navigate always does, and browser_tabs does
// when it opens a new tab with a url. Other tabs actions ignore the url, so they load nothing and need no check.
// The contract requires url to be a non-empty string, so its presence is enough here.
func loadsURL(tool string, args map[string]any) bool {
	switch tool {
	case "browser_navigate":
		return true
	case "browser_tabs":
		_, hasURL := args["url"]
		return args["action"] == "new" && hasURL
	}
	return false
}

// validateArguments checks local file references. Standalone uploads must stay inside the configured upload root.
func (s *Server) validateArguments(tool string, args map[string]any) error {
	if tool != "browser_file_upload" || s.cfg.Mode.IsHosted() {
		return nil
	}
	files, _ := args["files"].([]any)
	for _, file := range files {
		object, _ := file.(map[string]any)
		path, ok := object["path"].(string)
		if !ok {
			continue
		}
		if err := requireContainedFile(s.cfg.UploadRoot, path); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) createSessionSerialized(ctx context.Context, handle string, args map[string]any, host *HostContext) (any, error) {
	if ctx.Err() != nil {
		return nil, errCreateCancelled
	}
	select {
	case <-ctx.Done():
		return nil, errCreateCancelled
	case s.createSem <- struct{}{}:
	}
	defer func() { <-s.createSem }()
	if ctx.Err() != nil {
		return nil, errCreateCancelled
	}
	return s.createSession(ctx, handle, args, host)
}

// createSession starts a session. Hosted sessions run in Chrome the Host owns (Desktop-v2): the Host allocates it and
// returns its CDP port and proxy credentials, so the sidecar launches nothing. Standalone sessions launch their own Chrome.
func (s *Server) createSession(ctx context.Context, handle string, args map[string]any, host *HostContext) (any, error) {
	if s.cfg.Mode.IsHosted() {
		if host == nil {
			return nil, errors.New("hosted browser session create has no task assignment")
		}
		return s.createHostedSession(ctx, handle, args, host)
	}
	runID := "standalone"
	if host != nil {
		runID = host.AssignmentID
	}
	return s.createStandaloneSession(ctx, handle, runID)
}

// createHostedSession asks the Host to allocate a session in its own Chrome, records what the sidecar needs to drive it,
// and reports its status. Any failure after the allocation releases the Host's record of it.
func (s *Server) createHostedSession(ctx context.Context, handle string, args map[string]any, host *HostContext) (any, error) {
	// The Host probes the bridge through this listener whenever it reports the session's status, so the endpoint goes to the
	// Host with the allocation. The probe is closed unless the session is recorded below.
	probe, err := startBridgeProbe()
	if err != nil {
		return nil, fmt.Errorf("browser_session_create_probe_failed: %w", err)
	}
	recorded := false
	defer func() {
		if !recorded {
			probe.close()
		}
	}()
	value, err := s.cfg.Mode.Call(detached(ctx), handle, "browser.session.allocate", map[string]any{
		"run_id":          host.AssignmentID,
		"viewport_width":  args["viewport_width"],
		"viewport_height": args["viewport_height"],
		"bridge_probe":    map[string]any{"endpoint": probe.endpoint, "secret": probe.secret},
	})
	if err != nil {
		return nil, fmt.Errorf("browser_session_create_allocate_failed assignment_id=%s: %w", host.AssignmentID, err)
	}
	object := objectOf(value)
	sessionID, _ := object["browser_session_id"].(string)
	if sessionID == "" {
		return nil, errors.New("browser.session.allocate returned no browser_session_id")
	}
	// Mutative Host results are awaited even after cancellation, so the returned session stays available to cleanup.
	if ctx.Err() != nil {
		return s.cleanupCancelledCreate(handle, sessionID, nil)
	}
	chrome, err := hostChromeFrom(object)
	if err != nil {
		return s.cleanupFailedHostedCreate(handle, sessionID, err)
	}
	session := &browserSession{
		runID:     host.AssignmentID,
		proxyPort: chrome.proxyPort,
		hostOwned: true,
		cdpPort:   chrome.cdpPort,
		chromePID: chrome.chromePID,
		proxyAuth: chrome.proxyAuth,
		probe:     probe,
	}
	s.mu.Lock()
	previous := s.sessions[sessionID]
	s.sessions[sessionID] = session
	s.mu.Unlock()
	recorded = true
	// The Host now holds this probe, not the one an earlier create of the same session registered.
	if previous != nil && previous.probe != nil {
		previous.probe.close()
	}
	// The Host probes the bridge while it reports the session's status, so the bridge is attached before that call: an
	// unattached bridge reads as unhealthy. A connect failure is reported with the create, as the status check used to do.
	if _, bridgeErr := s.bridgeFor(sessionID); bridgeErr != nil {
		if ctx.Err() != nil {
			return s.cleanupCancelledCreate(handle, sessionID, bridgeErr)
		}
		diagnostic := fmt.Errorf("browser_session_create_status_failed session_id=%s: browser_session_unhealthy: browser_bridge_unavailable: %w", sessionID, bridgeErr)
		return s.cleanupFailedHostedCreate(handle, sessionID, diagnostic)
	}
	// The status check reads this create's record, not the map: a concurrent close may already have removed the map entry, and a
	// reattach lookup for it would wait on the create lock this call still holds.
	status, statusErr := s.hostOwnedStatus(ctx, handle, sessionID, session)
	if ctx.Err() != nil {
		return s.cleanupCancelledCreate(handle, sessionID, statusErr)
	}
	if statusErr == nil {
		return status, nil
	}
	diagnostic := fmt.Errorf("browser_session_create_status_failed session_id=%s: %w", sessionID, statusErr)
	return s.cleanupFailedHostedCreate(handle, sessionID, diagnostic)
}

// createStandaloneSession launches a Chrome this sidecar owns, then reports its status.
func (s *Server) createStandaloneSession(ctx context.Context, handle, runID string) (any, error) {
	sessionID := "browser-" + newUUID()
	cdpPort, err := loopbackPort()
	if err != nil {
		return nil, err
	}
	downloadRoot := s.cfg.DownloadRoot
	opts := infrabrowser.LaunchOptions{
		StorageDir:       s.cfg.ProfileRoot,
		DownloadRoot:     &downloadRoot,
		DownloadsAllowed: s.cfg.DownloadsAllowed,
		CdpPort:          uint16(cdpPort),
		Headless:         s.cfg.Headless,
		ProxyServer:      s.cfg.StandaloneProxy,
	}
	if _, err := s.manager.Launch(detached(ctx), sessionID, opts); err != nil {
		return nil, fmt.Errorf("browser_launch_failed: %w", err)
	}
	if ctx.Err() != nil {
		return s.cleanupCancelledCreate(handle, sessionID, nil)
	}
	s.mu.Lock()
	s.sessions[sessionID] = &browserSession{runID: runID}
	s.mu.Unlock()
	status, statusErr := s.sessionStatus(ctx, handle, map[string]any{"browser_session_id": sessionID})
	if ctx.Err() != nil {
		return s.cleanupCancelledCreate(handle, sessionID, statusErr)
	}
	if statusErr == nil {
		return status, nil
	}
	diagnostic := fmt.Errorf("browser_session_create_status_failed session_id=%s: %w", sessionID, statusErr)
	if browserCleanup := s.manager.CloseChecked(sessionID); browserCleanup != nil {
		return nil, combineCleanupError(diagnostic, browserCleanup, nil)
	}
	s.removeSession(sessionID)
	return nil, diagnostic
}

// cleanupCancelledCreate releases what a cancelled create owns, then reports the cancellation.
func (s *Server) cleanupCancelledCreate(handle, sessionID string, cause error) (any, error) {
	failure := errCreateCancelled
	if cause != nil {
		failure = fmt.Errorf("%w: %v", errCreateCancelled, cause)
	}
	if !s.cfg.Mode.IsHosted() {
		browserCleanup := s.manager.CloseChecked(sessionID)
		s.removeSession(sessionID)
		return nil, combineCleanupError(failure, browserCleanup, nil)
	}
	return s.cleanupFailedHostedCreate(handle, sessionID, combineCleanupError(failure, s.dropHostedSession(sessionID), nil))
}

// cleanupFailedHostedCreate releases the Host's record of a failed hosted create, and the sidecar's bridge if one was attached.
func (s *Server) cleanupFailedHostedCreate(handle, sessionID string, failure error) (any, error) {
	browserCleanup := s.dropHostedSession(sessionID)
	if _, err := s.cfg.Mode.Call(detached(context.Background()), handle, "browser.session.close", map[string]any{
		"browser_session_id": sessionID,
	}); err != nil {
		return nil, fmt.Errorf("%w; Host session cleanup failed: %v", combineCleanupError(failure, browserCleanup, nil), err)
	}
	return nil, combineCleanupError(failure, browserCleanup, nil)
}

// dropHostedSession forgets a hosted session in the sidecar and closes its bridge. It never touches a Chrome: the Host owns it.
func (s *Server) dropHostedSession(sessionID string) error {
	session, ok := s.session(sessionID)
	s.removeSession(sessionID)
	if !ok {
		return nil
	}
	if session.probe != nil {
		session.probe.close()
	}
	session.bridgeMu.Lock()
	defer session.bridgeMu.Unlock()
	if session.bridge == nil {
		return nil
	}
	return session.bridge.CloseChecked()
}

// sessionEndedNote is returned when a close finds the session already ended: it says why a session may have ended and
// what to do next, so the model recreates the session instead of reusing the old id.
const sessionEndedNote = "会话已结束：可能因空闲满 30 分钟、对话或项目关闭、应用重启或被上限淘汰而结束。页面与登录态不会保留，需要浏览器时调用 browser_session_create 重新创建，不要沿用旧的 browser_session_id。"

// sessionLifecycleNote tells the model, in every create and status result, how long a browser session lasts. It stays
// open across the turns of its conversation until it is idle for 30 minutes, its conversation or project closes, the app
// restarts, or browser_session_close runs; an expired session reports browser_session_expired and must be recreated.
const sessionLifecycleNote = "当前运行共享单一托管浏览器会话（再次调用 browser_session_create 会复用活动会话，页组仅隔离标签页、共享同一 Cookie 与存储上下文）。会话会跨轮保留；空闲满 30 分钟、对话或项目关闭、应用重启、或调用 browser_session_close 时关闭。会话过期后工具会返回 browser_session_expired，此时需要重新调用 browser_session_create 创建，页面与登录态不会保留，不要假设旧会话仍然打开。"

// knownSession returns the sidecar's record of a session. A hosted session this sidecar does not know (browser-mcp restarted and
// lost its records) is taken back from the Host, which still owns its Chrome. Standalone sessions are never reattached.
func (s *Server) knownSession(ctx context.Context, handle, id string) (*browserSession, error) {
	if session, ok := s.session(id); ok {
		return session, nil
	}
	if !s.cfg.Mode.IsHosted() {
		return nil, errors.New("browser_session_not_found")
	}
	return s.reattachHostedSession(ctx, handle, id)
}

// reattachHostedSession records a Host-owned session again after a sidecar restart. The Host checks that the session belongs to the
// caller's assignment and is still active, then answers with the Chrome it already owns. This sidecar records that Chrome and
// installs its own bridge probe, so the Host's status check reaches this process. It holds the create lock, because a create and a
// reattach of one session id both install the Host's probe and must not interleave.
func (s *Server) reattachHostedSession(ctx context.Context, handle, sessionID string) (*browserSession, error) {
	select {
	case <-ctx.Done():
		return nil, errCreateCancelled
	case s.createSem <- struct{}{}:
	}
	defer func() { <-s.createSem }()
	if session, ok := s.session(sessionID); ok {
		return session, nil
	}
	probe, err := startBridgeProbe()
	if err != nil {
		return nil, fmt.Errorf("browser_session_reattach_probe_failed: %w", err)
	}
	recorded := false
	defer func() {
		if !recorded {
			probe.close()
		}
	}()
	value, err := s.cfg.Mode.Call(detached(ctx), handle, "browser.session.reattach", map[string]any{
		"browser_session_id": sessionID,
		"bridge_probe":       map[string]any{"endpoint": probe.endpoint, "secret": probe.secret},
	})
	if err != nil {
		// An expired session says so and must be recreated. Any other refusal means the Host has no such session for this caller.
		if strings.Contains(err.Error(), "browser_session_expired") {
			return nil, err
		}
		return nil, errors.New("browser_session_not_found")
	}
	object := objectOf(value)
	chrome, err := hostChromeFrom(object)
	if err != nil {
		// The Host has already moved its probe to this sidecar, so it releases the session rather than keep one this sidecar cannot drive.
		_, cleanupErr := s.cleanupFailedHostedCreate(handle, sessionID, fmt.Errorf("browser.session.reattach: %w", err))
		return nil, cleanupErr
	}
	runID, _ := object["run_id"].(string)
	session := &browserSession{
		runID:     runID,
		proxyPort: chrome.proxyPort,
		hostOwned: true,
		cdpPort:   chrome.cdpPort,
		chromePID: chrome.chromePID,
		proxyAuth: chrome.proxyAuth,
		probe:     probe,
	}
	s.mu.Lock()
	s.sessions[sessionID] = session
	s.mu.Unlock()
	recorded = true
	// The Host probes the bridge while it reports the session's status, so the bridge is attached before the caller's status check.
	// The Host session stays for a later retry; only this sidecar's record goes.
	if _, bridgeErr := s.bridgeFor(sessionID); bridgeErr != nil {
		return nil, combineCleanupError(fmt.Errorf("browser_session_unhealthy: browser_bridge_unavailable: %w", bridgeErr), s.dropHostedSession(sessionID), nil)
	}
	return session, nil
}

// sessionStatus reports the sidecar's view of one session. A hosted session is healthy only when the Host reports it active.
func (s *Server) sessionStatus(ctx context.Context, handle string, args map[string]any) (any, error) {
	id, err := sessionIDArg(args)
	if err != nil {
		return nil, err
	}
	session, err := s.knownSession(ctx, handle, id)
	if err != nil {
		return nil, err
	}
	if session.hostOwned {
		return s.hostOwnedStatus(ctx, handle, id, session)
	}
	launched, err := s.manager.Get(id)
	if err != nil {
		return nil, fmt.Errorf("browser_session_unhealthy: %w", err)
	}
	processAlive := launched.IsRunning()
	status := "failed"
	if processAlive {
		status = "active"
		if err := s.bridgeHealthy(id); err != nil {
			return nil, err
		}
	}
	return map[string]any{
		"browser_session_id": id,
		"run_id":             session.runID,
		"runtime_mode":       s.cfg.Mode.Name(),
		"contract_version":   ContractVersion,
		"contract_sha256":    ContractDigest(),
		"proxy_port":         session.proxyPort,
		"chrome_pid":         launched.ChromePID,
		"cdp_port":           launched.CdpPort,
		"process_alive":      processAlive,
		"status":             status,
	}, nil
}

// hostOwnedStatus asks the Host for its view of a Host-owned session and reports it. Anything but "active" is unhealthy.
func (s *Server) hostOwnedStatus(ctx context.Context, handle, id string, session *browserSession) (any, error) {
	host, err := s.cfg.Mode.Call(detached(ctx), handle, "browser.session.status", map[string]any{"browser_session_id": id})
	if err != nil {
		return nil, err
	}
	hostStatus := objectOf(host)["status"]
	if hostStatus != "active" {
		return nil, fmt.Errorf("browser_session_unhealthy: host_status=%s", jsonText(hostStatus))
	}
	if err := s.bridgeHealthy(id); err != nil {
		return nil, err
	}
	return map[string]any{
		"browser_session_id": id,
		"run_id":             session.runID,
		"runtime_mode":       s.cfg.Mode.Name(),
		"contract_version":   ContractVersion,
		"contract_sha256":    ContractDigest(),
		"session_scope":      "single_shared_context",
		"lifecycle_note":     sessionLifecycleNote,
		"proxy_port":         session.proxyPort,
		"chrome_pid":         session.chromePID,
		"cdp_port":           session.cdpPort,
		"process_alive":      objectOf(host)["process_alive"],
		"status":             "active",
		"host":               host,
	}, nil
}

// bridgeHealthy reports whether the session's Playwright bridge can serve tab calls. Chrome and the Host can be fine while
// the bridge cannot connect (a page that never finishes loading) or has exited (a broken transport guard): every tab call
// needs the bridge, so a session without a live bridge is unhealthy. It attaches the bridge when none is attached yet.
// A bridge that is still running must also answer Health, so a wedged bridge is unhealthy too.
func (s *Server) bridgeHealthy(id string) error {
	bridge, err := s.bridgeFor(id)
	if err != nil {
		return fmt.Errorf("browser_session_unhealthy: browser_bridge_unavailable: %w", err)
	}
	select {
	case <-bridge.Exited():
		return errors.New("browser_session_unhealthy: browser_bridge_unavailable: bridge exited")
	default:
	}
	if err := bridge.Health(); err != nil {
		return fmt.Errorf("browser_session_unhealthy: browser_bridge_unavailable: %w", err)
	}
	return nil
}

// closeSession closes the session's Chrome and bridge, then the Host's record of it. A hosted session's Chrome belongs
// to the Host, so only the bridge is closed locally. Both are attempted, and a failure in either is reported.
func (s *Server) closeSession(ctx context.Context, handle string, args map[string]any) (any, error) {
	id, err := sessionIDArg(args)
	if err != nil {
		return nil, err
	}
	if !s.cfg.Mode.IsHosted() {
		browserCleanup := s.manager.CloseChecked(id)
		s.removeSession(id)
		if browserCleanup != nil {
			return nil, fmt.Errorf("browser_cleanup_failed: %w", browserCleanup)
		}
		return map[string]any{"browser_session_id": id, "closed": true}, nil
	}
	bridgeCleanup := s.dropHostedSession(id)
	host, hostErr := s.cfg.Mode.Call(detached(ctx), handle, "browser.session.close", map[string]any{"browser_session_id": id})
	if bridgeCleanup != nil || hostErr != nil {
		return nil, combineCleanupError(errors.New("browser_session_close failed"), bridgeCleanup, hostErr)
	}
	result := map[string]any{"browser_session_id": id, "closed": true}
	if objectOf(host)["already_closed"] == true {
		// 会话已因空闲超时、对话或项目关闭、应用重启等原因结束：告诉模型它已不可用，别再当成仍然打开。
		result["already_closed"] = true
		result["message"] = sessionEndedNote
	}
	return result, nil
}

func (s *Server) session(id string) (*browserSession, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[id]
	return session, ok
}

func (s *Server) removeSession(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, id)
}

// hostChrome is the Host-owned Chrome a hosted session drives: its CDP port and process, the proxy it runs through, and the
// proxy credentials the Playwright bridge answers with.
type hostChrome struct {
	cdpPort   int
	chromePID int64
	proxyPort uint16
	proxyAuth *infrabrowser.ProxyAuth
}

// hostChromeFrom reads browser.session.allocate's result. Every field is required: a session the sidecar cannot drive is refused.
func hostChromeFrom(value map[string]any) (hostChrome, error) {
	port, ok := jsonUint(value["cdp_port"])
	if !ok || port == 0 || port > 65535 {
		return hostChrome{}, errors.New("browser.session.allocate returned no usable cdp port")
	}
	pid, ok := jsonUint(value["chrome_pid"])
	if !ok || pid == 0 {
		return hostChrome{}, errors.New("browser.session.allocate returned no chrome pid")
	}
	proxyPort, ok := jsonUint(value["proxy_port"])
	if !ok || proxyPort == 0 || proxyPort > 65535 {
		return hostChrome{}, errors.New("browser.session.allocate returned no usable proxy port")
	}
	username, _ := value["proxy_username"].(string)
	password, _ := value["proxy_password"].(string)
	if username == "" || password == "" {
		return hostChrome{}, errors.New("browser.session.allocate returned no proxy credentials")
	}
	return hostChrome{
		cdpPort:   int(port),
		chromePID: int64(pid),
		proxyPort: uint16(proxyPort),
		proxyAuth: &infrabrowser.ProxyAuth{Username: username, Password: password},
	}, nil
}

// combineCleanupError appends whichever cleanup steps failed to the failure that caused the cleanup.
func combineCleanupError(failure, browserCleanup, hostCleanup error) error {
	switch {
	case browserCleanup == nil && hostCleanup == nil:
		return failure
	case hostCleanup == nil:
		return fmt.Errorf("%w; browser cleanup failed: %v", failure, browserCleanup)
	case browserCleanup == nil:
		return fmt.Errorf("%w; Host session cleanup failed: %v", failure, hostCleanup)
	}
	return fmt.Errorf("%w; browser cleanup failed: %v; Host session cleanup failed: %v", failure, browserCleanup, hostCleanup)
}

func decodeToolArguments(raw json.RawMessage) (map[string]any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var decoded map[string]any
	if err := decoder.Decode(&decoded); err != nil {
		return nil, fmt.Errorf("arguments must be a JSON object: %w", err)
	}
	if decoded == nil {
		return map[string]any{}, nil
	}
	return decoded, nil
}

func sessionIDArg(args map[string]any) (string, error) {
	id, ok := args["browser_session_id"].(string)
	if !ok {
		return "", errors.New("browser_session_id required")
	}
	return id, nil
}

// loopbackPort picks Chrome's remote debugging port. It is a variable so a test can make the pick fail.
var loopbackPort = nextLoopbackPort

// nextLoopbackPort asks the kernel for a free loopback port for Chrome's remote debugging socket.
func nextLoopbackPort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("allocate local CDP port: %w", err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

func validateHTTPURL(value string) error {
	parsed, err := url.Parse(value)
	if err != nil {
		return fmt.Errorf("parse browser navigation URL: %w", err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return errors.New("browser navigation accepts only HTTP(S) URLs with a host")
	}
	return nil
}

// requireContainedFile refuses an upload path that does not resolve to a regular file under root.
func requireContainedFile(root, candidate string) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("canonicalize browser upload root: %w", err)
	}
	realCandidate, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return fmt.Errorf("canonicalize browser upload file: %w", err)
	}
	info, err := os.Stat(realCandidate)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("browser upload file is outside the configured upload root")
	}
	rel, err := filepath.Rel(realRoot, realCandidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return errors.New("browser upload file is outside the configured upload root")
	}
	return nil
}

// detached returns a context that outlives the request's cancellation. Host calls that mutate state run detached, so
// their results are never dropped midway.
func detached(ctx context.Context) context.Context {
	return context.WithoutCancel(ctx)
}

// objectOf returns a decoded JSON object, or an empty one, so lookups on any other value yield nil.
func objectOf(value any) map[string]any {
	if object, ok := value.(map[string]any); ok {
		return object
	}
	return map[string]any{}
}

func jsonText(value any) string {
	text, err := json.Marshal(value)
	if err != nil {
		return "null"
	}
	return string(text)
}

// newUUID returns a random version-4 UUID. A repeated value would collide session IDs, so a failing random source is
// fatal.
func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Errorf("read random UUID bytes: %w", err))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// textResult wraps a payload as one text content block of JSON. Failures are tool errors, not protocol errors.
func textResult(payload map[string]any, isError bool) (*mcpsdk.CallToolResult, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(payload); err != nil {
		return nil, fmt.Errorf("serialize browser MCP response: %w", err)
	}
	return &mcpsdk.CallToolResult{
		Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: strings.TrimSuffix(buf.String(), "\n")}},
		IsError: isError,
	}, nil
}

// callErrorResult reports a failed call with its request ID, the tool, and a classified code.
func callErrorResult(requestID, tool string, err error) (*mcpsdk.CallToolResult, error) {
	return textResult(map[string]any{
		"request_id": requestID,
		"tool":       tool,
		"error":      map[string]any{"code": errorCode(err), "message": err.Error()},
	}, true)
}

// errorCode classifies a failure for the caller. Sentinels win; the message checks match the Rust classifier.
func errorCode(err error) string {
	message := err.Error()
	switch {
	case errors.Is(err, errCreateCancelled), errors.Is(err, ErrAuthorizationCancelled):
		return "browser_request_cancelled"
	case errors.Is(err, ErrAuthorizationTimedOut):
		return "browser_authorization_timeout"
	case strings.Contains(message, "contract_upgrade_required"):
		return "contract_upgrade_required"
	case strings.Contains(message, "validation") || strings.Contains(message, "required"):
		return "validation_error"
	case strings.Contains(message, "Host context") || strings.Contains(message, "Host RPC"):
		return "host_rpc_rejected"
	case strings.Contains(message, "browser_session_not_found"):
		return "not_found"
	}
	return "browser_action_failed"
}
