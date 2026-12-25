package browser

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRemoveStoredSessionDir(t *testing.T) {
	root := t.TempDir()
	mk := func(kind, id string) string {
		t.Helper()
		d := filepath.Join(root, kind, id)
		if err := os.MkdirAll(filepath.Join(d, "nested"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "nested", "f"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return d
	}
	t.Run("removes the managed directory", func(t *testing.T) {
		d := mk("profiles", "bs-1")
		if err := RemoveStoredSessionDir(root, "bs-1", "profiles", d); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(d); !os.IsNotExist(err) {
			t.Fatalf("still there: %v", err)
		}
	})
	t.Run("missing directory is fine", func(t *testing.T) {
		if err := RemoveStoredSessionDir(root, "bs-2", "downloads", filepath.Join(root, "downloads", "bs-2")); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("rejects an unknown kind", func(t *testing.T) {
		d := mk("profiles", "bs-3")
		if err := RemoveStoredSessionDir(root, "bs-3", "cache", d); err == nil {
			t.Fatal("accepted kind cache")
		}
		if _, err := os.Lstat(d); err != nil {
			t.Fatal("removed on rejection")
		}
	})
	t.Run("rejects a name that is not the session id", func(t *testing.T) {
		d := mk("profiles", "bs-4")
		err := RemoveStoredSessionDir(root, "someone-else", "profiles", d)
		if err == nil || !strings.Contains(err.Error(), "invalid session suffix") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("rejects a directory outside the managed root", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "profiles", "bs-5")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := RemoveStoredSessionDir(root, "bs-5", "profiles", outside); err == nil {
			t.Fatal("removed a directory outside the root")
		}
		if _, err := os.Lstat(outside); err != nil {
			t.Fatal("outside directory was removed")
		}
	})
	t.Run("rejects a symlink and keeps its target", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink creation needs privileges on Windows")
		}
		target := t.TempDir()
		link := filepath.Join(root, "profiles", "bs-6")
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		err := RemoveStoredSessionDir(root, "bs-6", "profiles", link)
		if err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("err = %v", err)
		}
		if _, err := os.Lstat(target); err != nil {
			t.Fatal("link target was removed")
		}
	})
}
