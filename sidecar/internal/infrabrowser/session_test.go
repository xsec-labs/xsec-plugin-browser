package browser

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func newTestManager(max int) *Manager { return NewManager(ManagerConfig{MaxConcurrent: max}) }

// deadHandle 对应 session.rs 测试里的 dead_handle：没有子进程的句柄。
func deadHandle(t *testing.T, id, root string) *Handle {
	t.Helper()
	profile := filepath.Join(root, "profiles", id)
	download := filepath.Join(root, "downloads", id)
	for _, d := range []string{profile, download} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &Handle{
		SessionID: id, ChromePID: 123, CdpPort: 9333, ProxyPort: 8200, ProfilePath: profile, DownloadPath: download,
		ChromePath: "dead-chrome", StartedAt: time.Now(), storageDir: root, downloadStorageDir: filepath.Join(root, "downloads"),
	}
}

// 对应 launch_fails_without_chrome。
func TestLaunchFailsWithoutChrome(t *testing.T) {
	m := newTestManager(1)
	m.SetChromePath(ptr("/no/such/chrome"))
	opts := LaunchOptions{ProxyPort: 18080, CdpPort: 9333, StorageDir: filepath.Join(t.TempDir(), "xsec-browser-test"), DownloadsAllowed: true, Headless: true}
	_, err := m.Launch(t.Context(), "sess", opts)
	var be *BrowserError
	if !errors.As(err, &be) || be.Kind != BrowserNotFound || err.Error() != "no Chrome/Chromium found" {
		t.Fatalf("err = %v", err)
	}
}

// 对应 launch_rejects_path_like_session_ids_before_spawning。
func TestLaunchRejectsPathLikeSessionIDsBeforeSpawning(t *testing.T) {
	m := newTestManager(1)
	m.SetChromePath(ptr("/no/such/chrome"))
	for _, id := range []string{"../outside", "", ".", "..", "a/b", `a\b`, "c:d", "a\x00b"} {
		_, err := m.Launch(t.Context(), id, DefaultLaunchOptions(t.TempDir()))
		var be *BrowserError
		if !errors.As(err, &be) || be.Kind != BrowserInvalidSessionID || err.Error() != "invalid browser session id" {
			t.Errorf("%q: err = %v", id, err)
		}
	}
}

// 对应 close_unknown_returns_false。
func TestCloseUnknownReturnsFalse(t *testing.T) {
	if newTestManager(1).Close("nope") {
		t.Fatal("closed an unknown session")
	}
}

// 对应 terminate_all_on_empty_is_noop。
func TestTerminateAllOnEmptyIsNoop(t *testing.T) {
	m := newTestManager(1)
	m.TerminateAll()
	if m.ActiveCount() != 0 {
		t.Fatal("sessions after TerminateAll")
	}
}

// 对应 dead_chrome_handle_does_not_consume_capacity。
func TestDeadChromeHandleDoesNotConsumeCapacity(t *testing.T) {
	root := t.TempDir()
	m := newTestManager(1)
	m.sessions["dead"] = deadHandle(t, "dead", root)
	if m.ActiveCount() != 0 {
		t.Fatal("a dead handle counts as active")
	}
	for _, p := range []string{"profiles/dead", "downloads/dead"} {
		if _, err := os.Stat(filepath.Join(root, p)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists", p)
		}
	}
}

// 对应 reads_devtools_active_port。
func TestReadsDevtoolsActivePort(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "DevToolsActivePort"), []byte("45678\n/devtools/browser/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if p, err := readDevtoolsActivePort(dir); err != nil || p != 45678 {
		t.Fatalf("port=%d err=%v", p, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "DevToolsActivePort"), []byte("99999\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readDevtoolsActivePort(dir); err == nil {
		t.Fatal("port above u16 accepted")
	}
}

