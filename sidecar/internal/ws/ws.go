// Package ws 是只够运行时客户端用的 RFC 6455 WebSocket 客户端。
//
// 工程的依赖白名单不含 WebSocket 库，而运行时的事件与数据流都走 WebSocket，
// 并且要读到关闭码（4400、4403、4404、4500 各有含义），x/net/websocket 不给。
// 这里只做客户端：不压缩扩展、不发分片、服务端帧必须不带掩码。
package ws

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// 数据帧的操作码。
const (
	OpText   = 1
	OpBinary = 2

	opContinuation = 0
	opClose        = 8
	opPing         = 9
	opPong         = 10
)

// 常用关闭码。
const (
	CloseNormal          = 1000
	CloseNoStatus        = 1005 // 只在本地使用：关闭帧没有带状态码，不能写进帧里
	CloseProtocolError   = 1002
	CloseInvalidPayload  = 1007
	CloseMessageTooBig   = 1009
	CloseAbnormal        = 1006 // 只在本地使用：连接没有收到关闭帧就断了
	maxControlPayload    = 125
	handshakeBodyLimit   = 64 << 10
	defaultMessageLimit  = 16 << 20
	defaultHandshakeWait = 10 * time.Second
	acceptGUID           = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
)

// CloseError 是对端的关闭帧，或连接没有关闭帧就断了（Code 为 CloseAbnormal）。
type CloseError struct {
	Code   int
	Reason string
}

func (e *CloseError) Error() string {
	if e.Reason == "" {
		return fmt.Sprintf("websocket 已关闭 (%d)", e.Code)
	}
	return fmt.Sprintf("websocket 已关闭 (%d %s)", e.Code, e.Reason)
}

// HandshakeError 是服务端拒绝升级：状态码不是 101。Body 最多 64 KiB，
// 运行时在这里返回 {"error":{code,message,requestId}}。
type HandshakeError struct {
	Status int
	Body   []byte
}

func (e *HandshakeError) Error() string {
	return fmt.Sprintf("websocket 握手被拒绝: HTTP %d", e.Status)
}

// ErrMessageTooBig 在消息超过 Options.MaxMessageBytes 时返回，连接随后被关闭。
var ErrMessageTooBig = errors.New("ws: message too big")

// Options 调整 Dial。
type Options struct {
	// Header 是附加的请求头（Cookie、Origin）。Host 取自 URL。
	Header http.Header
	// MaxMessageBytes 限制一条消息（含分片）的大小，默认 16 MiB。
	MaxMessageBytes int64
	// HandshakeTimeout 默认 10 秒。
	HandshakeTimeout time.Duration
	// Dialer 为空时用零值 net.Dialer。
	Dialer *net.Dialer
}

// Conn 是已升级的连接。一个 goroutine 读，任意 goroutine 写。
type Conn struct {
	c        net.Conn
	br       *bufio.Reader
	maxBytes int64

	wmu       sync.Mutex // 串行化写
	sentClose bool

	closeOnce sync.Once
}

// Dial 连接 ws:// URL（只支持明文，运行时只监听回环）。
func Dial(ctx context.Context, rawURL string, opts Options) (*Conn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("ws: URL 无效: %w", err)
	}
	if u.Scheme != "ws" {
		return nil, fmt.Errorf("ws: 只支持 ws:// URL，得到 %q", u.Scheme)
	}
	dialer := opts.Dialer
	if dialer == nil {
		dialer = &net.Dialer{}
	}
	wait := opts.HandshakeTimeout
	if wait <= 0 {
		wait = defaultHandshakeWait
	}
	dialCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	raw, err := dialer.DialContext(dialCtx, "tcp", u.Host)
	if err != nil {
		return nil, err
	}
	conn, err := handshake(dialCtx, raw, u, opts)
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	return conn, nil
}

