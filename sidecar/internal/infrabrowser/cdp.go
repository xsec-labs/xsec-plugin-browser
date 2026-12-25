package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/ws"
	"github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/serdejson"
)

// 这个文件是 crates/xsec-browser/src/cdp.rs 的 Go 移植：只实现浏览器工具需要的那几个 CDP 方法，
// 不引入 CDP 库，直接在一条 WebSocket 上说 JSON-RPC。错误的文字与 Rust 的 CdpError 一致（R 通道逐字比较）。

// CdpErrorKind 是 CdpError 的种类，对应 Rust 的 CdpError 变体。
type CdpErrorKind int

const (
	CdpHTTP      CdpErrorKind = iota // http transport
	CdpWebSocket                     // websocket
	CdpNoTarget                      // no websocket debugger url found
	CdpProtocol                      // cdp error
	CdpTimeout                       // timeout waiting for CDP response
	CdpIO                            // io
	CdpJSON                          // json
)

// CdpError 是 CDP 客户端的错误。
type CdpError struct {
	Kind    CdpErrorKind
	Message string
	// Code 只在 CdpProtocol 里有意义。
	Code int64
}

func (e *CdpError) Error() string {
	switch e.Kind {
	case CdpHTTP:
		return "http transport: " + e.Message
	case CdpWebSocket:
		return "websocket: " + e.Message
	case CdpNoTarget:
		return "no websocket debugger url found"
	case CdpProtocol:
		return fmt.Sprintf("cdp error %d: %s", e.Code, e.Message)
	case CdpTimeout:
		return "timeout waiting for CDP response: " + e.Message
	case CdpIO:
		return "io: " + e.Message
	default:
		return "json: " + e.Message
	}
}

func cdpErr(kind CdpErrorKind, format string, a ...any) *CdpError {
	return &CdpError{Kind: kind, Message: fmt.Sprintf(format, a...)}
}

var errNoTarget = &CdpError{Kind: CdpNoTarget}

// CdpTarget 是 /json/list 的一项（Rust 的 CdpTarget）。
type CdpTarget struct {
	ID                   string  `json:"id"`
	TargetType           string  `json:"type"`
	Title                string  `json:"title"`
	URL                  string  `json:"url"`
	WebSocketDebuggerURL *string `json:"webSocketDebuggerUrl"`
	OpenerID             *string `json:"openerId"`
}

// targetSerde 是 CdpTarget 的 #[derive(Deserialize)]（serdejson 是 serde_json 的移植，所以报错文字和位置与 Rust 一致）：
// id、type 必填且是字符串；title、url 缺省为空串但不接受 null；webSocketDebuggerUrl、openerId 是可空字符串（缺省为 None）。
var targetSerde = (&serdejson.Struct{
	Name: "CdpTarget",
	Fields: []serdejson.Field{
		{Name: "id", T: serdejson.String},
		{Name: "type", T: serdejson.String},
		{Name: "title", T: serdejson.String, Default: func() any { return "" }},
		{Name: "url", T: serdejson.String, Default: func() any { return "" }},
		{Name: "webSocketDebuggerUrl", T: serdejson.Option(serdejson.String), Opt: true},
		{Name: "openerId", T: serdejson.Option(serdejson.String), Opt: true},
	},
}).T()

func targetFromObj(v any) CdpTarget {
	o := v.(serdejson.Obj)
	opt := func(key string) *string {
		if s, ok := o[key].(string); ok {
			return &s
		}
		return nil
	}
	return CdpTarget{
		ID:                   o["id"].(string),
		TargetType:           o["type"].(string),
		Title:                o["title"].(string),
		URL:                  o["url"].(string),
		WebSocketDebuggerURL: opt("webSocketDebuggerUrl"),
		OpenerID:             opt("openerId"),
	}
}

// UnmarshalJSON 按 serde 的规则解码一个目标。
func (t *CdpTarget) UnmarshalJSON(b []byte) error {
	v, err := serdejson.FromSlice(b, targetSerde)
	if err != nil {
		return err
	}
	*t = targetFromObj(v)
	return nil
}

// decodeTargets 是 serde_json::from_str::<Vec<CdpTarget>>。
func decodeTargets(body string) ([]CdpTarget, error) {
	v, err := serdejson.FromSlice([]byte(body), serdejson.Vec(targetSerde))
	if err != nil {
		return nil, err
	}
	items := v.([]any)
	out := make([]CdpTarget, 0, len(items))
	for _, it := range items {
		out = append(out, targetFromObj(it))
	}
	return out, nil
}

