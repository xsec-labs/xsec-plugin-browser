package browser

import (
	"context"
	"encoding/json"
	"fmt"

	mcpsdk "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/mcpsdk"
)

// unpublishedToolTransport wraps the production transport. A tools/call naming a tool the contract does not publish is
// answered here with the tool error the Rust sidecar returned, such as contract_upgrade_required for retired names. The
// SDK would otherwise answer with a protocol error.
type unpublishedToolTransport struct {
	inner  mcpsdk.Transport
	server *Server
}

func (t unpublishedToolTransport) Connect(ctx context.Context) (mcpsdk.Connection, error) {
	connection, err := t.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &unpublishedToolConnection{Connection: connection, server: t.server}, nil
}

// unpublishedToolConnection answers unpublished tool calls itself and passes every other message to the SDK.
type unpublishedToolConnection struct {
	mcpsdk.Connection
	server *Server
}

func (c *unpublishedToolConnection) Read(ctx context.Context) (mcpsdk.JSONRPCMessage, error) {
	for {
		message, err := c.Connection.Read(ctx)
		if err != nil {
			return nil, err
		}
		request, ok := message.(*mcpsdk.JSONRPCRequest)
		if !ok || request.Method != "tools/call" || !request.ID.IsValid() {
			return message, nil
		}
		response, answered := c.server.answerUnpublished(request)
		if !answered {
			return message, nil
		}
		if err := c.Connection.Write(ctx, response); err != nil {
			return nil, err
		}
	}
}

// answerUnpublished builds the reply to a tools/call for a name the server does not publish. It reports false for a
// published name or a request it cannot read, and those go to the SDK.
func (s *Server) answerUnpublished(request *mcpsdk.JSONRPCRequest) (*mcpsdk.JSONRPCResponse, bool) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(request.Params, &params); err != nil || s.tools[params.Name] {
		return nil, false
	}
	args, _ := decodeToolArguments(params.Arguments)
	failure := ValidateTool(params.Name, args)
	if failure == nil {
		failure = fmt.Errorf("unknown browser tool: %s", params.Name)
	}
	result, err := callErrorResult(newUUID(), params.Name, failure)
	if err != nil {
		return nil, false
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, false
	}
	return &mcpsdk.JSONRPCResponse{ID: request.ID, Result: raw}, true
}
