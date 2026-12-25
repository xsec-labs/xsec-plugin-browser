package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 这个文件是 crates/xsec-browser/src/session.rs 的 Go 移植：浏览器会话生命周期——启动 Chrome、持有进程、
// 绑定 CDP 客户端，关闭或退出时清理。每个会话有隔离的临时 profile 和下载目录，目标站点的 cookie 与证书不会在运行之间泄漏。
//
// 不在这里的：Playwright 桥（xsec-browser/src/playwright.rs 与 browser_*.mjs）。桥由浏览器 MCP 工具使用（E-03），
// 这里只给 BrowserHandle 留一个 Bridge 挂钩，让 kill 和 close 能关掉它。

// BrowserErrorKind 对应 Rust 的 BrowserError 变体。
type BrowserErrorKind int

const (
	BrowserNotFound BrowserErrorKind = iota
	BrowserInvalidSessionID
	BrowserSpawn
	BrowserCdpTimeout
	BrowserCdp
	BrowserSessionNotFound
	BrowserMaxConcurrent
	// BrowserPreparing：浏览器组件还在后台准备（首次使用要下载 Chromium），这次创建等不到它，稍后重试即可。
	BrowserPreparing
)

// BrowserError 是浏览器管理器的错误，文字与 Rust 一致。
type BrowserError struct {
	Kind    BrowserErrorKind
	Message string
	Cdp     error
	Timeout time.Duration
}

func (e *BrowserError) Error() string {
	switch e.Kind {
	case BrowserNotFound:
		return "no Chrome/Chromium found"
	case BrowserInvalidSessionID:
		return "invalid browser session id"
	case BrowserSpawn:
		return "chrome spawn failed: " + e.Message
	case BrowserCdpTimeout:
		return "cdp did not become available within " + rustDuration(e.Timeout)
	case BrowserCdp:
		return "cdp: " + e.Cdp.Error()
	case BrowserSessionNotFound:
		return "session not found: " + e.Message
	case BrowserPreparing:
		return e.Message
	default:
		return "max concurrent browser sessions reached"
	}
}

func (e *BrowserError) Unwrap() error { return e.Cdp }

func spawnErr(format string, a ...any) *BrowserError {
	return &BrowserError{Kind: BrowserSpawn, Message: fmt.Sprintf(format, a...)}
}

func cdpBrowserErr(err error) error {
	if err == nil {
		return nil
	}
	return &BrowserError{Kind: BrowserCdp, Cdp: err}
}

// rustDuration 是 Rust 的 Duration Debug 格式（"15s"、"1.5s"、"200ms"），超时错误文字里用。
func rustDuration(d time.Duration) string {
	switch {
	case d%time.Second == 0:
		return fmt.Sprintf("%ds", d/time.Second)
	case d%time.Millisecond == 0 && d < time.Second:
		return fmt.Sprintf("%dms", d/time.Millisecond)
	default:
		return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) + "s"
	}
}

// LaunchOptions 是启动一个浏览器会话的选项（LaunchOptions）。
type LaunchOptions struct {
	ProxyPort uint16
	// ProxyServer 是显式配置的独立 HTTP(S) 代理。托管桌面会话总是用租到的回环 ProxyPort。
	ProxyServer *string
	CdpPort     uint16
	StorageDir  string
	// DownloadRoot 是会话下载目录的独立根；nil 时下载留在 StorageDir 之下。
	DownloadRoot *string
	// DownloadsAllowed：Chrome 是否可以把下载落进它的托管根。
	DownloadsAllowed        bool
	IgnoreCertificateErrors bool
	// TrustedCertificateSPKI 是证书错误恢复信任的 base64 SHA-256 SPKI 钉。生产会话只含自己动态生成的 MITM CA 钉。
	TrustedCertificateSPKI []string
	Headless               bool
	// ProxyAuthExtension 是每会话的未打包 Chromium 扩展，应答本地 mitmdump 的代理认证质询。路径是私有的且含会话秘密，
	// 不得持久化或写日志。
	ProxyAuthExtension *string
	// ProxyAuth 用来应答浏览器本地代理认证质询的凭据；经私有进程环境交给 Playwright 桥，从不进 Chrome 命令行。
	ProxyAuth *ProxyAuth
}

// DefaultLaunchOptions 是 LaunchOptions 的缺省值。StorageDir 缺省为平台托管临时卷下的 xsec-browser
// （Rust：std::env::temp_dir().join("xsec-browser")），Go 不读进程环境，所以临时目录由调用方给。
func DefaultLaunchOptions(tempDir string) LaunchOptions {
	return LaunchOptions{
		StorageDir:       filepath.Join(tempDir, "xsec-browser"),
		DownloadsAllowed: true,
		Headless:         true,
	}
}

// ProxyAuth 是每会话的代理凭据；日志里不出现口令。
type ProxyAuth struct {
	Username string
	Password string
}

func (p ProxyAuth) String() string {
	return fmt.Sprintf("ProxyAuth { username: %q, password: \"<redacted>\" }", p.Username)
}

// GoString 同 String：%#v 也不泄漏口令。
func (p ProxyAuth) GoString() string { return p.String() }

// Bridge 是挂在会话上的 Playwright 桥（由浏览器 MCP 工具建立）。Exited 在桥不能再应答时关闭（进程退出，或被关掉）：
// 桥里装的导航路由随连接消失，守卫用它判断桥是不是还在位。桥的实现都是指针。
type Bridge interface {
	Close()
	CloseChecked() error
	Exited() <-chan struct{}
}

