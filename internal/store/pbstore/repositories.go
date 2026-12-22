package pbstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/store"
	"github.com/pocketcargo/pocketcargo/secretcodec"
)

type baseRepository struct {
	app        core.App
	hostSecret *hostSecretCodec
}

type hostRepository struct {
	baseRepository
}

type groupRepository struct {
	baseRepository
}

type instanceRepository struct {
	baseRepository
}

type taskRepository struct {
	baseRepository
}

type backupRepository struct {
	baseRepository
}

func NewRepositories(app core.App) store.Repositories {
	base := baseRepository{
		app:        app,
		hostSecret: newHostSecretCodec(""),
	}

	return store.Repositories{
		Hosts:     &hostRepository{baseRepository: base},
		Groups:    &groupRepository{baseRepository: base},
		Instances: &instanceRepository{baseRepository: base},
		Tasks:     &taskRepository{baseRepository: base},
		Backups:   &backupRepository{baseRepository: base},
	}
}

func (r *hostRepository) GetByID(ctx context.Context, id string) (*domain.Host, error) {
	record, err := r.findRecord(ctx, "hosts", id)
	if err != nil {
		return nil, err
	}

	return hostFromRecord(record, r.hostSecret)
}

func (r *hostRepository) ListByUser(ctx context.Context, userID string, limit int) ([]*domain.Host, error) {
	if userID == "" {
		return []*domain.Host{}, nil
	}
	if limit <= 0 {
		limit = 100
	}

	records := []*core.Record{}
	query := r.app.RecordQuery("hosts").
		AndWhere(dbx.HashExp{"hosts.user": userID}).
		OrderBy("hosts.created ASC").
		Limit(int64(limit))
	if ctx != nil {
		query.WithContext(ctx)
	}

	if err := query.All(&records); err != nil {
		return nil, err
	}

	out := make([]*domain.Host, 0, len(records))
	for _, record := range records {
		host, convErr := hostFromRecord(record, r.hostSecret)
		if convErr != nil {
			return nil, convErr
		}
		out = append(out, host)
	}
	return out, nil
}

func (r *hostRepository) Save(ctx context.Context, host *domain.Host) error {
	if host == nil {
		return errors.New("host is nil")
	}

	encryptedSSHPassword, err := r.hostSecret.EncryptOptional(host.SSHPassword)
	if err != nil {
		return fmt.Errorf("encrypt ssh_password: %w", err)
	}
	encryptedSSHKey, err := r.hostSecret.EncryptSSHKey(host.SSHKey)
	if err != nil {
		return fmt.Errorf("encrypt ssh_key: %w", err)
	}

	record, err := r.upsertRecord(ctx, "hosts", host.ID, map[string]any{
		"user":                 host.UserID,
		"name":                 host.Name,
		"provider":             host.Provider,
		"provider_host_id":     host.ProviderHostID,
		"region":               host.Region,
		"provider_size":        host.ProviderSize,
		"access_mode":          string(host.AccessMode),
		"ip":                   host.IP,
		"ssh_user":             host.SSHUser,
		"ssh_port":             host.SSHPort,
		"ssh_key":              encryptedSSHKey,
		"ssh_password":         encryptedSSHPassword,
		"host_key_fingerprint": host.SSHKeyFingerprint,
		"configure_ssh":        host.ConfigureSSH,
		"setup_mode":           host.SetupMode,
		"provider_bootstrap":   host.ProviderBootstrap,
		"runtime_profile":      host.RuntimeProfile,
		"status":               string(host.Status),
		"error_message":        host.ErrorMessage,
	})
	if err != nil {
		return err
	}

	if err := applyHostRecord(host, record, r.hostSecret); err != nil {
		return err
	}
	return nil
}

func (r *groupRepository) GetByID(ctx context.Context, id string) (*domain.Group, error) {
	record, err := r.findRecord(ctx, "groups", id)
	if err != nil {
		return nil, err
	}

	return groupFromRecord(record), nil
}

