package cmd

import (
	"github.com/spf13/cobra"
	"github.com/vanvanni/plonkr/scaffold"
)

func newInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init [DIRECTORY]",
		Short: "Create an editable starter setup (default: current directory)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := "."
			if len(args) == 1 {
				dir = args[0]
			}
			return scaffold.Init(cmd.Context(), dir, cmd.OutOrStdout())
		},
	}
}
