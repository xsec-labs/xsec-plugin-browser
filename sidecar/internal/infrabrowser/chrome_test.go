package browser

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// 本文件逐项对应 crates/xsec-browser/src/launcher.rs 的 #[cfg(test)] mod tests，再补 Go 侧新增的输入注入与跨系统分支。

func chromeTestBaseOptions() ChromeLaunchOptions {
	return ChromeLaunchOptions{
		UserDataDir: "/tmp/profile",
		DownloadDir: "/tmp/dl",
		CDPPort:     9222,
		ProxyPort:   18080,
	}
}

func chromeTestStrPtr(s string) *string { return &s }

func chromeTestHas(args []string, want string) bool { return slices.Contains(args, want) }

func chromeTestHasSubstr(args []string, sub string) bool {
	return slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, sub) })
}

// chromeTestWriteFile 写文件并把权限设成 mode（绕过 umask）。
func chromeTestWriteFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// Rust: launch_args_include_proxy_and_cdp
func TestLaunchArgsIncludeProxyAndCdp(t *testing.T) {
	args := ChromeLaunchArgs(chromeTestBaseOptions())
	if !chromeTestHasSubstr(args, "--proxy-server=http://127.0.0.1:18080") {
		t.Fatalf("missing proxy server: %q", args)
	}
	if !chromeTestHas(args, "--proxy-bypass-list=<-loopback>") {
		t.Fatalf("missing bypass list: %q", args)
	}
	if !chromeTestHasSubstr(args, "--remote-debugging-port=9222") {
		t.Fatalf("missing cdp port: %q", args)
	}
	if chromeTestHasSubstr(args, "--ignore-certificate-errors") {
		t.Fatalf("unexpected cert bypass: %q", args)
	}
}

// Rust: launch_args_with_cert_bypass
func TestLaunchArgsWithCertBypass(t *testing.T) {
	o := chromeTestBaseOptions()
	o.IgnoreCertificateErrors = true
	if args := ChromeLaunchArgs(o); !chromeTestHasSubstr(args, "--ignore-certificate-errors") {
		t.Fatalf("missing cert bypass: %q", args)
	}
}

// Rust: launch_args_load_only_the_session_proxy_auth_extension
func TestLaunchArgsLoadOnlyTheSessionProxyAuthExtension(t *testing.T) {
	extension := "/tmp/xsec-private/browser-proxy-auth"
	o := chromeTestBaseOptions()
	o.ProxyAuthExtension = &extension
	args := ChromeLaunchArgs(o)
	if !chromeTestHas(args, "--disable-extensions-except="+extension) || !chromeTestHas(args, "--load-extension="+extension) {
		t.Fatalf("extension args missing: %q", args)
	}
	if chromeTestHas(args, "--disable-extensions") {
		t.Fatalf("--disable-extensions must not be combined with the session extension: %q", args)
	}
}

// Rust: launch_args_pin_only_the_supplied_ca_spki
func TestLaunchArgsPinOnlyTheSuppliedCaSpki(t *testing.T) {
	o := chromeTestBaseOptions()
	o.TrustedCertificateSPKI = []string{"xsec-ca-spki"}
	args := ChromeLaunchArgs(o)
	if !chromeTestHas(args, "--ignore-certificate-errors-spki-list=xsec-ca-spki") {
		t.Fatalf("missing spki list: %q", args)
	}
	if chromeTestHas(args, "--ignore-certificate-errors") {
		t.Fatalf("spki pinning must not enable the blanket bypass: %q", args)
	}
}

// Rust: launch_args_use_an_explicit_standalone_proxy
func TestLaunchArgsUseAnExplicitStandaloneProxy(t *testing.T) {
	o := chromeTestBaseOptions()
	o.ProxyPort = 0
	o.ProxyServer = chromeTestStrPtr("https://proxy.example.test:8443")
	if args := ChromeLaunchArgs(o); !chromeTestHas(args, "--proxy-server=https://proxy.example.test:8443") {
		t.Fatalf("missing explicit proxy: %q", args)
	}
}

