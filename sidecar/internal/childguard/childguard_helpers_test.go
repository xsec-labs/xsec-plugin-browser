package childguard

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// 端到端测试的环境变量：守卫的父进程需要门文件的路径，以及记录各个 pid 的目录。各平台的端到端测试共用。
const (
	envGate = "XSEC_CHILDGUARD_TEST_GATE"
	envDir  = "XSEC_CHILDGUARD_TEST_DIR"
)

// writePID 原子地写下 pid（先写临时文件再改名），测试据此读到完整的数字。
func writePID(dir, name string, pid int) {
	path := filepath.Join(dir, name+".pid")
	if err := os.WriteFile(path+".tmp", []byte(strconv.Itoa(pid)), 0o600); err != nil {
		os.Exit(5)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		os.Exit(5)
	}
}

// envWith 返回当前环境，其中 kv 的键换成新的值，其余不变。
func envWith(kv map[string]string) []string {
	var env []string
	for _, e := range os.Environ() {
		key, _, _ := bytes.Cut([]byte(e), []byte("="))
		if _, replaced := kv[string(key)]; !replaced {
			env = append(env, e)
		}
	}
	for k, v := range kv {
		env = append(env, k+"="+v)
	}
	return env
}

func waitPID(t *testing.T, dir, name string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if data, err := os.ReadFile(filepath.Join(dir, name+".pid")); err == nil {
			if pid, err := strconv.Atoi(string(data)); err == nil {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s.pid 没有出现", name)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitGone 等进程消失。gone 的判断各平台不同，见对应的测试文件。
func waitGone(t *testing.T, what string, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !gone(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("%s（pid %d）还活着", what, pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
