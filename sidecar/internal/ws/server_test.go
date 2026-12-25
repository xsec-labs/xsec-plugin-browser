package ws

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// serverFixture 起一个 HTTP 服务，把 /ws 升级成 ServerConn，交给 handle。
func serverFixture(t *testing.T, opts ServerOptions, handle func(*ServerConn)) *httptest.Server {
	t.Helper()
	var wg sync.WaitGroup
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := Accept(w, r, opts)
		if err != nil {
			var nu *ErrNotUpgrade
			if errors.As(err, &nu) {
				http.Error(w, nu.Why, nu.Status)
			}
			return
		}
		wg.Add(1)
		defer wg.Done()
		handle(c)
	}))
	t.Cleanup(func() { srv.Close(); wg.Wait() })
	return srv
}

func dialServer(t *testing.T, srv *httptest.Server) *Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, "ws://"+strings.TrimPrefix(srv.URL, "http://")+"/ws", Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func echoServer(t *testing.T, opts ServerOptions) *httptest.Server {
	return serverFixture(t, opts, func(c *ServerConn) {
		defer c.Close()
		for {
			op, data, err := c.Read()
			if err != nil {
				return
			}
			if op == OpText {
				err = c.WriteText(string(data))
			} else {
				err = c.WriteBinary(data)
			}
			if err != nil {
				return
			}
		}
	})
}

func TestServerEchoesMessagesOfEverySizeClass(t *testing.T) {
	c := dialServer(t, echoServer(t, ServerOptions{MaxMessageBytes: 1 << 20}))
	for _, n := range []int{0, 1, 125, 126, 65535, 65536, 300_000} {
		payload := make([]byte, n)
		_, _ = rand.Read(payload)
		if err := c.WriteBinary(payload); err != nil {
			t.Fatal(err)
		}
		op, got, err := c.Read()
		if err != nil || op != OpBinary || string(got) != string(payload) {
			t.Fatalf("n=%d: op=%d len=%d err=%v", n, op, len(got), err)
		}
	}
	if err := c.WriteText("你好"); err != nil {
		t.Fatal(err)
	}
	if op, got, err := c.Read(); err != nil || op != OpText || string(got) != "你好" {
		t.Fatalf("%d %q %v", op, got, err)
	}
}

// raw 是不经客户端实现、自己写帧的对端，用来构造客户端不会发的畸形帧。
type raw struct {
	c  net.Conn
	br *bufio.Reader
}

func dialRaw(t *testing.T, srv *httptest.Server) *raw {
	t.Helper()
	c, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	host := strings.TrimPrefix(srv.URL, "http://")
	_, _ = io.WriteString(c, "GET /ws HTTP/1.1\r\nHost: "+host+"\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: "+key+"\r\n\r\n")
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != 101 {
		t.Fatalf("升级: %v %v", resp, err)
	}
	return &raw{c, br}
}

func (r *raw) send(t *testing.T, first byte, masked bool, payload []byte) {
	t.Helper()
	frame := []byte{first}
	maskBit := byte(0)
	if masked {
		maskBit = 0x80
	}
	switch n := len(payload); {
	case n < 126:
		frame = append(frame, maskBit|byte(n))
	case n <= 0xffff:
		frame = append(frame, maskBit|126, byte(n>>8), byte(n))
	default:
		frame = append(frame, maskBit|127)
		frame = binary.BigEndian.AppendUint64(frame, uint64(n))
	}
	if masked {
		mask := [4]byte{1, 2, 3, 4}
		frame = append(frame, mask[:]...)
		for i, b := range payload {
			frame = append(frame, b^mask[i%4])
		}
	} else {
		frame = append(frame, payload...)
	}
	if _, err := r.c.Write(frame); err != nil {
		t.Fatal(err)
	}
}

