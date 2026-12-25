package hostsdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
)

// RPCError represents a JSON-RPC 2.0 error returned by the Desktop Host.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error implements error.
func (e *RPCError) Error() string {
	return fmt.Sprintf("host rpc error %d: %s", e.Code, e.Message)
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *RPCError       `json:"error"`
}

// Client invokes generic Host SDK v2 methods over Desktop's loopback /plugin-host-rpc endpoint.
type Client struct {
	endpoint   string
	token      string
	httpClient *http.Client
	nextID     atomic.Int64
}

// New constructs a Client with explicit configuration.
func New(cfg Config) (*Client, error) {
	validated, err := validateConfig(cfg)
	if err != nil {
		return nil, err
	}
	httpClient := validated.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: validated.Timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &Client{
		endpoint:   validated.Endpoint,
		token:      validated.Token,
		httpClient: httpClient,
	}, nil
}

// NewFromEnv constructs a Client from process environment variables.
func NewFromEnv() (*Client, error) {
	cfg, err := ConfigFromEnv()
	if err != nil {
		return nil, err
	}
	return New(cfg)
}

// Endpoint returns the validated loopback Host RPC URL.
func (c *Client) Endpoint() string {
	return c.endpoint
}

// Call invokes a Host RPC method using the client's configured default bearer token.
func (c *Client) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.CallWithToken(ctx, c.token, method, params)
}

// CallWithToken invokes a Host RPC method using an explicit per-call bearer token.
func (c *Client) CallWithToken(ctx context.Context, token, method string, params any) (json.RawMessage, error) {
	bearer := strings.TrimSpace(token)
	if bearer == "" {
		return nil, errors.New("hostsdk: bearer token is required")
	}
	if strings.TrimSpace(method) == "" {
		return nil, errors.New("hostsdk: method name is required")
	}
	reqBody, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      c.nextID.Add(1),
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return nil, fmt.Errorf("hostsdk: marshal %s request: %w", method, err)
	}
	return c.doRequest(ctx, bearer, method, reqBody)
}

func (c *Client) doRequest(ctx context.Context, bearer, method string, body []byte) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("hostsdk: build %s request: %w", method, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("hostsdk: %s transport error: %w", method, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("hostsdk: read %s response: %w", method, err)
	}
	if len(raw) > MaxResponseBytes {
		return nil, fmt.Errorf("hostsdk: %s response exceeds %d bytes", method, MaxResponseBytes)
	}
	return decodeRPCResponse(method, resp.StatusCode, raw)
}

func decodeRPCResponse(method string, status int, raw []byte) (json.RawMessage, error) {
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		msg := strings.TrimSpace(string(raw))
		if msg == "" {
			msg = http.StatusText(status)
		}
		return nil, fmt.Errorf("hostsdk: %s failed with HTTP %d: %s", method, status, msg)
	}
	var env rpcResponse
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("hostsdk: invalid JSON response for %s: %w", method, err)
	}
	if env.Error != nil {
		return nil, env.Error
	}
	return env.Result, nil
}

func (c *Client) callInto(ctx context.Context, token, method string, params, out any) error {
	raw, err := c.CallWithToken(ctx, token, method, params)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if len(raw) == 0 || string(raw) == "null" {
		return fmt.Errorf("hostsdk: %s returned empty result", method)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("hostsdk: decode %s result: %w", method, err)
	}
	return nil
}

func (c *Client) resolveToken(override string) string {
	if trimmed := strings.TrimSpace(override); trimmed != "" {
		return trimmed
	}
	return c.token
}
