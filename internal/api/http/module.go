package httpapi

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
	backupagentapi "github.com/pocketcargo/pocketcargo/internal/api/http/backupagent"
	backupsapi "github.com/pocketcargo/pocketcargo/internal/api/http/backups"
	cliauthapi "github.com/pocketcargo/pocketcargo/internal/api/http/cliauth"
	groupsapi "github.com/pocketcargo/pocketcargo/internal/api/http/groups"
	hostsapi "github.com/pocketcargo/pocketcargo/internal/api/http/hosts"
	imagesapi "github.com/pocketcargo/pocketcargo/internal/api/http/images"
	instancesapi "github.com/pocketcargo/pocketcargo/internal/api/http/instances"
	vpsapi "github.com/pocketcargo/pocketcargo/internal/api/http/vps"
	"github.com/pocketcargo/pocketcargo/internal/pbapp"
	dnsruntime "github.com/pocketcargo/pocketcargo/internal/runtime/dns"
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
	cliauthapi.Register(builder, func() pbcore.App {
		return runtime.App
	})
	if err := backupagentapi.RequireHMACSecret(); err != nil {
		return fmt.Errorf("httpapi: %w", err)
	}
	backupagentapi.Register(builder, resolve, func() pbcore.App {
		return runtime.App
	})
	dnsMode := strings.ToLower(strings.TrimSpace(os.Getenv("POCKETCARGO_DNS_MODE")))
	if dnsMode == "" {
		dnsMode = "none"
	}
	switch dnsMode {
	case "none", "manual", "cloudflare":
	default:
		return errors.New("invalid POCKETCARGO_DNS_MODE: supported values are none, manual, cloudflare")
	}

	var dnsUpserter interface {
		Enabled() bool
		UpsertARecord(context.Context, string, string) error
	}
	if dnsMode == "cloudflare" {
		dnsUpserter = dnsruntime.NewCloudflareFromEnv()
	}

	instancesapi.Register(builder, resolve, instancesapi.RegisterOptions{
		DNSUpserter: dnsUpserter,
		DNSMode:     dnsMode,
		ResolveCoreApp: func() pbcore.App {
			return runtime.App
		},
	})
	vpsapi.Register(builder, resolve, vpsapi.RegisterOptions{
		LocalHostEnabled: localHostEnabled,
	})

	return nil
}
