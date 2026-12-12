package providers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/benoitpetit/voie/internal/app"
)

func TestOpenCodeZenAndGoSharePersistentGatewaySpec(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "opencode2api")
	source := filepath.Join(dir, "source.json")
	if err := os.WriteFile(binary, []byte(""), 0o700); err != nil {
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
	if !spec.Persistent || spec.Name != "opencode2api" {
		t.Fatalf("shared spec = %#v", spec)
	}
	if opencodeZenConfig().Ensure == nil || opencodeGoConfig().Ensure == nil {
		t.Fatal("Zen and Go must both ensure the persistent gateway")
	}
}

func TestOpenCodeZenMetadataAndModelSupport(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	t.Setenv("VOIE_OPENCODE_GATEWAY_URL", server.URL)

	info := NewOpenCodeZen().GetInfo()
	if info.Name != "opencode-zen" || info.DefaultModel != "oc2a-hy4-flash-free" {
		t.Fatalf("GetInfo() = %#v", info)
	}
	if info.Label != "OpenCode Zen" {
		t.Errorf("Label = %q, want OpenCode Zen", info.Label)
	}
	if len(info.SupportedModels) != 11 {
		t.Errorf("SupportedModels = %d, want 11: %v", len(info.SupportedModels), info.SupportedModels)
	}
	if !info.Working || info.NeedsAuth || info.ReverseEngineering || !info.SupportsStream {
		t.Errorf("unexpected OpenCodeZen capabilities in GetInfo(): %#v", info)
	}
	provider := NewOpenCodeZen()
	if !provider.SupportsModel("OC2A-HY4-FLASH-FREE") {
		t.Error("SupportsModel rejected oc2a-hy4-flash-free")
	}
	if provider.SupportsModel("hy4-flash-free") {
		t.Error("SupportsModel accepted an upstream ID without the voie prefix")
	}
}

func TestOpenCodeZenMapsFriendlyIDToGatewayAndKeepsResponseID(t *testing.T) {
	t.Setenv("OPENCODE_ZEN_KEY", "test-gateway-key")
	t.Setenv("VOIE_OPENCODE_GATEWAY_URL", "http://127.0.0.1:8090")
	useKeylessProviderHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.String() != "http://127.0.0.1:8090/v1/chat/completions" {
			t.Errorf("request = %s %s", r.Method, r.URL.String())
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-gateway-key" {
			t.Errorf("Authorization = %q, want Bearer test-gateway-key", got)
		}
		var payload struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		if payload.Model != "hy4-flash-free" {
			t.Errorf("payload model = %q, want hy4-flash-free", payload.Model)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"hy4-flash-free","choices":[{"message":{"role":"assistant","content":"OK"}}]}`)
	}))

	response, err := NewOpenCodeZen().ChatCompletion(testProviderContext(),
		[]Message{{Role: "user", Content: "Hello"}}, "oc2a-hy4-flash-free")
	if err != nil {
		t.Fatal(err)
	}
	if response.Model != "oc2a-hy4-flash-free" || response.Choices[0].Message.Content != "OK" {
		t.Fatalf("response model/content = %q/%q, want oc2a-hy4-flash-free/OK", response.Model, response.Choices[0].Message.Content)
	}
}

func TestOpenCodeZenClassifiesUpstreamFailures(t *testing.T) {
	t.Setenv("VOIE_OPENCODE_GATEWAY_URL", "http://127.0.0.1:8090")
	for _, tc := range statusTable() {
		t.Run(tc.name, func(t *testing.T) {
			const secret = "gateway-internal-body"
			useKeylessProviderResponse(t, tc.status, secret)
			_, err := NewOpenCodeZen().ChatCompletion(testProviderContext(),
				[]Message{{Role: "user", Content: "hello"}}, "oc2a-hy4-flash-free")
			classifyFailure(t, err, tc.category, tc.status, secret)
		})
	}
}

func TestOpenCodeZenNetworkFailureIsTransient(t *testing.T) {
	t.Setenv("VOIE_OPENCODE_GATEWAY_URL", "http://127.0.0.1:8090")
	useKeylessProviderNetworkFailure(t)

	_, err := NewOpenCodeZen().ChatCompletion(testProviderContext(),
		[]Message{{Role: "user", Content: "hello"}}, "oc2a-hy4-flash-free")
	classifyFailure(t, err, app.FailureTransient, 0, "")
}
