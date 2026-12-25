package browser

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	infrabrowser "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/infrabrowser"
)

const (
	// browserNodeVersion is the Node runtime the packed browser bundle is built for.
	browserNodeVersion = "v22.23.2"
	hostRPCEndpointEnv = "XSEC_PLUGIN_HOST_RPC_ENDPOINT"

	defaultMaxSessions = 8
	maxSessionsLimit   = 32
	maxRuntimeFileSize = 256 << 20
	maxRuntimeTotal    = 512 << 20
)

// packedBridgeFiles are the files the packed runtime's bridge directory must carry.
var packedBridgeFiles = []string{
	"playwright_bridge.mjs",
	"cloak_launch.mjs",
	"browser_actions.mjs",
	"browser_page_commands.mjs",
	"browser_state_commands.mjs",
	"browser_storage.mjs",
	"browser_evaluate.mjs",
	"browser_console.mjs",
	"browser_transport.mjs",
}

// envLookup reads one environment variable. ok is false when the variable is unset; os.LookupEnv has this shape.
type envLookup func(key string) (string, bool)

// RuntimeConfig is the sidecar configuration, resolved once before the first request.
type RuntimeConfig struct {
	Mode             RuntimeMode
	ProfileRoot      string
	DownloadRoot     string
	UploadRoot       string
	EvidenceRoot     string
	NodePath         string
	NodeModuleRoot   string
	ChromePath       *string
	Headless         bool
	StandaloneProxy  *string
	DownloadsAllowed bool
	MaxSessions      int
}

// LoadRuntimeConfig resolves the sidecar configuration from the --mode selection and the environment. It verifies the
// packed browser runtime and creates the storage roots, and it fails before any request is served, so a broken install
// never falls back to whatever Node is on PATH.
func LoadRuntimeConfig(selected string, lookup envLookup) (RuntimeConfig, error) {
	endpoint, hasEndpoint := lookup(hostRPCEndpointEnv)
	mode, err := ResolveRuntimeMode(selected, endpoint, hasEndpoint)
	if err != nil {
		return RuntimeConfig{}, err
	}
	pluginData, err := pluginDataDir(lookup)
	if err != nil {
		return RuntimeConfig{}, err
	}
	cfg := RuntimeConfig{Mode: mode, Headless: true, DownloadsAllowed: true}
	if cfg.ProfileRoot, err = configuredDir(lookup, "XSEC_BROWSER_PROFILE_ROOT", filepath.Join(pluginData, "sessions")); err != nil {
		return RuntimeConfig{}, err
	}
	if cfg.DownloadRoot, err = configuredDir(lookup, "XSEC_BROWSER_DOWNLOAD_ROOT", filepath.Join(pluginData, "downloads")); err != nil {
		return RuntimeConfig{}, err
	}
	if cfg.UploadRoot, err = configuredDir(lookup, "XSEC_BROWSER_UPLOAD_ROOT", filepath.Join(pluginData, "uploads")); err != nil {
		return RuntimeConfig{}, err
	}
	if cfg.EvidenceRoot, err = configuredDir(lookup, "XSEC_BROWSER_EVIDENCE_ROOT", filepath.Join(pluginData, "evidence")); err != nil {
		return RuntimeConfig{}, err
	}
	if value, ok := lookup("XSEC_BROWSER_CHROME_PATH"); ok {
		cfg.ChromePath = &value
	}
	pluginRoot, ok := lookup("PLUGIN_ROOT")
	if !ok {
		return RuntimeConfig{}, errors.New("PLUGIN_ROOT is required for the packed browser runtime")
	}
	platform, err := packedPlatform()
	if err != nil {
		return RuntimeConfig{}, err
	}
	cfg.NodePath = filepath.Join(pluginRoot, "runtime", "node", platform, nodeFilename())
	cfg.NodeModuleRoot = filepath.Join(pluginRoot, "runtime")
	if err := requireRegularFile(cfg.NodePath, "packed browser Node runtime"); err != nil {
		return RuntimeConfig{}, err
	}
	if err := requireRegularDirectory(filepath.Join(cfg.NodeModuleRoot, "node_modules", "playwright-core"), "packed playwright-core runtime"); err != nil {
		return RuntimeConfig{}, err
	}
	if err := requireRegularDirectory(filepath.Join(cfg.NodeModuleRoot, "node_modules", "cloakbrowser"), "packed cloakbrowser runtime"); err != nil {
		return RuntimeConfig{}, err
	}
	if err := verifyPackedRuntime(cfg.NodeModuleRoot, platform); err != nil {
		return RuntimeConfig{}, err
	}
	for _, name := range packedBridgeFiles {
		if err := requireRegularFile(filepath.Join(cfg.NodeModuleRoot, "bridge", name), "packed browser bridge"); err != nil {
			return RuntimeConfig{}, fmt.Errorf("verify packed browser bridge %s: %w", name, err)
		}
	}
	if cfg.Headless, err = envBool(lookup, "XSEC_BROWSER_HEADLESS", true); err != nil {
		return RuntimeConfig{}, err
	}
	if cfg.StandaloneProxy, err = standaloneProxyFromEnv(lookup); err != nil {
		return RuntimeConfig{}, err
	}
	if err := requireStrictTLSPolicy(lookup); err != nil {
		return RuntimeConfig{}, err
	}
	if cfg.DownloadsAllowed, err = downloadPolicyFromEnv(lookup); err != nil {
		return RuntimeConfig{}, err
	}
	if cfg.MaxSessions, err = maxSessionsFromEnv(lookup); err != nil {
		return RuntimeConfig{}, err
	}
	roots := []struct{ path, label string }{
		{cfg.ProfileRoot, "browser profile root"},
		{cfg.DownloadRoot, "browser download root"},
		{cfg.UploadRoot, "browser upload root"},
		{cfg.EvidenceRoot, "browser evidence root"},
	}
	for _, root := range roots {
		if err := infrabrowser.RejectReparseAncestors(root.path); err != nil {
			return RuntimeConfig{}, fmt.Errorf("validate %s: %w", root.label, err)
		}
		if err := os.MkdirAll(root.path, 0o700); err != nil {
			return RuntimeConfig{}, fmt.Errorf("create %s: %w", root.label, err)
		}
		if err := requireRegularDirectory(root.path, root.label); err != nil {
			return RuntimeConfig{}, err
		}
	}
	return cfg, nil
}

