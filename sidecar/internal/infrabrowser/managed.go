package browser

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// 这个文件是 session.rs 里托管目录清理部分的 Go 移植。浏览器的 profile 和下载目录是 xSec 拥有的临时数据：
// 清理时遇到链接或 Windows 重解析点就拒绝递归删除，不能穿出托管根。

func permissionError(format string, a ...any) error {
	return fmt.Errorf("%w: %s", fs.ErrPermission, fmt.Sprintf(format, a...))
}

func isLinkOrReparse(fi fs.FileInfo) bool {
	return fi.Mode()&fs.ModeSymlink != 0 || isReparsePoint(fi)
}

func ensureManagedDirectory(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if isLinkOrReparse(fi) || !fi.IsDir() {
		return permissionError("refusing non-private browser directory: %s", path)
	}
	return nil
}

// ensureManagedChain 检查托管根以及到 target 的每个已存在的分量，不跟随链接：在递归枚举之前抓住根被替换的情况
// （例如 storage_dir/profiles 被换成 junction）。不存在的分量到此为止。
func ensureManagedChain(root, target string) error {
	if err := ensureManagedDirectory(root); err != nil {
		return err
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("browser path is outside managed root: %s", target)
	}
	if rel == "." {
		return nil
	}
	cursor := root
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		if name == "" || name == "." || name == ".." {
			return fmt.Errorf("browser path contains non-normal component: %s", target)
		}
		cursor = filepath.Join(cursor, name)
		fi, err := os.Lstat(cursor)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if isLinkOrReparse(fi) {
			return permissionError("refusing browser path containing symlink/reparse point: %s", cursor)
		}
	}
	return nil
}

func removeManagedTreeUnder(path, managedRoot string) error {
	if err := ensureManagedChain(managedRoot, path); err != nil {
		return err
	}
	return removeManagedTreeRecursive(path)
}

// removeManagedTreeRecursive：树里的链接按目录项摘掉，不跟进（Chromium 在 macOS 上会在 profile 里建这类项）。
// 与 Rust 一致，这里连根自己是链接也按目录项摘（根的检查由 ensureManagedChain 做）。
func removeManagedTreeRecursive(path string) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if isLinkOrReparse(fi) {
		if fi.IsDir() {
			return removeDirOnly(path)
		}
		return os.Remove(path)
	}
	if fi.IsDir() {
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := removeManagedTreeRecursive(filepath.Join(path, e.Name())); err != nil {
				return err
			}
		}
		return removeDirOnly(path)
	}
	return os.Remove(path)
}

// removeDirOnly 对应 fs::remove_dir：只删空目录；Windows 上 junction 也算目录。
func removeDirOnly(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.IsDir() && !(runtime.GOOS == "windows" && isLinkOrReparse(fi)) && fi.Mode()&fs.ModeSymlink == 0 {
		return fmt.Errorf("not a directory: %s", path)
	}
	return os.Remove(path)
}

// rejectReparseAncestors 在创建后代之前拒绝祖先里有 Windows 重解析点的路径（xsec_core::reject_reparse_ancestors）。
// Unix 上是空操作：macOS 的标准布局有意包含 /var -> /private/var 这类别名。
func rejectReparseAncestors(path string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	for cursor := path; ; {
		fi, err := os.Lstat(cursor)
		switch {
		case err == nil:
			if isLinkOrReparse(fi) {
				return permissionError("path contains a Windows reparse point: %s", cursor)
			}
		case errors.Is(err, fs.ErrNotExist):
		default:
			return err
		}
		parent := filepath.Dir(cursor)
		if parent == cursor {
			return nil
		}
		cursor = parent
	}
}
