// Package install provisions the external binaries that voie's local
// gateways need. Nothing is downloaded unless the user asks for a provider.
package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// githubAPIBase and maxArchiveBytes are overridable in tests.
var githubAPIBase = "https://api.github.com"

var maxArchiveBytes = 128 << 20

// Runner executes an external command. Injected in tests.
type Runner func(name string, args ...string) error

type release struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// BinaryDir is where downloaded and npm-installed executables are stored.
func BinaryDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "voie", "bin")
}

// KiroBridgeDir is where the official-CLI ACP bridge is cloned.
func KiroBridgeDir() string {
	return kiroBridgeDir()
}

func kiroBridgeDir() string {
	if dir := os.Getenv("KIRO_GATEWAY_DIR"); dir != "" {
		return dir
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(configDir, "voie", "gateways", "kiro-gateway")
}

// BinaryPath returns an already-installed binary for the provider, if any.
func BinaryPath(provider string) string {
	name := binaryName(provider)
	if name == "" {
		return ""
	}
	for _, path := range []string{
		filepath.Join(BinaryDir(), name),
		filepath.Join(BinaryDir(), "node_modules", ".bin", name),
	} {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	return ""
}

// Ensure returns an existing binary path, or installs the provider's toolchain.
func Ensure(ctx context.Context, provider string) (string, error) {
	if path, err := exec.LookPath(binaryName(provider)); err == nil {
		return path, nil
	}
	return Install(ctx, provider, nil)
}

func binaryName(provider string) string {
	switch provider {
	case "antigravity":
		return "CLIProxyAPI"
	case "cline":
		return "cline"
	case "kiro":
		return "kiro-cli"
	case "codebuddy":
		return "codebuddy"
	case "minimax-code":
		return "mcode"
	case "devin":
		return "devin"
	case "qoder":
		return "qoder"
	case "copilot-cli":
		return "copilot"
	case "cursor":
		return "agent"
	case "hermes":
		return "hermes"
	default:
		return ""
	}
}

// Install provisions the tool and returns the absolute path to use when
// spawning it. runner is optional; nil uses os/exec.
func Install(ctx context.Context, provider string, runner Runner) (string, error) {
	dir := BinaryDir()
	if dir == "" {
		return "", fmt.Errorf("cannot resolve user config directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if runner == nil {
		runner = func(name string, args ...string) error {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Stdout = io.Discard
			cmd.Stderr = io.Discard
			return cmd.Run()
		}
	}
	switch provider {
	case "antigravity":
		return installGitHubRelease(ctx, dir, "router-for-me/CLIProxyAPI", "CLIProxyAPI")
	case "cline":
		if err := runner("npm", "install", "--prefix", dir, "cline"); err != nil {
			return "", fmt.Errorf("install cline via npm: %w", err)
		}
		return filepath.Join(dir, "node_modules", ".bin", "cline"), nil
	case "codebuddy":
		if err := runner("npm", "install", "--prefix", dir, "@tencent-ai/codebuddy-code"); err != nil {
			return "", fmt.Errorf("install codebuddy CLI: %w", err)
		}
		return filepath.Join(dir, "node_modules", ".bin", "codebuddy"), nil
	case "minimax-code":
		if err := runner("npm", "install", "--prefix", dir, "@minimax-ai/code"); err != nil {
			return "", fmt.Errorf("install minimax code CLI: %w", err)
		}
		return filepath.Join(dir, "node_modules", ".bin", "mcode"), nil
	case "devin":
		if err := runner("npm", "install", "--prefix", dir, "@cognition-ai/devin"); err != nil {
			return "", fmt.Errorf("install devin CLI: %w", err)
		}
		return filepath.Join(dir, "node_modules", ".bin", "devin"), nil
	case "qoder":
		if err := runner("npm", "install", "--prefix", dir, "@qoder/cli"); err != nil {
			return "", fmt.Errorf("install qoder CLI: %w", err)
		}
		return filepath.Join(dir, "node_modules", ".bin", "qoder"), nil
	case "copilot-cli":
		if err := runner("npm", "install", "--prefix", dir, "@github/copilot-cli"); err != nil {
			return "", fmt.Errorf("install copilot CLI: %w", err)
		}
		return filepath.Join(dir, "node_modules", ".bin", "copilot"), nil
	case "cursor":
		if err := runner("npm", "install", "--prefix", dir, "@cursor/agent"); err != nil {
			return "", fmt.Errorf("install cursor agent CLI: %w", err)
		}
		return filepath.Join(dir, "node_modules", ".bin", "agent"), nil
	case "hermes":
		return "", fmt.Errorf("install Hermes Agent with its official installer (https://hermes-agent.nousresearch.com/docs/getting-started/quickstart), then re-run voie connect hermes")
	case "kiro":
		if err := runner("npm", "install", "--prefix", dir, "kiro-cli"); err != nil {
			return "", fmt.Errorf("install kiro-cli via npm: %w", err)
		}
		bridgeDir := kiroBridgeDir()
		if _, err := os.Stat(filepath.Join(bridgeDir, "main.py")); os.IsNotExist(err) {
			if err := os.MkdirAll(filepath.Dir(bridgeDir), 0o700); err != nil {
				return "", err
			}
			if err := runner("git", "clone", "https://github.com/ankitcharolia/kiro-gateway.git", bridgeDir); err != nil {
				return "", fmt.Errorf("clone kiro ACP bridge: %w", err)
			}
			if err := runner("uv", "sync", "--directory", bridgeDir); err != nil {
				return "", fmt.Errorf("prepare kiro ACP bridge: %w", err)
			}
		}
		return filepath.Join(dir, "node_modules", ".bin", "kiro-cli"), nil
	default:
		return "", fmt.Errorf("provider %q has no automatic installer", provider)
	}
}

func parseChecksums(data []byte) map[string]string {
	result := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			result[fields[1]] = strings.ToLower(fields[0])
		}
	}
	return result
}

func fetchChecksums(ctx context.Context, rel release) (map[string]string, error) {
	var url string
	for _, asset := range rel.Assets {
		if strings.ToLower(asset.Name) == "checksums.txt" {
			url = asset.BrowserDownloadURL
			break
		}
	}
	if url == "" {
		return nil, fmt.Errorf("release is missing checksums.txt; refusing to install an unverified binary")
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("checksums.txt: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	return parseChecksums(data), nil
}

func installGitHubRelease(ctx context.Context, dir, repo, binary string) (string, error) {
	url := githubAPIBase + "/repos/" + repo + "/releases/latest"
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("GitHub release lookup: HTTP %d", resp.StatusCode)
	}
	var rel release
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return "", err
	}
	checksums, err := fetchChecksums(ctx, rel)
	if err != nil {
		return "", err
	}
	targetOS, targetArch := runtime.GOOS, runtime.GOARCH
	for _, asset := range rel.Assets {
		name := strings.ToLower(asset.Name)
		if !strings.Contains(name, targetOS) || !strings.Contains(name, targetArch) || !strings.HasSuffix(name, ".tar.gz") {
			continue
		}
		expected := checksums[asset.Name]
		if expected == "" {
			return "", fmt.Errorf("no checksum for release asset %q", asset.Name)
		}
		return downloadBinary(ctx, dir, binary, asset.BrowserDownloadURL, expected)
	}
	return "", fmt.Errorf("no release asset for %s/%s", runtime.GOOS, runtime.GOARCH)
}

func downloadBinary(ctx context.Context, dir, binary, url, expectedSHA256 string) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxArchiveBytes)+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxArchiveBytes {
		return "", fmt.Errorf("download %s exceeds the %d byte limit", url, maxArchiveBytes)
	}
	if expectedSHA256 != "" {
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != strings.ToLower(expectedSHA256) {
			return "", fmt.Errorf("SHA-256 mismatch for %s", url)
		}
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if header.Typeflag != tar.TypeReg || !strings.Contains(filepath.Base(header.Name), binary) {
			continue
		}
		path := filepath.Join(dir, binary)
		file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			return "", err
		}
		if _, err := io.Copy(file, tr); err != nil {
			file.Close()
			return "", err
		}
		if err := file.Close(); err != nil {
			return "", err
		}
		return path, nil
	}
	return "", fmt.Errorf("binary %q not found in release archive", binary)
}

