//go:build windows

package childguard

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// stillActive 是 GetExitCodeProcess 对仍在运行的进程报告的码（STILL_ACTIVE，x/sys/windows 没有导出）。
const stillActive = 259

func init() {
	helperModes["guardparent_job"] = runGuardParentJob
	helperModes["jobchild"] = runJobChild
	helperModes["jobgrandchild"] = runJobGrandchild
}

// runGuardParentJob 是守卫的父进程（Windows 版）：建一个 KILL_ON_JOB_CLOSE 的 Job，把守卫放进去，记下守卫的 pid，放行，
// 然后睡到被测试杀掉。同 acp 的做法：守卫与它的子进程都在 Job 里，父进程一消失，它持有的 Job 句柄随之关闭，整棵树被收拾。
// Job 句柄不可继承，守卫和它的子进程都拿不到它，否则父进程消失后 Job 也不会关闭。
func runGuardParentJob() {
	dir, gate := os.Getenv(envDir), os.Getenv(envGate)
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		os.Exit(2)
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		os.Exit(3)
	}
	guard := exec.Command(os.Args[0], Argv(gate, os.Getpid(), os.Args[0], nil)...)
	guard.Env = envWith(map[string]string{helperEnv: "jobchild"})
	if err := guard.Start(); err != nil {
		os.Exit(4)
	}
	// 守卫在门开之前不会启动任何子进程，所以在写门文件之前把它放进 Job，它的子进程从一开始就在 Job 里。
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(guard.Process.Pid))
	if err != nil {
		os.Exit(5)
	}
	err = windows.AssignProcessToJobObject(job, process)
	_ = windows.CloseHandle(process)
	if err != nil {
		os.Exit(6)
	}
	writePID(dir, "guard", guard.Process.Pid)
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		os.Exit(7)
	}
	time.Sleep(time.Hour)
}

// runJobChild 是守卫的子进程（omp 的替身）：记下自己的 pid，再起一个孙进程，然后睡到被杀。孙进程没有 breakaway，同样在 Job 里。
func runJobChild() {
	dir := os.Getenv(envDir)
	writePID(dir, "omp", os.Getpid())
	grandchild := exec.Command(os.Args[0])
	grandchild.Env = envWith(map[string]string{helperEnv: "jobgrandchild"})
	if err := grandchild.Start(); err != nil {
		os.Exit(8)
	}
	time.Sleep(time.Minute)
}

// runJobGrandchild 是子进程再起的孙进程：记下自己的 pid，然后睡到被杀。
func runJobGrandchild() {
	writePID(os.Getenv(envDir), "grandchild", os.Getpid())
	time.Sleep(time.Minute)
}

// gone 报告进程已经不在：pid 打不开（不存在），或者退出码已经不是 STILL_ACTIVE。
func gone(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_INVALID_PARAMETER)
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code != stillActive
}

// Windows 上守卫不检查父进程（没有会话可以判断父子关系），守卫、它的子进程和子进程再起的孙进程靠父进程的 Job Object 收拾：
// 父进程被杀，它持有的 Job 句柄随之关闭，KILL_ON_JOB_CLOSE 终止 Job 里的全部进程。
func TestGuardJobEndsTheTreeWhenItsParentIsKilled(t *testing.T) {
	dir := t.TempDir()
	parent := exec.Command(os.Args[0])
	parent.Env = envWith(map[string]string{helperEnv: "guardparent_job", envGate: filepath.Join(dir, "gate"), envDir: dir})
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = parent.Process.Kill(); _ = parent.Wait() })
	guard := waitPID(t, dir, "guard")
	omp := waitPID(t, dir, "omp")
	grandchild := waitPID(t, dir, "grandchild")
	if err := parent.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = parent.Wait()
	waitGone(t, "守卫", guard)
	waitGone(t, "守卫的子进程", omp)
	waitGone(t, "子进程再起的孙进程", grandchild)
}
