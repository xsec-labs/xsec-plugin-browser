package browser

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

// helperSleepEnv 让测试二进制以子进程身份运行 TestLiveHelperSleep 时阻塞，直到被杀掉。
const helperSleepEnv = "XSEC_LIVE_TEST_SLEEP"

// TestLiveHelperSleep 只在子进程里运行：它阻塞，给父测试一个真实的、仍在运行的进程。
func TestLiveHelperSleep(t *testing.T) {
	if os.Getenv(helperSleepEnv) == "" {
		t.Skip("只在子进程里运行")
	}
	time.Sleep(time.Minute)
}

// startHelper 启动一个阻塞的子进程，并用生产代码的 NewProcChild 接管：句柄的 TryWait 与 Handle.IsRunning 用的是同一个。
// 清理时杀掉它并等它被回收。
func startHelper(t *testing.T) (*exec.Cmd, Child) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLiveHelperSleep$")
	cmd.Env = append(os.Environ(), helperSleepEnv+"=1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	child := NewProcChild(cmd)
	t.Cleanup(func() {
		_ = child.Kill()
		_ = child.Wait()
	})
	return cmd, child
}

// handleAlive 与 Handle.IsRunning 的判断一致：还没有退出，且操作系统查询没有出错。
func handleAlive(c Child) func() bool {
	return func() bool {
		exited, err := c.TryWait()
		return err == nil && !exited
	}
}

// 句柄报告还在运行时，登记的 pid 报告活着；进程被杀并回收后报告不在。
func TestLiveTableFollowsHandle(t *testing.T) {
	cmd, child := startHelper(t)
	pid := int64(cmd.Process.Pid)
	p := trackLive(pid, handleAlive(child))
	t.Cleanup(p.untrack)
	if !ProcessAlive(pid) {
		t.Fatalf("running tracked pid %d reported dead", pid)
	}
	if err := child.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	_ = child.Wait()
	if ProcessAlive(pid) {
		t.Errorf("killed and reaped tracked pid %d reported alive", pid)
	}
}

// 句柄报告已经退出时以句柄为准：这里进程其实还在运行，系统探测也会说它活着，但结果必须是不在。
func TestLiveTableOverridesSystemProbe(t *testing.T) {
	cmd, _ := startHelper(t)
	pid := int64(cmd.Process.Pid)
	p := trackLive(pid, func() bool { return false })
	t.Cleanup(p.untrack)
	if ProcessAlive(pid) {
		t.Errorf("tracked pid %d with an exited handle reported alive", pid)
	}
}

// 不在表里的 pid 仍用系统探测：取消登记后，仍在运行的子进程应报告活着。
func TestUntrackedPIDUsesSystemProbe(t *testing.T) {
	cmd, _ := startHelper(t)
	pid := int64(cmd.Process.Pid)
	p := trackLive(pid, func() bool { return false })
	p.untrack()
	if _, known := liveAlive(pid); known {
		t.Fatalf("pid %d still in the table after untrack", pid)
	}
	if !ProcessAlive(pid) {
		t.Errorf("running untracked pid %d reported dead; the system probe should answer", pid)
	}
}

// 同一个 pid 被另一次启动重新登记后，旧句柄的 untrack 不能删掉新登记。
func TestUntrackKeepsReplacement(t *testing.T) {
	cmd, _ := startHelper(t)
	pid := int64(cmd.Process.Pid)
	old := trackLive(pid, func() bool { return false })
	fresh := trackLive(pid, func() bool { return true })
	t.Cleanup(fresh.untrack)
	old.untrack()
	if alive, known := liveAlive(pid); !known || !alive {
		t.Fatalf("replacement registration lost: alive=%v known=%v", alive, known)
	}
}