func (r *groupRepository) ListByUser(ctx context.Context, userID string, limit int) ([]*domain.Group, error) {
	if userID == "" {
		return []*domain.Group{}, nil
	}
	if limit <= 0 {
		limit = 100
	}

	records := []*core.Record{}
	query := r.app.RecordQuery("groups").
		AndWhere(dbx.HashExp{"groups.user": userID}).
		OrderBy("groups.created ASC").
		Limit(int64(limit))
	if ctx != nil {
		query.WithContext(ctx)
	}

	if err := query.All(&records); err != nil {
		return nil, err
	}

	out := make([]*domain.Group, 0, len(records))
	for _, record := range records {
		out = append(out, groupFromRecord(record))
	}
	return out, nil
}

func (r *groupRepository) Save(ctx context.Context, group *domain.Group) error {
	if group == nil {
		return errors.New("group is nil")
	}

	record, err := r.upsertRecord(ctx, "groups", group.ID, map[string]any{
		"user":          group.UserID,
		"host":          group.HostID,
		"name":          group.Name,
		"status":        string(group.Status),
		"error_message": group.ErrorMessage,
	})
	if err != nil {
		return err
	}

	applyGroupRecord(group, record)
	return nil
}

func (r *instanceRepository) GetByID(ctx context.Context, id string) (*domain.Instance, error) {
	record, err := r.findRecord(ctx, "instances", id)
	if err != nil {
		return nil, err
	}

	return instanceFromRecord(record)
}

func (r *instanceRepository) ListByGroup(ctx context.Context, groupID string, limit int) ([]*domain.Instance, error) {
	return r.listByGroup(ctx, groupID, limit, true)
}

func (r *instanceRepository) ListActiveByGroup(ctx context.Context, groupID string, limit int) ([]*domain.Instance, error) {
	return r.listByGroup(ctx, groupID, limit, false)
}

func (r *instanceRepository) listByGroup(ctx context.Context, groupID string, limit int, includeDeleted bool) ([]*domain.Instance, error) {
	if groupID == "" {
		return []*domain.Instance{}, nil
	}
	if limit <= 0 {
		limit = 500
	}

	records := []*core.Record{}
	query := r.app.RecordQuery("instances").
		AndWhere(dbx.HashExp{"instances.group": groupID}).
		OrderBy("instances.created ASC").
		Limit(int64(limit))
	if !includeDeleted {
		query = query.AndWhere(dbx.NewExp("instances.retention_state != 'deleted' AND instances.status != 'deleted'"))
	}
	if ctx != nil {
		query.WithContext(ctx)
	}

	if err := query.All(&records); err != nil {
		return nil, err
	}

	out := make([]*domain.Instance, 0, len(records))
	for _, record := range records {
		instance, err := instanceFromRecord(record)
		if err != nil {
			return nil, err
		}
		out = append(out, instance)
	}
	return out, nil
}

func (r *instanceRepository) Delete(ctx context.Context, id string) error {
	record, err := r.findRecord(ctx, "instances", id)
	if err != nil {
		return err
	}
	return r.app.Delete(record)
}

