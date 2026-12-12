package providers

import (
	"context"
	"testing"
)

func TestGatewayRegistryContainsOnlyExplicitPersistentGateways(t *testing.T) {
	names := GatewayNames()
	if len(names) == 0 {
		t.Fatal("GatewayNames() is empty")
	}
	for _, name := range names {
		spec, ok := gatewaySpecByName(name)
		if !ok || !spec.Persistent {
			t.Errorf("listed gateway %q has no persistent spec", name)
		}
	}
	for _, name := range []string{"opencode2api", "pplx-proxy"} {
		if !containsGatewayName(names, name) {
			t.Errorf("GatewayNames() missing %q: %v", name, names)
		}
	}
	if containsGatewayName(names, "freellmapi") {
		t.Error("dashboard setup gateway freellmapi must remain transient")
	}
}

func TestGatewayControlUnknownNamesAreSafe(t *testing.T) {
	if err := StartGateway(context.Background(), "not-a-gateway"); err == nil {
		t.Fatal("StartGateway accepted unknown name")
	}
	if _, err := GatewayStatusByName("not-a-gateway"); err == nil {
		t.Fatal("GatewayStatusByName accepted unknown name")
	}
	if err := StopGateway(context.Background(), "not-a-gateway"); err == nil {
		t.Fatal("StopGateway accepted unknown name")
	}
}

func TestPersistentGatewayProviderMapping(t *testing.T) {
	for provider, want := range map[string]string{
		"opencode-go":  "opencode2api",
		"opencode-zen": "opencode2api",
		"pplx-proxy":   "pplx-proxy",
		"codebuddy":    "codebuddy",
	} {
		got, ok := PersistentGatewayForProvider(provider)
		if !ok || got != want {
			t.Errorf("PersistentGatewayForProvider(%q) = %q, %t; want %q", provider, got, ok, want)
		}
	}
	if _, ok := PersistentGatewayForProvider("freellmapi"); ok {
		t.Fatal("transient dashboard gateway was mapped as persistent")
	}
}

func containsGatewayName(names []string, name string) bool {
	for _, candidate := range names {
		if candidate == name {
			return true
		}
	}
	return false
}
