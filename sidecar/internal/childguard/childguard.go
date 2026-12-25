// Package childguard 是 ACP 子进程的启动器模式（E-10）：Rust 的 process_guard::guard_child_launch 与
// run_child_supervisor_if_requested 的 Go 版本，退出码与门文件协议相同（守卫的参数多一个父进程 pid，见 Argv）。
//
// 父进程把子进程包成：<本可执行文件> --xsec-agent-launcher <父进程 pid> <门文件> -- <程序> <参数…>。守卫进程先等门文件出现；
// 门文件由父进程在装好操作系统层面的容纳之后写出（Windows 上是 Job Object；Unix 上会话由守卫自己建立）。放行之后，
// 守卫才创建真正的长寿子进程并监督它直到退出；父进程意外消失时，守卫终止子进程（Unix 上是整个进程组）并退出。
// Linux 上守卫还是子孙的收养者（见 subreaper_linux.go），父进程消失时连 setsid 逃出进程组的后代也一并终止。
//
// 守卫模式由可执行文件的 main 在最开头分派（cmd/xsec、cmd/xsec-headless），分派之前不做任何初始化。
package childguard

import (
	"os"
	"os/exec"
	"strconv"
	"time"
)

// Flag 是守卫模式的第一个参数。
const Flag = "--xsec-agent-launcher"

// 退出码与 Rust 的守卫相同，运行器据此区分失败原因。
const (
	ExitSpawnFailed      = 126 // 无法建立会话，或者无法创建子进程
	ExitGateTimeout      = 124 // 门文件迟迟没有出现
	ExitInvalidArguments = 125 // 守卫的参数不对
	ExitParentGone       = 143 // 父进程在门文件出现之前或子进程运行期间消失
)

const (
	gateTimeout = 30 * time.Second
	gatePoll    = 10 * time.Millisecond
	childPoll   = 50 * time.Millisecond
)

// Argv 返回父进程要传给守卫的参数（不含可执行文件本身）。parent 是父进程自己的 pid，守卫用它判断父进程是否还在。
// 它经由 argv 传入，而不是让守卫启动时再读 ppid：父进程可能在守卫读 ppid 之前就已经消失，那时读到的是 init 或 subreaper。
func Argv(gate string, parent int, program string, args []string) []string {
	argv := make([]string, 0, 5+len(args))
	argv = append(argv, Flag, strconv.Itoa(parent), gate, "--", program)
	return append(argv, args...)
}

// Dispatch 在 argv（含程序名，即 os.Args）是守卫调用时运行守卫，并返回退出码；否则 handled 为 false，什么都不做。
func Dispatch(argv []string) (code int, handled bool) {
	if len(argv) < 2 || argv[1] != Flag {
		return 0, false
	}
	parent, rest, ok := parseParent(argv[2:])
	if !ok {
		return ExitInvalidArguments, true
	}
	return supervise(rest, platformHooks(parent)), true
}

// parseParent 解析开头的父进程 pid（正整数），返回剩下的参数。
func parseParent(args []string) (parent int, rest []string, ok bool) {
	if len(args) == 0 {
		return 0, nil, false
	}
	n, err := strconv.Atoi(args[0])
	if err != nil || n <= 0 {
		return 0, nil, false
	}
	return n, args[1:], true
}

// hooks 把平台相关的动作与时间参数抽出来：测试不必真的建立会话，也不必杀进程组。
type hooks struct {
	gateTimeout time.Duration
	gatePoll    time.Duration
	childPoll   time.Duration
	// parentGone 报告父进程是否已经消失（Unix：被过继给 init 或 subreaper）。Windows 上总是 false。
	parentGone func() bool
	// lead 让守卫成为会话首进程（Unix 的 setsid），并在 Linux 上成为子孙的收养者。nil 表示不做。
	lead func() error
	// reaper 在直接子进程起来之后开始收尸收养来的孤儿，返回的停止函数幂等，并等收尸者退出。nil 表示不做。
	reaper func(child int) (stop func())
	// newCommand 构造真正的子进程，stdio 继承自守卫。
	newCommand func(program string, args []string) *exec.Cmd
	// terminate 在父进程消失时终止子进程，并等 done 关闭。
	terminate func(cmd *exec.Cmd, done <-chan struct{})
	// exitCode 把子进程的退出状态换成守卫的退出码。
	exitCode func(state *os.ProcessState) int
}

// supervise 是守卫的主体，同 Rust 的 run_child_supervisor_if_requested。args 是 <门文件> -- <程序> <参数…>。
func supervise(args []string, h hooks) int {
	gate, program, childArgs, ok := parseArgs(args)
	if !ok {
		return ExitInvalidArguments
	}
	// 父进程在守卫开始之前就已经消失：不等门，也不放行。门文件即使已经存在，也不能放行一个没有父进程的子进程。
	if h.parentGone() {
		return ExitParentGone
	}
	if code, ok := waitForGate(gate, h); !ok {
		return code
	}
	// 门已经开了：删掉它，免得门文件留在磁盘上。删不掉也不影响放行。
	_ = os.Remove(gate)
	if h.lead != nil {
		if err := h.lead(); err != nil {
			return ExitSpawnFailed
		}
	}
	// 门已经开了，但父进程可能在门写出之后、启动子进程之前就已经消失：这时不创建子进程。
	if h.parentGone() {
		return ExitParentGone
	}
	cmd := h.newCommand(program, childArgs)
	if err := cmd.Start(); err != nil {
		return ExitSpawnFailed
	}
	// 收养来的孤儿要有人收尸。直接子进程由下面的 cmd.Wait 收，收尸者不能碰它。终止时要用 ps 找后代，而 ps 是守卫自己起的子进程，
	// 收尸者若在那时把它收走，后代就找不全，所以终止之前先停掉收尸者（见下面的 stopReaper）。
	stopReaper := func() {}
	if h.reaper != nil {
		stopReaper = h.reaper(cmd.Process.Pid)
	}
	defer stopReaper()
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait() // Wait 写入 cmd.ProcessState；close 之后读取是安全的
		close(done)
	}()
	ticker := time.NewTicker(h.childPoll)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return h.exitCode(cmd.ProcessState)
		case <-ticker.C:
			if h.parentGone() {
				stopReaper() // 终止时要用 ps 找后代，先停掉收尸者，免得它抢走 ps 的退出状态
				h.terminate(cmd, done)
				return ExitParentGone
			}
		}
	}
}

// parseArgs 解析 <门文件> -- <程序> <参数…>。门文件与程序都不能是空串。
func parseArgs(args []string) (gate, program string, childArgs []string, ok bool) {
	if len(args) < 3 || args[0] == "" || args[1] != "--" || args[2] == "" {
		return "", "", nil, false
	}
	return args[0], args[2], args[3:], true
}

// waitForGate 等门文件（普通文件）出现。父进程消失或超时都失败关闭：这时还没有子进程。
func waitForGate(gate string, h hooks) (int, bool) {
	deadline := time.Now().Add(h.gateTimeout)
	for {
		if info, err := os.Stat(gate); err == nil && info.Mode().IsRegular() {
			return 0, true
		}
		if h.parentGone() {
			return ExitParentGone, false
		}
		if !time.Now().Before(deadline) {
			return ExitGateTimeout, false
		}
		time.Sleep(h.gatePoll)
	}
}

// stdioCommand 构造子进程：stdin、stdout、stderr 直接继承守卫的，环境与工作目录也继承（父进程已经设好）。
func stdioCommand(program string, args []string) *exec.Cmd {
	cmd := exec.Command(program, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd
}