func pluginDataDir(lookup envLookup) (string, error) {
	value, ok := lookup("PLUGIN_DATA")
	if !ok {
		return "", errors.New("PLUGIN_DATA is required for browser MCP")
	}
	if value == "" || !filepath.IsAbs(value) {
		return "", errors.New("PLUGIN_DATA must be an absolute non-empty path")
	}
	return value, nil
}

func configuredDir(lookup envLookup, name, fallback string) (string, error) {
	value, ok := lookup(name)
	if !ok {
		return fallback, nil
	}
	if !filepath.IsAbs(value) {
		return "", fmt.Errorf("%s must be an absolute path", name)
	}
	return value, nil
}

// envBool reads a strict true or false. Anything else is an error, so a typo never silently changes headless mode.
func envBool(lookup envLookup, name string, def bool) (bool, error) {
	value, ok := lookup(name)
	if !ok {
		return def, nil
	}
	switch value {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, fmt.Errorf("%s must be true or false", name)
}

// standaloneProxyFromEnv accepts an opt-in proxy for the standalone runtime only. Credentials are refused: the Desktop
// lease is the only place proxy credentials exist.
func standaloneProxyFromEnv(lookup envLookup) (*string, error) {
	value, ok := lookup("XSEC_BROWSER_PROXY")
	if !ok {
		return nil, nil
	}
	proxy, err := url.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("parse XSEC_BROWSER_PROXY: %w", err)
	}
	username, hasPassword := "", false
	if proxy.User != nil {
		username = proxy.User.Username()
		_, hasPassword = proxy.User.Password()
	}
	if (proxy.Scheme != "http" && proxy.Scheme != "https") || proxy.Hostname() == "" ||
		username != "" || hasPassword ||
		(proxy.Path != "" && proxy.Path != "/") || proxy.RawQuery != "" || proxy.ForceQuery || proxy.Fragment != "" {
		return nil, errors.New("XSEC_BROWSER_PROXY must be an HTTP(S) proxy URL with a host and without credentials, path, query, or fragment")
	}
	return &value, nil
}

