//go:build windows

package browser

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// createNoWindow 是 CREATE_NO_WINDOW：后台命令不弹控制台窗口，输出重定向照常。
const createNoWindow = 0x08000000

func setLaunchAttrs(cmd *exec.Cmd, _ bool) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

func terminateProcessGroup(int) {}
func killProcessGroup(int)      {}
func terminateProcessTree(int)  {}

// processJob 是子进程所在的 Job Object（KILL_ON_JOB_CLOSE）：Child::kill 在 Windows 上只终止直接子进程，
// 会留下 Python 孙进程；Job 把整棵树收进来，句柄关闭时兜底全部终止。
type processJob struct{ handle windows.Handle }

func newProcessJob(pid int) (*processJob, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("创建 Chrome Job Object 失败: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return nil, fmt.Errorf("配置 Chrome Job Object 失败: %w", err)
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		windows.CloseHandle(job)
		return nil, fmt.Errorf("打开 Chrome 进程句柄失败: %w", err)
	}
	err = windows.AssignProcessToJobObject(job, process)
	windows.CloseHandle(process)
	if err != nil {
		windows.CloseHandle(job)
		return nil, fmt.Errorf("将 Chrome 加入 Job Object 失败: %w", err)
	}
	return &processJob{handle: job}, nil
}

func (j *processJob) terminate() error {
	if j == nil {
		return nil
	}
	return windows.TerminateJobObject(j.handle, 1)
}

func (j *processJob) close() {
	if j != nil {
		windows.CloseHandle(j.handle)
	}
}

// killIsBenign 对应 Rust std 的 Child::kill 在 Windows 上的行为：TerminateProcess 对一个已经在被终止的进程
// （例如刚被 TerminateJobObject 异步终止、TryWait 还看不到退出）返回 ERROR_ACCESS_DENIED，std 把它当成功。
// Go 的 os.Process.Kill 不做这个映射，不处理的话 CloseChecked 在 Windows 上每次都会报 “TerminateProcess: Access is denied.”。
func killIsBenign(err error) bool { return errors.Is(err, windows.ERROR_ACCESS_DENIED) }