// 与 Rust 常量一致的超时。
const (
	httpIOTimeout  = 2 * time.Second
	callTimeout    = 30 * time.Second
	attachTimeout  = 5 * time.Second
	maxCdpMessage  = 64 << 20
	httpDialTimout = 5 * time.Second
)

// ListPageTargets 取 /json/list 里 type 为 page 的目标。/json/list 是页面清单的权威来源；浏览器级目标元数据
// （Target.getTargets）只补充弹窗的 opener，有些 Chrome 配置只允许一个 DevTools WebSocket 客户端，
// 所以它失败不能让页面不可用。
func ListPageTargets(ctx context.Context, cdpPort uint16) ([]CdpTarget, error) {
	body, err := httpGetLocal(ctx, fmt.Sprintf("http://127.0.0.1:%d/json/list", cdpPort))
	if err != nil {
		return nil, cdpErr(CdpHTTP, "%s", rustIOErrorText(err))
	}
	all, err := decodeTargets(body)
	if err != nil {
		return nil, cdpErr(CdpJSON, "%s", err.Error())
	}
	targets := make([]CdpTarget, 0, len(all))
	for _, t := range all {
		if t.TargetType == "page" {
			targets = append(targets, t)
		}
	}
	if openers, err := targetOpeners(ctx, cdpPort); err == nil {
		for i := range targets {
			if opener, ok := openers[targets[i].ID]; ok {
				targets[i].OpenerID = opener
			}
		}
	}
	return targets, nil
}

func jsonErrText(err error) string {
	var syn *json.SyntaxError
	if errors.As(err, &syn) {
		return fmt.Sprintf("%s at offset %d", syn.Error(), syn.Offset)
	}
	return err.Error()
}

func targetOpeners(ctx context.Context, cdpPort uint16) (map[string]*string, error) {
	wsURL, err := DiscoverBrowserWSURL(ctx, cdpPort)
	if err != nil {
		return nil, err
	}
	c, err := ConnectRaw(ctx, wsURL)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	result, err := c.Call(ctx, "Target.getTargets", struct{}{})
	if err != nil {
		return nil, err
	}
	var infos struct {
		TargetInfos []struct {
			TargetID string  `json:"targetId"`
			OpenerID *string `json:"openerId"`
		} `json:"targetInfos"`
	}
	if err := json.Unmarshal(result, &infos); err != nil || infos.TargetInfos == nil {
		return nil, cdpErr(CdpJSON, "invalid targetInfos")
	}
	out := make(map[string]*string, len(infos.TargetInfos))
	for _, i := range infos.TargetInfos {
		out[i.TargetID] = i.OpenerID
	}
	return out, nil
}

// DiscoverBrowserWSURL 从 /json/version 取浏览器级 WebSocket 地址。
func DiscoverBrowserWSURL(ctx context.Context, cdpPort uint16) (string, error) {
	body, err := httpGetLocal(ctx, fmt.Sprintf("http://127.0.0.1:%d/json/version", cdpPort))
	if err != nil {
		return "", cdpErr(CdpHTTP, "%s", rustIOErrorText(err))
	}
	var info struct {
		WebSocketDebuggerURL *string `json:"webSocketDebuggerUrl"`
	}
	if err := json.Unmarshal([]byte(body), &info); err != nil {
		return "", cdpErr(CdpJSON, "%s", jsonErrText(err))
	}
	if info.WebSocketDebuggerURL == nil {
		return "", errNoTarget
	}
	return *info.WebSocketDebuggerURL, nil
}

// DiscoverTargetWSURL 取某个页面目标的 WebSocket 地址。
func DiscoverTargetWSURL(ctx context.Context, cdpPort uint16, targetID string) (string, error) {
	targets, err := ListPageTargets(ctx, cdpPort)
	if err != nil {
		return "", err
	}
	for _, t := range targets {
		if t.ID == targetID && t.WebSocketDebuggerURL != nil {
			return *t.WebSocketDebuggerURL, nil
		}
	}
	return "", errNoTarget
}

// DiscoverWSURL 取第一个页面目标的 WebSocket 地址，没有页面时退回浏览器级地址。
func DiscoverWSURL(ctx context.Context, cdpPort uint16) (string, error) {
	if targets, err := ListPageTargets(ctx, cdpPort); err == nil {
		for _, t := range targets {
			if t.WebSocketDebuggerURL != nil {
				return *t.WebSocketDebuggerURL, nil
			}
		}
	}
	return DiscoverBrowserWSURL(ctx, cdpPort)
}

