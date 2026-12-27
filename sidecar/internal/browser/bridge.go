package browser

import (
	"bufio"
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	infrabrowser "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/infrabrowser"
)

//go:embed bridge/*.mjs
var bridgeFS embed.FS

// bridgeScripts are written side by side into one temp directory: playwright_bridge.mjs imports the others by
// relative path.
var bridgeScripts = []string{
	"playwright_bridge.mjs",
	"browser_actions.mjs",
	"browser_page_commands.mjs",
	"browser_state_commands.mjs",
	"browser_storage.mjs",
	"browser_evaluate.mjs",
	"browser_console.mjs",
	"browser_network.mjs",
	"browser_transport.mjs",
}

const (
	bridgeConnectTimeout   = 12 * time.Second
	defaultActionTimeoutMS = 10_000
	maxActionTimeoutMS     = 25_000
	responseGraceMS        = 2_000
	// maxQueueWait is how long a call may wait for the single stateful bridge. A normal action may legitimately hold it
	// for up to 27 seconds, so a shorter admission window would fail healthy concurrent page activity.
	maxQueueWait       = 30 * time.Second
	maxStderrBytes     = 8 * 1024
	maxBridgeLineBytes = 64 << 20
)

// BridgeErrorKind classifies a bridge failure.
type BridgeErrorKind int

const (
	BridgeErrNodeNotFound BridgeErrorKind = iota + 1
	BridgeErrSpawn
	BridgeErrIO
	BridgeErrJSON
	BridgeErrResponseTimeout
	BridgeErrConnectTimeout
	BridgeErrBusy
	BridgeErrActionTimeout
	BridgeErrBridge
)

// BridgeError is a bridge failure. Its message matches the Rust PlaywrightError text, which the MCP error payloads
// classify by substring.
type BridgeError struct {
	Kind    BridgeErrorKind
	Message string
}

func (e *BridgeError) Error() string { return e.Message }

func bridgeMsg(message string) *BridgeError {
	return &BridgeError{Kind: BridgeErrBridge, Message: "playwright bridge error: " + message}
}

// Bridge is the Playwright bridge of one session: a Node process running playwright_bridge.mjs against the session's
// Chrome CDP port. It serves one request at a time over line-delimited JSON on stdin and stdout.
type Bridge struct {
	cdpPort int
	// slot admits one call at a time. The bridge is stateful and serialized.
	slot   chan struct{}
	queued atomic.Int64
	// busyUntil is the deadline (Unix nanoseconds) of the call holding slot, or 0 when none holds it. Health reads it
	// without slot, so a call still within its deadline is not reported as a dead bridge.
	busyUntil atomic.Int64
	// healthMu guards probe. Health takes slot for its probe under it, so a check that overlaps the probe finds it and
	// waits for its result instead of reading the bridge as busy.
	healthMu sync.Mutex
	// probe is the idle health probe in flight, or nil.
	probe *healthProbe
	// process is guarded by slot.
	process *bridgeProcess
	// exited is process.exited, copied here at connect: Exited reads it without slot.
	exited <-chan struct{}
}

type bridgeProcess struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	lines <-chan string
	done  chan struct{}
	// exited is closed once the bridge can no longer answer: it was stopped, or its output ended (the process exited).
	exited   chan struct{}
	exitOnce sync.Once
	stderr   *tailBuffer
	scripts  string
	nextID   int64
	// pendingWrite is the write of a probe that outlived its deadline while the stdin pipe was full. No new probe is
	// written until it completes. Guarded by slot.
	pendingWrite chan error
	stopped      sync.Once
}

// ConnectBridge starts the bridge for the Chrome instance on cdpPort and completes the contract handshake. It reads the
// environment of this process, which is the sidecar's own; a runtime that owns its configuration uses ConnectBridgeWithEnv.
func ConnectBridge(cdpPort int, proxy *infrabrowser.ProxyAuth) (*Bridge, error) {
	return ConnectBridgeWithEnv(bridgeChromeEnv(), cdpPort, proxy)
}

// ConnectBridgeWithEnv is ConnectBridge with the Node and bridge-script environment given by the caller. Nothing else
// is read from the process environment, so a runtime resolves its bridge from its own configuration.
func ConnectBridgeWithEnv(env infrabrowser.ChromeEnv, cdpPort int, proxy *infrabrowser.ProxyAuth) (*Bridge, error) {
	process, err := spawnBridge(env, cdpPort, proxy)
	if err != nil {
		return nil, err
	}
	return &Bridge{cdpPort: cdpPort, slot: make(chan struct{}, 1), process: process, exited: process.exited}, nil
}