// Handle 是一个活着的浏览器会话（BrowserHandle）。
type Handle struct {
	SessionID    string
	ChromePID    int
	CdpPort      uint16
	ProxyPort    uint16
	ProfilePath  string
	DownloadPath string
	ChromePath   string
	StartedAt    time.Time

	storageDir         string
	downloadStorageDir string

	mu             sync.Mutex // 对应 Rust 里包着 BrowserHandle 的 Mutex
	child          Child
	cleanupPending bool
	job            *processJob
	client         *CdpClient
	bridge         Bridge
	closing        bool // 关闭已经开始：之后不再接受新的桥（AttachBridge）
	proxyAuth      *ProxyAuth
	live           *liveProcess // 存活表里的登记（见 live.go）：启动后设置，会话关闭时摘除
}

// untrackLive 把句柄从存活表里摘除：会话已经关闭，或进程已经被回收。
func (h *Handle) untrackLive() {
	if h.live != nil {
		h.live.untrack()
	}
}

func (h *Handle) String() string {
	return fmt.Sprintf("BrowserHandle { session_id: %q, chrome_pid: %d, cdp_port: %d, proxy_port: %d }", h.SessionID, h.ChromePID, h.CdpPort, h.ProxyPort)
}

// IsRunning 报告 Chrome 子进程是否还在跑。
func (h *Handle) IsRunning() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.isRunningLocked()
}

func (h *Handle) isRunningLocked() bool {
	if h.child == nil {
		return false
	}
	exited, err := h.child.TryWait()
	return err == nil && !exited
}

// Cdp 懒连接（或重连）页面级 CDP 客户端。
func (h *Handle) Cdp(ctx context.Context) (*CdpClient, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.client != nil {
		return h.client, nil
	}
	wsURL, err := DiscoverWSURL(ctx, h.CdpPort)
	if err != nil {
		return nil, cdpBrowserErr(err)
	}
	c, err := Connect(ctx, wsURL)
	if err != nil {
		return nil, cdpBrowserErr(err)
	}
	h.client = c
	return c, nil
}

// SetBridge 挂上 Playwright 桥。
func (h *Handle) SetBridge(b Bridge) {
	h.mu.Lock()
	h.bridge = b
	h.mu.Unlock()
}

// ErrBridgeAttached 是 AttachBridge 的拒绝：会话已经挂着一个桥。
var ErrBridgeAttached = errors.New("browser session already has a bridge")

// ErrSessionClosing 是 AttachBridge 的拒绝：会话已经开始关闭，新的桥会漏掉关闭。
var ErrSessionClosing = errors.New("browser session is closing")

// Closing 报告会话是否已经开始关闭。关闭开始之后不再接受新的桥，守卫也不放行。
func (h *Handle) Closing() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closing
}

// AttachedBridge 返回挂在会话上的 Playwright 桥；没有时返回 nil。
func (h *Handle) AttachedBridge() Bridge {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.bridge
}

// DetachBridge 把 b 从会话上摘掉，只在它仍是挂着的那一个时成功。摘桥本身不关桥：摘掉之后由调用方关掉它。
func (h *Handle) DetachBridge(b Bridge) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.bridge == nil || h.bridge != b {
		return false
	}
	h.bridge = nil
	return true
}

// AttachBridge 挂上 Playwright 桥，只在会话还没有桥、也没有开始关闭时成功。失败时桥没有被挂上，
// 调用方要自己关掉它（ErrBridgeAttached 时关掉的是新连的那一个，已有的桥不受影响）。
func (h *Handle) AttachBridge(b Bridge) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.closing:
		return ErrSessionClosing
	case h.bridge != nil:
		return ErrBridgeAttached
	}
	h.bridge = b
	return nil
}

// ProxyAuthCredentials 返回会话的代理凭据（交给桥用）；已清除时为 nil。
func (h *Handle) ProxyAuthCredentials() *ProxyAuth {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.proxyAuth
}

// KillChecked 检查过的终止：桥和 Chrome 都要真的停掉。
func (h *Handle) KillChecked() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.killCheckedLocked()
}

func (h *Handle) killCheckedLocked() error {
	h.closing = true
	var bridgeErr error
	if h.bridge != nil {
		bridgeErr = h.bridge.CloseChecked()
	}
	chromeErr := h.killChromeCheckedLocked()
	if bridgeErr == nil {
		h.bridge = nil
	}
	if bridgeErr == nil && chromeErr == nil {
		return nil
	}
	return fmt.Errorf("bridge cleanup: %s; Chrome cleanup: %s", resultText(bridgeErr), resultText(chromeErr))
}

// resultText 是 Rust Result<(), String> 的 Debug 文字：Ok(()) 或 Err("...")。
func resultText(err error) string {
	if err == nil {
		return "Ok(())"
	}
	return "Err(" + strconv.Quote(err.Error()) + ")"
}

func (h *Handle) killChromeCheckedLocked() error {
	if h.job != nil {
		if err := h.job.terminate(); err != nil {
			return err
		}
	}
	if h.child != nil {
		exited, err := h.child.TryWait()
		if err != nil {
			return err
		}
		if !exited {
			terminateProcessTree(h.child.PID())
			exited, err = h.child.TryWait()
			if err != nil {
				return err
			}
			if !exited {
				if err := h.child.Kill(); err != nil {
					return err
				}
			}
		}
		if err := h.child.Wait(); err != nil {
			return err
		}
	}
	h.proxyAuth = nil
	return nil
}

// Kill 尽力终止（不检查结果）。
func (h *Handle) Kill() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.killLocked()
}

