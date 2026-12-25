package browser

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"

	"github.com/google/uuid"

	"github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/ws"
)

// 这个文件是 crates/xsec-browser/src/surface.rs 与 crates/xsec-app/src/browser_surface_admin.rs 里
// 帧封包、控制事件部分的 Go 移植：把 Chrome 页面目标实时投影到桌面界面。
//
// 目标页面留在 xSec 管理的 Chrome 进程里。画面由 CDP 的 Page.startScreencast 产生；输入经窄类型的 Input 域送回。
// 管理器让每个画面最多有一帧在途，所以隐藏的或慢的 WebView 不会堆积图片。

const (
	maxSurfaces         = 8
	maxInsertTextBytes  = 64 * 1024
	surfaceEventBuffer  = 64
	surfaceCommandQueue = 128
)

// SurfaceErrorKind 对应 Rust 的 SurfaceError 变体。
type SurfaceErrorKind int

const (
	SurfaceBrowser SurfaceErrorKind = iota
	SurfaceNotFound
	SurfaceCapacity
	SurfaceInvalidInput
	SurfaceCdp
	SurfaceClosed
)

// SurfaceError 是画面管理器的错误，文字与 Rust 一致。
type SurfaceError struct {
	Kind    SurfaceErrorKind
	Message string
	Cdp     error
}

func (e *SurfaceError) Error() string {
	switch e.Kind {
	case SurfaceBrowser:
		return "browser: " + e.Message
	case SurfaceNotFound:
		return "browser surface not found: " + e.Message
	case SurfaceCapacity:
		return "browser surface capacity reached"
	case SurfaceInvalidInput:
		return "invalid browser surface input: " + e.Message
	case SurfaceCdp:
		return "cdp: " + e.Cdp.Error()
	default:
		return "surface worker is closed"
	}
}

func (e *SurfaceError) Unwrap() error { return e.Cdp }

func invalidInput(format string, a ...any) *SurfaceError {
	return &SurfaceError{Kind: SurfaceInvalidInput, Message: fmt.Sprintf(format, a...)}
}

func surfaceCdp(err error) *SurfaceError { return &SurfaceError{Kind: SurfaceCdp, Cdp: err} }

// SurfaceEventKind 是画面事件的种类。
type SurfaceEventKind int

const (
	SurfaceStarted SurfaceEventKind = iota
	SurfaceFrame
	SurfaceErrorEvent
	SurfaceClosedEvent
)

// SurfaceEvent 是画面产生的事件。Kind 决定哪些字段有意义。
type SurfaceEvent struct {
	Kind      SurfaceEventKind
	SurfaceID string
	PageID    string

	// Started
	ViewportWidth, ViewportHeight uint32

	// Frame
	Sequence      uint64
	Width, Height uint32
	JPEG          []byte

	// Error
	Message string
}

// FramePacket 是 Tauri 通道和 Web 数据流共用的帧封包：
// `XSBF`，序号（u32 小端），宽（u32 小端），高（u32 小端），其后是 JPEG 字节。序号截断为 u32，与 Rust 的 `as u32` 一致。
func FramePacket(sequence uint64, width, height uint32, jpeg []byte) []byte {
	p := make([]byte, 16, 16+len(jpeg))
	copy(p, "XSBF")
	binary.LittleEndian.PutUint32(p[4:], uint32(sequence))
	binary.LittleEndian.PutUint32(p[8:], width)
	binary.LittleEndian.PutUint32(p[12:], height)
	return append(p, jpeg...)
}

// ControlEvent 返回非帧事件的控制消息（JSON 对象），帧返回 nil。键按字母序序列化，与 serde_json 的 Value 一致。
func ControlEvent(ev SurfaceEvent) map[string]any {
	switch ev.Kind {
	case SurfaceStarted:
		return map[string]any{
			"kind": "started", "surface_id": ev.SurfaceID, "page_id": ev.PageID,
			"viewport_width": ev.ViewportWidth, "viewport_height": ev.ViewportHeight,
		}
	case SurfaceErrorEvent:
		return map[string]any{"kind": "error", "surface_id": ev.SurfaceID, "page_id": ev.PageID, "message": ev.Message}
	case SurfaceClosedEvent:
		return map[string]any{"kind": "closed", "surface_id": ev.SurfaceID, "page_id": ev.PageID}
	default:
		return nil
	}
}

