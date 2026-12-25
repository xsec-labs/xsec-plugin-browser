package hostsdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidEndpoint(t *testing.T) {
	if !ValidEndpoint("http://127.0.0.1:43123/plugin-host-rpc") {
		t.Fatal("expected loopback Host RPC endpoint to be valid")
	}
	invalid := []string{
		"",
		"https://127.0.0.1:43123/plugin-host-rpc",
		"http://localhost:43123/plugin-host-rpc",
		"http://10.0.0.2:43123/plugin-host-rpc",
		"http://127.0.0.1:0/plugin-host-rpc",
		"http://127.0.0.1:99999/plugin-host-rpc",
		"http://127.0.0.1:43123/other",
		"http://127.0.0.1:43123/plugin-host-rpc?x=1",
		"http://127.0.0.1:43123/plugin-host-rpc#frag",
		"http://user:pass@127.0.0.1:43123/plugin-host-rpc",
	}
	for _, raw := range invalid {
		if ValidEndpoint(raw) {
			t.Errorf("ValidEndpoint(%q) = true, want false", raw)
		}
	}
}

func TestConfigFromEnv(t *testing.T) {
	t.Setenv(EnvRPCURL, "")
	t.Setenv(EnvLegacyRPCEndpoint, "")
	t.Setenv(EnvRPCToken, "")
	if _, err := ConfigFromEnv(); err == nil {
		t.Fatal("expected error when no endpoint env var is set")
	}
	t.Setenv(EnvLegacyRPCEndpoint, "http://127.0.0.1:45555/plugin-host-rpc")
	t.Setenv(EnvRPCToken, "tok-legacy")
	cfg, err := ConfigFromEnv()
	if err != nil {
		t.Fatalf("ConfigFromEnv legacy: %v", err)
	}
	if cfg.Endpoint != "http://127.0.0.1:45555/plugin-host-rpc" || cfg.Token != "tok-legacy" {
		t.Fatalf("unexpected legacy config: %+v", cfg)
	}
	t.Setenv(EnvRPCURL, "http://127.0.0.1:46666/plugin-host-rpc")
	cfg, err = ConfigFromEnv()
	if err != nil {
		t.Fatalf("ConfigFromEnv primary: %v", err)
	}
	if cfg.Endpoint != "http://127.0.0.1:46666/plugin-host-rpc" {
		t.Fatalf("expected primary env var to win, got %q", cfg.Endpoint)
	}
}

