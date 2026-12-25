package browser

import "testing"

// PlainPath rewrites only the Windows verbatim prefix. Every other path comes back as given, and so does a verbatim path
// off Windows, where the prefix has no meaning.
func TestChromeEnvPlainPath(t *testing.T) {
	cases := []struct {
		name, goos, in, want string
	}{
		{"windows drive", "windows", `\\?\C:\Users\me\AppData\Local\Temp`, `C:\Users\me\AppData\Local\Temp`},
		{"windows drive root", "windows", `\\?\C:\`, `C:\`},
		{"windows UNC", "windows", `\\?\UNC\server\share\tmp`, `\\server\share\tmp`},
		{"windows plain drive", "windows", `C:\Users\me\Temp`, `C:\Users\me\Temp`},
		{"windows plain UNC", "windows", `\\server\share\tmp`, `\\server\share\tmp`},
		{"windows empty", "windows", ``, ``},
		{"linux keeps the prefix", "linux", `\\?\C:\Temp`, `\\?\C:\Temp`},
		{"darwin keeps the path", "darwin", `/var/folders/x`, `/var/folders/x`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := (ChromeEnv{GOOS: c.goos}).PlainPath(c.in); got != c.want {
				t.Fatalf("PlainPath(%q) on %s = %q; want %q", c.in, c.goos, got, c.want)
			}
		})
	}
}
