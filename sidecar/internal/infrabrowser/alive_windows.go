//go:build windows

package browser

import (
	"errors"
	"math"

	"golang.org/x/sys/windows"
)

// stillActive 是 GetExitCodeProcess 对还在运行的进程给出的 STILL_ACTIVE。
const stillActive = 259

// ProcessAlive 报告 pid 对应的进程是否还在（只查询，不终止）。本进程启动并持有句柄的进程以句柄为准（见 live.go）。
// 其它 pid：OpenProcess 失败时只有 ERROR_INVALID_PARAMETER（没有这个 pid）算不在，权限不足等其它错误算活着；
// 打开了就看退出码是不是 STILL_ACTIVE。
func ProcessAlive(pid int64) bool {
	if pid <= 0 || pid > math.MaxUint32 {
		return false
	}
	if alive, known := liveAlive(pid); known {
		return alive
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		var errno windows.Errno
		if errors.As(err, &errno) {
			return errno != windows.ERROR_INVALID_PARAMETER
		}
		return true
	}
	defer windows.CloseHandle(process)
	var exitCode uint32
	if err := windows.GetExitCodeProcess(process, &exitCode); err != nil {
		return false
	}
	return exitCode == stillActive
}