// 对应 default_storage_dir_uses_platform_temp_root。
func TestDefaultStorageDirUsesPlatformTempRoot(t *testing.T) {
	tmp := t.TempDir()
	if got := DefaultLaunchOptions(tmp).StorageDir; got != filepath.Join(tmp, "xsec-browser") {
		t.Fatalf("StorageDir = %q", got)
	}
	o := DefaultLaunchOptions(tmp)
	if !o.DownloadsAllowed || !o.Headless || o.ProxyPort != 0 || o.CdpPort != 0 {
		t.Fatalf("defaults = %+v", o)
	}
}

// 对应 managed_cleanup_refuses_a_symlinked_tree。
func TestManagedCleanupRefusesASymlinkedTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("符号链接需要特权")
	}
	root, outside := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(outside, "sentinel"), "keep")
	link := filepath.Join(root, "profile")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if removeManagedTreeUnder(link, root) == nil {
		t.Fatal("removed a symlinked tree")
	}
	if _, err := os.Stat(filepath.Join(outside, "sentinel")); err != nil {
		t.Fatal("sentinel removed")
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatal("link removed")
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 对应 managed_cleanup_unlinks_nested_symlinks_without_following_them。
func TestManagedCleanupUnlinksNestedSymlinksWithoutFollowingThem(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("符号链接需要特权")
	}
	root, outside := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(outside, "sentinel"), "keep")
	profile := filepath.Join(root, "profiles/session")
	if err := os.MkdirAll(profile, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(profile, "SingletonCookie")); err != nil {
		t.Fatal(err)
	}
	if err := removeManagedTreeUnder(profile, root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(profile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("profile still exists")
	}
	if _, err := os.Stat(filepath.Join(outside, "sentinel")); err != nil {
		t.Fatal("sentinel removed")
	}
}

// 对应 orphan_cleanup_refuses_a_replaced_storage_root。
func TestOrphanCleanupRefusesAReplacedStorageRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("符号链接需要特权")
	}
	root, outside := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(outside, "sentinel"), "keep")
	storage := filepath.Join(root, "browser")
	if err := os.Symlink(outside, storage); err != nil {
		t.Fatal(err)
	}
	if _, err := CleanupOrphans(storage); err == nil {
		t.Fatal("cleaned a replaced storage root")
	}
	if _, err := os.Stat(filepath.Join(outside, "sentinel")); err != nil {
		t.Fatal("sentinel removed")
	}
}

// 对应 orphan_cleanup_removes_real_session_directories。
func TestOrphanCleanupRemovesRealSessionDirectories(t *testing.T) {
	storage := filepath.Join(t.TempDir(), "browser")
	for _, sub := range []string{"profiles/session", "downloads/session"} {
		mustWrite(t, filepath.Join(storage, sub, "owned"), "data")
	}
	if n, err := CleanupOrphans(storage); err != nil || n != 2 {
		t.Fatalf("removed=%d err=%v", n, err)
	}
	entries, _ := os.ReadDir(filepath.Join(storage, "profiles"))
	if len(entries) != 0 {
		t.Fatal("profiles not empty")
	}
}

// 对应 orphan_cleanup_accepts_an_unused_storage_root。
func TestOrphanCleanupAcceptsAnUnusedStorageRoot(t *testing.T) {
	if n, err := CleanupOrphans(filepath.Join(t.TempDir(), "browser")); err != nil || n != 0 {
		t.Fatalf("removed=%d err=%v", n, err)
	}
}

func TestProxyAuthNeverPrintsThePassword(t *testing.T) {
	p := ProxyAuth{Username: "u", Password: "s3cret"}
	for _, s := range []string{p.String(), (&p).String()} {
		if containsStr(s, "s3cret") || !containsStr(s, "redacted") {
			t.Fatalf("leaks: %s", s)
		}
	}
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestRustDurationText(t *testing.T) {
	for d, want := range map[time.Duration]string{15 * time.Second: "15s", 200 * time.Millisecond: "200ms", 1500 * time.Millisecond: "1.5s"} {
		if got := rustDuration(d); got != want {
			t.Errorf("%v → %q, want %q", d, got, want)
		}
	}
	if got := (&BrowserError{Kind: BrowserCdpTimeout, Timeout: 15 * time.Second}).Error(); got != "cdp did not become available within 15s" {
		t.Fatal(got)
	}
}
