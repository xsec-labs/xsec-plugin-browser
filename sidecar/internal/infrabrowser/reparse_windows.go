//go:build windows

package browser

import (
	"io/fs"
	"syscall"
)

// fileAttributeReparsePoint 也覆盖 junction 和挂载点这类 Go 的 ModeSymlink 不暴露的重解析标记。
const fileAttributeReparsePoint = 0x0400

func isReparsePoint(fi fs.FileInfo) bool {
	a, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	return ok && a.FileAttributes&fileAttributeReparsePoint != 0
}
