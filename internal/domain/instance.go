package domain

import "strings"

import "time"

type InstanceStatus string

const (
	InstanceStatusStopped   InstanceStatus = "stopped"
	InstanceStatusRunning   InstanceStatus = "running"
	InstanceStatusMigrating InstanceStatus = "migrating"
	InstanceStatusDeleted   InstanceStatus = "deleted"
	InstanceStatusError     InstanceStatus = "error"
)

type RetentionState string

const (
	RetentionStateActive  RetentionState = "active"
	RetentionStateStopped RetentionState = "stopped"
	RetentionStateDeleted RetentionState = "deleted"
)

type Instance struct {
	ID                     string
	GroupID                string
	Name                   string
	Image                  string
	ImageName              string
	ImageVersion           string
	ImageDigest            string
	ReleasePrepared        bool
	BackupMode             string
	CORSOrigins            string
	Status                 InstanceStatus
	RetentionState         RetentionState
	HostPort               int
	ContainerID            string
	Domain                 string
	DefaultDomain          string
	DomainDNSManaged       bool
	DomainCertMode         string
	DomainTLSCert          string
	DomainTLSKey           string
	DiskLimitMB            int
	BackupPurgeAfter       *time.Time
	StoppedAt              *time.Time
	LastErrorMessage       string
	CurrentVersionID       string
	CurrentGeneration      string
	CurrentStorageSnapshot string
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

// DeletedInstanceName returns a unique name for a soft-deleted instance so
// its original shard name can be reused within the same VPS/group.
func DeletedInstanceName(name, id string) string {
	return DeletedResourceName(name, id, "instance")
}

// DeletedResourceName returns a unique name for a soft-deleted resource so the
// original name can be reused without tripping unique indexes.
func DeletedResourceName(name, id, fallback string) string {
	const maxNameLen = 200
	suffix := "-deleted-" + strings.TrimSpace(id)
	base := strings.TrimSpace(name)
	if base == "" {
		base = strings.TrimSpace(fallback)
	}
	if base == "" {
		base = "resource"
	}
	if strings.HasSuffix(base, suffix) {
		return base
	}
	maxBase := maxNameLen - len([]rune(suffix))
	if maxBase < 1 {
		maxBase = 1
	}
	runes := []rune(base)
	if len(runes) > maxBase {
		base = string(runes[:maxBase])
	}
	return base + suffix
}