// Go 新增：固定完整有序参数列表（Rust 只用 any() 断言，顺序和字面量没有被钉住）。
func TestChromeLaunchArgsExactOrder(t *testing.T) {
	want := []string{
		"--user-data-dir=/tmp/profile",
		"--remote-debugging-port=9222",
		"--remote-debugging-address=127.0.0.1",
		"--disk-cache-dir=/tmp/dl",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--disable-quic",
		"--disable-component-update",
		"--disable-sync",
		"--disable-features=TranslateUI",
		"--disable-popup-blocking",
		"--metrics-recording-only",
		"--password-store=basic",
		"--headless=new",
		"--proxy-server=http://127.0.0.1:18080",
		"--proxy-bypass-list=<-loopback>",
		"--ignore-certificate-errors",
		"--ignore-certificate-errors-spki-list=a,b",
		"--disable-extensions-except=/x/ext",
		"--load-extension=/x/ext",
	}
	o := chromeTestBaseOptions()
	o.IgnoreCertificateErrors = true
	o.TrustedCertificateSPKI = []string{"a", "b"}
	o.ProxyAuthExtension = chromeTestStrPtr("/x/ext")
	if got := ChromeLaunchArgs(o); !reflect.DeepEqual(got, want) {
		t.Fatalf("args differ:\n got %q\nwant %q", got, want)
	}

	// 无代理、无证书项、无扩展：只有 16 个固定参数加 --disable-extensions。
	got := ChromeLaunchArgs(ChromeLaunchOptions{UserDataDir: "/tmp/profile", DownloadDir: "/tmp/dl", CDPPort: 9222})
	if !reflect.DeepEqual(got, append(slices.Clone(want[:16]), "--disable-extensions")) {
		t.Fatalf("minimal args differ: %q", got)
	}
}

// Go 新增：proxy_server 优先于 proxy_port（Rust 的 if / else if），Some("") 与 None 不同。
func TestChromeLaunchArgsProxyServerWinsOverProxyPort(t *testing.T) {
	o := chromeTestBaseOptions()
	o.ProxyServer = chromeTestStrPtr("")
	args := ChromeLaunchArgs(o)
	if !chromeTestHas(args, "--proxy-server=") || chromeTestHasSubstr(args, "127.0.0.1:18080") {
		t.Fatalf("explicit empty proxy server must win and not fall back to the port: %q", args)
	}
	o.ProxyServer, o.ProxyPort = nil, 0
	if args := ChromeLaunchArgs(o); chromeTestHasSubstr(args, "--proxy-server") || chromeTestHasSubstr(args, "--proxy-bypass-list") {
		t.Fatalf("no proxy flags expected: %q", args)
	}
}

// Rust: find_chrome_returns_none_for_missing_custom
func TestFindChromeReturnsNoneForMissingCustom(t *testing.T) {
	if _, ok := FindChrome(ChromeEnv{}, chromeTestStrPtr("/no/such/chrome")); ok {
		t.Fatal("missing custom path must not be found")
	}
}

// Rust: linux_chrome_candidates_cover_distro_paths_without_snap
func TestLinuxChromeCandidatesCoverDistroPathsWithoutSnap(t *testing.T) {
	has := func(p string) bool {
		return slices.ContainsFunc(chromeLinuxCandidates, func(c chromeCandidate) bool { return c.path == p })
	}
	for _, p := range []string{"/usr/bin/google-chrome", "/usr/bin/google-chrome-stable", "/usr/bin/chromium"} {
		if !has(p) {
			t.Fatalf("missing candidate %s", p)
		}
	}
	for _, c := range chromeLinuxCandidates {
		if strings.Contains(c.path, "/snap/") {
			t.Fatalf("snap candidate %s", c.path)
		}
	}
	// 逐项钉住 Rust 的顺序与标签。
	wantLinux := []chromeCandidate{
		{"/usr/bin/google-chrome", "Google Chrome"}, {"/usr/bin/google-chrome-stable", "Google Chrome"},
		{"/usr/bin/chromium", "Chromium"}, {"/usr/bin/chromium-browser", "Chromium"}, {"/usr/bin/chrome", "Chrome"},
	}
	if !reflect.DeepEqual(chromeLinuxCandidates, wantLinux) {
		t.Fatalf("linux candidates: %v", chromeLinuxCandidates)
	}
	wantMac := []chromeCandidate{
		{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "Google Chrome"},
		{"/Applications/Chromium.app/Contents/MacOS/Chromium", "Chromium"},
		{"/Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary", "Google Chrome Canary"},
	}
	if !reflect.DeepEqual(chromeMacOSCandidates, wantMac) {
		t.Fatalf("macOS candidates: %v", chromeMacOSCandidates)
	}
}

