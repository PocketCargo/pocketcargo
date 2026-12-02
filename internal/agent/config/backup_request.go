package config

import (
	"errors"
	"regexp"
	"strings"
)

// BackupRequest identifies a controller-allocated backup before upload/reporting.
// An empty request is the standalone/cron daily-full operation.
type BackupRequest struct {
	BackupID string
	TaskID   string
	Type     string
}

func (r BackupRequest) Normalize() (BackupRequest, error) {
	r.BackupID = strings.TrimSpace(r.BackupID)
	r.TaskID = strings.TrimSpace(r.TaskID)
	r.Type = strings.TrimSpace(r.Type)
	if r.BackupID == "" {
		if r.TaskID != "" || r.Type != "" {
			return r, errors.New("backup identity requires backup_id")
		}
		r.Type = "daily_full"
		return r, nil
	}
	id := regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
	if !id.MatchString(r.BackupID) || (r.TaskID != "" && !id.MatchString(r.TaskID)) {
		return r, errors.New("invalid backup identity")
	}
	switch r.Type {
	case "manual", "final_on_stop", "daily_full":
	default:
		return r, errors.New("invalid backup type")
	}
	return r, nil
}

func (r BackupRequest) Args() ([]string, error) {
	normalized, err := r.Normalize()
	if err != nil {
		return nil, err
	}
	if normalized.BackupID == "" {
		return nil, nil
	}
	return []string{"-backup-id", normalized.BackupID, "-backup-task-id", normalized.TaskID, "-backup-type", normalized.Type}, nil
}
