package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestGatewayCommandListsAndControlsPersistentGateways(t *testing.T) {
	var out, errOut bytes.Buffer
	command := newGatewayCommand()
	command.SetContext(context.Background())
	command.SetOut(&out)
	command.SetErr(&errOut)
	command.SetArgs([]string{"list"})
	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "opencode2api") || strings.Contains(out.String(), "freellmapi") {
		t.Fatalf("gateway list = %q", out.String())
	}

	out.Reset()
	command = newGatewayCommand()
	command.SetContext(context.Background())
	command.SetOut(&out)
	command.SetErr(&errOut)
	command.SetArgs([]string{"unknown", "status"})
	if err := command.Execute(); err == nil || !strings.Contains(err.Error(), "unknown gateway") {
		t.Fatalf("unknown gateway error = %v", err)
	}
}

func TestGatewayCommandRequiresAction(t *testing.T) {
	command := newGatewayCommand()
	command.SetArgs([]string{"opencode2api"})
	if err := command.Execute(); err == nil {
		t.Fatal("gateway command accepted missing action")
	}
}