// Rust: confined_snap_browser_paths_are_rejected
func TestConfinedSnapBrowserPathsAreRejected(t *testing.T) {
	if !chromeIsConfinedSnapBrowser("/snap/bin/chromium") {
		t.Fatal("/snap/bin/chromium must be confined")
	}
	if !chromeIsConfinedSnapBrowser("/var/lib/snapd/snap/chromium/current/usr/lib/chromium-browser/chrome") {
		t.Fatal("snapd path must be confined")
	}

	dir := t.TempDir()
	wrapper := filepath.Join(dir, "chromium")
	chromeTestWriteFile(t, wrapper, []byte("#!/bin/sh\nexec /snap/bin/chromium \"$@\"\n"), 0o644)
	if !chromeIsConfinedSnapBrowser(wrapper) {
		t.Fatal("snap wrapper script must be confined")
	}
	if _, ok := FindChrome(ChromeEnv{}, &wrapper); ok {
		t.Fatal("snap wrapper must not be found as custom chrome")
	}

	chrome := filepath.Join(dir, "google-chrome")
	chromeTestWriteFile(t, chrome, []byte("\x7fELF"), 0o755)
	if chromeIsConfinedSnapBrowser(chrome) {
		t.Fatal("plain chrome must not be confined")
	}
	if got, ok := FindChrome(ChromeEnv{}, &chrome); !ok || got.Path != chrome || got.Label != "custom" {
		t.Fatalf("custom chrome: %+v %v", got, ok)
	}

	if runtime.GOOS != "windows" {
		noexec := filepath.Join(dir, "chrome-noexec")
		chromeTestWriteFile(t, noexec, []byte("\x7fELF"), 0o644)
		if _, ok := FindChrome(ChromeEnv{}, &noexec); ok {
			t.Fatal("non-executable custom path must not be found")
		}
	}

	large := filepath.Join(dir, "chromium-binary")
	chromeTestWriteFile(t, large, make([]byte, 20*1024), 0o644)
	if chromeIsConfinedSnapBrowser(large) {
		t.Fatal("large binary must not be sniffed as a wrapper")
	}
}

// Rust: cloakbrowser_config_script_is_embedded
func TestCloakbrowserConfigScriptIsEmbedded(t *testing.T) {
	if !strings.Contains(CloakLaunchScript(), "buildLaunchOptions") {
		t.Fatal("embedded script lacks buildLaunchOptions")
	}
}

// Go 新增：snap 根按路径分量比较（Path::starts_with），含 ".." 不被化简，相对路径不算。
func TestChromePathIsUnderSnapRoot(t *testing.T) {
	cases := map[string]bool{
		"/snap":                           true,
		"/snap/bin/chromium":              true,
		"//snap///bin":                    true,
		"/./snap/x":                       true,
		"/snap/../usr/bin/chromium":       true,
		"/snapx/bin/chromium":             false,
		"/usr/snap/bin":                   false,
		"snap/bin/chromium":               false,
		"/var/lib/snapd/snap":             true,
		"/var/lib/snapd/snap/chromium/x":  true,
		"/var/lib/snapd/snapshots/x":      false,
		"/var/lib/snapd":                  false,
		"/usr/bin/chromium":               false,
		"":                                false,
		"/":                               false,
		"/var/lib/snapd/snap-something/x": false,
	}
	for path, want := range cases {
		if got := chromePathIsUnderSnapRoot(path); got != want {
			t.Errorf("chromePathIsUnderSnapRoot(%q) = %v, want %v", path, got, want)
		}
	}
}

// Go 新增：snap 包装脚本的四个标记、大小写折叠只限 ASCII、16 KiB 上限、必须 "#!" 开头。
func TestChromeSnapWrapperScriptSniffing(t *testing.T) {
	dir := t.TempDir()
	check := func(name string, content []byte, want bool) {
		t.Helper()
		p := filepath.Join(dir, name)
		chromeTestWriteFile(t, p, content, 0o755)
		if got := chromeIsSnapBrowserWrapperScript(p); got != want {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
	check("m1", []byte("#!/bin/sh\nexec /snap/bin/chromium\n"), true)
	check("m2", []byte("#!/bin/sh\nexec /snap/bin/chrome\n"), true)
	check("m3", []byte("#!/bin/sh\nexec snap run chromium\n"), true)
	check("m4", []byte("#!/bin/sh\nexec snap run chrome\n"), true)
	check("upper", []byte("#!/bin/sh\nexec SNAP RUN CHROMIUM\n"), true)
	check("dotted-capital-i", []byte("#!/bin/sh\nexec snap run chrom\u0130um\n"), false) // Unicode 折叠会把 U+0130 变成 i；Rust 只折叠 ASCII
	check("nomarker", []byte("#!/bin/sh\nexec /usr/lib/chromium/chromium\n"), false)
	check("noshebang", []byte("exec /snap/bin/chromium\n"), false)
	check("space-shebang", []byte(" #!/bin/sh\nexec /snap/bin/chromium\n"), false)
	check("elf", []byte("\x7fELF /snap/bin/chromium"), false)
	atLimit := append([]byte("#!/bin/sh\n"), bytes.Repeat([]byte(" "), 16*1024-10-len("snap run chrome"))...)
	check("exactly16k", append(atLimit, []byte("snap run chrome")...), true)
	check("over16k", append(atLimit, []byte("snap run chrome\n")...), false)

	if chromeIsSnapBrowserWrapperScript(filepath.Join(dir, "missing")) {
		t.Error("missing file must not be a wrapper")
	}
	if chromeIsSnapBrowserWrapperScript(dir) {
		t.Error("directory must not be a wrapper")
	}
}

// Go 新增：符号链接解析后落在 snap 根下也要拒绝。snap 根在测试里换成临时目录，避免往 /snap 写东西。
func TestChromeConfinedSnapBrowserResolvesSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks needs privileges on Windows") // 目标平台限制，不是为了变绿
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	snapRoot := filepath.Join(base, "fake-snap")
	chromeTestWriteFile(t, filepath.Join(snapRoot, "chromium", "chrome"), []byte("\x7fELF"), 0o755)
	link := filepath.Join(base, "bin", "chromium")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(snapRoot, "chromium", "chrome"), link); err != nil {
		t.Fatal(err)
	}

	if chromeIsConfinedSnapBrowser(link) {
		t.Fatal("precondition: symlink outside any snap root is not confined")
	}
	restore := chromeSetSnapRootsForTest(snapRoot)
	defer restore()
	if !chromeIsConfinedSnapBrowser(link) {
		t.Fatal("symlink resolving under a snap root must be confined")
	}
	if _, ok := FindChrome(ChromeEnv{}, &link); ok {
		t.Fatal("FindChrome must reject a symlink into a snap root")
	}
	if chromeIsConfinedSnapBrowser(filepath.Join(base, "missing")) {
		t.Fatal("missing path resolves nothing and is not confined")
	}
}

