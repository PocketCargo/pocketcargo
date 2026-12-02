package coremod

import (
	"runtime"

	"github.com/pocketcargo/pocketcargo/appkit"
	httpapi "github.com/pocketcargo/pocketcargo/internal/api/http"
	"github.com/pocketcargo/pocketcargo/internal/pbapp"
	"github.com/pocketcargo/pocketcargo/internal/provider"
	"github.com/pocketcargo/pocketcargo/internal/runtime/platform"
	"github.com/pocketcargo/pocketcargo/internal/taskexec"
)

func Install(builder *appkit.Builder) error {
	inContainer := platform.InContainer()
	localHostEnabled := runtime.GOOS == "linux" && !inContainer
	builder.RegisterCapability("local_host", localHostEnabled)
	builder.RegisterCapability("ssh_host", true)
	builder.RegisterCapability("provider_host_create", true)
	builder.RegisterCapability("multi_host", true)
	builder.RegisterCapability("multi_user", false)
	builder.RegisterCapability("shared_host", false)
	builder.RegisterCapability("billing", false)
	builder.RegisterCapability("free_trial", false)
	builder.RegisterCapability("container_runtime", inContainer)

	for _, module := range []appkit.Module{
		pbapp.NewModule(),
		httpapi.NewModule(),
		taskexec.NewModule(),
	} {
		if err := builder.Install(module); err != nil {
			return err
		}
	}
	if err := provider.RegisterProvisioners(builder); err != nil {
		return err
	}
	if err := provider.Register(builder); err != nil {
		return err
	}

	return nil
}
