//go:build unix

package proctree

import (
	"bytes"
	"os/exec"
	"strconv"
	"syscall"
)

// Descendants 返回 root 的全部后代（不含 root），父在子之前。快照来自 ps；ps 不可用时返回 nil。
// 快照之后后代的 pid 可能被复用，所以调用方只应在 root 的身份已经证明之后使用。
func Descendants(root int) []Process {
	cmd := exec.Command("/bin/ps", "-axo", "pid=,ppid=,pgid=")
	cmd.Env = []string{} // 空的非 nil 切片：不继承进程环境
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	children := map[int][]Process{}
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		fields := bytes.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(string(fields[0]))
		ppid, err2 := strconv.Atoi(string(fields[1]))
		pgid, err3 := strconv.Atoi(string(fields[2]))
		if err1 != nil || err2 != nil || err3 != nil || pid < 0 || ppid < 0 {
			continue
		}
		children[ppid] = append(children[ppid], Process{PID: pid, PGID: pgid})
	}
	seen := map[int]bool{root: true}
	pending := []int{root}
	var found []Process
	for len(pending) > 0 {
		parent := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for _, c := range children[parent] {
			if seen[c.PID] {
				continue
			}
			seen[c.PID] = true
			found = append(found, c)
			pending = append(pending, c.PID)
		}
	}
	return found
}

// Kill 按逆序（深的在前）给每个进程发 SIGKILL。
func Kill(procs []Process) {
	for i := len(procs) - 1; i >= 0; i-- {
		_ = syscall.Kill(procs[i].PID, syscall.SIGKILL)
	}
}

// GroupHasLiveMember 报告 pgid 组里是否还有非僵尸进程。组里只剩僵尸（已经退出、还没被回收）时返回 false。
// ps 不可用时返回错误，调用方按失败处理。它只在 kill 已经返回 EPERM 之后使用：快照之后组可能变化，结论只针对那一刻。
func GroupHasLiveMember(pgid int) (bool, error) {
	cmd := exec.Command("/bin/ps", "-axo", "pgid=,stat=")
	cmd.Env = []string{} // 空的非 nil 切片：不继承进程环境
	out, err := cmd.Output()
	if err != nil {
		return false, err
	}
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		fields := bytes.Fields(line)
		if len(fields) < 2 {
			continue
		}
		g, err := strconv.Atoi(string(fields[0]))
		if err != nil || g != pgid {
			continue
		}
		if !bytes.HasPrefix(fields[1], []byte{'Z'}) {
			return true, nil
		}
	}
	return false, nil
}