// chromeSetSnapRootsForTest 把 snap 根换成给定的绝对路径，返回恢复函数。
func chromeSetSnapRootsForTest(roots ...string) func() {
	old := chromeSnapRoots
	chromeSnapRoots = nil
	for _, r := range roots {
		_, parts := chromePathComponents(r)
		chromeSnapRoots = append(chromeSnapRoots, parts)
	}
	return func() { chromeSnapRoots = old }
}

// Go 新增：macOS 分支只看 exists()，不查可执行位，按列表顺序取第一个。
func TestFindChromeDarwinUsesExistsOnly(t *testing.T) {
	root := t.TempDir()
	env := ChromeEnv{GOOS: "darwin", FSRoot: root}
	if _, ok := FindChrome(env, nil); ok {
		t.Fatal("nothing installed")
	}
	canary := filepath.Join(root, "Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary")
	chromeTestWriteFile(t, canary, []byte("x"), 0o644) // 无执行位
	if got, ok := FindChrome(env, nil); !ok || got.Path != canary || got.Label != "Google Chrome Canary" {
		t.Fatalf("canary: %+v %v", got, ok)
	}
	chromium := filepath.Join(root, "Applications/Chromium.app/Contents/MacOS/Chromium")
	chromeTestWriteFile(t, chromium, []byte("x"), 0o644)
	if got, _ := FindChrome(env, nil); got.Path != chromium || got.Label != "Chromium" {
		t.Fatalf("chromium before canary: %+v", got)
	}
	chrome := filepath.Join(root, "Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
	chromeTestWriteFile(t, chrome, []byte("x"), 0o644)
	if got, _ := FindChrome(env, nil); got.Path != chrome || got.Label != "Google Chrome" {
		t.Fatalf("chrome first: %+v", got)
	}
}

// Go 新增：Linux 分支按列表顺序，要求可执行且不是 snap 包装；找不到再走 PATH 搜索。
func TestFindChromeLinuxCandidateOrderAndSnapSkip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permission bits") // 目标平台限制
	}
	root := t.TempDir()
	env := ChromeEnv{GOOS: "linux", FSRoot: root}
	if _, ok := FindChrome(env, nil); ok {
		t.Fatal("nothing installed")
	}
	bin := filepath.Join(root, "usr/bin")
	chromeTestWriteFile(t, filepath.Join(bin, "chrome"), []byte("\x7fELF"), 0o755)
	if got, ok := FindChrome(env, nil); !ok || got.Label != "Chrome" || got.Path != filepath.Join(bin, "chrome") {
		t.Fatalf("chrome: %+v %v", got, ok)
	}
	chromeTestWriteFile(t, filepath.Join(bin, "chromium-browser"), []byte("\x7fELF"), 0o755)
	if got, _ := FindChrome(env, nil); got.Label != "Chromium" || got.Path != filepath.Join(bin, "chromium-browser") {
		t.Fatalf("chromium-browser: %+v", got)
	}
	// 不可执行的 google-chrome 被跳过。
	chromeTestWriteFile(t, filepath.Join(bin, "google-chrome"), []byte("\x7fELF"), 0o644)
	if got, _ := FindChrome(env, nil); got.Label != "Chromium" {
		t.Fatalf("non-exec google-chrome must be skipped: %+v", got)
	}
	// snap 包装的 chromium 被跳过，google-chrome-stable 可用。
	chromeTestWriteFile(t, filepath.Join(bin, "chromium"), []byte("#!/bin/sh\nexec /snap/bin/chromium \"$@\"\n"), 0o755)
	chromeTestWriteFile(t, filepath.Join(bin, "google-chrome-stable"), []byte("\x7fELF"), 0o755)
	if got, _ := FindChrome(env, nil); got.Label != "Google Chrome" || got.Path != filepath.Join(bin, "google-chrome-stable") {
		t.Fatalf("google-chrome-stable: %+v", got)
	}
}