// requireStrictTLSPolicy refuses any TLS mode but strict. An unsupported policy is a startup error, never a silent
// browser-wide certificate bypass.
func requireStrictTLSPolicy(lookup envLookup) error {
	value, ok := lookup("XSEC_BROWSER_TLS_POLICY")
	if !ok || value == "strict" {
		return nil
	}
	return errors.New("XSEC_BROWSER_TLS_POLICY must be strict")
}

func downloadPolicyFromEnv(lookup envLookup) (bool, error) {
	value, ok := lookup("XSEC_BROWSER_DOWNLOAD_POLICY")
	if !ok || value == "allow" {
		return true, nil
	}
	if value == "deny" {
		return false, nil
	}
	return false, errors.New("XSEC_BROWSER_DOWNLOAD_POLICY must be allow or deny")
}

func maxSessionsFromEnv(lookup envLookup) (int, error) {
	value, ok := lookup("XSEC_BROWSER_MAX_SESSIONS")
	if !ok {
		return defaultMaxSessions, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("parse XSEC_BROWSER_MAX_SESSIONS: %w", err)
	}
	if parsed < 1 || parsed > maxSessionsLimit {
		return 0, fmt.Errorf("XSEC_BROWSER_MAX_SESSIONS must be between 1 and %d", maxSessionsLimit)
	}
	return parsed, nil
}

// packedPlatform names the packed runtime directory for this build.
func packedPlatform() (string, error) {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "darwin/arm64":
		return "macos-arm64", nil
	case "linux/amd64":
		return "linux-x86_64", nil
	case "windows/amd64":
		return "windows-x86_64", nil
	}
	return "", fmt.Errorf("unsupported packed browser runtime platform: %s/%s", runtime.GOOS, runtime.GOARCH)
}

func nodeFilename() string {
	if runtime.GOOS == "windows" {
		return "node.exe"
	}
	return "node"
}

// packedRuntimeManifest is the packager's manifest. Unknown fields are refused, as the Rust sidecar did.
type packedRuntimeManifest struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Platform      string              `json:"platform"`
	NodeVersion   string              `json:"nodeVersion"`
	Files         []packedRuntimeFile `json:"files"`
}

type packedRuntimeFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   uint64 `json:"size"`
}

// VerifyPackedRuntime checks the packed runtime under runtimeRoot for this platform against its manifest. The Host runs
// it before it borrows the plugin's Node and node_modules to launch Chrome itself, so that path accepts exactly what
// the sidecar's own start accepts.
func VerifyPackedRuntime(runtimeRoot string) error {
	platform, err := packedPlatform()
	if err != nil {
		return err
	}
	return verifyPackedRuntime(runtimeRoot, platform)
}