func bridgeChromeEnv() infrabrowser.ChromeEnv {
	return chromeEnv()
}

func spawnBridge(env infrabrowser.ChromeEnv, cdpPort int, proxy *infrabrowser.ProxyAuth) (*bridgeProcess, error) {
	node, err := infrabrowser.NodeBinary(env)
	if err != nil {
		return nil, &BridgeError{Kind: BridgeErrNodeNotFound, Message: "node executable not found"}
	}
	scripts, err := os.MkdirTemp(env.PlainPath(env.TempDir), "xsec-browser-bridge-")
	if err != nil {
		return nil, &BridgeError{Kind: BridgeErrIO, Message: "playwright bridge io: " + err.Error()}
	}
	if err := writeBridgeScripts(env, scripts); err != nil {
		os.RemoveAll(scripts)
		return nil, &BridgeError{Kind: BridgeErrSpawn, Message: "playwright bridge spawn failed: " + err.Error()}
	}
	args := []string{filepath.Join(scripts, "playwright_bridge.mjs"), fmt.Sprintf("http://127.0.0.1:%d", cdpPort)}
	cmd, err := infrabrowser.ChromeCommandWithArgs(context.Background(), env, node, args)
	if err != nil {
		os.RemoveAll(scripts)
		return nil, &BridgeError{Kind: BridgeErrSpawn, Message: "playwright bridge spawn failed: " + err.Error()}
	}
	if root, ok := infrabrowser.NodeModuleRootFor(env, "playwright-core"); ok {
		cmd.Dir = root
		cmd.Env = append(cmd.Env, "XSEC_NODE_MODULE_ROOT="+root)
	}
	if proxy != nil {
		cmd.Env = append(cmd.Env,
			"XSEC_PROXY_AUTH_USERNAME="+proxy.Username,
			"XSEC_PROXY_AUTH_PASSWORD="+proxy.Password,
		)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(scripts)
		return nil, &BridgeError{Kind: BridgeErrSpawn, Message: "missing bridge stdin"}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		os.RemoveAll(scripts)
		return nil, &BridgeError{Kind: BridgeErrSpawn, Message: "missing bridge stdout"}
	}
	stderr := &tailBuffer{limit: maxStderrBytes}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		os.RemoveAll(scripts)
		return nil, &BridgeError{Kind: BridgeErrSpawn, Message: "playwright bridge spawn failed: " + err.Error()}
	}
	lines := make(chan string, 16)
	done := make(chan struct{})
	process := &bridgeProcess{cmd: cmd, stdin: stdin, lines: lines, done: done, exited: make(chan struct{}),
		stderr: stderr, scripts: scripts, nextID: 1}
	go func() {
		readBridgeLines(stdout, lines, done)
		// The output ended: the process exited (or its output became unreadable), so it can no longer answer.
		process.markExited()
	}()
	if err := process.handshake(); err != nil {
		process.stop()
		os.RemoveAll(scripts)
		return nil, err
	}
	return process, nil
}