func (h *Handle) killLocked() {
	h.closing = true
	if h.job != nil {
		_ = h.job.terminate()
	}
	if h.bridge != nil {
		h.bridge.Close()
		h.bridge = nil
	}
	if h.child != nil {
		pid := h.child.PID()
		terminateProcessTree(pid)
		terminateProcessGroup(pid)
		_ = h.child.Kill()
		_ = h.child.Wait()
	}
	h.proxyAuth = nil
}

// validateSessionID：会话 ID 在所有平台上都会变成目录名。即使调用方给的值不是 xSec 的 UUID 生成器产生的
// （例如旧库里的行），公开的管理器 API 也要安全。
func validateSessionID(id string) error {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\:") || strings.IndexByte(id, 0) >= 0 {
		return &BrowserError{Kind: BrowserInvalidSessionID}
	}
	// Rust 还要求 Path::components 恰好是一个 Normal 分量；上面的字符集已经排除了所有能产生多个分量的写法。
	if filepath.Clean(id) != id {
		return &BrowserError{Kind: BrowserInvalidSessionID}
	}
	return nil
}

// ManagerConfig 是浏览器管理器的构造参数。
type ManagerConfig struct {
	// MaxConcurrent 是同时存在的会话数上限。
	MaxConcurrent int
	// Chrome 是 Chrome/Node 发现的外部输入（不读进程环境）。
	Chrome ChromeEnv
	// ChildEnv 是 Chrome 子进程的基础环境（"K=V"），代替 Rust 里子进程继承的进程环境。
	ChildEnv []string
	// Guard 是受保护启动器；零值表示不包。
	Guard LaunchGuard
	// CloakPreparer 是宿主提供的 CloakBrowser Chromium 预下载与缓存协调器。
	CloakPreparer CloakPreparer
	// PrepareWait 是一次创建最多等浏览器组件就绪多久；零值用 defaultPrepareWait。
	// 它要短于调用方（Agent 的 MCP 调用默认 30 秒）的超时：等不到时返回可重试的 BrowserPreparing，下载在后台继续。
	PrepareWait time.Duration
}

// defaultPrepareWait 留出 MCP 调用 30 秒里创建会话其余步骤（分配代理、启动 Chrome、等 CDP 端口）的余量。
const defaultPrepareWait = 15 * time.Second

// cloakPrep 是一次后台的“确认 CloakBrowser 二进制就绪”。
type cloakPrep struct {
	done     chan struct{}
	err      error
	progress CloakPrepareProgress
	cancel   context.CancelFunc // 应用退出时中止下载（TerminateAll）
}

// Manager 是浏览器会话管理器，拥有所有活着的 Chrome 进程（BrowserManager）。
type Manager struct {
	cfg ManagerConfig

	mu         sync.Mutex // sessions
	sessions   map[string]*Handle
	launchLock sync.Mutex

	overrideMu     sync.Mutex
	chromeOverride *string
	surfaces       *SurfaceManager

	prepMu     sync.Mutex
	prep       *cloakPrep // 进行中的后台准备；同时只有一个，重试的创建共用它
	cloakReady bool       // 这个进程里已经确认过二进制就绪
	// lastPrepErr 是没有等待者收到的上一次下载失败：调用方在 PrepareWait 后已离开，下载才失败时，
	// 错误留到下一次创建先送达一次，再重新下载；否则用户只会一直被告知“再等一分钟”。
	lastPrepErr error
}

// NewManager 构造管理器。
func NewManager(cfg ManagerConfig) *Manager {
	return &Manager{cfg: cfg, sessions: map[string]*Handle{}, surfaces: NewSurfaceManager()}
}

// SetChromePath 设置（或清除）用户配置的 Chrome 路径。
func (m *Manager) SetChromePath(path *string) {
	m.overrideMu.Lock()
	m.chromeOverride = path
	m.overrideMu.Unlock()
}

// ChromePath 返回当前用户配置的 Chrome 路径；没有配置时 ok 为 false。
func (m *Manager) ChromePath() (path string, ok bool) {
	m.overrideMu.Lock()
	defer m.overrideMu.Unlock()
	if m.chromeOverride == nil {
		return "", false
	}
	return *m.chromeOverride, true
}

