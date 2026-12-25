//go:build linux

package browser

import (
	"os"
	"path/filepath"
	"syscall"
)

// chromeSandboxLacksSetuidRoot 是 linux_chrome_sandbox_lacks_setuid_root 的判定核心：属主不是 root，或者没有 setuid 位。
func chromeSandboxLacksSetuidRoot(uid, mode uint32) bool {
	return uid != 0 || mode&syscall.S_ISUID == 0
}

// LinuxChromeSandboxLacksSetuidRoot 报告 chrome 同目录的 chrome-sandbox 是否缺 root+SUID（linux_chrome_sandbox_lacks_setuid_root）。
// 用户解开的 Chrome .deb 会丢掉 chrome-sandbox 的 root+SUID，启动探测必须把它当成无特权安装，而不是就绪的运行时。
// chrome-sandbox 不存在、不是普通文件或读不到元数据时都返回 true。
func LinuxChromeSandboxLacksSetuidRoot(chrome string) bool {
	sandbox := filepath.Join(filepath.Dir(chrome), "chrome-sandbox")
	if !chromeIsFile(sandbox) {
		return true
	}
	fi, err := os.Stat(sandbox)
	if err != nil {
		return true
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return true
	}
	return chromeSandboxLacksSetuidRoot(st.Uid, uint32(st.Mode))
}

// LinuxChromeHasMisconfiguredSetuidSandbox 报告是否存在配置错误的 setuid 沙盒（linux_chrome_has_misconfigured_setuid_sandbox）。
// 发行版的 /usr/bin/google-chrome 之类包装脚本没有同目录的 chrome-sandbox；只有“有但不是 root/SUID”的才需要
// --disable-setuid-sandbox，否则 Chrome 保留打包的沙盒。
func LinuxChromeHasMisconfiguredSetuidSandbox(chrome string) bool {
	return chromeIsFile(filepath.Join(filepath.Dir(chrome), "chrome-sandbox")) && LinuxChromeSandboxLacksSetuidRoot(chrome)
}
