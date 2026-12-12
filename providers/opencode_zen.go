package providers

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/benoitpetit/voie/config"
	"github.com/benoitpetit/voie/internal/app"
)

// OpenCodeZen relays to a local opencode-zen gateway, which drives the free
// models of OpenCode Zen. The gateway exposes an OpenAI-compatible endpoint on
// loopback and requires only a local API key.
type OpenCodeZen struct {
	*openAIKeylessProvider
}

const opencodeZenLocalKey = "voie-local"

func opencodeGatewayURL() string {
	if value := strings.TrimSpace(os.Getenv("VOIE_OPENCODE_GATEWAY_URL")); value != "" {
		return strings.TrimRight(value, "/")
	}
	return "http://127.0.0.1:8090"
}

// opencodeGatewayKey is the local gateway's own key, never an OpenCode credential.
func opencodeGatewayKey() string {
	store, err := config.LoadCredentials()
	if err != nil {
		return opencodeZenLocalKey
	}
	if key := store.Token("opencode-zen"); key != "" {
		return key
	}
	return opencodeZenLocalKey
}

func (p *OpenCodeZen) GetInfo() app.ProviderInfo {
	info := p.openAIKeylessProvider.GetInfo()
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(opencodeGatewayURL() + "/healthz")
	if err != nil {
		info.Working = false
		return info
	}
	defer resp.Body.Close()
	info.Working = resp.StatusCode >= 200 && resp.StatusCode < 400
	return info
}

func (p *OpenCodeZen) SupportsModel(model string) bool {
	return p.GetInfo().Working && p.openAIKeylessProvider.SupportsModel(model)
}

func opencodeZenConfig() openAIKeylessConfig {
	return openAIKeylessConfig{
		Name:           "opencode-zen",
		Label:          "OpenCode Zen",
		URL:            opencodeGatewayURL() + "/healthz",
		CompletionsURL: opencodeGatewayURL() + "/v1/chat/completions",
		DefaultModel:   "oc2a-hy4-flash-free",
		Description:    "Free OpenCode Zen models through a local opencode-zen gateway",
		SupportsStream: true,
		TokenSupplier:  opencodeGatewayKey,
		Ensure:         ensureOpenCodeGateway,
		ModelIDs: map[string]string{
			"oc2a-beam-free":                   "beam-free",
			"oc2a-big-pickle":                  "big-pickle",
			"oc2a-deepseek-v4.1-flash-free":    "deepseek-v4.1-flash-free",
			"oc2a-flint-40b-free":              "flint-40b-free",
			"oc2a-hy4-flash-free":              "hy4-flash-free",
			"oc2a-iceman-free":                 "iceman-free",
			"oc2a-longcat-2.5-free":            "longcat-2.5-free",
			"oc2a-mimo-v2.6-flash-free":        "mimo-v2.6-flash-free",
			"oc2a-nemotron-3.5-lightning-free": "nemotron-3.5-lightning-free",
			"oc2a-nemotron-3.5-super-vl-free":  "nemotron-3.5-super-vl-free",
			"oc2a-tidepool-alpha-free":         "tidepool-alpha-free",
		},
	}
}

func ensureOpenCodeGateway(ctx context.Context) error {
	if strings.TrimSpace(os.Getenv("VOIE_OPENCODE_GATEWAY_URL")) != "" {
		return nil
	}
	spec, err := opencode2APIGatewaySpec()
	if err != nil {
		return err
	}
	return NewLocalGateway(spec).Ensure(ctx)
}

var _ app.Provider = (*OpenCodeZen)(nil)

func NewOpenCodeZen() *OpenCodeZen {
	return &OpenCodeZen{newOpenAIKeylessProvider(opencodeZenConfig(), &http.Client{Timeout: openAIKeylessTimeout})}
}