// SurfaceInput 是界面送回页面的输入。四种形态，键名与契约一致（SurfaceInput 的 kind 标签）。
type SurfaceInput interface {
	// CdpCall 把输入翻成 CDP 命令，输入不合法时返回 SurfaceInvalidInput。width、height 是画面的视口。
	CdpCall(width, height uint32) (method string, params map[string]any, err error)
}

// MouseInput 是鼠标事件。
type MouseInput struct {
	EventType  string
	X, Y       float64
	Button     *string
	Buttons    *int64
	ClickCount *int64
	Modifiers  *int64
	DeltaX     *float64
	DeltaY     *float64
}

// KeyInput 是键盘事件。
type KeyInput struct {
	EventType             string
	Key, Code             string
	Text                  *string
	Modifiers             *int64
	WindowsVirtualKeyCode *int64
	NativeVirtualKeyCode  *int64
	AutoRepeat            *bool
}

// InsertTextInput 是直接插入文本。
type InsertTextInput struct{ Text string }

// ImeCompositionInput 是输入法的预编辑文本：页面在提交（以 InsertTextInput 到达）之前内联显示它。
// 选区和替换偏移按 UTF-16 码元计，与 CDP 一致；空文本取消预编辑。
type ImeCompositionInput struct {
	Text                         string
	SelectionStart, SelectionEnd int64
	ReplacementStart             *int64
	ReplacementEnd               *int64
}

func orZero[T any](p *T) T {
	var z T
	if p == nil {
		return z
	}
	return *p
}

func clamp64(v, lo, hi int64) int64 { return min(max(v, lo), hi) }

// CdpCall 实现 SurfaceInput。
func (in MouseInput) CdpCall(width, height uint32) (string, map[string]any, error) {
	var cdpType string
	switch in.EventType {
	case "move":
		cdpType = "mouseMoved"
	case "down":
		cdpType = "mousePressed"
	case "up":
		cdpType = "mouseReleased"
	case "wheel":
		cdpType = "mouseWheel"
	default:
		return "", nil, invalidInput("unsupported mouse event %s", in.EventType)
	}
	if math.IsNaN(in.X) || math.IsInf(in.X, 0) || math.IsNaN(in.Y) || math.IsInf(in.Y, 0) ||
		in.X < 0 || in.Y < 0 || in.X > float64(width) || in.Y > float64(height) {
		return "", nil, invalidInput("mouse coordinates are outside the viewport")
	}
	button := "none"
	if in.Button != nil {
		button = *in.Button
	}
	switch button {
	case "none", "left", "middle", "right", "back", "forward":
	default:
		return "", nil, invalidInput("invalid mouse button")
	}
	return "Input.dispatchMouseEvent", map[string]any{
		"type": cdpType, "x": in.X, "y": in.Y, "button": button,
		"buttons":     orZero(in.Buttons),
		"clickCount":  clamp64(orZero(in.ClickCount), 0, 3),
		"modifiers":   orZero(in.Modifiers),
		"deltaX":      orZero(in.DeltaX),
		"deltaY":      orZero(in.DeltaY),
		"pointerType": "mouse",
	}, nil
}

// CdpCall 实现 SurfaceInput。
func (in KeyInput) CdpCall(uint32, uint32) (string, map[string]any, error) {
	var cdpType string
	switch in.EventType {
	case "down":
		cdpType = "rawKeyDown"
	case "up":
		cdpType = "keyUp"
	case "char":
		cdpType = "char"
	default:
		return "", nil, invalidInput("unsupported key event %s", in.EventType)
	}
	text := ""
	if in.Text != nil {
		text = *in.Text
	}
	if len(in.Key) > 128 || len(in.Code) > 128 || (in.Text != nil && len(*in.Text) > 256) {
		return "", nil, invalidInput("key payload is too large")
	}
	return "Input.dispatchKeyEvent", map[string]any{
		"type": cdpType, "key": in.Key, "code": in.Code, "text": text, "unmodifiedText": text,
		"modifiers":             orZero(in.Modifiers),
		"windowsVirtualKeyCode": orZero(in.WindowsVirtualKeyCode),
		"nativeVirtualKeyCode":  orZero(in.NativeVirtualKeyCode),
		"autoRepeat":            orZero(in.AutoRepeat),
	}, nil
}