func startLoopbackRPCServer(t *testing.T, handler func(method string, params map[string]any, auth string) (any, *RPCError)) (*httptest.Server, *Client) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != HostRPCPath {
			http.NotFound(w, r)
			return
		}
		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, rpcErr := handler(req.Method, req.Params, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rpcErr != nil {
			resp["error"] = rpcErr
		} else {
			resp["result"] = res
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	client, err := New(Config{Endpoint: srv.URL + HostRPCPath, Token: "default-token"})
	if err != nil {
		t.Fatalf("New client: %v", err)
	}
	return srv, client
}

func TestCoreMethodsLoopback(t *testing.T) {
	_, client := startLoopbackRPCServer(t, func(method string, params map[string]any, auth string) (any, *RPCError) {
		if !strings.HasPrefix(auth, "Bearer ") {
			return nil, &RPCError{Code: -32001, Message: "missing bearer"}
		}
		switch method {
		case "host.context.resolve":
			return map[string]any{"pluginId": "com.xsec.demo", "projectId": "proj-1", "role": "parent"}, nil
		case "host.config.get":
			return map[string]any{"key": params["key"], "found": true, "value": "v1"}, nil
		case "host.config.getMany":
			return map[string]any{"values": map[string]any{"k1": 1, "k2": "two"}}, nil
		case "host.config.set":
			return map[string]any{"ok": true}, nil
		case "host.secrets.status":
			return map[string]any{"slots": []map[string]any{{"slot": "api_key", "configured": true}}}, nil
		case "host.project.assets.import":
			return map[string]any{"imported": 2, "updated": 1, "skipped": 0}, nil
		case "host.project.evidence.create":
			return map[string]any{"id": "ev-1", "title": params["title"], "kind": params["kind"]}, nil
		case "host.project.outcomes.upsert":
			return map[string]any{"upserted": 1, "ids": []string{"out-1"}}, nil
		default:
			return nil, &RPCError{Code: -32601, Message: "unknown method: " + method}
		}
	})
	ctx := context.Background()
	hctx, err := client.ContextResolve(ctx, "ctx-token", "demo_tool")
	if err != nil || hctx.ProjectID != "proj-1" || hctx.Role != "parent" {
		t.Fatalf("ContextResolve = (%+v, %v)", hctx, err)
	}
	val, err := client.ConfigGet(ctx, "k1")
	if err != nil || !val.Found || string(val.Value) != `"v1"` {
		t.Fatalf("ConfigGet = (%+v, %v)", val, err)
	}
	many, err := client.ConfigGetMany(ctx, []string{"k1", "k2"})
	if err != nil || len(many) != 2 {
		t.Fatalf("ConfigGetMany = (%+v, %v)", many, err)
	}
	if err := client.ConfigSet(ctx, "k1", "v2"); err != nil {
		t.Fatalf("ConfigSet: %v", err)
	}
	slots, err := client.SecretsStatus(ctx, []string{"api_key"})
	if err != nil || len(slots) != 1 || !slots[0].Configured {
		t.Fatalf("SecretsStatus = (%+v, %v)", slots, err)
	}
	imp, err := client.ProjectAssetsImport(ctx, ProjectAssetsImportRequest{Assets: []map[string]any{{"host": "a.example"}}})
	if err != nil || imp.Imported != 2 || imp.Updated != 1 {
		t.Fatalf("ProjectAssetsImport = (%+v, %v)", imp, err)
	}
	ev, err := client.EvidenceCreate(ctx, EvidenceCreateRequest{Title: "PoC", Kind: "http"})
	if err != nil || ev.ID != "ev-1" {
		t.Fatalf("EvidenceCreate = (%+v, %v)", ev, err)
	}
	up, err := client.OutcomesUpsert(ctx, OutcomesUpsertRequest{Kind: "finding", Items: []map[string]any{{"title": "XSS"}}})
	if err != nil || up.Upserted != 1 || len(up.IDs) != 1 {
		t.Fatalf("OutcomesUpsert = (%+v, %v)", up, err)
	}
}

func TestOpsMethodsLoopback(t *testing.T) {
	_, client := startLoopbackRPCServer(t, func(method string, params map[string]any, _ string) (any, *RPCError) {
		switch method {
		case "host.subagents.list":
			return map[string]any{"subagents": []map[string]any{{"id": "sub-1", "status": "running"}}}, nil
		case "host.subagents.dispatch":
			return map[string]any{"id": "sub-2", "status": "queued", "label": params["label"]}, nil
		case "host.batch.advance":
			return map[string]any{"batchId": params["batchId"], "status": "advanced"}, nil
		case "host.approvals.request":
			return map[string]any{"approvalId": "apr-1", "status": "approved"}, nil
		case "host.terminal.open":
			return map[string]any{"terminalId": "term-1", "state": "running"}, nil
		case "host.terminal.read":
			return map[string]any{"data": "ok\n", "nextCursor": 3, "state": "running"}, nil
		case "host.terminal.write", "host.terminal.resize", "host.terminal.close",
			"host.browser.session.close", "host.debug.session.stop":
			return map[string]any{"ok": true}, nil
		case "host.browser.session.allocate", "host.browser.session.get":
			return map[string]any{"browserSessionId": "br-1", "cdpPort": 9222, "state": "active"}, nil
		case "host.debug.session.start", "host.debug.session.command", "host.debug.snapshot":
			return map[string]any{"sessionId": "dbg-1", "state": "paused"}, nil
		default:
			return nil, &RPCError{Code: -32601, Message: "unknown method: " + method}
		}
	})
	ctx := context.Background()
	subs, err := client.SubagentList(ctx, SubagentListRequest{})
	if err != nil || len(subs) != 1 || subs[0].ID != "sub-1" {
		t.Fatalf("SubagentList = (%+v, %v)", subs, err)
	}
	sub, err := client.SubagentDispatch(ctx, SubagentDispatchRequest{Label: "scan", Prompt: "run"})
	if err != nil || sub.ID != "sub-2" {
		t.Fatalf("SubagentDispatch = (%+v, %v)", sub, err)
	}
	batch, err := client.BatchAdvance(ctx, BatchAdvanceRequest{BatchID: "b-1", Action: "next"})
	if err != nil || batch.Status != "advanced" {
		t.Fatalf("BatchAdvance = (%+v, %v)", batch, err)
	}
	apr, err := client.ApprovalsRequest(ctx, ApprovalRequest{Action: "exec", Summary: "run command"})
	if err != nil || apr.Status != "approved" {
		t.Fatalf("ApprovalsRequest = (%+v, %v)", apr, err)
	}
	term, err := client.TerminalOpen(ctx, TerminalOpenRequest{Cols: 80, Rows: 24})
	if err != nil || term.TerminalID != "term-1" {
		t.Fatalf("TerminalOpen = (%+v, %v)", term, err)
	}
	if err := client.TerminalWrite(ctx, TerminalWriteRequest{TerminalID: "term-1", Data: "id\n"}); err != nil {
		t.Fatalf("TerminalWrite: %v", err)
	}
	if err := client.TerminalResize(ctx, TerminalResizeRequest{TerminalID: "term-1", Cols: 100, Rows: 30}); err != nil {
		t.Fatalf("TerminalResize: %v", err)
	}
	rd, err := client.TerminalRead(ctx, TerminalReadRequest{TerminalID: "term-1"})
	if err != nil || rd.Data != "ok\n" {
		t.Fatalf("TerminalRead = (%+v, %v)", rd, err)
	}
	if err := client.TerminalClose(ctx, "", "term-1"); err != nil {
		t.Fatalf("TerminalClose: %v", err)
	}
	br, err := client.BrowserAllocate(ctx, BrowserAllocateRequest{Reuse: true})
	if err != nil || br.BrowserSessionID != "br-1" {
		t.Fatalf("BrowserAllocate = (%+v, %v)", br, err)
	}
	if _, err := client.BrowserGet(ctx, "", "br-1"); err != nil {
		t.Fatalf("BrowserGet: %v", err)
	}
	if err := client.BrowserClose(ctx, "", "br-1"); err != nil {
		t.Fatalf("BrowserClose: %v", err)
	}
	if _, err := client.DebugStart(ctx, "", map[string]any{"sampleId": "s1"}); err != nil {
		t.Fatalf("DebugStart: %v", err)
	}
	if _, err := client.DebugCommand(ctx, DebugCommandRequest{SessionID: "dbg-1", Command: "continue"}); err != nil {
		t.Fatalf("DebugCommand: %v", err)
	}
	if _, err := client.DebugSnapshot(ctx, "", "dbg-1"); err != nil {
		t.Fatalf("DebugSnapshot: %v", err)
	}
	if err := client.DebugStop(ctx, "", "dbg-1"); err != nil {
		t.Fatalf("DebugStop: %v", err)
	}
}

func TestClientFailFastErrors(t *testing.T) {
	_, client := startLoopbackRPCServer(t, func(method string, _ map[string]any, _ string) (any, *RPCError) {
		return nil, &RPCError{Code: -32002, Message: "capability denied"}
	})
	_, err := client.Call(context.Background(), "host.config.get", map[string]any{"key": "a"})
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32002 {
		t.Fatalf("expected *RPCError -32002, got %v", err)
	}

	unauth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer unauth.Close()
	c2, err := New(Config{Endpoint: unauth.URL + HostRPCPath, Token: "bad"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := c2.Call(context.Background(), "host.context.resolve", nil); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected HTTP 401 error, got %v", err)
	}

	noToken, err := New(Config{Endpoint: unauth.URL + HostRPCPath})
	if err != nil {
		t.Fatalf("New noToken: %v", err)
	}
	if _, err := noToken.Call(context.Background(), "host.context.resolve", nil); err == nil {
		t.Fatal("expected error when bearer token is empty")
	}
}
