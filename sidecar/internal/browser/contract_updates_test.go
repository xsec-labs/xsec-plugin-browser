package browser

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestUpdatedContractValidationRules(t *testing.T) {
	if err := ValidateTool("browser_cookie_get", map[string]any{
		"browser_session_id": "sess-1",
		"name":               "sid",
	}); err != nil {
		t.Fatalf("browser_cookie_get without domain/path rejected: %v", err)
	}
	if err := ValidateTool("browser_network_request", map[string]any{
		"browser_session_id": "sess-1",
		"index":              json.Number("1"),
		"part":               "all",
		"include_body":       true,
		"max_body_bytes":     json.Number("65536"),
	}); err != nil {
		t.Fatalf("browser_network_request with body options rejected: %v", err)
	}
	if err := ValidateTool("browser_network_request", map[string]any{
		"browser_session_id": "sess-1",
		"index":              json.Number("1"),
		"max_body_bytes":     json.Number("1048577"),
	}); err == nil {
		t.Fatal("browser_network_request accepted max_body_bytes above 1 MiB")
	}
	if err := ValidateTool("browser_storage_state_import", map[string]any{
		"browser_session_id": "sess-1",
	}); err == nil {
		t.Fatal("browser_storage_state_import accepted call with neither cookies nor origins")
	}
	if err := ValidateTool("browser_storage_state_import", map[string]any{
		"browser_session_id": "sess-1",
		"clear_existing":     true,
		"cookies": []any{
			map[string]any{"name": "sid", "value": "v1", "domain": "example.com", "path": "/", "expires": json.Number("-1")},
		},
		"origins": []any{
			map[string]any{
				"origin":       "https://example.com",
				"localStorage": []any{map[string]any{"name": "k", "value": "v"}},
			},
		},
	}); err != nil {
		t.Fatalf("browser_storage_state_import valid call rejected: %v", err)
	}
}

func TestSessionLifecycleNoteStatesSingleSharedContext(t *testing.T) {
	if !strings.Contains(sessionLifecycleNote, "单一托管浏览器会话") {
		t.Fatalf("sessionLifecycleNote should state single shared session: %s", sessionLifecycleNote)
	}
	if Version != "3.2.6" {
		t.Fatalf("Version = %q, want 3.2.6", Version)
	}
}
