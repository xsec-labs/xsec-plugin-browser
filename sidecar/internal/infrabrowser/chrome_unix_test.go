//go:build !windows

package browser

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 这些测试用 /bin/sh 写的假 chrome / 假 node 走真实的进程边界；脚本只用 shell 内建命令，所以空环境也能跑。

// Go 新增：chrome_version。
func TestChromeVersion(t *testing.T) {
	dir := t.TempDir()
	fake := func(name, body string) string {
		p := filepath.Join(dir, name)
		chromeTestWriteFile(t, p, []byte("#!/bin/sh\n"+body), 0o755)
		return p
	}
	env := ChromeEnv{GOOS: "linux"}
	ctx := context.Background()

	ok := fake("ok", "printf 'Google Chrome 126.0.6478.55 \\n\\n'\n")
	if v, found := ChromeVersion(ctx, env, ok); !found || v != "Google Chrome 126.0.6478.55" {
		t.Fatalf("trimmed version: %q %v", v, found)
	}
	// 与 Rust 一样不看退出码，只看 stdout。
	failing := fake("failing", "printf 'Chromium 1.2'\nexit 3\n")
	if v, found := ChromeVersion(ctx, env, failing); !found || v != "Chromium 1.2" {
		t.Fatalf("non-zero exit still reports stdout: %q %v", v, found)
	}
	if _, found := ChromeVersion(ctx, env, fake("empty", "printf '  \\n'\n")); found {
		t.Fatal("blank output is none")
	}
	if _, found := ChromeVersion(ctx, env, fake("stderr-only", "printf 'x' >&2\n")); found {
		t.Fatal("stderr is ignored")
	}
	if _, found := ChromeVersion(ctx, env, filepath.Join(dir, "missing")); found {
		t.Fatal("missing binary is none")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, found := ChromeVersion(cancelled, env, ok); found {
		t.Fatal("cancelled context is none")
	}
}

func chromeTestEnvFor(t *testing.T, node string, extra ...string) ChromeEnv {
	t.Helper()
	return ChromeEnv{
		GOOS:    "linux",
		TempDir: t.TempDir(),
		Env:     extra,
		LookupEnv: func(k string) (string, bool) {
			if k == "XSEC_BROWSER_NODE_PATH" {
				return node, true
			}
			return "", false
		},
	}
}

// Go 新增：cloakbrowser_launch_config 的进程边界——参数形态、写出的脚本、工作目录、环境隔离、解析结果。
func TestCloakbrowserLaunchConfig(t *testing.T) {
	work := t.TempDir()
	capture := filepath.Join(work, "capture")
	node := filepath.Join(work, "node")
	// $1 是脚本路径，$2 是 JSON。把它们和 pwd、环境变量记下来，再按 stdout 输出启动配置。
	chromeTestWriteFile(t, node, []byte(`#!/bin/sh
{
  printf 'script=%s\n' "$1"
  printf 'json=%s\n' "$2"
  printf 'pwd=%s\n' "$(pwd)"
  printf 'root=%s\n' "$XSEC_NODE_MODULE_ROOT"
  printf 'leak=%s\n' "$XSEC_TEST_LEAK"
  printf 'marker=%s\n' "$XSEC_TEST_MARKER"
} > "$CAPTURE"
printf '{"executablePath":"/opt/cloak/chrome","args":["--a","--b=c"],"env":{"CLOAK":"1"}}'
`), 0o755)

	moduleRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(moduleRoot, "node_modules", "cloakbrowser"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XSEC_TEST_LEAK", "from-process-env") // 进程环境不能漏进子进程
	env := chromeTestEnvFor(t, node, "CAPTURE="+capture, "XSEC_TEST_MARKER=explicit")
	baseLookup := env.LookupEnv
	env.LookupEnv = func(k string) (string, bool) {
		if k == "XSEC_NODE_MODULE_ROOT" {
			return moduleRoot, true
		}
		return baseLookup(k)
	}

	cfg, err := CloakbrowserLaunchConfig(context.Background(), env, []string{"--proxy-bypass-list=<-loopback>", "--x"}, true)
	if err != nil {
		t.Fatal(err)
	}
	want := BrowserLaunchConfig{Path: "/opt/cloak/chrome", Label: "CloakBrowser Chromium", Args: []string{"--a", "--b=c"}, Env: map[string]string{"CLOAK": "1"}}
	if !reflect.DeepEqual(cfg, want) {
		t.Fatalf("config: %+v", cfg)
	}
	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	script := filepath.Join(env.TempDir, "xsec-cloakbrowser-launch-"+strconv.Itoa(os.Getpid())+".mjs")
	for _, line := range []string{
		"script=" + script,
		`json={"args":["--proxy-bypass-list=<-loopback>","--x"],"headless":true}`,
		"root=" + moduleRoot,
		"leak=",
		"marker=explicit",
	} {
		if !strings.Contains(got, line+"\n") {
			t.Errorf("capture lacks %q:\n%s", line, got)
		}
	}
	if pwd := chromeCaptureValue(got, "pwd"); pwd == "" {
		t.Errorf("pwd missing:\n%s", got)
	} else if a, _ := filepath.EvalSymlinks(pwd); a != mustEval(t, moduleRoot) {
		t.Errorf("working directory = %q, want module root %q", pwd, moduleRoot)
	}
	written, err := os.ReadFile(script)
	if err != nil {
		t.Fatalf("launch script must be left in TempDir like Rust: %v", err)
	}
	if string(written) != CloakLaunchScript() {
		t.Error("written script differs from the embedded copy")
	}

	// 退出码非零：stderr 去空白后原样返回；没有 stderr 则是固定文案；不能当 JSON 解析。
	failNode := filepath.Join(work, "node-fail")
	chromeTestWriteFile(t, failNode, []byte("#!/bin/sh\nprintf '  boom: no cloakbrowser \\n' >&2\nprintf '{}'\nexit 1\n"), 0o755)
	if _, err := CloakbrowserLaunchConfig(context.Background(), chromeTestEnvFor(t, failNode), nil, false); err == nil || err.Error() != "boom: no cloakbrowser" {
		t.Fatalf("stderr error: %v", err)
	}
	silentNode := filepath.Join(work, "node-silent")
	chromeTestWriteFile(t, silentNode, []byte("#!/bin/sh\nexit 2\n"), 0o755)
	if _, err := CloakbrowserLaunchConfig(context.Background(), chromeTestEnvFor(t, silentNode), nil, false); err == nil || err.Error() != "cloakbrowser launch config failed" {
		t.Fatalf("silent failure: %v", err)
	}
	// 退出 0 但输出不合规：解析错误。
	badNode := filepath.Join(work, "node-bad")
	chromeTestWriteFile(t, badNode, []byte("#!/bin/sh\nprintf 'not json'\n"), 0o755)
	if _, err := CloakbrowserLaunchConfig(context.Background(), chromeTestEnvFor(t, badNode), nil, false); err == nil {
		t.Fatal("garbage stdout must be an error")
	}
	// 没有 node：沿用 node_binary 的错误。
	if _, err := CloakbrowserLaunchConfig(context.Background(), ChromeEnv{GOOS: "linux", TempDir: t.TempDir()}, nil, false); err == nil || err.Error() != "node executable not found" {
		t.Fatalf("no node: %v", err)
	}
	// 打包桥目录给了坏脚本：在运行 node 之前就失败。
	e := chromeTestEnvFor(t, node, "CAPTURE="+filepath.Join(work, "never"))
	e.LookupEnv = func(k string) (string, bool) {
		if k == "XSEC_BROWSER_BRIDGE_ROOT" {
			return filepath.Join(work, "no-such-bridge"), true
		}
		return chromeTestEnvFor(t, node).LookupEnv(k)
	}
	if _, err := CloakbrowserLaunchConfig(context.Background(), e, nil, false); err == nil || !strings.HasPrefix(err.Error(), "packed browser bridge cloak_launch.mjs is unavailable") {
		t.Fatalf("bridge root error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "never")); err == nil {
		t.Fatal("node must not run after a bridge resolution failure")
	}
}

// Go 新增：超时来自调用方的截止时间。
func TestCloakbrowserLaunchConfigHonoursContext(t *testing.T) {
	work := t.TempDir()
	node := filepath.Join(work, "node")
	chromeTestWriteFile(t, node, []byte("#!/bin/sh\nwhile :; do :; done\n"), 0o755)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := CloakbrowserLaunchConfig(ctx, chromeTestEnvFor(t, node), nil, true); err == nil {
		t.Fatal("expected an error when the context expires")
	}
	if time.Since(start) > 20*time.Second {
		t.Fatal("did not stop at the deadline")
	}
}

func chromeCaptureValue(capture, key string) string {
	for _, line := range strings.Split(capture, "\n") {
		if v, ok := strings.CutPrefix(line, key+"="); ok {
			return v
		}
	}
	return ""
}

func mustEval(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
