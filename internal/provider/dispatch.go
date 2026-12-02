// Package provider wires first-boot provisioning and resource deletion hooks.
// Explicit rootless hosts retain a saved ordinary-owner key and installation
// manifest; legacy records keep the earlier password bootstrap. Both persist
// provider identity/IP so interrupted tasks can resume the same cloud resource.
// Installation tokens are resolved at dispatch time, outside task payloads.
package provider

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/pocketbase/pocketbase"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/pbapp"
	"github.com/pocketcargo/pocketcargo/secretcodec"
)

// Register wires the pre-bootstrap and pre-destroy hooks into the
// appkit builder. Must be called after provisioners themselves are
// registered (the hooks look them up at fire time, but the wiring
// order keeps surprises out of the logs).
func Register(builder *appkit.Builder) error {
	if builder == nil {
		return nil
	}
	builder.RegisterHostPreBootstrapHook("provider-dispatch", dispatchHook(builder))
	builder.RegisterHostPreDestroyHook("provider-destroy", destroyHook(builder))
	return nil
}

func dispatchHook(builder *appkit.Builder) appkit.HostPreBootstrapHook {
	return func(ctx context.Context, hostID string) error {
		pb := pocketBase(builder)
		if pb == nil {
			return errors.New("provider dispatch: pocketbase app not available")
		}
		return dispatch(ctx, pb, builder, hostID)
	}
}

func dispatch(ctx context.Context, pb *pocketbase.PocketBase, builder *appkit.Builder, hostID string) error {
	record, err := pb.FindRecordById("hosts", hostID)
	if err != nil {
		return fmt.Errorf("provider dispatch: load host %s: %w", hostID, err)
	}
	if record == nil {
		return nil
	}

	provider := strings.TrimSpace(record.GetString("provider"))
	if provider == "" {
		// Not a provider-managed host — let core's standard
		// SSH/local bootstrap proceed with the existing IP.
		return nil
	}

	if record.GetString("setup_mode") == "provider_rootless" {
		return dispatchRootless(ctx, pb, builder, record)
	}
	providerHostID := strings.TrimSpace(record.GetString("provider_host_id"))
	if providerHostID != "" && strings.TrimSpace(record.GetString("ip")) != "" {
		// The provider resource is ready. Bootstrap retries can use the
		// persisted host connection details without contacting the provider.
		return nil
	}

	p, ok := builder.HostProvisioner(provider)
	if !ok {
		return fmt.Errorf("provider dispatch: no provisioner registered for %q", provider)
	}

	token, err := resolveToken(provider)
	if err != nil {
		return err
	}

	codec := secretcodec.New(os.Getenv("POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY"))
	rootPassword := ""
	savedPassword := strings.TrimSpace(record.GetString("ssh_password"))
	if savedPassword != "" {
		rootPassword, err = codec.Decrypt(savedPassword)
		if err != nil {
			return fmt.Errorf("provider dispatch: decrypt saved root password: %w", err)
		}
		if rootPassword == "" {
			return errors.New("provider dispatch: saved root password is empty")
		}
	} else {
		rootPassword, err = randomRootPassword()
		if err != nil {
			return fmt.Errorf("provider dispatch: generate root password: %w", err)
		}
	}
	// Check encryption configuration before creating a paid resource.
	encryptedPassword, err := codec.Encrypt(rootPassword)
	if err != nil {
		return fmt.Errorf("provider dispatch: encrypt root password: %w", err)
	}
	if savedPassword == "" {
		// Persist the same password before the provider request. If the
		// request succeeds but its response is lost, a later tag lookup can
		// recover the Droplet and continue with the password it received.
		record.Set("ssh_user", "root")
		record.Set("ssh_port", 22)
		record.Set("ssh_password", encryptedPassword)
		if err := pb.Save(record); err != nil {
			return fmt.Errorf("provider dispatch: save generated root password before provisioning: %w", err)
		}
	}

	name := strings.TrimSpace(record.GetString("name"))
	region := strings.TrimSpace(record.GetString("region"))
	// An empty provider_size selects the provisioner's default.
	size := strings.TrimSpace(record.GetString("provider_size"))

	result, err := p.Provision(ctx, appkit.HostProvisionInput{
		Provider:       provider,
		HostID:         hostID,
		ProviderHostID: providerHostID,
		Region:         region,
		Size:           size,
		Name:           name,
		Credentials: map[string]string{
			"token":         token,
			"root_password": rootPassword,
		},
	})
	if result.ProviderHostID == "" {
		result.ProviderHostID = providerHostID
	}

	if result.ProviderHostID != "" {
		record.Set("provider_host_id", result.ProviderHostID)
	}
	if result.IP != "" {
		record.Set("ip", result.IP)
	}
	if result.Region != "" {
		record.Set("region", result.Region)
	}
	if result.ProviderHostID != "" || result.IP != "" {
		record.Set("ssh_user", "root")
		record.Set("ssh_port", 22)
		record.Set("ssh_password", encryptedPassword)

		if saveErr := pb.Save(record); saveErr != nil {
			if providerHostID == "" && result.ProviderHostID != "" {
				cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				cleanupErr := p.Destroy(cleanupCtx, result.ProviderHostID, map[string]string{"token": token})
				cancel()
				if cleanupErr != nil {
					return fmt.Errorf("provider dispatch: save host record after provision: %w (cleanup of provider resource %s also failed: %v)", saveErr, result.ProviderHostID, cleanupErr)
				}
			}
			return fmt.Errorf("provider dispatch: save host record after provision: %w", saveErr)
		}
	}
	if err != nil {
		return fmt.Errorf("provider dispatch: provision via %s: %w", provider, err)
	}
	if result.ProviderHostID == "" || result.IP == "" {
		return fmt.Errorf("provider dispatch: %s provisioner returned an incomplete result", provider)
	}
	return nil
}

