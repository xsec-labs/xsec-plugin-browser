package ws

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// peer 是测试里的服务端一侧：只会按 RFC 6455 读客户端帧、写服务端帧。
type peer struct {
	c  net.Conn
	br *bufio.Reader
}

type frame struct {
	fin     bool
	op      int
	masked  bool
	payload []byte
}

func (p *peer) read(t *testing.T) frame {
	t.Helper()
	_ = p.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var head [2]byte
	if _, err := io.ReadFull(p.br, head[:]); err != nil {
		t.Fatalf("读客户端帧头: %v", err)
	}
	f := frame{fin: head[0]&0x80 != 0, op: int(head[0] & 0x0f), masked: head[1]&0x80 != 0}
	n := int64(head[1] & 0x7f)
	switch n {
	case 126:
		var ext [2]byte
		_, _ = io.ReadFull(p.br, ext[:])
		n = int64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		_, _ = io.ReadFull(p.br, ext[:])
		n = int64(binary.BigEndian.Uint64(ext[:]))
	}
	var mask [4]byte
	if f.masked {
		_, _ = io.ReadFull(p.br, mask[:])
	}
	f.payload = make([]byte, n)
	if _, err := io.ReadFull(p.br, f.payload); err != nil {
		t.Fatalf("读客户端帧体: %v", err)
	}
	if f.masked {
		for i := range f.payload {
			f.payload[i] ^= mask[i%4]
		}
	}
	return f
}

// write 写一个服务端帧；rsv 与 masked 用来造违规帧。
func (p *peer) write(fin bool, op int, payload []byte, rsv byte, masked bool) {
	b := byte(op) | rsv
	if fin {
		b |= 0x80
	}
	out := []byte{b}
	m := byte(0)
	if masked {
		m = 0x80
	}
	switch n := len(payload); {
	case n < 126:
		out = append(out, m|byte(n))
	case n <= 0xffff:
		out = append(out, m|126, byte(n>>8), byte(n))
	default:
		out = append(out, m|127)
		out = binary.BigEndian.AppendUint64(out, uint64(n))
	}
	if masked {
		out = append(out, 1, 2, 3, 4)
	}
	out = append(out, payload...)
	_, _ = p.c.Write(out)
}

func (p *peer) send(op int, payload []byte) { p.write(true, op, payload, 0, false) }

func (p *peer) closeFrame(code int, reason string) {
	b := binary.BigEndian.AppendUint16(nil, uint16(code))
	p.send(opClose, append(b, reason...))
}

type server struct {
	URL     string
	headers chan http.Header
	peers   chan *peer
	srv     *httptest.Server
}

// newServer 升级每个请求并把连接交给测试；mutate 可以改升级响应。
func newServer(t *testing.T, mutate func(h http.Header, status *int)) *server {
	t.Helper()
	s := &server{headers: make(chan http.Header, 4), peers: make(chan *peer, 4)}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.headers <- r.Header.Clone()
		key := r.Header.Get("Sec-WebSocket-Key")
		sum := sha1.Sum([]byte(key + acceptGUID))
		status := http.StatusSwitchingProtocols
		h := http.Header{}
		h.Set("Upgrade", "websocket")
		h.Set("Connection", "Upgrade")
		h.Set("Sec-WebSocket-Accept", base64.StdEncoding.EncodeToString(sum[:]))
		if mutate != nil {
			mutate(h, &status)
		}
		if status != http.StatusSwitchingProtocols {
			for k, v := range h {
				w.Header()[k] = v
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":{"code":"WEB_PAIRING_REQUIRED"}}`)
			return
		}
		hj := w.(http.Hijacker)
		c, rw, err := hj.Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		var buf bytes.Buffer
		buf.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
		for k, v := range h {
			for _, vv := range v {
				buf.WriteString(k + ": " + vv + "\r\n")
			}
		}
		buf.WriteString("\r\n")
		_, _ = c.Write(buf.Bytes())
		s.peers <- &peer{c: c, br: rw.Reader}
	}))
	t.Cleanup(s.srv.Close)
	s.URL = "ws" + strings.TrimPrefix(s.srv.URL, "http")
	return s
}

