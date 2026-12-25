package browser

import (
	"context"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"
)

func serveOnce(t *testing.T, handle func(c net.Conn)) uint16 {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		c, err := l.Accept()
		_ = l.Close()
		if err != nil {
			return
		}
		defer c.Close()
		handle(c)
	}()
	t.Cleanup(wg.Wait)
	return uint16(l.Addr().(*net.TCPAddr).Port)
}

func readRequest(c net.Conn) {
	buf := make([]byte, 1024)
	_, _ = c.Read(buf)
}

// 对应 cdp.rs 的 discover_ws_url_returns_error_for_closed_port。
func TestDiscoverWSURLReturnsErrorForClosedPort(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	port := uint16(l.Addr().(*net.TCPAddr).Port)
	_ = l.Close()
	if _, err := DiscoverWSURL(context.Background(), port); err == nil {
		t.Fatal("a closed port gave a URL")
	}
}

// 对应 cdp_target_deserializes_stable_page_fields。
func TestCdpTargetDeserializesStablePageFields(t *testing.T) {
	var tg CdpTarget
	err := tg.UnmarshalJSON([]byte(`{"id":"page-1","type":"page","title":"Example","url":"https://example.test/","webSocketDebuggerUrl":"ws://127.0.0.1/devtools/page/page-1","openerId":"page-0"}`))
	if err != nil {
		t.Fatal(err)
	}
	if tg.ID != "page-1" || tg.OpenerID == nil || *tg.OpenerID != "page-0" || tg.Title != "Example" {
		t.Fatalf("target = %+v", tg)
	}
	for _, bad := range []string{`{"type":"page"}`, `{"id":"x"}`, `{"id":"x","type":"page","title":null}`, `{"id":1,"type":"page"}`, `[]`} {
		if (&CdpTarget{}).UnmarshalJSON([]byte(bad)) == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	var null CdpTarget
	if err := null.UnmarshalJSON([]byte(`{"id":"x","type":"page","webSocketDebuggerUrl":null,"openerId":null}`)); err != nil || null.WebSocketDebuggerURL != nil || null.OpenerID != nil {
		t.Fatalf("%+v %v", null, err)
	}
}

// 对应 page_listing_remains_available_when_browser_websocket_is_unavailable：
// 同一个监听器只接受一次连接，所以 /json/version 取不到，页面清单仍然可用。
func TestPageListingRemainsAvailableWhenBrowserWebsocketIsUnavailable(t *testing.T) {
	port := serveOnce(t, func(c net.Conn) {
		readRequest(c)
		body := `[{"id":"page-1","type":"page","title":"Example","url":"https://example.test/","webSocketDebuggerUrl":"ws://127.0.0.1/page-1","openerId":"page-0"},{"id":"sw","type":"service_worker"}]`
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: "+itoa(len(body))+"\r\nConnection: close\r\n\r\n"+body)
	})
	pages, err := ListPageTargets(context.Background(), port)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 1 || pages[0].ID != "page-1" || pages[0].OpenerID == nil || *pages[0].OpenerID != "page-0" {
		t.Fatalf("pages = %+v", pages)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// 对应 ureq_get_returns_after_content_length_without_waiting_for_eof：服务端发完响应后不关连接。
func TestHTTPGetReturnsAfterContentLengthWithoutWaitingForEOF(t *testing.T) {
	release := make(chan struct{})
	port := serveOnce(t, func(c net.Conn) {
		readRequest(c)
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 11\r\nConnection: keep-alive\r\n\r\n{\"ok\":true}")
		select {
		case <-release:
		case <-time.After(2 * time.Second):
		}
	})
	type res struct {
		body string
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		b, err := httpGetLocal(context.Background(), "http://127.0.0.1:"+itoa(int(port))+"/json/list")
		ch <- res{b, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil || r.body != `{"ok":true}` {
			t.Fatalf("body=%q err=%v", r.body, r.err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("a Content-Length response waited for EOF")
	}
	close(release)
}

func TestHTTPGetErrors(t *testing.T) {
	cases := []struct {
		name, resp, want string
	}{
		{"status", "HTTP/1.1 500 Internal Server Error\r\nContent-Length: 0\r\n\r\n", "HTTP request failed with status 500"},
		{"closed before headers", "HTTP/1.1 200 OK\r\nContent-Le", "connection closed before complete HTTP headers"},
		{"closed before body", "HTTP/1.1 200 OK\r\nContent-Length: 20\r\n\r\nshort", "connection closed before complete HTTP body"},
		{"bad length", "HTTP/1.1 200 OK\r\nContent-Length: abc\r\n\r\n", "invalid Content-Length: invalid digit found in string"},
		{"bad status", "HTTP/1.1 abc OK\r\n\r\n", "invalid HTTP status code: invalid digit found in string"},
	}
	for _, c := range cases {
		port := serveOnce(t, func(conn net.Conn) {
			readRequest(conn)
			_, _ = io.WriteString(conn, c.resp)
		})
		_, err := httpGetLocal(context.Background(), "http://127.0.0.1:"+itoa(int(port))+"/x")
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
	// 没有 Content-Length 时读到连接关闭。
	port := serveOnce(t, func(conn net.Conn) {
		readRequest(conn)
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n[1,2]")
	})
	if body, err := httpGetLocal(context.Background(), "http://127.0.0.1:"+itoa(int(port))+"/x"); err != nil || body != "[1,2]" {
		t.Fatalf("body=%q err=%v", body, err)
	}
}

func TestCdpErrorText(t *testing.T) {
	for e, want := range map[*CdpError]string{
		{Kind: CdpHTTP, Message: "x"}:                   "http transport: x",
		{Kind: CdpWebSocket, Message: "x"}:              "websocket: x",
		{Kind: CdpNoTarget}:                             "no websocket debugger url found",
		{Kind: CdpProtocol, Code: -32000, Message: "m"}: "cdp error -32000: m",
		{Kind: CdpTimeout, Message: "id=3"}:             "timeout waiting for CDP response: id=3",
		{Kind: CdpIO, Message: "x"}:                     "io: x",
		{Kind: CdpJSON, Message: "x"}:                   "json: x",
	} {
		if e.Error() != want {
			t.Errorf("%v != %q", e.Error(), want)
		}
	}
}
