package childguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// helperEnv 让本测试程序充当子进程：值是退出码，或者 "sleep"（长时间睡眠，等守卫来终止它），
// 或者 helperModes 里登记的模式（只在 unix 上有的模式登记在 childguard_unix_test.go）。
const helperEnv = "XSEC_CHILDGUARD_TEST_CHILD"

// helperModes 是辅助模式的登记表，各平台的测试文件在 init 里加入。
var helperModes = map[string]func(){}

func TestMain(m *testing.M) {
	// 测试二进制被守卫当作启动器时（端到端测试），守卫模式先于一切分派，同 cmd/xsec 的 main。
	if code, ok := Dispatch(os.Args); ok {
		os.Exit(code)
	}
	if v := os.Getenv(helperEnv); v != "" {
		if run, ok := helperModes[v]; ok {
			run()
			os.Exit(0)
		}
		if v == "sleep" {
			time.Sleep(time.Minute)
			os.Exit(0)
		}
		code, err := strconv.Atoi(v)
		if err != nil {
			os.Exit(2)
		}
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func TestArgvFollowsTheGuardProtocol(t *testing.T) {
	got := Argv("/tmp/gate", 4242, "omp", []string{"acp", "--profile"})
	want := []string{Flag, "4242", "/tmp/gate", "--", "omp", "acp", "--profile"}
	if !slices.Equal(got, want) {
		t.Fatalf("Argv = %q，想要 %q", got, want)
	}
}

func TestDispatchLeavesOrdinaryInvocationsAlone(t *testing.T) {
	for _, argv := range [][]string{{"xsec"}, {"xsec", "--version"}, {"xsec", Flag + "x"}} {
		if code, handled := Dispatch(argv); handled || code != 0 {
			t.Errorf("Dispatch(%q) = (%d, %v)，普通调用不应被守卫接管", argv, code, handled)
		}
	}
}

func TestDispatchRejectsMalformedGuardArguments(t *testing.T) {
	for _, argv := range [][]string{
		{"xsec", Flag},
		{"xsec", Flag, "x", "/gate", "--", "omp"},
		{"xsec", Flag, "0", "/gate", "--", "omp"},
		{"xsec", Flag, "4242"},
		{"xsec", Flag, "4242", "/gate"},
		{"xsec", Flag, "4242", "/gate", "omp"},
		{"xsec", Flag, "4242", "/gate", "--"},
		{"xsec", Flag, "4242", "", "--", "omp"},
	} {
		if code, handled := Dispatch(argv); !handled || code != ExitInvalidArguments {
			t.Errorf("Dispatch(%q) = (%d, %v)，想要参数错误 %d", argv, code, handled, ExitInvalidArguments)
		}
	}
}

// 门文件一直不出现：守卫超时退出，不能启动子进程。
func TestSuperviseFailsClosedWhenTheGateNeverOpens(t *testing.T) {
	h := testHooks(t)
	h.gateTimeout = 40 * time.Millisecond
	h.newCommand = func(string, []string) *exec.Cmd {
		t.Error("门没有放行，子进程不应被创建")
		return exec.Command("/definitely/not/a/program")
	}
	gate := filepath.Join(t.TempDir(), "gate")
	if code := supervise([]string{gate, "--", "/definitely/not/a/program"}, h); code != ExitGateTimeout {
		t.Fatalf("exit = %d，想要 %d（门超时）", code, ExitGateTimeout)
	}
}

// 父进程在门开之前就没了：守卫立刻退出，不创建子进程。
func TestSuperviseStopsBeforeSpawningWhenTheParentIsAlreadyGone(t *testing.T) {
	h := testHooks(t)
	h.parentGone = func() bool { return true }
	h.newCommand = func(string, []string) *exec.Cmd {
		t.Error("父进程已经消失，子进程不应被创建")
		return exec.Command("/definitely/not/a/program")
	}
	gate := filepath.Join(t.TempDir(), "gate")
	if code := supervise([]string{gate, "--", "/definitely/not/a/program"}, h); code != ExitParentGone {
		t.Fatalf("exit = %d，想要 %d（父进程已消失）", code, ExitParentGone)
	}
}

// 门已经开了，父进程却在门开之后、子进程创建之前消失：守卫不创建子进程。
// 父进程只检查两次：启动时一次（还在），放行之后一次（已经不在）。门文件被删掉，说明守卫是放行之后才因父进程消失而退出的，
// 而不是在等门时就退出（那样门文件还在）。
func TestSuperviseDoesNotSpawnWhenTheParentGoesAwayAfterTheGate(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var checks atomic.Int32
	h := testHooks(t)
	// 第一次检查（启动时）父进程还在；门已经存在，等门时不再检查；之后的检查（启动子进程之前）发现父进程已经消失。
	h.parentGone = func() bool { return checks.Add(1) > 1 }
	h.newCommand = func(string, []string) *exec.Cmd {
		// 不能启动的程序：回归时守卫若真的去创建子进程，会以 126 退出，而不会留下一个还在运行的测试进程。
		t.Error("父进程已经消失，子进程不应被创建")
		return exec.Command("/definitely/not/a/program")
	}
	if code := supervise([]string{gate, "--", "/definitely/not/a/program"}, h); code != ExitParentGone {
		t.Fatalf("exit = %d，想要 %d（父进程消失）", code, ExitParentGone)
	}
	if n := checks.Load(); n != 2 {
		t.Fatalf("父进程检查了 %d 次，想要 2：启动时一次，放行之后一次", n)
	}
	if _, err := os.Stat(gate); !os.IsNotExist(err) {
		t.Fatalf("门应当已经放行并删掉（守卫不能在等门时就退出），Stat 返回 %v", err)
	}
}

// 门放行之后子进程才被创建，守卫把它的退出码原样返回，并且消费掉门文件。
func TestSuperviseRunsTheChildOnlyAfterTheGateAndReturnsItsExitCode(t *testing.T) {
	t.Setenv(helperEnv, "7")
	gate := filepath.Join(t.TempDir(), "gate")
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = os.WriteFile(gate, nil, 0o600)
	}()
	h := testHooks(t)
	h.gateTimeout = 10 * time.Second
	if code := supervise([]string{gate, "--", testExecutable(t)}, h); code != 7 {
		t.Fatalf("exit = %d，想要子进程的 7", code)
	}
	if _, err := os.Stat(gate); !os.IsNotExist(err) {
		t.Fatalf("门文件应当在放行后被删掉，Stat 返回 %v", err)
	}
}

// 子进程起不来：守卫以 126 退出（同 Rust 的 SPAWN_FAILED）。
func TestSuperviseReportsASpawnFailure(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h := testHooks(t)
	missing := filepath.Join(t.TempDir(), "missing-program")
	if code := supervise([]string{gate, "--", missing}, h); code != ExitSpawnFailed {
		t.Fatalf("exit = %d，想要 %d（无法创建子进程）", code, ExitSpawnFailed)
	}
}

// 子进程还在运行时父进程消失：守卫终止子进程并以 143 退出。
func TestSuperviseTerminatesTheChildWhenTheParentGoesAway(t *testing.T) {
	t.Setenv(helperEnv, "sleep")
	gate := filepath.Join(t.TempDir(), "gate")
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var gone atomic.Bool
	go func() {
		time.Sleep(100 * time.Millisecond)
		gone.Store(true)
	}()
	h := testHooks(t)
	h.parentGone = gone.Load
	h.terminate = func(cmd *exec.Cmd, done <-chan struct{}) {
		_ = cmd.Process.Kill() // 测试里不杀进程组（那会杀掉 go test 自己），只杀这个子进程
		<-done
	}
	if code := supervise([]string{gate, "--", testExecutable(t)}, h); code != ExitParentGone {
		t.Fatalf("exit = %d，想要 %d（父进程消失）", code, ExitParentGone)
	}
}

// testHooks 是测试用的默认钩子：门超时很短，不建立会话，子进程用本测试程序，终止钩子不应被调用。
func testHooks(t *testing.T) hooks {
	t.Helper()
	return hooks{
		gateTimeout: 10 * time.Second,
		gatePoll:    5 * time.Millisecond,
		childPoll:   5 * time.Millisecond,
		parentGone:  func() bool { return false },
		newCommand:  stdioCommand,
		terminate: func(*exec.Cmd, <-chan struct{}) {
			t.Error("不应终止子进程")
		},
		exitCode: exitCodeOf,
	}
}

func testExecutable(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}
