package providers

import (
	"context"
	"fmt"
	"os"
	"sort"
)

func gatewaySpecByName(name string) (LocalGatewaySpec, bool) {
	if name == opencodeGatewayName {
		return LocalGatewaySpec{
			Name: opencodeGatewayName, BaseURL: "http://127.0.0.1:8090",
			HealthPath: "/healthz", HealthBody: `"status":"ok"`,
			CredentialName: "opencode-zen", Port: 8090, ListenerPorts: []int{8091}, Persistent: true,
		}, true
	}
	if spec, ok := ExternalGatewayByName(name); ok && spec.Persistent && len(spec.Start) > 0 {
		healthPort := spec.Port
		if spec.HealthPort > 0 {
			healthPort = spec.HealthPort
		}
		return LocalGatewaySpec{
			Name:          spec.Name,
			Binary:        spec.Start[0],
			Args:          spec.Start[1:],
			Dir:           gatewayDir(spec),
			BaseURL:       "http://127.0.0.1:" + itoa(healthPort),
			HealthPath:    spec.HealthPath,
			KeyEnv:        "VOIE_" + spec.Name + "_KEY",
			Port:          spec.Port,
			ListenerPorts: spec.ListenerPorts,
			Env:           spec.Env,
			EnvFile:       gatewayDir(spec) + "/.env",
			Stop:          spec.Stop,
			Persistent:    true,
		}, true
	}
	if spec, ok := ACPProviderSpecByName(name); ok && spec.Persistent {
		executable, err := os.Executable()
		if err != nil {
			executable = "voie"
		}
		port := itoa(spec.Port)
		return LocalGatewaySpec{
			Name:       spec.Name,
			Binary:     executable,
			Args:       []string{"acp-bridge", "--provider", spec.Name},
			BaseURL:    "http://127.0.0.1:" + port,
			HealthPath: "/health",
			HealthBody: `"service":"voie-bridge"`,
			KeyEnv:     "VOIE_" + spec.Name + "_KEY",
			Port:       spec.Port,
			Persistent: true,
		}, true
	}
	return LocalGatewaySpec{}, false
}

// GatewayNames returns only gateway processes explicitly opted into persistent management.
func GatewayNames() []string {
	names := []string{opencodeGatewayName}
	for _, spec := range ExternalGateways {
		if spec.Persistent {
			names = append(names, spec.Name)
		}
	}
	for _, spec := range ACPProviders {
		if spec.Persistent {
			names = append(names, spec.Name)
		}
	}
	sort.Strings(names)
	return names
}

func PersistentGatewayForProvider(provider string) (string, bool) {
	if provider == "opencode-zen" || provider == "opencode-go" {
		return opencodeGatewayName, true
	}
	if _, ok := gatewaySpecByName(provider); ok {
		return provider, true
	}
	return "", false
}

func StartGateway(ctx context.Context, name string) error {
	spec, ok := gatewaySpecByName(name)
	if !ok {
		return fmt.Errorf("unknown gateway %q (not registered for persistent management)", name)
	}
	if name == opencodeGatewayName {
		var err error
		spec, err = opencode2APIGatewaySpec()
		if err != nil {
			return err
		}
	}
	return NewLocalGateway(spec).StartPersistent(ctx)
}

func GatewayStatusByName(name string) (GatewayDaemonStatus, error) {
	spec, ok := gatewaySpecByName(name)
	if !ok {
		return GatewayDaemonStatus{}, fmt.Errorf("unknown gateway %q (not registered for persistent management)", name)
	}
	return NewLocalGateway(spec).PersistentStatus()
}

func StopGateway(ctx context.Context, name string) error {
	spec, ok := gatewaySpecByName(name)
	if !ok {
		return fmt.Errorf("unknown gateway %q (not registered for persistent management)", name)
	}
	return NewLocalGateway(spec).StopPersistent(ctx)
}