func writeBridgeScripts(env infrabrowser.ChromeEnv, dir string) error {
	for _, name := range bridgeScripts {
		embedded, err := bridgeFS.ReadFile("bridge/" + name)
		if err != nil {
			return err
		}
		source, err := infrabrowser.BridgeScriptSource(env, name, string(embedded))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// handshake asks the bridge for its config and refuses a bridge that speaks another contract version.
func (p *bridgeProcess) handshake() error {
	request, err := json.Marshal(map[string]any{"id": 0, "method": "browser_get_config", "args": map[string]any{}})
	if err != nil {
		return err
	}
	if _, err := p.stdin.Write(append(request, '\n')); err != nil {
		return &BridgeError{Kind: BridgeErrIO, Message: "playwright bridge io: " + err.Error()}
	}
	timer := time.NewTimer(bridgeConnectTimeout)
	defer timer.Stop()
	select {
	case line, ok := <-p.lines:
		if !ok {
			return bridgeMsg("bridge exited" + p.errorDetail())
		}
		value, err := decodeBridgeLine(line)
		if err != nil {
			return &BridgeError{Kind: BridgeErrJSON, Message: "playwright bridge json: " + err.Error()}
		}
		result, _ := value["result"].(map[string]any)
		if !isContractVersion(result["browser_contract_version"]) {
			return bridgeMsg("browser contract version mismatch; recreate session")
		}
		if !idIs(value["id"], 0) {
			return bridgeMsg("unexpected bridge handshake response")
		}
		if message, ok := value["error"].(string); ok {
			return bridgeMsg(message)
		}
		return nil
	case <-timer.C:
		return &BridgeError{Kind: BridgeErrConnectTimeout,
			Message: fmt.Sprintf("playwright bridge connect timed out after %d ms", bridgeConnectTimeout.Milliseconds())}
	}
}

func isContractVersion(value any) bool {
	number, ok := value.(json.Number)
	return ok && number.String() == strconv.Itoa(ContractVersion)
}

func idIs(value any, want int64) bool {
	number, ok := value.(json.Number)
	if !ok {
		return false
	}
	got, err := number.Int64()
	return err == nil && got == want
}

// decodeBridgeLine reads one response line. A line that is not a JSON object is treated as empty, so it never
// matches a request ID.
func decodeBridgeLine(line string) (map[string]any, error) {
	decoder := json.NewDecoder(strings.NewReader(line))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	object, _ := value.(map[string]any)
	if object == nil {
		return map[string]any{}, nil
	}
	return object, nil
}

func readBridgeLines(r io.Reader, out chan<- string, done <-chan struct{}) {
	defer close(out)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), maxBridgeLineBytes)
	for scanner.Scan() {
		select {
		case out <- scanner.Text():
		case <-done:
			return
		}
	}
}

func (p *bridgeProcess) errorDetail() string {
	text := strings.TrimSpace(p.stderr.String())
	if text == "" {
		return ""
	}
	return ": " + text
}

// markExited closes exited. The output reader and stop both call it, so it closes the channel only once.
func (p *bridgeProcess) markExited() { p.exitOnce.Do(func() { close(p.exited) }) }

// stop ends the process and its reader. It is safe to call more than once.
func (p *bridgeProcess) stop() {
	p.stopped.Do(func() {
		close(p.done)
		p.markExited()
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		_ = p.cmd.Wait()
	})
}

// Call runs one bridge method with args and returns its result. A result carrying page-group meta is wrapped under
// _xsec_wrapped_value with _xsec_page_group_id and _xsec_page_id beside it, as the Rust bridge did.
func (b *Bridge) Call(method string, args map[string]any) (any, error) {
	queued := b.queued.Add(1)
	timer := time.NewTimer(maxQueueWait)
	select {
	case b.slot <- struct{}{}:
		timer.Stop()
		b.queued.Add(-1)
	case <-timer.C:
		b.queued.Add(-1)
		return nil, &BridgeError{Kind: BridgeErrBusy, Message: fmt.Sprintf(
			"playwright bridge is busy after waiting %d ms; %d calls queued; retry after 250 ms", maxQueueWait.Milliseconds(), queued)}
	}
	defer func() { <-b.slot }()

	if b.process == nil {
		return nil, bridgeMsg("bridge is closed; explicitly recreate the browser session")
	}
	normalized := make(map[string]any, len(args)+1)
	for key, value := range args {
		normalized[key] = value
	}
	actionTimeoutMS := normalizedActionTimeoutMS(method, normalized)
	if _, present := normalized["timeout_ms"]; !present {
		normalized["timeout_ms"] = actionTimeoutMS
	}
	timeout := time.Duration(actionTimeoutMS+responseGraceMS) * time.Millisecond
	// Health reads this deadline without slot: inside it the call is healthy, past it the bridge is not.
	b.busyUntil.Store(time.Now().Add(timeout).UnixNano())
	defer b.busyUntil.Store(0)
	process := b.process
	id := process.nextID
	process.nextID++
	request, err := json.Marshal(map[string]any{"id": id, "method": method, "args": normalized})
	if err != nil {
		return nil, &BridgeError{Kind: BridgeErrJSON, Message: "playwright bridge json: " + err.Error()}
	}
	if err := process.inputReady(); err != nil {
		b.reset()
		return nil, err
	}
	if _, err := process.stdin.Write(append(request, '\n')); err != nil {
		b.reset()
		return nil, &BridgeError{Kind: BridgeErrIO, Message: "playwright bridge io: " + err.Error()}
	}

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case line, ok := <-process.lines:
			if !ok {
				detail := process.errorDetail()
				b.reset()
				return nil, bridgeMsg("bridge exited" + detail)
			}
			value, err := decodeBridgeLine(line)
			if err != nil {
				b.reset()
				return nil, &BridgeError{Kind: BridgeErrJSON, Message: "playwright bridge json: " + err.Error()}
			}
			if !idIs(value["id"], id) {
				continue
			}
			if message, ok := value["error"].(string); ok {
				if strings.Contains(strings.ToLower(message), "timeout") {
					return nil, &BridgeError{Kind: BridgeErrActionTimeout, Message: fmt.Sprintf(
						"playwright action timed out after %d ms: %s", actionTimeoutMS, message)}
				}
				return nil, bridgeMsg(message)
			}
			result, present := value["result"]
			if !present {
				return nil, bridgeMsg("missing result field")
			}
			if meta, ok := value["meta"].(map[string]any); ok {
				wrapped := map[string]any{"_xsec_wrapped_value": result}
				if pageGroupID, ok := meta["page_group_id"]; ok {
					wrapped["_xsec_page_group_id"] = pageGroupID
				}
				if pageID, ok := meta["page_id"]; ok {
					wrapped["_xsec_page_id"] = pageID
				}
				return wrapped, nil
			}
			return result, nil
		case <-deadline.C:
			b.reset()
			return nil, &BridgeError{Kind: BridgeErrResponseTimeout,
				Message: fmt.Sprintf("playwright bridge response timed out after %d ms", timeout.Milliseconds())}
		}
	}
}

