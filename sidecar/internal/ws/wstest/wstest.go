// Package wstest 是 ws 客户端的测试用服务端：把 HTTP 请求升级成 WebSocket，
// 收客户端的掩码帧，发服务端的无掩码帧。只给测试用，不进发布构建。
package wstest

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"unicode/utf8"
)

const guid = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// 操作码，与 ws 包一致。
const (
	OpText   = 1
	OpBinary = 2
	opClose  = 8
	opPing   = 9
	opPong   = 10
)

// CloseError 是客户端发来的关闭帧，或连接断开（Code 1006）。
type CloseError struct {
	Code   int
	Reason string
}

func (e *CloseError) Error() string { return "wstest: 客户端关闭" }

// Conn 是服务端一侧的连接。
type Conn struct {
	c    net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
	once sync.Once
}

// Accept 升级 r。握手失败时已经写了 400 并返回错误。
func Accept(w http.ResponseWriter, r *http.Request) (*Conn, error) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if r.Header.Get("Upgrade") != "websocket" || key == "" || r.Header.Get("Sec-WebSocket-Version") != "13" {
		http.Error(w, "bad upgrade", http.StatusBadRequest)
		return nil, errors.New("wstest: 不是 WebSocket 升级请求")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "no hijack", http.StatusInternalServerError)
		return nil, errors.New("wstest: 响应不支持 Hijack")
	}
	c, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	sum := sha1.Sum([]byte(key + guid))
	_, err = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+
		base64.StdEncoding.EncodeToString(sum[:])+"\r\n\r\n")
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return &Conn{c: c, br: rw.Reader}, nil
}

// Read 返回下一条数据消息；ping 自动回 pong。
func (c *Conn) Read() (op int, data []byte, err error) {
	var msg []byte
	msgOp := -1
	for {
		var head [2]byte
		if _, err := io.ReadFull(c.br, head[:]); err != nil {
			return 0, nil, &CloseError{Code: 1006}
		}
		fin, frameOp := head[0]&0x80 != 0, int(head[0]&0x0f)
		n := int64(head[1] & 0x7f)
		switch n {
		case 126:
			var e [2]byte
			if _, err := io.ReadFull(c.br, e[:]); err != nil {
				return 0, nil, &CloseError{Code: 1006}
			}
			n = int64(binary.BigEndian.Uint16(e[:]))
		case 127:
			var e [8]byte
			if _, err := io.ReadFull(c.br, e[:]); err != nil {
				return 0, nil, &CloseError{Code: 1006}
			}
			n = int64(binary.BigEndian.Uint64(e[:]))
		}
		if head[1]&0x80 == 0 {
			return 0, nil, errors.New("wstest: 客户端帧没有掩码")
		}
		var mask [4]byte
		if _, err := io.ReadFull(c.br, mask[:]); err != nil {
			return 0, nil, &CloseError{Code: 1006}
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(c.br, payload); err != nil {
			return 0, nil, &CloseError{Code: 1006}
		}
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
		switch frameOp {
		case opPing:
			_ = c.write(opPong, payload)
			continue
		case opPong:
			continue
		case opClose:
			ce := &CloseError{Code: 1005}
			if len(payload) >= 2 {
				ce = &CloseError{Code: int(binary.BigEndian.Uint16(payload)), Reason: string(payload[2:])}
			}
			return 0, nil, ce
		case OpText, OpBinary:
			msgOp = frameOp
		}
		msg = append(msg, payload...)
		if fin {
			if msgOp == OpText && !utf8.Valid(msg) {
				return 0, nil, errors.New("wstest: 文本不是 UTF-8")
			}
			return msgOp, msg, nil
		}
	}
}

func (c *Conn) write(op int, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	frame := []byte{0x80 | byte(op)}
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
	_, err := c.c.Write(frame)
	return err
}

// WriteText 发一条文本消息。
func (c *Conn) WriteText(s string) error { return c.write(OpText, []byte(s)) }

// WriteBinary 发一条二进制消息。
func (c *Conn) WriteBinary(b []byte) error { return c.write(OpBinary, b) }

// WriteFragmented 把一条消息拆成 parts 个分片发送（首片带操作码，其余为延续帧，末片 FIN）。
func (c *Conn) WriteFragmented(op int, parts ...[]byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	for i, part := range parts {
		b0 := byte(0)
		if i == 0 {
			b0 = byte(op)
		}
		if i == len(parts)-1 {
			b0 |= 0x80
		}
		frame := []byte{b0}
		switch n := len(part); {
		case n < 126:
			frame = append(frame, byte(n))
		case n <= 0xffff:
			frame = append(frame, 126, byte(n>>8), byte(n))
		default:
			frame = append(frame, 127)
			frame = binary.BigEndian.AppendUint64(frame, uint64(n))
		}
		frame = append(frame, part...)
		if _, err := c.c.Write(frame); err != nil {
			return err
		}
	}
	return nil
}

// WriteClose 发关闭帧并关闭连接。
func (c *Conn) WriteClose(code int, reason string) error {
	payload := binary.BigEndian.AppendUint16(nil, uint16(code))
	err := c.write(opClose, append(payload, reason...))
	_ = c.Close()
	return err
}

// Close 直接断开 TCP，不发关闭帧（模拟宿主崩溃或丢弃连接）。
func (c *Conn) Close() error {
	var err error
	c.once.Do(func() { err = c.c.Close() })
	return err
}
