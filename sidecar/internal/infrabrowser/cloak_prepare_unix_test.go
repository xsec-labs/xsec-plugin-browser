//go:build !windows

package browser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func countLines(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return len(strings.Split(strings.TrimSpace(string(raw)), "\n"))
}

// 确认二进制就绪是单独的一次脚本调用：payload 是 ensureOnly，且关掉 cloakbrowser 自己的更新检查。
func TestCloakbrowserEnsureBinaryPayloadAndEnv(t *testing.T) {
	work := t.TempDir()
	capture := filepath.Join(work, "capture")
	node := filepath.Join(work, "node")
	chromeTestWriteFile(t, node, []byte(`#!/bin/sh
{
  printf 'json=%s\n' "$2"
  printf 'update=%s\n' "$CLOAKBROWSER_AUTO_UPDATE"
} > "$CAPTURE"
printf '{"executablePath":"/opt/cloak/chrome","args":[],"env":{}}'
`), 0o755)
	env := chromeTestEnvFor(t, node, "CAPTURE="+capture)
	if err := CloakbrowserEnsureBinary(context.Background(), env); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{`json={"ensureOnly":true}`, "update=false"} {
		if !strings.Contains(string(raw), line+"\n") {
			t.Errorf("capture lacks %q:\n%s", line, raw)
		}
	}
	// 取启动配置时同样关掉更新检查。
	if _, err := CloakbrowserLaunchConfig(context.Background(), env, nil, true); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(capture)
	if !strings.Contains(string(raw), "update=false\n") {
		t.Errorf("launch config run must disable updates:\n%s", raw)
	}
}

func TestRunCloakScriptForwardsCloakCacheEnv(t *testing.T) {
	work := t.TempDir()
	capture := filepath.Join(work, "capture")
	node := filepath.Join(work, "node")
	chromeTestWriteFile(t, node, []byte(`#!/bin/sh
{
  printf 'cache=%s\n' "$CLOAKBROWSER_CACHE_DIR"
  printf 'bin=%s\n' "$CLOAKBROWSER_BINARY_PATH"
  printf 'ver=%s\n' "$CLOAKBROWSER_VERSION"
} > "$CAPTURE"
printf '{"executablePath":"/managed/cloak/chrome","args":[],"env":{}}'
`), 0o755)
	env := chromeTestEnvFor(
		t,
		node,
		"CAPTURE="+capture,
		"CLOAKBROWSER_CACHE_DIR=/old/cache",
		"CLOAKBROWSER_BINARY_PATH=/old/chrome",
	)
	baseLookup := env.LookupEnv
	env.LookupEnv = func(k string) (string, bool) {
		switch k {
		case "CLOAKBROWSER_CACHE_DIR":
			return "/managed/cache", true
		case "CLOAKBROWSER_BINARY_PATH":
			return "/managed/cache/chromium-1/chrome", true
		case "CLOAKBROWSER_VERSION":
			return "146.0.7680.177.5", true
		}
		if baseLookup != nil {
			return baseLookup(k)
		}
		return "", false
	}
	if err := CloakbrowserEnsureBinary(context.Background(), env); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"cache=/managed/cache\n",
		"bin=/managed/cache/chromium-1/chrome\n",
		"ver=146.0.7680.177.5\n",
	} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("captured env missing %q:\n%s", want, raw)
		}
	}
}

func preparingManager(t *testing.T, node string, extra ...string) *Manager {
	t.Helper()
	return NewManager(ManagerConfig{
		MaxConcurrent: 1,
		Chrome:        chromeTestEnvFor(t, node, extra...),
		PrepareWait:   time.Millisecond,
	})
}