// Go 新增：Windows 分支的根目录顺序、三个候选顺序、只要求 is_file（不查权限位）。
func TestFindChromeWindowsRootsAndOrder(t *testing.T) {
	base := t.TempDir()
	pf, pf86, local := filepath.Join(base, "pf"), filepath.Join(base, "pf86"), filepath.Join(base, "local")
	envMap := map[string]string{"PROGRAMFILES": pf, "PROGRAMFILES(X86)": pf86, "LOCALAPPDATA": local}
	env := ChromeEnv{GOOS: "windows", LookupEnv: func(k string) (string, bool) { v, ok := envMap[k]; return v, ok }}
	if _, ok := FindChrome(env, nil); ok {
		t.Fatal("nothing installed")
	}
	localChrome := filepath.Join(local, "Google", "Chrome", "Application", "chrome.exe")
	chromeTestWriteFile(t, localChrome, []byte("MZ"), 0o644) // 无执行位也算
	if got, ok := FindChrome(env, nil); !ok || got.Path != localChrome || got.Label != "Google Chrome" {
		t.Fatalf("local chrome: %+v %v", got, ok)
	}
	pf86Chromium := filepath.Join(pf86, "Chromium", "Application", "chrome.exe")
	chromeTestWriteFile(t, pf86Chromium, []byte("MZ"), 0o644)
	if got, _ := FindChrome(env, nil); got.Path != pf86Chromium || got.Label != "Chromium" {
		t.Fatalf("PROGRAMFILES(X86) before LOCALAPPDATA: %+v", got)
	}
	pfCanary := filepath.Join(pf, "Google", "Chrome SxS", "Application", "chrome.exe")
	chromeTestWriteFile(t, pfCanary, []byte("MZ"), 0o644)
	if got, _ := FindChrome(env, nil); got.Path != pfCanary || got.Label != "Google Chrome Canary" {
		t.Fatalf("PROGRAMFILES first: %+v", got)
	}
	pfChrome := filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe")
	chromeTestWriteFile(t, pfChrome, []byte("MZ"), 0o644)
	if got, _ := FindChrome(env, nil); got.Path != pfChrome || got.Label != "Google Chrome" {
		t.Fatalf("Chrome before Canary inside a root: %+v", got)
	}
	// 未设置的变量不产生候选；目录不算文件。
	if got := chromeWindowsCandidates(ChromeEnv{}); len(got) != 0 {
		t.Fatalf("no env must yield no candidates: %v", got)
	}
	if err := os.Mkdir(filepath.Join(base, "dir.exe"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 自定义路径在 Windows 上同样不查权限位。
	custom := filepath.Join(base, "custom.exe")
	chromeTestWriteFile(t, custom, []byte("MZ"), 0o644)
	if got, ok := FindChrome(env, &custom); !ok || got.Label != "custom" {
		t.Fatalf("windows custom: %+v %v", got, ok)
	}
}

// Go 新增：PATH 搜索顺序 chrome、chromium、google-chrome，Bin 垫片优先，snap 包装被拒，Windows 补扩展名。
func TestFindChromePathSearch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permission bits") // 目标平台限制
	}
	a, b := t.TempDir(), t.TempDir()
	env := ChromeEnv{GOOS: "freebsd", PathDirs: []string{a, b}} // 非三大平台：没有固定候选，只有 PATH
	if _, ok := FindChrome(env, nil); ok {
		t.Fatal("empty dirs")
	}
	chromeTestWriteFile(t, filepath.Join(b, "google-chrome"), []byte("\x7fELF"), 0o755)
	if got, ok := FindChrome(env, nil); !ok || got.Label != "Google Chrome" || got.Path != filepath.Join(b, "google-chrome") {
		t.Fatalf("google-chrome: %+v %v", got, ok)
	}
	chromeTestWriteFile(t, filepath.Join(b, "chromium"), []byte("\x7fELF"), 0o755)
	if got, _ := FindChrome(env, nil); got.Label != "Chromium" {
		t.Fatalf("chromium before google-chrome: %+v", got)
	}
	// 同名在前一个目录里不可执行时，which 继续找下一个目录。
	chromeTestWriteFile(t, filepath.Join(a, "chromium"), []byte("\x7fELF"), 0o644)
	if got, _ := FindChrome(env, nil); got.Path != filepath.Join(b, "chromium") {
		t.Fatalf("skip non-exec in first dir: %+v", got)
	}
	chromeTestWriteFile(t, filepath.Join(a, "chrome"), []byte("#!/bin/sh\nexec snap run chrome\n"), 0o755)
	if got, _ := FindChrome(env, nil); got.Label != "Chromium" {
		t.Fatalf("snap wrapper named chrome must be rejected, falling through to chromium: %+v", got)
	}
	// Bin 垫片优先于 PathDirs；垫片坏了就是找不到，不回退。
	shim := filepath.Join(t.TempDir(), "my-chrome")
	chromeTestWriteFile(t, shim, []byte("\x7fELF"), 0o755)
	env.Bin = map[string]string{"chrome": shim}
	if got, _ := FindChrome(env, nil); got.Path != shim || got.Label != "Chrome" {
		t.Fatalf("shim: %+v", got)
	}
	env.Bin = map[string]string{"chrome": filepath.Join(t.TempDir(), "gone")}
	if got, _ := FindChrome(env, nil); got.Label != "Chromium" {
		t.Fatalf("broken shim must fall through to the next program name: %+v", got)
	}
	// 自定义路径权威：即使 PATH 里有浏览器，缺失的自定义路径也不回退。
	missing := filepath.Join(a, "nope")
	if _, ok := FindChrome(env, &missing); ok {
		t.Fatal("custom path is authoritative")
	}
}

