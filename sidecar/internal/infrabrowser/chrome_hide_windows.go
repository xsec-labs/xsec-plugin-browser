//go:build windows

package browser

import (
	"os/exec"
	"syscall"
)

// chromeCreateNoWindow 是 CREATE_NO_WINDOW（hide_console_window）：后台命令不弹控制台窗口。
const chromeCreateNoWindow = 0x08000000

func chromeHideConsoleWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: chromeCreateNoWindow}
}