// 冷启动下载超过一次调用能等的时间：创建拿到可重试的 BrowserPreparing，重试共用同一次下载，不重来；
// 下载完成后创建继续，而且之后不再起脚本。
func TestEnsureCloakBinaryRunsOnceInBackgroundAcrossRetries(t *testing.T) {
	work := t.TempDir()
	gate := filepath.Join(work, "gate")
	runs := filepath.Join(work, "runs")
	node := filepath.Join(work, "node")
	chromeTestWriteFile(t, node, []byte(`#!/bin/sh
echo run >> "$RUNS"
while [ ! -f "$GATE" ]; do sleep 0.02; done
printf '{"executablePath":"/opt/cloak/chrome","args":[],"env":{}}'
`), 0o755)
	m := preparingManager(t, node, "GATE="+gate, "RUNS="+runs)

	for i := 0; i < 3; i++ {
		err := m.ensureCloakBinary(context.Background())
		var be *BrowserError
		if !errors.As(err, &be) || be.Kind != BrowserPreparing {
			t.Fatalf("attempt %d: %v, want BrowserPreparing", i, err)
		}
		if !strings.Contains(err.Error(), "重新创建") {
			t.Fatalf("message must tell the agent to retry: %v", err)
		}
	}

	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m.cfg.PrepareWait = time.Minute // 只是防挂：条件满足（脚本退出）就立刻返回
	if err := m.ensureCloakBinary(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := m.ensureCloakBinary(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := countLines(t, runs); n != 1 {
		t.Fatalf("script ran %d times, want 1 (retries share one download)", n)
	}
}

// 下载失败不缓存：错误带脚本的 stderr，下一次创建重新尝试。
func TestEnsureCloakBinaryFailureIsNotCached(t *testing.T) {
	work := t.TempDir()
	runs := filepath.Join(work, "runs")
	ok := filepath.Join(work, "ok")
	node := filepath.Join(work, "node")
	chromeTestWriteFile(t, node, []byte(`#!/bin/sh
echo run >> "$RUNS"
if [ -f "$OK" ]; then
  printf '{"executablePath":"/opt/cloak/chrome","args":[],"env":{}}'
  exit 0
fi
printf 'download failed: network unreachable' >&2
exit 1
`), 0o755)
	m := preparingManager(t, node, "RUNS="+runs, "OK="+ok)
	m.cfg.PrepareWait = time.Minute

	err := m.ensureCloakBinary(context.Background())
	var be *BrowserError
	if !errors.As(err, &be) || be.Kind != BrowserSpawn || !strings.Contains(err.Error(), "network unreachable") {
		t.Fatalf("first attempt: %v", err)
	}
	if err := os.WriteFile(ok, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.ensureCloakBinary(context.Background()); err != nil {
		t.Fatalf("retry after failure: %v", err)
	}
	if n := countLines(t, runs); n != 2 {
		t.Fatalf("script ran %d times, want 2", n)
	}
}

// 调用方取消只让这次等待结束，后台下载继续，之后的创建接着用它。
func TestEnsureCloakBinaryCallerCancelDoesNotStopDownload(t *testing.T) {
	work := t.TempDir()
	gate := filepath.Join(work, "gate")
	runs := filepath.Join(work, "runs")
	node := filepath.Join(work, "node")
	chromeTestWriteFile(t, node, []byte(`#!/bin/sh
echo run >> "$RUNS"
while [ ! -f "$GATE" ]; do sleep 0.02; done
printf '{"executablePath":"/opt/cloak/chrome","args":[],"env":{}}'
`), 0o755)
	m := preparingManager(t, node, "GATE="+gate, "RUNS="+runs)
	m.cfg.PrepareWait = time.Minute

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.ensureCloakBinary(ctx); err == nil {
		t.Fatal("a cancelled caller must stop waiting")
	}
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.ensureCloakBinary(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := countLines(t, runs); n != 1 {
		t.Fatalf("script ran %d times, want 1", n)
	}
}

// 调用方已经因 PrepareWait 离开，下载才失败：错误留到下一次创建送达一次，而不是一直被告知“再等一分钟”；
// 送达之后再下一次才重新下载。
func TestEnsureCloakBinaryDeliversAFailureNobodyWaitedFor(t *testing.T) {
	work := t.TempDir()
	gate := filepath.Join(work, "gate")
	runs := filepath.Join(work, "runs")
	node := filepath.Join(work, "node")
	chromeTestWriteFile(t, node, []byte(`#!/bin/sh
echo run >> "$RUNS"
while [ ! -f "$GATE" ]; do sleep 0.02; done
printf 'getaddrinfo ENOTFOUND cloakbrowser.dev' >&2
exit 1
`), 0o755)
	m := preparingManager(t, node, "GATE="+gate, "RUNS="+runs)

	err := m.ensureCloakBinary(context.Background())
	var be *BrowserError
	if !errors.As(err, &be) || be.Kind != BrowserPreparing {
		t.Fatalf("first attempt: %v, want BrowserPreparing", err)
	}
	// 下载在调用方离开之后失败。等后台协程结束：拿到它的 cloakPrep 就是条件。
	m.prepMu.Lock()
	p := m.prep
	m.prepMu.Unlock()
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	<-p.done

	err = m.ensureCloakBinary(context.Background())
	if !errors.As(err, &be) || be.Kind != BrowserSpawn || !strings.Contains(err.Error(), "ENOTFOUND") {
		t.Fatalf("second attempt: %v, want the download's own error", err)
	}
	if n := countLines(t, runs); n != 1 {
		t.Fatalf("delivering the error must not start another download; ran %d times", n)
	}
	// 错误只送达一次：再下一次重新下载。
	m.cfg.PrepareWait = time.Minute
	err = m.ensureCloakBinary(context.Background())
	if !errors.As(err, &be) || be.Kind != BrowserSpawn || !strings.Contains(err.Error(), "ENOTFOUND") {
		t.Fatalf("third attempt: %v", err)
	}
	if n := countLines(t, runs); n != 2 {
		t.Fatalf("script ran %d times, want 2", n)
	}
}

// 应用退出（TerminateAll）取消后台下载并杀掉 node 子进程；这不算下载失败，不留错误。
func TestTerminateAllStopsTheBackgroundDownload(t *testing.T) {
	work := t.TempDir()
	started := filepath.Join(work, "started")
	node := filepath.Join(work, "node")
	chromeTestWriteFile(t, node, []byte(`#!/bin/sh
: > "$STARTED"
while :; do sleep 0.02; done
`), 0o755)
	m := preparingManager(t, node, "STARTED="+started)
	if err := m.ensureCloakBinary(context.Background()); err == nil {
		t.Fatal("download is still running, want BrowserPreparing")
	}
	m.prepMu.Lock()
	p := m.prep
	m.prepMu.Unlock()
	// node 已经起来了才取消，才算测到“杀掉子进程”。
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		select {
		case <-p.done:
			t.Fatal("download ended before it was cancelled")
		default:
			time.Sleep(time.Millisecond) // 只是让出 CPU；等的是 node 已启动这个条件
		}
	}
	m.TerminateAll()
	<-p.done
	if p.err == nil {
		t.Fatal("a cancelled download reports an error")
	}
	m.prepMu.Lock()
	left := m.lastPrepErr
	m.prepMu.Unlock()
	if left != nil {
		t.Fatalf("a cancelled download must not leave an error for the next create: %v", left)
	}
}
