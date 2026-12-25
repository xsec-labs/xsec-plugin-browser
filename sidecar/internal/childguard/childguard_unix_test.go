//go:build unix

package childguard

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func init() {
	helperModes["killself"] = func() {
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		time.Sleep(time.Minute)
	}
	helperModes["guardparent"] = runGuardParent
	helperModes["escape"] = runEscape
}

// runGuardParent 是守卫的父进程：起守卫，记下守卫的 pid，放行，然后睡到被测试杀掉。守卫的子进程是 escape 模式的 omp。
func runGuardParent() {
	dir, gate := os.Getenv(envDir), os.Getenv(envGate)
	guard := exec.Command(os.Args[0], Argv(gate, os.Getpid(), os.Args[0], nil)...)
	guard.Env = envWith(map[string]string{helperEnv: "escape"})
	if err := guard.Start(); err != nil {
		os.Exit(2)
	}
	writePID(dir, "guard", guard.Process.Pid)
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		os.Exit(3)
	}
	time.Sleep(time.Hour)
}

// runEscape 是守卫放行之后的 omp：它留在守卫的组里，自己 setsid 起一个睡眠的后代，也就是逃出了组的后代。
func runEscape() {
	dir := os.Getenv(envDir)
	writePID(dir, "omp", os.Getpid())
	child := exec.Command(os.Args[0])
	child.Env = envWith(map[string]string{helperEnv: "sleep"})
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := child.Start(); err != nil {
		os.Exit(4)
	}
	writePID(dir, "escapee", child.Process.Pid)
	time.Sleep(time.Minute)
}

// gone 报告进程已经不在：Linux 上读 /proc 的状态，僵尸也算不在（容器里的 pid 1 常常不回收）；其他系统用 kill(pid, 0)。
func gone(pid int) bool {
	if runtime.GOOS == "linux" {
		data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			return true
		}
		if err != nil {
			return false
		}
		i := bytes.LastIndexByte(data, ')')
		return i >= 0 && len(data) > i+2 && data[i+2] == 'Z'
	}
	return syscall.Kill(pid, 0) == syscall.ESRCH
}

// 守卫的父进程被杀：守卫（它是会话首进程）终止整棵树，包括 omp，以及 omp 自己 setsid 逃出组的后代。
func TestGuardKillsTheTreeWhenItsParentIsKilled(t *testing.T) {
	dir := t.TempDir()
	parent := exec.Command(os.Args[0])
	parent.Env = envWith(map[string]string{helperEnv: "guardparent", envGate: filepath.Join(dir, "gate"), envDir: dir})
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = parent.Process.Kill(); _ = parent.Wait() })
	guard := waitPID(t, dir, "guard")
	omp := waitPID(t, dir, "omp")
	escapee := waitPID(t, dir, "escapee")
	if err := parent.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = parent.Wait()
	waitGone(t, "守卫", guard)
	waitGone(t, "omp", omp)
	waitGone(t, "逃出组的后代", escapee)
}

// 子进程被信号杀死：守卫以 1 退出（同 Rust 的 status.code().unwrap_or(1)）。
func TestSuperviseMapsASignalledChildToExitOne(t *testing.T) {
	t.Setenv(helperEnv, "killself")
	gate := filepath.Join(t.TempDir(), "gate")
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := supervise([]string{gate, "--", testExecutable(t)}, testHooks(t)); code != 1 {
		t.Fatalf("exit = %d，想要 1（被信号杀死的子进程）", code)
	}
}

// 父进程是否消失看的是 pid 有没有变：被 init 或 subreaper 收养都算消失（subreaper 的 pid 不一定是 1）；
// 守卫本身是 pid 1 的子进程时，父进程没变就不算消失。
func TestParentChangedMeansTheParentThatStartedTheGuard(t *testing.T) {
	ppid := 4242
	gone := parentChanged(4242, func() int { return ppid })
	if gone() {
		t.Fatal("父进程还在，不应判为消失")
	}
	ppid = 1
	if !gone() {
		t.Fatal("被 init 收养，应判为消失")
	}
	ppid = 777
	if !gone() {
		t.Fatal("被 subreaper 收养（pid 大于 1），应判为消失")
	}
	if pid1 := parentChanged(1, func() int { return 1 }); pid1() {
		t.Fatal("守卫是 pid 1 的子进程，父进程没变，不应判为消失")
	}
}

// argv 里写的父 pid 不是真正的父进程：守卫在等门之前就以 143 退出；门文件即使已经存在，也不被删掉，更不创建子进程。
func TestDispatchStopsWhenTheNamedParentIsNotOurParent(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	argv := append([]string{"xsec"}, Argv(gate, os.Getppid()+1, "/definitely/not/a/program", nil)...)
	if code, handled := Dispatch(argv); !handled || code != ExitParentGone {
		t.Fatalf("Dispatch = (%d, %v)，想要 %d（父进程不是 argv 里的那个）", code, handled, ExitParentGone)
	}
	if _, err := os.Stat(gate); err != nil {
		t.Fatalf("守卫不应在放行之前删掉门文件: %v", err)
	}
}
