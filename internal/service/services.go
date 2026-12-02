package service

import (
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/service/backupservice"
	"github.com/pocketcargo/pocketcargo/internal/service/groupservice"
	"github.com/pocketcargo/pocketcargo/internal/service/hostservice"
	"github.com/pocketcargo/pocketcargo/internal/service/instanceservice"
	"github.com/pocketcargo/pocketcargo/internal/service/taskservice"
	"github.com/pocketcargo/pocketcargo/internal/store"
)

type Services struct {
	App       pbcore.App
	Hosts     *hostservice.Service
	Groups    *groupservice.Service
	Instances *instanceservice.Service
	Tasks     *taskservice.Service
	Backups   *backupservice.Service
}

func NewServices(repos store.Repositories, app ...pbcore.App) Services {
	services := Services{
		Hosts:     hostservice.New(repos),
		Groups:    groupservice.New(repos),
		Instances: instanceservice.New(repos),
		Tasks:     taskservice.New(repos),
		Backups:   backupservice.New(repos),
	}
	if len(app) > 0 {
		services.App = app[0]
	}
	return services
}
