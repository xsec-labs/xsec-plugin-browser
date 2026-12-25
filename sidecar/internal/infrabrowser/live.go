package browser

import "sync"

// liveProcesses 是本进程启动、仍持有句柄的浏览器进程表，按 pid 索引。
// 表里的 pid 由句柄决定是否还在：句柄的 IsRunning 与 Rust 的 BrowserHandle::is_running 一致。
// 表里没有的 pid 退回系统探测 kill(pid, 0)，所以没有句柄时（例如进程重启之后）行为与以前相同。
var liveProcesses = struct {
	sync.Mutex
	byPID map[int64]*liveProcess
}{byPID: map[int64]*liveProcess{}}

// liveProcess 是一个由本进程启动的浏览器进程的句柄登记。alive 由句柄提供，收尸由 Child 负责，这里不另起 goroutine。
type liveProcess struct {
	pid   int64
	alive func() bool
}

// trackLive 把刚启动的进程登记进表。
func trackLive(pid int64, alive func() bool) *liveProcess {
	p := &liveProcess{pid: pid, alive: alive}
	liveProcesses.Lock()
	liveProcesses.byPID[pid] = p
	liveProcesses.Unlock()
	return p
}

// untrack 把进程从表里移除，之后这个 pid 退回系统探测。只摘除仍然是自己的登记：同一个 pid 被另一次启动登记过时不误删。
func (p *liveProcess) untrack() {
	liveProcesses.Lock()
	if liveProcesses.byPID[p.pid] == p {
		delete(liveProcesses.byPID, p.pid)
	}
	liveProcesses.Unlock()
}

// IsTrackedLive 报告 pid 是否登记在存活表里，即是否由本进程启动的浏览器进程持有句柄（诊断与测试用）。
func IsTrackedLive(pid int64) bool {
	liveProcesses.Lock()
	defer liveProcesses.Unlock()
	_, ok := liveProcesses.byPID[pid]
	return ok
}

// liveAlive 查表。known 为 false 表示这个 pid 不在表里，调用方应退回系统探测。
// 句柄的状态在表锁之外读取，避免与句柄自己的锁互相等待。
func liveAlive(pid int64) (alive, known bool) {
	liveProcesses.Lock()
	p, ok := liveProcesses.byPID[pid]
	liveProcesses.Unlock()
	if !ok {
		return false, false
	}
	return p.alive(), true
}
