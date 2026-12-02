package provider

import (
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/provider/digitalocean"
)

// RegisterProvisioners installs the providers supported by PocketCargo.
func RegisterProvisioners(builder *appkit.Builder) error {
	if builder == nil {
		return nil
	}
	builder.RegisterHostProvisioner(digitalocean.New())
	return nil
}
