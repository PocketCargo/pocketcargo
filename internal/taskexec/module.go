package taskexec

import (
	"context"
	"errors"
	"os"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/pbapp"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/settings"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

type Module struct{}

func NewModule() appkit.Module {
	return Module{}
}

func (Module) Name() string {
	return "taskexec"
}

func (Module) Register(builder *appkit.Builder) error {
	runtime, ok := pbapp.RuntimeFromBuilder(builder)
	if !ok || runtime == nil {
		return errors.New("pbapp runtime is required before taskexec")
	}

	var executor *Executor
	var workerLock *os.File
	releaseLock := func() {
		if workerLock != nil {
			_ = workerLock.Close()
			workerLock = nil
		}
	}
	runtime.App.OnTerminate().Bind(&hook.Handler[*core.TerminateEvent]{
		Id:       "pocketcargoTaskExecutorOnTerminate",
		Priority: -10000,
		Func: func(e *core.TerminateEvent) error {
			if executor != nil {
				executor.Stop()
			}
			releaseLock()
			return e.Next()
		},
	})

	builder.OnStart("taskexec", func(ctx context.Context) error {
		if runtime.App == nil {
			return errors.New("pocketbase app is not ready")
		}

		if !runtime.App.IsBootstrapped() {
			if err := runtime.App.Bootstrap(); err != nil {
				return err
			}
		}
		var err error
		workerLock, err = lockWorker(runtime.App.DataDir())
		if err != nil {
			return err
		}
		if err = runtime.App.RunAllMigrations(); err != nil {
			releaseLock()
			return err
		}
		if migratedHosts, migratedEnvs, migratedSettings, migratedDomains, migrateErr := pbstore.MigrateStoredSecrets(runtime.App); migrateErr != nil {
			releaseLock()
			return migrateErr
		} else if migratedHosts > 0 || migratedEnvs > 0 || migratedSettings > 0 || migratedDomains > 0 {
			builder.Logger().InfoContext(ctx, "upgraded stored secrets to active v2 key", "hosts", migratedHosts, "envs", migratedEnvs, "settings", migratedSettings, "instance_domains", migratedDomains)
		}
		if err = settings.Refresh(runtime.App); err != nil {
			releaseLock()
			return err
		}
		if err = recoverInterruptedTasks(ctx, runtime.App); err != nil {
			releaseLock()
			return err
		}
		repos := pbstore.NewRepositories(runtime.App)
		services := service.NewServices(repos, runtime.App)
		executor = NewExecutor(builder.Logger(), services, builder, builder)
		runtime.App.OnRecordAfterCreateSuccess("tasks").BindFunc(func(e *core.RecordEvent) error {
			notifyPendingTask(executor, e.Record)
			return e.Next()
		})
		runtime.App.OnRecordAfterUpdateSuccess("tasks").BindFunc(func(e *core.RecordEvent) error {
			notifyPendingTask(executor, e.Record)
			return e.Next()
		})
		executor.Start(ctx)
		return nil
	})

	builder.OnStop("taskexec", func(ctx context.Context) error {
		if runtime.App != nil {
			settings.Unbind(runtime.App)
		}
		if executor == nil {
			return nil
		}
		executor.Stop()
		executor = nil
		releaseLock()
		return nil
	})

	return nil
}

func notifyPendingTask(executor *Executor, record *core.Record) {
	if executor == nil || record == nil {
		return
	}
	if record.GetString("status") != "pending" {
		return
	}
	executor.Notify(record.Id)
}