func handshake(ctx context.Context, raw net.Conn, u *url.URL, opts Options) (*Conn, error) {
	if deadline, ok := ctx.Deadline(); ok {
		if err := raw.SetDeadline(deadline); err != nil {
			return nil, err
		}
	}
	// ctx 取消时中断握手读写。
	stop := context.AfterFunc(ctx, func() { _ = raw.SetDeadline(time.Unix(1, 0)) })
	defer stop()

	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(nonce[:])
	httpURL := *u
	httpURL.Scheme = "http"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, httpURL.String(), nil)
	if err != nil {
		return nil, err
	}
	for name, values := range opts.Header {
		for _, v := range values {
			req.Header.Add(name, v)
		}
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", key)
	if err := req.Write(raw); err != nil {
		return nil, ctxErr(ctx, err)
	}
	br := bufio.NewReader(raw)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return nil, ctxErr(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, handshakeBodyLimit))
		return nil, &HandshakeError{Status: resp.StatusCode, Body: body}
	}
	sum := sha1.Sum([]byte(key + acceptGUID))
	switch {
	case !headerHasToken(resp.Header, "Upgrade", "websocket"),
		!headerHasToken(resp.Header, "Connection", "upgrade"),
		resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]):
		return nil, errors.New("ws: 服务端的升级响应无效")
	case resp.Header.Get("Sec-WebSocket-Protocol") != "":
		return nil, errors.New("ws: 服务端选择了未请求的子协议")
	case resp.Header.Get("Sec-WebSocket-Extensions") != "":
		return nil, errors.New("ws: 服务端启用了未请求的扩展")
	}
	if err := raw.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	max := opts.MaxMessageBytes
	if max <= 0 {
		max = defaultMessageLimit
	}
	return &Conn{c: raw, br: br, maxBytes: max}, nil
}

func ctxErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func headerHasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

// Read 返回下一条数据消息。ping 自动回 pong；对端关闭帧以 *CloseError 返回
// （并回一个关闭帧）；连接直接断开以 Code 为 CloseAbnormal 的 *CloseError 返回。
// 协议错误关闭连接并返回 *CloseError（1002、1007、1009）。
func (c *Conn) Read() (op int, data []byte, err error) {
	var (
		message []byte
		msgOp   = -1
	)
	for {
		fin, frameOp, payload, err := c.readFrame(int64(len(message)))
		if err != nil {
			return 0, nil, err
		}
		switch frameOp {
		case opPing:
			if err := c.writeFrame(opPong, payload); err != nil {
				return 0, nil, c.abnormal(err)
			}
			continue
		case opPong:
			continue
		case opClose:
			closeErr := parseClose(payload)
			// 回一个关闭帧完成关闭握手；对端可能已断开，写失败无需处理。
			// 1005（无状态码）不能出现在帧里，回 1000。
			reply := closeErr.Code
			if reply == CloseNoStatus {
				reply = CloseNormal
			}
			_ = c.writeClose(reply, "")
			_ = c.Close()
			return 0, nil, closeErr
		case OpText, OpBinary:
			if msgOp != -1 {
				return 0, nil, c.fail(CloseProtocolError, "数据帧打断了分片消息")
			}
			msgOp = frameOp
		case opContinuation:
			if msgOp == -1 {
				return 0, nil, c.fail(CloseProtocolError, "没有起始帧的续帧")
			}
		default:
			return 0, nil, c.fail(CloseProtocolError, "未知操作码")
		}
		message = append(message, payload...)
		if !fin {
			continue
		}
		if msgOp == OpText && !utf8.Valid(message) {
			return 0, nil, c.fail(CloseInvalidPayload, "文本消息不是有效的 UTF-8")
		}
		return msgOp, message, nil
	}
}

