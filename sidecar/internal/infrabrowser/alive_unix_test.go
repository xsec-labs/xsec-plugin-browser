//go:build !windows

package browser

import (
	"fmt"
	"syscall"
	"testing"
)

// TestAliveFromSignalErr 覆盖 kill(pid, 0) 的每类结果。测试常以 root 运行，真实探测拿不到 EPERM，所以直接喂错误。
func TestAliveFromSignalErr(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, true},
		{"ESRCH", syscall.ESRCH, false},
		{"wrapped ESRCH", fmt.Errorf("probe: %w", syscall.ESRCH), false},
		{"EPERM", syscall.EPERM, true},
		{"EINVAL", syscall.EINVAL, true},
	}
	for _, tc := range cases {
		if got := aliveFromSignalErr(tc.err); got != tc.want {
			t.Errorf("aliveFromSignalErr(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}
