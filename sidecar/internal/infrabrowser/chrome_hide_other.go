//go:build !windows

package browser

import "os/exec"

// chromeHideConsoleWindow 在非 Windows 上是无操作（hide_console_window 的 #[cfg(not(windows))] 分支）。
func chromeHideConsoleWindow(*exec.Cmd) {}
