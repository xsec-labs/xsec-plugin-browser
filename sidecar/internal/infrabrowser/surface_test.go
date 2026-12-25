package browser

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/ws"
)

func i64(v int64) *int64 { return &v }

// 对应 surface.rs 的 maps_mouse_input_to_cdp_and_rejects_out_of_bounds。
func TestMapsMouseInputToCdpAndRejectsOutOfBounds(t *testing.T) {
	in := MouseInput{EventType: "down", X: 120, Y: 80, Button: ptr("left"), Buttons: i64(1), ClickCount: i64(1)}
	method, params, err := in.CdpCall(800, 600)
	if err != nil {
		t.Fatal(err)
	}
	if method != "Input.dispatchMouseEvent" || params["type"] != "mousePressed" {
		t.Fatalf("method=%q params=%v", method, params)
	}
	want := map[string]any{
		"type": "mousePressed", "x": 120.0, "y": 80.0, "button": "left", "buttons": int64(1), "clickCount": int64(1),
		"modifiers": int64(0), "deltaX": 0.0, "deltaY": 0.0, "pointerType": "mouse",
	}
	if !reflect.DeepEqual(params, want) {
		t.Fatalf("params = %#v", params)
	}
	if _, _, err := (MouseInput{EventType: "move", X: 801, Y: 80}).CdpCall(800, 600); err == nil {
		t.Fatal("out-of-bounds accepted")
	}
}

