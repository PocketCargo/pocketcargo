package domain

import "time"

type GroupStatus string

const (
	GroupStatusInit         GroupStatus = "init"
	GroupStatusPaid         GroupStatus = "paid"
	GroupStatusCreating     GroupStatus = "creating"
	GroupStatusProvisioning GroupStatus = "provisioning"
	GroupStatusRunning      GroupStatus = "running"
	GroupStatusMaintenance  GroupStatus = "maintenance"
	GroupStatusDeleting     GroupStatus = "deleting"
	GroupStatusDeleted      GroupStatus = "deleted"
	GroupStatusError        GroupStatus = "error"
)

type Group struct {
	ID           string
	UserID       string
	HostID       string
	Name         string
	Status       GroupStatus
	ErrorMessage string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}
