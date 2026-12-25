//go:build linux

package browser

import (
	"os"
	"path/filepath"
	"testing"
)

// Rust: linux_extracted_chrome_sandbox_without_suid_is_unprivileged
func TestLinuxExtractedChromeSandboxWithoutSuidIsUnprivileged(t *testing.T) {
	dir := t.TempDir()
	chrome := filepath.Join(dir, "google-chrome")
	sandbox := filepath.Join(dir, "chrome-sandbox")
	chromeTestWriteFile(t, chrome, nil, 0o644)
	chromeTestWriteFile(t, sandbox, nil, 0o644)
	if !LinuxChromeSandboxLacksSetuidRoot(chrome) {
		t.Fatal("sandbox without SUID must lack setuid root")
	}
	if !LinuxChromeHasMisconfiguredSetuidSandbox(chrome) {
		t.Fatal("present non-SUID sandbox is misconfigured")
	}
	if !LinuxChromeSandboxLacksSetuidRoot(filepath.Join(dir, "missing")) {
		t.Fatal("missing sibling sandbox counts as lacking setuid root")
	}

	wrapperDir := filepath.Join(dir, "usr", "bin")
	if err := os.MkdirAll(wrapperDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(wrapperDir, "google-chrome")
	chromeTestWriteFile(t, wrapper, nil, 0o644)
	if LinuxChromeHasMisconfiguredSetuidSandbox(wrapper) {
		t.Fatal("distro wrappers without a sibling chrome-sandbox must keep the packaged SUID helper")
	}
}

// Go 新增：root+SUID 的正例无法在普通用户下造出来，所以把判定核心拆成纯函数直接测。
func TestChromeSandboxLacksSetuidRootDecision(t *testing.T) {
	const suid = 0o4000
	cases := []struct {
		uid, mode uint32
		lacks     bool
	}{
		{0, 0o104755 | suid, false},
		{0, 0o100755, true},         // root 但没有 SUID
		{1000, 0o104755, true},      // SUID 但属主不是 root
		{1000, 0o100755, true},      // 都不满足
		{0, 0o100000 | suid, false}, // 只看 SUID 位，不看其余权限
	}
	for _, c := range cases {
		if got := chromeSandboxLacksSetuidRoot(c.uid, c.mode); got != c.lacks {
			t.Errorf("uid=%d mode=%o: got %v, want %v", c.uid, c.mode, got, c.lacks)
		}
	}
}

// Go 新增：真实文件系统上的 SUID 位（以 root 运行时 chown 为 root 即成立；非 root 时验证属主不对仍判缺失）。
func TestLinuxChromeSandboxRealSuidBit(t *testing.T) {
	dir := t.TempDir()
	chrome := filepath.Join(dir, "chrome")
	sandbox := filepath.Join(dir, "chrome-sandbox")
	chromeTestWriteFile(t, chrome, nil, 0o755)
	chromeTestWriteFile(t, sandbox, nil, 0o755)
	if err := os.Chmod(sandbox, os.ModeSetuid|0o755); err != nil {
		t.Fatal(err)
	}
	want := os.Geteuid() != 0 // 文件属主是当前用户：只有 root 时才满足 uid==0
	if got := LinuxChromeSandboxLacksSetuidRoot(chrome); got != want {
		t.Fatalf("euid=%d: got %v, want %v", os.Geteuid(), got, want)
	}
	if got := LinuxChromeHasMisconfiguredSetuidSandbox(chrome); got != want {
		t.Fatalf("misconfigured: got %v, want %v", got, want)
	}
}
