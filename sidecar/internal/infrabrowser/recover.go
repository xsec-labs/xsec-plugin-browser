package browser

import (
	"fmt"
	"os"
	"path/filepath"
)

// 这个文件是 state.rs 里启动时回收上一次生命周期遗留的浏览器会话目录的 Go 移植（remove_stored_session_dir）。

// RemoveStoredSessionDir 删除库里记着的某个会话的 profile 或下载目录（kind 是 "profiles" 或 "downloads"）。
// 只删托管根 browserRoot/kind 下、名字恰好是会话 ID 的目录；是链接、含链接、在托管根之外都拒绝。
func RemoveStoredSessionDir(browserRoot, sessionID, kind, stored string) error {
	if kind != "profiles" && kind != "downloads" {
		return fmt.Errorf("invalid browser session directory kind")
	}
	if _, err := os.Lstat(stored); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("inspect stored browser directory: %w", err)
	}
	fi, _ := os.Lstat(stored)
	if isLinkOrReparse(fi) {
		return fmt.Errorf("refusing to remove browser directory that is a symlink/reparse point")
	}
	if filepath.Base(stored) != sessionID {
		return fmt.Errorf("refusing to remove browser directory with invalid session suffix")
	}
	allowed := filepath.Join(browserRoot, kind)
	// 先检查托管根自己：被换成链接的根不能被 EvalSymlinks 跟进去之后看起来像合法路径。
	if err := ensureManagedChain(browserRoot, allowed); err != nil {
		return err
	}
	if err := ensureManagedDirectory(allowed); err != nil {
		return err
	}
	allowedResolved, err := filepath.EvalSymlinks(allowed)
	if err != nil {
		return fmt.Errorf("resolve allowed browser directory: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(stored)
	if err != nil {
		return fmt.Errorf("resolve stored browser directory: %w", err)
	}
	if filepath.Dir(resolved) != allowedResolved || resolved == allowedResolved {
		return fmt.Errorf("refusing to remove browser directory outside xSec root")
	}
	return removeManagedTreeUnder(resolved, allowedResolved)
}
