package instancesapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/imagecatalog"
	"github.com/pocketcargo/pocketcargo/internal/runtime/ingress"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceexec"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/settings"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

const (
	instancesCollectionPath = "/api/instances"
	instancesItemPrefix     = "/api/instances/"
	minInstanceHostPort     = 8080
	maxInstanceHostPort     = 8999
	defaultLogsTailLines    = 200
	maxLogsTailLines        = 5000
)

type resolver func() (service.Services, error)

type RegisterOptions struct {
	ResolveCoreApp func() pbcore.App
}

type saveInstanceRequest struct {
	ImageID                *string `json:"image_id"`
	GroupID                string  `json:"group_id"`
	Name                   string  `json:"name"`
	BackupMode             string  `json:"backup_mode"`
	CORSOrigins            string  `json:"cors_origins"`
	Status                 string  `json:"status"`
	RetentionState         string  `json:"retention_state"`
	HostPort               int     `json:"host_port"`
	CPUMillicores          int     `json:"cpu_millicores"`
	MemoryMB               int     `json:"memory_mb"`
	ContainerID            string  `json:"container_id"`
	Domain                 *string `json:"domain"`
	DomainCertMode         *string `json:"domain_cert_mode"`
	DomainTLSCert          *string `json:"domain_tls_cert"`
	DomainTLSKey           *string `json:"domain_tls_key"`
	DiskLimitMB            int     `json:"disk_limit_mb"`
	LastErrorMessage       string  `json:"last_error_message"`
	CurrentVersionID       string  `json:"current_version_id"`
	CurrentGeneration      string  `json:"current_generation"`
	CurrentStorageSnapshot string  `json:"current_storage_snapshot"`
}

type instanceResponse struct {
	Image                   string   `json:"image"`
	ImageName               string   `json:"image_name"`
	ImageVersion            string   `json:"image_version"`
	ImageDigest             string   `json:"image_digest"`
	ReleasePrepared         bool     `json:"release_prepared"`
	ID                      string   `json:"id"`
	GroupID                 string   `json:"group_id"`
	Name                    string   `json:"name"`
	BackupMode              string   `json:"backup_mode"`
	CORSOrigins             []string `json:"cors_origins"`
	Status                  string   `json:"status"`
	RetentionState          string   `json:"retention_state"`
	HostPort                int      `json:"host_port"`
	ContainerID             string   `json:"container_id"`
	Domain                  string   `json:"domain"`
	DefaultDomain           string   `json:"default_domain"`
	DomainDNSManaged        bool     `json:"domain_dns_managed"`
	DomainCertMode          string   `json:"domain_cert_mode"`
	DomainCertModeEffective string   `json:"domain_cert_mode_effective"`
	DomainTLSConfigured     bool     `json:"domain_tls_configured"`
	DiskLimitMB             int      `json:"disk_limit_mb"`
	BackupPurgeAfter        *string  `json:"backup_purge_after"`
	StoppedAt               *string  `json:"stopped_at"`
	LastErrorMessage        string   `json:"last_error_message"`
	CurrentVersionID        string   `json:"current_version_id"`
	CurrentGeneration       string   `json:"current_generation"`
	CurrentStorageSnapshot  string   `json:"current_storage_snapshot"`
	CreatedAt               string   `json:"created_at"`
	UpdatedAt               string   `json:"updated_at"`
}

type stopInstanceRequest struct {
	FullBackupOnStop bool `json:"full_backup_on_stop"`
}

type restoreInstanceRequest struct {
	SourceType       string `json:"source_type"`
	SourceInstanceID string `json:"source_instance_id"`
	BackupID         string `json:"backup_id"`
	SourceGeneration string `json:"source_generation_id"`
	RestoreTimestamp string `json:"restore_timestamp"`
}

type setBackupModeRequest struct {
	BackupMode string `json:"backup_mode"`
}

type setCORSRequest struct {
	CORSOrigins any `json:"cors_origins"`
	Origins     any `json:"origins"`
}

type instanceLifecycleResponse struct {
	OK         bool   `json:"ok"`
	InstanceID string `json:"instance_id"`
	Status     string `json:"status"`
	State      string `json:"state"`
	TaskID     string `json:"task_id"`
}

type instanceLogsResponse struct {
	OK          bool   `json:"ok"`
	InstanceID  string `json:"instance_id"`
	ContainerID string `json:"container_id"`
	Tail        int    `json:"tail"`
	Since       string `json:"since,omitempty"`
	Timestamps  bool   `json:"timestamps"`
	Logs        string `json:"logs"`
}

type listInstancesResponse struct {
	Items []instanceResponse `json:"items"`
}

