package browser

import (
	"os/exec"
	"runtime"
	"testing"
)

func TestKillIsIdempotentOnExitedChild(t *testing.T) {
	name, args := "true", []string{}
	if runtime.GOOS == "windows" {
		name, args = "cmd.exe", []string{"/c", "exit 0"}
	}
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	child := NewProcChild(cmd)
	_ = child.Wait()
	if err := child.Kill(); err != nil {
		t.Fatalf("Kill on an exited child = %v", err)
	}
}
