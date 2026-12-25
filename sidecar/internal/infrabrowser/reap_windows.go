//go:build windows

package browser

// TerminateVerifiedProcess 在 Windows 上什么也不做：每个 Chrome 和 mitmdump 都在带 KILL_ON_JOB_CLOSE 的私有 Job Object 里，
// 应用崩溃之后不需要按 PID 终止，避免 PID 复用误杀（Rust 同样不编译这条路径）。
func TerminateVerifiedProcess(int64, []string) {}