func TestMouseInputValidation(t *testing.T) {
	cases := []struct {
		name string
		in   MouseInput
		want string
	}{
		{"event", MouseInput{EventType: "drag"}, "invalid browser surface input: unsupported mouse event drag"},
		{"negative", MouseInput{EventType: "move", X: -1}, "invalid browser surface input: mouse coordinates are outside the viewport"},
		{"button", MouseInput{EventType: "move", Button: ptr("thumb")}, "invalid browser surface input: invalid mouse button"},
	}
	for _, c := range cases {
		if _, _, err := c.in.CdpCall(800, 600); err == nil || err.Error() != c.want {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
	// 点击次数夹到 0..3。
	_, p, _ := MouseInput{EventType: "down", ClickCount: i64(9)}.CdpCall(800, 600)
	if p["clickCount"] != int64(3) {
		t.Fatalf("clickCount = %v", p["clickCount"])
	}
	_, p, _ = MouseInput{EventType: "down", ClickCount: i64(-4)}.CdpCall(800, 600)
	if p["clickCount"] != int64(0) {
		t.Fatalf("clickCount = %v", p["clickCount"])
	}
}

func TestKeyAndInsertInput(t *testing.T) {
	method, p, err := KeyInput{EventType: "down", Key: "a", Code: "KeyA", Text: ptr("a")}.CdpCall(1, 1)
	if err != nil || method != "Input.dispatchKeyEvent" || p["type"] != "rawKeyDown" || p["unmodifiedText"] != "a" || p["autoRepeat"] != false {
		t.Fatalf("%v %v %v", method, p, err)
	}
	for ev, want := range map[string]string{"up": "keyUp", "char": "char"} {
		_, p, _ := KeyInput{EventType: ev}.CdpCall(1, 1)
		if p["type"] != want {
			t.Errorf("%s -> %v", ev, p["type"])
		}
	}
	if _, _, err := (KeyInput{EventType: "press"}).CdpCall(1, 1); err == nil || err.Error() != "invalid browser surface input: unsupported key event press" {
		t.Fatalf("err = %v", err)
	}
	if _, _, err := (KeyInput{EventType: "down", Key: strings.Repeat("k", 129)}).CdpCall(1, 1); err == nil || err.Error() != "invalid browser surface input: key payload is too large" {
		t.Fatalf("err = %v", err)
	}
	if _, _, err := (KeyInput{EventType: "down", Text: ptr(strings.Repeat("t", 257))}).CdpCall(1, 1); err == nil {
		t.Fatal("long text accepted")
	}
	if _, p, err := (InsertTextInput{Text: "hi"}).CdpCall(1, 1); err != nil || p["text"] != "hi" {
		t.Fatalf("%v %v", p, err)
	}
	if _, _, err := (InsertTextInput{Text: strings.Repeat("x", maxInsertTextBytes+1)}).CdpCall(1, 1); err == nil || err.Error() != "invalid browser surface input: insert text is too large" {
		t.Fatalf("err = %v", err)
	}
}

func ime(text string, start, end int64, repl *[2]int64) ImeCompositionInput {
	in := ImeCompositionInput{Text: text, SelectionStart: start, SelectionEnd: end}
	if repl != nil {
		in.ReplacementStart, in.ReplacementEnd = i64(repl[0]), i64(repl[1])
	}
	return in
}

// 对应 maps_ime_composition_to_cdp_with_utf16_offsets。
func TestMapsImeCompositionToCdpWithUTF16Offsets(t *testing.T) {
	// 拼音预编辑：两个 BMP 字符是两个 UTF-16 码元。
	method, params, err := ime("渗透", 0, 2, nil).CdpCall(800, 600)
	if err != nil || method != "Input.imeSetComposition" {
		t.Fatalf("%q %v", method, err)
	}
	if want := map[string]any{"text": "渗透", "selectionStart": int64(0), "selectionEnd": int64(2)}; !reflect.DeepEqual(params, want) {
		t.Fatalf("params = %v", params)
	}
	// 增补平面字符是两个 UTF-16 码元。
	_, params, err = ime("a𠀀", 1, 3, &[2]int64{4, 6}).CdpCall(800, 600)
	if err != nil || params["selectionEnd"] != int64(3) || params["replacementStart"] != int64(4) || params["replacementEnd"] != int64(6) {
		t.Fatalf("%v %v", params, err)
	}
	// 空预编辑取消它。
	_, params, _ = ime("", 0, 0, nil).CdpCall(800, 600)
	if params["text"] != "" {
		t.Fatalf("%v", params)
	}
}

// 对应 rejects_invalid_ime_composition。
func TestRejectsInvalidImeComposition(t *testing.T) {
	for i, in := range []ImeCompositionInput{
		ime("ab", -1, 1, nil),
		ime("ab", 2, 1, nil),
		ime("ab", 0, 3, nil),
		ime("渗透", 0, 3, nil),
		ime("ab", 0, 1, &[2]int64{-1, 2}),
		ime("ab", 0, 1, &[2]int64{3, 2}),
	} {
		_, _, err := in.CdpCall(800, 600)
		var se *SurfaceError
		if !errors.As(err, &se) || se.Kind != SurfaceInvalidInput {
			t.Errorf("case %d: err = %v", i, err)
		}
	}
	half := ImeCompositionInput{Text: "ab", SelectionStart: 0, SelectionEnd: 1, ReplacementStart: i64(1)}
	if _, _, err := half.CdpCall(800, 600); err == nil {
		t.Fatal("half replacement range accepted")
	}
	if _, _, err := ime(strings.Repeat("a", maxInsertTextBytes+1), 0, 0, nil).CdpCall(800, 600); err == nil {
		t.Fatal("large composition accepted")
	}
}

// 对应 browser_surface_close_is_idempotent_for_unknown_id。
func TestBrowserSurfaceCloseIsIdempotentForUnknownID(t *testing.T) {
	if NewSurfaceManager().Close("missing") {
		t.Fatal("closed a missing surface")
	}
}

// 对应 manager_rejects_invalid_input_without_closing_the_surface。
func TestManagerRejectsInvalidInputWithoutClosingTheSurface(t *testing.T) {
	m := NewSurfaceManager()
	h := &surfaceHandle{
		sessionID: "session", viewportW: 800, viewportH: 600,
		commands: make(chan SurfaceInput, 4), stop: make(chan struct{}), done: make(chan struct{}),
	}
	m.surfaces["surface_test"] = h
	// "渗透" 的字节偏移是 6，不是 UTF-16 码元的 2。
	err := m.Input("surface_test", ime("渗透", 0, 6, nil))
	var se *SurfaceError
	if !errors.As(err, &se) || se.Kind != SurfaceInvalidInput {
		t.Fatalf("err = %v", err)
	}
	if len(h.commands) != 0 {
		t.Fatal("invalid input was queued")
	}
	if err := m.Input("surface_test", ime("渗透", 0, 2, nil)); err != nil {
		t.Fatal(err)
	}
	if len(h.commands) != 1 {
		t.Fatal("valid input was not queued")
	}
	if err := m.Input("nope", ime("", 0, 0, nil)); err == nil || err.Error() != "browser surface not found: nope" {
		t.Fatalf("err = %v", err)
	}
	if err := m.FramePresented("nope"); err == nil {
		t.Fatal("FramePresented on missing surface succeeded")
	}
}

// 对应 browser_surface_admin.rs 的 frame_packet_header_is_stable。
func TestFramePacketHeaderIsStable(t *testing.T) {
	p := FramePacket(7, 1280, 800, []byte("jpeg"))
	if string(p[:4]) != "XSBF" || binary.LittleEndian.Uint32(p[4:8]) != 7 ||
		binary.LittleEndian.Uint32(p[8:12]) != 1280 || binary.LittleEndian.Uint32(p[12:16]) != 800 || string(p[16:]) != "jpeg" {
		t.Fatalf("packet = %x", p)
	}
	// 序号截断为 u32（Rust 的 `as u32`）。
	if got := binary.LittleEndian.Uint32(FramePacket(1<<32+5, 1, 1, nil)[4:8]); got != 5 {
		t.Fatalf("seq = %d", got)
	}
}

// 对应 control_events_keep_the_channel_shape_and_frames_have_none。
func TestControlEventsKeepTheChannelShapeAndFramesHaveNone(t *testing.T) {
	started := ControlEvent(SurfaceEvent{Kind: SurfaceStarted, SurfaceID: "surface-1", PageID: "page-1", ViewportWidth: 800, ViewportHeight: 600})
	if want := map[string]any{"kind": "started", "surface_id": "surface-1", "page_id": "page-1", "viewport_width": uint32(800), "viewport_height": uint32(600)}; !reflect.DeepEqual(started, want) {
		t.Fatalf("started = %v", started)
	}
	closed := ControlEvent(SurfaceEvent{Kind: SurfaceClosedEvent, SurfaceID: "surface-1", PageID: "page-1"})
	if want := map[string]any{"kind": "closed", "surface_id": "surface-1", "page_id": "page-1"}; !reflect.DeepEqual(closed, want) {
		t.Fatalf("closed = %v", closed)
	}
	if e := ControlEvent(SurfaceEvent{Kind: SurfaceErrorEvent, SurfaceID: "s", PageID: "p", Message: "boom"}); e["kind"] != "error" || e["message"] != "boom" {
		t.Fatalf("error = %v", e)
	}
	if ControlEvent(SurfaceEvent{Kind: SurfaceFrame, JPEG: []byte{0xff}}) != nil {
		t.Fatal("frame has a control event")
	}
}

// fakeScreencastPage 是一个假的 CDP 页面连接。测试决定什么时候发帧，并按到达顺序记下客户端的每条请求，
// 所以"应答是在呈现之后才发的"可以按请求的先后顺序断言，不靠等待时间。
type fakeScreencastPage struct {
	srv   *httptest.Server
	ready chan *ws.ServerConn // 客户端连上后交出连接（只有一次）
	sc    *ws.ServerConn      // 测试侧持有的连接，只在测试 goroutine 里用
	reqs  chan fakeCDPRequest
}

// fakeCDPRequest 是客户端的一条请求：方法名，以及应答帧时的会话号。
type fakeCDPRequest struct {
	method  string
	session uint64
}

func newFakeScreencastPage(t *testing.T) *fakeScreencastPage {
	t.Helper()
	p := &fakeScreencastPage{ready: make(chan *ws.ServerConn, 1), reqs: make(chan fakeCDPRequest, 64)}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sc, err := ws.Accept(w, r, ws.ServerOptions{})
		if err != nil {
			return
		}
		p.ready <- sc
		for {
			_, data, err := sc.Read()
			if err != nil {
				return
			}
			var req struct {
				ID     *uint64 `json:"id"`
				Method string  `json:"method"`
				Params struct {
					SessionID uint64 `json:"sessionId"`
				} `json:"params"`
			}
			if json.Unmarshal(data, &req) != nil {
				continue
			}
			if req.ID != nil {
				// 和 Chrome 一样应答带 id 的请求（停止画面流时 surface 在等这个应答）。
				_ = sc.WriteText(fmt.Sprintf(`{"id":%d,"result":{}}`, *req.ID))
			}
			p.reqs <- fakeCDPRequest{method: req.Method, session: req.Params.SessionID}
		}
	}))
	t.Cleanup(p.srv.Close)
	return p
}

