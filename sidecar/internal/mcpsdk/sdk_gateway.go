package mcpsdk

import (
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Type aliases over github.com/modelcontextprotocol/go-sdk so sidecar packages
// share a single gateway surface.
type (
	StdioServer      = sdk.Server
	StdioToolHandler = sdk.ToolHandler
	StdioTransport   = sdk.StdioTransport

	Transport  = sdk.Transport
	Connection = sdk.Connection

	Tool            = sdk.Tool
	ToolAnnotations = sdk.ToolAnnotations
	Content         = sdk.Content
	TextContent     = sdk.TextContent
	CallToolRequest = sdk.CallToolRequest
	CallToolResult  = sdk.CallToolResult

	Implementation                    = sdk.Implementation
	ServerOptions                     = sdk.ServerOptions
	ServerCapabilities                = sdk.ServerCapabilities
	ToolCapabilities                  = sdk.ToolCapabilities
	ResourceCapabilities              = sdk.ResourceCapabilities
	SubscribeRequest                  = sdk.SubscribeRequest
	UnsubscribeRequest                = sdk.UnsubscribeRequest
	ResourceUpdatedNotificationParams = sdk.ResourceUpdatedNotificationParams

	JSONRPCMessage  = jsonrpc.Message
	JSONRPCRequest  = jsonrpc.Request
	JSONRPCResponse = jsonrpc.Response
	JSONRPCError    = jsonrpc.Error
)

const (
	JSONRPCCodeInvalidParams  = jsonrpc.CodeInvalidParams
	JSONRPCCodeInvalidRequest = jsonrpc.CodeInvalidRequest
	JSONRPCCodeInternalError  = jsonrpc.CodeInternalError
)

// NewStdioServer is go-sdk's NewServer.
func NewStdioServer(implementation *Implementation, options *ServerOptions) *StdioServer {
	return sdk.NewServer(implementation, options)
}