// reset stops the process and leaves the bridge closed. Callers hold slot.
func (b *Bridge) reset() {
	if b.process != nil {
		b.process.stop()
		os.RemoveAll(b.process.scripts)
	}
	b.process = nil
}

// Close stops the bridge. It waits for an in-flight call, as the Rust lock did.
func (b *Bridge) Close() {
	b.slot <- struct{}{}
	defer func() { <-b.slot }()
	if b.process != nil {
		b.process.stop()
		os.RemoveAll(b.process.scripts)
	}
	b.process = nil
}

// Exited is closed once the bridge can no longer answer: its Node process exited, its output ended, or it was closed.
// The routes it installed go with the connection, so a navigation guard checks Exited before it trusts the bridge.
func (b *Bridge) Exited() <-chan struct{} { return b.exited }

// healthProbeTimeout bounds the idle probe Health sends: its write and any reply within it, even an error, show the
// bridge is answering.
const healthProbeTimeout = 2 * time.Second

// healthProbe is an idle probe in flight. Health calls that overlap it wait for its result instead of reading the bridge
// as busy.
type healthProbe struct {
	done chan struct{}
	err  error
}

// Health reports whether the bridge can still answer, without changing its state. A call holding the bridge is healthy
// until its own deadline passes, so a long navigation is not called dead, and Health never waits behind it. An idle
// bridge gets one browser_get_config probe, answered within healthProbeTimeout. A probe that gets no answer leaves the
// bridge alone; the next call's own deadline resets it. Calls that overlap a probe share its result.
func (b *Bridge) Health() error {
	select {
	case <-b.exited:
		return bridgeMsg("bridge exited")
	default:
	}
	b.healthMu.Lock()
	if probe := b.probe; probe != nil {
		b.healthMu.Unlock()
		<-probe.done
		return probe.err
	}
	select {
	case b.slot <- struct{}{}:
	default:
		b.healthMu.Unlock()
		if deadline := b.busyUntil.Load(); deadline != 0 && time.Now().UnixNano() > deadline {
			return bridgeMsg("bridge call is past its deadline")
		}
		return nil
	}
	if b.process == nil {
		b.healthMu.Unlock()
		<-b.slot
		return bridgeMsg("bridge is closed; explicitly recreate the browser session")
	}
	probe := &healthProbe{done: make(chan struct{})}
	b.probe = probe
	process := b.process
	b.healthMu.Unlock()

	probe.err = probeBridge(process)

	b.healthMu.Lock()
	b.probe = nil
	<-b.slot
	b.healthMu.Unlock()
	close(probe.done)
	return probe.err
}