func TestChromeWhichWindowsPathExt(t *testing.T) {
	dir := t.TempDir()
	chromeTestWriteFile(t, filepath.Join(dir, "chromium.cmd"), []byte("@echo off"), 0o644)
	env := ChromeEnv{GOOS: "windows", PathDirs: []string{dir}}
	if got, ok := chromeWhich(env, "chromium"); !ok || got != filepath.Join(dir, "chromium.cmd") {
		t.Fatalf("PathExt default: %q %v", got, ok)
	}
	env.PathExt = []string{".exe"}
	if _, ok := chromeWhich(env, "chromium"); ok {
		t.Fatal("custom PathExt must replace the defaults")
	}
	if got, ok := FindChrome(ChromeEnv{GOOS: "windows", PathDirs: []string{dir}}, nil); !ok || got.Label != "Chromium" {
		t.Fatalf("FindChrome via PathExt: %+v %v", got, ok)
	}
}

// Go 新增：GOOS 为空取运行系统；LookupEnv 为 nil 视为全部未设置。
func TestChromeEnvDefaults(t *testing.T) {
	var env ChromeEnv
	if env.goos() != runtime.GOOS {
		t.Fatalf("goos default: %s", env.goos())
	}
	if _, ok := env.lookupEnv("X"); ok || env.getenv("X") != "" {
		t.Fatal("nil LookupEnv must report unset")
	}
}

func TestChromeResolveInvocation(t *testing.T) {
	notFile := func(string) bool { return false }
	noEnv := func(string) string { return "" }
	// Unix 恒等。
	p, a, err := ChromeResolveInvocation("linux", "/x/run.cmd", []string{"a"}, noEnv, notFile)
	if err != nil || p != "/x/run.cmd" || !reflect.DeepEqual(a, []string{"a"}) {
		t.Fatalf("unix identity: %q %q %v", p, a, err)
	}
	// Windows .cmd 经 cmd.exe /D /S /C call，参数保持独立。
	p, a, err = ChromeResolveInvocation("windows", `C:\x\chrome.cmd`, []string{"--version"}, noEnv, notFile)
	if err != nil || p != "cmd.exe" || !reflect.DeepEqual(a, []string{"/D", "/S", "/C", "call", `C:\x\chrome.cmd`, "--version"}) {
		t.Fatalf("cmd: %q %q %v", p, a, err)
	}
	// ComSpec 存在且是文件时使用。
	getenv := func(k string) string {
		if k == "ComSpec" {
			return `C:\Windows\System32\cmd.exe`
		}
		return ""
	}
	if p, _, _ := ChromeResolveInvocation("windows", "a.bat", nil, getenv, func(string) bool { return true }); p != `C:\Windows\System32\cmd.exe` {
		t.Fatalf("ComSpec: %q", p)
	}
	// shell 元字符被拒。
	for _, bad := range []string{"a&b", "a|b", "a<b", "a>b", "a^b", "a%b", "a!b", `a"b`, "a\nb", ""} {
		if _, _, err := ChromeResolveInvocation("windows", "x.cmd", []string{bad}, noEnv, notFile); err == nil {
			t.Errorf("argument %q must be rejected", bad)
		}
	}
	// .ps1 经 PowerShell -File。
	p, a, err = ChromeResolveInvocation("windows", "x.PS1", []string{"1"}, noEnv, notFile)
	if err != nil || p != "powershell.exe" || !reflect.DeepEqual(a, []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", "x.PS1", "1"}) {
		t.Fatalf("ps1: %q %q %v", p, a, err)
	}
	// .exe 不变。
	if p, _, _ := ChromeResolveInvocation("windows", "chrome.exe", nil, noEnv, notFile); p != "chrome.exe" {
		t.Fatalf("exe: %q", p)
	}
}