// CdpCall 实现 SurfaceInput。
func (in InsertTextInput) CdpCall(uint32, uint32) (string, map[string]any, error) {
	if len(in.Text) > maxInsertTextBytes {
		return "", nil, invalidInput("insert text is too large")
	}
	return "Input.insertText", map[string]any{"text": in.Text}, nil
}

// CdpCall 实现 SurfaceInput。
func (in ImeCompositionInput) CdpCall(uint32, uint32) (string, map[string]any, error) {
	if len(in.Text) > maxInsertTextBytes {
		return "", nil, invalidInput("composition text is too large")
	}
	length := int64(len(utf16.Encode([]rune(in.Text))))
	if in.SelectionStart < 0 || in.SelectionStart > in.SelectionEnd || in.SelectionEnd > length {
		return "", nil, invalidInput("composition selection is outside the text")
	}
	params := map[string]any{"text": in.Text, "selectionStart": in.SelectionStart, "selectionEnd": in.SelectionEnd}
	switch {
	case in.ReplacementStart == nil && in.ReplacementEnd == nil:
	case in.ReplacementStart != nil && in.ReplacementEnd != nil && 0 <= *in.ReplacementStart && *in.ReplacementStart <= *in.ReplacementEnd:
		params["replacementStart"] = *in.ReplacementStart
		params["replacementEnd"] = *in.ReplacementEnd
	default:
		return "", nil, invalidInput("composition replacement range is invalid")
	}
	return "Input.imeSetComposition", params, nil
}

type surfaceHandle struct {
	sessionID string
	viewportW uint32
	viewportH uint32
	commands  chan SurfaceInput
	presented chan struct{} // 容量 1：FramePresented 通知工作协程上一帧已呈现（非阻塞发送）
	stop      chan struct{} // Close 时关闭
	stopOnce  sync.Once
	done      chan struct{} // 工作协程结束时关闭
}

func (h *surfaceHandle) requestStop() { h.stopOnce.Do(func() { close(h.stop) }) }

// SurfaceManager 管理一个浏览器管理器名下的实时画面（Rust 的 BrowserSurfaceManager）。
type SurfaceManager struct {
	mu       sync.Mutex
	surfaces map[string]*surfaceHandle
}

// NewSurfaceManager 构造空的画面管理器。
func NewSurfaceManager() *SurfaceManager {
	return &SurfaceManager{surfaces: map[string]*surfaceHandle{}}
}

// Open 打开一个画面：返回画面 ID 和事件通道。事件通道在工作协程结束（发出 Closed 事件）后关闭。
// 容量检查先于目标发现，与 Rust 的错误优先级一致。视口夹到 320×240 到 1920×1200。
func (m *SurfaceManager) Open(ctx context.Context, sessionID, pageID string, cdpPort uint16, viewportWidth, viewportHeight uint32) (string, <-chan SurfaceEvent, error) {
	if m.full() {
		return "", nil, &SurfaceError{Kind: SurfaceCapacity}
	}
	// 面板常在页面刚建好、刚换掉的瞬间来开画面：Chrome 的目标清单这时还没有它，等一小会儿再放弃。
	// 等待不占着管理器的锁，别的画面照常收输入。
	wsURL, err := discoverSurfaceTarget(ctx, cdpPort, pageID)
	if err != nil {
		return "", nil, surfaceCdp(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.surfaces) >= maxSurfaces {
		return "", nil, &SurfaceError{Kind: SurfaceCapacity}
	}
	surfaceID := "surface_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	w := min(max(viewportWidth, 320), 1920)
	h := min(max(viewportHeight, 240), 1200)
	events := make(chan SurfaceEvent, surfaceEventBuffer)
	handle := &surfaceHandle{
		sessionID: sessionID, viewportW: w, viewportH: h,
		commands:  make(chan SurfaceInput, surfaceCommandQueue),
		presented: make(chan struct{}, 1),
		stop:      make(chan struct{}), done: make(chan struct{}),
	}
	go runSurface(handle, surfaceID, pageID, wsURL, events)
	m.surfaces[surfaceID] = handle
	return surfaceID, events, nil
}

func (m *SurfaceManager) full() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.surfaces) >= maxSurfaces
}

