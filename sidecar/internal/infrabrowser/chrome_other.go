//go:build !linux

package browser

// LinuxChromeHasMisconfiguredSetuidSandbox 在非 Linux 上恒为 false：Rust 里这个函数只在 #[cfg(target_os = "linux")] 下存在，
// 这里提供无操作版本，让各平台共用的调用方（session.go 启动浏览器前的检查）在所有目标上都能编译。
func LinuxChromeHasMisconfiguredSetuidSandbox(string) bool { return false }
