//go:build !windows

package browser

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// setLaunchAttrs 让子进程自成进程组。Rust 里这件事由受保护的启动器（setsid）完成；没有启动器时（见 doc.go）
// 自己 Setpgid，这样按组终止才有对象，也不会误发给自己的进程组。有启动器时必须什么都不设：启动器自己 setsid，
// 而进程组组长调用 setsid 会失败（EPERM），启动器会以 126 退出。
func setLaunchAttrs(cmd *exec.Cmd, guarded bool) {
	if guarded {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// terminateProcessGroup 对应 terminate_unix_process_group：给进程组发 SIGTERM。
func terminateProcessGroup(pid int) { _ = syscall.Kill(-pid, syscall.SIGTERM) }

// killProcessGroup 给进程组发 SIGKILL（相对 Rust 多出来的一步，见 doc.go）。
func killProcessGroup(pid int) { _ = syscall.Kill(-pid, syscall.SIGKILL) }

// psSnapshot 是 `ps -axo pid=,ppid=` 的输出；取不到时返回 ok=false。
var psSnapshot = func() (string, bool) {
	out, err := exec.Command("/bin/ps", "-axo", "pid=,ppid=").Output()
	if err != nil {
		return "", false
	}
	return string(out), true
}

// terminateProcessTree 对应 terminate_unix_process_tree：用进程表找出 root 的所有后代，从最深处起逐个 SIGKILL。
// 不杀 root 自己（调用方随后 Kill 它）；进程表取不到就什么都不做。
func terminateProcessTree(rootPID int) {
	snapshot, ok := psSnapshot()
	if !ok {
		return
	}
	for _, pid := range descendants(snapshot, rootPID) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

// descendants 解析 ps 输出，返回 root 的后代，顺序是发现顺序的逆序（深处的先杀）。
func descendants(snapshot string, root int) []int {
	children := map[int][]int{}
	for _, line := range strings.Split(snapshot, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil || pid < 0 || ppid < 0 {
			continue
		}
		children[ppid] = append(children[ppid], pid)
	}
	var out []int
	seen := map[int]bool{}
	pending := []int{root}
	for len(pending) > 0 {
		parent := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if seen[parent] {
			continue
		}
		seen[parent] = true
		if parent != root {
			out = append(out, parent)
		}
		pending = append(pending, children[parent]...)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// processJob 在 Unix 上不存在；Windows 用 Job Object 包住子进程。
type processJob struct{}

func newProcessJob(int) (*processJob, error) { return nil, nil }
func (*processJob) terminate() error         { return nil }
func (*processJob) close()                   {}

// killIsBenign：Unix 上 Kill 没有额外要宽恕的错误（已退出由调用方按 os.ErrProcessDone 处理）。
func killIsBenign(error) bool { return false }
