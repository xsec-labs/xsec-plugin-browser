package browser

import (
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// rustIOErrorText 把 Go 的网络错误换成 Rust io::Error 的 Display 文本（ureq 的传输错误原样带上它）：
// 系统错误是 "<系统给的说明> (os error N)"，读超时按平台给 Rust 读写超时时看到的那一条。无法归类的错误原样给 Go 的文本。
// Rust 的文本因平台而异（Linux 的 EAGAIN 是 11，macOS 是 35，Windows 是 WSAETIMEDOUT 10060），所以按 GOOS 选。
func rustIOErrorText(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		text := errno.Error()
		if runtime.GOOS != "windows" && text != "" {
			r, n := utf8.DecodeRuneInString(text)
			text = string(unicode.ToUpper(r)) + text[n:]
		}
		return fmt.Sprintf("%s (os error %s)", text, strconv.Itoa(int(errno)))
	}
	var ne net.Error
	if errors.Is(err, os.ErrDeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		switch runtime.GOOS {
		case "windows":
			return "A connection attempt failed because the connected party did not properly respond after a period of time, or established connection failed because connected host has failed to respond. (os error 10060)"
		case "darwin":
			return "Resource temporarily unavailable (os error 35)"
		}
		return "Resource temporarily unavailable (os error 11)"
	}
	return err.Error()
}