// httpGetLocal 是一个很小的阻塞 HTTP GET（原样复刻 Rust 的 ureq_get：HTTP/1.1，只认状态码和 Content-Length，
// 响应没有长度时读到连接关闭或读超时）。返回的 error 文字进入上层的 CdpHTTP。
func httpGetLocal(ctx context.Context, rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	host := u.Hostname()
	if host == "" {
		return "", errors.New("no host")
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	dctx, cancel := context.WithTimeout(ctx, httpDialTimout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return "", err
	}
	defer conn.Close()
	// ctx 结束时让阻塞的读写立刻返回。
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()

	path := u.EscapedPath()
	switch {
	case path == "":
		path = "/"
	case u.RawQuery != "":
		path += "?" + u.RawQuery
	}
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s:%s\r\nAccept: application/json\r\nConnection: close\r\n\r\n", path, host, port)
	_ = conn.SetWriteDeadline(time.Now().Add(httpIOTimeout))
	if _, err := io.WriteString(conn, req); err != nil {
		return "", err
	}
	var buf []byte
	chunk := make([]byte, 8192)
	read := func() (int, error) {
		_ = conn.SetReadDeadline(time.Now().Add(httpIOTimeout))
		return conn.Read(chunk)
	}
	headerEnd := 0
	for {
		if i := bytes.Index(buf, []byte("\r\n\r\n")); i >= 0 {
			headerEnd = i + 4
			break
		}
		n, err := read()
		buf = append(buf, chunk[:n]...)
		if n > 0 {
			continue
		}
		if err == io.EOF {
			return "", errors.New("connection closed before complete HTTP headers")
		}
		if err != nil {
			return "", err
		}
	}
	if !utf8.Valid(buf[:headerEnd]) {
		return "", errors.New("invalid utf-8 sequence in HTTP headers")
	}
	headers := string(buf[:headerEnd])
	lines := strings.Split(strings.TrimSuffix(headers, "\r\n\r\n"), "\n")
	statusLine := strings.TrimRight(lines[0], "\r")
	fields := strings.Fields(statusLine)
	if len(fields) < 2 {
		return "", fmt.Errorf("invalid HTTP status line: %s", statusLine)
	}
	status, err := strconv.ParseUint(fields[1], 10, 16)
	if err != nil {
		return "", fmt.Errorf("invalid HTTP status code: %s", rustParseIntText(fields[1], err))
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("HTTP request failed with status %d", status)
	}
	contentLength := -1
	for _, line := range lines[1:] {
		name, value, ok := strings.Cut(strings.TrimRight(line, "\r"), ":")
		if ok && strings.EqualFold(name, "content-length") {
			value = strings.TrimSpace(value)
			n, err := strconv.ParseUint(value, 10, 64)
			if err != nil {
				return "", fmt.Errorf("invalid Content-Length: %s", rustParseIntText(value, err))
			}
			contentLength = int(n)
			break
		}
	}
	if contentLength >= 0 {
		for len(buf)-headerEnd < contentLength {
			n, err := read()
			buf = append(buf, chunk[:n]...)
			if n > 0 {
				continue
			}
			if err == io.EOF {
				return "", errors.New("connection closed before complete HTTP body")
			}
			if err != nil {
				return "", err
			}
		}
		return utf8String(buf[headerEnd : headerEnd+contentLength])
	}
	for {
		n, err := read()
		buf = append(buf, chunk[:n]...)
		if n > 0 {
			continue
		}
		var ne net.Error
		if err == io.EOF || (errors.As(err, &ne) && ne.Timeout()) {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return utf8String(buf[headerEnd:])
}

func utf8String(b []byte) (string, error) {
	if !utf8.Valid(b) {
		return "", errors.New("invalid utf-8 sequence")
	}
	return string(b), nil
}

// rustParseIntText 给出与 Rust ParseIntError 相同的说明文字。
func rustParseIntText(s string, err error) string {
	if s == "" {
		return "cannot parse integer from empty string"
	}
	if errors.Is(err, strconv.ErrRange) {
		return "number too large to fit in target type"
	}
	return "invalid digit found in string"
}

type cdpMessage struct {
	value map[string]json.RawMessage
	err   *CdpError
}

// CdpClient 是阻塞式 CDP 客户端：一次只有一个命令在途（互斥保证），读到的事件除 close_target 外都丢弃。
// 底层一个 goroutine 持续读 WebSocket，所以 Call 可以带超时又不会弄坏连接。
type CdpClient struct {
	conn  *ws.Conn
	msgs  chan cdpMessage
	done  chan struct{} // Close 时关闭
	ended chan struct{} // 读循环结束时关闭
	endMu sync.Mutex
	end   *CdpError
	// endRaw 是读循环结束的原始原因（表面工作协程区分有序关闭和异常断开）。
	endRaw error

	callMu    sync.Mutex
	nextID    atomic.Uint64
	closeOnce sync.Once
}

// ConnectRaw 连接 wsURL，不附着页面。浏览器级 Target 命令用它。
func ConnectRaw(ctx context.Context, wsURL string) (*CdpClient, error) {
	conn, err := ws.Dial(ctx, wsURL, ws.Options{MaxMessageBytes: maxCdpMessage})
	if err != nil {
		return nil, cdpErr(CdpWebSocket, "%s", err.Error())
	}
	c := &CdpClient{conn: conn, msgs: make(chan cdpMessage), done: make(chan struct{}), ended: make(chan struct{})}
	c.nextID.Store(1)
	go c.pump()
	return c, nil
}

// Connect 连接页面 WebSocket。浏览器端点（/devtools/browser/）要先找一个页面目标附着。
func Connect(ctx context.Context, wsURL string) (*CdpClient, error) {
	c, err := ConnectRaw(ctx, wsURL)
	if err != nil {
		return nil, err
	}
	if strings.Contains(wsURL, "/devtools/browser/") {
		if err := c.attachToPage(ctx); err != nil {
			c.Close()
			return nil, err
		}
	}
	return c, nil
}

// attachToPage 发 Target.getTargets，找到页面就 Target.attachToTarget（id 固定 1、2，与 Rust 一致）。
func (c *CdpClient) attachToPage(ctx context.Context) error {
	if err := c.sendRaw(map[string]any{"id": 1, "method": "Target.getTargets"}); err != nil {
		return err
	}
	resp, err := c.recvForID(ctx, 1, time.Now().Add(attachTimeout))
	if err != nil {
		return err
	}
	var result struct {
		TargetInfos []struct {
			Type     string `json:"type"`
			TargetID string `json:"targetId"`
		} `json:"targetInfos"`
	}
	if raw, ok := resp["result"]; ok {
		_ = json.Unmarshal(raw, &result)
	}
	for _, t := range result.TargetInfos {
		if t.Type == "page" && t.TargetID != "" {
			if err := c.sendRaw(map[string]any{"id": 2, "method": "Target.attachToTarget", "params": map[string]any{"targetId": t.TargetID, "flatten": true}}); err != nil {
				return err
			}
			_, err := c.recvForID(ctx, 2, time.Now().Add(attachTimeout))
			return err
		}
	}
	return nil
}

func (c *CdpClient) pump() {
	defer close(c.ended)
	for {
		op, data, err := c.conn.Read()
		if err != nil {
			c.endMu.Lock()
			c.end = cdpEndError(err)
			c.endRaw = err
			c.endMu.Unlock()
			return
		}
		if op != ws.OpText {
			continue
		}
		var m cdpMessage
		if err := json.Unmarshal(data, &m.value); err != nil {
			m = cdpMessage{err: cdpErr(CdpJSON, "%s", jsonErrText(err))}
		}
		select {
		case c.msgs <- m:
		case <-c.done:
			return
		}
	}
}

func cdpEndError(err error) *CdpError {
	var ce *ws.CloseError
	if errors.As(err, &ce) {
		return cdpErr(CdpWebSocket, "connection closed")
	}
	return cdpErr(CdpWebSocket, "%s", err.Error())
}

func (c *CdpClient) endError() *CdpError {
	c.endMu.Lock()
	defer c.endMu.Unlock()
	if c.end == nil {
		return cdpErr(CdpWebSocket, "connection closed")
	}
	return c.end
}

func (c *CdpClient) sendRaw(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return cdpErr(CdpJSON, "%s", err.Error())
	}
	if err := c.conn.WriteText(string(b)); err != nil {
		return cdpErr(CdpWebSocket, "%s", err.Error())
	}
	return nil
}

// recvJSON 读下一条消息，deadline 到了返回 CdpTimeout（operation 进错误文字）。
func (c *CdpClient) recvJSON(ctx context.Context, deadline time.Time, operation string) (map[string]json.RawMessage, error) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return nil, cdpErr(CdpTimeout, "%s", operation)
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case m := <-c.msgs:
		if m.err != nil {
			return nil, m.err
		}
		return m.value, nil
	case <-c.ended:
		// 读循环结束前可能还有一条在路上：先让它送完。
		select {
		case m := <-c.msgs:
			if m.err != nil {
				return nil, m.err
			}
			return m.value, nil
		default:
		}
		return nil, c.endError()
	case <-timer.C:
		return nil, cdpErr(CdpTimeout, "%s", operation)
	case <-ctx.Done():
		return nil, cdpErr(CdpTimeout, "%s", operation)
	}
}

