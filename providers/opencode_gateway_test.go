package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestOpenCode2APIGatewaySpecCopiesIsolatedConfig(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "opencode2api")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "opencode-zen.json")
	sourceConfig := []byte("{\n  \"listen\": \"127.0.0.1:46211\",\n  \"web_listen\": \"127.0.0.1:46212\",\n  \"api_key\": \"b0p-key\",\n  \"oauth\": {\"refresh_token\": \"keep-me\"},\n  \"other\": true\n}\n")
	if err := os.WriteFile(source, sourceConfig, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VOIE_OPENCODE2API_BIN", binary)
	t.Setenv("VOIE_OPENCODE2API_CONFIG", source)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("OPENCODE_ZEN_KEY", "custom-local-key")

	spec, err := opencode2APIGatewaySpec()
	if err != nil {
		t.Fatal(err)
	}
	if !spec.Persistent || spec.Name != "opencode2api" {
		t.Fatalf("spec = %#v, want persistent opencode2api", spec)
	}
	if spec.BaseURL != "http://127.0.0.1:8090" || spec.HealthPath != "/healthz" {
		t.Fatalf("base/health = %s%s", spec.BaseURL, spec.HealthPath)
	}
	if !reflect.DeepEqual(spec.Args, []string{"-config", spec.ConfigPath, "-listen", "127.0.0.1:8090", "-web-listen", "127.0.0.1:8091"}) {
		t.Fatalf("args = %#v", spec.Args)
	}
	localConfig := mustReadFile(t, spec.ConfigPath)
	var edited map[string]any
	if err := json.Unmarshal(localConfig, &edited); err != nil {
		t.Fatal(err)
	}
	edited["oauth"].(map[string]any)["refresh_token"] = "edited"
	localConfig, err = json.Marshal(edited)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.ConfigPath, localConfig, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENCODE_ZEN_KEY", "rotated-local-key")
	reused, err := opencode2APIGatewaySpec()
	if err != nil {
		t.Fatal(err)
	}
	var persisted map[string]any
	if err := json.Unmarshal(mustReadFile(t, reused.ConfigPath), &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted["oauth"].(map[string]any)["refresh_token"] != "edited" {
		t.Fatalf("later spec overwrote VOIE config: %#v", persisted)
	}
	if persisted["api_key"] != "rotated-local-key" {
		t.Fatalf("local API key = %v, want rotated key", persisted["api_key"])
	}
	if got := mustReadFile(t, source); !reflect.DeepEqual(got, sourceConfig) {
		t.Fatalf("source config changed: %q", got)
	}
	info, err := os.Stat(spec.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config permissions = %o, want 600", info.Mode().Perm())
	}
	if info, err := os.Stat(filepath.Dir(spec.ConfigPath)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("gateway directory mode = %v, %v; want 700", info, err)
	}
	var local map[string]any
	if err := json.Unmarshal(mustReadFile(t, spec.ConfigPath), &local); err != nil {
		t.Fatal(err)
	}
	if local["listen"] != "127.0.0.1:8090" || local["web_listen"] != "127.0.0.1:8091" || local["api_key"] != "rotated-local-key" {
		t.Fatalf("VOIE config listeners/key = %#v", local)
	}
	if spec.CredentialName != "opencode-zen" || NewLocalGateway(spec).localKey() != "rotated-local-key" {
		t.Fatal("gateway health checks do not use the same local key as the OpenCode providers")
	}
	if local["oauth"].(map[string]any)["refresh_token"] != "edited" {
		t.Fatalf("VOIE OAuth edit was not preserved: %#v", local["oauth"])
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	if _, err := opencode2APIGatewaySpec(); err != nil {
		t.Fatalf("existing VOIE config depended on source config: %v", err)
	}
}

func TestOpenCode2APIGatewaySpecRejectsUnsafeExistingConfig(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "opencode2api")
	source := filepath.Join(dir, "source.json")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VOIE_OPENCODE2API_BIN", binary)
	t.Setenv("VOIE_OPENCODE2API_CONFIG", source)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	spec, err := opencode2APIGatewaySpec()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.ConfigPath, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := opencode2APIGatewaySpec(); err == nil || !strings.Contains(err.Error(), "config") {
		t.Fatalf("malformed existing config error = %v", err)
	}
	if err := os.Remove(spec.ConfigPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(source, spec.ConfigPath); err != nil {
		t.Fatal(err)
	}
	if _, err := opencode2APIGatewaySpec(); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink config error = %v, want symlink refusal", err)
	}
}

func TestOpenCode2APIGatewaySpecWritesIdenticalSourceIntoIsolatedPath(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "opencode2api")
	source := filepath.Join(dir, "source.json")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	sourceConfig := map[string]any{
		"listen": "127.0.0.1:8090", "web_listen": "127.0.0.1:8091",
		"api_key": opencodeGatewayKey(),
	}
	encoded, err := json.Marshal(sourceConfig)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VOIE_OPENCODE2API_BIN", binary)
	t.Setenv("VOIE_OPENCODE2API_CONFIG", source)
	spec, err := opencode2APIGatewaySpec()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(spec.ConfigPath); err != nil {
		t.Fatalf("matching source was not copied into isolated config: %v", err)
	}
}

func TestOpenCode2APIGatewaySpecRejectsMissingInputsAndMalformedConfig(t *testing.T) {
	t.Run("missing binary", func(t *testing.T) {
		t.Setenv("VOIE_OPENCODE2API_BIN", filepath.Join(t.TempDir(), "missing"))
		t.Setenv("VOIE_OPENCODE2API_CONFIG", filepath.Join(t.TempDir(), "config.json"))
		if _, err := opencode2APIGatewaySpec(); err == nil || !strings.Contains(err.Error(), "binary") {
			t.Fatalf("error = %v, want actionable missing-binary error", err)
		}
	})
	t.Run("missing config", func(t *testing.T) {
		binary := filepath.Join(t.TempDir(), "opencode2api")
		if err := os.WriteFile(binary, []byte(""), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("VOIE_OPENCODE2API_BIN", binary)
		t.Setenv("VOIE_OPENCODE2API_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
		if _, err := opencode2APIGatewaySpec(); err == nil || !strings.Contains(err.Error(), "config") {
			t.Fatalf("error = %v, want actionable missing-config error", err)
		}
	})
	t.Run("malformed config writes no state", func(t *testing.T) {
		dir := t.TempDir()
		binary := filepath.Join(dir, "opencode2api")
		source := filepath.Join(dir, "broken.json")
		if err := os.WriteFile(binary, []byte(""), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(source, []byte("{broken"), 0o600); err != nil {
			t.Fatal(err)
		}
		configHome := filepath.Join(dir, "config")
		t.Setenv("XDG_CONFIG_HOME", configHome)
		t.Setenv("VOIE_OPENCODE2API_BIN", binary)
		t.Setenv("VOIE_OPENCODE2API_CONFIG", source)
		if _, err := opencode2APIGatewaySpec(); err == nil || !strings.Contains(err.Error(), "config") {
			t.Fatalf("error = %v, want malformed-config error", err)
		}
		if _, err := os.Stat(filepath.Join(configHome, "voie", "gateways")); !os.IsNotExist(err) {
			t.Fatalf("malformed source left partial state: %v", err)
		}
	})
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
