// Package digitalocean implements appkit.HostProvisioner against the DO API.
// It accepts first-boot user data and preserves the legacy root-password payload
// for callers that do not supply it. Partial results retain a resource identity;
// stable PocketCargo host tags reconcile interrupted create requests.
// The token is supplied per call, never included in first-boot user data.
package digitalocean

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pocketcargo/pocketcargo/appkit"
)

const (
	defaultAPIBase   = "https://api.digitalocean.com/v2"
	defaultImage     = "ubuntu-24-04-x64"
	defaultRegion    = "sgp1"
	defaultSize      = "s-1vcpu-1gb"
	pollInterval     = 5 * time.Second
	pollTimeout      = 5 * time.Minute
	managedTagPrefix = "pocketcargo"
	managedHostTag   = "pocketcargo-host-"
)

// Provisioner is the DigitalOcean implementation of HostProvisioner.
// Zero value is safe to use; APIBase defaults to DigitalOcean's
// production endpoint. Override APIBase in tests to point at a mock.
type Provisioner struct {
	APIBase  string
	Client   *http.Client
	PollWait time.Duration
	PollMax  time.Duration
}

func New() *Provisioner {
	return &Provisioner{
		APIBase:  defaultAPIBase,
		Client:   &http.Client{Timeout: 30 * time.Second},
		PollWait: pollInterval,
		PollMax:  pollTimeout,
	}
}

// Name is the stable identifier matched against the host record's
// `provider` field (set by the provider host API when creating a
// provider-managed host).
func (p *Provisioner) Name() string { return "digitalocean" }

// Provision creates an Ubuntu droplet with the supplied first-boot user data
// (or the legacy password payload when omitted) and returns the resulting droplet
// ID + public IP. When ProviderHostID is set, it resumes readiness checks
// for that droplet instead of creating another one.
//
// Required Input fields:
//   - Name (becomes the droplet hostname)
//   - Region (DO region slug, e.g. "sgp1"; defaults to "sgp1" if empty)
//   - Size (DO size slug, e.g. "s-1vcpu-1gb"; defaults if empty)
//   - Credentials["token"] — DO API token
//   - UserData, or Credentials["root_password"] for the legacy bootstrap
//
// Optional:
//   - HostID — PocketCargo host ID used to look up a previously-created droplet by tag
//   - ProviderHostID — resume readiness checks for a known droplet ID
//   - Credentials["image"] — DO image slug (defaults to ubuntu-24-04-x64)
//   - Credentials["tag"] — extra droplet tag; "pocketcargo" is
//     always applied for orphan-cleanup audit trails.
func (p *Provisioner) Provision(ctx context.Context, in appkit.HostProvisionInput) (appkit.HostProvisionResult, error) {
	token := strings.TrimSpace(in.Credentials["token"])
	if token == "" {
		return appkit.HostProvisionResult{}, errors.New("digitalocean: missing api token in credentials")
	}
	name := strings.TrimSpace(in.Name)
	providerHostID := strings.TrimSpace(in.ProviderHostID)
	hostID := strings.TrimSpace(in.HostID)
	if providerHostID == "" && name == "" {
		return appkit.HostProvisionResult{}, errors.New("digitalocean: missing droplet name")
	}
	region := strings.TrimSpace(in.Region)
	if region == "" {
		region = defaultRegion
	}
	size := strings.TrimSpace(in.Size)
	if size == "" {
		size = defaultSize
	}
	image := strings.TrimSpace(in.Credentials["image"])
	if image == "" {
		image = defaultImage
	}
	tags := []string{managedTagPrefix}
	if hostID != "" {
		tags = append(tags, managedHostTag+hostID)
	}
	if extra := strings.TrimSpace(in.Credentials["tag"]); extra != "" {
		tags = append(tags, extra)
	}

	if providerHostID == "" && hostID != "" {
		existingID, err := p.findDropletByHostTag(ctx, token, hostID)
		if err != nil {
			return appkit.HostProvisionResult{}, fmt.Errorf("find existing droplet for host %s: %w", hostID, err)
		}
		if existingID > 0 {
			providerHostID = strconv.FormatInt(existingID, 10)
		}
	}

	var dropletID int64
	if providerHostID != "" {
		parsedID, err := strconv.ParseInt(providerHostID, 10, 64)
		if err != nil || parsedID <= 0 {
			return appkit.HostProvisionResult{}, fmt.Errorf("digitalocean: invalid provider_host_id %q", providerHostID)
		}
		dropletID = parsedID
	} else {
		userData := in.UserData
		if userData == "" {
			rootPassword := strings.TrimSpace(in.Credentials["root_password"])
			if rootPassword == "" {
				return appkit.HostProvisionResult{}, errors.New("digitalocean: supply first-boot user data or legacy root_password")
			}
			userData = rootPasswordCloudInit(rootPassword)
		}
		if len(userData) > 32768 {
			return appkit.HostProvisionResult{}, errors.New("digitalocean: first-boot user data exceeds PocketCargo's limit")
		}

		body := map[string]any{
			"name":      name,
			"region":    region,
			"size":      size,
			"image":     image,
			"user_data": userData,
			"tags":      tags,
		}

		var created struct {
			Droplet struct {
				ID int64 `json:"id"`
			} `json:"droplet"`
		}
		if err := p.do(ctx, token, http.MethodPost, "/droplets", body, &created); err != nil {
			createErr := fmt.Errorf("create droplet: %w", err)
			if hostID == "" {
				return appkit.HostProvisionResult{}, createErr
			}
			// A network error may mean DO accepted the request but the
			// response never reached us. Reconcile by the unique host tag
			// before letting the task retry.
			recoveredID, lookupErr := p.findDropletByHostTag(ctx, token, hostID)
			if lookupErr != nil {
				return appkit.HostProvisionResult{}, errors.Join(createErr, fmt.Errorf("reconcile droplet by host tag: %w", lookupErr))
			}
			if recoveredID == 0 {
				return appkit.HostProvisionResult{}, createErr
			}
			created.Droplet.ID = recoveredID
		}
		if created.Droplet.ID == 0 {
			return appkit.HostProvisionResult{}, errors.New("digitalocean: empty droplet id in create response")
		}
		dropletID = created.Droplet.ID
	}

	result := appkit.HostProvisionResult{
		ProviderHostID: strconv.FormatInt(dropletID, 10),
		Region:         region,
	}
	ip, err := p.waitActive(ctx, token, dropletID)
	if err != nil {
		return result, err
	}

	result.IP = ip
	return result, nil
}