// 画面开不出来时等页面目标出现的上限和轮询间隔（测试里改小）。
var (
	surfaceTargetWait = 3 * time.Second
	surfaceTargetPoll = 250 * time.Millisecond
)

// discoverSurfaceTarget 取页面目标的 WebSocket 地址；目标暂时不在清单里时每隔 surfaceTargetPoll 再看一次，
// 最多等 surfaceTargetWait。别的错误（连不上、响应坏掉）和 ctx 取消立即返回。
func discoverSurfaceTarget(ctx context.Context, cdpPort uint16, pageID string) (string, error) {
	deadline := time.Now().Add(surfaceTargetWait)
	for {
		wsURL, err := DiscoverTargetWSURL(ctx, cdpPort, pageID)
		if err == nil {
			return wsURL, nil
		}
		var cdpErr *CdpError
		if !errors.As(err, &cdpErr) || cdpErr.Kind != CdpNoTarget || !time.Now().Add(surfaceTargetPoll).Before(deadline) {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(surfaceTargetPoll):
		}
	}
}

// Input 校验并转交一个输入。不合法的输入在这里拒绝：在工作协程里它会结束整个画面而调用方却得到 Ok。
func (m *SurfaceManager) Input(surfaceID string, input SurfaceInput) error {
	m.mu.Lock()
	h, ok := m.surfaces[surfaceID]
	m.mu.Unlock()
	if !ok {
		return &SurfaceError{Kind: SurfaceNotFound, Message: surfaceID}
	}
	if _, _, err := input.CdpCall(h.viewportW, h.viewportH); err != nil {
		return err
	}
	select {
	case h.commands <- input:
		return nil
	case <-h.done:
		return &SurfaceError{Kind: SurfaceClosed}
	case <-h.stop:
		return &SurfaceError{Kind: SurfaceClosed}
	}
}

// Contains 报告画面是否登记在册。
func (m *SurfaceManager) Contains(surfaceID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.surfaces[surfaceID]
	return ok
}

// SessionID 返回画面所属的浏览器会话。
func (m *SurfaceManager) SessionID(surfaceID string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.surfaces[surfaceID]
	if !ok {
		return "", false
	}
	return h.sessionID, true
}

// FramePresented 告诉画面上一帧已经呈现：每交出一帧，呈现后调用一次。
// 工作协程收到后交出在途期间到达的最新一帧（如果有）。应答不等呈现，见 runSurfaceLoop。
// 这里只通知工作协程（它独占命令和应答的发送），所以不会阻塞。
func (m *SurfaceManager) FramePresented(surfaceID string) error {
	m.mu.Lock()
	h, ok := m.surfaces[surfaceID]
	m.mu.Unlock()
	if !ok {
		return &SurfaceError{Kind: SurfaceNotFound, Message: surfaceID}
	}
	select {
	case h.presented <- struct{}{}:
	default: // 已有一个呈现信号还没被取走，合并成一个
	}
	return nil
}

// Close 关闭画面。已关闭的画面（或工作协程早已结束的）返回 false，所以关闭是幂等的。
func (m *SurfaceManager) Close(surfaceID string) bool {
	m.mu.Lock()
	h, ok := m.surfaces[surfaceID]
	delete(m.surfaces, surfaceID)
	m.mu.Unlock()
	if !ok {
		return false
	}
	return h.stopIfRunning()
}

func (h *surfaceHandle) stopIfRunning() bool {
	select {
	case <-h.done:
		return false
	default:
	}
	h.requestStop()
	return true
}

// CloseSession 关闭属于某个浏览器会话的所有画面，返回个数。
func (m *SurfaceManager) CloseSession(sessionID string) int {
	m.mu.Lock()
	var victims []*surfaceHandle
	for id, h := range m.surfaces {
		if h.sessionID == sessionID {
			victims = append(victims, h)
			delete(m.surfaces, id)
		}
	}
	m.mu.Unlock()
	for _, h := range victims {
		h.requestStop()
	}
	return len(victims)
}

// TerminateAll 关闭全部画面（应用退出）。
func (m *SurfaceManager) TerminateAll() {
	m.mu.Lock()
	all := m.surfaces
	m.surfaces = map[string]*surfaceHandle{}
	m.mu.Unlock()
	for _, h := range all {
		h.requestStop()
	}
}

