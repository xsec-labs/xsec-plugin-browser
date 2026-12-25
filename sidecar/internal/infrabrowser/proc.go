package browser

import (
	"errors"
	"os"
	"os/exec"
	"sync"
)

// Child 是会话持有的子进程句柄。Rust 的 std::process::Child 有 try_wait：区分“还在跑”“已退出”“操作系统查询失败”三种状态；
// Go 没有非阻塞的 wait，所以由 procChild 的后台 goroutine 收尸，再把结果按同样的三态交出来。
type Child interface {
	PID() int
	// TryWait 返回 exited=true 表示已退出（退出状态本身不重要）；err 非空表示操作系统查询失败，
	// 例如子进程已被别处收走时的 “no child processes”。
	TryWait() (exited bool, err error)
	// Wait 阻塞到子进程退出。
	Wait() error
	// Kill 杀死子进程；已经退出不算错误（Windows 上进程正在被终止时的“拒绝访问”也不算，见 killIsBenign）。
	Kill() error
}

type procChild struct {
	cmd  *exec.Cmd
	done chan struct{}

	mu        sync.Mutex
	statusErr error // 非 ExitError 的 Wait 错误：操作系统查询失败
}

// NewProcChild 接管一个已经 Start 的命令。
func NewProcChild(cmd *exec.Cmd) Child {
	c := &procChild{cmd: cmd, done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			c.mu.Lock()
			c.statusErr = err
			c.mu.Unlock()
		}
		close(c.done)
	}()
	return c
}

func (c *procChild) PID() int { return c.cmd.Process.Pid }

func (c *procChild) status() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.statusErr
}

func (c *procChild) TryWait() (bool, error) {
	select {
	case <-c.done:
		if err := c.status(); err != nil {
			return false, err
		}
		return true, nil
	default:
		return false, nil
	}
}

func (c *procChild) Wait() error {
	<-c.done
	return c.status()
}

func (c *procChild) Kill() error {
	// 已经收过尸的子进程：Rust 的 Child::kill 在已有退出状态时直接 Ok；Go 的 Process.Kill 在 Windows 上对已关闭的句柄报 invalid argument。
	select {
	case <-c.done:
		return nil
	default:
	}
	if err := c.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) && !killIsBenign(err) {
		return err
	}
	return nil
}
