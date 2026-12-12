package cli

import (
	"strings"
	"testing"
)

func TestGatewayDaemonWorkerCommandIsHiddenAndRequiresIdentity(t *testing.T) {
	command := newGatewayDaemonWorkerCommand()
	if !command.Hidden {
		t.Fatal("gateway daemon worker command must not appear in public help")
	}
	var output strings.Builder
	command.SetOut(&output)
	command.SetArgs(nil)
	if err := command.Execute(); err == nil {
		t.Fatal("worker command accepted a missing gateway name and identity")
	}
}
