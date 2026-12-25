package ws

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"
)

// 服务端：Web 主机（internal/infra/web）用它把事件和数据流的请求升级成 WebSocket。
// 与客户端一样只做 RFC 6455 的必需部分：不协商子协议与压缩扩展；客户端帧必须带掩码，
// 服务端帧不带掩码、不分片。

// 服务端的默认限制。
const (
	defaultServerMessageLimit = 64 << 10
	defaultServerWriteTimeout = 10 * time.Second
)

// ErrNotUpgrade 说明请求不是合法的 WebSocket 升级请求。Status 是该回的 HTTP 状态码。
type ErrNotUpgrade struct {
	Status int
	Why    string
}

func (e *ErrNotUpgrade) Error() string { return "ws: 不是合法的升级请求: " + e.Why }

// ValidateUpgrade 检查 r 是不是合法的升级请求（GET、Upgrade/Connection 头、版本 13、16 字节的 key），
// 不写响应。Web 主机先检查它，再做认证，再 Accept：形状不对的请求在认证之前就被拒绝，同 Rust 的提取器顺序。
func ValidateUpgrade(r *http.Request) error {
	switch {
	case r.Method != http.MethodGet:
		return &ErrNotUpgrade{http.StatusMethodNotAllowed, "方法必须是 GET"}
	case !headerHasToken(r.Header, "Connection", "upgrade"):
		return &ErrNotUpgrade{http.StatusBadRequest, "Connection 头没有 upgrade"}
	case !headerHasToken(r.Header, "Upgrade", "websocket"):
		return &ErrNotUpgrade{http.StatusBadRequest, "Upgrade 头不是 websocket"}
	case r.Header.Get("Sec-WebSocket-Version") != "13":
		return &ErrNotUpgrade{http.StatusBadRequest, "Sec-WebSocket-Version 必须是 13"}
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if raw, err := base64.StdEncoding.DecodeString(key); err != nil || len(raw) != 16 {
		return &ErrNotUpgrade{http.StatusBadRequest, "Sec-WebSocket-Key 无效"}
	}
	return nil
}

// ServerOptions 调整 Accept。
type ServerOptions struct {
	// MaxMessageBytes 限制客户端一条消息（含分片）的大小，默认 64 KiB。超过时连接以 1009 关闭，Read 返回 ErrMessageTooBig。
	MaxMessageBytes int64
	// WriteTimeout 是单次写的上限，默认 10 秒。写超时的连接已经不可用，调用方应当放弃它。
	WriteTimeout time.Duration
}

// ServerConn 是已升级的服务端连接。一个 goroutine 读，任意 goroutine 写。
type ServerConn struct {
	c        net.Conn
	br       *bufio.Reader
	maxBytes int64
	timeout  time.Duration

	wmu       sync.Mutex // 串行化写
	sentClose bool

	closeOnce sync.Once
}

// Accept 升级 r。r 要先通过 ValidateUpgrade；不合格时返回 *ErrNotUpgrade，且没有写响应。
// 返回成功之后，w 不能再用。
func Accept(w http.ResponseWriter, r *http.Request, opts ServerOptions) (*ServerConn, error) {
	if err := ValidateUpgrade(r); err != nil {
		return nil, err
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("ws: 响应不支持 Hijack")
	}
	raw, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + acceptGUID))
	_ = raw.SetWriteDeadline(time.Now().Add(defaultServerWriteTimeout))
	_, err = io.WriteString(raw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+
		base64.StdEncoding.EncodeToString(sum[:])+"\r\n\r\n")
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	// Hijack 之前 http.Server 可能给连接设过读写期限；升级之后期限由这里按操作设置。
	_ = raw.SetDeadline(time.Time{})
	c := &ServerConn{c: raw, br: rw.Reader, maxBytes: opts.MaxMessageBytes, timeout: opts.WriteTimeout}
	if c.maxBytes <= 0 {
		c.maxBytes = defaultServerMessageLimit
	}
	if c.timeout <= 0 {
		c.timeout = defaultServerWriteTimeout
	}
	return c, nil
}

