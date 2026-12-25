//go:build linux

package childguard

import (
	"bytes"
	"errors"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// orphanScanInterval 是 SIGCHLD 之外的兜底扫描间隔：信号可能在收尸者开始监听之前就已经到了。
const orphanScanInterval = 2 * time.Second

var errBadProcStat = errors.New("childguard: /proc 的 stat 格式不对")

// becomeSubreaper 让守卫成为子孙的收养者（PR_SET_CHILD_SUBREAPER）。子孙的父进程先于它们消失时，它们会被过继给守卫，
// 而不是 init。守卫的后代快照因此仍然找得到它们，父进程消失时能把它们和子进程一起终止，哪怕它们已经 setsid 逃出了进程组。
// 这只影响之后产生的孤儿，所以必须在起子进程之前调用。
func becomeSubreaper() error {
	return unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0)
}

// startOrphanReaper 收尸被过继给守卫的孤儿。直接子进程 child 不归它管，由 cmd.Wait 收。
// 返回的停止函数幂等：它停掉收尸者并等它退出，之后守卫才能安全地起 ps（那是守卫自己起的子进程，收尸者不能抢走它的退出状态）。
func startOrphanReaper(child int) func() {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGCHLD)
	quit := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		ticker := time.NewTicker(orphanScanInterval)
		defer ticker.Stop()
		for {
			reapAdoptedZombies(child)
			select {
			case <-quit:
				return
			case <-sigs:
			case <-ticker.C:
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			signal.Stop(sigs)
			close(quit)
			<-exited
		})
	}
}

// reapAdoptedZombies 收掉僵尸中 ppid 是守卫、又不是直接子进程的那些：它们是被收养的孤儿，已经退出了。
func reapAdoptedZombies(child int) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	self := os.Getpid()
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == child {
			continue
		}
		state, ppid, err := readProcStat(pid)
		if err != nil || state != 'Z' || ppid != self {
			continue
		}
		// WNOHANG：万一它已经被别人收走，直接跳过，绝不阻塞守卫。
		_, _ = unix.Wait4(pid, nil, unix.WNOHANG, nil)
	}
}

// readProcStat 读 /proc/<pid>/stat，返回进程的状态字母与父进程 pid。
func readProcStat(pid int) (state byte, ppid int, err error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, 0, err
	}
	return parseProcStat(data)
}

// parseProcStat 解析 stat 的内容 "pid (comm) state ppid …"。comm 可能含空格和括号，所以从最后一个 ')' 之后开始解析。
func parseProcStat(data []byte) (state byte, ppid int, err error) {
	i := bytes.LastIndexByte(data, ')')
	if i < 0 {
		return 0, 0, errBadProcStat
	}
	fields := strings.Fields(string(data[i+1:]))
	if len(fields) < 2 || len(fields[0]) != 1 {
		return 0, 0, errBadProcStat
	}
	ppid, err = strconv.Atoi(fields[1])
	if err != nil {
		return 0, 0, errBadProcStat
	}
	return fields[0][0], ppid, nil
}
