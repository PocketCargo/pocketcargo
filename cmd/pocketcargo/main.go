package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	pbcmd "github.com/pocketbase/pocketbase/cmd"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/coremod"
	"github.com/pocketcargo/pocketcargo/internal/buildinfo"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/pbapp"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Printf("PocketCargo %s (%s, %s)\n", buildinfo.Version, buildinfo.Commit, buildinfo.Date)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "host" {
		command := newHostCommand()
		command.SetArgs(os.Args[2:])
		if err := command.Execute(); err != nil {
			slog.Error("host command failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "install" {
		command := newInstallCommand()
		command.SetArgs(os.Args[2:])
		if err := command.Execute(); err != nil {
			fmt.Fprintln(os.Stderr, "install failed:", err)
			os.Exit(1)
		}
		return
	}
	if err := loadStartupEnvFile(); err != nil {
		slog.Error("failed to load env file", "error", err)
		os.Exit(1)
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

	if err := coremod.Install(builder); err != nil {
		slog.Error("failed to install core modules", "error", err)
		os.Exit(1)
	}

	pb, ok := pbapp.AppFromBuilder(builder)
	if !ok || pb == nil {
		slog.Error("pocketbase app is not available from builder")
		os.Exit(1)
	}

	pb.RootCmd.Version = buildinfo.Version
	pb.RootCmd.AddCommand(pbcmd.NewSuperuserCommand(pb))
	pb.RootCmd.AddCommand(newPocketCargoServeCommand(pb, builder, cfg))
	pb.RootCmd.AddCommand(newInitCommand(pb))
	pb.RootCmd.AddCommand(newInstallCommand())
	pb.RootCmd.AddCommand(coremod.NewSetupSuperuserCommand(pb))
	pb.RootCmd.AddCommand(coremod.NewSetupUserCommand(pb))
	pb.RootCmd.AddCommand(newDNSProviderCommand(pb))

	pb.OnTerminate().Bind(&hook.Handler[*core.TerminateEvent]{
		Id: "pocketcargo-builder-stop-hooks",
		Func: func(e *core.TerminateEvent) error {
			return builder.RunStopHooks(context.Background())
		},
	})

	if err := pb.Execute(); err != nil {
		slog.Error("application stopped with error", "error", err)
		os.Exit(1)
	}
}
