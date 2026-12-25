// Package hostroute checks the loopback Host RPC endpoint that the packaged sidecars call back into.
package hostroute

import (
	"net/url"
	"strings"
)

// Valid reports whether value is exactly http://127.0.0.1:<port>/plugin-host-rpc, with a real port and no credentials,
// query or fragment.
func Valid(value string) bool {
	endpoint, err := url.Parse(value)
	if err != nil {
		return false
	}
	port := endpoint.Port()
	return endpoint.Scheme == "http" && endpoint.Hostname() == "127.0.0.1" &&
		port != "" && port != "0" && endpoint.Path == "/plugin-host-rpc" &&
		!strings.ContainsAny(value, "?#") && endpoint.User == nil
}
