package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/hostroute"
)

const (
	contextHandleMetaKey = "com.xsec.desktop/contextHandle"
	// AuthorizationTimeout bounds the Host calls that gate a browser action before any resource is touched.
	AuthorizationTimeout = 10 * time.Second
	// hostRequestTimeout bounds one Host RPC. Create calls run on a detached context, so without this bound a hung
	// Host would hold the create slot indefinitely.
	hostRequestTimeout   = 60 * time.Second
	maxHostResponseBytes = 32 << 20
)

// ErrAuthorizationCancelled and ErrAuthorizationTimedOut are the two ways an authorization wait ends early.
var (
	ErrAuthorizationCancelled = errors.New("browser request cancelled during authorization")
	ErrAuthorizationTimedOut  = errors.New("browser authorization timed out")
)

// AwaitAuthorization runs a resource-free authorization step. A cancelled request wins over the result; a timeout
// yields ErrAuthorizationTimedOut. Only authorization belongs here: dropping a resource mutation could lose its
// result and the identifiers the cleanup path needs.
func AwaitAuthorization[T any](ctx context.Context, timeout time.Duration, operation func(context.Context) (T, error)) (T, error) {
	var zero T
	authCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	value, err := operation(authCtx)
	if ctx.Err() != nil {
		return zero, ErrAuthorizationCancelled
	}
	if err != nil && errors.Is(authCtx.Err(), context.DeadlineExceeded) {
		return zero, ErrAuthorizationTimedOut
	}
	return value, err
}

// RuntimeMode is the identity authority of one sidecar process: hosted (every call is authorized by the Host) or
// standalone (no Host, no Desktop identity).
type RuntimeMode struct {
	host *HostClient
}

// StandaloneMode is the process without a Host.
func StandaloneMode() RuntimeMode {
	return RuntimeMode{}
}

// HostedMode routes authorization and session bookkeeping through host.
func HostedMode(host *HostClient) RuntimeMode {
	return RuntimeMode{host: host}
}

// ResolveRuntimeMode maps the --mode argument to a RuntimeMode. The default is hosted, which needs the Host
// endpoint; standalone ignores it.
func ResolveRuntimeMode(explicit, endpoint string, hasEndpoint bool) (RuntimeMode, error) {
	switch explicit {
	case "standalone":
		return StandaloneMode(), nil
	case "", "hosted":
		if !hasEndpoint {
			return RuntimeMode{}, errors.New("XSEC_PLUGIN_HOST_RPC_ENDPOINT is required in hosted mode")
		}
		client, err := newHostClient(endpoint)
		if err != nil {
			return RuntimeMode{}, err
		}
		return HostedMode(client), nil
	}
	return RuntimeMode{}, fmt.Errorf("unsupported browser MCP mode: %s", explicit)
}

// Name is the mode label used in session status.
func (m RuntimeMode) Name() string {
	if m.host == nil {
		return "standalone"
	}
	return "hosted"
}

// IsHosted reports whether the Host routes this process.
func (m RuntimeMode) IsHosted() bool {
	return m.host != nil
}

// HostContext is the identity the Host returns for one tool call in hosted mode.
type HostContext struct {
	AssignmentID    string   `json:"assignment_id"`
	LeaseGeneration int64    `json:"lease_generation"`
	Role            string   `json:"role"`
	AllowedTools    []string `json:"allowed_tools"`
	ArtifactSHA256  *string  `json:"artifact_sha256"`
	CapabilityHash  *string  `json:"capability_hash"`
}

// Context resolves the Host context for one tool. It returns nil in standalone mode.
func (m RuntimeMode) Context(ctx context.Context, handle, tool string) (*HostContext, error) {
	if m.host == nil {
		return nil, nil
	}
	if strings.TrimSpace(handle) == "" {
		return nil, errors.New("hosted browser MCP requires a context handle")
	}
	raw, err := m.host.Call(ctx, handle, "browser.context.resolve", map[string]any{"tool": tool})
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid browser Host context: %w", err)
	}
	var host HostContext
	if err := json.Unmarshal(encoded, &host); err != nil {
		return nil, fmt.Errorf("invalid browser Host context: %w", err)
	}
	if !slices.Contains(host.AllowedTools, tool) {
		return nil, fmt.Errorf("browser Host context does not allow %s", tool)
	}
	if len(derefString(host.ArtifactSHA256)) != 64 || derefString(host.CapabilityHash) == "" {
		return nil, errors.New("browser Host context is missing trusted artifact claims")
	}
	return &host, nil
}

// Call sends one Host RPC for the handle's session. It fails in standalone mode.
func (m RuntimeMode) Call(ctx context.Context, handle, method string, params any) (any, error) {
	if m.host == nil {
		return nil, fmt.Errorf("%s is unavailable in standalone mode", method)
	}
	if strings.TrimSpace(handle) == "" {
		return nil, errors.New("hosted browser MCP requires a context handle")
	}
	return m.host.Call(ctx, handle, method, params)
}

// HostClient posts JSON-RPC to the Host's loopback /plugin-host-rpc route with the handle as a bearer token.
type HostClient struct {
	endpoint string
	client   *http.Client
}

func newHostClient(endpoint string) (*HostClient, error) {
	if !hostroute.Valid(endpoint) {
		return nil, errors.New("browser Host RPC endpoint must be loopback /plugin-host-rpc")
	}
	return &HostClient{
		endpoint: endpoint,
		// The bearer handle must never leave the loopback route, so redirects are not followed.
		client: &http.Client{Timeout: hostRequestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}, nil
}

// Call posts one JSON-RPC request and returns its result.
func (c *HostClient) Call(ctx context.Context, handle, method string, params any) (any, error) {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("call browser Host RPC: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+handle)
	response, err := c.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("call browser Host RPC: %w", err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxHostResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("parse browser Host RPC response: %w", err)
	}
	var envelope struct {
		Result any `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&envelope); err != nil {
		return nil, fmt.Errorf("parse browser Host RPC response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, fmt.Errorf("browser Host RPC failed with %s", response.Status)
	}
	if envelope.Error != nil {
		return nil, fmt.Errorf("browser Host RPC rejected %s: %s", method, envelope.Error.Message)
	}
	if envelope.Result == nil {
		return nil, errors.New("browser Host RPC returned no result")
	}
	return envelope.Result, nil
}

// ContextHandleFrom reads the opaque context handle from a request's _meta.
func ContextHandleFrom(meta map[string]any) string {
	handle, _ := meta[contextHandleMetaKey].(string)
	return handle
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
