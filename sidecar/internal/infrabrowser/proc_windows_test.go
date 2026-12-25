//go:build windows

package browser

import (
	"os/exec"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

func TestKillIsBenignForAccessDenied(t *testing.T) {
	if !killIsBenign(windows.ERROR_ACCESS_DENIED) || !killIsBenign(syscall.Errno(windows.ERROR_ACCESS_DENIED)) {
		t.Fatal("ERROR_ACCESS_DENIED must be forgiven (Rust std maps it to Ok)")
	}
	if killIsBenign(windows.ERROR_INVALID_HANDLE) {
		t.Fatal("other errors must not be forgiven")
	}
}

// 回归：Job Object 终止是异步的，紧接着对同一进程 Kill 会得到 ERROR_ACCESS_DENIED（CloseChecked 的真实路径），应当成功。
func TestKillAfterJobTerminateSucceeds(t *testing.T) {
	for i := 0; i < 20; i++ {
		cmd := exec.Command("cmd.exe", "/c", "ping -n 30 127.0.0.1 >nul")
		setLaunchAttrs(cmd, false)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		child := NewProcChild(cmd)
		job, err := newProcessJob(child.PID())
		if err != nil {
			_ = child.Kill()
			t.Fatal(err)
		}
		if err := job.terminate(); err != nil {
			t.Fatal(err)
		}
		if err := child.Kill(); err != nil {
			t.Fatalf("run %d: Kill after TerminateJobObject = %v", i, err)
		}
		_ = child.Wait()
		job.close()
	}
}
