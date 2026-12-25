//go:build linux

package childguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// envDaemon 告诉 daemonizer：它起的那个逃出组的后代以什么模式运行（取值同 helperEnv）。
const envDaemon = "XSEC_CHILDGUARD_TEST_DAEMON"

func init() {
	helperModes["daemonhost"] = runDaemonHost
	helperModes["ompstub"] = runOmpStub
	helperModes["daemonizer"] = runDaemonizer
	helperModes["exitwhenreleased"] = runExitWhenReleased
}

// runDaemonHost 是守卫的父进程（同 runGuardParent），守卫的子进程是 ompstub。守卫退出时，host 把守卫的退出码原样带出去。
func runDaemonHost() {
	dir, gate := os.Getenv(envDir), os.Getenv(envGate)
	guard := exec.Command(os.Args[0], Argv(gate, os.Getpid(), os.Args[0], nil)...)
	guard.Env = envWith(map[string]string{helperEnv: "ompstub"})
	if err := guard.Start(); err != nil {
		os.Exit(2)
	}
	writePID(dir, "guard", guard.Process.Pid)
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		os.Exit(3)
	}
	_ = guard.Wait()
	os.Exit(exitCodeOf(guard.ProcessState))
}

// runOmpStub 是 omp 的替身，也是守卫的直接子进程：它起 daemonizer 并等它退出，于是逃出组的后代被过继。之后它待着，
// 直到测试放出 finish 文件才以 7 退出；被测试杀掉时就跟着整棵树一起没了。
func runOmpStub() {
	dir := os.Getenv(envDir)
	writePID(dir, "omp", os.Getpid())
	daemonizer := exec.Command(os.Args[0])
	daemonizer.Env = envWith(map[string]string{helperEnv: "daemonizer"})
	if err := daemonizer.Run(); err != nil {
		os.Exit(4)
	}
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "finish")); err == nil {
			os.Exit(7)
		}
	}
	os.Exit(0)
}

// runDaemonizer 起一个 setsid 的后代（模式取自 envDaemon），记下它和自己的 pid，然后立刻退出：后代于是成为孤儿。
func runDaemonizer() {
	dir, mode := os.Getenv(envDir), os.Getenv(envDaemon)
	if mode == "" {
		os.Exit(2) // 模式为空时测试程序会跑整个测试套件，宁可退出
	}
	writePID(dir, "daemonizer", os.Getpid())
	escapee := exec.Command(os.Args[0])
	escapee.Env = envWith(map[string]string{helperEnv: mode})
	escapee.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := escapee.Start(); err != nil {
		os.Exit(4)
	}
	writePID(dir, "escapee", escapee.Process.Pid)
	os.Exit(0)
}

// runExitWhenReleased 是逃出组的后代的一种模式：等测试放出 release 文件才退出。
// 这样测试能在它退出之前确认它已被守卫收养，不必与它的退出赛跑。
func runExitWhenReleased() {
	dir := os.Getenv(envDir)
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "release")); err == nil {
			os.Exit(0)
		}
	}
	os.Exit(3)
}

// 守卫的父进程被杀，omp 替身还在，它起过的 daemonizer 已经退出：逃出组的后代成了孤儿。守卫收养了它，
// 终止整棵树时就找得到它，和 omp 一起杀掉。没有 subreaper 时它被过继给 init，守卫找不到它，它就活了下来。
func TestGuardKillsADaemonizedGrandchildWhenItsParentIsKilled(t *testing.T) {
	dir := t.TempDir()
	host := startDaemonHost(t, dir, "sleep")
	guard := waitPID(t, dir, "guard")
	omp := waitPID(t, dir, "omp")
	daemonizer := waitPID(t, dir, "daemonizer")
	escapee := waitPID(t, dir, "escapee")
	t.Cleanup(func() { killLeftover(escapee) })
	// 只有 daemonizer 退出之后，逃出组的后代才是孤儿：之前它还挂在 daemonizer 下面，ps 的父子链是完整的，
	// 守卫不收养也能找到它，测试就测不出什么了。
	waitGone(t, "daemonizer", daemonizer)
	waitParent(t, "逃出组的后代", escapee, func(ppid int) bool { return ppid != daemonizer })
	if err := host.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = host.Wait()
	waitGone(t, "守卫", guard)
	waitGone(t, "omp", omp)
	waitGone(t, "逃出组的后代", escapee)
}

