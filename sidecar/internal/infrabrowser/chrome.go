package browser

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// 本文件对应 Rust crates/xsec-browser/src/launcher.rs：Chrome/Chromium 发现、启动参数、Node 与桥脚本解析、
// CloakBrowser 启动配置。逐项对照见 go/docs/e01/e05c-chrome-correspondence.md。
//
// 与 Rust 的结构性差异只有一处：Go 不读进程环境变量、不读进程 PATH、不读当前目录与可执行文件位置，
// 这些输入全部由 ChromeEnv 显式传入，所以三个系统的每个分支都能在 Linux 上用临时目录测试。
// Rust 里按 #[cfg(target_os)] 编译期选择的分支，在这里按 ChromeEnv.GOOS 运行期选择（Linux 专属的
// setuid 沙盒检查除外，它依赖 syscall.Stat_t，见 chrome_linux.go / chrome_other.go）。

//go:embed cloak_launch.mjs
var cloakLaunchScript string

// ChromeEnv 是 Chrome 发现与 Node 解析的全部外部输入。零值可用：没有环境变量、没有搜索目录。
type ChromeEnv struct {
	// GOOS 决定走哪一组候选路径与可执行判定，空表示 runtime.GOOS。
	GOOS string
	// LookupEnv 代替 std::env::var_os（区分“未设置”和“设置为空串”）。nil 表示所有变量都未设置。
	// Windows 上调用方负责大小写不敏感（os.LookupEnv 本身就是）。
	LookupEnv func(key string) (string, bool)
	// PathDirs 代替进程 PATH，按顺序搜索（config.Procs.PathDirs）。
	PathDirs []string
	// Bin 是程序名到绝对路径的固定映射，优先于 PathDirs（config.Procs.Bin）。Rust 没有这一层；
	// 为空时与 Rust 的 which::which 一致。
	Bin map[string]string
	// PathExt 是 Windows 上依次尝试的扩展名，空表示 .exe .cmd .bat .com（config.Procs.PathExt）。
	PathExt []string
	// FSRoot 非空时作为 macOS/Linux 固定候选路径（/Applications/...、/usr/bin/...）的前缀，仅供测试把
	// 固定绝对路径重定向到临时目录；生产保持空，行为与 Rust 完全一致。
	FSRoot string
	// Env 是 Chrome --version、node 子进程的基础环境（"K=V"），代替 Rust 子进程继承的进程环境。
	Env []string
	// TempDir 代替 std::env::temp_dir()，CloakBrowser 启动脚本写在这里。
	TempDir string
	// NodeSearchStarts 代替 Rust 的搜索起点（当前目录、CARGO_MANIFEST_DIR、可执行文件所在目录）。
	// Go 没有编译期源码目录，所以起点由调用方给出，应是绝对路径。
	NodeSearchStarts []string
}

func (e ChromeEnv) goos() string {
	if e.GOOS == "" {
		return runtime.GOOS
	}
	return e.GOOS
}

