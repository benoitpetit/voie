package cli

import (
	"fmt"

	"github.com/benoitpetit/voie/providers"
	"github.com/spf13/cobra"
)

func newGatewayCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "gateway [list|<name> start|status|stop]",
		Short: "Manage VOIE-managed persistent local gateways",
		Args:  cobra.ArbitraryArgs,
		RunE: func(command *cobra.Command, args []string) error {
			if len(args) == 1 && args[0] == "list" {
				for _, name := range providers.GatewayNames() {
					fmt.Fprintln(command.OutOrStdout(), name)
				}
				return nil
			}
			if len(args) != 2 {
				return fmt.Errorf("usage: voie gateway list | <name> start|status|stop")
			}
			name, action := args[0], args[1]
			switch action {
			case "start":
				if err := providers.StartGateway(command.Context(), name); err != nil {
					return err
				}
				fmt.Fprintf(command.OutOrStdout(), "%s started and healthy\n", name)
			case "status":
				status, err := providers.GatewayStatusByName(name)
				if err != nil {
					return err
				}
				fmt.Fprintf(command.OutOrStdout(), "%s: %s", name, status.Detail)
				if status.PID > 0 {
					fmt.Fprintf(command.OutOrStdout(), " (pid %d)", status.PID)
				}
				fmt.Fprintln(command.OutOrStdout())
			case "stop":
				if err := providers.StopGateway(command.Context(), name); err != nil {
					return err
				}
				fmt.Fprintf(command.OutOrStdout(), "%s stopped\n", name)
			default:
				return fmt.Errorf("unknown gateway action %q; use start, status or stop", action)
			}
			return nil
		},
	}
	return command
}
