package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const opencodeGatewayName = "opencode2api"

func opencode2APIGatewaySpec() (LocalGatewaySpec, error) {
	binary := strings.TrimSpace(os.Getenv("VOIE_OPENCODE2API_BIN"))
	if binary == "" {
		binary = filepath.Join(opencode2APIDir(), "opencode2api")
	}
	resolvedBinary, err := exec.LookPath(binary)
	if err != nil {
		return LocalGatewaySpec{}, fmt.Errorf("OpenCode2API binary %q is unavailable; set VOIE_OPENCODE2API_BIN", binary)
	}

	configDir, err := os.UserConfigDir()
	if err != nil {
		return LocalGatewaySpec{}, fmt.Errorf("resolve VOIE config directory: %w", err)
	}
	gatewayDir := filepath.Join(configDir, "voie", "gateways", opencodeGatewayName)
	unlock, err := acquireGatewayDaemonLock(context.Background(), opencodeGatewayName)
	if err != nil {
		return LocalGatewaySpec{}, err
	}
	defer unlock()
	configPath := filepath.Join(gatewayDir, "opencode-zen.json")
	info, err := os.Lstat(configPath)
	isNewConfig := os.IsNotExist(err)
	var data map[string]any
	if isNewConfig {
		source := strings.TrimSpace(os.Getenv("VOIE_OPENCODE2API_CONFIG"))
		if source == "" {
			source = filepath.Join(opencode2APIDir(), "opencode-zen.json")
		}
		sourceBytes, err := os.ReadFile(source)
		if err != nil {
			return LocalGatewaySpec{}, fmt.Errorf("OpenCode2API config %q is unavailable; set VOIE_OPENCODE2API_CONFIG: %w", source, err)
		}
		data, err = parseOpenCodeGatewayConfig(source, sourceBytes)
		if err != nil {
			return LocalGatewaySpec{}, err
		}
	} else if err != nil {
		return LocalGatewaySpec{}, fmt.Errorf("read isolated OpenCode2API config: %w", err)
	} else {
		if info.Mode()&os.ModeSymlink != 0 {
			return LocalGatewaySpec{}, fmt.Errorf("isolated OpenCode2API config %q must not be a symlink", configPath)
		}
		if !info.Mode().IsRegular() {
			return LocalGatewaySpec{}, fmt.Errorf("isolated OpenCode2API config %q is not a regular file", configPath)
		}
		configBytes, err := os.ReadFile(configPath)
		if err != nil {
			return LocalGatewaySpec{}, fmt.Errorf("read isolated OpenCode2API config: %w", err)
		}
		data, err = parseOpenCodeGatewayConfig(configPath, configBytes)
		if err != nil {
			return LocalGatewaySpec{}, err
		}
		if err := os.Chmod(configPath, 0o600); err != nil {
			return LocalGatewaySpec{}, fmt.Errorf("protect isolated OpenCode2API config: %w", err)
		}
	}
	if err := os.MkdirAll(gatewayDir, 0o700); err != nil {
		return LocalGatewaySpec{}, fmt.Errorf("create isolated OpenCode2API config directory: %w", err)
	}
	if err := os.Chmod(gatewayDir, 0o700); err != nil {
		return LocalGatewaySpec{}, fmt.Errorf("protect isolated OpenCode2API config directory: %w", err)
	}
	changed := data["listen"] != "127.0.0.1:8090" ||
		data["web_listen"] != "127.0.0.1:8091" ||
		data["api_key"] != opencodeGatewayKey()
	data["listen"] = "127.0.0.1:8090"
	data["web_listen"] = "127.0.0.1:8091"
	data["api_key"] = opencodeGatewayKey()
	if changed || isNewConfig {
		if err := writeOpenCodeGatewayConfig(configPath, data); err != nil {
			return LocalGatewaySpec{}, err
		}
	}

	return LocalGatewaySpec{
		Name:           opencodeGatewayName,
		Binary:         resolvedBinary,
		Args:           []string{"-config", configPath, "-listen", "127.0.0.1:8090", "-web-listen", "127.0.0.1:8091"},
		Dir:            filepath.Dir(resolvedBinary),
		ConfigPath:     configPath,
		BaseURL:        "http://127.0.0.1:8090",
		HealthPath:     "/healthz",
		HealthBody:     `"status":"ok"`,
		CredentialName: "opencode-zen",
		Port:           8090,
		ListenerPorts:  []int{8091},
		Persistent:     true,
	}, nil
}

func parseOpenCodeGatewayConfig(path string, data []byte) (map[string]any, error) {
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil || config == nil {
		if err == nil {
			err = fmt.Errorf("expected a JSON object")
		}
		return nil, fmt.Errorf("parse OpenCode2API config %q: %w", path, err)
	}
	return config, nil
}

func opencode2APIDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".config", "b0p", "gateway", "opencode2api")
	}
	return filepath.Join(home, ".config", "b0p", "gateway", "opencode2api")
}

func writeOpenCodeGatewayConfig(path string, data map[string]any) error {
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return fmt.Errorf("encode isolated OpenCode2API config: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".opencode2api-*.tmp")
	if err != nil {
		return fmt.Errorf("create isolated OpenCode2API config: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.Write(encoded); err != nil {
		temp.Close()
		return fmt.Errorf("write isolated OpenCode2API config: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return fmt.Errorf("sync isolated OpenCode2API config: %w", err)
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("publish isolated OpenCode2API config: %w", err)
	}
	return nil
}