// ActiveCount 返回活着的会话数（先回收已死的）。
func (m *Manager) ActiveCount() int {
	m.ReapDeadSessions()
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// Surfaces 返回这个管理器的画面管理器。
func (m *Manager) Surfaces() *SurfaceManager { return m.surfaces }

// ReapDeadSessions 移除 Chrome 子进程已经退出的句柄。否则崩溃的浏览器会一直占着并发名额，
// 直到一个可能永远不会来（Agent 崩溃之后）的显式关闭。
func (m *Manager) ReapDeadSessions() int {
	m.mu.Lock()
	var dead []*Handle
	for id, h := range m.sessions {
		h.mu.Lock()
		keep := h.cleanupPending || h.isRunningLocked()
		h.mu.Unlock()
		if !keep {
			dead = append(dead, h)
			delete(m.sessions, id)
		}
	}
	m.mu.Unlock()
	for _, h := range dead {
		h.untrackLive()
		m.surfaces.CloseSession(h.SessionID)
		h.mu.Lock()
		h.killLocked()
		h.mu.Unlock()
		_ = removeManagedTreeUnder(h.ProfilePath, h.storageDir)
		_ = removeManagedTreeUnder(h.DownloadPath, h.downloadStorageDir)
	}
	return len(dead)
}

// logLaunchStep 记录浏览器启动的一步完成和耗时（毫秒），用来查慢在哪一步。只写会话 ID 和耗时，不写参数、路径或 URL。
func logLaunchStep(sessionID, step string, start time.Time) {
	slog.Info("浏览器启动步骤完成", "browser_session_id", sessionID, "step", step, "elapsed_ms", time.Since(start).Milliseconds())
}

// cdpPollInterval 是等 CDP 端口可用时的轮询间隔；cdpStartTimeout 是总等待上限。
var (
	cdpPollInterval = 200 * time.Millisecond
	// 冷启动实测约 13 秒（home-windows），15 秒上限过于接近，因此放宽到 60 秒。
	cdpStartTimeout = 60 * time.Second
)

// Launch 启动一个绑定到 opts.ProxyPort 的新浏览器会话。会话已存在时返回现有句柄。
func (m *Manager) Launch(ctx context.Context, sessionID string, opts LaunchOptions) (*Handle, error) {
	start := time.Now()
	if err := validateSessionID(sessionID); err != nil {
		return nil, err
	}
	// 会话创建是同步的：把容量判断与插入串行化，并发的 create_session 就不会预留同一个 run，也不会超过上限。
	m.launchLock.Lock()
	defer m.launchLock.Unlock()
	m.ReapDeadSessions()
	m.mu.Lock()
	if h, ok := m.sessions[sessionID]; ok {
		m.mu.Unlock()
		return h, nil
	}
	if len(m.sessions) >= m.cfg.MaxConcurrent {
		m.mu.Unlock()
		return nil, &BrowserError{Kind: BrowserMaxConcurrent}
	}
	m.mu.Unlock()

	m.overrideMu.Lock()
	custom := m.chromeOverride
	m.overrideMu.Unlock()

	profilePath := filepath.Join(opts.StorageDir, "profiles", sessionID)
	downloadStorage := filepath.Join(opts.StorageDir, "downloads")
	if opts.DownloadRoot != nil {
		downloadStorage = *opts.DownloadRoot
	}
	downloadPath := filepath.Join(downloadStorage, sessionID)
	// 在浏览器发现之前先验证托管根：CloakBrowser 的 Node 辅助脚本在解析回退时可能执行平台代码，
	// 被替换的存储根必须在任何这类副作用之前被拒绝，而不只是在创建 profile 目录之前。
	if err := rejectReparseAncestors(opts.StorageDir); err != nil {
		return nil, spawnErr("%s", err.Error())
	}
	if err := rejectReparseAncestors(downloadStorage); err != nil {
		return nil, spawnErr("%s", err.Error())
	}
	if opts.ProxyPort != 0 && opts.ProxyServer != nil {
		return nil, spawnErr("browser launch cannot combine a proxy lease and an explicit proxy server")
	}
	baseArgs := ChromeLaunchArgs(ChromeLaunchOptions{
		UserDataDir: profilePath, DownloadDir: downloadPath, CDPPort: opts.CdpPort,
		ProxyPort: opts.ProxyPort, ProxyServer: opts.ProxyServer,
		IgnoreCertificateErrors: opts.IgnoreCertificateErrors, TrustedCertificateSPKI: opts.TrustedCertificateSPKI,
		ProxyAuthExtension: opts.ProxyAuthExtension,
	})
	if !opts.Headless {
		kept := baseArgs[:0]
		for _, a := range baseArgs {
			if !strings.HasPrefix(a, "--headless") {
				kept = append(kept, a)
			}
		}
		baseArgs = kept
	}
	// 只影响 macOS 的钥匙串，其他平台上没有作用。每个会话的 profile 是临时的，Safe Storage 密钥不需要存进真正的系统钥匙串；
	// 缺少这一项时 Chromium 会弹出系统对话框。Playwright 启动 Chromium 时也带这个开关。
	baseArgs = append(baseArgs, "--use-mock-keychain")
	browser, err := m.resolveBrowser(ctx, custom, baseArgs, opts.Headless)
	if err != nil {
		return nil, err
	}
	logLaunchStep(sessionID, "resolve_browser", start)
	if m.cfg.Chrome.goos() == "linux" && LinuxChromeHasMisconfiguredSetuidSandbox(browser.Path) {
		has := false
		for _, a := range browser.Args {
			if a == "--disable-setuid-sandbox" {
				has = true
			}
		}
		if !has {
			browser.Args = append(browser.Args, "--disable-setuid-sandbox")
		}
	}

	for _, step := range []func() error{
		func() error { return os.MkdirAll(opts.StorageDir, 0o777) },
		func() error { return os.MkdirAll(downloadStorage, 0o777) },
		func() error { return os.MkdirAll(filepath.Join(opts.StorageDir, "profiles"), 0o777) },
		func() error {
			if err := ensureManagedChain(opts.StorageDir, filepath.Join(opts.StorageDir, "profiles")); err != nil {
				return err
			}
			return ensureManagedDirectory(downloadStorage)
		},
		func() error { return os.MkdirAll(profilePath, 0o777) },
		func() error { return os.MkdirAll(downloadPath, 0o777) },
		func() error {
			if err := ensureManagedChain(opts.StorageDir, profilePath); err != nil {
				return err
			}
			return ensureManagedChain(downloadStorage, downloadPath)
		},
	} {
		if err := step(); err != nil {
			return nil, spawnErr("%s", err.Error())
		}
	}

	program, launchArgs, gate, err := m.cfg.Guard.Wrap(browser.Path, browser.Args, profilePath)
	if err != nil {
		return nil, spawnErr("%s", err.Error())
	}
	cmd := exec.Command(program, launchArgs...)
	cmd.Env = append(append([]string(nil), m.cfg.ChildEnv...), envPairs(browser.Env)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	setLaunchAttrs(cmd, gate != "")
	if err := cmd.Start(); err != nil {
		cleanupLaunchGate(gate)
		return nil, spawnErr("%s", err.Error())
	}
	child := NewProcChild(cmd)
	killChild := func() {
		_ = child.Kill()
		_ = child.Wait()
	}
	job, err := newProcessJob(child.PID())
	if err != nil {
		killChild()
		cleanupLaunchGate(gate)
		return nil, spawnErr("%s", err.Error())
	}
	if err := releaseLaunchGate(gate); err != nil {
		killChild()
		cleanupLaunchGate(gate)
		job.close()
		return nil, spawnErr("%s", err.Error())
	}
	cdpPort, err := waitForCdpPort(ctx, profilePath, opts.CdpPort, cdpStartTimeout)
	if err != nil {
		killChild()
		job.close()
		return nil, err
	}
	logLaunchStep(sessionID, "cdp_port", start)
	client, err := connectCdp(ctx, cdpPort, opts.IgnoreCertificateErrors)
	if err != nil {
		killChild()
		job.close()
		return nil, err
	}
	if err := configureDownloadPolicy(ctx, cdpPort, downloadPath, opts.DownloadsAllowed); err != nil {
		killChild()
		job.close()
		return nil, err
	}
	logLaunchStep(sessionID, "ready", start)
	h := &Handle{
		SessionID: sessionID, ChromePID: child.PID(), CdpPort: cdpPort, ProxyPort: opts.ProxyPort,
		ProfilePath: profilePath, DownloadPath: downloadPath, ChromePath: browser.Path, StartedAt: time.Now(),
		storageDir: opts.StorageDir, downloadStorageDir: downloadStorage,
		child: child, job: job, client: client, proxyAuth: opts.ProxyAuth,
	}
	h.live = trackLive(int64(h.ChromePID), h.IsRunning)
	m.mu.Lock()
	m.sessions[sessionID] = h
	m.mu.Unlock()
	return h, nil
}

func envPairs(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

// resolveBrowser 选浏览器二进制：用户配置的路径是权威的；否则 Windows 和 Linux 优先用已安装的系统 Chromium
// （Linux 包不带 CloakBrowser 的 Node 辅助脚本，所以探测到的 Chrome 必须直接启动；Windows 同样偏好，
// 以避开第三方隐身 Chromium 包），找不到才用 CloakBrowser；macOS 总是用 CloakBrowser。
func (m *Manager) resolveBrowser(ctx context.Context, custom *string, baseArgs []string, headless bool) (BrowserLaunchConfig, error) {
	if custom != nil {
		chrome, ok := FindChrome(m.cfg.Chrome, custom)
		if !ok {
			return BrowserLaunchConfig{}, &BrowserError{Kind: BrowserNotFound}
		}
		return BrowserLaunchConfig{Path: chrome.Path, Label: chrome.Label, Args: baseArgs}, nil
	}
	if goos := m.cfg.Chrome.goos(); goos == "windows" || goos == "linux" {
		if chrome, ok := FindChrome(m.cfg.Chrome, nil); ok {
			return BrowserLaunchConfig{Path: chrome.Path, Label: chrome.Label, Args: baseArgs}, nil
		}
	}
	if err := m.ensureCloakBinary(ctx); err != nil {
		return BrowserLaunchConfig{}, err
	}
	cfg, err := CloakbrowserLaunchConfig(ctx, m.cfg.Chrome, baseArgs, headless)
	if err != nil {
		return BrowserLaunchConfig{}, spawnErr("%s", err.Error())
	}
	return cfg, nil
}

// ensureCloakBinary 在取启动配置之前确认 CloakBrowser 的 Chromium 已在缓存里。
//
// 全新的 HOME 第一次用浏览器要下载整个 Chromium，耗时取决于网络，常常超过 Agent 一次 MCP 调用的 30 秒。
// 下载因此放到与调用无关的后台，同时只有一个，重试的创建共用它：等得到（PrepareWait 内）就继续创建；
// 等不到就返回可重试的 BrowserPreparing，下载不会因为调用超时而重来。失败不缓存：没人等到的失败，错误留到下一次创建送达一次，之后再重新下载。
// CloakStatus 返回当前受管 CloakBrowser Chromium 的准备阶段与进度快照（首次创建会话时开始下载），
// 插件设置页经 xsec.browser.settings.get 读它显示下载进度。
func (m *Manager) CloakStatus() CloakPrepareProgress {
	if m.cfg.CloakPreparer != nil {
		if bin, _, ok := m.cfg.CloakPreparer.IsReady(); ok && bin != "" {
			return CloakPrepareProgress{Phase: "ready", Source: "cache", Percent: 100, Message: bin}
		}
	}
	m.prepMu.Lock()
	defer m.prepMu.Unlock()
	// 有宿主 preparer 时以上面的 IsReady 为准：cloakReady 只是进程内缓存，缓存被删后不能再报 ready。
	if m.cloakReady && m.cfg.CloakPreparer == nil {
		return CloakPrepareProgress{Phase: "ready", Source: "cache", Percent: 100}
	}
	if m.prep != nil {
		return m.prep.progress
	}
	if m.lastPrepErr != nil {
		return CloakPrepareProgress{Phase: "failed", Percent: -1, Message: m.lastPrepErr.Error()}
	}
	return CloakPrepareProgress{Phase: "idle", Percent: -1}
}

func (m *Manager) startCloakPrepLocked() *cloakPrep {
	var downloadCtx context.Context
	p := &cloakPrep{
		done:     make(chan struct{}),
		progress: CloakPrepareProgress{Phase: "checking", Percent: -1},
	}
	downloadCtx, p.cancel = context.WithCancel(context.Background())
	m.prep = p
	preparer := m.cfg.CloakPreparer
	chromeEnv := m.cfg.Chrome
	go func() {
		var err error
		if preparer != nil {
			err = preparer.Prepare(downloadCtx, func(prog CloakPrepareProgress) {
				m.prepMu.Lock()
				p.progress = prog
				m.prepMu.Unlock()
			})
		} else {
			err = CloakbrowserEnsureBinary(downloadCtx, chromeEnv)
		}
		aborted := downloadCtx.Err() != nil // 应用退出时被取消，不算下载失败
		p.cancel()
		m.prepMu.Lock()
		p.err = err
		if err == nil {
			m.cloakReady = true
			p.progress = CloakPrepareProgress{Phase: "ready", Percent: 100}
		} else if !aborted {
			m.lastPrepErr = err
			p.progress.Phase = "failed"
			p.progress.Message = err.Error()
		}
		m.prep = nil
		m.prepMu.Unlock()
		close(p.done)
	}()
	return p
}

func (m *Manager) ensureCloakBinary(ctx context.Context) error {
	// 有宿主 preparer 时每次都复查 IsReady（不持锁：缓存未命中时它要算二进制摘要）：cloakReady 置位后受管缓存可能被删或损坏，
	// 不复查就要等到重启才会重新下载。没有 preparer（Node 回退）时无从复查，沿用进程内缓存。
	preparer := m.cfg.CloakPreparer
	hostReady := false
	if preparer != nil {
		_, _, hostReady = preparer.IsReady()
	}
	m.prepMu.Lock()
	if preparer == nil && m.cloakReady {
		m.prepMu.Unlock()
		return nil
	}
	if preparer != nil {
		if hostReady {
			m.cloakReady = true
			m.lastPrepErr = nil
			m.prepMu.Unlock()
			return nil
		}
		m.cloakReady = false
	}
	p := m.prep
	if p == nil {
		if err := m.lastPrepErr; err != nil {
			m.lastPrepErr = nil
			m.prepMu.Unlock()
			return spawnErr("%s", err.Error())
		}
		p = m.startCloakPrepLocked()
	}
	m.prepMu.Unlock()

	wait := m.cfg.PrepareWait
	if wait <= 0 {
		wait = defaultPrepareWait
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-p.done:
		if p.err != nil {
			// 这次调用已经拿到了错误，不再留给下一次。
			m.prepMu.Lock()
			if m.lastPrepErr == p.err {
				m.lastPrepErr = nil
			}
			m.prepMu.Unlock()
			return spawnErr("%s", p.err.Error())
		}
		return nil
	case <-timer.C:
		m.prepMu.Lock()
		prog := p.progress
		m.prepMu.Unlock()
		return &BrowserError{Kind: BrowserPreparing, Message: formatPreparingMessage(prog)}
	case <-ctx.Done():
		return spawnErr("%s", ctx.Err().Error())
	}
}

func connectCdp(ctx context.Context, cdpPort uint16, ignoreCertErrors bool) (*CdpClient, error) {
	if !ignoreCertErrors {
		return nil, nil
	}
	wsURL, err := DiscoverWSURL(ctx, cdpPort)
	if err != nil {
		return nil, cdpBrowserErr(err)
	}
	c, err := Connect(ctx, wsURL)
	if err != nil {
		return nil, cdpBrowserErr(err)
	}
	if _, err := c.Call(ctx, "Security.setIgnoreCertificateErrors", map[string]any{"ignore": true}); err != nil {
		c.Close()
		return nil, cdpBrowserErr(err)
	}
	return c, nil
}

// configureDownloadPolicy：下载在浏览器 CDP 边界控制，而不只靠偏好文件。不能确认策略的 Chromium 构建
// 不是可用的独立运行时：继续下去会悄悄把文件写入面扩大到配置的下载根之外。
func configureDownloadPolicy(ctx context.Context, cdpPort uint16, downloadPath string, allowed bool) error {
	wsURL, err := DiscoverWSURL(ctx, cdpPort)
	if err != nil {
		return cdpBrowserErr(err)
	}
	c, err := Connect(ctx, wsURL)
	if err != nil {
		return cdpBrowserErr(err)
	}
	defer c.Close()
	params := map[string]any{"behavior": "deny", "eventsEnabled": false}
	if allowed {
		params = map[string]any{"behavior": "allow", "downloadPath": downloadPath, "eventsEnabled": false}
	}
	if _, err := c.Call(ctx, "Browser.setDownloadBehavior", params); err != nil {
		return cdpBrowserErr(err)
	}
	return nil
}

func waitForCdpPort(ctx context.Context, profilePath string, requested uint16, timeout time.Duration) (uint16, error) {
	deadline := time.Now().Add(timeout)
	for {
		var candidate uint16
		ok := false
		if requested == 0 {
			if p, err := readDevtoolsActivePort(profilePath); err == nil {
				candidate, ok = p, true
			}
		} else {
			candidate, ok = requested, true
		}
		if ok {
			if _, err := DiscoverWSURL(ctx, candidate); err == nil {
				return candidate, nil
			}
		}
		if time.Now().After(deadline) {
			return 0, &BrowserError{Kind: BrowserCdpTimeout, Timeout: timeout}
		}
		select {
		case <-time.After(cdpPollInterval):
		case <-ctx.Done():
			return 0, &BrowserError{Kind: BrowserCdpTimeout, Timeout: timeout}
		}
	}
}

func readDevtoolsActivePort(profilePath string) (uint16, error) {
	text, err := os.ReadFile(filepath.Join(profilePath, "DevToolsActivePort"))
	if err != nil {
		return 0, err
	}
	first, _, _ := strings.Cut(string(text), "\n")
	n, err := strconv.ParseUint(strings.TrimSpace(strings.TrimSuffix(first, "\r")), 10, 16)
	if err != nil {
		return 0, err
	}
	return uint16(n), nil
}

// Get 取一个会话句柄。
func (m *Manager) Get(sessionID string) (*Handle, error) {
	m.ReapDeadSessions()
	m.mu.Lock()
	defer m.mu.Unlock()
	if h, ok := m.sessions[sessionID]; ok {
		return h, nil
	}
	return nil, &BrowserError{Kind: BrowserSessionNotFound, Message: sessionID}
}

// ListPages 列出会话的页面目标。
func (m *Manager) ListPages(ctx context.Context, sessionID string) ([]CdpTarget, error) {
	h, err := m.Get(sessionID)
	if err != nil {
		return nil, err
	}
	pages, err := ListPageTargets(ctx, h.CdpPort)
	return pages, cdpBrowserErr(err)
}

// CreatePage 新开一个页面，返回它的目标 ID。
func (m *Manager) CreatePage(ctx context.Context, sessionID string, rawURL *string) (string, error) {
	h, err := m.Get(sessionID)
	if err != nil {
		return "", err
	}
	wsURL, err := DiscoverBrowserWSURL(ctx, h.CdpPort)
	if err != nil {
		return "", cdpBrowserErr(err)
	}
	c, err := ConnectRaw(ctx, wsURL)
	if err != nil {
		return "", cdpBrowserErr(err)
	}
	defer c.Close()
	target := "about:blank"
	if rawURL != nil {
		target = *rawURL
	}
	res, err := c.Call(ctx, "Target.createTarget", map[string]any{"url": target})
	if err != nil {
		return "", cdpBrowserErr(err)
	}
	var out struct {
		TargetID *string `json:"targetId"`
	}
	if json.Unmarshal(res, &out) != nil || out.TargetID == nil {
		return "", cdpBrowserErr(errNoTarget)
	}
	return *out.TargetID, nil
}

// ClosePage 关闭页面并等目标真的被销毁。只剩一个页面时先新开一个空白页，免得浏览器没有页面可用。
func (m *Manager) ClosePage(ctx context.Context, sessionID, pageID string) error {
	h, err := m.Get(sessionID)
	if err != nil {
		return err
	}
	pages, err := ListPageTargets(ctx, h.CdpPort)
	if err != nil {
		return cdpBrowserErr(err)
	}
	found := false
	for _, p := range pages {
		if p.ID == pageID {
			found = true
		}
	}
	if !found {
		return cdpBrowserErr(errNoTarget)
	}
	if len(pages) == 1 {
		if _, err := m.CreatePage(ctx, sessionID, nil); err != nil {
			return err
		}
	}
	wsURL, err := DiscoverBrowserWSURL(ctx, h.CdpPort)
	if err != nil {
		return cdpBrowserErr(err)
	}
	c, err := ConnectRaw(ctx, wsURL)
	if err != nil {
		return cdpBrowserErr(err)
	}
	defer c.Close()
	return cdpBrowserErr(c.CloseTarget(ctx, pageID, 10*time.Second))
}

func (m *Manager) pageClient(ctx context.Context, sessionID, pageID string) (*CdpClient, error) {
	h, err := m.Get(sessionID)
	if err != nil {
		return nil, err
	}
	wsURL, err := DiscoverTargetWSURL(ctx, h.CdpPort, pageID)
	if err != nil {
		return nil, cdpBrowserErr(err)
	}
	c, err := ConnectRaw(ctx, wsURL)
	if err != nil {
		return nil, cdpBrowserErr(err)
	}
	return c, nil
}

// NavigatePage 让页面导航到 rawURL。
func (m *Manager) NavigatePage(ctx context.Context, sessionID, pageID, rawURL string) error {
	c, err := m.pageClient(ctx, sessionID, pageID)
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = c.Call(ctx, "Page.navigate", map[string]any{"url": rawURL})
	return cdpBrowserErr(err)
}

// PageHistory 按 direction（-1 后退、1 前进）在导航历史里移动；越界什么都不做。
func (m *Manager) PageHistory(ctx context.Context, sessionID, pageID string, direction int32) error {
	c, err := m.pageClient(ctx, sessionID, pageID)
	if err != nil {
		return err
	}
	defer c.Close()
	raw, err := c.Call(ctx, "Page.getNavigationHistory", map[string]any{})
	if err != nil {
		return cdpBrowserErr(err)
	}
	var history struct {
		CurrentIndex int64 `json:"currentIndex"`
		Entries      []struct {
			ID *int64 `json:"id"`
		} `json:"entries"`
	}
	_ = json.Unmarshal(raw, &history)
	target := history.CurrentIndex + int64(direction)
	if target < 0 || target >= int64(len(history.Entries)) {
		return nil
	}
	id := history.Entries[target].ID
	if id == nil {
		return nil
	}
	_, err = c.Call(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": *id})
	return cdpBrowserErr(err)
}

// ReloadPage 重新加载页面（不忽略缓存）。
func (m *Manager) ReloadPage(ctx context.Context, sessionID, pageID string) error {
	c, err := m.pageClient(ctx, sessionID, pageID)
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = c.Call(ctx, "Page.reload", map[string]any{"ignoreCache": false})
	return cdpBrowserErr(err)
}

// StopPage 停止页面加载。
func (m *Manager) StopPage(ctx context.Context, sessionID, pageID string) error {
	c, err := m.pageClient(ctx, sessionID, pageID)
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = c.Call(ctx, "Page.stopLoading", map[string]any{})
	return cdpBrowserErr(err)
}

// OpenSurface 为会话里的页面开一个实时画面。
func (m *Manager) OpenSurface(ctx context.Context, sessionID, pageID string, w, h uint32) (string, <-chan SurfaceEvent, error) {
	handle, err := m.Get(sessionID)
	if err != nil {
		return "", nil, &SurfaceError{Kind: SurfaceBrowser, Message: err.Error()}
	}
	return m.surfaces.Open(ctx, sessionID, pageID, handle.CdpPort, w, h)
}

// SurfaceInput 转交画面输入。
func (m *Manager) SurfaceInput(surfaceID string, input SurfaceInput) error {
	return m.surfaces.Input(surfaceID, input)
}

// SurfaceFramePresented 确认画面的一帧已呈现。
func (m *Manager) SurfaceFramePresented(surfaceID string) error {
	return m.surfaces.FramePresented(surfaceID)
}

// CloseSurface 关闭画面，幂等。
func (m *Manager) CloseSurface(surfaceID string) bool { return m.surfaces.Close(surfaceID) }

// CloseSurfaces 关掉会话上的全部画面，会话本身不动。守卫的路由随桥消失时用它：留着的画面不能再无守卫地导航。
func (m *Manager) CloseSurfaces(sessionID string) {
	m.surfaces.CloseSession(sessionID)
}

// CloseChecked 检查过的关闭：杀掉 Chrome，删除临时 profile 与下载目录。任何一步失败都返回错误，
// 句柄保留（cleanupPending）归调用方重试。
func (m *Manager) CloseChecked(sessionID string) error {
	m.mu.Lock()
	h, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		return nil
	}
	h.mu.Lock()
	h.cleanupPending = true
	m.mu.Unlock()

	// 最后要再拿 m.mu，而回收（ReapDeadSessions）的加锁顺序是 m.mu 再 h.mu：所以先放掉 h.mu 再摘登记。
	if err := m.closeCheckedLocked(h, sessionID); err != nil {
		return err
	}
	m.mu.Lock()
	if cur, ok := m.sessions[sessionID]; ok && cur == h {
		delete(m.sessions, sessionID)
	}
	m.mu.Unlock()
	h.untrackLive()
	return nil
}

// closeCheckedLocked 在持有 h.mu 时做检查过的终止与清理，返回时已经放掉 h.mu。
func (m *Manager) closeCheckedLocked(h *Handle, sessionID string) error {
	defer h.mu.Unlock()
	if err := h.killCheckedLocked(); err != nil {
		return err
	}
	if h.child != nil {
		exited, err := h.child.TryWait()
		if err != nil {
			return err
		}
		if !exited {
			return errors.New("Chrome process remained alive after close")
		}
	}
	if err := removeManagedTreeUnder(h.ProfilePath, h.storageDir); err != nil {
		return err
	}
	if err := removeManagedTreeUnder(h.DownloadPath, h.downloadStorageDir); err != nil {
		return err
	}
	m.surfaces.CloseSession(sessionID)
	return nil
}

// Close 尽力关闭会话；会话不存在返回 false。
func (m *Manager) Close(sessionID string) bool {
	m.mu.Lock()
	h, ok := m.sessions[sessionID]
	delete(m.sessions, sessionID)
	m.mu.Unlock()
	// 先把会话摘出登记，再关它的画面：之后 Get 找不到会话，守卫的 Holds 拒绝这时登记的画面，不会漏过这次关闭。
	m.surfaces.CloseSession(sessionID)
	if !ok {
		return false
	}
	h.untrackLive()
	h.mu.Lock()
	h.killLocked()
	h.mu.Unlock()
	_ = removeManagedTreeUnder(h.ProfilePath, h.storageDir)
	_ = removeManagedTreeUnder(h.DownloadPath, h.downloadStorageDir)
	return true
}

// TerminateAll 终止所有会话（应用退出），尽力清理。
func (m *Manager) TerminateAll() {
	// 后台下载的 node 进程也不能活过应用：取消它，exec 会杀掉子进程。
	m.prepMu.Lock()
	if m.prep != nil {
		m.prep.cancel()
	}
	m.prepMu.Unlock()
	m.mu.Lock()
	handles := make([]*Handle, 0, len(m.sessions))
	for _, h := range m.sessions {
		handles = append(handles, h)
	}
	m.sessions = map[string]*Handle{}
	m.mu.Unlock()
	// 同 Close：先把会话摘出登记，再关全部画面。
	m.surfaces.TerminateAll()
	for _, h := range handles {
		h.untrackLive()
		h.mu.Lock()
		h.killLocked()
		h.mu.Unlock()
		_ = removeManagedTreeUnder(h.ProfilePath, h.storageDir)
		_ = removeManagedTreeUnder(h.DownloadPath, h.downloadStorageDir)
	}
}

// CleanupOrphans 清理崩溃留下的孤儿临时 profile 与下载目录，返回删除的条目数。
func CleanupOrphans(storageDir string) (int, error) {
	if err := ensureManagedDirectory(storageDir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	for _, sub := range []string{"profiles", "downloads"} {
		dir := filepath.Join(storageDir, sub)
		if err := ensureManagedChain(storageDir, dir); err != nil {
			return removed, err
		}
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return removed, err
		}
		for _, e := range entries {
			if err := removeManagedTreeUnder(filepath.Join(dir, e.Name()), storageDir); err != nil {
				return removed, err
			}
			removed++
		}
	}
	return removed, nil
}
