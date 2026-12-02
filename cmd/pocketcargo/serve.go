package main

import (
	"fmt"

	pbcmd "github.com/pocketbase/pocketbase/cmd"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/spf13/cobra"
)

func newPocketCargoServeCommand(app core.App, builder *appkit.Builder, defaultCfg config.Config) *cobra.Command {
	command := pbcmd.NewServeCommand(app, false)
	originalPreRunE := command.PreRunE
	originalRunE := command.RunE

	command.Short = "Starts the PocketCargo web server"
	command.PreRunE = func(command *cobra.Command, args []string) error {
		if originalPreRunE != nil {
			if err := originalPreRunE(command, args); err != nil {
				return err
			}
		}

		if len(args) == 0 && !command.Flags().Changed("http") {
			if err := command.Flags().Set("http", defaultCfg.HTTPAddr); err != nil {
				return fmt.Errorf("set default http addr: %w", err)
			}
		}

		if err := config.Load().Validate(); err != nil {
			return err
		}

		if err := builder.RunStartHooks(command.Context()); err != nil {
			return err
		}

		return nil
	}

	command.RunE = func(command *cobra.Command, args []string) error {
		if originalRunE == nil {
			return nil
		}
		return originalRunE(command, args)
	}

	return command
}
