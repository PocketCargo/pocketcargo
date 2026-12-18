package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pocketbase/pocketbase"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostsetup"
	"github.com/pocketcargo/pocketcargo/secretcodec"
)

func rootlessCloudInit(owner, publicKey string) (string, error) {
	script, err := hostsetup.AdminScript(owner, []byte(publicKey))
	if err != nil {
		return "", err
	}
	command, err := json.Marshal([]string{"bash", "-c", script})
	if err != nil {
		return "", err
	}
	return "#cloud-config\nssh_pwauth: false\ndisable_root: true\nruncmd:\n  - " + string(command) + "\n", nil
}

func dispatchRootless(ctx context.Context, pb *pocketbase.PocketBase, builder *appkit.Builder, record *core.Record) error {
	if status := record.GetString("status"); status == "deleting" || status == "deleted" {
		return errors.New("provider host is being deleted")
	}
	if record.GetString("provider") != "digitalocean" {
		return errors.New("rootless provisioning supports DigitalOcean only")
	}
	var spec domain.ProviderBootstrapSpec
	if err := record.UnmarshalJSONField("provider_bootstrap", &spec); err != nil {
		return errors.New("invalid saved provider bootstrap manifest")
	}
	if err := hostsetup.ValidateProviderSpec(&spec); err != nil {
		return err
	}
	providerID := record.GetString("provider_host_id")
	if providerID != "" && record.GetString("ip") != "" {
		return nil
	}
	if providerID == "" {
		if err := hostsetup.CheckProviderAssets(ctx, &spec); err != nil {
			return err
		}
	}
	if record.GetString("ssh_user") != spec.Owner || record.GetString("ssh_password") != "" {
		return errors.New("rootless provider host must use only its saved ordinary-owner SSH key")
	}
	sshKey, err := secretcodec.FromEnvironment().DecryptFor("host", "hosts.ssh_key", record.GetString("ssh_key"))
	if err != nil {
		return errors.New("invalid saved runtime-owner SSH key")
	}
	publicKey, err := hostexec.AuthorizedPublicKeyFromPrivate(sshKey)
	if err != nil {
		return errors.New("invalid saved runtime-owner SSH key")
	}
	userData, err := rootlessCloudInit(spec.Owner, publicKey)
	if err != nil {
		return err
	}
	provisioner, ok := builder.HostProvisioner("digitalocean")
	if !ok {
		return errors.New("DigitalOcean provisioner unavailable")
	}
	token, err := resolveToken("digitalocean")
	if err != nil {
		return err
	}
	result, provisionErr := provisioner.Provision(ctx, appkit.HostProvisionInput{Provider: "digitalocean", HostID: record.Id, ProviderHostID: providerID, Name: record.GetString("name"), Region: record.GetString("region"), Size: record.GetString("provider_size"), SSHPublicKey: publicKey, UserData: userData, Credentials: map[string]string{"token": token}})
	if result.ProviderHostID == "" {
		result.ProviderHostID = providerID
	}
	if result.ProviderHostID != "" || result.IP != "" {
		fresh, err := pb.FindRecordById("hosts", record.Id)
		if err == nil {
			if result.ProviderHostID != "" {
				fresh.Set("provider_host_id", result.ProviderHostID)
			}
			if result.IP != "" {
				fresh.Set("ip", result.IP)
			}
			if result.Region != "" {
				fresh.Set("region", result.Region)
			}
			err = pb.Save(fresh)
		}
		if err != nil {
			if providerID == "" && result.ProviderHostID != "" {
				cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				cleanupErr := provisioner.Destroy(cleanup, result.ProviderHostID, map[string]string{"token": token})
				cancel()
				if cleanupErr != nil {
					return errors.Join(err, fmt.Errorf("provider resource cleanup failed: %w", cleanupErr))
				}
			}
			return fmt.Errorf("persist provider identity: %w", err)
		}
	}
	if provisionErr != nil {
		return fmt.Errorf("DigitalOcean provisioning: %w", provisionErr)
	}
	if result.ProviderHostID == "" || result.IP == "" {
		return errors.New("DigitalOcean returned incomplete provisioning coordinates")
	}
	return nil
}
