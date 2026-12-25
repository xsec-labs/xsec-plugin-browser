package browser

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/childguard"
)

// LaunchGuard 把长期运行的子进程包进桌面可执行文件自带的受保护启动器：启动器在 exec 之前等一个“门”文件，
// 桌面进程意外终止时它负责收拾后代（xsec_core::process_guard::guard_child_launch）。
// Launcher 为空表示不包。启动器本身（--xsec-agent-launcher 模式）属于 cmd/xsec 的接线，不在 E-05c 范围。
type LaunchGuard struct {
	Launcher string
}

// Wrap 返回要真正执行的程序与参数，以及门文件的路径（不包时为空）。守卫的参数由 childguard.Argv 拼出，
// 其中带上本进程的 pid，守卫据此判断父进程是否还在。
func (g LaunchGuard) Wrap(program string, args []string, gateDir string) (string, []string, string, error) {
	if g.Launcher == "" {
		return program, args, "", nil
	}
	if err := os.MkdirAll(gateDir, 0o777); err != nil {
		return "", nil, "", fmt.Errorf("create child launch gate directory: %w", err)
	}
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", nil, "", err
	}
	gate := filepath.Join(gateDir, ".xsec-child-launch-"+base64.RawURLEncoding.EncodeToString(b[:])+".gate")
	return g.Launcher, childguard.Argv(gate, os.Getpid(), program, args), gate, nil
}

// gateLifetime 是放行后门文件保留多久：启动器可能还没来得及看到它。
var gateLifetime = 60 * time.Second

// releaseLaunchGate 放行启动器：写出门文件，一段时间后清掉。gate 为空什么都不做。
func releaseLaunchGate(gate string) error {
	if gate == "" {
		return nil
	}
	if err := os.WriteFile(gate, nil, 0o666); err != nil {
		return fmt.Errorf("release child launch gate %s: %w", gate, err)
	}
	time.AfterFunc(gateLifetime, func() { _ = os.Remove(gate) })
	return nil
}

// cleanupLaunchGate 撤掉没放行的门文件。
func cleanupLaunchGate(gate string) {
	if gate != "" {
		if err := os.Remove(gate); err != nil && !errors.Is(err, os.ErrNotExist) {
			_ = err
		}
	}
}