// cliPackages maps voie provider names to the npm package installed by Install.
var cliPackages = map[string]string{
	"cline":        "cline",
	"codebuddy":    "@tencent-ai/codebuddy-code",
	"minimax-code": "@minimax-ai/code",
	"devin":        "@cognition-ai/devin",
	"qoder":        "@qoder/cli",
	"copilot-cli":  "@github/copilot-cli",
	"cursor":       "@cursor/agent",
	"kiro":         "kiro-cli",
}

// Uninstall removes the CLI package and binary that Install provisioned. It is
// only called after the user explicitly confirms removal.
func Uninstall(ctx context.Context, provider string, runner Runner) error {
	dir := BinaryDir()
	if dir == "" {
		return fmt.Errorf("cannot resolve user config directory")
	}
	if runner == nil {
		runner = func(name string, args ...string) error {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Stdout = io.Discard
			cmd.Stderr = io.Discard
			return cmd.Run()
		}
	}
	if provider == "antigravity" {
		binary := filepath.Join(dir, "CLIProxyAPI")
		if err := os.Remove(binary); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	pkg, ok := cliPackages[provider]
	if !ok {
		return nil
	}
	if err := runner("npm", "uninstall", "--prefix", dir, pkg); err != nil {
		return fmt.Errorf("uninstall %s: %w", pkg, err)
	}
	if name := binaryName(provider); name != "" {
		_ = os.Remove(filepath.Join(dir, "node_modules", ".bin", name))
	}
	if provider == "kiro" {
		if bridgeDir := KiroBridgeDir(); bridgeDir != "" {
			_ = os.RemoveAll(bridgeDir)
		}
	}
	return nil
}
