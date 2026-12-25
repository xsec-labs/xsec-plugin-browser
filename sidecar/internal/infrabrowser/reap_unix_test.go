//go:build !windows

package browser

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

func startMarked(t *testing.T, marker string) *exec.Cmd {
	t.Helper()
	// sh 的 read 内建一直等标准输入（管道不写入），标记在命令行里（$0 位置）；被信号终止才结束。
	cmd := exec.Command("sh", "-c", "read x", "--marker="+marker)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

func TestTerminateVerifiedProcessNeedsEveryMarker(t *testing.T) {
	cmd := startMarked(t, "xsec-reap-test-A")
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	pid := int64(cmd.Process.Pid)

	// 命令行里没有的标记：不能发信号。
	TerminateVerifiedProcess(pid, []string{"--marker=xsec-reap-test-A", "--other"})
	select {
	case <-done:
		t.Fatal("process was terminated with a missing marker")
	case <-time.After(300 * time.Millisecond): // 反向断言：确认“没有被杀”，需要一个观察窗口
	}

	TerminateVerifiedProcess(pid, []string{"--marker=xsec-reap-test-A"})
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("process survived a verified terminate")
	}
}

func TestProcessCommandMatchesRefusesUnsafePids(t *testing.T) {
	for _, pid := range []int64{0, 1, -5} {
		if processCommandMatches(pid, []string{"x"}) {
			t.Errorf("pid %d matched", pid)
		}
	}
	if processCommandMatches(int64(os.Getppid()), nil) {
		t.Error("empty marker list matched")
	}
	if processCommandMatches(int64(os.Getpid()), []string{"anything"}) {
		t.Error("matched the current process")
	}
}