// Len 返回登记在册的画面数。
func (m *SurfaceManager) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.surfaces)
}

// runSurface 是画面的工作协程：先发 Error（如果有），最后一定发 Closed，然后关闭事件通道。
func runSurface(h *surfaceHandle, surfaceID, pageID, wsURL string, events chan<- SurfaceEvent) {
	defer close(h.done)
	defer close(events)
	emit := func(ev SurfaceEvent) bool {
		select {
		case events <- ev:
			return true
		default:
		}
		select {
		case events <- ev:
			return true
		case <-h.stop:
			return false
		}
	}
	if err := runSurfaceLoop(h, surfaceID, pageID, wsURL, emit); err != nil {
		emit(SurfaceEvent{Kind: SurfaceErrorEvent, SurfaceID: surfaceID, PageID: pageID, Message: err.Error()})
	}
	emit(SurfaceEvent{Kind: SurfaceClosedEvent, SurfaceID: surfaceID, PageID: pageID})
}

// stopAckTimeout 是收尾时等 Page.stopScreencast 应答的上限。
const stopAckTimeout = time.Second

func runSurfaceLoop(h *surfaceHandle, surfaceID, pageID, wsURL string, emit func(SurfaceEvent) bool) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// 停止请求只在连接建立期间打断连接；连上之后由主循环自己处理停止，这样收尾时还能把 Page.stopScreencast 发出去
	// （ctx 一取消，连接的读写都会失败，停止命令就丢了）。
	var connecting atomic.Bool
	connecting.Store(true)
	go func() {
		select {
		case <-h.stop:
			if connecting.Load() {
				cancel()
			}
		case <-ctx.Done():
		}
	}()
	client, err := ConnectRaw(ctx, wsURL)
	connecting.Store(false)
	if err != nil {
		if h.stopped() {
			return nil
		}
		return surfaceCdp(err)
	}
	defer client.Close()

	var ids atomic.Uint64
	ids.Store(1)
	send := func(method string, params any) error {
		id := ids.Add(1) - 1
		if err := client.sendRaw(map[string]any{"id": id, "method": method, "params": params}); err != nil {
			return surfaceCdp(err)
		}
		return nil
	}
	w, hgt := h.viewportW, h.viewportH
	if err := send("Emulation.setDeviceMetricsOverride", map[string]any{"width": w, "height": hgt, "deviceScaleFactor": 1, "mobile": false}); err != nil {
		return err
	}
	if err := send("Page.enable", map[string]any{}); err != nil {
		return err
	}
	if err := send("Page.startScreencast", map[string]any{"format": "jpeg", "quality": 70, "maxWidth": w, "maxHeight": hgt, "everyNthFrame": 1}); err != nil {
		return err
	}
	if !emit(SurfaceEvent{Kind: SurfaceStarted, SurfaceID: surfaceID, PageID: pageID, ViewportWidth: w, ViewportHeight: hgt}) {
		return &SurfaceError{Kind: SurfaceClosed}
	}

	var sequence uint64
	// inFlight 表示一帧已经交给 UI、还没呈现。在途期间到达的帧只留最新的一帧（pending），呈现后再交出。
	var inFlight bool
	var pending *SurfaceEvent
	// deliver 交出一帧。序号只给真正交出的帧，被取代的待交帧不占序号。
	deliver := func(ev SurfaceEvent) bool {
		if sequence < math.MaxUint64 {
			sequence++
		}
		ev.Sequence = sequence
		inFlight = true
		return emit(ev)
	}
	// finish 是正常收尾：尽力停掉截屏。
	finish := func() error {
		stopID := ids.Load()
		if send("Page.stopScreencast", map[string]any{}) != nil {
			return nil
		}
		// 等 Chrome 对停止命令的应答（有上限）再断开：连接一断，发送缓冲里还没被对端读走的停止命令可能随 RST 丢掉。
		timer := time.NewTimer(stopAckTimeout)
		defer timer.Stop()
		for {
			select {
			case m := <-client.msgs:
				if m.err == nil {
					if got, ok := msgID(m.value); ok && got == stopID {
						return nil
					}
				}
			case <-client.ended:
				return nil
			case <-timer.C:
				return nil
			}
		}
	}
	for {
		// 先把排队的输入送完，再读下一条消息（Rust：每轮先 try_recv 排空命令）。
	drain:
		for {
			select {
			case in := <-h.commands:
				method, params, err := in.CdpCall(w, hgt)
				if err != nil {
					return err
				}
				if err := send(method, params); err != nil {
					return err
				}
			default:
				break drain
			}
		}
		select {
		case <-h.stop:
			return finish()
		default:
		}
		select {
		case <-h.stop:
			return finish()
		case in := <-h.commands:
			method, params, err := in.CdpCall(w, hgt)
			if err != nil {
				return err
			}
			if err := send(method, params); err != nil {
				return err
			}
		case <-h.presented:
			// 上一帧已呈现：交出在途期间到达的最新一帧（如果有）。没有在途的帧时（重复的呈现信号）什么也不做。
			inFlight = false
			if pending != nil {
				ev := *pending
				pending = nil
				if !deliver(ev) {
					return finish()
				}
			}
		case m := <-client.msgs:
			if m.err != nil {
				return surfaceCdp(m.err)
			}
			var method string
			_ = json.Unmarshal(m.value["method"], &method)
			if method != "Page.screencastFrame" {
				continue
			}
			var params struct {
				SessionID *uint64 `json:"sessionId"`
				Data      *string `json:"data"`
				Metadata  *struct {
					DeviceWidth  *float64 `json:"deviceWidth"`
					DeviceHeight *float64 `json:"deviceHeight"`
				} `json:"metadata"`
			}
			if raw, ok := m.value["params"]; !ok || json.Unmarshal(raw, &params) != nil || params.SessionID == nil {
				continue
			}
			// 每一帧收到就应答。Chrome 同时未确认的帧数有上限，等 UI 呈现才应答会让它停止截屏；画面的节奏由下面的呈现决定。
			if err := send("Page.screencastFrameAck", map[string]any{"sessionId": *params.SessionID}); err != nil {
				return err
			}
			var jpeg []byte
			ok := params.Data != nil
			if ok {
				jpeg, ok = decodeStdBase64(*params.Data)
			}
			if !ok {
				continue
			}
			width, height := w, hgt
			if params.Metadata != nil {
				if params.Metadata.DeviceWidth != nil {
					width = roundU32(*params.Metadata.DeviceWidth)
				}
				if params.Metadata.DeviceHeight != nil {
					height = roundU32(*params.Metadata.DeviceHeight)
				}
			}
			ev := SurfaceEvent{Kind: SurfaceFrame, SurfaceID: surfaceID, PageID: pageID, Width: width, Height: height, JPEG: jpeg}
			if inFlight {
				pending = &ev // 只留最新的一帧，更早的待交帧被它取代
				continue
			}
			if !deliver(ev) {
				return finish()
			}
		case <-client.ended:
			// 读循环结束前可能还有一条在路上。
			select {
			case m := <-client.msgs:
				if m.err != nil {
					return surfaceCdp(m.err)
				}
				continue
			default:
			}
			client.endMu.Lock()
			raw := client.endRaw
			client.endMu.Unlock()
			var ce *ws.CloseError
			if errors.As(raw, &ce) && ce.Code != ws.CloseAbnormal {
				return finish()
			}
			if h.stopped() {
				return nil
			}
			return surfaceCdp(client.endError())
		}
	}
}

func (h *surfaceHandle) stopped() bool {
	select {
	case <-h.stop:
		return true
	default:
		return false
	}
}

// roundU32 是 Rust 的 `value.round() as u32`：四舍五入（远离零），再饱和转换。
func roundU32(v float64) uint32 {
	if math.IsNaN(v) {
		return 0
	}
	r := math.Round(v)
	switch {
	case r <= 0:
		return 0
	case r >= math.MaxUint32:
		return math.MaxUint32
	default:
		return uint32(r)
	}
}

// decodeStdBase64 按 Rust base64 STANDARD 引擎的规则解码：带填充，不接受换行。
func decodeStdBase64(s string) ([]byte, bool) {
	if strings.ContainsAny(s, "\r\n") {
		return nil, false
	}
	b, err := base64.StdEncoding.Strict().DecodeString(s)
	return b, err == nil
}