// 收养来的孤儿退出之后，守卫要收尸（它是守卫的僵尸子进程）。直接子进程的退出码不能被收尸者抢走：
// 守卫先收掉逃出组的后代，之后 omp 以 7 退出，守卫和 host 都应当以 7 退出。
func TestGuardReapsAdoptedOrphansWithoutTakingItsChildsExitStatus(t *testing.T) {
	dir := t.TempDir()
	host := startDaemonHost(t, dir, "exitwhenreleased")
	guard := waitPID(t, dir, "guard")
	escapee := waitPID(t, dir, "escapee")
	t.Cleanup(func() { killLeftover(escapee) })
	// 逃出组的后代在 release 之前一直活着，所以这里确认它已被收养时，不会与它的退出赛跑。
	waitParent(t, "逃出组的后代", escapee, func(ppid int) bool { return ppid == guard })
	writeFlag(t, dir, "release")
	waitReaped(t, "逃出组的后代", escapee)
	writeFlag(t, dir, "finish")
	if code := waitForExit(t, host); code != 7 {
		t.Fatalf("守卫的退出码 = %d，想要 7（omp 的退出码；收尸者不该抢走它）", code)
	}
}

// comm 可能含空格和括号：状态与父 pid 是最后一个 ')' 之后的前两个字段。
func TestParseProcStatReadsStateAndParentPastTheCommName(t *testing.T) {
	state, ppid, err := parseProcStat([]byte("4242 (omp) x (y) S 77 4242 4242 0 -1 4194560"))
	if err != nil || state != 'S' || ppid != 77 {
		t.Fatalf("parseProcStat = (%c, %d, %v)，想要 (S, 77, nil)", state, ppid, err)
	}
	if _, _, err := parseProcStat([]byte("4242 no-parens S 77")); err == nil {
		t.Fatal("没有括号的 stat 应当报错")
	}
}

// 读自己的 stat：ppid 应当是运行测试的父进程。
func TestReadProcStatReadsOurOwnParent(t *testing.T) {
	_, ppid, err := readProcStat(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if ppid != os.Getppid() {
		t.Fatalf("ppid = %d，想要 %d", ppid, os.Getppid())
	}
}

// startDaemonHost 起守卫的父进程。escapeeMode 是逃出组的后代的模式。测试结束时如果它还活着，就杀掉它。
func startDaemonHost(t *testing.T, dir, escapeeMode string) *exec.Cmd {
	t.Helper()
	host := exec.Command(os.Args[0])
	host.Env = envWith(map[string]string{
		helperEnv: "daemonhost",
		envGate:   filepath.Join(dir, "gate"),
		envDir:    dir,
		envDaemon: escapeeMode,
	})
	if err := host.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Process.Kill() })
	return host
}

// writeFlag 写下一个文件，子进程看见它之后就往下走。
func writeFlag(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// waitParent 等 pid 的父进程满足 ok（最多 10 秒）。
func waitParent(t *testing.T, what string, pid int, ok func(ppid int) bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, ppid, err := readProcStat(pid); err == nil && ok(ppid) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s（pid %d）的父进程一直不满足条件", what, pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitReaped 等 pid 的 /proc 条目消失。僵尸还留在 /proc 里，所以这里要的是真正被收尸，不同于 gone。
func waitReaped(t *testing.T, what string, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat("/proc/" + strconv.Itoa(pid)); os.IsNotExist(err) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s（pid %d）没有被收尸", what, pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitForExit 等 cmd 退出（最多 10 秒），返回它的退出码。
func waitForExit(t *testing.T, cmd *exec.Cmd) int {
	t.Helper()
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	select {
	case <-exited:
		return cmd.ProcessState.ExitCode()
	case <-time.After(10 * time.Second):
		t.Fatal("host 没有在 10 秒内退出")
		return -1
	}
}

// killLeftover 清理测试留下的进程。只杀确实还是本测试程序的进程，免得 pid 已经被复用时误杀别人。
func killLeftover(pid int) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if got, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe"); err == nil && got == exe {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}
