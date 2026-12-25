//go:build !windows

package browser

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// The cloak launch script is run by Node from TempDir, so a verbatim TempDir must reach Node as a plain script path, the same
// as the bridge entry (#1484). The fake node refuses a verbatim script path, so the run fails when the prefix is not stripped.
func TestRunCloakScriptUsesAPlainEntryPathForAVerbatimTempDir(t *testing.T) {
	work := t.TempDir()
	node := filepath.Join(work, "node")
	chromeTestWriteFile(t, node, []byte(`#!/bin/sh
case "$1" in
'\\?\'*) echo "verbatim entry path: $1" >&2; exit 3 ;;
esac
printf '{}'
`), 0o755)
	env := chromeTestEnvFor(t, node)
	env.GOOS = "windows"
	env.TempDir = `\\?\` + work
	if _, err := runCloakScript(context.Background(), env, map[string]any{}, 10*time.Second, "cloak script failed"); err != nil {
		t.Fatalf("run the cloak script from a verbatim temp dir: %v", err)
	}
}