// Read 返回客户端的下一条数据消息。ping 自动回 pong；客户端的关闭帧以 *CloseError 返回（并回一个关闭帧）；
// 连接直接断开以 Code 为 CloseAbnormal 的 *CloseError 返回；协议错误关闭连接并返回 *CloseError（1002、1007）。
func (c *ServerConn) Read() (op int, data []byte, err error) {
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

func (c *ServerConn) readFrame(already int64) (fin bool, op int, payload []byte, err error) {
	var head [2]byte
	if _, err := io.ReadFull(c.br, head[:]); err != nil {
		return false, 0, nil, c.abnormal(err)
	}
	fin = head[0]&0x80 != 0
	if head[0]&0x70 != 0 {
		return false, 0, nil, c.fail(CloseProtocolError, "保留位非零")
	}
	op = int(head[0] & 0x0f)
	if head[1]&0x80 == 0 {
		return false, 0, nil, c.fail(CloseProtocolError, "客户端帧必须带掩码")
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
	var mask [4]byte
	if _, err := io.ReadFull(c.br, mask[:]); err != nil {
		return false, 0, nil, c.abnormal(err)
	}
	payload = make([]byte, length)
	if _, err := io.ReadFull(c.br, payload); err != nil {
		return false, 0, nil, c.abnormal(err)
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return fin, op, payload, nil
}

// abnormal 把读写错误换成 CloseAbnormal；连接随之关闭。
func (c *ServerConn) abnormal(err error) error {
	_ = c.Close()
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return &CloseError{Code: CloseAbnormal, Reason: "连接已断开"}
	}
	return &CloseError{Code: CloseAbnormal, Reason: err.Error()}
}

func (c *ServerConn) fail(code int, reason string) error {
	_ = c.writeClose(code, reason)
	_ = c.Close()
	return &CloseError{Code: code, Reason: reason}
}

// WriteText 发送一条文本消息。
func (c *ServerConn) WriteText(s string) error { return c.writeFrame(OpText, []byte(s)) }

// WriteBinary 发送一条二进制消息。
func (c *ServerConn) WriteBinary(b []byte) error { return c.writeFrame(OpBinary, b) }

// WriteClose 发送关闭帧（reason 超过控制帧上限的部分被截断）并关闭连接。
// 流在应用层结束时的有序收尾：客户端读到关闭帧，得到 code 与 reason。
func (c *ServerConn) WriteClose(code int, reason string) error {
	err := c.writeClose(code, reason)
	_ = c.Close()
	return err
}

func (c *ServerConn) writeClose(code int, reason string) error {
	if len(reason) > maxControlPayload-2 {
		reason = reason[:maxControlPayload-2]
		// 不要把多字节字符截成半个：客户端把 reason 当文本显示。
		for len(reason) > 0 && !utf8.ValidString(reason) {
			reason = reason[:len(reason)-1]
		}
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

func (c *ServerConn) writeFrame(op int, payload []byte) error {
	return c.writeFrameLocked(op, payload, false)
}

func (c *ServerConn) writeFrameLocked(op int, payload []byte, closing bool) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.sentClose && !closing {
		return net.ErrClosed
	}
	frame := make([]byte, 0, 10+len(payload))
	frame = append(frame, 0x80|byte(op))
	switch n := len(payload); {
	case n < 126:
		frame = append(frame, byte(n))
	case n <= 0xffff:
		frame = append(frame, 126, byte(n>>8), byte(n))
	default:
		frame = append(frame, 127)
		frame = binary.BigEndian.AppendUint64(frame, uint64(n))
	}
	frame = append(frame, payload...)
	_ = c.c.SetWriteDeadline(time.Now().Add(c.timeout))
	_, err := c.c.Write(frame)
	if err != nil {
		// 写失败或超时之后帧可能只写了一半，这个连接不能再用。
		_ = c.Close()
		return fmt.Errorf("ws: 写入失败: %w", err)
	}
	return nil
}

// Close 关闭底层连接，不发关闭帧；重复调用无害。正在 Read 的 goroutine 会收到 CloseAbnormal 的 *CloseError。
func (c *ServerConn) Close() error {
	var err error
	c.closeOnce.Do(func() { err = c.c.Close() })
	return err
}
