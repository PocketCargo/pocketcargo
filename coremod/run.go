package coremod

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"

	pbcmd "github.com/pocketbase/pocketbase/cmd"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/pbapp"
	"github.com/spf13/cobra"
)

// ExtraInstaller is the signature for an additional module installer
// composed on top of PocketCargo, such as cloudmod.Install.
// Run invokes these in order after coremod.Install
// has wired core's services + routes + handlers, so extras can register
// HostProvisioners, override task handlers, add HTTP routes, etc.
type ExtraInstaller func(*appkit.Builder) error

// Run is the recommended bootstrap entrypoint for products that compose
// PocketCargo, such as PocketCargo Cloud. It:
//
//  1. Loads `.env` (or the file pointed at by POCKETCARGO_ENV_FILE),
//     setting any keys not already present in the process environment.
//  2. Builds an appkit.Builder from the resolved config.
//  3. Calls coremod.Install(builder) so core's PocketBase shell, HTTP
//     routes, and task executor are wired up.
//  4. Calls each ExtraInstaller in order, giving editions a chance to
//     register their own capabilities, provisioners, migrations,
//     routes, and hooks.
//  5. Attaches the RootCmd subcommands an edition needs to bootstrap
//     and run itself (superuser, setup-superuser, setup-user, serve)
//     and calls Execute().
//
// Editions that need further CLI subcommands (e.g. core's interactive
// init or dns-provider) can build their own main.go using the public
// appkit + coremod APIs rather than coremod.Run, or wrap Run with their
// own command additions before calling pb.Execute() elsewhere.
func Run(extras ...ExtraInstaller) error {
	if err := loadStartupEnvFile(); err != nil {
		return fmt.Errorf("load env file: %w", err)
	}

	cfg := config.Load()
	builder := appkit.NewBuilder(appkit.Config{
		AppName:         cfg.AppName,
		Edition:         cfg.Edition,
		HTTPAddr:        cfg.HTTPAddr,
		DataDir:         cfg.DataDir,
		ShutdownTimeout: cfg.ShutdownTimeout,
		UIDir:           cfg.UIDir,
		TLSCertFile:     cfg.TLSCertFile,
		TLSKeyFile:      cfg.TLSKeyFile,
	})

	if err := Install(builder); err != nil {
		return fmt.Errorf("install core module: %w", err)
	}

	for _, extra := range extras {
		if extra == nil {
			continue
		}
		if err := extra(builder); err != nil {
			return fmt.Errorf("install extra module: %w", err)
		}
	}

	pb, ok := pbapp.AppFromBuilder(builder)
	if !ok || pb == nil {
		return errors.New("pocketbase app is not available from builder")
	}

	pb.RootCmd.AddCommand(pbcmd.NewSuperuserCommand(pb))
	pb.RootCmd.AddCommand(newCoreServeCommand(pb, builder, cfg))
	pb.RootCmd.AddCommand(NewSetupSuperuserCommand(pb))
	pb.RootCmd.AddCommand(NewSetupUserCommand(pb))

	pb.OnTerminate().Bind(&hook.Handler[*pbcore.TerminateEvent]{
		Id: "pocketcargo-builder-stop-hooks",
		Func: func(e *pbcore.TerminateEvent) error {
			return builder.RunStopHooks(context.Background())
		},
	})

	return pb.Execute()
}

// MustRun is a convenience wrapper that logs + exits on error, suited
// for use directly from a binary's main() func.
func MustRun(extras ...ExtraInstaller) {
	if err := Run(extras...); err != nil {
		slog.Error("application stopped with error", "error", err)
		os.Exit(1)
	}
}

func newCoreServeCommand(app pbcore.App, builder *appkit.Builder, defaultCfg config.Config) *cobra.Command {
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

const defaultEnvFilePath = "./.env"

func loadStartupEnvFile() error {
	path := strings.TrimSpace(os.Getenv("POCKETCARGO_ENV_FILE"))
	if path == "" {
		path = defaultEnvFilePath
	}

	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if strings.TrimSpace(os.Getenv(key)) != "" {
			// Process env wins over file value.
			continue
		}
		value = strings.TrimSpace(value)
		if unquoted, err := strconv.Unquote(value); err == nil {
			value = unquoted
		}
		if err := os.Setenv(key, value); err != nil {
			return fmt.Errorf("set env %s: %w", key, err)
		}
	}
	return scanner.Err()
}