func destroyHook(builder *appkit.Builder) appkit.HostPreDestroyHook {
	return func(ctx context.Context, hostID string) error {
		pb := pocketBase(builder)
		if pb == nil {
			return errors.New("provider destroy: pocketbase app not available")
		}
		return destroy(ctx, pb, builder, hostID)
	}
}

func destroy(ctx context.Context, pb *pocketbase.PocketBase, builder *appkit.Builder, hostID string) error {
	record, err := pb.FindRecordById("hosts", hostID)
	if err != nil {
		return fmt.Errorf("provider destroy: load host %s: %w", hostID, err)
	}
	if record == nil {
		return nil
	}

	provider := strings.TrimSpace(record.GetString("provider"))
	providerHostID := strings.TrimSpace(record.GetString("provider_host_id"))
	if provider == "" {
		// Bring-your-own-host or provisioning never reached the
		// droplet-created step; nothing for the provider hook to do.
		return nil
	}

	if providerHostID == "" && record.GetString("setup_mode") != "provider_rootless" {
		return nil
	}
	p, ok := builder.HostProvisioner(provider)
	if !ok {
		// Provisioner gone (binary downgraded, plugin removed); we
		// can't safely delete the cloud resource without it. Surface
		// loudly so an operator can clean up by hand.
		return fmt.Errorf("provider destroy: no provisioner registered for %q (would leak %s)", provider, providerHostID)
	}

	token, err := resolveToken(provider)
	if err != nil {
		return err
	}

	if providerHostID == "" && record.GetString("setup_mode") == "provider_rootless" {
		finder, ok := p.(interface {
			FindHost(context.Context, string, map[string]string) (string, error)
		})
		if !ok {
			return errors.New("provider cannot reconcile an unfinished host before deletion")
		}
		providerHostID, err = finder.FindHost(ctx, hostID, map[string]string{"token": token})
		if err != nil {
			return fmt.Errorf("reconcile unfinished provider host: %w", err)
		}
	}
	if providerHostID == "" {
		return nil
	}
	if err := p.Destroy(ctx, providerHostID, map[string]string{"token": token}); err != nil {
		return fmt.Errorf("provider destroy: %s destroy %s: %w", provider, providerHostID, err)
	}

	// Clear provider_host_id so retries / orphan sweeps don't try to
	// re-delete a droplet that's already gone.
	record.Set("provider_host_id", "")
	if err := pb.Save(record); err != nil {
		return fmt.Errorf("provider destroy: clear provider_host_id on host %s: %w", hostID, err)
	}
	return nil
}

func resolveToken(provider string) (string, error) {
	envName := "POCKETCARGO_" + strings.ToUpper(provider) + "_TOKEN"
	token := strings.TrimSpace(os.Getenv(envName))
	if token == "" {
		// Keep local development configurations usable during the merge.
		token = strings.TrimSpace(os.Getenv("POCKETCARGO_PRO_" + strings.ToUpper(provider) + "_TOKEN"))
	}
	if token == "" {
		return "", fmt.Errorf("provider dispatch: %s not configured", envName)
	}
	return token, nil
}

func pocketBase(builder *appkit.Builder) *pocketbase.PocketBase {
	runtime, ok := pbapp.RuntimeFromBuilder(builder)
	if !ok || runtime == nil {
		return nil
	}
	return runtime.App
}

func randomRootPassword() (string, error) {
	// 24 base64 chars of entropy + a fixed suffix so the password
	// always satisfies DigitalOcean's minimum-class requirement
	// (at least one upper, lower, digit). Cloud-init treats the
	// value verbatim, so character set restrictions don't matter
	// beyond the provider's API validation.
	buf := make([]byte, 18)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "Pc-" + base64.RawURLEncoding.EncodeToString(buf) + "9", nil
}
