package hostsdk

import (
	"context"
	"encoding/json"
)

// SubagentSummary describes one host-managed subagent instance.
type SubagentSummary struct {
	ID           string `json:"id"`
	AssignmentID string `json:"assignmentId,omitempty"`
	Status       string `json:"status"`
	Label        string `json:"label,omitempty"`
}

// SubagentListRequest filters subagents visible in the current context.
type SubagentListRequest struct {
	Token        string `json:"-"`
	AssignmentID string `json:"assignmentId,omitempty"`
	Status       string `json:"status,omitempty"`
}

// SubagentList lists subagents via host.subagents.list.
func (c *Client) SubagentList(ctx context.Context, req SubagentListRequest) ([]SubagentSummary, error) {
	var out struct {
		Subagents []SubagentSummary `json:"subagents"`
	}
	err := c.callInto(ctx, c.resolveToken(req.Token), "host.subagents.list", req, &out)
	return out.Subagents, err
}

// SubagentDispatchRequest dispatches a subagent task through the host orchestrator.
type SubagentDispatchRequest struct {
	Token        string         `json:"-"`
	Label        string         `json:"label"`
	Prompt       string         `json:"prompt"`
	AllowedTools []string       `json:"allowedTools,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
}

// SubagentDispatch dispatches a subagent via host.subagents.dispatch.
func (c *Client) SubagentDispatch(ctx context.Context, req SubagentDispatchRequest) (SubagentSummary, error) {
	var out SubagentSummary
	err := c.callInto(ctx, c.resolveToken(req.Token), "host.subagents.dispatch", req, &out)
	return out, err
}

// BatchAdvanceRequest advances one lane or stage of a host-managed batch execution.
type BatchAdvanceRequest struct {
	Token   string         `json:"-"`
	BatchID string         `json:"batchId"`
	LaneID  string         `json:"laneId,omitempty"`
	Action  string         `json:"action"`
	Payload map[string]any `json:"payload,omitempty"`
}

// BatchAdvanceResult reports the resulting batch state after advancing.
type BatchAdvanceResult struct {
	BatchID string          `json:"batchId"`
	Status  string          `json:"status"`
	Detail  json.RawMessage `json:"detail,omitempty"`
}

// BatchAdvance advances a batch via host.batch.advance.
func (c *Client) BatchAdvance(ctx context.Context, req BatchAdvanceRequest) (BatchAdvanceResult, error) {
	var out BatchAdvanceResult
	err := c.callInto(ctx, c.resolveToken(req.Token), "host.batch.advance", req, &out)
	return out, err
}

// ApprovalRequest submits a high-risk action to Desktop's approval pipeline.
type ApprovalRequest struct {
	Token    string         `json:"-"`
	Action   string         `json:"action"`
	Summary  string         `json:"summary"`
	Resource string         `json:"resource,omitempty"`
	Details  map[string]any `json:"details,omitempty"`
}

// ApprovalDecision is returned by host.approvals.request.
type ApprovalDecision struct {
	ApprovalID string `json:"approvalId"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
}

// ApprovalsRequest requests user approval via host.approvals.request.
func (c *Client) ApprovalsRequest(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error) {
	var out ApprovalDecision
	err := c.callInto(ctx, c.resolveToken(req.Token), "host.approvals.request", req, &out)
	return out, err
}

// TerminalOpenRequest opens a host-managed session PTY.
type TerminalOpenRequest struct {
	Token     string `json:"-"`
	CWD       string `json:"cwd,omitempty"`
	ProfileID string `json:"profileId,omitempty"`
	Cols      int    `json:"cols,omitempty"`
	Rows      int    `json:"rows,omitempty"`
}

// TerminalHandle describes a host-managed PTY session.
type TerminalHandle struct {
	TerminalID string `json:"terminalId"`
	SessionID  string `json:"sessionId,omitempty"`
	CWD        string `json:"cwd,omitempty"`
	State      string `json:"state,omitempty"`
}

// TerminalReadRequest reads buffered PTY output from a cursor.
type TerminalReadRequest struct {
	Token      string `json:"-"`
	TerminalID string `json:"terminalId"`
	Cursor     int64  `json:"cursor,omitempty"`
	MaxBytes   int    `json:"maxBytes,omitempty"`
	WaitMS     int    `json:"waitMs,omitempty"`
}

// TerminalReadResult is returned by host.terminal.read.
type TerminalReadResult struct {
	Data         string `json:"data"`
	NextCursor   int64  `json:"nextCursor"`
	OldestCursor int64  `json:"oldestCursor"`
	HasMore      bool   `json:"hasMore"`
	State        string `json:"state"`
}

// TerminalWriteRequest writes input bytes to a PTY.
type TerminalWriteRequest struct {
	Token      string `json:"-"`
	TerminalID string `json:"terminalId"`
	Data       string `json:"data"`
}