// verifyPackedRuntime checks the packed runtime against its manifest: the exact file set, sizes and digests, the Node
// version file, and the Node executable's own version report.
func verifyPackedRuntime(runtimeRoot, platform string) error {
	manifestPath := filepath.Join(runtimeRoot, "manifest.json")
	if err := requireRegularFile(manifestPath, "packed browser runtime manifest"); err != nil {
		return err
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("read packed browser runtime manifest: %w", err)
	}
	var manifest packedRuntimeManifest
	if err := decodeStrict(raw, &manifest); err != nil {
		return fmt.Errorf("parse packed browser runtime manifest: %w", err)
	}
	if manifest.SchemaVersion != 1 || manifest.Platform != platform || manifest.NodeVersion != browserNodeVersion || len(manifest.Files) == 0 {
		return errors.New("packed browser runtime manifest is incompatible with this platform")
	}
	expected := map[string]packedRuntimeFile{}
	for _, entry := range manifest.Files {
		relative, err := checkedRuntimeRelativePath(entry.Path)
		if err != nil {
			return err
		}
		if entry.Size == 0 || entry.Size > maxRuntimeFileSize || len(entry.SHA256) != 64 {
			return errors.New("packed browser runtime manifest has an invalid file record")
		}
		if !isLowerHex(entry.SHA256) {
			return errors.New("packed browser runtime manifest has a non-canonical SHA-256")
		}
		if _, dup := expected[relative]; dup {
			return errors.New("packed browser runtime manifest has duplicate paths")
		}
		expected[relative] = entry
	}
	actual := map[string]fs.FileInfo{}
	var total uint64
	if err := collectPackedRuntimeFiles(runtimeRoot, runtimeRoot, actual, &total); err != nil {
		return err
	}
	if len(actual) != len(expected) {
		return errors.New("packed browser runtime files do not match its manifest")
	}
	for relative, info := range actual {
		entry, ok := expected[relative]
		if !ok {
			return errors.New("packed browser runtime files do not match its manifest")
		}
		if uint64(info.Size()) != entry.Size {
			return errors.New("packed browser runtime file size does not match manifest")
		}
		data, err := os.ReadFile(filepath.Join(runtimeRoot, filepath.FromSlash(relative)))
		if err != nil {
			return fmt.Errorf("read packed browser runtime file %s: %w", relative, err)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != entry.SHA256 {
			return errors.New("packed browser runtime file digest does not match manifest")
		}
	}
	version, err := os.ReadFile(filepath.Join(runtimeRoot, "node-version.txt"))
	if err != nil {
		return fmt.Errorf("read packed browser Node version: %w", err)
	}
	if strings.TrimSpace(string(version)) != browserNodeVersion {
		return errors.New("packed browser Node version file does not match the runtime contract")
	}
	nodePath := filepath.Join(runtimeRoot, "node", platform, nodeFilename())
	output, err := exec.Command(nodePath, "--version").Output()
	if err != nil {
		return fmt.Errorf("start packed browser Node at %s: %w", nodePath, err)
	}
	if strings.TrimSpace(string(output)) != browserNodeVersion {
		return errors.New("packed browser Node executable failed its version check")
	}
	return nil
}

// checkedRuntimeRelativePath accepts only canonical, relative, forward-slash paths that stay inside the runtime.
func checkedRuntimeRelativePath(value string) (string, error) {
	if value == "" || strings.Contains(value, `\`) || filepath.IsAbs(value) || strings.HasPrefix(value, "/") || filepath.VolumeName(value) != "" {
		return "", errors.New("packed browser runtime manifest contains an unsafe path")
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." {
			return "", errors.New("packed browser runtime manifest contains an unsafe path")
		}
	}
	if value == "manifest.json" {
		return "", errors.New("packed browser runtime manifest contains a non-canonical path")
	}
	return value, nil
}

// collectPackedRuntimeFiles walks the runtime. Symbolic links and anything that is not a regular file are refused.
func collectPackedRuntimeFiles(runtimeRoot, directory string, files map[string]fs.FileInfo, total *uint64) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("read %s: %w", directory, err)
	}
	for _, entry := range entries {
		full := filepath.Join(directory, entry.Name())
		info, err := os.Lstat(full)
		if err != nil {
			return fmt.Errorf("inspect packed browser runtime %s: %w", full, err)
		}
		mode := info.Mode()
		if mode&fs.ModeSymlink != 0 {
			return errors.New("packed browser runtime must not contain symbolic links")
		}
		if info.IsDir() {
			if err := collectPackedRuntimeFiles(runtimeRoot, full, files, total); err != nil {
				return err
			}
			continue
		}
		if !mode.IsRegular() {
			return errors.New("packed browser runtime must only contain regular files")
		}
		rel, err := filepath.Rel(runtimeRoot, full)
		if err != nil {
			return fmt.Errorf("derive packed browser runtime relative path: %w", err)
		}
		rel = filepath.ToSlash(rel)
		if rel == "manifest.json" {
			continue
		}
		if info.Size() == 0 || info.Size() > maxRuntimeFileSize {
			return errors.New("packed browser runtime file is outside size limits")
		}
		*total += uint64(info.Size())
		if *total > maxRuntimeTotal {
			return errors.New("packed browser runtime exceeds total size limit")
		}
		if _, dup := files[rel]; dup {
			return errors.New("packed browser runtime contains duplicate paths")
		}
		files[rel] = info
	}
	return nil
}

// decodeStrict decodes one JSON document, refusing unknown fields and trailing data.
func decodeStrict(raw []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data after JSON document")
	}
	return nil
}

func isLowerHex(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// requireRegularFile refuses a missing path, a directory, or a symbolic link.
func requireRegularFile(path, label string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect %s: %s: %w", label, path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s must be a regular file", label)
	}
	return nil
}

// requireRegularDirectory refuses a missing path, a file, or a symbolic link to a directory.
func requireRegularDirectory(path, label string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect %s: %s: %w", label, path, err)
	}
	if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s must be a real directory", label)
	}
	return nil
}