type dbGenerationResponse struct {
	ID                string `json:"id"`
	InstanceID        string `json:"instance_id"`
	GenerationNo      int    `json:"generation_no"`
	Status            string `json:"status"`
	Source            string `json:"source"`
	BaseBackupID      string `json:"base_backup_id,omitempty"`
	SourceGeneration  string `json:"source_generation_id,omitempty"`
	StorageSnapshotID string `json:"storage_snapshot_id,omitempty"`
	StorageProvider   string `json:"storage_provider,omitempty"`
	Bucket            string `json:"bucket,omitempty"`
	ObjectPrefix      string `json:"object_prefix,omitempty"`
	RestoreTimestamp  string `json:"restore_timestamp,omitempty"`
	Notes             string `json:"notes,omitempty"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
}

type listDBGenerationsResponse struct {
	Items []dbGenerationResponse `json:"items"`
}

type storageSnapshotResponse struct {
	ID               string         `json:"id"`
	InstanceID       string         `json:"instance_id"`
	SnapshotNo       int            `json:"snapshot_no"`
	Status           string         `json:"status"`
	Source           string         `json:"source"`
	BackupID         string         `json:"backup_id,omitempty"`
	StorageProvider  string         `json:"storage_provider,omitempty"`
	Bucket           string         `json:"bucket,omitempty"`
	ObjectPrefix     string         `json:"object_prefix,omitempty"`
	WatermarkTS      string         `json:"watermark_ts,omitempty"`
	SourceSnapshotID string         `json:"source_snapshot_id,omitempty"`
	Notes            string         `json:"notes,omitempty"`
	Meta             map[string]any `json:"meta,omitempty"`
	CreatedAt        string         `json:"created_at"`
	UpdatedAt        string         `json:"updated_at"`
}

type listStorageSnapshotsResponse struct {
	Items []storageSnapshotResponse `json:"items"`
}

type createInstanceWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type createInstanceResponse struct {
	instanceResponse
	Warnings []createInstanceWarning `json:"warnings,omitempty"`
}

type instancePrecheckConfig struct {
	Enabled          bool
	CPUMilliCapacity int
	MemoryMBCapacity int
	DiskMBCapacity   int
	DefaultCPUMilli  int
	DefaultMemoryMB  int
	DefaultDiskMB    int
}

const (
	defaultBackupMode = "daily_full"
	maxCORSOrigins    = 20
)

var instanceNameRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var domainRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
var hostLabelRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

var (
	errNoAvailableHostPort = errors.New("no available ports on this vps")
	errHostPortOutOfRange  = errors.New("host_port must be between 8080 and 8999")
	errHostPortInUse       = errors.New("host_port is already in use on this vps")
)

func Register(builder *appkit.Builder, resolve resolver, opts RegisterOptions) {
	builder.HandleRouteFunc("", instancesCollectionPath, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			handleListInstances(r.Context(), w, r, resolve)
		case http.MethodPost:
			handleCreateInstance(r.Context(), w, r, resolve, opts)
		default:
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		}
	})

	builder.HandleRouteFunc("", instancesItemPrefix, func(w http.ResponseWriter, r *http.Request) {
		if id, action, ok := parseInstanceActionPath(r.URL.Path); ok {
			if action == "logs" || action == "db-generations" || action == "storage-snapshots" {
				if r.Method != http.MethodGet {
					http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
					return
				}
			} else {
				if r.Method != http.MethodPost {
					http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
					return
				}
			}
			handleInstanceAction(r.Context(), w, r, resolve, id, action)
			return
		}
		if id, tail, ok := parseInstanceContentPath(r.URL.Path); ok {
			if handleInstanceContentRoute(r.Context(), w, r, resolve, id, tail, opts) {
				return
			}
		}

		id, ok := common.PathID(r.URL.Path, instancesItemPrefix)
		if !ok {
			http.NotFound(w, r)
			return
		}

		switch r.Method {
		case http.MethodGet:
			handleGetInstance(r.Context(), w, r, resolve, id)
		case http.MethodPut, http.MethodPatch:
			handleUpdateInstance(r.Context(), w, r, resolve, id)
		case http.MethodDelete:
			handleDeleteInstance(r.Context(), w, r, resolve, id)
		default:
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		}
	})
}

func handleListInstances(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed <= 0 {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "limit must be a positive integer"})
			return
		}
		if parsed > 500 {
			parsed = 500
		}
		limit = parsed
	}

	groupID := strings.TrimSpace(r.URL.Query().Get("group_id"))
	if groupID == "" {
		groupID = strings.TrimSpace(r.URL.Query().Get("vps_id"))
	}
	includeDeleted := parseBoolQuery(r.URL.Query().Get("include_deleted"))
	listInstances := services.Instances.ListActiveInstancesByGroup
	if includeDeleted {
		listInstances = services.Instances.ListInstancesByGroup
	}

	items := make([]*domain.Instance, 0)
	if groupID != "" {
		group, err := services.Groups.GetGroup(ctx, groupID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				common.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "group not found"})
				return
			}
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if group.UserID != userID {
			common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}

		instances, err := listInstances(ctx, group.ID, limit)
		if err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		items = append(items, instances...)
	} else {
		groups, err := services.Groups.ListGroupsByUser(ctx, userID, 500)
		if err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}

		for _, group := range groups {
			if group == nil || group.ID == "" {
				continue
			}
			instances, err := listInstances(ctx, group.ID, limit)
			if err != nil {
				common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			items = append(items, instances...)
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i] == nil {
			return false
		}
		if items[j] == nil {
			return true
		}
		return items[i].CreatedAt.Before(items[j].CreatedAt)
	})

	payload := make([]instanceResponse, 0, len(items))
	for _, instance := range items {
		if instance == nil {
			continue
		}
		payload = append(payload, mapInstance(instance))
		if len(payload) >= limit {
			break
		}
	}

	common.WriteJSON(w, http.StatusOK, listInstancesResponse{Items: payload})
}

func handleCreateInstance(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, opts RegisterOptions) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	req := saveInstanceRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	normalizedName, err := normalizeInstanceName(req.Name)
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	normalizedDomain, err := normalizeOptionalDomain(req.Domain)
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	requestedCertMode := ingress.CertModeAuto
	if req.DomainCertMode != nil {
		requestedCertMode, err = normalizeDomainCertMode(*req.DomainCertMode)
		if err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	tlsCert := stringPointerValue(req.DomainTLSCert)
	tlsKey := stringPointerValue(req.DomainTLSKey)
	if normalizedDomain == "" {
		if tlsCert != "" || tlsKey != "" {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "domain_tls_cert and domain_tls_key require a domain"})
			return
		}
		if requestedCertMode != ingress.CertModeAuto {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "domain_cert_mode requires a domain"})
			return
		}
	} else {
		if tlsCert != "" || tlsKey != "" {
			if err := ingress.ValidateOriginCertificate(tlsCert, tlsKey, normalizedDomain); err != nil {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
		}
		if requestedCertMode == ingress.CertModeOrigin && (tlsCert == "" || tlsKey == "") {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": ingress.ErrOriginCertRequired.Error()})
			return
		}
	}
	normalizedBackupMode, err := normalizeBackupMode(req.BackupMode)
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	normalizedCORSOrigins, err := normalizeCORSOriginsInput(req.CORSOrigins)
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.GroupID == "" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "group_id is required"})
		return
	}

	group, err := services.Groups.GetGroup(ctx, req.GroupID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "group not found"})
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if group.UserID != userID {
		common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	host, err := services.Hosts.GetHost(ctx, group.HostID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "host not found"})
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if host.UserID != userID {
		common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	if group.Status != domain.GroupStatusRunning {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "vps is not running"})
		return
	}
	if host.Status != domain.HostStatusRunning {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "host is not running"})
		return
	}

	warnings, err := buildCreateWarnings(ctx, services, req.GroupID, req)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// Resolve and copy before any DNS side effects. A removed/edited catalog
	// entry must not change what an existing instance starts in the future.
	imageID := ""
	if req.ImageID != nil {
		imageID = strings.TrimSpace(*req.ImageID)
	}
	image := imagecatalog.Entry{Name: "PocketBase (default)", Image: imagecatalog.DefaultImage()}
	if imageID != "" {
		if opts.ResolveCoreApp == nil || opts.ResolveCoreApp() == nil {
			common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "image catalog is unavailable"})
			return
		}
		image, err = imagecatalog.ResolveSelection(opts.ResolveCoreApp(), userID, imageID)
		if err != nil {
			if errors.Is(err, imagecatalog.ErrNotFound) {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "selected image is no longer available"})
			} else {
				common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "unable to load selected image"})
			}
			return
		}
	}
	hostPort, err := resolveInstanceHostPort(ctx, services, req.GroupID, req.HostPort)
	if err != nil {
		switch {
		case errors.Is(err, errHostPortOutOfRange):
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		case errors.Is(err, errHostPortInUse), errors.Is(err, errNoAvailableHostPort):
			common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		default:
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		return
	}

	cfg := ingress.FromSettings()
	if cfg.Enabled {
		if err := cfg.Validate(); err != nil {
			common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
	}

	instance := &domain.Instance{
		ReleasePrepared:        true,
		Image:                  image.Image,
		ImageName:              image.Name,
		ImageVersion:           image.Version,
		GroupID:                req.GroupID,
		Name:                   normalizedName,
		BackupMode:             normalizedBackupMode,
		CORSOrigins:            serializeCORSOrigins(normalizedCORSOrigins),
		Status:                 domain.InstanceStatus(req.Status),
		RetentionState:         domain.RetentionState(req.RetentionState),
		HostPort:               hostPort,
		ContainerID:            req.ContainerID,
		Domain:                 normalizedDomain,
		DomainTLSCert:          tlsCert,
		DomainTLSKey:           tlsKey,
		DiskLimitMB:            req.DiskLimitMB,
		LastErrorMessage:       req.LastErrorMessage,
		CurrentVersionID:       req.CurrentVersionID,
		CurrentGeneration:      req.CurrentGeneration,
		CurrentStorageSnapshot: req.CurrentStorageSnapshot,
	}

	if instance.Status == "" {
		instance.Status = domain.InstanceStatusStopped
	}
	if instance.RetentionState == "" {
		instance.RetentionState = domain.RetentionStateActive
	}

	defaultDomain := ""
	if autoBase, ok := ingress.AutoDefaultBase(ctx); ok {
		instance.ID = pbcore.GenerateDefaultRandomId()
		generated, err := ingress.GenerateDefaultDomain(instance.ID, autoBase)
		if err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := ingress.UpsertDefaultDomain(ctx, generated, host.IP); err != nil {
			common.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		defaultDomain = generated
	}
	domainManaged := false
	if normalizedDomain != "" {
		managed, certMode, err := ingress.SyncCustomDomain(ctx, normalizedDomain, host.IP, requestedCertMode, tlsCert != "" && tlsKey != "")
		if err != nil {
			if defaultDomain != "" {
				_ = ingress.DeleteDomainRecord(ctx, defaultDomain)
			}
			writeDomainError(w, err)
			return
		}
		domainManaged = managed
		_ = certMode
	}
	instance.DefaultDomain = defaultDomain
	instance.DomainDNSManaged = domainManaged
	instance.DomainCertMode = requestedCertMode

	if err := services.Instances.SaveInstance(ctx, instance); err != nil {
		if defaultDomain != "" {
			_ = ingress.DeleteDomainRecord(ctx, defaultDomain)
		}
		if domainManaged && normalizedDomain != "" {
			_ = ingress.DeleteDomainRecord(ctx, normalizedDomain)
		}
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusCreated, createInstanceResponse{
		instanceResponse: mapInstance(instance),
		Warnings:         warnings,
	})
}

func normalizeInstanceName(raw string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		return "", errors.New("name is required")
	}
	if !instanceNameRe.MatchString(name) {
		return "", errors.New("invalid instance name: use lowercase letters, digits, '-', length 1-63, cannot end with '-'")
	}
	return name, nil
}

func normalizeDomain(raw string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if normalized == "" {
		return "", nil
	}
	if len(normalized) > 253 {
		return "", errors.New("invalid domain: max length is 253")
	}
	if strings.HasPrefix(normalized, ".") || strings.HasSuffix(normalized, ".") {
		return "", errors.New("invalid domain format")
	}
	if !domainRe.MatchString(normalized) {
		return "", errors.New("invalid domain format")
	}
	return normalized, nil
}

func normalizeOptionalDomain(raw *string) (string, error) {
	if raw == nil {
		return "", nil
	}
	return normalizeDomain(*raw)
}

func buildCreateWarnings(
	ctx context.Context,
	services service.Services,
	groupID string,
	req saveInstanceRequest,
) ([]createInstanceWarning, error) {
	cfg := loadInstancePrecheckConfig()
	if !cfg.Enabled {
		return nil, nil
	}
	if services.Instances == nil {
		return nil, nil
	}

	items, err := services.Instances.ListInstancesByGroup(ctx, groupID, 5000)
	if err != nil {
		return nil, err
	}

	activeCount := 0
	usedDiskMB := 0
	for _, item := range items {
		if item == nil {
			continue
		}
		if item.RetentionState == domain.RetentionStateDeleted || item.Status == domain.InstanceStatusDeleted {
			continue
		}
		activeCount++

		disk := item.DiskLimitMB
		if disk <= 0 && cfg.DefaultDiskMB > 0 {
			disk = cfg.DefaultDiskMB
		}
		if disk > 0 {
			usedDiskMB += disk
		}
	}

	warnings := make([]createInstanceWarning, 0, 3)

	requestedDisk := req.DiskLimitMB
	if requestedDisk <= 0 && cfg.DefaultDiskMB > 0 {
		requestedDisk = cfg.DefaultDiskMB
	}
	if cfg.DiskMBCapacity > 0 && requestedDisk > 0 && usedDiskMB+requestedDisk > cfg.DiskMBCapacity {
		warnings = append(warnings, createInstanceWarning{
			Code: "RESOURCE_DISK_POSSIBLY_INSUFFICIENT",
			Message: fmt.Sprintf(
				"Preflight warning: estimated disk usage %d MB + new instance %d MB exceeds capacity %d MB",
				usedDiskMB,
				requestedDisk,
				cfg.DiskMBCapacity,
			),
		})
	}

	requestedCPU := req.CPUMillicores
	if requestedCPU <= 0 && cfg.DefaultCPUMilli > 0 {
		requestedCPU = cfg.DefaultCPUMilli
	}
	if requestedCPU > 0 {
		if cfg.CPUMilliCapacity > 0 {
			estimatedUsedCPU := activeCount * cfg.DefaultCPUMilli
			if estimatedUsedCPU+requestedCPU > cfg.CPUMilliCapacity {
				warnings = append(warnings, createInstanceWarning{
					Code: "RESOURCE_CPU_POSSIBLY_INSUFFICIENT",
					Message: fmt.Sprintf(
						"Preflight warning: estimated CPU usage %dm + new instance %dm exceeds capacity %dm",
						estimatedUsedCPU,
						requestedCPU,
						cfg.CPUMilliCapacity,
					),
				})
			}
		} else {
			warnings = append(warnings, createInstanceWarning{
				Code:    "RESOURCE_CPU_CAPACITY_UNKNOWN",
				Message: "Preflight warning: CPU capacity is not configured; CPU estimate cannot be validated",
			})
		}
	}

	requestedMemory := req.MemoryMB
	if requestedMemory <= 0 && cfg.DefaultMemoryMB > 0 {
		requestedMemory = cfg.DefaultMemoryMB
	}
	if requestedMemory > 0 {
		if cfg.MemoryMBCapacity > 0 {
			estimatedUsedMemory := activeCount * cfg.DefaultMemoryMB
			if estimatedUsedMemory+requestedMemory > cfg.MemoryMBCapacity {
				warnings = append(warnings, createInstanceWarning{
					Code: "RESOURCE_MEMORY_POSSIBLY_INSUFFICIENT",
					Message: fmt.Sprintf(
						"Preflight warning: estimated memory usage %d MB + new instance %d MB exceeds capacity %d MB",
						estimatedUsedMemory,
						requestedMemory,
						cfg.MemoryMBCapacity,
					),
				})
			}
		} else {
			warnings = append(warnings, createInstanceWarning{
				Code:    "RESOURCE_MEMORY_CAPACITY_UNKNOWN",
				Message: "Preflight warning: memory capacity is not configured; memory estimate cannot be validated",
			})
		}
	}

	return warnings, nil
}

func loadInstancePrecheckConfig() instancePrecheckConfig {
	return instancePrecheckConfig{
		Enabled:          settings.Bool(settings.KeyRuntimePrecheckWarnings),
		CPUMilliCapacity: settings.Int(settings.KeyRuntimePrecheckCPUCapacity),
		MemoryMBCapacity: settings.Int(settings.KeyRuntimePrecheckMemoryCap),
		DiskMBCapacity:   settings.Int(settings.KeyRuntimePrecheckDiskCap),
		DefaultCPUMilli:  settings.Int(settings.KeyRuntimePrecheckDefaultCPU),
		DefaultMemoryMB:  settings.Int(settings.KeyRuntimePrecheckDefaultMemory),
		DefaultDiskMB:    settings.Int(settings.KeyRuntimePrecheckDefaultDisk),
	}
}

func normalizeDomainCertMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		return ingress.CertModeAuto, nil
	}
	switch mode {
	case ingress.CertModeAuto, ingress.CertModeHTTP01, ingress.CertModeDNS01, ingress.CertModeOrigin:
		return mode, nil
	default:
		return "", fmt.Errorf("%w: use auto, http01, dns01, or origin", ingress.ErrInvalidCertMode)
	}
}

func stringPointerValue(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func writeDomainError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ingress.ErrInvalidCertMode),
		errors.Is(err, ingress.ErrOriginCertRequired),
		errors.Is(err, ingress.ErrDNS01RequiresManaged):
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		common.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
	}
}

func resolveInstanceHostPort(
	ctx context.Context,
	services service.Services,
	groupID string,
	requestedHostPort int,
) (int, error) {
	if requestedHostPort != 0 && (requestedHostPort < minInstanceHostPort || requestedHostPort > maxInstanceHostPort) {
		return 0, errHostPortOutOfRange
	}
	if services.Instances == nil {
		return 0, errors.New("instance service is not configured")
	}

	instances, err := services.Instances.ListInstancesByGroup(ctx, groupID, 5000)
	if err != nil {
		return 0, err
	}

	usedPorts := make(map[int]struct{}, len(instances))
	for _, item := range instances {
		if item == nil {
			continue
		}
		if item.RetentionState == domain.RetentionStateDeleted || item.Status == domain.InstanceStatusDeleted {
			continue
		}
		if item.HostPort > 0 {
			usedPorts[item.HostPort] = struct{}{}
		}
	}

	if requestedHostPort != 0 {
		if _, exists := usedPorts[requestedHostPort]; exists {
			return 0, errHostPortInUse
		}
		return requestedHostPort, nil
	}

	for port := minInstanceHostPort; port <= maxInstanceHostPort; port++ {
		if _, exists := usedPorts[port]; !exists {
			return port, nil
		}
	}

	return 0, errNoAvailableHostPort
}

func handleDeleteInstance(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string) {
	handleInstanceAction(ctx, w, r, resolve, id, "delete")
}

func handleInstanceAction(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string, action string) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	instance, group, host, statusCode, err := loadOwnedInstance(ctx, services, userID, id)
	if err != nil {
		common.WriteJSON(w, statusCode, map[string]string{"error": err.Error()})
		return
	}

	switch action {
	case "start":
		handleStartInstanceAction(ctx, w, services, instance, group, host)
	case "restart":
		handleRestartInstanceAction(ctx, w, services, instance, group, host)
	case "stop":
		handleStopInstanceAction(ctx, w, r, services, instance, group, host)
	case "delete":
		handleDestroyInstanceAction(ctx, w, services, instance, group, host)
	case "purge":
		handlePurgeInstanceAction(ctx, w, r, services, instance, group, host)
	case "restore":
		handleRestoreInstanceAction(ctx, w, r, services, instance, group, host)
	case "backup-mode":
		handleSetBackupModeAction(ctx, w, r, services, instance)
	case "cors":
		handleSetCORSAction(ctx, w, r, services, instance)
	case "logs":
		handleLogsInstanceAction(ctx, w, r, instance, group, host)
	case "db-generations":
		handleListDBGenerationsAction(ctx, w, r, services, instance)
	case "storage-snapshots":
		handleListStorageSnapshotsAction(ctx, w, r, services, instance)
	default:
		http.NotFound(w, r)
	}
}

func handleStartInstanceAction(
	ctx context.Context,
	w http.ResponseWriter,
	services service.Services,
	instance *domain.Instance,
	group *domain.Group,
	host *domain.Host,
) {
	if !instance.ReleasePrepared && instance.CurrentVersionID != "" {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "release preparation is incomplete; retry deploying the current release before starting"})
		return
	}
	if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is deleted"})
		return
	}
	if instance.Status == domain.InstanceStatusRunning {
		common.WriteJSON(w, http.StatusOK, instanceLifecycleResponse{
			OK:         true,
			InstanceID: instance.ID,
			Status:     string(instance.Status),
			State:      "already_running",
			TaskID:     "",
		})
		return
	}
	if instance.Status == domain.InstanceStatusMigrating {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is busy"})
		return
	}

	if group.Status != domain.GroupStatusRunning {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "vps is not running"})
		return
	}
	if host.Status != domain.HostStatusRunning {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "host is not running"})
		return
	}
	if strings.TrimSpace(instance.ContainerID) == "" {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance has no container_id, publish/deploy first"})
		return
	}

	task, err := queueInstanceActionTask(ctx, services, instance, group, host, domain.TaskTypeStartInstance, map[string]any{
		"reason": "user_start_instance",
	})
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusAccepted, instanceLifecycleResponse{
		OK:         true,
		InstanceID: instance.ID,
		Status:     string(instance.Status),
		State:      "start_queued",
		TaskID:     task.ID,
	})
}

func handleRestartInstanceAction(
	ctx context.Context,
	w http.ResponseWriter,
	services service.Services,
	instance *domain.Instance,
	group *domain.Group,
	host *domain.Host,
) {
	if !instance.ReleasePrepared && instance.CurrentVersionID != "" {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "release preparation is incomplete; retry deploying the current release before restarting"})
		return
	}
	if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is deleted"})
		return
	}
	if instance.Status == domain.InstanceStatusMigrating {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is busy"})
		return
	}

	if group.Status != domain.GroupStatusRunning {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "vps is not running"})
		return
	}
	if host.Status != domain.HostStatusRunning {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "host is not running"})
		return
	}
	if strings.TrimSpace(instance.ContainerID) == "" {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance has no container_id, publish/deploy first"})
		return
	}

	task, err := queueInstanceActionTask(ctx, services, instance, group, host, domain.TaskTypeRestartInstance, map[string]any{
		"reason": "user_restart_instance",
	})
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusAccepted, instanceLifecycleResponse{
		OK:         true,
		InstanceID: instance.ID,
		Status:     string(instance.Status),
		State:      "restart_queued",
		TaskID:     task.ID,
	})
}

func handleStopInstanceAction(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	services service.Services,
	instance *domain.Instance,
	group *domain.Group,
	host *domain.Host,
) {
	if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		common.WriteJSON(w, http.StatusOK, instanceLifecycleResponse{
			OK:         true,
			InstanceID: instance.ID,
			Status:     string(instance.Status),
			State:      "already_deleted",
			TaskID:     "",
		})
		return
	}
	if instance.Status == domain.InstanceStatusStopped {
		common.WriteJSON(w, http.StatusOK, instanceLifecycleResponse{
			OK:         true,
			InstanceID: instance.ID,
			Status:     string(instance.Status),
			State:      "already_stopped",
			TaskID:     "",
		})
		return
	}
	if instance.Status == domain.InstanceStatusMigrating {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is busy"})
		return
	}

	req := stopInstanceRequest{}
	if r.ContentLength > 0 {
		if err := common.DecodeJSON(r, &req); err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}

	task, err := queueInstanceActionTask(ctx, services, instance, group, host, domain.TaskTypeStopInstance, map[string]any{
		"reason":              "user_stop_instance",
		"full_backup_on_stop": req.FullBackupOnStop,
	})
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusAccepted, instanceLifecycleResponse{
		OK:         true,
		InstanceID: instance.ID,
		Status:     string(instance.Status),
		State:      "stop_queued",
		TaskID:     task.ID,
	})
}

func handleDestroyInstanceAction(
	ctx context.Context,
	w http.ResponseWriter,
	services service.Services,
	instance *domain.Instance,
	group *domain.Group,
	host *domain.Host,
) {
	if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		common.WriteJSON(w, http.StatusOK, instanceLifecycleResponse{
			OK:         true,
			InstanceID: instance.ID,
			Status:     string(instance.Status),
			State:      "already_deleted",
			TaskID:     "",
		})
		return
	}
	if instance.Status == domain.InstanceStatusMigrating {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is busy"})
		return
	}

	task, err := queueInstanceActionTask(ctx, services, instance, group, host, domain.TaskTypeDestroyInstance, map[string]any{
		"reason":                "user_delete_instance",
		"delete_record":         true,
		"full_backup_on_delete": true,
	})
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusAccepted, instanceLifecycleResponse{
		OK:         true,
		InstanceID: instance.ID,
		Status:     string(instance.Status),
		State:      "destroy_queued",
		TaskID:     task.ID,
	})
}

func handlePurgeInstanceAction(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	services service.Services,
	instance *domain.Instance,
	group *domain.Group,
	host *domain.Host,
) {
	if instance.RetentionState != domain.RetentionStateDeleted || instance.Status != domain.InstanceStatusDeleted {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance must be deleted before purge"})
		return
	}
	if instance.Status == domain.InstanceStatusMigrating {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is busy"})
		return
	}

	force := parseBoolQuery(r.URL.Query().Get("force"))
	if !force && instance.BackupPurgeAfter != nil && instance.BackupPurgeAfter.After(time.Now().UTC()) {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance purge is not due yet"})
		return
	}

	task, err := queueInstanceTask(ctx, services, instance, group, host, domain.TaskTypePurgeInstance, map[string]any{
		"reason": "user_purge_instance",
		"force":  force,
	})
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusAccepted, instanceLifecycleResponse{
		OK:         true,
		InstanceID: instance.ID,
		Status:     string(instance.Status),
		State:      "purge_queued",
		TaskID:     task.ID,
	})
}

func handleRestoreInstanceAction(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	services service.Services,
	instance *domain.Instance,
	group *domain.Group,
	host *domain.Host,
) {
	if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is deleted"})
		return
	}
	if instance.Status == domain.InstanceStatusMigrating {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is busy"})
		return
	}
	if instance.Status == domain.InstanceStatusRunning {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance must be stopped before restore"})
		return
	}

	req := restoreInstanceRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	sourceType := strings.ToLower(strings.TrimSpace(req.SourceType))
	if sourceType == "" {
		sourceType = string(domain.BackupTypeDailyFull)
	}
	sourceInstanceID := strings.TrimSpace(req.SourceInstanceID)
	backupID := strings.TrimSpace(req.BackupID)
	sourceGenerationID := strings.TrimSpace(req.SourceGeneration)
	restoreTimestamp := strings.TrimSpace(req.RestoreTimestamp)

	payload := map[string]any{
		"source_instance_id":   sourceInstanceID,
		"reason":               "user_restore_instance_db",
		"source_type":          sourceType,
		"restore_timestamp":    restoreTimestamp,
		"source_generation_id": sourceGenerationID,
	}

	switch sourceType {
	case string(domain.BackupTypeDailyFull), string(domain.BackupTypeManual), string(domain.BackupTypeFinalOnStop):
		if backupID == "" {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "backup_id is required for " + sourceType + " restore"})
			return
		}
		if services.Backups == nil {
			common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "backup service is not configured"})
			return
		}
		backup, err := services.Backups.GetBackup(ctx, backupID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "backup not found"})
				return
			}
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if !backup.Type.IsRestorableBackup() {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "backup type cannot be restored: " + string(backup.Type)})
			return
		}
		// Older clients default source_type to daily_full. Accept that default
		// when the selected record is another full-snapshot backup.
		if sourceType == string(domain.BackupTypeDailyFull) && string(backup.Type) != sourceType {
			sourceType = string(backup.Type)
			payload["source_type"] = sourceType
		} else if string(backup.Type) != sourceType {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "backup type does not match source_type"})
			return
		}
		if backup.Status != domain.BackupStatusCompleted {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "backup must be completed"})
			return
		}
		if strings.TrimSpace(backup.UserID) == "" {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "backup is missing owner metadata"})
			return
		}
		if backup.UserID != group.UserID {
			common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		if sourceType == string(domain.BackupTypeFinalOnStop) && strings.TrimSpace(backup.StorageSnapshotID) == "" {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "final_on_stop backup is missing its storage snapshot"})
			return
		}
		if sourceInstanceID != "" && sourceInstanceID != backup.InstanceID {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "backup does not belong to source_instance_id"})
			return
		}
		sourceInstanceID = backup.InstanceID
		payload["backup_id"] = backupID
		payload["backup_instance_id"] = backup.InstanceID
		payload["backup_db_generation"] = backup.DBGeneration
	case "streaming":
		if sourceGenerationID == "" {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "source_generation_id is required for streaming restore"})
			return
		}
		if services.App == nil {
			common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database is not ready"})
			return
		}
		generation, err := services.App.FindRecordById("db_generations", sourceGenerationID)
		if err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "source generation not found"})
			return
		}
		expected := sourceInstanceID
		if expected == "" {
			expected = instance.ID
		}
		if generation.GetString("instance") != expected {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "source generation does not belong to source instance"})
			return
		}
		sourceInstance, err := services.Instances.GetInstance(ctx, expected)
		if err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "source instance not found"})
			return
		}
		sourceGroup, err := services.Groups.GetGroup(ctx, sourceInstance.GroupID)
		if err != nil || sourceGroup.UserID != group.UserID {
			common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		sourceInstanceID = expected
		payload["source_instance_id"] = expected

	default:
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "source_type must be daily_full, manual, final_on_stop, or streaming"})
		return
	}

	task, err := queueInstanceActionTask(ctx, services, instance, group, host, domain.TaskTypeRestoreInstanceDB, payload)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusAccepted, map[string]any{
		"ok":                   true,
		"instance_id":          instance.ID,
		"status":               string(instance.Status),
		"state":                "restore_queued",
		"task_id":              task.ID,
		"source_type":          sourceType,
		"source_instance_id":   sourceInstanceID,
		"backup_id":            backupID,
		"source_generation_id": sourceGenerationID,
		"restore_timestamp":    restoreTimestamp,
	})
}

func handleSetBackupModeAction(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	services service.Services,
	instance *domain.Instance,
) {
	observed := *instance
	if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is deleted"})
		return
	}
	if instance.Status == domain.InstanceStatusMigrating {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is busy"})
		return
	}
	if instance.Status != domain.InstanceStatusStopped {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance must be stopped before changing backup mode"})
		return
	}

	req := setBackupModeRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	currentMode := normalizeBackupModeOrDefault(instance.BackupMode)
	nextMode, err := normalizeBackupMode(req.BackupMode)
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	changed := currentMode != nextMode
	taskID := ""
	err = commitInstanceMutation(ctx, services, &observed, func(scoped service.Services) error {
		if changed {
			instance.BackupMode = nextMode
			if err := scoped.Instances.SaveInstance(ctx, instance); err != nil {
				return err
			}
			group, err := scoped.Groups.GetGroup(ctx, instance.GroupID)
			if err != nil {
				return err
			}
			task := &domain.Task{
				Type:       domain.TaskTypeSyncBackupMode,
				Status:     domain.TaskStatusPending,
				InstanceID: instance.ID,
				GroupID:    group.ID,
				HostID:     group.HostID,
				MaxRetries: 3,
				Payload: map[string]any{
					"instance_id":   instance.ID,
					"group_id":      group.ID,
					"host_id":       group.HostID,
					"backup_mode":   nextMode,
					"previous_mode": currentMode,
				},
			}
			if err := scoped.Tasks.SaveTask(ctx, task); err != nil {
				return err
			}
			taskID = task.ID
		}

		return nil
	})
	if err != nil {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":                   true,
		"instance_id":          instance.ID,
		"backup_mode":          normalizeBackupModeOrDefault(instance.BackupMode),
		"previous_backup_mode": currentMode,
		"changed":              changed,
		"task_id":              taskID,
		"state": func() string {
			if taskID != "" {
				return "backup_mode_sync_queued"
			}
			return "no_change"
		}(),
	})
}

func handleSetCORSAction(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	services service.Services,
	instance *domain.Instance,
) {
	observed := *instance
	if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is deleted"})
		return
	}
	if instance.Status == domain.InstanceStatusMigrating {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is busy"})
		return
	}

	req := setCORSRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	raw := req.CORSOrigins
	if raw == nil {
		raw = req.Origins
	}
	origins, err := normalizeCORSOriginsInput(raw)
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	instance.CORSOrigins = serializeCORSOrigins(origins)
	if err := commitInstanceMutation(ctx, services, &observed, func(scoped service.Services) error {
		return scoped.Instances.SaveInstance(ctx, instance)
	}); err != nil {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":                      true,
		"instance_id":             instance.ID,
		"cors_origins":            parseSerializedCORSOrigins(instance.CORSOrigins),
		"applies_on_next_restart": instance.Status == domain.InstanceStatusRunning,
	})
}

func handleLogsInstanceAction(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	instance *domain.Instance,
	group *domain.Group,
	host *domain.Host,
) {
	if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is deleted"})
		return
	}
	if strings.TrimSpace(instance.ContainerID) == "" {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "no container found for instance"})
		return
	}
	if group.Status != domain.GroupStatusRunning {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "vps is not running"})
		return
	}
	if host.Status != domain.HostStatusRunning {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "host is not running"})
		return
	}

	tail := defaultLogsTailLines
	if raw := strings.TrimSpace(r.URL.Query().Get("tail")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value <= 0 {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "tail must be a positive integer"})
			return
		}
		if value > maxLogsTailLines {
			value = maxLogsTailLines
		}
		tail = value
	}
	since := strings.TrimSpace(r.URL.Query().Get("since"))
	timestamps := parseBoolQuery(r.URL.Query().Get("timestamps"))

	exec, err := instanceexec.NewForHost(host)
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	output, err := exec.Logs(ctx, instanceexec.LogsInput{
		InstanceID:  instance.ID,
		ContainerID: instance.ContainerID,
		Tail:        tail,
		Since:       since,
		Timestamps:  timestamps,
	})
	if err != nil {
		common.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, instanceLogsResponse{
		OK:          true,
		InstanceID:  instance.ID,
		ContainerID: instance.ContainerID,
		Tail:        tail,
		Since:       since,
		Timestamps:  timestamps,
		Logs:        output,
	})
}

func handleListDBGenerationsAction(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	services service.Services,
	instance *domain.Instance,
) {
	if services.App == nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "pocketbase app is not ready"})
		return
	}

	limit, ok := parseListLimit(w, r)
	if !ok {
		return
	}

	records := []*pbcore.Record{}
	query := services.App.RecordQuery("db_generations").
		AndWhere(dbx.HashExp{"db_generations.instance": instance.ID}).
		OrderBy("db_generations.generation_no DESC").
		OrderBy("db_generations.created DESC").
		Limit(int64(limit))
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&records); err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	items := make([]dbGenerationResponse, 0, len(records))
	for _, record := range records {
		if record == nil {
			continue
		}
		items = append(items, dbGenerationResponse{
			ID:                record.Id,
			InstanceID:        record.GetString("instance"),
			GenerationNo:      record.GetInt("generation_no"),
			Status:            record.GetString("status"),
			Source:            record.GetString("source"),
			BaseBackupID:      record.GetString("base_backup"),
			SourceGeneration:  record.GetString("source_generation"),
			StorageSnapshotID: record.GetString("storage_snapshot"),
			StorageProvider:   record.GetString("storage_provider"),
			Bucket:            record.GetString("bucket"),
			ObjectPrefix:      record.GetString("object_prefix"),
			RestoreTimestamp:  record.GetString("restore_timestamp"),
			Notes:             record.GetString("notes"),
			CreatedAt:         record.GetDateTime("created").Time().UTC().Format(time.RFC3339),
			UpdatedAt:         record.GetDateTime("updated").Time().UTC().Format(time.RFC3339),
		})
	}

	common.WriteJSON(w, http.StatusOK, listDBGenerationsResponse{Items: items})
}

func handleListStorageSnapshotsAction(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	services service.Services,
	instance *domain.Instance,
) {
	if services.App == nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "pocketbase app is not ready"})
		return
	}

	limit, ok := parseListLimit(w, r)
	if !ok {
		return
	}

	records := []*pbcore.Record{}
	query := services.App.RecordQuery("storage_snapshots").
		AndWhere(dbx.HashExp{"storage_snapshots.instance": instance.ID}).
		OrderBy("storage_snapshots.snapshot_no DESC").
		OrderBy("storage_snapshots.created DESC").
		Limit(int64(limit))
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&records); err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	items := make([]storageSnapshotResponse, 0, len(records))
	for _, record := range records {
		if record == nil {
			continue
		}
		items = append(items, storageSnapshotResponse{
			ID:               record.Id,
			InstanceID:       record.GetString("instance"),
			SnapshotNo:       record.GetInt("snapshot_no"),
			Status:           record.GetString("status"),
			Source:           record.GetString("source"),
			BackupID:         record.GetString("backup"),
			StorageProvider:  record.GetString("storage_provider"),
			Bucket:           record.GetString("bucket"),
			ObjectPrefix:     record.GetString("object_prefix"),
			WatermarkTS:      formatRecordDateField(record, "watermark_ts"),
			SourceSnapshotID: record.GetString("source_snapshot"),
			Notes:            record.GetString("notes"),
			Meta:             recordMapField(record, "meta"),
			CreatedAt:        record.GetDateTime("created").Time().UTC().Format(time.RFC3339),
			UpdatedAt:        record.GetDateTime("updated").Time().UTC().Format(time.RFC3339),
		})
	}

	common.WriteJSON(w, http.StatusOK, listStorageSnapshotsResponse{Items: items})
}

func handleGetInstance(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	instance, err := services.Instances.GetInstance(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	group, err := services.Groups.GetGroup(ctx, instance.GroupID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if group.UserID != userID {
		common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	common.WriteJSON(w, http.StatusOK, mapInstance(instance))
}

func handleUpdateInstance(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	instance, err := services.Instances.GetInstance(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	observed := *instance
	currentGroup, err := services.Groups.GetGroup(ctx, instance.GroupID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if currentGroup.UserID != userID {
		common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	if services.App != nil {
		busy, err := imageReleaseBusy(services.App, instance.ID)
		if err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if busy || instance.Status == domain.InstanceStatusMigrating {
			common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "wait for the current instance task to finish"})
			return
		}
	}

	req := saveInstanceRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	targetGroupID := instance.GroupID
	targetGroup := currentGroup
	if req.ImageID != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "image selection is only supported when creating an instance"})
		return
	}
	if req.GroupID != "" {
		nextGroup, err := services.Groups.GetGroup(ctx, req.GroupID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "group not found"})
				return
			}
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if nextGroup.UserID != userID {
			common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		targetGroupID = req.GroupID
		targetGroup = nextGroup
	}

	if req.HostPort != 0 {
		if err := ensureHostPortAvailableForUpdate(ctx, services, targetGroupID, instance.ID, req.HostPort); err != nil {
			switch {
			case errors.Is(err, errHostPortOutOfRange):
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			case errors.Is(err, errHostPortInUse):
				common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			default:
				common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			}
			return
		}
	} else if req.GroupID != "" && instance.HostPort > 0 {
		if err := ensureHostPortAvailableForUpdate(ctx, services, targetGroupID, instance.ID, instance.HostPort); err != nil {
			switch {
			case errors.Is(err, errHostPortInUse):
				common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "host_port is already in use on target vps"})
			default:
				common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			}
			return
		}
	}

	if req.GroupID != "" {
		instance.GroupID = targetGroupID
	}
	if req.Name != "" {
		normalizedName, err := normalizeInstanceName(req.Name)
		if err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		instance.Name = normalizedName
	}
	if req.BackupMode != "" {
		normalizedBackupMode, err := normalizeBackupMode(req.BackupMode)
		if err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		instance.BackupMode = normalizedBackupMode
	}
	if req.Status != "" {
		instance.Status = domain.InstanceStatus(req.Status)
	}
	if req.RetentionState != "" {
		instance.RetentionState = domain.RetentionState(req.RetentionState)
	}
	if req.HostPort != 0 {
		instance.HostPort = req.HostPort
	}
	if req.ContainerID != "" {
		instance.ContainerID = req.ContainerID
	}
	domainInputChanged := req.Domain != nil || req.DomainCertMode != nil || req.DomainTLSCert != nil || req.DomainTLSKey != nil
	oldDomain := instance.Domain
	oldDomainManaged := instance.DomainDNSManaged
	if domainInputChanged {
		desiredDomain := instance.Domain
		if req.Domain != nil {
			normalizedDomain, err := normalizeDomain(*req.Domain)
			if err != nil {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			desiredDomain = normalizedDomain
		}
		desiredMode := strings.TrimSpace(instance.DomainCertMode)
		if req.DomainCertMode != nil {
			normalizedMode, err := normalizeDomainCertMode(*req.DomainCertMode)
			if err != nil {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			desiredMode = normalizedMode
		}
		if desiredMode == "" {
			desiredMode = ingress.CertModeAuto
		}
		desiredCert := strings.TrimSpace(instance.DomainTLSCert)
		if req.DomainTLSCert != nil {
			desiredCert = stringPointerValue(req.DomainTLSCert)
		}
		desiredKey := strings.TrimSpace(instance.DomainTLSKey)
		if req.DomainTLSKey != nil {
			desiredKey = stringPointerValue(req.DomainTLSKey)
		}
		if desiredDomain == "" {
			if req.Domain != nil {
				desiredCert = ""
				desiredKey = ""
				desiredMode = ingress.CertModeAuto
			} else if desiredCert != "" || desiredKey != "" {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "domain_tls_cert and domain_tls_key require a domain"})
				return
			} else if desiredMode != ingress.CertModeAuto {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "domain_cert_mode requires a domain"})
				return
			}
		} else {
			if desiredCert != "" || desiredKey != "" {
				if err := ingress.ValidateOriginCertificate(desiredCert, desiredKey, desiredDomain); err != nil {
					common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
					return
				}
			}
			if desiredMode == ingress.CertModeOrigin && (desiredCert == "" || desiredKey == "") {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": ingress.ErrOriginCertRequired.Error()})
				return
			}
		}
		instance.Domain = desiredDomain
		instance.DomainCertMode = desiredMode
		instance.DomainTLSCert = desiredCert
		instance.DomainTLSKey = desiredKey
		instance.DomainDNSManaged = false
		if desiredDomain != "" {
			cfg := ingress.FromSettings()
			if cfg.Enabled {
				if err := cfg.Validate(); err != nil {
					common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
					return
				}
			}
			host, err := services.Hosts.GetHost(ctx, targetGroup.HostID)
			if err != nil {
				common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "unable to load instance host"})
				return
			}
			managed, _, err := ingress.SyncCustomDomain(ctx, desiredDomain, host.IP, desiredMode, desiredCert != "" && desiredKey != "")
			if err != nil {
				writeDomainError(w, err)
				return
			}
			instance.DomainDNSManaged = managed
		}
	}
	if req.DiskLimitMB != 0 {
		instance.DiskLimitMB = req.DiskLimitMB
	}
	if req.CORSOrigins != "" {
		normalizedCORSOrigins, err := normalizeCORSOriginsInput(req.CORSOrigins)
		if err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		instance.CORSOrigins = serializeCORSOrigins(normalizedCORSOrigins)
	}
	instance.LastErrorMessage = req.LastErrorMessage
	if req.CurrentVersionID != "" {
		instance.CurrentVersionID = req.CurrentVersionID
	}
	if req.CurrentGeneration != "" {
		instance.CurrentGeneration = req.CurrentGeneration
	}
	if req.CurrentStorageSnapshot != "" {
		instance.CurrentStorageSnapshot = req.CurrentStorageSnapshot
	}

	if err := commitInstanceMutation(ctx, services, &observed, func(scoped service.Services) error {
		return scoped.Instances.SaveInstance(ctx, instance)
	}); err != nil {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	if oldDomainManaged && oldDomain != "" && oldDomain != instance.Domain {
		_ = ingress.DeleteDomainRecord(ctx, oldDomain)
	}

	common.WriteJSON(w, http.StatusOK, mapInstance(instance))
}

func ensureHostPortAvailableForUpdate(
	ctx context.Context,
	services service.Services,
	groupID string,
	instanceID string,
	hostPort int,
) error {
	if hostPort < minInstanceHostPort || hostPort > maxInstanceHostPort {
		return errHostPortOutOfRange
	}
	if services.Instances == nil {
		return errors.New("instance service is not configured")
	}

	instances, err := services.Instances.ListInstancesByGroup(ctx, groupID, 5000)
	if err != nil {
		return err
	}
	for _, item := range instances {
		if item == nil || item.ID == instanceID {
			continue
		}
		if item.RetentionState == domain.RetentionStateDeleted || item.Status == domain.InstanceStatusDeleted {
			continue
		}
		if item.HostPort == hostPort {
			return errHostPortInUse
		}
	}

	return nil
}

func mapInstance(instance *domain.Instance) instanceResponse {
	requestedCertMode := strings.TrimSpace(instance.DomainCertMode)
	effectiveCertMode := ""
	if instance.Domain != "" {
		if requestedCertMode == "" {
			requestedCertMode = ingress.CertModeAuto
		}
		effectiveCertMode = ingress.ResolveCustomCertMode(instance)
	} else {
		requestedCertMode = ""
	}
	return instanceResponse{
		Image:                   instance.Image,
		ImageName:               instance.ImageName,
		ImageVersion:            instance.ImageVersion,
		ImageDigest:             instance.ImageDigest,
		ReleasePrepared:         instance.ReleasePrepared,
		ID:                      instance.ID,
		GroupID:                 instance.GroupID,
		Name:                    instance.Name,
		BackupMode:              normalizeBackupModeOrDefault(instance.BackupMode),
		CORSOrigins:             parseSerializedCORSOrigins(instance.CORSOrigins),
		Status:                  string(instance.Status),
		RetentionState:          string(instance.RetentionState),
		HostPort:                instance.HostPort,
		ContainerID:             instance.ContainerID,
		Domain:                  instance.Domain,
		DefaultDomain:           instance.DefaultDomain,
		DomainDNSManaged:        instance.DomainDNSManaged,
		DomainCertMode:          requestedCertMode,
		DomainCertModeEffective: effectiveCertMode,
		DomainTLSConfigured:     strings.TrimSpace(instance.DomainTLSCert) != "" && strings.TrimSpace(instance.DomainTLSKey) != "",
		DiskLimitMB:             instance.DiskLimitMB,
		BackupPurgeAfter:        timePtrString(instance.BackupPurgeAfter),
		StoppedAt:               timePtrString(instance.StoppedAt),
		LastErrorMessage:        instance.LastErrorMessage,
		CurrentVersionID:        instance.CurrentVersionID,
		CurrentGeneration:       instance.CurrentGeneration,
		CurrentStorageSnapshot:  instance.CurrentStorageSnapshot,
		CreatedAt:               instance.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:               instance.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func loadOwnedInstance(
	ctx context.Context,
	services service.Services,
	userID string,
	instanceID string,
) (*domain.Instance, *domain.Group, *domain.Host, int, error) {
	instance, err := services.Instances.GetInstance(ctx, instanceID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, nil, http.StatusNotFound, errors.New("instance not found")
		}
		return nil, nil, nil, http.StatusInternalServerError, err
	}

	group, err := services.Groups.GetGroup(ctx, instance.GroupID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, nil, http.StatusNotFound, errors.New("group not found")
		}
		return nil, nil, nil, http.StatusInternalServerError, err
	}
	if group.UserID != userID {
		return nil, nil, nil, http.StatusForbidden, errors.New("forbidden")
	}

	host, err := services.Hosts.GetHost(ctx, group.HostID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, nil, http.StatusNotFound, errors.New("host not found")
		}
		return nil, nil, nil, http.StatusInternalServerError, err
	}
	if host.UserID != userID {
		return nil, nil, nil, http.StatusForbidden, errors.New("forbidden")
	}

	return instance, group, host, 0, nil
}

func queueInstanceActionTask(
	ctx context.Context,
	services service.Services,
	instance *domain.Instance,
	group *domain.Group,
	host *domain.Host,
	taskType domain.TaskType,
	payload map[string]any,
) (*domain.Task, error) {
	if services.App != nil && !services.App.IsTransactional() {
		var task *domain.Task
		var fresh *domain.Instance
		err := services.App.RunInTransaction(func(tx pbcore.App) error {
			scoped := service.NewServices(pbstore.NewRepositories(tx), tx)
			var err error
			fresh, err = scoped.Instances.GetInstance(ctx, instance.ID)
			if err != nil {
				return err
			}
			if fresh.Status != instance.Status || fresh.CurrentVersionID != instance.CurrentVersionID || fresh.CurrentGeneration != instance.CurrentGeneration || fresh.CurrentStorageSnapshot != instance.CurrentStorageSnapshot || fresh.GroupID != instance.GroupID {
				return errors.New("instance changed; refresh before retrying")
			}
			task, err = queueInstanceActionTask(ctx, scoped, fresh, group, host, taskType, payload)
			return err
		})
		if err == nil {
			*instance = *fresh
		}
		return task, err
	}
	prevStatus := instance.Status
	if prevStatus == domain.InstanceStatusMigrating {
		return nil, errors.New("wait for the current instance task to finish")
	}
	if services.App != nil {
		busy, err := imageReleaseBusy(services.App, instance.ID)
		if err != nil {
			return nil, err
		}
		if busy {
			return nil, errors.New("wait for the current release task to finish")
		}
	}
	prevMessage := instance.LastErrorMessage

	instance.Status = domain.InstanceStatusMigrating
	instance.LastErrorMessage = ""
	if err := services.Instances.SaveInstance(ctx, instance); err != nil {
		return nil, err
	}

	if payload == nil {
		payload = map[string]any{}
	}
	// Handlers that need to decide post-task behavior based on the
	// instance's pre-migrating state (e.g. publish_version chaining
	// start_instance only when the instance was running) read prev_status
	// from the payload — instance.Status itself is overwritten with
	// `migrating` above.
	if _, ok := payload["prev_status"]; !ok {
		payload["prev_status"] = string(prevStatus)
	}
	task, err := queueInstanceTask(ctx, services, instance, group, host, taskType, payload)
	if err != nil {
		instance.Status = prevStatus
		instance.LastErrorMessage = prevMessage
		_ = services.Instances.SaveInstance(ctx, instance)
		return nil, err
	}
	return task, nil
}

func queueInstanceTask(
	ctx context.Context,
	services service.Services,
	instance *domain.Instance,
	group *domain.Group,
	host *domain.Host,
	taskType domain.TaskType,
	payload map[string]any,
) (*domain.Task, error) {
	if payload == nil {
		payload = map[string]any{}
	}
	payload["instance_id"] = instance.ID
	payload["group_id"] = group.ID
	payload["host_id"] = host.ID

	task := &domain.Task{
		Type:       taskType,
		Status:     domain.TaskStatusPending,
		InstanceID: instance.ID,
		GroupID:    group.ID,
		HostID:     host.ID,
		MaxRetries: 3,
		Payload:    payload,
		IdempotencyKey: fmt.Sprintf(
			"%s:%s:%d",
			string(taskType),
			instance.ID,
			time.Now().UnixNano(),
		),
	}
	if err := services.Tasks.SaveTask(ctx, task); err != nil {
		return nil, err
	}
	return task, nil
}

func parseInstanceActionPath(path string) (string, string, bool) {
	if !strings.HasPrefix(path, instancesItemPrefix) {
		return "", "", false
	}

	tail := strings.TrimPrefix(path, instancesItemPrefix)
	parts := strings.Split(tail, "/")
	if len(parts) != 2 {
		return "", "", false
	}

	id := strings.TrimSpace(parts[0])
	action := strings.TrimSpace(parts[1])
	if id == "" || action == "" {
		return "", "", false
	}

	switch action {
	case "start", "restart", "stop", "delete", "purge", "restore", "backup-mode", "cors", "logs", "db-generations", "storage-snapshots":
		return id, action, true
	default:
		return "", "", false
	}
}

func parseListLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed <= 0 {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "limit must be a positive integer"})
			return 0, false
		}
		if parsed > 500 {
			parsed = 500
		}
		limit = parsed
	}
	return limit, true
}

func formatRecordDateField(record *pbcore.Record, field string) string {
	value := record.GetDateTime(field)
	if value.IsZero() {
		return ""
	}
	return value.Time().UTC().Format(time.RFC3339)
}

func recordMapField(record *pbcore.Record, field string) map[string]any {
	raw := record.Get(field)
	if raw == nil {
		return nil
	}

	blob, err := json.Marshal(raw)
	if err != nil || string(blob) == "null" {
		return nil
	}

	var out map[string]any
	if err := json.Unmarshal(blob, &out); err != nil {
		return nil
	}
	return out
}

func normalizeBackupMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		mode = defaultBackupMode
	}
	switch mode {
	case "daily_full", "streaming":
		return mode, nil
	default:
		return "", errors.New("backup_mode must be daily_full or streaming")
	}
}

func normalizeBackupModeOrDefault(raw string) string {
	mode, err := normalizeBackupMode(raw)
	if err != nil {
		return defaultBackupMode
	}
	return mode
}

func normalizeCORSOriginsInput(raw any) ([]string, error) {
	parts := splitCORSRawInput(raw)
	if len(parts) == 0 {
		return []string{}, nil
	}

	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		normalized, err := normalizeSingleCORSOrigin(part)
		if err != nil {
			return nil, err
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	if len(out) > maxCORSOrigins {
		return nil, fmt.Errorf("too many CORS origins, max %d", maxCORSOrigins)
	}
	return out, nil
}

func splitCORSRawInput(raw any) []string {
	parts := make([]string, 0)
	appendPart := func(text string) {
		for _, item := range strings.FieldsFunc(text, func(r rune) bool {
			return r == '\n' || r == ','
		}) {
			trimmed := strings.TrimSpace(item)
			if trimmed != "" {
				parts = append(parts, trimmed)
			}
		}
	}

	switch value := raw.(type) {
	case nil:
		return parts
	case string:
		appendPart(value)
	case []string:
		for _, item := range value {
			appendPart(item)
		}
	case []any:
		for _, item := range value {
			appendPart(fmt.Sprintf("%v", item))
		}
	default:
		appendPart(fmt.Sprintf("%v", value))
	}

	return parts
}

func normalizeSingleCORSOrigin(raw string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return "", errors.New("CORS origin must not be empty")
	}
	if value == "*" {
		return "", errors.New("use empty cors_origins to keep PocketBase default behavior")
	}
	if strings.ContainsAny(value, " \t\r") {
		return "", fmt.Errorf("invalid CORS origin: %s", value)
	}

	if strings.Contains(value, "://") {
		schemeSep := strings.SplitN(value, "://", 2)
		if len(schemeSep) != 2 {
			return "", fmt.Errorf("invalid CORS origin: %s", value)
		}
		scheme := schemeSep[0]
		if scheme != "http" && scheme != "https" {
			return "", fmt.Errorf("invalid CORS scheme: %s", scheme)
		}
		if strings.ContainsAny(schemeSep[1], "/?#") {
			return "", fmt.Errorf("invalid CORS origin: %s", value)
		}
		host, port, err := splitHostPort(schemeSep[1])
		if err != nil {
			return "", err
		}
		if err := validateCORSHost(host, false); err != nil {
			return "", err
		}
		if port != "" {
			return scheme + "://" + host + ":" + port, nil
		}
		return scheme + "://" + host, nil
	}

	host, port, err := splitHostPort(value)
	if err != nil {
		return "", err
	}
	if err := validateCORSHost(host, true); err != nil {
		return "", err
	}
	if port != "" {
		return "https://" + host + ":" + port, nil
	}
	return "https://" + host, nil
}

func splitHostPort(raw string) (string, string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", "", errors.New("invalid CORS host")
	}
	host := raw
	port := ""

	lastColon := strings.LastIndex(raw, ":")
	if lastColon > 0 {
		hostCandidate := raw[:lastColon]
		portCandidate := raw[lastColon+1:]
		if portCandidate != "" && strings.IndexFunc(portCandidate, func(r rune) bool { return r < '0' || r > '9' }) == -1 {
			value, err := strconv.Atoi(portCandidate)
			if err != nil || value < 1 || value > 65535 {
				return "", "", fmt.Errorf("invalid CORS origin port: %s", portCandidate)
			}
			host = hostCandidate
			port = portCandidate
		}
	}

	return strings.TrimSpace(host), port, nil
}

func validateCORSHost(host string, allowSingleLabel bool) error {
	host = strings.TrimSpace(strings.ToLower(host))
	if host == "" {
		return errors.New("invalid CORS host")
	}
	if strings.Contains(host, "..") || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return fmt.Errorf("invalid CORS host: %s", host)
	}
	if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
		return nil
	}
	if host == "localhost" {
		return nil
	}
	if strings.Contains(host, "*") {
		if !isValidWildcardHost(host) {
			return fmt.Errorf("invalid CORS host: %s", host)
		}
		return nil
	}

	labels := strings.Split(host, ".")
	if len(labels) == 1 && !allowSingleLabel {
		return errors.New("CORS domain must include dot, wildcard, localhost, or IPv4 host")
	}
	for _, label := range labels {
		if !hostLabelRe.MatchString(label) {
			return fmt.Errorf("invalid CORS host: %s", host)
		}
	}
	return nil
}

func isValidWildcardHost(host string) bool {
	labels := strings.Split(host, ".")
	if len(labels) == 0 {
		return false
	}
	for _, label := range labels {
		if label == "*" {
			continue
		}
		if !hostLabelRe.MatchString(label) {
			return false
		}
	}
	return true
}

func parseSerializedCORSOrigins(raw string) []string {
	parts := splitCORSRawInput(raw)
	if len(parts) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, item := range parts {
		value := strings.ToLower(strings.TrimSpace(item))
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func serializeCORSOrigins(origins []string) string {
	if len(origins) == 0 {
		return ""
	}
	return strings.Join(origins, "\n")
}

func parseBoolQuery(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func timePtrString(value *time.Time) *string {
	if value == nil {
		return nil
	}
	formatted := value.UTC().Format(time.RFC3339)
	return &formatted
}
