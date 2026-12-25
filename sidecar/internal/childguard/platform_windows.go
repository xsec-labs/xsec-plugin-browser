//go:build windows

package childguard

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func platformHooks(_ int) hooks {
	return hooks{
		gateTimeout: gateTimeout,
		gatePoll:    gatePoll,
		childPoll:   childPoll,
		// Windows 没有会话可以判断父子关系；父进程的 Job Object 在它退出时收拾整棵树。
		parentGone: func() bool { return false },
		newCommand: func(program string, args []string) *exec.Cmd {
			cmd := stdioCommand(program, args)
			// 桌面程序是图形程序，子进程不弹控制台窗口（同 Rust 的 hide_console_window）。
			cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
			return cmd
		},
		terminate: func(cmd *exec.Cmd, done <-chan struct{}) {
			_ = cmd.Process.Kill()
			<-done
		},
		exitCode: exitCodeOf,
	}
}

// exitCodeOf 返回子进程的退出码原样（同 Rust 的 status.code()）。
func exitCodeOf(state *os.ProcessState) int {
	if state == nil {
		return 1
	}
	return state.ExitCode()
}