func msgID(m map[string]json.RawMessage) (uint64, bool) {
	raw, ok := m["id"]
	if !ok {
		return 0, false
	}
	var n uint64
	if json.Unmarshal(raw, &n) != nil {
		return 0, false
	}
	return n, true
}

// recvForID 读到 id 匹配的响应，丢弃中间的事件。
func (c *CdpClient) recvForID(ctx context.Context, id uint64, deadline time.Time) (map[string]json.RawMessage, error) {
	operation := fmt.Sprintf("id=%d", id)
	for {
		m, err := c.recvJSON(ctx, deadline, operation)
		if err != nil {
			return nil, err
		}
		if got, ok := msgID(m); ok && got == id {
			return m, nil
		}
	}
}

// Call 发一个 CDP 命令并等它的响应（默认 30 秒）。
func (c *CdpClient) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.CallTimeout(ctx, method, params, callTimeout)
}

// CallTimeout 同 Call，超时自定。
func (c *CdpClient) CallTimeout(ctx context.Context, method string, params any, timeout time.Duration) (json.RawMessage, error) {
	id := c.nextID.Add(1) - 1
	c.callMu.Lock()
	defer c.callMu.Unlock()
	if err := c.sendRaw(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	m, err := c.recvForID(ctx, id, time.Now().Add(timeout))
	if err != nil {
		return nil, err
	}
	if e, ok := m["error"]; ok {
		return nil, protocolError(e)
	}
	return m["result"], nil
}

func protocolError(raw json.RawMessage) *CdpError {
	var e struct {
		Code    *int64  `json:"code"`
		Message *string `json:"message"`
	}
	_ = json.Unmarshal(raw, &e)
	out := &CdpError{Kind: CdpProtocol, Code: -1, Message: "unknown"}
	if e.Code != nil {
		out.Code = *e.Code
	}
	if e.Message != nil {
		out.Message = *e.Message
	}
	return out
}

// CloseTarget 等 Chromium 真的销毁目标，而不只是接受命令。事件可能先于命令响应到达。
func (c *CdpClient) CloseTarget(ctx context.Context, targetID string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	if _, err := c.CallTimeout(ctx, "Target.setDiscoverTargets", map[string]any{"discover": true}, timeout); err != nil {
		return err
	}
	id := c.nextID.Add(1) - 1
	c.callMu.Lock()
	defer c.callMu.Unlock()
	if err := c.sendRaw(map[string]any{"id": id, "method": "Target.closeTarget", "params": map[string]any{"targetId": targetID}}); err != nil {
		return err
	}
	operation := "Target.closeTarget target=" + targetID
	accepted, destroyed := false, false
	for !accepted || !destroyed {
		m, err := c.recvJSON(ctx, deadline, operation)
		if err != nil {
			return err
		}
		if got, ok := msgID(m); ok && got == id {
			if e, has := m["error"]; has {
				return protocolError(e)
			}
			var res struct {
				Success *bool `json:"success"`
			}
			_ = json.Unmarshal(m["result"], &res)
			if res.Success == nil || !*res.Success {
				return &CdpError{Kind: CdpProtocol, Code: -1, Message: fmt.Sprintf("Chromium did not accept closing target %s", targetID)}
			}
			accepted = true
		}
		var method string
		_ = json.Unmarshal(m["method"], &method)
		if method == "Target.targetDestroyed" {
			var p struct {
				TargetID string `json:"targetId"`
			}
			_ = json.Unmarshal(m["params"], &p)
			if p.TargetID == targetID {
				destroyed = true
			}
		}
	}
	return nil
}

// Navigate 发 Page.navigate。
func (c *CdpClient) Navigate(ctx context.Context, rawURL string) (json.RawMessage, error) {
	return c.Call(ctx, "Page.navigate", map[string]any{"url": rawURL})
}

// Evaluate 发 Runtime.evaluate（returnByValue）。
func (c *CdpClient) Evaluate(ctx context.Context, expression string) (json.RawMessage, error) {
	return c.Call(ctx, "Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true})
}

// Screenshot 返回 PNG 的 base64。
func (c *CdpClient) Screenshot(ctx context.Context, fullPage bool) (string, error) {
	res, err := c.Call(ctx, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": fullPage})
	if err != nil {
		return "", err
	}
	var out struct {
		Data string `json:"data"`
	}
	_ = json.Unmarshal(res, &out)
	return out.Data, nil
}

// Close 关闭连接并结束读循环；重复调用无害。
func (c *CdpClient) Close() {
	c.closeOnce.Do(func() {
		close(c.done)
		_ = c.conn.Close()
	})
}