// wsURL 是这个假页面的 WebSocket 地址。
func (p *fakeScreencastPage) wsURL() string {
	return "ws" + strings.TrimPrefix(p.srv.URL, "http") + "/devtools/page/page-1"
}

// sendFrame 从页面发一帧，会话号为 session。
func (p *fakeScreencastPage) sendFrame(t *testing.T, session uint64) {
	t.Helper()
	if p.sc == nil {
		select {
		case p.sc = <-p.ready:
		case <-time.After(5 * time.Second):
			t.Fatal("the surface never connected")
		}
	}
	frame, err := json.Marshal(map[string]any{"method": "Page.screencastFrame", "params": map[string]any{
		"data": base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("frame-%d", session))), "metadata": map[string]any{}, "sessionId": session,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.sc.WriteText(string(frame)); err != nil {
		t.Fatal(err)
	}
}

// next 返回客户端的下一条请求。
func (p *fakeScreencastPage) next(t *testing.T) fakeCDPRequest {
	t.Helper()
	select {
	case r := <-p.reqs:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a request from the surface")
		return fakeCDPRequest{}
	}
}

// expect 返回下一条方法为 method 的请求，中间的请求跳过。
func (p *fakeScreencastPage) expect(t *testing.T, method string) fakeCDPRequest {
	t.Helper()
	for {
		if r := p.next(t); r.method == method {
			return r
		}
	}
}

// nextSurfaceEvent 返回画面的下一个事件。
func nextSurfaceEvent(t *testing.T, events <-chan SurfaceEvent) SurfaceEvent {
	t.Helper()
	select {
	case ev, ok := <-events:
		if !ok {
			t.Fatal("surface events closed early")
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a surface event")
		return SurfaceEvent{}
	}
}

// 回归：Chrome 同时未确认的帧数有上限，所以每帧收到就应答。页面在上一帧呈现前又画了几次时，最新的一帧必须在呈现后交出，
// 不能被丢掉：丢掉的话，页面最后一次绘制就永远到不了画面。
func TestLatestFrameIsDeliveredAfterPresentation(t *testing.T) {
	page := newFakeScreencastPage(t)
	h := &surfaceHandle{
		sessionID: "session", viewportW: 800, viewportH: 600,
		commands: make(chan SurfaceInput, 4), presented: make(chan struct{}, 1),
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	const id = "surface_latest"
	m := NewSurfaceManager()
	m.surfaces[id] = h
	events := make(chan SurfaceEvent, surfaceEventBuffer)
	go runSurface(h, id, "page-1", page.wsURL(), events)
	t.Cleanup(func() { h.requestStop(); <-h.done })

	if ev := nextSurfaceEvent(t, events); ev.Kind != SurfaceStarted {
		t.Fatalf("first event = %+v, want started", ev)
	}
	page.expect(t, "Page.startScreencast")

	// 第 1 帧交给 UI，收到就应答。
	page.sendFrame(t, 1)
	expectFrame(t, nextSurfaceEvent(t, events), 1, "frame-1")
	if r := page.expect(t, "Page.screencastFrameAck"); r.session != 1 {
		t.Fatalf("ack for frame 1 has session %d, want 1", r.session)
	}

	// 第 1 帧还没呈现，第 2、3 帧就到了：两帧都马上应答，但都还不交给 UI。
	page.sendFrame(t, 2)
	page.sendFrame(t, 3)
	for _, want := range []uint64{2, 3} {
		if r := page.expect(t, "Page.screencastFrameAck"); r.session != want {
			t.Fatalf("ack has session %d, want %d", r.session, want)
		}
	}
	select {
	case ev := <-events:
		t.Fatalf("a frame was delivered before frame 1 was presented: %+v", ev)
	default:
	}

	// 呈现第 1 帧之后交出最新的第 3 帧；第 2 帧被它取代，不占序号。
	if err := m.FramePresented(id); err != nil {
		t.Fatal(err)
	}
	expectFrame(t, nextSurfaceEvent(t, events), 2, "frame-3")

	// 第 3 帧在途时到达的第 4 帧同样马上应答，留到第 3 帧呈现之后再交出。
	page.sendFrame(t, 4)
	if r := page.expect(t, "Page.screencastFrameAck"); r.session != 4 {
		t.Fatalf("ack has session %d, want 4", r.session)
	}
	if err := m.FramePresented(id); err != nil {
		t.Fatal(err)
	}
	expectFrame(t, nextSurfaceEvent(t, events), 3, "frame-4")

	// 每帧只应答一次：呈现本身不再发应答。屏障：输入之前不能出现应答。
	if err := m.Input(id, InsertTextInput{Text: "x"}); err != nil {
		t.Fatal(err)
	}
	for r := page.next(t); r.method != "Input.insertText"; r = page.next(t) {
		if r.method == "Page.screencastFrameAck" {
			t.Fatalf("frame %d was acknowledged twice", r.session)
		}
	}

	h.requestStop()
	page.expect(t, "Page.stopScreencast")
	if ev := nextSurfaceEvent(t, events); ev.Kind != SurfaceClosedEvent {
		t.Fatalf("event = %+v, want closed", ev)
	}
}

// expectFrame 断言 ev 是序号为 seq、内容为 jpeg 的画面帧。
func expectFrame(t *testing.T, ev SurfaceEvent, seq uint64, jpeg string) {
	t.Helper()
	if ev.Kind != SurfaceFrame || ev.Sequence != seq || string(ev.JPEG) != jpeg {
		t.Fatalf("event kind %v seq %d jpeg %q, want frame %d %q", ev.Kind, ev.Sequence, ev.JPEG, seq, jpeg)
	}
}

func TestRoundU32MatchesRustCast(t *testing.T) {
	for in, want := range map[float64]uint32{0.4: 0, 0.5: 1, 1279.6: 1280, -3: 0, 1e12: 4294967295} {
		if got := roundU32(in); got != want {
			t.Errorf("roundU32(%v) = %d, want %d", in, got, want)
		}
	}
}

// fakeTargetList 是只有 /json/list 的假 Chrome：前 missing 次请求目标清单是空的，之后列出 pageID，
// 它的调试地址是 wsURL。返回它的端口和被请求的次数。
func fakeTargetList(t *testing.T, pageID, wsURL string, missing int) (uint16, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/list" {
			http.NotFound(w, r)
			return
		}
		if int(calls.Add(1)) <= missing {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		fmt.Fprintf(w, `[{"id":%q,"type":"page","title":"","url":"https://example.com/","webSocketDebuggerUrl":%q}]`, pageID, wsURL)
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	return uint16(port), &calls
}

func fastSurfaceTargetWait(t *testing.T, wait, poll time.Duration) {
	t.Helper()
	oldWait, oldPoll := surfaceTargetWait, surfaceTargetPoll
	surfaceTargetWait, surfaceTargetPoll = wait, poll
	t.Cleanup(func() { surfaceTargetWait, surfaceTargetPoll = oldWait, oldPoll })
}

// 面板在页面刚建好的瞬间来开画面：目标清单里暂时没有这个页面时，画面等它出现，而不是立刻报“找不到调试地址”。
func TestSurfaceOpenWaitsForThePageToAppear(t *testing.T) {
	fastSurfaceTargetWait(t, 5*time.Second, time.Millisecond)
	page := newFakeScreencastPage(t)
	port, calls := fakeTargetList(t, "page-1", page.wsURL(), 3)
	m := NewSurfaceManager()
	id, events, err := m.Open(context.Background(), "session", "page-1", port, 800, 600)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { m.Close(id) })
	if n := calls.Load(); n < 4 {
		t.Fatalf("the target list was read %d times, want at least 4", n)
	}
	if ev := nextSurfaceEvent(t, events); ev.Kind != SurfaceStarted {
		t.Fatalf("first event = %+v, want started", ev)
	}
}

// 页面一直没有出现：等到上限后返回原来的“找不到调试地址”，画面也没有登记。
func TestSurfaceOpenGivesUpWhenThePageNeverAppears(t *testing.T) {
	fastSurfaceTargetWait(t, 30*time.Millisecond, time.Millisecond)
	port, calls := fakeTargetList(t, "page-1", "ws://127.0.0.1:1/x", 1<<30)
	m := NewSurfaceManager()
	_, _, err := m.Open(context.Background(), "session", "page-1", port, 800, 600)
	var se *SurfaceError
	if !errors.As(err, &se) || se.Kind != SurfaceCdp || se.Cdp == nil || !strings.Contains(err.Error(), "no websocket debugger url found") {
		t.Fatalf("Open error = %v, want the no-target CDP error", err)
	}
	if n := calls.Load(); n < 2 {
		t.Fatalf("the target list was read %d times, want it polled before giving up", n)
	}
	if n := m.Len(); n != 0 {
		t.Fatalf("%d surfaces registered", n)
	}
}

// 取消 ctx 立刻停止等待，返回 ctx 的错误。
func TestSurfaceOpenStopsWaitingWhenCancelled(t *testing.T) {
	fastSurfaceTargetWait(t, time.Hour, time.Millisecond)
	second := make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 2 {
			close(second)
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	portNum, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, err := NewSurfaceManager().Open(ctx, "session", "page-1", uint16(portNum), 800, 600)
		done <- err
	}()
	<-second
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Open error = %v, want context canceled", err)
	}
}

// 连不上 Chrome 不是“页面还没出现”：立即返回，不等待也不重试。
func TestSurfaceOpenDoesNotWaitWhenChromeIsUnreachable(t *testing.T) {
	fastSurfaceTargetWait(t, time.Hour, time.Hour)
	srv := httptest.NewServer(http.NotFoundHandler())
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	portNum, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	srv.Close()
	done := make(chan error, 1)
	go func() {
		_, _, err := NewSurfaceManager().Open(context.Background(), "session", "page-1", uint16(portNum), 800, 600)
		done <- err
	}()
	var cdpErr *CdpError
	if err := <-done; !errors.As(err, &cdpErr) || cdpErr.Kind != CdpHTTP {
		t.Fatalf("Open error = %v, want an immediate CdpHTTP error", err)
	}
}
