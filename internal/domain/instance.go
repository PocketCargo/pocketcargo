package domain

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