func (r *instanceRepository) Save(ctx context.Context, instance *domain.Instance) error {
	if instance == nil {
		return errors.New("instance is nil")
	}

	encryptedDomainTLSKey := ""
	if strings.TrimSpace(instance.DomainTLSKey) != "" {
		encrypted, err := secretcodec.FromEnvironment().EncryptFor("instance-domain", "instances.domain_tls_key", instance.DomainTLSKey)
		if err != nil {
			return fmt.Errorf("encrypt domain_tls_key: %w", err)
		}
		encryptedDomainTLSKey = encrypted
	}

	values := map[string]any{
		"group":                    instance.GroupID,
		"name":                     instance.Name,
		"image":                    instance.Image,
		"image_name":               instance.ImageName,
		"image_version":            instance.ImageVersion,
		"image_digest":             instance.ImageDigest,
		"release_pending":          !instance.ReleasePrepared && instance.CurrentVersionID != "",
		"backup_mode":              instance.BackupMode,
		"cors_origins":             instance.CORSOrigins,
		"status":                   string(instance.Status),
		"retention_state":          string(instance.RetentionState),
		"host_port":                instance.HostPort,
		"container_id":             instance.ContainerID,
		"domain":                   instance.Domain,
		"default_domain":           instance.DefaultDomain,
		"domain_dns_managed":       instance.DomainDNSManaged,
		"domain_cert_mode":         instance.DomainCertMode,
		"domain_tls_cert":          instance.DomainTLSCert,
		"domain_tls_key":           encryptedDomainTLSKey,
		"disk_limit_mb":            instance.DiskLimitMB,
		"last_error_message":       instance.LastErrorMessage,
		"current_version_id":       instance.CurrentVersionID,
		"current_generation":       instance.CurrentGeneration,
		"current_storage_snapshot": instance.CurrentStorageSnapshot,
		"backup_purge_after":       nil,
		"stopped_at":               nil,
	}

	if instance.BackupPurgeAfter != nil {
		values["backup_purge_after"] = *instance.BackupPurgeAfter
	}
	if instance.StoppedAt != nil {
		values["stopped_at"] = *instance.StoppedAt
	}

	record, err := r.upsertRecord(ctx, "instances", instance.ID, values)
	if err != nil {
		return err
	}

	if err := applyInstanceRecord(instance, record); err != nil {
		return err
	}
	return nil
}

func (r *taskRepository) GetByID(ctx context.Context, id string) (*domain.Task, error) {
	record, err := r.findRecord(ctx, "tasks", id)
	if err != nil {
		return nil, err
	}

	return taskFromRecord(record)
}

func (r *taskRepository) Save(ctx context.Context, task *domain.Task) error {
	if task == nil {
		return errors.New("task is nil")
	}

	if task.Status == domain.TaskStatusPending && task.ScheduledAt == nil {
		now := types.NowDateTime().Time()
		task.ScheduledAt = &now
	}

	values := map[string]any{
		"type":            string(task.Type),
		"status":          string(task.Status),
		"instance":        task.InstanceID,
		"group":           task.GroupID,
		"host":            task.HostID,
		"worker_id":       task.WorkerID,
		"payload":         task.Payload,
		"idempotency_key": task.IdempotencyKey,
		"retry_count":     task.RetryCount,
		"max_retries":     task.MaxRetries,
		"error_message":   task.ErrorMessage,
		"scheduled_at":    nil,
		"started_at":      nil,
		"completed_at":    nil,
	}

	if task.ScheduledAt != nil {
		values["scheduled_at"] = *task.ScheduledAt
	}
	if task.StartedAt != nil {
		values["started_at"] = *task.StartedAt
	}
	if task.CompletedAt != nil {
		values["completed_at"] = *task.CompletedAt
	}

	record, err := r.upsertRecord(ctx, "tasks", task.ID, values)
	if err != nil {
		return err
	}

	loaded, err := taskFromRecord(record)
	if err != nil {
		return err
	}
	*task = *loaded
	return nil
}

func (r *taskRepository) ClaimPending(ctx context.Context, taskID string, workerID string) (bool, error) {
	if taskID == "" {
		return false, errors.New("task id is required")
	}

	now := types.NowDateTime().String()
	result, err := r.app.DB().NewQuery(`
		UPDATE {{tasks}}
		SET [[status]] = {:running},
		    [[worker_id]] = {:worker_id},
		    [[started_at]] = {:started_at},
		    [[completed_at]] = ''
		WHERE [[id]] = {:id}
		  AND [[status]] = {:pending}
		  AND ([[scheduled_at]] = '' OR [[scheduled_at]] <= {:now})
	`).Bind(dbx.Params{
		"id":         taskID,
		"pending":    string(domain.TaskStatusPending),
		"running":    string(domain.TaskStatusRunning),
		"worker_id":  workerID,
		"started_at": now,
		"now":        now,
	}).Execute()
	if err != nil {
		return false, err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}

	return affected == 1, nil
}

