//go:build unix

package childguard

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/proctree"
)

// shutdownGrace 是父进程消失之后，子进程收到 SIGTERM 到被强制结束之间的宽限。
const shutdownGrace = 2 * time.Second

func platformHooks(parent int) hooks {
	return hooks{
		gateTimeout: gateTimeout,
		gatePoll:    gatePoll,
		childPoll:   childPoll,
		parentGone:  parentChanged(parent, os.Getppid),
		lead: func() error {
			// 先成为会话首进程，再成为子孙的收养者：收养者身份只影响之后产生的孤儿，子进程起来之前设好即可。
			if _, err := syscall.Setsid(); err != nil {
				return err
			}
			return becomeSubreaper()
		},
		newCommand: stdioCommand,
		terminate:  terminateGroup,
		exitCode:   exitCodeOf,
		reaper:     startOrphanReaper,
	}
}

// parentChanged 报告父进程是否已经消失：当前的 ppid 不再是启动守卫的那个父 pid（经 argv 传入，见 Argv）。
// 父 pid 必须由父进程经 argv 传入，不能在守卫启动时才读 ppid：父进程若在那之前已经消失，读到的就是 init 或 subreaper，
// 之后也不会变，那样就永远判不出父进程消失。父进程消失后，内核把守卫过继给最近的 subreaper，它的 pid 不一定是 1，
// 所以不能只看 ppid <= 1。ppid 可替换，便于测试。
func parentChanged(parent int, ppid func() int) func() bool {
	return func() bool { return ppid() != parent }
}

// exitCodeOf 同 Rust 的 status.code().unwrap_or(1)：被信号终止时守卫以 1 退出。
func exitCodeOf(state *os.ProcessState) int {
	if state == nil {
		return 1
	}
	if code := state.ExitCode(); code >= 0 {
		return code
	}
	return 1
}

// terminateGroup 同 Rust 的 terminate_supervised_child：先给整个进程组 SIGTERM，宽限之后 SIGKILL。
// 守卫是会话首进程，子进程与它的后代都在这个组里。守卫自己也在组里，所以先忽略 SIGTERM，
// 免得它在子进程收尾之前就把自己杀掉（忽略只影响守卫本身；子进程此时已经启动，不继承这个设置）。
func terminateGroup(_ *exec.Cmd, done <-chan struct{}) {
	signal.Ignore(syscall.SIGTERM)
	group := os.Getpid() // setsid 之后守卫就是组长，组 id 等于它自己的 pid
	// 自己 setsid 逃出了组的后代，组信号够不着：趁父子关系还在，先按 ps 找出来并立即 SIGKILL。
	// 组里的后代由下面的 SIGTERM 宽限和 SIGKILL 收尾。
	var escaped []proctree.Process
	for _, p := range proctree.Descendants(group) {
		if p.PGID != group {
			escaped = append(escaped, p)
		}
	}
	proctree.Kill(escaped)
	_ = syscall.Kill(-group, syscall.SIGTERM)
	select {
	case <-done:
		return
	case <-time.After(shutdownGrace):
	}
	_ = syscall.Kill(-group, syscall.SIGKILL)
	<-done
}