func TestChromeCommandWithArgsUsesExplicitEnvOnly(t *testing.T) {
	cmd, err := ChromeCommandWithArgs(context.Background(), ChromeEnv{GOOS: "linux", Env: []string{"A=1"}}, "/bin/x", []string{"y"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cmd.Env, []string{"A=1"}) || cmd.Args[len(cmd.Args)-1] != "y" {
		t.Fatalf("env/args: %v %v", cmd.Env, cmd.Args)
	}
	cmd, _ = ChromeCommandWithArgs(context.Background(), ChromeEnv{GOOS: "linux"}, "/bin/x", nil)
	if cmd.Env == nil {
		t.Fatal("nil Env would make the child inherit the process environment")
	}
}

// Go 新增：Bridge 脚本解析（bridge_script_source）。
func TestBridgeScriptSource(t *testing.T) {
	env := func(m map[string]string) ChromeEnv {
		return ChromeEnv{LookupEnv: func(k string) (string, bool) { v, ok := m[k]; return v, ok }}
	}
	if got, err := BridgeScriptSource(ChromeEnv{}, "a.mjs", "embedded"); err != nil || got != "embedded" {
		t.Fatalf("unset root uses the embedded copy: %q %v", got, err)
	}
	root := t.TempDir()
	e := env(map[string]string{"XSEC_BROWSER_BRIDGE_ROOT": root})
	if _, err := BridgeScriptSource(e, "a.mjs", "embedded"); err == nil || !strings.HasPrefix(err.Error(), "packed browser bridge a.mjs is unavailable: ") {
		t.Fatalf("missing: %v", err)
	}
	chromeTestWriteFile(t, filepath.Join(root, "a.mjs"), []byte("packed"), 0o644)
	if got, err := BridgeScriptSource(e, "a.mjs", "embedded"); err != nil || got != "packed" {
		t.Fatalf("packed: %q %v", got, err)
	}
	if err := os.Mkdir(filepath.Join(root, "dir.mjs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := BridgeScriptSource(e, "dir.mjs", ""); err == nil || err.Error() != "packed browser bridge dir.mjs is not a regular file" {
		t.Fatalf("directory: %v", err)
	}
	chromeTestWriteFile(t, filepath.Join(root, "bad.mjs"), []byte{0xff, 0xfe}, 0o644)
	if _, err := BridgeScriptSource(e, "bad.mjs", ""); err == nil || !strings.HasPrefix(err.Error(), "read packed browser bridge bad.mjs: ") {
		t.Fatalf("invalid utf-8: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(root, "a.mjs"), filepath.Join(root, "link.mjs")); err != nil {
			t.Fatal(err)
		}
		if _, err := BridgeScriptSource(e, "link.mjs", ""); err == nil || err.Error() != "packed browser bridge link.mjs is not a regular file" {
			t.Fatalf("symlink must be rejected: %v", err)
		}
	}
	// 设置为空串也算设置（var_os 语义）：按相对路径找，不回退到内嵌副本。
	if _, err := BridgeScriptSource(env(map[string]string{"XSEC_BROWSER_BRIDGE_ROOT": ""}), "definitely-missing-bridge.mjs", "embedded"); err == nil {
		t.Fatal("empty-but-set root must not use the embedded copy")
	}
}

// Go 新增：node_binary。
func TestNodeBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permission bits") // 目标平台限制
	}
	dir := t.TempDir()
	node := filepath.Join(dir, "node")
	chromeTestWriteFile(t, node, []byte("x"), 0o755)
	mk := func(m map[string]string) ChromeEnv {
		return ChromeEnv{GOOS: "linux", PathDirs: []string{dir}, LookupEnv: func(k string) (string, bool) { v, ok := m[k]; return v, ok }}
	}

	if got, err := NodeBinary(mk(nil)); err != nil || got != node {
		t.Fatalf("PATH search: %q %v", got, err)
	}
	if _, err := NodeBinary(ChromeEnv{GOOS: "linux", PathDirs: []string{t.TempDir()}}); err == nil || err.Error() != "node executable not found" {
		t.Fatalf("not found: %v", err)
	}
	explicit := filepath.Join(t.TempDir(), "my-node")
	chromeTestWriteFile(t, explicit, []byte("x"), 0o644) // 显式路径只要求是普通文件
	if got, err := NodeBinary(mk(map[string]string{"XSEC_BROWSER_NODE_PATH": explicit})); err != nil || got != explicit {
		t.Fatalf("explicit: %q %v", got, err)
	}
	if _, err := NodeBinary(mk(map[string]string{"XSEC_BROWSER_NODE_PATH": filepath.Join(dir, "missing")})); err == nil || !strings.HasPrefix(err.Error(), "configured browser Node runtime is unavailable: ") {
		t.Fatalf("missing explicit must not fall back to PATH: %v", err)
	}
	if _, err := NodeBinary(mk(map[string]string{"XSEC_BROWSER_NODE_PATH": dir})); err == nil || err.Error() != "configured browser Node runtime is not a regular file" {
		t.Fatalf("directory: %v", err)
	}
	if _, err := NodeBinary(mk(map[string]string{"XSEC_BROWSER_NODE_PATH": ""})); err == nil || !strings.HasPrefix(err.Error(), "configured browser Node runtime is unavailable: ") {
		t.Fatalf("set-but-empty is an error, not unset: %v", err)
	}
}