func (r *taskRepository) List(ctx context.Context, filter store.TaskFilter) ([]*domain.Task, error) {
	if strings.TrimSpace(filter.UserID) == "" {
		return []*domain.Task{}, nil
	}
	if filter.Limit <= 0 {
		filter.Limit = 100
	}
	if filter.Limit > 500 {
		filter.Limit = 500
	}

	// Tasks do not carry an owner column. Resolve ownership through their host,
	// group or instance association so deleted resources remain visible only to
	// the owner that still owns the parent records.
	conditions := []string{`(
		(tasks.host != '' AND tasks.host IN (SELECT hosts.id FROM hosts WHERE hosts.user = {:user}))
		OR (tasks."group" != '' AND tasks."group" IN (SELECT groups.id FROM groups WHERE groups.user = {:user}))
		OR (tasks.instance != '' AND tasks.instance IN (
			SELECT instances.id FROM instances
			JOIN groups ON groups.id = instances."group"
			WHERE groups.user = {:user}
		))
	)`}
	params := dbx.Params{"user": filter.UserID}
	if filter.Status != "" {
		conditions = append(conditions, "tasks.status = {:status}")
		params["status"] = string(filter.Status)
	}
	if filter.Type != "" {
		conditions = append(conditions, "tasks.type = {:type}")
		params["type"] = string(filter.Type)
	}
	if filter.InstanceID != "" {
		conditions = append(conditions, "tasks.instance = {:instance}")
		params["instance"] = filter.InstanceID
	}
	if filter.GroupID != "" {
		conditions = append(conditions, "tasks.\"group\" = {:group}")
		params["group"] = filter.GroupID
	}
	if filter.HostID != "" {
		conditions = append(conditions, "tasks.host = {:host}")
		params["host"] = filter.HostID
	}

	records := []*core.Record{}
	query := r.app.RecordQuery("tasks").
		AndWhere(dbx.NewExp(strings.Join(conditions, " AND "), params)).
		OrderBy("tasks.created DESC").
		Limit(int64(filter.Limit))
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&records); err != nil {
		return nil, err
	}

	out := make([]*domain.Task, 0, len(records))
	for _, record := range records {
		task, err := taskFromRecord(record)
		if err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	return out, nil
}

func (r *taskRepository) ListPendingDue(ctx context.Context, limit int) ([]*domain.Task, error) {
	if limit <= 0 {
		limit = 20
	}

	now := types.NowDateTime().String()
	records := []*core.Record{}
	query := r.app.RecordQuery("tasks").
		AndWhere(dbx.HashExp{"tasks.status": string(domain.TaskStatusPending)}).
		AndWhere(dbx.NewExp("(tasks.scheduled_at = '' OR tasks.scheduled_at <= {:now})", dbx.Params{"now": now})).
		OrderBy("tasks.created ASC").
		Limit(int64(limit))

	if ctx != nil {
		query.WithContext(ctx)
	}

	if err := query.All(&records); err != nil {
		return nil, err
	}

	out := make([]*domain.Task, 0, len(records))
	for _, record := range records {
		task, err := taskFromRecord(record)
		if err != nil {
			return nil, err
		}
		out = append(out, task)
	}

	return out, nil
}

func (r *backupRepository) GetByID(ctx context.Context, id string) (*domain.Backup, error) {
	record, err := r.findRecord(ctx, "backups", id)
	if err != nil {
		return nil, err
	}

	return backupFromRecord(record)
}

func (r *backupRepository) GetByTaskID(ctx context.Context, taskID string) (*domain.Backup, error) {
	if taskID == "" {
		return nil, sql.ErrNoRows
	}

	records := []*core.Record{}
	query := r.app.RecordQuery("backups").
		AndWhere(dbx.HashExp{"backups.task": taskID}).
		OrderBy("backups.created DESC").
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&records); err != nil {
		return nil, err
	}
	if len(records) == 0 || records[0] == nil {
		return nil, sql.ErrNoRows
	}

	return backupFromRecord(records[0])
}

