// Package proctree 用 ps 的父子关系找出一棵进程树的后代，是 Rust 的 process_guard::terminate_unix_process_tree 的 Go 版本。
// ACP 的 Kill（身份证明之后）与启动守卫的父死路径共用它：守卫的父进程已经没了的时候，仍要找到
// 自己 setsid 逃出了进程组的后代，组信号够不着它们。
package proctree

// Process 是快照里的一个进程。
type Process struct {
	PID  int
	PGID int
}