// PlainPath returns p as Node accepts it on the command line. On Windows a verbatim path (`\\?\C:\...`, `\\?\UNC\...`)
// is rewritten to the drive or UNC form, because Node fails on the verbatim script path (#1484 reports EISDIR). Every
// other path, and every path off Windows, is returned unchanged.
func (e ChromeEnv) PlainPath(p string) string {
	if e.goos() != "windows" {
		return p
	}
	if rest, ok := strings.CutPrefix(p, `\\?\UNC\`); ok {
		return `\\` + rest
	}
	if rest, ok := strings.CutPrefix(p, `\\?\`); ok {
		return rest
	}
	return p
}

func (e ChromeEnv) lookupEnv(key string) (string, bool) {
	if e.LookupEnv == nil {
		return "", false
	}
	return e.LookupEnv(key)
}

func (e ChromeEnv) getenv(key string) string {
	v, _ := e.lookupEnv(key)
	return v
}

// ChromePath 是找到的浏览器路径加标签（ChromePath）。
type ChromePath struct {
	Path  string
	Label string
}

type chromeCandidate struct{ path, label string }

// chromeMacOSCandidates 对应 MACOS_CANDIDATES。
var chromeMacOSCandidates = []chromeCandidate{
	{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "Google Chrome"},
	{"/Applications/Chromium.app/Contents/MacOS/Chromium", "Chromium"},
	{"/Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary", "Google Chrome Canary"},
}

// chromeLinuxCandidates 对应 LINUX_CANDIDATES（不含 snap）。
var chromeLinuxCandidates = []chromeCandidate{
	{"/usr/bin/google-chrome", "Google Chrome"},
	{"/usr/bin/google-chrome-stable", "Google Chrome"},
	{"/usr/bin/chromium", "Chromium"},
	{"/usr/bin/chromium-browser", "Chromium"},
	{"/usr/bin/chrome", "Chrome"},
}

// chromeWindowsCandidates 对应 windows_candidates：根目录依次取 PROGRAMFILES、PROGRAMFILES(X86)、LOCALAPPDATA
// （设置过就算，包括空串），每个根下依次三个候选。
func chromeWindowsCandidates(env ChromeEnv) []chromeCandidate {
	var roots []string
	for _, key := range []string{"PROGRAMFILES", "PROGRAMFILES(X86)", "LOCALAPPDATA"} {
		if v, ok := env.lookupEnv(key); ok {
			roots = append(roots, v)
		}
	}
	var out []chromeCandidate
	for _, root := range roots {
		out = append(out,
			chromeCandidate{filepath.Join(root, filepath.FromSlash("Google/Chrome/Application/chrome.exe")), "Google Chrome"},
			chromeCandidate{filepath.Join(root, filepath.FromSlash("Google/Chrome SxS/Application/chrome.exe")), "Google Chrome Canary"},
			chromeCandidate{filepath.Join(root, filepath.FromSlash("Chromium/Application/chrome.exe")), "Chromium"},
		)
	}
	return out
}

// FindChrome 找已安装的 Chrome/Chromium（find_chrome）。返回第一个存在的候选，或者存在的 custom。
//
// custom 非 nil 时是权威的：缺失就返回 false，不回退到默认位置（回退会掩盖配置错误，测试里还会拉起真浏览器）。
func FindChrome(env ChromeEnv, custom *string) (ChromePath, bool) {
	goos := env.goos()
	if custom != nil {
		if chromeIsUsableCandidate(goos, *custom) {
			return ChromePath{Path: *custom, Label: "custom"}, true
		}
		return ChromePath{}, false
	}
	switch goos {
	case "darwin":
		// Rust 的 macOS 分支只用 exists()，不查可执行位，也不查 snap。
		for _, c := range chromeMacOSCandidates {
			p := chromeRooted(env, c.path)
			if _, err := os.Stat(p); err == nil {
				return ChromePath{Path: p, Label: c.label}, true
			}
		}
	case "windows":
		for _, c := range chromeWindowsCandidates(env) {
			if chromeIsFile(c.path) {
				return ChromePath{Path: c.path, Label: c.label}, true
			}
		}
	case "linux":
		for _, c := range chromeLinuxCandidates {
			p := chromeRooted(env, c.path)
			if chromeIsUsableCandidate(goos, p) {
				return ChromePath{Path: p, Label: c.label}, true
			}
		}
	}
	for _, c := range []chromeCandidate{{"chrome", "Chrome"}, {"chromium", "Chromium"}, {"google-chrome", "Google Chrome"}} {
		if p, ok := chromeWhich(env, c.path); ok && chromeIsUsableCandidate(goos, p) {
			return ChromePath{Path: p, Label: c.label}, true
		}
	}
	return ChromePath{}, false
}

func chromeRooted(env ChromeEnv, abs string) string {
	if env.FSRoot == "" {
		return abs
	}
	return filepath.Join(env.FSRoot, filepath.FromSlash(abs))
}

func chromeIsFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// chromeWhich 代替 which::which：先看 Bin 垫片，再按顺序搜索 PathDirs。
// Unix 要求可执行的普通文件；Windows 按 PathExt 补扩展名。
func chromeWhich(env ChromeEnv, name string) (string, bool) {
	goos := env.goos()
	if p, ok := env.Bin[name]; ok {
		return p, chromeExecutableFile(goos, p)
	}
	exts := []string{""}
	if goos == "windows" {
		exts = env.PathExt
		if len(exts) == 0 {
			exts = []string{".exe", ".cmd", ".bat", ".com"}
		}
		if slicesContainsFold(exts, filepath.Ext(name)) {
			exts = []string{""}
		}
	}
	for _, dir := range env.PathDirs {
		for _, ext := range exts {
			p := filepath.Join(dir, name+ext)
			if chromeExecutableFile(goos, p) {
				return p, true
			}
		}
	}
	return "", false
}

func slicesContainsFold(list []string, s string) bool {
	if s == "" {
		return false
	}
	for _, v := range list {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}

// chromeIsUsableCandidate 对应 is_usable_chrome_candidate。
func chromeIsUsableCandidate(goos, path string) bool {
	return chromeExecutableFile(goos, path) && !chromeIsConfinedSnapBrowser(path)
}

// chromeExecutableFile 对应 executable_file：普通文件，且（类 Unix 上）任一执行位已置；Windows 上不查权限位。
func chromeExecutableFile(goos, path string) bool {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	if goos == "windows" {
		return true
	}
	return fi.Mode().Perm()&0o111 != 0
}

// chromeIsConfinedSnapBrowser 对应 is_confined_snap_browser。
// Snap Chromium 读不了 xSec 的隐藏 XDG --user-data-dir 与扩展路径，把它当作可用会让首次运行看似完成而会话起不来。
func chromeIsConfinedSnapBrowser(path string) bool {
	if chromePathIsUnderSnapRoot(path) {
		return true
	}
	if resolved, err := chromeCanonicalize(path); err == nil && chromePathIsUnderSnapRoot(resolved) {
		return true
	}
	return chromeIsSnapBrowserWrapperScript(path)
}

// chromeCanonicalize 对应 Path::canonicalize：绝对路径且解析全部符号链接，路径不存在时报错。
func chromeCanonicalize(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// chromePathComponents 近似 Path::components：只在 "/" 与（Windows 上的）"\" 处切分，丢弃空段和 "."，保留 ".."；
// 前导分隔符记为根。第一个返回值表示有根。
func chromePathComponents(path string) (bool, []string) {
	path = filepath.ToSlash(path)
	rooted := strings.HasPrefix(path, "/")
	var parts []string
	for _, seg := range strings.Split(path, "/") {
		if seg == "" || seg == "." {
			continue
		}
		parts = append(parts, seg)
	}
	return rooted, parts
}

// chromePathIsUnderSnapRoot 对应 path_is_under_snap_root：Path::starts_with 按路径分量比较，所以 /snapx 不算。
func chromePathIsUnderSnapRoot(path string) bool {
	rooted, parts := chromePathComponents(path)
	if !rooted {
		return false
	}
	has := func(prefix ...string) bool {
		if len(parts) < len(prefix) {
			return false
		}
		for i, p := range prefix {
			if parts[i] != p {
				return false
			}
		}
		return true
	}
	for _, root := range chromeSnapRoots {
		if has(root...) {
			return true
		}
	}
	return false
}

// chromeSnapRoots 是 path_is_under_snap_root 里的两个根：/snap 与 /var/lib/snapd/snap（按路径分量）。
// 做成变量只为让测试能把根换成临时目录来覆盖符号链接解析分支；生产代码不改它。
var chromeSnapRoots = [][]string{{"snap"}, {"var", "lib", "snapd", "snap"}}

// chromeSnapWrapperMaxBytes 对应 MAX_WRAPPER_BYTES。
const chromeSnapWrapperMaxBytes = 16 * 1024

// chromeIsSnapBrowserWrapperScript 对应 is_snap_browser_wrapper_script：
// 不超过 16 KiB 的普通文件，以 "#!" 开头，且（ASCII 小写后）含四个 snap 标记之一。
func chromeIsSnapBrowserWrapperScript(path string) bool {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > chromeSnapWrapperMaxBytes {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, chromeSnapWrapperMaxBytes))
	if err != nil || !bytes.HasPrefix(data, []byte("#!")) {
		return false
	}
	lower := chromeASCIILower(data)
	for _, marker := range []string{"/snap/bin/chromium", "/snap/bin/chrome", "snap run chromium", "snap run chrome"} {
		if bytes.Contains(lower, []byte(marker)) {
			return true
		}
	}
	return false
}

// chromeASCIILower 对应 to_ascii_lowercase：只折叠 A-Z（bytes.ToLower 会折叠 Unicode，例如开尔文符号）。
func chromeASCIILower(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return out
}

// BrowserLaunchConfig 是解析好的浏览器启动配置（BrowserLaunchConfig）。
type BrowserLaunchConfig struct {
	Path  string
	Label string
	Args  []string
	Env   map[string]string
}

// NodeModuleRootFor 找含 node_modules/<package> 的根目录（node_module_root_for）。
//
// 先看 XSEC_NODE_MODULE_ROOT；再对 env.NodeSearchStarts 逐个向上找同时有 package.json 和 node_modules/<package> 的祖先。
func NodeModuleRootFor(env ChromeEnv, pkg string) (string, bool) {
	if root, ok := env.lookupEnv("XSEC_NODE_MODULE_ROOT"); ok {
		if _, err := os.Stat(filepath.Join(root, "node_modules", pkg)); err == nil {
			return root, true
		}
	}
	for _, start := range env.NodeSearchStarts {
		for dir := start; ; {
			if chromeExists(filepath.Join(dir, "package.json")) && chromeExists(filepath.Join(dir, "node_modules", pkg)) {
				return dir, true
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return "", false
}

func chromeExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// NodeBinary 解析浏览器运行时用的 Node 可执行文件（node_binary）。
// 打包的浏览器 sidecar 通过 XSEC_BROWSER_NODE_PATH 给出显式路径，优先使用，让它的 Playwright/CloakBrowser 运行时自包含；
// 否则在 Bin/PathDirs 里找 node。
func NodeBinary(env ChromeEnv) (string, error) {
	if value, ok := env.lookupEnv("XSEC_BROWSER_NODE_PATH"); ok {
		fi, err := os.Stat(value)
		if err != nil {
			return "", fmt.Errorf("configured browser Node runtime is unavailable: %v", err)
		}
		if !fi.Mode().IsRegular() {
			return "", errors.New("configured browser Node runtime is not a regular file")
		}
		return value, nil
	}
	if p, ok := chromeWhich(env, "node"); ok {
		return p, nil
	}
	return "", errors.New("node executable not found")
}

// BridgeScriptSource 解析浏览器桥脚本（bridge_script_source）。
// Browser MCP 只在验证过打包运行时清单之后才设置 XSEC_BROWSER_BRIDGE_ROOT；核心 Desktop 启动不设置它，继续使用编译进来的副本。
func BridgeScriptSource(env ChromeEnv, name, embedded string) (string, error) {
	root, ok := env.lookupEnv("XSEC_BROWSER_BRIDGE_ROOT")
	if !ok {
		return embedded, nil
	}
	path := filepath.Join(root, name)
	fi, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("packed browser bridge %s is unavailable: %v", name, err)
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("packed browser bridge %s is not a regular file", name)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read packed browser bridge %s: %v", name, err)
	}
	if !utf8.Valid(data) {
		return "", fmt.Errorf("read packed browser bridge %s: stream did not contain valid UTF-8", name)
	}
	return string(data), nil
}

// CloakLaunchScript 返回编译进来的 cloak_launch.mjs（include_str!("cloak_launch.mjs")）。
func CloakLaunchScript() string { return cloakLaunchScript }

// ChromeResolveInvocation 把可执行文件或脚本入口解析成结构化调用（xsec_core::process_invocation::resolve_command_invocation）。
//
// 这是 go/internal/infra/proxy/mitm.ResolveInvocation 的副本：mitm 包的依赖闭包带着 store 与 SQLite，
// 为一个几十行的纯函数让浏览器包背上它们不值得。两份必须一起改，mitm/invocation.go 里有同样的说明性注释，
// 并且 chrome_test.go 的 TestChromeResolveInvocation* 固定了行为。
func ChromeResolveInvocation(goos, program string, args []string, getenv func(string) string, isFile func(string) bool) (string, []string, error) {
	if goos == "windows" {
		switch strings.ToLower(strings.TrimPrefix(filepath.Ext(program), ".")) {
		case "cmd", "bat":
			resolved := []string{"/D", "/S", "/C", "call"}
			for _, v := range append([]string{program}, args...) {
				if !chromeWindowsShellSafe(v) {
					return "", nil, fmt.Errorf("拒绝通过 Windows 批处理启动包含 shell 元字符的参数: %s", program)
				}
				resolved = append(resolved, v)
			}
			return chromeWindowsCommandProcessor(getenv, isFile), resolved, nil
		case "ps1":
			resolved := []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", program}
			return chromeWindowsPowerShell(getenv, isFile), append(resolved, args...), nil
		}
	}
	return program, append([]string(nil), args...), nil
}

func chromeWindowsShellSafe(v string) bool {
	return v != "" && !strings.ContainsAny(v, "\x00\r\n&|<>^%!\"")
}

func chromeWindowsCommandProcessor(getenv func(string) string, isFile func(string) bool) string {
	for _, k := range []string{"ComSpec", "COMSPEC"} {
		if p := getenv(k); p != "" {
			if isFile(p) {
				return p
			}
			break
		}
	}
	return "cmd.exe"
}

func chromeWindowsPowerShell(getenv func(string) string, isFile func(string) bool) string {
	for _, k := range []string{"SystemRoot", "WINDIR"} {
		if root := getenv(k); root != "" {
			if p := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"); isFile(p) {
				return p
			}
			break
		}
	}
	return "powershell.exe"
}

// ChromeCommandWithArgs 构造可执行文件或 Windows 脚本入口的子进程命令（command_with_args）。
// 子进程环境是 env.Env（显式，非 nil），不继承进程环境；Windows 上不弹控制台窗口。
func ChromeCommandWithArgs(ctx context.Context, env ChromeEnv, program string, args []string) (*exec.Cmd, error) {
	prog, resolved, err := ChromeResolveInvocation(env.goos(), program, args, env.getenv, chromeIsFile)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, prog, resolved...)
	cmd.Env = append([]string{}, env.Env...)
	chromeHideConsoleWindow(cmd)
	return cmd, nil
}

// cloakLaunchTimeout 是 node 取启动配置的上限。Rust 没有超时（node 卡住会一直卡住）；Go 每次调用带截止时间（R11）。
const cloakLaunchTimeout = 60 * time.Second

// chromeVersionTimeout 是 chrome --version 的上限，同上。
const chromeVersionTimeout = 10 * time.Second

// cloakDownloadTimeout 是 node 脚本确认浏览器二进制就绪的上限：首次使用要下载约 200 MB 的 Chromium，
// 慢网络下远超取启动配置的 60 秒。
const cloakDownloadTimeout = 15 * time.Minute

// cloakAutoUpdateEnv 关掉 cloakbrowser 自己的后台更新检查：浏览器版本由插件与宿主决定，启动脚本也不该为一次更新检查挂在网络上。
const cloakAutoUpdateEnv = "CLOAKBROWSER_AUTO_UPDATE=false"

// runCloakScript 用 node 运行 cloak_launch.mjs，payload 是传给脚本的 JSON，返回脚本的 stdout。
// 脚本写到 TempDir/xsec-cloakbrowser-launch-<pid>.mjs 且不清理（同 Rust）；退出码非零时错误是去空白的 stderr，没有 stderr 则是 failure。
func runCloakScript(ctx context.Context, env ChromeEnv, payload map[string]any, timeout time.Duration, failure string) ([]byte, error) {
	node, err := NodeBinary(env)
	if err != nil {
		return nil, err
	}
	script := filepath.Join(env.PlainPath(env.TempDir), fmt.Sprintf("xsec-cloakbrowser-launch-%d.mjs", os.Getpid()))
	source, err := BridgeScriptSource(env, "cloak_launch.mjs", cloakLaunchScript)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(script, []byte(source), 0o666); err != nil {
		return nil, err
	}
	encoded, err := chromeCompactJSON(payload)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd, err := ChromeCommandWithArgs(ctx, env, node, []string{script, encoded})
	if err != nil {
		return nil, err
	}
	cmd.Env = append(cmd.Env, cloakAutoUpdateEnv)
	for _, key := range []string{"CLOAKBROWSER_CACHE_DIR", "CLOAKBROWSER_BINARY_PATH", "CLOAKBROWSER_VERSION"} {
		if v, ok := env.lookupEnv(key); ok && strings.TrimSpace(v) != "" {
			cmd.Env = setEnvEntry(cmd.Env, key, strings.TrimSpace(v))
		}
	}
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if root, ok := NodeModuleRootFor(env, "cloakbrowser"); ok {
		cmd.Dir = root
		cmd.Env = append(cmd.Env, "XSEC_NODE_MODULE_ROOT="+root)
	}
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return nil, err
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, errors.New(msg)
		}
		return nil, errors.New(failure)
	}
	return stdout.Bytes(), nil
}

func setEnvEntry(env []string, key, value string) []string {
	prefix := key + "="
	for i, kv := range env {
		eq := strings.IndexByte(kv, '=')
		if eq > 0 && strings.EqualFold(kv[:eq], key) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}

// CloakbrowserLaunchConfig 让 CloakBrowser 的 node 脚本算出浏览器路径、参数和环境（cloakbrowser_launch_config）。
//
// 传给脚本的 JSON 是 {"args":[...],"headless":b}（serde_json 的键按字典序）。
func CloakbrowserLaunchConfig(ctx context.Context, env ChromeEnv, baseArgs []string, headless bool) (BrowserLaunchConfig, error) {
	if baseArgs == nil {
		baseArgs = []string{}
	}
	out, err := runCloakScript(ctx, env, map[string]any{"headless": headless, "args": baseArgs}, cloakLaunchTimeout, "cloakbrowser launch config failed")
	if err != nil {
		return BrowserLaunchConfig{}, err
	}
	return chromeParseCloakLaunchConfig(out)
}

// CloakbrowserEnsureBinary 只让 CloakBrowser 确认 Chromium 二进制已经在缓存里，缺失时下载。
// 首次使用在一个全新的 HOME 下要下载整个浏览器，耗时取决于网络；它和取启动配置分开，调用方才能把下载放到后台、不占住一次工具调用。
func CloakbrowserEnsureBinary(ctx context.Context, env ChromeEnv) error {
	_, err := runCloakScript(ctx, env, map[string]any{"ensureOnly": true}, cloakDownloadTimeout, "cloakbrowser binary check failed")
	return err
}

// chromeCompactJSON 紧凑序列化且不转义 < > &（serde_json 不转义，参数里有 "<-loopback>"）。
func chromeCompactJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// chromeParseCloakLaunchConfig 对应 CloakLaunchConfig 的 serde 反序列化：
// executablePath（字符串）和 args（字符串数组）必须有，env 缺省为空、给了就必须是字符串到字符串的对象，未知字段忽略。
func chromeParseCloakLaunchConfig(data []byte) (BrowserLaunchConfig, error) {
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return BrowserLaunchConfig{}, err
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return BrowserLaunchConfig{}, errors.New("invalid type: expected struct CloakLaunchConfig")
	}
	path, ok := obj["executablePath"].(string)
	if !ok {
		return BrowserLaunchConfig{}, errors.New("missing or invalid field `executablePath`")
	}
	argsRaw, ok := obj["args"].([]any)
	if !ok {
		return BrowserLaunchConfig{}, errors.New("missing or invalid field `args`")
	}
	args := make([]string, 0, len(argsRaw))
	for _, a := range argsRaw {
		s, ok := a.(string)
		if !ok {
			return BrowserLaunchConfig{}, errors.New("invalid type in `args`: expected a string")
		}
		args = append(args, s)
	}
	env := map[string]string{}
	if v, present := obj["env"]; present {
		m, ok := v.(map[string]any)
		if !ok {
			return BrowserLaunchConfig{}, errors.New("invalid field `env`: expected a map")
		}
		for k, val := range m {
			s, ok := val.(string)
			if !ok {
				return BrowserLaunchConfig{}, errors.New("invalid type in `env`: expected a string")
			}
			env[k] = s
		}
	}
	return BrowserLaunchConfig{Path: path, Label: "CloakBrowser Chromium", Args: args, Env: env}, nil
}

// ChromeVersion 返回 `<chrome> --version` 去空白后的输出（chrome_version）；起不来或输出为空返回 false。
// 与 Rust 一样不看退出码。Go 额外带 10 秒上限（Rust 没有）。
func ChromeVersion(ctx context.Context, env ChromeEnv, path string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, chromeVersionTimeout)
	defer cancel()
	cmd, err := ChromeCommandWithArgs(ctx, env, path, []string{"--version"})
	if err != nil {
		return "", false
	}
	cmd.WaitDelay = 2 * time.Second
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return "", false
		}
	}
	v := strings.TrimSpace(string(bytes.ToValidUTF8(stdout.Bytes(), []byte("�"))))
	if v == "" {
		return "", false
	}
	return v, true
}

// ChromeLaunchOptions 是带专用 profile 与代理的 Chrome 启动配置（ChromeLaunchOptions）。
// IgnoreCertificateErrors 只留给隔离的测试调用方；生产会话通过 SPKI 摘要信任 xSec MITM CA。
// ProxyServer 与 ProxyAuthExtension 用指针表示 Rust 的 Option（Some("") 与 None 不同）。
type ChromeLaunchOptions struct {
	UserDataDir             string
	DownloadDir             string
	CDPPort                 uint16
	ProxyPort               uint16
	ProxyServer             *string
	IgnoreCertificateErrors bool
	TrustedCertificateSPKI  []string
	ProxyAuthExtension      *string
}

// ChromeLaunchArgs 返回受管启动配置的 Chrome 参数（chrome_launch_args）。顺序与字面量逐字节同 Rust。
func ChromeLaunchArgs(o ChromeLaunchOptions) []string {
	args := []string{
		"--user-data-dir=" + o.UserDataDir,
		fmt.Sprintf("--remote-debugging-port=%d", o.CDPPort),
		"--remote-debugging-address=127.0.0.1",
		"--disk-cache-dir=" + o.DownloadDir,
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
	}
	if o.ProxyServer != nil {
		args = append(args, "--proxy-server="+*o.ProxyServer, "--proxy-bypass-list=<-loopback>")
	} else if o.ProxyPort != 0 {
		args = append(args, fmt.Sprintf("--proxy-server=http://127.0.0.1:%d", o.ProxyPort), "--proxy-bypass-list=<-loopback>")
	}
	if o.IgnoreCertificateErrors {
		args = append(args, "--ignore-certificate-errors")
	}
	if len(o.TrustedCertificateSPKI) > 0 {
		args = append(args, "--ignore-certificate-errors-spki-list="+strings.Join(o.TrustedCertificateSPKI, ","))
	}
	if o.ProxyAuthExtension != nil {
		// 只放行生成的会话扩展，尤其不启用用户日常 profile 里的扩展。
		args = append(args, "--disable-extensions-except="+*o.ProxyAuthExtension, "--load-extension="+*o.ProxyAuthExtension)
	} else {
		args = append(args, "--disable-extensions")
	}
	return args
}
