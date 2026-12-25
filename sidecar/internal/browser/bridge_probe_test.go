package browser

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	infrabrowser "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/infrabrowser"
)

func startTestProbe(t *testing.T) *bridgeProbe {
	t.Helper()
	probe, err := startBridgeProbe()
	if err != nil {
		t.Fatalf("start bridge probe: %v", err)
	}
	t.Cleanup(probe.close)
	return probe
}

// probeStatus asks the probe the way the Host does: one request, no connection reuse, so a closed listener is an error.
func probeStatus(endpoint, secret, method string) (int, error) {
	req, err := http.NewRequest(method, endpoint, nil)
	if err != nil {
		return 0, err
	}
	if secret != "" {
		req.Header.Set(bridgeProbeHeader, secret)
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}

// The probe listens on loopback only and gives each session its own secret.
func TestBridgeProbeListensOnLoopbackWithAFreshSecret(t *testing.T) {
	first := startTestProbe(t)
	second := startTestProbe(t)
	if !strings.HasPrefix(first.endpoint, "http://127.0.0.1:") {
		t.Fatalf("probe endpoint %q is not a loopback address", first.endpoint)
	}
	if len(first.secret) != 64 || first.secret == second.secret {
		t.Fatalf("probe secrets are not 32 random bytes each: %q and %q", first.secret, second.secret)
	}
}

// Only the Host that was given the secret may ask, and only with GET.
func TestBridgeProbeRefusesAWrongSecretAndOtherMethods(t *testing.T) {
	probe := startTestProbe(t)
	probe.attach(&fakeBridge{})
	cases := []struct {
		name, method, secret string
		want                 int
	}{
		{name: "no secret", method: http.MethodGet, want: http.StatusForbidden},
		{name: "wrong secret", method: http.MethodGet, secret: "not-the-secret", want: http.StatusForbidden},
		{name: "post with the secret", method: http.MethodPost, secret: probe.secret, want: http.StatusMethodNotAllowed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := probeStatus(probe.endpoint, tc.secret, tc.method)
			if err != nil {
				t.Fatalf("probe: %v", err)
			}
			if got != tc.want {
				t.Fatalf("status %d, want %d", got, tc.want)
			}
		})
	}
}

// Before create attaches the bridge the probe has nothing to report, so it must not claim the session is healthy.
func TestBridgeProbeAnswers503UntilABridgeIsAttached(t *testing.T) {
	probe := startTestProbe(t)
	got, err := probeStatus(probe.endpoint, probe.secret, http.MethodGet)
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if got != http.StatusServiceUnavailable {
		t.Fatalf("status %d before any bridge is attached, want %d", got, http.StatusServiceUnavailable)
	}
}

// The probe answers from the bridge's state: 200 while it can serve calls, 503 when it stops answering.
func TestBridgeProbeReportsTheAttachedBridge(t *testing.T) {
	probe := startTestProbe(t)
	bridge := &wedgingBridge{}
	probe.attach(bridge)
	got, err := probeStatus(probe.endpoint, probe.secret, http.MethodGet)
	if err != nil || got != http.StatusOK {
		t.Fatalf("healthy bridge: status %d, err %v; want 200", got, err)
	}
	bridge.wedged.Store(true)
	got, err = probeStatus(probe.endpoint, probe.secret, http.MethodGet)
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if got != http.StatusServiceUnavailable {
		t.Fatalf("wedged bridge: status %d, want %d", got, http.StatusServiceUnavailable)
	}
}

// Create hands the Host an endpoint and secret the probe honours, and the probe answers for the bridge create attached.
func TestHostedCreateRegistersABridgeProbeThatAnswersForItsBridge(t *testing.T) {
	allocated := make(chan map[string]any, 1)
	host := newFakeHost(t, map[string]func(map[string]any) any{
		"browser.context.resolve": func(params map[string]any) any { return hostContext("assign-1", params["tool"].(string)) },
		"browser.session.allocate": func(params map[string]any) any {
			allocated <- params
			return hostedAllocation("sess-1")
		},
		"browser.session.status": func(map[string]any) any {
			return map[string]any{"status": "active", "process_alive": true, "healthy": true}
		},
		"browser.session.close": func(map[string]any) any { return map[string]any{} },
	})
	session := newHostedHealthSession(t, host, func(int, *infrabrowser.ProxyAuth) (bridgeConn, error) {
		return &wedgingBridge{}, nil
	})
	if created, isError := invoke(t, session, "browser_session_create", map[string]any{"viewport_width": 800}, "handle-1"); isError {
		t.Fatalf("create failed with a connected bridge: %v", created)
	}
	endpoint, secret := allocatedProbe(t, <-allocated)

	got, err := probeStatus(endpoint, secret, http.MethodGet)
	if err != nil || got != http.StatusOK {
		t.Fatalf("the Host's probe of a created session: status %d, err %v; want 200", got, err)
	}

	if closed, isError := invoke(t, session, "browser_session_close", map[string]any{"browser_session_id": "sess-1"}, "handle-1"); isError {
		t.Fatalf("close failed: %v", closed)
	}
	if _, err := probeStatus(endpoint, secret, http.MethodGet); err == nil {
		t.Fatal("the bridge probe still listens after the session closed")
	}
}

// A create that fails after the Host allocated the session releases the probe with the session.
func TestHostedCreateReleasesItsBridgeProbeWhenTheBridgeFails(t *testing.T) {
	allocated := make(chan map[string]any, 1)
	host := newFakeHost(t, map[string]func(map[string]any) any{
		"browser.context.resolve": func(params map[string]any) any { return hostContext("assign-1", params["tool"].(string)) },
		"browser.session.allocate": func(params map[string]any) any {
			allocated <- params
			return hostedAllocation("sess-1")
		},
		"browser.session.close": func(map[string]any) any { return map[string]any{} },
	})
	session := newHostedHealthSession(t, host, func(int, *infrabrowser.ProxyAuth) (bridgeConn, error) {
		return nil, errors.New("playwright bridge connect timed out after 12000 ms")
	})
	if _, isError := invoke(t, session, "browser_session_create", map[string]any{"viewport_width": 800}, "handle-1"); !isError {
		t.Fatal("create succeeded with an unreachable bridge")
	}
	endpoint, secret := allocatedProbe(t, <-allocated)
	if _, err := probeStatus(endpoint, secret, http.MethodGet); err == nil {
		t.Fatal("the bridge probe still listens after create failed")
	}
}

// allocatedProbe reads the bridge_probe the sidecar sent with browser.session.allocate.
func allocatedProbe(t *testing.T, params map[string]any) (string, string) {
	t.Helper()
	probe, ok := params["bridge_probe"].(map[string]any)
	if !ok {
		t.Fatalf("browser.session.allocate carried no bridge_probe: %v", params)
	}
	endpoint, _ := probe["endpoint"].(string)
	secret, _ := probe["secret"].(string)
	if endpoint == "" || secret == "" {
		t.Fatalf("bridge_probe is missing its endpoint or secret: %v", probe)
	}
	return endpoint, secret
}