// TerminalResizeRequest resizes a PTY grid.
type TerminalResizeRequest struct {
	Token      string `json:"-"`
	TerminalID string `json:"terminalId"`
	Cols       int    `json:"cols"`
	Rows       int    `json:"rows"`
}

// TerminalOpen opens a PTY via host.terminal.open.
func (c *Client) TerminalOpen(ctx context.Context, req TerminalOpenRequest) (TerminalHandle, error) {
	var out TerminalHandle
	err := c.callInto(ctx, c.resolveToken(req.Token), "host.terminal.open", req, &out)
	return out, err
}

// TerminalRead reads PTY output via host.terminal.read.
func (c *Client) TerminalRead(ctx context.Context, req TerminalReadRequest) (TerminalReadResult, error) {
	var out TerminalReadResult
	err := c.callInto(ctx, c.resolveToken(req.Token), "host.terminal.read", req, &out)
	return out, err
}

// TerminalWrite writes PTY input via host.terminal.write.
func (c *Client) TerminalWrite(ctx context.Context, req TerminalWriteRequest) error {
	_, err := c.CallWithToken(ctx, c.resolveToken(req.Token), "host.terminal.write", req)
	return err
}

// TerminalResize resizes a PTY via host.terminal.resize.
func (c *Client) TerminalResize(ctx context.Context, req TerminalResizeRequest) error {
	_, err := c.CallWithToken(ctx, c.resolveToken(req.Token), "host.terminal.resize", req)
	return err
}

// TerminalClose closes a PTY via host.terminal.close.
func (c *Client) TerminalClose(ctx context.Context, token, terminalID string) error {
	_, err := c.CallWithToken(ctx, c.resolveToken(token), "host.terminal.close", map[string]any{"terminalId": terminalID})
	return err
}

// BrowserAllocateRequest allocates or attaches a host-managed browser session.
type BrowserAllocateRequest struct {
	Token          string `json:"-"`
	BridgeEndpoint string `json:"bridgeEndpoint,omitempty"`
	BridgeSecret   string `json:"bridgeSecret,omitempty"`
	Reuse          bool   `json:"reuse,omitempty"`
}

// BrowserSession describes a host-managed browser session.
type BrowserSession struct {
	BrowserSessionID string `json:"browserSessionId"`
	CDPPort          int    `json:"cdpPort,omitempty"`
	ProxyURL         string `json:"proxyUrl,omitempty"`
	State            string `json:"state,omitempty"`
}

// BrowserAllocate allocates a browser session via host.browser.session.allocate.
func (c *Client) BrowserAllocate(ctx context.Context, req BrowserAllocateRequest) (BrowserSession, error) {
	var out BrowserSession
	err := c.callInto(ctx, c.resolveToken(req.Token), "host.browser.session.allocate", req, &out)
	return out, err
}

// BrowserGet fetches browser session metadata via host.browser.session.get.
func (c *Client) BrowserGet(ctx context.Context, token, browserSessionID string) (BrowserSession, error) {
	var out BrowserSession
	err := c.callInto(ctx, c.resolveToken(token), "host.browser.session.get", map[string]any{"browserSessionId": browserSessionID}, &out)
	return out, err
}

// BrowserClose closes a browser session via host.browser.session.close.
func (c *Client) BrowserClose(ctx context.Context, token, browserSessionID string) error {
	_, err := c.CallWithToken(ctx, c.resolveToken(token), "host.browser.session.close", map[string]any{"browserSessionId": browserSessionID})
	return err
}

// DebugCommandRequest sends a DAP or debugger command via host.debug.session.command.
type DebugCommandRequest struct {
	Token     string         `json:"-"`
	SessionID string         `json:"sessionId"`
	Command   string         `json:"command"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// DebugStart starts a host-managed debug session via host.debug.session.start.
func (c *Client) DebugStart(ctx context.Context, token string, params map[string]any) (json.RawMessage, error) {
	return c.CallWithToken(ctx, c.resolveToken(token), "host.debug.session.start", params)
}

// DebugStop stops a host-managed debug session via host.debug.session.stop.
func (c *Client) DebugStop(ctx context.Context, token, sessionID string) error {
	_, err := c.CallWithToken(ctx, c.resolveToken(token), "host.debug.session.stop", map[string]any{"sessionId": sessionID})
	return err
}

// DebugCommand executes a debugger command via host.debug.session.command.
func (c *Client) DebugCommand(ctx context.Context, req DebugCommandRequest) (json.RawMessage, error) {
	return c.CallWithToken(ctx, c.resolveToken(req.Token), "host.debug.session.command", req)
}

// DebugSnapshot fetches a debugger state snapshot via host.debug.snapshot.
func (c *Client) DebugSnapshot(ctx context.Context, token, sessionID string) (json.RawMessage, error) {
	return c.CallWithToken(ctx, c.resolveToken(token), "host.debug.snapshot", map[string]any{"sessionId": sessionID})
}