func (r *backupRepository) ListByInstance(ctx context.Context, instanceID string, limit int) ([]*domain.Backup, error) {
	if instanceID == "" {
		return []*domain.Backup{}, nil
	}
	if limit <= 0 {
		limit = 100
	}

	records := []*core.Record{}
	query := r.app.RecordQuery("backups").
		AndWhere(dbx.HashExp{"backups.instance": instanceID}).
		OrderBy("backups.created DESC").
		Limit(int64(limit))
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&records); err != nil {
		return nil, err
	}

	out := make([]*domain.Backup, 0, len(records))
	for _, record := range records {
		backup, err := backupFromRecord(record)
		if err != nil {
			return nil, err
		}
		out = append(out, backup)
	}
	return out, nil
}

func (r *backupRepository) Save(ctx context.Context, backup *domain.Backup) error {
	if backup == nil {
		return errors.New("backup is nil")
	}

	values := map[string]any{
		"user":             backup.UserID,
		"instance":         backup.InstanceID,
		"task":             backup.TaskID,
		"type":             string(backup.Type),
		"status":           string(backup.Status),
		"db_generation":    backup.DBGeneration,
		"storage_snapshot": backup.StorageSnapshotID,
		"storage_path":     backup.StoragePath,
		"file_size":        backup.FileSize,
		"error_message":    backup.ErrorMessage,
		"meta":             backup.Meta,
	}

	record, err := r.upsertRecord(ctx, "backups", backup.ID, values)
	if err != nil {
		return err
	}

	loaded, err := backupFromRecord(record)
	if err != nil {
		return err
	}
	*backup = *loaded
	return nil
}

func (r *backupRepository) Delete(ctx context.Context, backupID string) error {
	if strings.TrimSpace(backupID) == "" {
		return errors.New("backup id is required")
	}
	record, err := r.findRecord(ctx, "backups", backupID)
	if err != nil {
		return err
	}
	return r.app.DeleteWithContext(ctx, record)
}

func (r *baseRepository) findRecord(ctx context.Context, collection string, id string) (*core.Record, error) {
	_ = ctx
	record, err := r.app.FindRecordById(collection, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		return nil, err
	}

	return record, nil
}

