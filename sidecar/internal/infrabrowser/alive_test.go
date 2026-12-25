package browser

import (
	"os"
	"os/exec"
	"testing"
)

// exitedPID 返回一个已经退出并被回收的进程的 pid：用测试二进制本身跑零个测试，等它退出。
func exitedPID(t *testing.T) int64 {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatalf("helper process: %v", err)
	}
	return int64(cmd.ProcessState.Pid())
}

func TestProcessAlive(t *testing.T) {
	if !ProcessAlive(int64(os.Getpid())) {
		t.Error("the test process itself must be alive")
	}
	if pid := exitedPID(t); ProcessAlive(pid) {
		t.Errorf("exited and reaped pid %d reported alive", pid)
	}
	for _, pid := range []int64{0, -1, 1 << 40} {
		if ProcessAlive(pid) {
			t.Errorf("out-of-range pid %d reported alive", pid)
		}
	}
}