// Go 新增：node_module_root_for。
func TestNodeModuleRootFor(t *testing.T) {
	envRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(envRoot, "node_modules", "cloakbrowser"), 0o755); err != nil {
		t.Fatal(err)
	}
	mk := func(root string, starts ...string) ChromeEnv {
		return ChromeEnv{NodeSearchStarts: starts, LookupEnv: func(k string) (string, bool) {
			if k == "XSEC_NODE_MODULE_ROOT" && root != "" {
				return root, true
			}
			return "", false
		}}
	}
	if got, ok := NodeModuleRootFor(mk(envRoot), "cloakbrowser"); !ok || got != envRoot {
		t.Fatalf("env root: %q %v", got, ok)
	}
	// 环境根里没有该包时回落到搜索起点。
	if _, ok := NodeModuleRootFor(mk(envRoot), "playwright-core"); ok {
		t.Fatal("package absent everywhere")
	}

	ws := t.TempDir()
	chromeTestWriteFile(t, filepath.Join(ws, "package.json"), []byte("{}"), 0o644)
	if err := os.MkdirAll(filepath.Join(ws, "node_modules", "playwright-core"), 0o755); err != nil {
		t.Fatal(err)
	}
	deep := filepath.Join(ws, "a", "b", "c")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, ok := NodeModuleRootFor(mk("", t.TempDir(), deep), "playwright-core"); !ok || got != ws {
		t.Fatalf("ancestor search: %q %v", got, ok)
	}
	// 同时需要 package.json 与 node_modules/<pkg>。
	ws2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws2, "node_modules", "playwright-core"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, ok := NodeModuleRootFor(mk("", ws2), "playwright-core"); ok {
		t.Fatal("package.json is required")
	}
}

func TestChromeParseCloakLaunchConfig(t *testing.T) {
	ok, err := chromeParseCloakLaunchConfig([]byte(`{"executablePath":"/x/chrome","args":["a","b"],"env":{"K":"V"},"extra":1}`))
	if err != nil || ok.Path != "/x/chrome" || ok.Label != "CloakBrowser Chromium" || !reflect.DeepEqual(ok.Args, []string{"a", "b"}) || !reflect.DeepEqual(ok.Env, map[string]string{"K": "V"}) {
		t.Fatalf("ok: %+v %v", ok, err)
	}
	noEnv, err := chromeParseCloakLaunchConfig([]byte(`{"executablePath":"/x","args":[]}`))
	if err != nil || noEnv.Env == nil || len(noEnv.Env) != 0 || noEnv.Args == nil {
		t.Fatalf("env defaults to empty: %+v %v", noEnv, err)
	}
	for _, bad := range []string{
		``, `[]`, `null`, `{"args":[]}`, `{"executablePath":"/x"}`, `{"executablePath":null,"args":[]}`,
		`{"executablePath":"/x","args":null}`, `{"executablePath":"/x","args":[1]}`,
		`{"executablePath":"/x","args":[],"env":null}`, `{"executablePath":"/x","args":[],"env":{"K":1}}`,
		`{"executablePath":"/x","args":[]} trailing`,
	} {
		if _, err := chromeParseCloakLaunchConfig([]byte(bad)); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
}

func TestChromeCompactJSONMatchesSerdeShape(t *testing.T) {
	got, err := chromeCompactJSON(map[string]any{"headless": true, "args": []string{"--proxy-bypass-list=<-loopback>", "&"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"args":["--proxy-bypass-list=<-loopback>","&"],"headless":true}`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
