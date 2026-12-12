package providers

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"

	"github.com/benoitpetit/voie/internal/app"
	"github.com/benoitpetit/voie/internal/clinebridge"
	"github.com/benoitpetit/voie/internal/install"
)

// ACPProviderSpec describes a coding-agent CLI bridged over ACP.
type ACPProviderSpec struct {
	Name       string
	Label      string
	Persistent bool
	Binary     string
	AgentArgs  []string // ACP invocation; some CLIs use `acp`, others `--acp`
	AuthCheck  []string // command whose exit status says whether the CLI is logged in
	AuthLogin  []string // interactive login command launched by `voie connect`
	Alias      string
	Model      string
	Port       int
	FeedURL    string
	NpmPackage string
}

// ACPProviders are opt-in bridges over the user's own agent CLI login.
var ACPProviders = []ACPProviderSpec{
	{Name: "codebuddy", Label: "CodeBuddy", Persistent: true, Binary: "codebuddy", AgentArgs: []string{"--acp"}, AuthLogin: []string{"login"}, Alias: "cb-auto", Model: "auto", Port: 8093},
	{Name: "minimax-code", Label: "MiniMax Code", Persistent: true, Binary: "mcode", AgentArgs: []string{"acp"}, AuthLogin: []string{"login"}, Alias: "mm-auto", Model: "auto", Port: 8094},
	{Name: "devin", Label: "Devin", Persistent: true, Binary: "devin", AgentArgs: []string{"acp"}, AuthCheck: []string{"auth", "status"}, AuthLogin: []string{"auth", "login"}, Alias: "dv-auto", Model: "auto", Port: 8095},
	{Name: "qoder", Label: "Qoder", Persistent: true, Binary: "qoder", AgentArgs: []string{"--acp"}, AuthLogin: []string{"login"}, Alias: "qd-auto", Model: "auto", Port: 8096},
	{Name: "copilot-cli", Label: "GitHub Copilot CLI", Persistent: true, Binary: "copilot", AgentArgs: []string{"--acp"}, AuthLogin: []string{"login"}, Alias: "cp-auto", Model: "auto", Port: 8097},
	{Name: "cursor", Label: "Cursor", Persistent: true, Binary: "agent", AgentArgs: []string{"acp"}, AuthLogin: []string{"login"}, Alias: "cu-auto", Model: "auto", Port: 8098},
	{Name: "hermes", Label: "Hermes Agent", Persistent: true, Binary: "hermes", AgentArgs: []string{"acp"}, AuthLogin: []string{"model"}, Alias: "hm-auto", Model: "auto", Port: 8099},
}

func ACPProviderSpecByName(name string) (ACPProviderSpec, bool) {
	for _, spec := range ACPProviders {
		if spec.Name == name {
			return spec, true
		}
	}
	return ACPProviderSpec{}, false
}

// ACPProvider exposes one ACP bridge as a normal voie provider.
type ACPProvider struct {
	*openAIKeylessProvider
	spec    ACPProviderSpec
	gateway *LocalGateway
}

func NewACPProvider(spec ACPProviderSpec) *ACPProvider {
	executable, err := os.Executable()
	if err != nil {
		executable = "voie"
	}
	gateway := NewLocalGateway(LocalGatewaySpec{
		Name:       spec.Name,
		Binary:     executable,
		Args:       []string{"acp-bridge", "--provider", spec.Name},
		BaseURL:    "http://127.0.0.1:" + itoa(spec.Port),
		HealthPath: "/health",
		HealthBody: `"service":"voie-bridge"`,
		KeyEnv:     "VOIE_" + spec.Name + "_KEY",
		Port:       spec.Port,
		Persistent: spec.Persistent,
	})
	cfg := openAIKeylessConfig{
		Name:           spec.Name,
		Label:          spec.Label,
		URL:            "http://127.0.0.1:" + itoa(spec.Port) + "/health",
		CompletionsURL: "http://127.0.0.1:" + itoa(spec.Port) + "/v1/chat/completions",
		DefaultModel:   spec.Alias,
		ModelIDs:       map[string]string{spec.Alias: spec.Model},
		ModelsSupplier: func() map[string]string {
			models := map[string]string{spec.Alias: spec.Model}
			discovered, _ := clinebridge.ReadModelCache(spec.Name)
			for _, model := range discovered {
				models[app.PrefixModelID(spec.Name, model.ID)] = model.ID
			}
			return models
		},
		Description:    spec.Label + " models through a local ACP bridge (your subscription)",
		Subscription:   true,
		SupportsStream: true,
		TokenSupplier:  gateway.localKey,
		Ensure:         gateway.Ensure,
	}
	return &ACPProvider{openAIKeylessProvider: newOpenAIKeylessProvider(cfg, &http.Client{Timeout: openAIKeylessTimeout}), spec: spec, gateway: gateway}
}

func (p *ACPProvider) working() bool {
	available := install.BinaryPath(p.spec.Binary) != ""
	if !available {
		_, err := exec.LookPath(p.spec.Binary)
		if err != nil {
			return false
		}
	}
	// The bridge is started lazily on the first request; requiring a live
	// loopback listener here would hide the model before that call can start it.
	return providerConnected(p.spec.Name)
}

// StartACPBridge starts (or reuses) the bridge and reports whether it became
// healthy. `voie connect` uses this so a provider is visible right after it is
// connected.
func StartACPBridge(ctx context.Context, name string) error {
	spec, ok := ACPProviderSpecByName(name)
	if !ok {
		return errUnknownProvider
	}
	return NewACPProvider(spec).gateway.Ensure(ctx)
}

var errUnknownProvider = errors.New("unknown provider")

func (p *ACPProvider) SupportsModel(model string) bool {
	return p.working() && p.openAIKeylessProvider.SupportsModel(model)
}

func (p *ACPProvider) GetInfo() app.ProviderInfo {
	info := p.openAIKeylessProvider.GetInfo()
	info.NoFreeModels = true // agent CLIs run on the user's own subscription
	info.Working = p.working()
	return info
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 12)
	for value > 0 {
		digits = append(digits, byte('0'+value%10))
		value /= 10
	}
	for i, j := 0, len(digits)-1; i < j; i, j = i+1, j-1 {
		digits[i], digits[j] = digits[j], digits[i]
	}
	return string(digits)
}
