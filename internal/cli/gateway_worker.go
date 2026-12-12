package cli

import (
	"github.com/benoitpetit/voie/providers"
	"github.com/spf13/cobra"
)

func newGatewayDaemonWorkerCommand() *cobra.Command {
	var name, identity string
	command := &cobra.Command{
		Use:    "gateway-daemon-worker",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return providers.RunGatewayDaemonWorker(command.Context(), name, identity)
		},
	}
	command.Flags().StringVar(&name, "name", "", "gateway daemon name")
	command.Flags().StringVar(&identity, "identity", "", "gateway daemon identity")
	_ = command.MarkFlagRequired("name")
	_ = command.MarkFlagRequired("identity")
	return command
}