func (p *Provisioner) findDropletByHostTag(ctx context.Context, token string, hostID string) (int64, error) {
	tag := managedHostTag + strings.TrimSpace(hostID)
	if strings.TrimSpace(hostID) == "" {
		return 0, errors.New("missing PocketCargo host ID")
	}

	var response struct {
		Droplets []struct {
			ID int64 `json:"id"`
		} `json:"droplets"`
	}
	path := "/droplets?tag_name=" + url.QueryEscape(tag) + "&per_page=200"
	if err := p.do(ctx, token, http.MethodGet, path, nil, &response); err != nil {
		return 0, err
	}
	if len(response.Droplets) > 1 {
		ids := make([]string, 0, len(response.Droplets))
		for _, droplet := range response.Droplets {
			ids = append(ids, strconv.FormatInt(droplet.ID, 10))
		}
		return 0, fmt.Errorf("multiple droplets found for host tag %q: %s", tag, strings.Join(ids, ", "))
	}
	if len(response.Droplets) == 0 || response.Droplets[0].ID <= 0 {
		return 0, nil
	}
	return response.Droplets[0].ID, nil
}

// Destroy deletes the droplet identified by providerHostID. The
// credentials map must carry the API token under "token". Failures
// against DO are returned verbatim so callers can decide whether to
// retry or leak the droplet (followed up by tag-based sweep).
func (p *Provisioner) Destroy(ctx context.Context, providerHostID string, credentials map[string]string) error {
	id := strings.TrimSpace(providerHostID)
	if id == "" {
		return errors.New("digitalocean: missing provider_host_id")
	}
	token := strings.TrimSpace(credentials["token"])
	if token == "" {
		return errors.New("digitalocean: missing api token in credentials")
	}
	// Inline call instead of p.do so we can tolerate 404 (already
	// deleted) without parsing error strings. Destroy is on the
	// pre-destroy hook's retry path; a non-idempotent error here
	// would stall host deletion forever once the droplet is gone.
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, p.APIBase+"/droplets/"+id, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := p.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return fmt.Errorf("digitalocean DELETE /droplets/%s returned %d: %s", id, resp.StatusCode, strings.TrimSpace(string(body)))
}

func (p *Provisioner) waitActive(ctx context.Context, token string, id int64) (string, error) {
	deadline := time.Now().Add(p.PollMax)
	for {
		var detail struct {
			Droplet struct {
				Status   string `json:"status"`
				Networks struct {
					V4 []struct {
						IPAddress string `json:"ip_address"`
						Type      string `json:"type"`
					} `json:"v4"`
				} `json:"networks"`
			} `json:"droplet"`
		}
		if err := p.do(ctx, token, http.MethodGet, fmt.Sprintf("/droplets/%d", id), nil, &detail); err != nil {
			return "", fmt.Errorf("poll droplet %d: %w", id, err)
		}
		if detail.Droplet.Status == "active" {
			for _, net := range detail.Droplet.Networks.V4 {
				if net.Type == "public" && net.IPAddress != "" {
					return net.IPAddress, nil
				}
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("digitalocean: droplet %d did not become active within %s (last status=%q)", id, p.PollMax, detail.Droplet.Status)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(p.PollWait):
		}
	}
}

func (p *Provisioner) do(ctx context.Context, token string, method string, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	url := strings.TrimRight(p.APIBase, "/") + path
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := p.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return fmt.Errorf("digitalocean %s %s returned %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	if out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

// rootPasswordCloudInit returns the cloud-init user-data that enables
// password SSH login and sets the root password. The PocketCargo
// bootstrap script will tighten sshd back up after first boot if the
// host record has configure_ssh=true.
func rootPasswordCloudInit(password string) string {
	return fmt.Sprintf(`#cloud-config
ssh_pwauth: true
disable_root: false
chpasswd:
  expire: false
  users:
    - name: root
      password: %q
      type: text
`, password)
}

// FindHost reconciles a missing create response using the stable PocketCargo tag.
func (p *Provisioner) FindHost(ctx context.Context, hostID string, credentials map[string]string) (string, error) {
	token := strings.TrimSpace(credentials["token"])
	if token == "" {
		return "", errors.New("missing provider token")
	}
	id, err := p.findDropletByHostTag(ctx, token, hostID)
	if err != nil || id == 0 {
		return "", err
	}
	return strconv.FormatInt(id, 10), nil
}
