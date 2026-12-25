// Package hostsdk is a standalone Go client for Desktop's generic Sidecar Host RPC v2 (/plugin-host-rpc).
// It depends only on the Go standard library and has zero imports from Desktop internal packages.
package hostsdk

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// EnvRPCURL is the primary Host RPC v2 endpoint environment variable.
	EnvRPCURL = "XSEC_HOST_RPC_URL"
	// EnvLegacyRPCEndpoint is the legacy Host RPC endpoint environment variable injected by Desktop.
	EnvLegacyRPCEndpoint = "XSEC_PLUGIN_HOST_RPC_ENDPOINT"
	// EnvRPCToken is the optional default bearer token environment variable for Host RPC calls.
	EnvRPCToken = "XSEC_HOST_RPC_TOKEN"

	// HostRPCPath is the fixed loopback path served by Desktop Host RPC.
	HostRPCPath = "/plugin-host-rpc"
	// ContextHandleMetaKey is the MCP _meta key carrying a per-call host context bearer token.
	ContextHandleMetaKey = "com.xsec.desktop/contextHandle"

	// DefaultTimeout is the default HTTP client timeout for Host RPC calls.
	DefaultTimeout = 30 * time.Second
	// MaxResponseBytes bounds a single JSON-RPC response body read from the host.
	MaxResponseBytes = 4 << 20

	minPort = 1
	maxPort = 65535
)

// ValidEndpoint reports whether raw is strictly http://127.0.0.1:<port>/plugin-host-rpc
// with a valid port (1..65535) and no userinfo, query, or fragment.
func ValidEndpoint(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" || parsed.User != nil {
		return false
	}
	if parsed.Hostname() != "127.0.0.1" || parsed.Path != HostRPCPath {
		return false
	}
	if strings.ContainsAny(raw, "?#") {
		return false
	}
	port, err := strconv.Atoi(parsed.Port())
	return err == nil && port >= minPort && port <= maxPort
}

// Config configures a Host RPC v2 Client.
type Config struct {
	Endpoint   string
	Token      string
	Timeout    time.Duration
	HTTPClient *http.Client
}

// ConfigFromEnv builds a validated Config from environment variables.
// It checks XSEC_HOST_RPC_URL first, then XSEC_PLUGIN_HOST_RPC_ENDPOINT, and reads XSEC_HOST_RPC_TOKEN if set.
func ConfigFromEnv() (Config, error) {
	endpoint := strings.TrimSpace(os.Getenv(EnvRPCURL))
	if endpoint == "" {
		endpoint = strings.TrimSpace(os.Getenv(EnvLegacyRPCEndpoint))
	}
	if endpoint == "" {
		return Config{}, fmt.Errorf("missing Host RPC endpoint (%s or %s)", EnvRPCURL, EnvLegacyRPCEndpoint)
	}
	if !ValidEndpoint(endpoint) {
		return Config{}, fmt.Errorf("invalid Host RPC endpoint: %q", endpoint)
	}
	return Config{
		Endpoint: endpoint,
		Token:    strings.TrimSpace(os.Getenv(EnvRPCToken)),
		Timeout:  DefaultTimeout,
	}, nil
}

func validateConfig(cfg Config) (Config, error) {
	cfg.Endpoint = strings.TrimSpace(cfg.Endpoint)
	cfg.Token = strings.TrimSpace(cfg.Token)
	if cfg.Endpoint == "" {
		return Config{}, errors.New("hostsdk: endpoint is required")
	}
	if !ValidEndpoint(cfg.Endpoint) {
		return Config{}, fmt.Errorf("hostsdk: invalid endpoint %q", cfg.Endpoint)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	return cfg, nil
}
