//go:build !windows

package browser

import (
	"errors"
	"math"
	"syscall"
)

// ProcessAlive 报告 pid 对应的进程是否还在（只探测，不发信号）。本进程启动并持有句柄的进程以句柄为准（见 live.go）；
// 其它 pid 用 kill(pid, 0)：成功，或失败的原因不是“没有这个进程”（例如 EPERM：进程在但不归我们），都算活着；
// pid 不在合法范围内算不在。
func ProcessAlive(pid int64) bool {
	if pid <= 0 || pid > math.MaxInt32 {
		return false
	}
	if alive, known := liveAlive(pid); known {
		return alive
	}
	return aliveFromSignalErr(syscall.Kill(int(pid), 0))
}

// aliveFromSignalErr 把 kill(pid, 0) 的结果换成“活着”：nil 算活着，只有 ESRCH 算不在，
// 其它任何错误（EPERM、EINVAL 等）都保守地算活着。
func aliveFromSignalErr(err error) bool {
	return err == nil || !errors.Is(err, syscall.ESRCH)
}
