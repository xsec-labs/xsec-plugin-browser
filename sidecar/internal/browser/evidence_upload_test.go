package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"sync"
	"testing"
)

// TestHostedEvidenceUploadsInTheHostChunkSize：托管的证据按 Host 在 begin 里声明的单次上限分段写入（末段是余下的字节），然后提交。
// 整份一次写入会超过 Host 的请求体上限，所以写入必须按段走。
func TestHostedEvidenceUploadsInTheHostChunkSize(t *testing.T) {
	const chunk = 512 << 10
	data := make([]byte, 2*chunk+4096)
	for i := range data {
		data[i] = byte(i % 251)
	}
	var writesMu sync.Mutex
	var writes []map[string]any
	host := newFakeHost(t, map[string]func(map[string]any) any{
		"browser.evidence.begin": func(map[string]any) any {
			return map[string]any{"evidence_id": "evi-1", "max_chunk_bytes": chunk}
		},
		"browser.evidence.write": func(params map[string]any) any {
			writesMu.Lock()
			defer writesMu.Unlock()
			writes = append(writes, params)
			return map[string]any{"evidence_id": "evi-1"}
		},
		"browser.evidence.commit": func(map[string]any) any {
			return map[string]any{"evidence_id": "evi-1", "path": "/evidence/evi-1/shot.png"}
		},
	})
	mode, err := ResolveRuntimeMode("hosted", host.endpoint(), true)
	if err != nil {
		t.Fatalf("resolve mode: %v", err)
	}
	s := &Server{cfg: RuntimeConfig{Mode: mode}}
	evidence, err := s.saveHostedEvidence(context.Background(), "handle-1", map[string]any{"browser_session_id": "bs-1"}, "shot.png", "image/png", data)
	if err != nil {
		t.Fatalf("save hosted evidence: %v", err)
	}
	if got := objectOf(evidence)["path"]; got != "/evidence/evi-1/shot.png" {
		t.Fatalf("evidence = %v; want the commit result", evidence)
	}

	host.mu.Lock()
	calls := strings.Join(host.calls, ",")
	host.mu.Unlock()
	const wantCalls = "browser.evidence.begin,browser.evidence.write,browser.evidence.write,browser.evidence.write,browser.evidence.commit"
	if calls != wantCalls {
		t.Fatalf("host calls = %s; want %s", calls, wantCalls)
	}
	writesMu.Lock()
	defer writesMu.Unlock()
	var rebuilt []byte
	for i, w := range writes {
		if got, want := w["offset"], float64(i*chunk); got != want {
			t.Fatalf("write %d offset = %v; want %v", i, got, want)
		}
		raw, err := base64.StdEncoding.DecodeString(w["content_base64"].(string))
		if err != nil {
			t.Fatalf("write %d is not base64: %v", i, err)
		}
		if len(raw) > chunk {
			t.Fatalf("write %d carries %d bytes, over the host chunk size %d", i, len(raw), chunk)
		}
		rebuilt = append(rebuilt, raw...)
	}
	if !bytes.Equal(rebuilt, data) {
		t.Fatal("the chunks do not reassemble into the document")
	}
}

// TestHostedEvidenceNeedsTheHostChunkLimit：Host 的 begin 没有声明单次上限时失败，且不发出任何写入，而不是猜一个分段大小。
func TestHostedEvidenceNeedsTheHostChunkLimit(t *testing.T) {
	host := newFakeHost(t, map[string]func(map[string]any) any{
		"browser.evidence.begin": func(map[string]any) any { return map[string]any{"evidence_id": "evi-1"} },
	})
	mode, err := ResolveRuntimeMode("hosted", host.endpoint(), true)
	if err != nil {
		t.Fatalf("resolve mode: %v", err)
	}
	s := &Server{cfg: RuntimeConfig{Mode: mode}}
	_, err = s.saveHostedEvidence(context.Background(), "handle-1", map[string]any{"browser_session_id": "bs-1"}, "shot.png", "image/png", []byte("x"))
	if err == nil || !strings.Contains(err.Error(), "max_chunk_bytes") {
		t.Fatalf("err = %v; want a refusal naming max_chunk_bytes", err)
	}
	host.mu.Lock()
	calls := strings.Join(host.calls, ",")
	host.mu.Unlock()
	if strings.Contains(calls, "browser.evidence.write") {
		t.Fatalf("host calls = %s; a write went out without a chunk limit", calls)
	}
}
