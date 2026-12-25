//go:build !windows

package browser

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// processCommandMatches 对应 state.rs 的 process_command_matches：进程存在，且命令行包含全部标记。
// 库里存的 PID 在崩溃后会被复用，所以只凭 PID 不能发信号。
func processCommandMatches(pid int64, markers []string) bool {
	if pid <= 1 || pid == int64(os.Getpid()) || len(markers) == 0 {
		return false
	}
	out, err := exec.Command("ps", "-p", strconv.FormatInt(pid, 10), "-o", "command=").Output()
	if err != nil {
		return false
	}
	command := string(out)
	for _, m := range markers {
		if !strings.Contains(command, m) {
			return false
		}
	}
	return true
}

// TerminateVerifiedProcess 对应 terminate_verified_process：命令行含全部标记才给它 SIGTERM。
func TerminateVerifiedProcess(pid int64, markers []string) {
	if processCommandMatches(pid, markers) {
		_ = syscall.Kill(int(pid), syscall.SIGTERM)
	}
}