func (r *baseRepository) upsertRecord(ctx context.Context, collectionName string, recordID string, values map[string]any) (*core.Record, error) {
	collection, err := r.app.FindCollectionByNameOrId(collectionName)
	if err != nil {
		return nil, err
	}

	var record *core.Record
	if recordID != "" {
		record, err = r.app.FindRecordById(collection, recordID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}

	if record == nil {
		record = core.NewRecord(collection)
		if recordID != "" {
			record.Set("id", recordID)
		}
	}

	for key, value := range values {
		record.Set(key, value)
	}

	if err := r.app.SaveWithContext(ctx, record); err != nil {
		return nil, err
	}

	return record, nil
}

func hostFromRecord(record *core.Record, hostSecret *hostSecretCodec) (*domain.Host, error) {
	host := &domain.Host{}
	if err := applyHostRecord(host, record, hostSecret); err != nil {
		return nil, err
	}
	return host, nil
}

func applyHostRecord(host *domain.Host, record *core.Record, hostSecret *hostSecretCodec) error {
	host.ID = record.Id
	host.UserID = record.GetString("user")
	host.Name = record.GetString("name")
	host.Provider = record.GetString("provider")
	host.ProviderHostID = record.GetString("provider_host_id")
	host.Region = record.GetString("region")
	host.ProviderSize = record.GetString("provider_size")
	host.AccessMode = domain.AccessMode(record.GetString("access_mode"))
	host.IP = record.GetString("ip")
	host.SSHUser = record.GetString("ssh_user")
	host.SSHPort = record.GetInt("ssh_port")
	decryptedSSHKey, err := hostSecret.DecryptSSHKey(record.GetString("ssh_key"))
	if err != nil {
		return fmt.Errorf("decrypt ssh_key for host %s: %w", record.Id, err)
	}
	host.SSHKey = decryptedSSHKey
	host.SSHKeyFingerprint = record.GetString("host_key_fingerprint")
	host.ConfigureSSH = record.GetBool("configure_ssh")
	host.SetupMode = record.GetString("setup_mode")
	host.ProviderBootstrap = nil
	if strings.TrimSpace(record.GetString("provider_bootstrap")) != "" {
		if err := record.UnmarshalJSONField("provider_bootstrap", &host.ProviderBootstrap); err != nil {
			return fmt.Errorf("decode provider bootstrap: %w", err)
		}
	}
	host.RuntimeProfile = nil
	if strings.TrimSpace(record.GetString("runtime_profile")) != "" {
		if err := record.UnmarshalJSONField("runtime_profile", &host.RuntimeProfile); err != nil {
			return fmt.Errorf("decode runtime profile for host %s: %w", record.Id, err)
		}
	}
	decryptedSSHPassword, err := hostSecret.DecryptOptional(record.GetString("ssh_password"))
	if err != nil {
		return fmt.Errorf("decrypt ssh_password for host %s: %w", record.Id, err)
	}
	host.SSHPassword = decryptedSSHPassword
	host.Status = domain.HostStatus(record.GetString("status"))
	host.ErrorMessage = record.GetString("error_message")
	host.CreatedAt = record.GetDateTime("created").Time()
	host.UpdatedAt = record.GetDateTime("updated").Time()
	return nil
}

func groupFromRecord(record *core.Record) *domain.Group {
	group := &domain.Group{}
	applyGroupRecord(group, record)
	return group
}

func applyGroupRecord(group *domain.Group, record *core.Record) {
	group.ID = record.Id
	group.UserID = record.GetString("user")
	group.HostID = record.GetString("host")
	group.Name = record.GetString("name")
	group.Status = domain.GroupStatus(record.GetString("status"))
	group.ErrorMessage = record.GetString("error_message")
	group.CreatedAt = record.GetDateTime("created").Time()
	group.UpdatedAt = record.GetDateTime("updated").Time()
}

func instanceFromRecord(record *core.Record) (*domain.Instance, error) {
	instance := &domain.Instance{}
	if err := applyInstanceRecord(instance, record); err != nil {
		return nil, err
	}
	return instance, nil
}

func applyInstanceRecord(instance *domain.Instance, record *core.Record) error {
	instance.ID = record.Id
	instance.GroupID = record.GetString("group")
	instance.Name = record.GetString("name")
	instance.Image = record.GetString("image")
	instance.ImageName = record.GetString("image_name")
	instance.ImageVersion = record.GetString("image_version")
	instance.ImageDigest = record.GetString("image_digest")
	instance.ReleasePrepared = !record.GetBool("release_pending")
	instance.BackupMode = record.GetString("backup_mode")
	instance.CORSOrigins = record.GetString("cors_origins")
	instance.Status = domain.InstanceStatus(record.GetString("status"))
	instance.RetentionState = domain.RetentionState(record.GetString("retention_state"))
	instance.HostPort = record.GetInt("host_port")
	instance.ContainerID = record.GetString("container_id")
	instance.Domain = record.GetString("domain")
	instance.DefaultDomain = record.GetString("default_domain")
	instance.DomainDNSManaged = record.GetBool("domain_dns_managed")
	instance.DomainCertMode = record.GetString("domain_cert_mode")
	instance.DomainTLSCert = record.GetString("domain_tls_cert")
	decryptedDomainTLSKey, err := secretcodec.FromEnvironment().DecryptFor("instance-domain", "instances.domain_tls_key", record.GetString("domain_tls_key"))
	if err != nil {
		return fmt.Errorf("decrypt domain_tls_key for instance %s: %w", record.Id, err)
	}
	instance.DomainTLSKey = decryptedDomainTLSKey
	instance.DiskLimitMB = record.GetInt("disk_limit_mb")
	instance.BackupPurgeAfter = dateTimePtr(record, "backup_purge_after")
	instance.StoppedAt = dateTimePtr(record, "stopped_at")
	instance.LastErrorMessage = record.GetString("last_error_message")
	instance.CurrentVersionID = record.GetString("current_version_id")
	instance.CurrentGeneration = record.GetString("current_generation")
	instance.CurrentStorageSnapshot = record.GetString("current_storage_snapshot")
	instance.CreatedAt = record.GetDateTime("created").Time()
	instance.UpdatedAt = record.GetDateTime("updated").Time()
	return nil
}

func taskFromRecord(record *core.Record) (*domain.Task, error) {
	payload, err := payloadFromRecord(record)
	if err != nil {
		return nil, err
	}

	task := &domain.Task{
		ID:             record.Id,
		Type:           domain.TaskType(record.GetString("type")),
		Status:         domain.TaskStatus(record.GetString("status")),
		InstanceID:     record.GetString("instance"),
		GroupID:        record.GetString("group"),
		HostID:         record.GetString("host"),
		WorkerID:       record.GetString("worker_id"),
		Payload:        payload,
		IdempotencyKey: record.GetString("idempotency_key"),
		RetryCount:     record.GetInt("retry_count"),
		MaxRetries:     record.GetInt("max_retries"),
		ErrorMessage:   record.GetString("error_message"),
		ScheduledAt:    dateTimePtr(record, "scheduled_at"),
		StartedAt:      dateTimePtr(record, "started_at"),
		CompletedAt:    dateTimePtr(record, "completed_at"),
		CreatedAt:      record.GetDateTime("created").Time(),
		UpdatedAt:      record.GetDateTime("updated").Time(),
	}

	return task, nil
}

func backupFromRecord(record *core.Record) (*domain.Backup, error) {
	meta, err := metaFromRecord(record)
	if err != nil {
		return nil, err
	}

	return &domain.Backup{
		ID:                record.Id,
		UserID:            record.GetString("user"),
		InstanceID:        record.GetString("instance"),
		TaskID:            record.GetString("task"),
		Type:              domain.BackupType(record.GetString("type")),
		Status:            domain.BackupStatus(record.GetString("status")),
		DBGeneration:      record.GetString("db_generation"),
		StorageSnapshotID: record.GetString("storage_snapshot"),
		StoragePath:       record.GetString("storage_path"),
		FileSize:          int64(record.GetInt("file_size")),
		ErrorMessage:      record.GetString("error_message"),
		Meta:              meta,
		CreatedAt:         record.GetDateTime("created").Time(),
		UpdatedAt:         record.GetDateTime("updated").Time(),
	}, nil
}

func metaFromRecord(record *core.Record) (map[string]any, error) {
	raw := record.Get("meta")
	if raw == nil {
		return nil, nil
	}

	blob, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("marshal backup meta: %w", err)
	}
	if string(blob) == "null" {
		return nil, nil
	}

	var meta map[string]any
	if err := json.Unmarshal(blob, &meta); err != nil {
		return nil, fmt.Errorf("unmarshal backup meta: %w", err)
	}
	return meta, nil
}

func payloadFromRecord(record *core.Record) (map[string]any, error) {
	raw := record.Get("payload")
	if raw == nil {
		return nil, nil
	}

	blob, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("marshal task payload: %w", err)
	}

	if string(blob) == "null" {
		return nil, nil
	}

	var payload map[string]any
	if err := json.Unmarshal(blob, &payload); err != nil {
		return nil, fmt.Errorf("unmarshal task payload: %w", err)
	}

	return payload, nil
}

func dateTimePtr(record *core.Record, field string) *time.Time {
	value := record.GetDateTime(field)
	if value.IsZero() {
		return nil
	}

	t := value.Time()
	return &t
}