func (c *Conn) readFrame(already int64) (fin bool, op int, payload []byte, err error) {
	var head [2]byte
	if _, err := io.ReadFull(c.br, head[:]); err != nil {
		return false, 0, nil, c.abnormal(err)
	}
	fin = head[0]&0x80 != 0
	if head[0]&0x70 != 0 {
		return false, 0, nil, c.fail(CloseProtocolError, "保留位非零")
	}
	op = int(head[0] & 0x0f)
	if head[1]&0x80 != 0 {
		return false, 0, nil, c.fail(CloseProtocolError, "服务端帧不得带掩码")
	}
	length := int64(head[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, c.abnormal(err)
		}
		length = int64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, c.abnormal(err)
		}
		n := binary.BigEndian.Uint64(ext[:])
		if n > 1<<62 {
			return false, 0, nil, c.fail(CloseMessageTooBig, "帧长度无效")
		}
		length = int64(n)
	}
	if op >= opClose && (!fin || length > maxControlPayload) {
		return false, 0, nil, c.fail(CloseProtocolError, "控制帧无效")
	}
	if already+length > c.maxBytes {
		_ = c.fail(CloseMessageTooBig, "消息过大")
		return false, 0, nil, ErrMessageTooBig
	}
	payload = make([]byte, length)
	if _, err := io.ReadFull(c.br, payload); err != nil {
		return false, 0, nil, c.abnormal(err)
	}
	return fin, op, payload, nil
}

func parseClose(payload []byte) *CloseError {
	if len(payload) < 2 {
		return &CloseError{Code: 1005} // 没有状态码
	}
	return &CloseError{Code: int(binary.BigEndian.Uint16(payload)), Reason: string(payload[2:])}
}

// abnormal 把读写错误换成 CloseAbnormal；连接随之关闭。
func (c *Conn) abnormal(err error) error {
	_ = c.Close()
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return &CloseError{Code: CloseAbnormal, Reason: "连接已断开"}
	}
	return &CloseError{Code: CloseAbnormal, Reason: err.Error()}
}

func (c *Conn) fail(code int, reason string) error {
	_ = c.writeClose(code, reason)
	_ = c.Close()
	return &CloseError{Code: code, Reason: reason}
}

// WriteText 发送一条文本消息。
func (c *Conn) WriteText(s string) error { return c.writeFrame(OpText, []byte(s)) }

// WriteBinary 发送一条二进制消息。
func (c *Conn) WriteBinary(b []byte) error { return c.writeFrame(OpBinary, b) }

func (c *Conn) writeClose(code int, reason string) error {
	if len(reason) > maxControlPayload-2 {
		reason = reason[:maxControlPayload-2]
	}
	payload := make([]byte, 2, 2+len(reason))
	binary.BigEndian.PutUint16(payload, uint16(code))
	payload = append(payload, reason...)
	c.wmu.Lock()
	if c.sentClose {
		c.wmu.Unlock()
		return nil
	}
	c.sentClose = true
	c.wmu.Unlock()
	return c.writeFrameLocked(opClose, payload, true)
}

func (c *Conn) writeFrame(op int, payload []byte) error {
	return c.writeFrameLocked(op, payload, false)
}

func (c *Conn) writeFrameLocked(op int, payload []byte, closing bool) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.sentClose && !closing {
		return net.ErrClosed
	}
	frame := make([]byte, 0, 14+len(payload))
	frame = append(frame, 0x80|byte(op))
	switch n := len(payload); {
	case n < 126:
		frame = append(frame, 0x80|byte(n))
	case n <= 0xffff:
		frame = append(frame, 0x80|126, byte(n>>8), byte(n))
	default:
		frame = append(frame, 0x80|127)
		frame = binary.BigEndian.AppendUint64(frame, uint64(n))
	}
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	frame = append(frame, mask[:]...)
	start := len(frame)
	frame = append(frame, payload...)
	for i := range payload {
		frame[start+i] ^= mask[i%4]
	}
	_ = c.c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := c.c.Write(frame)
	return err
}

// CloseWith 发送关闭帧并关闭连接，用于有序结束。
func (c *Conn) CloseWith(code int, reason string) error {
	_ = c.writeClose(code, reason)
	return c.Close()
}

// Close 关闭底层连接；重复调用无害。正在 Read 的 goroutine 会收到
// Code 为 CloseAbnormal 的 *CloseError。
func (c *Conn) Close() error {
	var err error
	c.closeOnce.Do(func() { err = c.c.Close() })
	return err
}
