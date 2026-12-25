package browser

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	// bridgeProbePath and bridgeProbeHeader are the Host's side of the live probe: GET the endpoint with the secret in the header.
	bridgeProbePath   = "/bridge-probe"
	bridgeProbeHeader = "X-Xsec-Bridge-Probe"
)

// bridgeProbe answers the Host's live health check for one hosted session. It listens on loopback only and requires the random
// secret the Host received at allocate. It answers from the session's bridge without attaching one and without taking the
// session's locks, so a probe that arrives during a long navigation is answered from the bridge's in-flight state.
type bridgeProbe struct {
	endpoint string
	secret   string
	server   *http.Server

	mu     sync.Mutex
	bridge bridgeConn
}

// startBridgeProbe listens on a loopback port the Host can reach. The bridge is attached later with attach.
func startBridgeProbe() (*bridgeProbe, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("bridge probe secret: %w", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("bridge probe listen: %w", err)
	}
	p := &bridgeProbe{
		endpoint: "http://" + listener.Addr().String() + bridgeProbePath,
		secret:   hex.EncodeToString(raw),
	}
	p.server = &http.Server{Handler: p, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = p.server.Serve(listener) }()
	return p, nil
}

// ServeHTTP answers 200 only when the secret matches and the attached bridge reports itself able to serve calls.
// Before the bridge is attached, or while it cannot answer, the probe answers 503 so the Host reports the session unhealthy.
func (p *bridgeProbe) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != bridgeProbePath {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(bridgeProbeHeader)), []byte(p.secret)) != 1 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	bridge := p.current()
	if bridge == nil {
		http.Error(w, "bridge is not attached", http.StatusServiceUnavailable)
		return
	}
	if err := bridge.Health(); err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// attach makes the probe answer for this bridge.
func (p *bridgeProbe) attach(bridge bridgeConn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.bridge = bridge
}

func (p *bridgeProbe) current() bridgeConn {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.bridge
}

// close stops the listener and drops active connections. It does not touch the bridge, which the session owns.
func (p *bridgeProbe) close() {
	_ = p.server.Close()
}