// probeBridge sends one browser_get_config to the bridge and waits up to healthProbeTimeout for its reply, the write
// included: a bridge that stopped reading its input must not hold the check. A write still blocked when the probe gives
// up stays pending, and nothing else is written behind it until it returns. The caller holds the slot. Replies to other
// ids are skipped, as Call skips them.
func probeBridge(process *bridgeProcess) error {
	if err := process.inputReady(); err != nil {
		return err
	}
	id := process.nextID
	process.nextID++
	request, err := json.Marshal(map[string]any{"id": id, "method": "browser_get_config", "args": map[string]any{}})
	if err != nil {
		return &BridgeError{Kind: BridgeErrJSON, Message: "playwright bridge json: " + err.Error()}
	}
	timer := time.NewTimer(healthProbeTimeout)
	defer timer.Stop()
	written := make(chan error, 1)
	go func() {
		_, err := process.stdin.Write(append(request, '\n'))
		written <- err
	}()
	select {
	case err := <-written:
		if err != nil {
			return &BridgeError{Kind: BridgeErrIO, Message: "playwright bridge io: " + err.Error()}
		}
	case <-timer.C:
		process.pendingWrite = written
		return probeUnanswered()
	}
	for {
		select {
		case line, ok := <-process.lines:
			if !ok {
				return bridgeMsg("bridge exited" + process.errorDetail())
			}
			value, err := decodeBridgeLine(line)
			if err != nil {
				return &BridgeError{Kind: BridgeErrJSON, Message: "playwright bridge json: " + err.Error()}
			}
			if idIs(value["id"], id) {
				return nil
			}
		case <-timer.C:
			return probeUnanswered()
		}
	}
}

// probeUnanswered is the error of an idle probe that got no reply within healthProbeTimeout.
func probeUnanswered() error {
	return bridgeMsg(fmt.Sprintf("bridge did not answer a browser_get_config probe within %d ms while idle",
		healthProbeTimeout.Milliseconds()))
}

// inputReady says whether a request may be written to the bridge now. While an earlier probe's write is still blocked,
// nothing new is written behind it; once it has returned, its error (if any) is reported. The caller holds the slot.
func (p *bridgeProcess) inputReady() error {
	if p.pendingWrite == nil {
		return nil
	}
	select {
	case err := <-p.pendingWrite:
		p.pendingWrite = nil
		if err != nil {
			return &BridgeError{Kind: BridgeErrIO, Message: "playwright bridge io: " + err.Error()}
		}
		return nil
	default:
		return &BridgeError{Kind: BridgeErrIO,
			Message: "playwright bridge is not reading its input; an earlier health probe is still waiting to be written"}
	}
}

// CloseChecked stops the bridge and removes its scripts, reporting a failed removal.
func (b *Bridge) CloseChecked() error {
	b.slot <- struct{}{}
	defer func() { <-b.slot }()
	if b.process == nil {
		return nil
	}
	b.process.stop()
	scripts := b.process.scripts
	b.process = nil
	if err := os.RemoveAll(scripts); err != nil {
		return fmt.Errorf("bridge script cleanup %s: %w", scripts, err)
	}
	return nil
}

// normalizedActionTimeoutMS is the action deadline for one call, clamped to 100..25000 ms. The fallback depends on
// the method, and a wait's own duration can raise it up to the default.
func normalizedActionTimeoutMS(method string, args map[string]any) uint64 {
	fallback := uint64(defaultActionTimeoutMS)
	switch method {
	case "browser_navigate", "browser_take_screenshot":
		fallback = 15_000
	case "browser_wait", "browser_wait_for":
		if seconds, ok := asFloat(args["time"]); ok {
			millis := math.Ceil(seconds * 1000)
			if millis < 0 {
				millis = 0
			}
			fallback = uint64(millis)
		}
		if fallback < defaultActionTimeoutMS {
			fallback = defaultActionTimeoutMS
		}
	}
	candidate, present := args["timeout_ms"]
	if !present {
		candidate, present = args["timeout"]
	}
	value := fallback
	if present {
		if parsed, ok := jsonUint(candidate); ok {
			value = parsed
		}
	}
	return min(max(value, 100), maxActionTimeoutMS)
}

// jsonUint reads a non-negative integer JSON value as serde's as_u64 does.
func jsonUint(value any) (uint64, bool) {
	switch v := value.(type) {
	case json.Number:
		parsed, err := strconv.ParseUint(v.String(), 10, 64)
		return parsed, err == nil
	case uint64:
		return v, true
	case int64:
		return uint64(v), v >= 0
	case int:
		return uint64(v), v >= 0
	}
	return 0, false
}

// tailBuffer keeps the last limit bytes of the bridge's stderr.
type tailBuffer struct {
	mu    sync.Mutex
	limit int
	data  []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, p...)
	if len(t.data) > t.limit {
		t.data = bytes.Clone(t.data[len(t.data)-t.limit:])
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.data)
}
