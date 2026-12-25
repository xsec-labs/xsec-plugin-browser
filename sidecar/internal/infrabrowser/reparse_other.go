//go:build !windows

package browser

import "io/fs"

// isReparsePoint：只有 Windows 有重解析点；Unix 上的链接已经由 ModeSymlink 覆盖。
func isReparsePoint(fs.FileInfo) bool { return false }
