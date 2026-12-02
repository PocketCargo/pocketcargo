package hostruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Report describes prerequisites only. It does not attach, install or migrate a host.
type Report struct {
	RuntimeAvailable bool                       `json:"runtime_available"`
	Profile          *domain.HostRuntimeProfile `json:"profile,omitempty"`
	Fingerprint      string                     `json:"ssh_host_key_fingerprint,omitempty"`
	Checks           []Check                    `json:"checks"`
}

// Probe discovers the owner's rootless endpoint without consulting Docker contexts
// or changing files, services, containers or daemon configuration.
func Probe(ctx context.Context, host *domain.Host) (Report, error) {
	report := Report{}
	if host == nil {
		return report, errors.New("host is required")
	}
	transport := *host
	transport.RuntimeProfile = nil
	runner, err := New(&transport)
	if err != nil {
		return report, err
	}
	result, err := runner.Shell(ctx, `set -eu
uname -s
if [ "$(uname -s)" != Linux ]; then exit 0; fi
id -un
id -u
id -g
getent passwd "$(id -u)" | cut -d: -f6
id -Gn
`, nil)
	report.Fingerprint = runner.Fingerprint()
	if err != nil {
		return report, fmt.Errorf("discover runtime owner: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(string(result.Stdout)), "\n")
	if len(lines) == 1 && lines[0] != "Linux" {
		report.Checks = append(report.Checks, Check{"linux", false, lines[0]})
		return report, nil
	}
	if len(lines) != 6 {
		return report, errors.New("invalid runtime identity response (Linux with getent is required)")
	}
	check := func(name string, ok bool, detail string) {
		report.Checks = append(report.Checks, Check{name, ok, detail})
	}
	check("linux", lines[0] == "Linux", lines[0])
	uid, uidErr := strconv.Atoi(lines[2])
	gid, gidErr := strconv.Atoi(lines[3])
	ordinary := uidErr == nil && gidErr == nil && uid > 0 && gid >= 0 && lines[1] != "root"
	check("ordinary_owner", ordinary, lines[1]+" (uid="+lines[2]+", gid="+lines[3]+")")
	privileged := false
	for _, group := range strings.Fields(lines[5]) {
		if group == "sudo" || group == "wheel" || group == "docker" || group == "root" {
			privileged = true
		}
	}
	check("dedicated_account", !privileged, "owner must not belong to sudo, wheel, docker or root groups")
	_, rootfulErr := runner.Run(ctx, Command{Program: "/bin/sh", Args: []string{"-c", `test ! -S /var/run/docker.sock || test ! -w /var/run/docker.sock`}})
	check("no_rootful_socket_access", rootfulErr == nil, "owner must not have write access to the system Docker socket")

	if lines[0] != "Linux" || !ordinary {
		return report, nil
	}
	p := &domain.HostRuntimeProfile{Version: 1, Kind: Rootless, OwnerUser: lines[1], OwnerUID: uid, OwnerGID: gid, HomeDir: lines[4], RuntimeDir: fmt.Sprintf("/run/user/%d", uid)}
	p.DockerSocket = path.Join(p.RuntimeDir, "docker.sock")
	p.InstanceRoot = path.Join(p.HomeDir, ".local/share/pocketcargo/instances")
	p.StateRoot = path.Join(p.HomeDir, ".local/share/pocketcargo/state")
	p.ConfigRoot = path.Join(p.HomeDir, ".config/pocketcargo")
	result, err = runner.Run(ctx, Command{Program: "/bin/sh", Args: []string{"-c", `PATH="$1/bin:/usr/local/bin:/usr/bin:/bin"; export PATH; command -v docker`, "probe", p.HomeDir}})
	if err != nil {
		check("docker_binary", false, "Docker CLI unavailable in owner home/bin or system PATH")
		return report, nil
	}
	p.DockerBinary = strings.TrimSpace(string(result.Stdout))
	if err = Validate(p); err != nil {
		return report, fmt.Errorf("invalid discovered runtime: %w", err)
	}
	identity, identityErr := runner.Run(ctx, Command{Program: "/bin/cat", Args: []string{"/etc/machine-id"}})
	machine := strings.TrimSpace(string(identity.Stdout))
	decoded, decodeErr := hex.DecodeString(machine)
	identityOK := identityErr == nil && decodeErr == nil && len(decoded) == 16
	check("machine_identity", identityOK, "stable machine identity for duplicate attachment detection")
	if identityOK {
		sum := sha256.Sum256(decoded)
		p.MachineID = hex.EncodeToString(sum[:])
	}
	report.Profile = p
	transport.RuntimeProfile = p
	transport.SSHKeyFingerprint = report.Fingerprint
	runner, err = New(&transport)
	if err != nil {
		return report, err
	}
	_, err = runner.Run(ctx, Command{Program: "/bin/sh", Args: []string{"-c", `test -S "$1" && test "$(stat -c %u "$1")" = "$2"`, "probe", p.DockerSocket, strconv.Itoa(uid)}})
	check("owner_socket", err == nil, p.DockerSocket)
	if err != nil {
		return report, nil
	}
	result, err = runner.Docker(ctx, "info", "--format", "{{json .}}")
	if err != nil {
		check("docker_info", false, "explicit owner socket is not reachable")
		return report, nil
	}
	var info struct {
		ServerVersion   string
		SecurityOptions []string
		CgroupDriver    string
		CgroupVersion   string
	}
	if err = json.Unmarshal(result.Stdout, &info); err != nil {
		return report, errors.New("invalid Docker info response")
	}
	rootless := false
	for _, option := range info.SecurityOptions {
		if option == "name=rootless" {
			rootless = true
		}
	}
	check("rootless_daemon", rootless, "Docker "+info.ServerVersion)
	check("cgroup_driver", info.CgroupVersion == "2" && info.CgroupDriver == "systemd", "cgroup "+info.CgroupVersion+" / "+info.CgroupDriver+" (prerequisite; enforcement requires workload verification)")
	result, err = runner.Run(ctx, Command{Program: "loginctl", Args: []string{"show-user", strconv.Itoa(uid), "--property=Linger", "--value"}})
	check("linger", err == nil && strings.TrimSpace(string(result.Stdout)) == "yes", "user services must survive logout and start at boot")
	result, err = runner.Run(ctx, Command{Program: "systemctl", Args: []string{"--user", "is-enabled", "docker.service"}})
	check("docker_boot", err == nil && strings.TrimSpace(string(result.Stdout)) == "enabled", "docker.service must be enabled for the owner")
	report.RuntimeAvailable = true
	for _, item := range report.Checks {
		if !item.OK {
			report.RuntimeAvailable = false
		}
	}
	return report, nil
}