// next 读服务端的下一帧（服务端帧不带掩码）。
func (r *raw) next(t *testing.T) (fin bool, op int, payload []byte) {
	t.Helper()
	_ = r.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var head [2]byte
	if _, err := io.ReadFull(r.br, head[:]); err != nil {
		t.Fatalf("读帧头: %v", err)
	}
	if head[1]&0x80 != 0 {
		t.Fatal("服务端帧不能带掩码")
	}
	n := int(head[1] & 0x7f)
	switch n {
	case 126:
		var ext [2]byte
		_, _ = io.ReadFull(r.br, ext[:])
		n = int(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		_, _ = io.ReadFull(r.br, ext[:])
		n = int(binary.BigEndian.Uint64(ext[:]))
	}
	payload = make([]byte, n)
	if _, err := io.ReadFull(r.br, payload); err != nil {
		t.Fatalf("读帧体: %v", err)
	}
	return head[0]&0x80 != 0, int(head[0] & 0x0f), payload
}

func (r *raw) expectClose(t *testing.T, code int) {
	t.Helper()
	_, op, payload := r.next(t)
	if op != opClose || len(payload) < 2 || int(binary.BigEndian.Uint16(payload)) != code {
		t.Fatalf("要关闭帧 %d，得到 op=%d payload=%v", code, op, payload)
	}
}

func TestServerAnswersPingWithPongAndSkipsUnsolicitedPong(t *testing.T) {
	r := dialRaw(t, echoServer(t, ServerOptions{}))
	r.send(t, 0x80|opPing, true, []byte("hi"))
	_, op, payload := r.next(t)
	if op != opPong || string(payload) != "hi" {
		t.Fatalf("op=%d %q", op, payload)
	}
	r.send(t, 0x80|opPong, true, []byte("x")) // 主动的 pong 被忽略
	r.send(t, 0x80|OpText, true, []byte("after"))
	if _, op, payload = r.next(t); op != OpText || string(payload) != "after" {
		t.Fatalf("op=%d %q", op, payload)
	}
}

func TestServerReassemblesFragmentsAroundControlFrames(t *testing.T) {
	r := dialRaw(t, echoServer(t, ServerOptions{}))
	r.send(t, OpBinary, true, []byte("ab"))       // fin=0
	r.send(t, 0x80|opPing, true, nil)             // 控制帧可以插在分片之间
	r.send(t, opContinuation, true, []byte("cd")) // fin=0
	r.send(t, 0x80|opContinuation, true, []byte("ef"))
	if _, op, _ := r.next(t); op != opPong {
		t.Fatalf("op=%d", op)
	}
	if fin, op, payload := r.next(t); !fin || op != OpBinary || string(payload) != "abcdef" {
		t.Fatalf("fin=%v op=%d %q", fin, op, payload)
	}
}

func TestServerRepliesToACloseFrameAndSurfacesItsCode(t *testing.T) {
	got := make(chan error, 1)
	srv := serverFixture(t, ServerOptions{}, func(c *ServerConn) {
		_, _, err := c.Read()
		got <- err
	})
	r := dialRaw(t, srv)
	r.send(t, 0x80|opClose, true, append([]byte{0x0f, 0xa0}, "bye"...)) // 4000
	r.expectClose(t, 4000)
	var ce *CloseError
	if err := <-got; !errors.As(err, &ce) || ce.Code != 4000 || ce.Reason != "bye" {
		t.Fatalf("err=%v", err)
	}
}

func TestServerCloseFrameWithoutStatusIsAnsweredNormally(t *testing.T) {
	got := make(chan error, 1)
	srv := serverFixture(t, ServerOptions{}, func(c *ServerConn) {
		_, _, err := c.Read()
		got <- err
	})
	r := dialRaw(t, srv)
	r.send(t, 0x80|opClose, true, nil)
	r.expectClose(t, CloseNormal)
	var ce *CloseError
	if err := <-got; !errors.As(err, &ce) || ce.Code != CloseNoStatus {
		t.Fatalf("err=%v", err)
	}
}

func TestServerProtocolViolationsCloseWithTheRightCode(t *testing.T) {
	cases := []struct {
		name  string
		send  func(t *testing.T, r *raw)
		code  int
		match int // 服务端 Read 返回的关闭码
	}{
		{"没有掩码", func(t *testing.T, r *raw) { r.send(t, 0x80|OpText, false, []byte("x")) }, CloseProtocolError, CloseProtocolError},
		{"保留位", func(t *testing.T, r *raw) { r.send(t, 0xc0|OpText, true, []byte("x")) }, CloseProtocolError, CloseProtocolError},
		{"未知操作码", func(t *testing.T, r *raw) { r.send(t, 0x80|0x3, true, nil) }, CloseProtocolError, CloseProtocolError},
		{"没有起始帧的续帧", func(t *testing.T, r *raw) { r.send(t, 0x80|opContinuation, true, []byte("x")) }, CloseProtocolError, CloseProtocolError},
		{"数据帧打断分片", func(t *testing.T, r *raw) {
			r.send(t, OpText, true, []byte("a"))
			r.send(t, 0x80|OpText, true, []byte("b"))
		}, CloseProtocolError, CloseProtocolError},
		{"分片的控制帧", func(t *testing.T, r *raw) { r.send(t, opPing, true, nil) }, CloseProtocolError, CloseProtocolError},
		{"过长的控制帧", func(t *testing.T, r *raw) { r.send(t, 0x80|opPing, true, make([]byte, 126)) }, CloseProtocolError, CloseProtocolError},
		{"文本不是 UTF-8", func(t *testing.T, r *raw) { r.send(t, 0x80|OpText, true, []byte{0xff, 0xfe}) }, CloseInvalidPayload, CloseInvalidPayload},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := make(chan error, 1)
			srv := serverFixture(t, ServerOptions{}, func(sc *ServerConn) {
				_, _, err := sc.Read()
				got <- err
			})
			r := dialRaw(t, srv)
			c.send(t, r)
			r.expectClose(t, c.code)
			var ce *CloseError
			if err := <-got; !errors.As(err, &ce) || ce.Code != c.match {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

func TestServerRefusesOversizedMessagesWholeOrFragmented(t *testing.T) {
	for name, send := range map[string]func(t *testing.T, r *raw){
		"整条": func(t *testing.T, r *raw) { r.send(t, 0x80|OpBinary, true, make([]byte, 101)) },
		"分片": func(t *testing.T, r *raw) {
			r.send(t, OpBinary, true, make([]byte, 60))
			r.send(t, 0x80|opContinuation, true, make([]byte, 60))
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := make(chan error, 1)
			srv := serverFixture(t, ServerOptions{MaxMessageBytes: 100}, func(sc *ServerConn) {
				_, _, err := sc.Read()
				got <- err
			})
			r := dialRaw(t, srv)
			send(t, r)
			r.expectClose(t, CloseMessageTooBig)
			if err := <-got; !errors.Is(err, ErrMessageTooBig) {
				t.Fatalf("err=%v", err)
			}
		})
	}
	// 刚好等于上限的消息通过。
	srv := echoServer(t, ServerOptions{MaxMessageBytes: 100})
	c := dialServer(t, srv)
	if err := c.WriteBinary(make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	if _, got, err := c.Read(); err != nil || len(got) != 100 {
		t.Fatalf("len=%d err=%v", len(got), err)
	}
}

func TestServerDefaultMessageLimitIs64KiB(t *testing.T) {
	c := dialServer(t, echoServer(t, ServerOptions{}))
	if err := c.WriteBinary(make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	if _, got, err := c.Read(); err != nil || len(got) != 64<<10 {
		t.Fatalf("len=%d err=%v", len(got), err)
	}
	if err := c.WriteBinary(make([]byte, 64<<10+1)); err != nil {
		t.Fatal(err)
	}
	var ce *CloseError
	if _, _, err := c.Read(); !errors.As(err, &ce) || ce.Code != CloseMessageTooBig {
		t.Fatalf("err=%v", err)
	}
}

func TestServerAbruptDisconnectIsAbnormalClosure(t *testing.T) {
	got := make(chan error, 1)
	srv := serverFixture(t, ServerOptions{}, func(c *ServerConn) {
		_, _, err := c.Read()
		got <- err
	})
	r := dialRaw(t, srv)
	_ = r.c.Close()
	var ce *CloseError
	if err := <-got; !errors.As(err, &ce) || ce.Code != CloseAbnormal {
		t.Fatalf("err=%v", err)
	}
}

func TestServerWriteCloseSendsTheCodeThenClosesAndLaterWritesFail(t *testing.T) {
	srv := serverFixture(t, ServerOptions{}, func(c *ServerConn) {
		_ = c.WriteText("first")
		_ = c.WriteClose(4403, "WEB_SESSION_REVOKED")
		if err := c.WriteText("late"); err == nil {
			t.Error("关闭之后的写应当失败")
		}
		_ = c.WriteClose(4500, "second") // 重复关闭无害
	})
	c := dialServer(t, srv)
	if _, got, err := c.Read(); err != nil || string(got) != "first" {
		t.Fatalf("%q %v", got, err)
	}
	var ce *CloseError
	if _, _, err := c.Read(); !errors.As(err, &ce) || ce.Code != 4403 || ce.Reason != "WEB_SESSION_REVOKED" {
		t.Fatalf("err=%v", err)
	}
}

func TestServerTruncatesALongCloseReasonOnACharacterBoundary(t *testing.T) {
	reason := strings.Repeat("证", 60) // 180 字节，超过控制帧 123 字节的原因上限
	srv := serverFixture(t, ServerOptions{}, func(c *ServerConn) { _ = c.WriteClose(4400, reason) })
	c := dialServer(t, srv)
	var ce *CloseError
	if _, _, err := c.Read(); !errors.As(err, &ce) || ce.Code != 4400 {
		t.Fatalf("err=%v", err)
	}
	if len(ce.Reason) > maxControlPayload-2 || !strings.HasPrefix(reason, ce.Reason) || strings.ContainsRune(ce.Reason, '�') {
		t.Fatalf("reason=%q (%d 字节)", ce.Reason, len(ce.Reason))
	}
}

func TestServerConcurrentWritersNeverInterleaveFrames(t *testing.T) {
	const writers, each = 8, 50
	srv := serverFixture(t, ServerOptions{}, func(c *ServerConn) {
		var wg sync.WaitGroup
		for w := 0; w < writers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				msg := strings.Repeat(string(rune('a'+w)), 5000)
				for i := 0; i < each; i++ {
					_ = c.WriteText(msg)
				}
			}()
		}
		wg.Wait()
		_ = c.WriteClose(CloseNormal, "")
	})
	c := dialServer(t, srv)
	for i := 0; i < writers*each; i++ {
		_, data, err := c.Read()
		if err != nil {
			t.Fatalf("第 %d 条: %v", i, err)
		}
		if len(data) != 5000 || strings.Trim(string(data), string(data[:1])) != "" {
			t.Fatalf("第 %d 条被交错: %.20q", i, data)
		}
	}
}

func TestServerWriteTimeoutAbandonsAStuckConnection(t *testing.T) {
	done := make(chan error, 1)
	srv := serverFixture(t, ServerOptions{WriteTimeout: 100 * time.Millisecond}, func(c *ServerConn) {
		big := strings.Repeat("x", 1<<20)
		for {
			if err := c.WriteText(big); err != nil {
				done <- err
				return
			}
		}
	})
	r := dialRaw(t, srv) // 对端什么都不读：内核缓冲填满之后写阻塞，超时
	_ = r
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("要写入失败")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("写超时没有生效")
	}
}

func TestValidateUpgradeRejectsEveryMalformedRequest(t *testing.T) {
	good := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/ws", nil)
		r.Header.Set("Connection", "keep-alive, Upgrade")
		r.Header.Set("Upgrade", "WebSocket")
		r.Header.Set("Sec-WebSocket-Version", "13")
		r.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef")))
		return r
	}
	if err := ValidateUpgrade(good()); err != nil {
		t.Fatalf("合法请求: %v", err)
	}
	for name, c := range map[string]struct {
		mutate func(*http.Request)
		status int
	}{
		"POST":          {func(r *http.Request) { r.Method = http.MethodPost }, http.StatusMethodNotAllowed},
		"没有 Connection": {func(r *http.Request) { r.Header.Del("Connection") }, http.StatusBadRequest},
		"没有 Upgrade":    {func(r *http.Request) { r.Header.Del("Upgrade") }, http.StatusBadRequest},
		"Upgrade 不对":    {func(r *http.Request) { r.Header.Set("Upgrade", "h2c") }, http.StatusBadRequest},
		"版本不对":          {func(r *http.Request) { r.Header.Set("Sec-WebSocket-Version", "8") }, http.StatusBadRequest},
		"没有 key":        {func(r *http.Request) { r.Header.Del("Sec-WebSocket-Key") }, http.StatusBadRequest},
		"key 不是 base64": {func(r *http.Request) { r.Header.Set("Sec-WebSocket-Key", "***") }, http.StatusBadRequest},
		"key 长度不对": {func(r *http.Request) {
			r.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString([]byte("short")))
		}, http.StatusBadRequest},
	} {
		r := good()
		c.mutate(r)
		var nu *ErrNotUpgrade
		if err := ValidateUpgrade(r); !errors.As(err, &nu) || nu.Status != c.status {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAcceptRefusesAnUnsupportedResponseWriterWithoutWritingAnything(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/ws", nil)
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", "websocket")
	r.Header.Set("Sec-WebSocket-Version", "13")
	r.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef")))
	w := httptest.NewRecorder() // 不支持 Hijack
	if _, err := Accept(w, r, ServerOptions{}); err == nil {
		t.Fatal("不支持 Hijack 的响应应当报错")
	}
	if w.Body.Len() != 0 || w.Code != 200 {
		t.Fatalf("不应写任何响应: %d %q", w.Code, w.Body.String())
	}
	// 形状不对的请求：ErrNotUpgrade，同样什么都没写。
	r.Header.Del("Upgrade")
	var nu *ErrNotUpgrade
	if _, err := Accept(w, r, ServerOptions{}); !errors.As(err, &nu) {
		t.Fatalf("err=%v", err)
	}
}
