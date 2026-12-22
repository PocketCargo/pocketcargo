package httpapi

import (
	"errors"

	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
	backupagentapi "github.com/pocketcargo/pocketcargo/internal/api/http/backupagent"
	backupsapi "github.com/pocketcargo/pocketcargo/internal/api/http/backups"
	cliauthapi "github.com/pocketcargo/pocketcargo/internal/api/http/cliauth"
	groupsapi "github.com/pocketcargo/pocketcargo/internal/api/http/groups"
	hostsapi "github.com/pocketcargo/pocketcargo/internal/api/http/hosts"
	imagesapi "github.com/pocketcargo/pocketcargo/internal/api/http/images"
	instancesapi "github.com/pocketcargo/pocketcargo/internal/api/http/instances"
	settingsapi "github.com/pocketcargo/pocketcargo/internal/api/http/settings"
	tasksapi "github.com/pocketcargo/pocketcargo/internal/api/http/tasks"
	vpsapi "github.com/pocketcargo/pocketcargo/internal/api/http/vps"
	"github.com/pocketcargo/pocketcargo/internal/pbapp"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

type Module struct{}

func NewModule() appkit.Module {
	return Module{}
}

func (Module) Name() string {
	return "httpapi"
}

func (Module) Register(builder *appkit.Builder) error {
	runtime, ok := pbapp.RuntimeFromBuilder(builder)
	if !ok || runtime == nil {
		return errors.New("pbapp runtime is required before httpapi")
	}

	resolve := func() (service.Services, error) {
		if runtime.App == nil {
			return service.Services{}, errors.New("pocketbase app is not ready")
		}
		repos := pbstore.NewRepositories(runtime.App)
		return service.NewServices(repos, runtime.App), nil
	}

	capabilities := builder.Capabilities()
	localHostEnabled := true
	if value, ok := capabilities.Capabilities["local_host"]; ok {
		localHostEnabled = value
	}

	hostsapi.Register(builder, resolve)
	groupsapi.Register(builder, resolve)
	backupsapi.Register(builder, resolve)
	imagesapi.Register(builder, func() pbcore.App { return runtime.App })
	settingsapi.Register(builder, func() pbcore.App { return runtime.App })
	tasksapi.Register(builder, resolve)
	cliauthapi.Register(builder, func() pbcore.App {
		return runtime.App
	})
	// HMAC configuration is validated per agent request: the secret may live
	// in the encrypted settings table rather than the process environment.
	backupagentapi.Register(builder, resolve, func() pbcore.App {
		return runtime.App
	})

	instancesapi.Register(builder, resolve, instancesapi.RegisterOptions{
		ResolveCoreApp: func() pbcore.App {
			return runtime.App
		},
	})
	vpsapi.Register(builder, resolve, vpsapi.RegisterOptions{
		LocalHostEnabled: localHostEnabled,
	})

	return nil
}
