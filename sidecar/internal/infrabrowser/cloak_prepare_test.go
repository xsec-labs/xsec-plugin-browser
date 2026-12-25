package browser

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeCloakPreparer struct {
	mu       sync.Mutex
	ready    bool
	binPath  string
	cacheDir string
	calls    atomic.Int32
	gate     chan struct{}
	err      error
	progress CloakPrepareProgress
}

func (f *fakeCloakPreparer) IsReady() (string, string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.binPath, f.cacheDir, f.ready
}

func (f *fakeCloakPreparer) Prepare(ctx context.Context, report func(CloakPrepareProgress)) error {
	f.calls.Add(1)
	if report != nil {
		f.mu.Lock()
		p := f.progress
		f.mu.Unlock()
		report(p)
	}
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	err := f.err
	if err == nil {
		f.ready = true
	}
	f.mu.Unlock()
	if err != nil {
		return err
	}
	if report != nil {
		report(CloakPrepareProgress{Phase: "ready", Source: "cache", Percent: 100, Message: f.binPath})
	}
	return nil
}

func TestEnsureCloakBinaryFastPathWhenHostPreparerReady(t *testing.T) {
	prep := &fakeCloakPreparer{
		ready:    true,
		binPath:  "/managed/cloakbrowser/chromium-1/chrome",
		cacheDir: "/managed/cloakbrowser",
	}
	m := NewManager(ManagerConfig{
		MaxConcurrent: 1,
		CloakPreparer: prep,
		PrepareWait:   time.Millisecond,
	})
	if err := m.ensureCloakBinary(context.Background()); err != nil {
		t.Fatalf("ensureCloakBinary failed: %v", err)
	}
	if prep.calls.Load() != 0 {
		t.Fatalf("Prepare called %d times when IsReady was true", prep.calls.Load())
	}
	st := m.CloakStatus()
	if st.Phase != "ready" || st.Percent != 100 {
		t.Fatalf("CloakStatus = %+v, want ready 100%%", st)
	}
}

func TestEnsureCloakBinaryFirstUseDownloadSharedWithProgress(t *testing.T) {
	gate := make(chan struct{})
	prep := &fakeCloakPreparer{
		binPath:  "/managed/cloakbrowser/chromium-1/chrome",
		cacheDir: "/managed/cloakbrowser",
		gate:     gate,
		progress: CloakPrepareProgress{
			Phase:      "downloading",
			Source:     "mirror",
			Downloaded: 50 << 20,
			Total:      200 << 20,
			Percent:    25,
		},
	}
	m := NewManager(ManagerConfig{
		MaxConcurrent: 1,
		CloakPreparer: prep,
		PrepareWait:   15 * time.Millisecond,
	})

	// 首次创建会话时才开始下载；等不到就返回可重试的 BrowserPreparing，下载在后台继续。
	if err := m.ensureCloakBinary(context.Background()); !isPreparing(err) {
		t.Fatalf("first ensureCloakBinary = %v, want BrowserPreparing", err)
	}
	if prep.calls.Load() != 1 {
		t.Fatalf("first use Prepare calls = %d, want 1", prep.calls.Load())
	}
	if st := m.CloakStatus(); st.Phase != "downloading" || st.Percent != 25 || st.Downloaded != 50<<20 || st.Total != 200<<20 {
		t.Fatalf("CloakStatus during download = %+v, want downloading 25%% 50/200 MiB", st)
	}

	err := m.ensureCloakBinary(context.Background())
	var be *BrowserError
	if !errors.As(err, &be) || be.Kind != BrowserPreparing {
		t.Fatalf("ensureCloakBinary = %v, want BrowserPreparing", err)
	}
	msg := err.Error()
	if strings.Contains(msg, "约 1 分钟") {
		t.Fatalf("BrowserPreparing should expose live progress instead of fixed 1 minute hint: %q", msg)
	}
	if !strings.Contains(msg, "25%") || !strings.Contains(msg, "50/200 MiB") || !strings.Contains(msg, "重新创建") {
		t.Fatalf("BrowserPreparing missing dynamic progress or retry instruction: %q", msg)
	}

	close(gate)
	m.cfg.PrepareWait = time.Second
	if err := m.ensureCloakBinary(context.Background()); err != nil {
		t.Fatalf("ensureCloakBinary after gate open failed: %v", err)
	}
	if prep.calls.Load() != 1 {
		t.Fatalf("repeated session creation started %d downloads, want 1", prep.calls.Load())
	}
}

func isPreparing(err error) bool {
	var be *BrowserError
	return errors.As(err, &be) && be.Kind == BrowserPreparing
}

// cloakReady 置位后受管缓存被删：下一次创建要重新检测并重新下载，不必等重启。
func TestEnsureCloakBinaryRedownloadsAfterCacheRemoved(t *testing.T) {
	prep := &fakeCloakPreparer{
		ready:    true,
		binPath:  "/managed/cloakbrowser/chromium-1/chrome",
		cacheDir: "/managed/cloakbrowser",
	}
	m := NewManager(ManagerConfig{MaxConcurrent: 1, CloakPreparer: prep, PrepareWait: time.Second})
	if err := m.ensureCloakBinary(context.Background()); err != nil {
		t.Fatalf("ensureCloakBinary: %v", err)
	}
	if prep.calls.Load() != 0 {
		t.Fatalf("Prepare calls = %d, want 0 while cache is intact", prep.calls.Load())
	}

	// 缓存被删：preparer 的 IsReady 转为 false。
	prep.mu.Lock()
	prep.ready = false
	prep.mu.Unlock()
	if st := m.CloakStatus(); st.Phase == "ready" {
		t.Fatalf("CloakStatus = %+v after the cache was removed, must not stay ready", st)
	}
	if err := m.ensureCloakBinary(context.Background()); err != nil {
		t.Fatalf("ensureCloakBinary after cache removal: %v", err)
	}
	if prep.calls.Load() != 1 {
		t.Fatalf("Prepare calls = %d, want 1 (re-download after cache removal)", prep.calls.Load())
	}

	// 再次就绪后又回到快路径，不会重复下载。
	if err := m.ensureCloakBinary(context.Background()); err != nil {
		t.Fatalf("ensureCloakBinary: %v", err)
	}
	if prep.calls.Load() != 1 {
		t.Fatalf("Prepare calls = %d, want 1", prep.calls.Load())
	}
}
