//go:build unix && !linux

package childguard

// becomeSubreaper 在非 Linux 的 unix 上什么也不做：这里没有 PR_SET_CHILD_SUBREAPER，孤儿仍然被过继给 init。
// macOS 上的对应做法是后续工作，见 PR 说明。
func becomeSubreaper() error { return nil }

// startOrphanReaper 在非 Linux 的 unix 上不收尸：守卫不是孤儿的收养者，没有要收的尸。
func startOrphanReaper(int) func() { return func() {} }
