//go:build chromesmoke

package browser

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// 真实 Chrome 冒烟（E-05c 验收）：不进默认测试，因为它要机器上有真 Chrome。运行方式：
//
//	cd go && go test -tags chromesmoke -run TestRealChromeSmoke -count=1 -v ./internal/infra/browser/
//
// Chrome 的位置由 FindChrome 按 Rust 的顺序发现（PATH、/usr/bin/google-chrome 等），不读测试进程的环境以外的东西。
// 覆盖：启动并等 CDP 端口、列页面、新建页面并导航、打开画面拿到 started 和 XSBF 帧、输入、关闭画面、检查过的关闭。
func TestRealChromeSmoke(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	storage := t.TempDir()
	m := NewManager(ManagerConfig{
		MaxConcurrent: 2,
		Chrome: ChromeEnv{
			LookupEnv: os.LookupEnv, PathDirs: strings.Split(os.Getenv("PATH"), string(os.PathListSeparator)),
			Env: os.Environ(), TempDir: os.TempDir(),
		},
		ChildEnv: os.Environ(),
	})
	t.Cleanup(m.TerminateAll)

	opts := DefaultLaunchOptions(storage)
	opts.StorageDir = storage
	h, err := m.Launch(ctx, "smoke-1", opts)
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	t.Logf("launched: pid=%d cdp_port=%d", h.ChromePID, h.CdpPort)

	pages, err := m.ListPages(ctx, "smoke-1")
	if err != nil {
		t.Fatalf("list pages: %v", err)
	}
	t.Logf("initial pages: %d", len(pages))

	// 画面流在页面有变化时才出帧（Chrome 只对有损伤的合成出帧），所以用一个不断变色的页面。
	url := "data:text/html,<title>xsec smoke</title><body><h1>hello</h1><script>setInterval(()=>document.body.style.background=Math.random()<.5?'red':'blue',100)</script></body>"
	pageID, err := m.CreatePage(ctx, "smoke-1", &url)
	if err != nil {
		t.Fatalf("create page: %v", err)
	}
	t.Logf("created page %s", pageID)
	// 等页面加载完（标题出现），再开画面：加载中途出帧的时机不固定。
	for loaded := false; !loaded; {
		ps, err := m.ListPages(ctx, "smoke-1")
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range ps {
			if p.ID == pageID && p.Title == "xsec smoke" {
				loaded = true
			}
		}
		if !loaded {
			select {
			case <-ctx.Done():
				t.Fatal("page never finished loading")
			case <-time.After(50 * time.Millisecond):
			}
		}
	}

	id, events, err := m.OpenSurface(ctx, "smoke-1", pageID, 800, 600)
	if err != nil {
		t.Fatalf("open surface: %v", err)
	}
	started := false
	frames := 0
	deadline := time.After(30 * time.Second)
	for frames < 2 {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("surface events closed before a frame")
			}
			switch ev.Kind {
			case SurfaceStarted:
				started = true
				t.Logf("started: viewport %dx%d", ev.ViewportWidth, ev.ViewportHeight)
			case SurfaceFrame:
				p := FramePacket(ev.Sequence, ev.Width, ev.Height, ev.JPEG)
				if !bytes.HasPrefix(p, []byte("XSBF")) || len(ev.JPEG) < 100 || ev.JPEG[0] != 0xff || ev.JPEG[1] != 0xd8 {
					t.Fatalf("bad frame: seq=%d %dx%d jpeg=%d bytes", ev.Sequence, ev.Width, ev.Height, len(ev.JPEG))
				}
				t.Logf("frame: seq=%d %dx%d jpeg=%d bytes", ev.Sequence, ev.Width, ev.Height, len(ev.JPEG))
				frames++
				if frames == 1 {
					// 同一时刻最多一帧在途：确认之后才会有第二帧。
					if err := m.SurfaceFramePresented(id); err != nil {
						t.Fatal(err)
					}
				}
			case SurfaceErrorEvent:
				t.Fatalf("surface error: %s", ev.Message)
			}
		case <-deadline:
			t.Fatalf("no frame in 30s (started=%v)", started)
		}
	}
	if !started {
		t.Fatal("frame arrived before the started event")
	}
	if err := m.SurfaceInput(id, MouseInput{EventType: "move", X: 100, Y: 100}); err != nil {
		t.Fatal(err)
	}
	if err := m.SurfaceInput(id, InsertTextInput{Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if !m.CloseSurface(id) {
		t.Fatal("close surface reported not closed")
	}
	if m.CloseSurface(id) {
		t.Fatal("second close must be a no-op")
	}
	if err := m.ClosePage(ctx, "smoke-1", pageID); err != nil {
		t.Fatalf("close page: %v", err)
	}
	if err := m.CloseChecked("smoke-1"); err != nil {
		t.Fatalf("close checked: %v", err)
	}
	if _, err := m.Get("smoke-1"); err == nil {
		t.Fatal("session still registered after close")
	}
	if _, err := os.Stat(storage + "/profiles/smoke-1"); !os.IsNotExist(err) {
		t.Fatalf("profile dir still there: %v", err)
	}
}