func dial(t *testing.T, s *server, opts Options) (*Conn, *peer) {
	t.Helper()
	conn, err := Dial(context.Background(), s.URL+"/x?a=1", opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	p := <-s.peers
	t.Cleanup(func() { _ = p.c.Close() })
	return conn, p
}

func TestHandshakeSendsTheRequiredHeadersAndCallerHeaders(t *testing.T) {
	s := newServer(t, nil)
	header := http.Header{}
	header.Set("Cookie", "k=v")
	header.Set("Origin", "http://127.0.0.1:1")
	dial(t, s, Options{Header: header})
	got := <-s.headers
	for name, want := range map[string]string{
		"Upgrade": "websocket", "Connection": "Upgrade", "Sec-Websocket-Version": "13",
		"Cookie": "k=v", "Origin": "http://127.0.0.1:1",
	} {
		if got.Get(name) != want {
			t.Errorf("%s = %q, 想要 %q", name, got.Get(name), want)
		}
	}
	if k, err := base64.StdEncoding.DecodeString(got.Get("Sec-WebSocket-Key")); err != nil || len(k) != 16 {
		t.Errorf("Sec-WebSocket-Key 无效: %q", got.Get("Sec-WebSocket-Key"))
	}
}

func TestHandshakeRefusalCarriesStatusAndBody(t *testing.T) {
	s := newServer(t, func(_ http.Header, status *int) { *status = http.StatusUnauthorized })
	_, err := Dial(context.Background(), s.URL, Options{})
	var he *HandshakeError
	if !errors.As(err, &he) || he.Status != 401 || !strings.Contains(string(he.Body), "WEB_PAIRING_REQUIRED") {
		t.Fatalf("err = %v", err)
	}
}

func TestHandshakeRejectsABadAcceptKeyAndUnrequestedExtensions(t *testing.T) {
	for name, mutate := range map[string]func(http.Header, *int){
		"accept":    func(h http.Header, _ *int) { h.Set("Sec-WebSocket-Accept", "AAAA") },
		"extension": func(h http.Header, _ *int) { h.Set("Sec-WebSocket-Extensions", "permessage-deflate") },
		"upgrade":   func(h http.Header, _ *int) { h.Set("Upgrade", "h2c") },
		"protocol":  func(h http.Header, _ *int) { h.Set("Sec-WebSocket-Protocol", "chat") },
	} {
		t.Run(name, func(t *testing.T) {
			s := newServer(t, mutate)
			if _, err := Dial(context.Background(), s.URL, Options{}); err == nil {
				t.Fatal("握手应失败")
			}
		})
	}
}

func TestDialRejectsOtherSchemesAndHonoursContext(t *testing.T) {
	if _, err := Dial(context.Background(), "wss://127.0.0.1:1/", Options{}); err == nil {
		t.Error("wss 应被拒绝")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { // 接受连接但永不应答
		c, err := ln.Accept()
		if err == nil {
			defer c.Close()
			time.Sleep(3 * time.Second)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = Dial(ctx, "ws://"+ln.Addr().String(), Options{})
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("握手应随 ctx 结束: err=%v after %v", err, time.Since(start))
	}
}

func TestMessagesOfEverySizeClassRoundTripMaskedAndIntact(t *testing.T) {
	s := newServer(t, nil)
	conn, p := dial(t, s, Options{})
	for _, size := range []int{0, 1, 125, 126, 65535, 65536, 300000} {
		payload := bytes.Repeat([]byte{0xA5}, size)
		p.send(OpBinary, payload)
		op, data, err := conn.Read()
		if err != nil || op != OpBinary || !bytes.Equal(data, payload) {
			t.Fatalf("size %d: op=%d len=%d err=%v", size, op, len(data), err)
		}
		if err := conn.WriteBinary(payload); err != nil {
			t.Fatal(err)
		}
		f := p.read(t)
		if !f.masked || !f.fin || f.op != OpBinary || !bytes.Equal(f.payload, payload) {
			t.Fatalf("size %d: 客户端帧 masked=%v fin=%v op=%d", size, f.masked, f.fin, f.op)
		}
	}
	p.send(OpText, []byte("你好"))
	if op, data, err := conn.Read(); err != nil || op != OpText || string(data) != "你好" {
		t.Fatalf("text: %d %q %v", op, data, err)
	}
}

func TestClientMasksWithAFreshKeyEachFrame(t *testing.T) {
	s := newServer(t, nil)
	conn, p := dial(t, s, Options{})
	seen := map[string]bool{}
	for range 8 {
		if err := conn.WriteText("same"); err != nil {
			t.Fatal(err)
		}
		// 直接读原始字节取掩码键。
		_ = p.c.SetReadDeadline(time.Now().Add(5 * time.Second))
		raw := make([]byte, 2+4+4)
		if _, err := io.ReadFull(p.br, raw); err != nil {
			t.Fatal(err)
		}
		seen[string(raw[2:6])] = true
	}
	if len(seen) < 4 {
		t.Fatalf("掩码键重复过多: %d 个不同", len(seen))
	}
}

func TestFragmentedMessagesAreReassembledAroundControlFrames(t *testing.T) {
	s := newServer(t, nil)
	conn, p := dial(t, s, Options{})
	p.write(false, OpText, []byte("he"), 0, false)
	p.send(opPing, []byte("p"))
	p.write(false, opContinuation, []byte("l"), 0, false)
	p.write(true, opContinuation, []byte("lo"), 0, false)
	op, data, err := conn.Read()
	if err != nil || op != OpText || string(data) != "hello" {
		t.Fatalf("%d %q %v", op, data, err)
	}
	if f := p.read(t); f.op != opPong || string(f.payload) != "p" {
		t.Fatalf("应收到 pong p: %+v", f)
	}
}

func TestPeerCloseFrameSurfacesCodeAndReasonAndIsAnswered(t *testing.T) {
	s := newServer(t, nil)
	conn, p := dial(t, s, Options{})
	p.closeFrame(4400, "STREAM_CURSOR_INVALID")
	_, _, err := conn.Read()
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != 4400 || ce.Reason != "STREAM_CURSOR_INVALID" {
		t.Fatalf("err = %v", err)
	}
	if f := p.read(t); f.op != opClose || binary.BigEndian.Uint16(f.payload) != 4400 {
		t.Fatalf("客户端应回关闭帧: %+v", f)
	}
	// 之后写入失败，不 panic。
	if err := conn.WriteText("x"); err == nil {
		t.Error("关闭后写入应失败")
	}
}

func TestACloseFrameWithoutStatusIs1005(t *testing.T) {
	s := newServer(t, nil)
	conn, p := dial(t, s, Options{})
	p.send(opClose, nil)
	var ce *CloseError
	if _, _, err := conn.Read(); !errors.As(err, &ce) || ce.Code != 1005 {
		t.Fatalf("err = %v", err)
	}
	// 1005 不能出现在帧里：回关闭帧用 1000。
	if f := p.read(t); f.op != opClose || binary.BigEndian.Uint16(f.payload) != CloseNormal {
		t.Fatalf("应以 1000 回应无状态码的关闭帧: %+v", f)
	}
}

func TestAConnectionThatDropsIsAbnormalClosure(t *testing.T) {
	s := newServer(t, nil)
	conn, p := dial(t, s, Options{})
	_ = p.c.Close()
	var ce *CloseError
	if _, _, err := conn.Read(); !errors.As(err, &ce) || ce.Code != CloseAbnormal {
		t.Fatalf("err = %v", err)
	}
}

func TestLocalCloseUnblocksARead(t *testing.T) {
	s := newServer(t, nil)
	conn, _ := dial(t, s, Options{})
	done := make(chan error, 1)
	go func() { _, _, err := conn.Read(); done <- err }()
	time.Sleep(50 * time.Millisecond)
	_ = conn.Close()
	select {
	case err := <-done:
		var ce *CloseError
		if !errors.As(err, &ce) || ce.Code != CloseAbnormal {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close 没有唤醒 Read")
	}
}

func TestProtocolViolationsCloseTheConnectionWithTheRightCode(t *testing.T) {
	cases := map[string]struct {
		send func(p *peer)
		code int
	}{
		"rsv bit":          {func(p *peer) { p.write(true, OpText, []byte("x"), 0x40, false) }, CloseProtocolError},
		"masked from peer": {func(p *peer) { p.write(true, OpText, []byte("x"), 0, true) }, CloseProtocolError},
		"fragmented ping":  {func(p *peer) { p.write(false, opPing, nil, 0, false) }, CloseProtocolError},
		"long control":     {func(p *peer) { p.send(opPing, make([]byte, 126)) }, CloseProtocolError},
		"orphan continue":  {func(p *peer) { p.send(opContinuation, []byte("x")) }, CloseProtocolError},
		"interleaved data": {func(p *peer) { p.write(false, OpText, []byte("a"), 0, false); p.send(OpText, []byte("b")) }, CloseProtocolError},
		"unknown opcode":   {func(p *peer) { p.send(3, nil) }, CloseProtocolError},
		"invalid utf-8":    {func(p *peer) { p.send(OpText, []byte{0xff, 0xfe}) }, CloseInvalidPayload},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := newServer(t, nil)
			conn, p := dial(t, s, Options{})
			tc.send(p)
			var ce *CloseError
			if _, _, err := conn.Read(); !errors.As(err, &ce) || ce.Code != tc.code {
				t.Fatalf("err = %v, 想要关闭码 %d", err, tc.code)
			}
			if f := p.read(t); f.op != opClose || int(binary.BigEndian.Uint16(f.payload)) != tc.code {
				t.Fatalf("对端应收到关闭码 %d: %+v", tc.code, f)
			}
		})
	}
}

func TestOversizedMessagesAreRefusedWholeOrFragmented(t *testing.T) {
	s := newServer(t, nil)
	conn, p := dial(t, s, Options{MaxMessageBytes: 100})
	p.send(OpBinary, make([]byte, 101))
	if _, _, err := conn.Read(); !errors.Is(err, ErrMessageTooBig) {
		t.Fatalf("err = %v", err)
	}
	s2 := newServer(t, nil)
	conn, p = dial(t, s2, Options{MaxMessageBytes: 100})
	p.write(false, OpBinary, make([]byte, 60), 0, false)
	p.write(true, opContinuation, make([]byte, 60), 0, false)
	if _, _, err := conn.Read(); !errors.Is(err, ErrMessageTooBig) {
		t.Fatalf("分片累计超限: err = %v", err)
	}
}

func TestConcurrentWritersNeverInterleaveFrames(t *testing.T) {
	s := newServer(t, nil)
	conn, p := dial(t, s, Options{})
	const writers, each = 8, 25
	done := make(chan struct{})
	for w := range writers {
		go func() {
			defer func() { done <- struct{}{} }()
			msg := strings.Repeat(string(rune('a'+w)), 300)
			for range each {
				if err := conn.WriteText(msg); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	for range writers * each {
		f := p.read(t)
		if f.op != OpText || len(f.payload) != 300 || len(bytes.Trim(f.payload, string(f.payload[:1]))) != 0 {
			t.Fatalf("帧被交错: op=%d len=%d", f.op, len(f.payload))
		}
	}
	for range writers {
		<-done
	}
}

func TestCloseWithSendsTheCodeAndClosesOnce(t *testing.T) {
	s := newServer(t, nil)
	conn, p := dial(t, s, Options{})
	if err := conn.CloseWith(CloseNormal, "bye"); err != nil {
		t.Fatal(err)
	}
	f := p.read(t)
	if f.op != opClose || binary.BigEndian.Uint16(f.payload) != CloseNormal || string(f.payload[2:]) != "bye" {
		t.Fatalf("%+v", f)
	}
	if err := conn.Close(); err != nil {
		t.Errorf("重复 Close 应无害: %v", err)
	}
}
