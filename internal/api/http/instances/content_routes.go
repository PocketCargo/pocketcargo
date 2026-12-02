package instancesapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"os"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/secretcodec"
)

// envSecretCodec encrypts/decrypts version_envs.env_value when is_secret=true.
// Reuses the same master key as host SSH password encryption.
func envSecretCodec() *secretcodec.Codec {
	return secretcodec.New(os.Getenv("POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY"))
}

const (
	instanceVersionsCollection = "instance_versions"
	artifactsCollection        = "artifacts"
	versionArtifactsCollection = "version_artifacts"
	versionEnvsCollection      = "version_envs"
	dbGenerationsCollection    = "db_generations"
	storageSnapshotsCollection = "storage_snapshots"

	maxArtifactUploadBytes = 20 << 20
)

var envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type artifactUploadResponse struct {
	OK           bool   `json:"ok"`
	InstanceID   string `json:"instance_id"`
	Kind         string `json:"kind"`
	Path         string `json:"path"`
	ArtifactID   string `json:"artifact_id"`
	VersionID    string `json:"version_id"`
	VersionNo    int    `json:"version_no"`
	DraftReused  bool   `json:"draft_reused"`
	PathReplaced bool   `json:"path_replaced"`
	SHA256       string `json:"sha256"`
	Size         int64  `json:"size"`
}

type artifactDeleteRequest struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
}

type envUpsertRequest struct {
	Items []envUpsertItem `json:"items"`
}

type envUpsertItem struct {
	Key      string `json:"key"`
	Value    string `json:"value"`
	IsSecret bool   `json:"is_secret"`
}

type versionEnvItem struct {
	Key      string `json:"key"`
	Value    string `json:"value"`
	IsSecret bool   `json:"is_secret"`
}

type versionFileItem struct {
	ArtifactID string `json:"artifact_id"`
	Kind       string `json:"kind"`
	Path       string `json:"path"`
	TargetPath string `json:"target_path"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
}

type versionView struct {
	ID            string            `json:"id"`
	VersionNo     int               `json:"version_no"`
	Status        string            `json:"status"`
	Image         string            `json:"image"`
	ImageName     string            `json:"image_name"`
	ImageVersion  string            `json:"image_version"`
	ImageDigest   string            `json:"image_digest"`
	RecoveryReady bool              `json:"recovery_ready"`
	Files         []versionFileItem `json:"files"`
	Envs          []versionEnvItem  `json:"envs"`
}

func handleInstanceContentRoute(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	instanceID string,
	tail string,
	opts RegisterOptions,
) bool {
	if r.Method != http.MethodGet {
		userID, ok := common.RequireAuthUserID(w, r)
		if !ok {
			return true
		}
		_, instance, _, _, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
		if !ok {
			return true
		}
		busy, err := imageReleaseBusy(app, instanceID)
		if err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return true
		}
		if instance.Status == domain.InstanceStatusMigrating || busy {
			common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "wait for the current instance task to finish"})
			return true
		}
	}
	switch {
	case tail == "/versions/draft/image":
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		handleStageImage(ctx, w, r, resolve, instanceID, opts)
		return true
	case tail == "/artifacts":
		switch r.Method {
		case http.MethodPost:
			handleUploadArtifact(ctx, w, r, resolve, instanceID, opts)
		case http.MethodGet:
			handleListArtifacts(ctx, w, r, resolve, instanceID, opts)
		default:
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		}
		return true
	case tail == "/artifacts/delete":
		if r.Method != http.MethodPost {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return true
		}
		handleDeleteArtifactPath(ctx, w, r, resolve, instanceID, opts)
		return true
	case tail == "/envs":
		if r.Method != http.MethodGet {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return true
		}
		handleListInstanceEnvs(ctx, w, r, resolve, instanceID, opts)
		return true
	case tail == "/envs/upsert":
		if r.Method != http.MethodPost {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return true
		}
		handleUpsertInstanceEnvs(ctx, w, r, resolve, instanceID, opts)
		return true
	case strings.HasPrefix(tail, "/envs/"):
		if r.Method != http.MethodDelete {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return true
		}
		envKey := strings.TrimSpace(strings.TrimPrefix(tail, "/envs/"))
		if envKey == "" || strings.Contains(envKey, "/") {
			http.NotFound(w, r)
			return true
		}
		handleDeleteInstanceEnv(ctx, w, r, resolve, instanceID, envKey, opts)
		return true
	case tail == "/version-files":
		if r.Method != http.MethodGet {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return true
		}
		handleVersionFiles(ctx, w, r, resolve, instanceID, opts)
		return true
	case tail == "/versions":
		if r.Method != http.MethodGet {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return true
		}
		handleListVersions(ctx, w, r, resolve, instanceID, opts)
		return true
	case tail == "/versions/draft/reset":
		if r.Method != http.MethodPost {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return true
		}
		handleResetDraft(ctx, w, r, resolve, instanceID, opts)
		return true
	default:
		versionID, action, ok := parseInstanceVersionActionTail(tail)
		if !ok {
			return false
		}
		if r.Method != http.MethodPost {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return true
		}
		switch action {
		case "deploy":
			handleRetryRelease(ctx, w, r, resolve, instanceID, versionID, opts)
		case "submit":
			handleSubmitVersion(ctx, w, r, resolve, instanceID, versionID, opts)
		case "publish":
			handlePublishVersion(ctx, w, r, resolve, instanceID, versionID, opts)
		case "rollback":
			handleRollbackVersion(ctx, w, r, resolve, instanceID, versionID, opts)
		default:
			http.NotFound(w, r)
		}
		return true
	}
}

func handleUploadArtifact(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	instanceID string,
	opts RegisterOptions,
) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, instance, _, _, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
	if !ok {
		return
	}
	_ = services

	if err := r.ParseMultipartForm(maxArtifactUploadBytes + (1 << 20)); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid multipart form"})
		return
	}

	kind := strings.ToLower(strings.TrimSpace(r.FormValue("kind")))
	file, header, err := r.FormFile("file")
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "file is required"})
		return
	}
	defer file.Close()

	fileBytes, err := readBounded(file, maxArtifactUploadBytes)
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if len(fileBytes) == 0 {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "empty file is not allowed"})
		return
	}

	targetPath, err := normalizeArtifactPath(kind, r.FormValue("path"), header.Filename)
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	draft, draftCreated, err := resolveOrCreateDraftVersion(ctx, app, instance.ID, "user_content", true)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	sha := sha256.Sum256(fileBytes)
	shaHex := hex.EncodeToString(sha[:])
	size := int64(len(fileBytes))

	artifact, err := createArtifactRecord(ctx, app, instance.ID, kind, targetPath, fileBytes, shaHex, size)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	// kind-specific linking:
	//   hook / migration → version_artifacts (already part of the version model)
	//   db               → draft db_generation (data lineage, separate from version)
	//   snapshot         → draft storage_snapshot (storage state, separate from version)
	pathReplaced := false
	switch kind {
	case "hook", "migration":
		pathReplaced, err = upsertVersionArtifactPath(ctx, app, draft.Id, artifact.Id, targetPath)
		if err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	case "db":
		if _, _, err := upsertDraftDbGeneration(ctx, app, instance.ID, artifact.Id); err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	case "snapshot":
		if _, _, err := upsertDraftStorageSnapshot(ctx, app, instance.ID, artifact.Id); err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}

	common.WriteJSON(w, http.StatusOK, artifactUploadResponse{
		OK:           true,
		InstanceID:   instance.ID,
		Kind:         kind,
		Path:         targetPath,
		ArtifactID:   artifact.Id,
		VersionID:    draft.Id,
		VersionNo:    draft.GetInt("version_no"),
		DraftReused:  !draftCreated,
		PathReplaced: pathReplaced,
		SHA256:       shaHex,
		Size:         size,
	})
}

func handleListArtifacts(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	instanceID string,
	opts RegisterOptions,
) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	_, instance, _, _, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
	if !ok {
		return
	}

	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "limit must be a positive integer"})
			return
		}
		if parsed > 500 {
			parsed = 500
		}
		limit = parsed
	}
	kindFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("kind")))

	rows := []*pbcore.Record{}
	query := app.RecordQuery(artifactsCollection).
		AndWhere(dbx.HashExp{"artifacts.instance": instance.ID}).
		OrderBy("artifacts.created DESC").
		Limit(int64(limit))
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(row.GetString("kind")))
		if kindFilter != "" && kindFilter != kind {
			continue
		}
		items = append(items, map[string]any{
			"id":         row.Id,
			"kind":       kind,
			"path":       strings.TrimSpace(row.GetString("path")),
			"sha256":     strings.ToLower(strings.TrimSpace(row.GetString("sha256"))),
			"size":       int64(row.GetInt("size")),
			"is_deleted": row.GetBool("is_deleted"),
		})
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"instance_id": instance.ID,
		"items":       items,
	})
}

func handleDeleteArtifactPath(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	instanceID string,
	opts RegisterOptions,
) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	_, instance, _, _, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
	if !ok {
		return
	}

	req := artifactDeleteRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	targetPath, err := normalizeArtifactPath(req.Kind, req.Path, "")
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	draft, draftCreated, err := resolveOrCreateDraftVersion(ctx, app, instance.ID, "user_content", true)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	link, err := findVersionArtifactByPath(ctx, app, draft.Id, targetPath)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	removed := false
	if link != nil {
		if err := app.DeleteWithContext(ctx, link); err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		removed = true
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"instance_id":  instance.ID,
		"path":         targetPath,
		"removed":      removed,
		"version_id":   draft.Id,
		"version_no":   draft.GetInt("version_no"),
		"draft_reused": !draftCreated,
	})
}

func handleListInstanceEnvs(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	instanceID string,
	opts RegisterOptions,
) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	_, instance, _, _, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
	if !ok {
		return
	}

	draftVersion, currentVersion, err := resolveViewVersions(ctx, app, instance)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	version := draftVersion
	if version == nil {
		version = currentVersion
	}
	if version == nil {
		common.WriteJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"instance_id": instance.ID,
			"items":       []versionEnvItem{},
		})
		return
	}

	envs, err := listVersionEnvs(ctx, app, version.Id)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"instance_id": instance.ID,
		"version_id":  version.Id,
		"version_no":  version.GetInt("version_no"),
		"items":       maskEnvValues(envs),
	})
}

func handleUpsertInstanceEnvs(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	instanceID string,
	opts RegisterOptions,
) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	_, instance, _, _, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
	if !ok {
		return
	}

	req := envUpsertRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if len(req.Items) == 0 {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "items is required"})
		return
	}

	draft, draftCreated, err := resolveOrCreateDraftVersion(ctx, app, instance.ID, "user_env", true)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	codec := envSecretCodec()
	for _, item := range req.Items {
		key := strings.TrimSpace(item.Key)
		if !envKeyRe.MatchString(key) {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid env key: " + key})
			return
		}

		// Encrypt at rest for secret-marked envs. The codec is a no-op on
		// empty strings, so an empty secret stays an empty column.
		valueForStore := item.Value
		if item.IsSecret {
			enc, encErr := codec.Encrypt(item.Value)
			if encErr != nil {
				common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "env encryption failed: " + encErr.Error()})
				return
			}
			valueForStore = enc
		}

		existing, err := findVersionEnvByKey(ctx, app, draft.Id, key)
		if err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if existing != nil {
			existing.Set("env_value", valueForStore)
			existing.Set("is_secret", item.IsSecret)
			if err := app.SaveWithContext(ctx, existing); err != nil {
				common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			continue
		}

		col, err := app.FindCollectionByNameOrId(versionEnvsCollection)
		if err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		record := pbcore.NewRecord(col)
		record.Set("version", draft.Id)
		record.Set("env_key", key)
		record.Set("env_value", valueForStore)
		record.Set("is_secret", item.IsSecret)
		if err := app.SaveWithContext(ctx, record); err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}

	envs, err := listVersionEnvs(ctx, app, draft.Id)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"instance_id":  instance.ID,
		"version_id":   draft.Id,
		"version_no":   draft.GetInt("version_no"),
		"draft_reused": !draftCreated,
		"item_count":   len(envs),
		"items":        maskEnvValues(envs),
	})
}

func handleDeleteInstanceEnv(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	instanceID string,
	envKey string,
	opts RegisterOptions,
) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	_, instance, _, _, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
	if !ok {
		return
	}

	key := strings.TrimSpace(envKey)
	if !envKeyRe.MatchString(key) {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid env key"})
		return
	}

	draft, draftCreated, err := resolveOrCreateDraftVersion(ctx, app, instance.ID, "user_env", true)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	record, err := findVersionEnvByKey(ctx, app, draft.Id, key)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	removed := false
	if record != nil {
		if err := app.DeleteWithContext(ctx, record); err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		removed = true
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"instance_id":  instance.ID,
		"key":          key,
		"removed":      removed,
		"version_id":   draft.Id,
		"version_no":   draft.GetInt("version_no"),
		"draft_reused": !draftCreated,
	})
}

func handleVersionFiles(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	instanceID string,
	opts RegisterOptions,
) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	_, instance, _, _, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
	if !ok {
		return
	}

	draft, current, err := resolveViewVersions(ctx, app, instance)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	var draftPayload any = nil
	if draft != nil {
		view, err := buildVersionView(ctx, app, draft)
		if err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		draftPayload = view
	}

	var currentPayload any = nil
	if current != nil {
		view, err := buildVersionView(ctx, app, current)
		if err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		currentPayload = view
	}

	currentGeneration := any(nil)
	if strings.TrimSpace(instance.CurrentGeneration) != "" {
		currentGeneration = map[string]any{"id": strings.TrimSpace(instance.CurrentGeneration)}
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":                    true,
		"instance_id":           instance.ID,
		"current_db_generation": currentGeneration,
		"current_version":       currentPayload,
		"draft_version":         draftPayload,
	})
}

// handleListVersions returns every instance_versions row that belongs to
// the caller's instance, ordered by version_no DESC. This is the user-
// scoped equivalent of querying the instance_versions PB collection
// directly (which requires superuser auth); it lets the CLI translate a
// human-friendly --to-version <N> into the archived row's id for the
// rollback endpoint.
func handleListVersions(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	instanceID string,
	opts RegisterOptions,
) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	_, instance, _, _, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
	if !ok {
		return
	}

	rows := []*pbcore.Record{}
	query := app.RecordQuery(instanceVersionsCollection).
		AndWhere(dbx.HashExp{"instance_versions.instance": instance.ID}).
		OrderBy("instance_versions.version_no DESC")
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		items = append(items, map[string]any{
			"id":         row.Id,
			"version_no": row.GetInt("version_no"),
			"status":     row.GetString("status"),
			"image":      row.GetString("image"), "image_name": row.GetString("image_name"), "image_version": row.GetString("image_version"), "image_digest": row.GetString("image_digest"), "recovery_ready": row.GetBool("recovery_ready"),
			"created": row.GetDateTime("created").Time().UTC().Format("2006-01-02T15:04:05.000Z"),
		})
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"instance_id": instance.ID,
		"items":       items,
	})
}

// handleResetDraft deletes the current draft (if any) and recreates a fresh
// draft. By default the new draft inherits all artifacts and envs from the
// active version. Pass `from_scratch=1` to start with an empty draft instead.
func handleResetDraft(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	instanceID string,
	opts RegisterOptions,
) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	_, instance, _, _, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
	if !ok {
		return
	}

	fromScratch := parseBoolQuery(r.URL.Query().Get("from_scratch"))

	existing, err := findLatestVersionByStatus(ctx, app, instance.ID, "draft")
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if existing != nil {
		if err := deleteVersionArtifacts(ctx, app, existing.Id); err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if err := deleteVersionEnvs(ctx, app, existing.Id); err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if err := app.DeleteWithContext(ctx, existing); err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}

	// Also clear any draft db_generation / storage_snapshot. They live in
	// independent collections and have replacement (not inheritance) semantics,
	// so a reset always drops them regardless of fromScratch — there's nothing
	// to inherit from active for these resources.
	if draftGen, err := findLatestDbGenerationByStatus(ctx, app, instance.ID, "draft"); err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	} else if draftGen != nil {
		if err := app.DeleteWithContext(ctx, draftGen); err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	if draftSnap, err := findLatestStorageSnapshotByStatus(ctx, app, instance.ID, "draft"); err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	} else if draftSnap != nil {
		if err := app.DeleteWithContext(ctx, draftSnap); err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}

	draft, _, err := createDraftVersion(ctx, app, instance.ID, "user_reset", !fromScratch)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	view, err := buildVersionView(ctx, app, draft)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"instance_id":    instance.ID,
		"version_id":     draft.Id,
		"version_no":     draft.GetInt("version_no"),
		"from_scratch":   fromScratch,
		"previous_draft": existingDraftID(existing),
		"draft":          view,
	})
}

func existingDraftID(rec *pbcore.Record) string {
	if rec == nil {
		return ""
	}
	return rec.Id
}

func deleteVersionArtifacts(ctx context.Context, app pbcore.App, versionID string) error {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(versionArtifactsCollection).
		AndWhere(dbx.HashExp{"version_artifacts.version": versionID})
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return err
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		if err := app.DeleteWithContext(ctx, row); err != nil {
			return err
		}
	}
	return nil
}

func deleteVersionEnvs(ctx context.Context, app pbcore.App, versionID string) error {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(versionEnvsCollection).
		AndWhere(dbx.HashExp{"version_envs.version": versionID})
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return err
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		if err := app.DeleteWithContext(ctx, row); err != nil {
			return err
		}
	}
	return nil
}

func handleSubmitVersion(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	instanceID string,
	versionID string,
	opts RegisterOptions,
) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	_, instance, _, _, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
	if !ok {
		return
	}

	version, err := app.FindRecordById(instanceVersionsCollection, versionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			common.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "version not found"})
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if version.GetString("instance") != instance.ID {
		common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	if strings.TrimSpace(version.GetString("status")) != "draft" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "version must be draft"})
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"instance_id": instance.ID,
		"version_id":  version.Id,
		"version_no":  version.GetInt("version_no"),
		"status":      "submitted",
	})
}

func handlePublishVersion(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	instanceID string,
	versionID string,
	opts RegisterOptions,
) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	_, instance, group, host, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
	if !ok {
		return
	}

	version, err := app.FindRecordById(instanceVersionsCollection, versionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			common.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "version not found"})
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if version.GetString("instance") != instance.ID {
		common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	if strings.TrimSpace(version.GetString("status")) != "draft" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "version must be draft"})
		return
	}

	if imageChanges(instance, version) {
		queueImageRelease(ctx, w, app, instance, group, host, version, false)
		return
	}
	response, err := commitContentRelease(ctx, app, instance, version.Id, false)
	if err != nil {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	common.WriteJSON(w, http.StatusOK, response)
}

// handleRollbackVersion swaps the instance back to a previously published
// version, restoring the generation and storage_snapshot that were paired
// with it at original publish time. The flow:
//
//  1. Validate target version is archived and belongs to this instance.
//  2. Flip DB state: target version → active, current active → archived;
//     same for paired generation and storage_snapshot.
//  3. Update instance.current_* pointers (but NOT container_id — leave it
//     pointing at the OLD container so the chained task can stop it).
//  4. Queue a publish_version task. Its existing logic will:
//     - Re-sync files (idempotent — files are still on disk from original
//     publish, but writing them again costs little and self-heals)
//     - Compute the new container name from the now-updated instance
//     pointers (which equals the original target container name)
//     - docker stop the previous container_id (the one currently running)
//     - Update instance.container_id, chain start_instance
func handleRollbackVersion(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	instanceID string,
	targetVersionID string,
	opts RegisterOptions,
) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	_, instance, group, host, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
	if !ok {
		return
	}

	target, err := app.FindRecordById(instanceVersionsCollection, targetVersionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			common.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "version not found"})
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if target.GetString("instance") != instance.ID {
		common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	status := strings.TrimSpace(target.GetString("status"))
	if status == "active" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "target version is already active"})
		return
	}
	if status != "archived" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "target version must be archived to roll back"})
		return
	}

	if imageChanges(instance, target) || target.GetBool("recovery_ready") {
		queueImageRelease(ctx, w, app, instance, group, host, target, true)
		return
	}
	response, err := commitContentRelease(ctx, app, instance, target.Id, true)
	if err != nil {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	common.WriteJSON(w, http.StatusOK, response)
}

// flipResourceToActive switches the given row to status="active" and demotes
// the previously active row (if any, distinct from target) to "superseded".
// Used for db_generations and storage_snapshots which use draft/active/
// superseded/failed (no "archived" status).
func flipResourceToActive(
	ctx context.Context,
	app pbcore.App,
	collection string,
	instanceID string,
	targetID string,
) error {
	// Find current active (if any)
	rows := []*pbcore.Record{}
	query := app.RecordQuery(collection).
		AndWhere(dbx.HashExp{collection + ".instance": instanceID}).
		AndWhere(dbx.HashExp{collection + ".status": "active"}).
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return err
	}
	if len(rows) > 0 && rows[0] != nil && rows[0].Id != targetID {
		rows[0].Set("status", "superseded")
		if err := app.SaveWithContext(ctx, rows[0]); err != nil {
			return err
		}
	}

	target, err := app.FindRecordById(collection, targetID)
	if err != nil {
		return err
	}
	target.Set("status", "active")
	return app.SaveWithContext(ctx, target)
}

func loadContentContext(
	ctx context.Context,
	w http.ResponseWriter,
	resolve resolver,
	userID string,
	instanceID string,
	opts RegisterOptions,
) (service.Services, *domain.Instance, *domain.Group, *domain.Host, pbcore.App, bool) {
	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return service.Services{}, nil, nil, nil, nil, false
	}

	instance, group, host, status, err := loadOwnedInstance(ctx, services, userID, instanceID)
	if err != nil {
		common.WriteJSON(w, status, map[string]string{"error": err.Error()})
		return service.Services{}, nil, nil, nil, nil, false
	}

	var app pbcore.App
	if opts.ResolveCoreApp != nil {
		app = opts.ResolveCoreApp()
	}
	if app == nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "pocketbase app is not ready"})
		return service.Services{}, nil, nil, nil, nil, false
	}

	return services, instance, group, host, app, true
}

func parseInstanceContentPath(path string) (string, string, bool) {
	if !strings.HasPrefix(path, instancesItemPrefix) {
		return "", "", false
	}
	tail := strings.TrimPrefix(path, instancesItemPrefix)
	parts := strings.Split(tail, "/")
	if len(parts) < 2 {
		return "", "", false
	}
	id := strings.TrimSpace(parts[0])
	if id == "" {
		return "", "", false
	}
	rest := "/" + strings.Join(parts[1:], "/")
	return id, rest, true
}

func parseInstanceVersionActionTail(tail string) (string, string, bool) {
	parts := strings.Split(strings.TrimPrefix(tail, "/"), "/")
	if len(parts) != 3 || parts[0] != "versions" {
		return "", "", false
	}
	versionID := strings.TrimSpace(parts[1])
	action := strings.TrimSpace(parts[2])
	if versionID == "" || action == "" {
		return "", "", false
	}
	switch action {
	case "submit", "publish", "rollback", "deploy":
		return versionID, action, true
	default:
		return "", "", false
	}
}

func normalizeArtifactPath(kindRaw string, inputPath string, filename string) (string, error) {
	kind := strings.ToLower(strings.TrimSpace(kindRaw))
	cleaned := normalizePath(inputPath)

	baseName := strings.TrimSpace(path.Base(filename))
	if baseName == "." || baseName == "/" {
		baseName = ""
	}

	switch kind {
	case "hook":
		if cleaned == "" {
			if baseName == "" {
				return "", errors.New("path is required")
			}
			cleaned = "pb_hooks/" + baseName
		}
		if !strings.HasPrefix(cleaned, "pb_hooks/") {
			cleaned = "pb_hooks/" + cleaned
		}
	case "migration":
		if cleaned == "" {
			if baseName == "" {
				return "", errors.New("path is required")
			}
			cleaned = "pb_migrations/" + baseName
		}
		if !strings.HasPrefix(cleaned, "pb_migrations/") {
			cleaned = "pb_migrations/" + cleaned
		}
	case "db":
		if cleaned == "" || cleaned == "pb_data/data.db" {
			cleaned = "pb_data/data.db"
		} else {
			return "", errors.New("db artifact path must be pb_data/data.db")
		}
	case "snapshot":
		if cleaned == "" {
			cleaned = "pb_data/storage.tar.gz"
		}
		if !strings.HasPrefix(cleaned, "pb_data/") {
			cleaned = "pb_data/" + cleaned
		}
		if !(strings.HasSuffix(cleaned, ".tar.gz") || strings.HasSuffix(cleaned, ".tgz")) {
			return "", errors.New("snapshot artifact path must end with .tar.gz or .tgz")
		}
	default:
		return "", errors.New("unsupported kind")
	}

	cleaned = normalizePath(cleaned)
	if cleaned == "" || strings.Contains(cleaned, "..") {
		return "", errors.New("invalid path")
	}
	return cleaned, nil
}

func normalizePath(raw string) string {
	candidate := strings.TrimSpace(raw)
	if candidate == "" {
		return ""
	}
	candidate = strings.ReplaceAll(candidate, "\\", "/")
	candidate = strings.TrimPrefix(candidate, "/")
	candidate = path.Clean(candidate)
	if candidate == "." || candidate == "/" || strings.HasPrefix(candidate, "../") || strings.Contains(candidate, "/../") {
		return ""
	}
	return candidate
}

func readBounded(reader io.Reader, limit int64) ([]byte, error) {
	if reader == nil {
		return nil, errors.New("reader is nil")
	}
	limited := io.LimitReader(reader, limit+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file exceeds max size %d bytes", limit)
	}
	return data, nil
}

func resolveOrCreateDraftVersion(
	ctx context.Context,
	app pbcore.App,
	instanceID string,
	source string,
	inheritFromActive bool,
) (*pbcore.Record, bool, error) {
	existing, err := findLatestVersionByStatus(ctx, app, instanceID, "draft")
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		return existing, false, nil
	}

	return createDraftVersion(ctx, app, instanceID, source, inheritFromActive)
}

// createDraftVersion unconditionally inserts a new draft, optionally seeding
// it with the active version's artifacts and envs. Callers must ensure no
// other draft exists for the instance (the schema has a unique partial index
// enforcing at most one draft per instance).
func createDraftVersion(
	ctx context.Context,
	app pbcore.App,
	instanceID string,
	source string,
	inheritFromActive bool,
) (*pbcore.Record, bool, error) {
	nextNo, err := nextVersionNo(ctx, app, instanceID)
	if err != nil {
		return nil, false, err
	}

	col, err := app.FindCollectionByNameOrId(instanceVersionsCollection)
	if err != nil {
		return nil, false, err
	}
	record := pbcore.NewRecord(col)
	record.Set("instance", instanceID)
	record.Set("version_no", nextNo)
	record.Set("status", "draft")
	record.Set("source", truncateSource(source))
	instanceRecord, err := app.FindRecordById("instances", instanceID)
	if err != nil {
		return nil, false, err
	}
	copyInstanceImageToVersion(instanceRecord, record)

	if err := app.SaveWithContext(ctx, record); err != nil {
		return nil, false, err
	}

	if inheritFromActive {
		active, err := findLatestVersionByStatus(ctx, app, instanceID, "active")
		if err != nil {
			return nil, false, err
		}
		if active != nil {
			for _, field := range []string{"image", "image_name", "image_version", "image_digest"} {
				record.Set(field, active.GetString(field))
			}
			if err := app.SaveWithContext(ctx, record); err != nil {
				return nil, false, err
			}
			if err := copyVersionArtifacts(ctx, app, active.Id, record.Id); err != nil {
				return nil, false, err
			}
			if err := copyVersionEnvs(ctx, app, active.Id, record.Id); err != nil {
				return nil, false, err
			}
		}
	}

	return record, true, nil
}

// copyVersionArtifacts duplicates every `version_artifacts` row from the source
// version to the target version. Artifacts themselves are content-addressed and
// shared, so only the link rows are duplicated.
func copyVersionArtifacts(ctx context.Context, app pbcore.App, fromVersionID, toVersionID string) error {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(versionArtifactsCollection).
		AndWhere(dbx.HashExp{"version_artifacts.version": fromVersionID}).
		OrderBy("version_artifacts.target_path ASC")
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	col, err := app.FindCollectionByNameOrId(versionArtifactsCollection)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		rec := pbcore.NewRecord(col)
		rec.Set("version", toVersionID)
		rec.Set("artifact", row.GetString("artifact"))
		rec.Set("target_path", row.GetString("target_path"))
		if err := app.SaveWithContext(ctx, rec); err != nil {
			return err
		}
	}
	return nil
}

// copyVersionEnvs duplicates every `version_envs` row from the source version
// to the target version (key, value, is_secret all preserved verbatim).
func copyVersionEnvs(ctx context.Context, app pbcore.App, fromVersionID, toVersionID string) error {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(versionEnvsCollection).
		AndWhere(dbx.HashExp{"version_envs.version": fromVersionID}).
		OrderBy("version_envs.env_key ASC")
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	col, err := app.FindCollectionByNameOrId(versionEnvsCollection)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		rec := pbcore.NewRecord(col)
		rec.Set("version", toVersionID)
		rec.Set("env_key", row.GetString("env_key"))
		rec.Set("env_value", row.GetString("env_value"))
		rec.Set("is_secret", row.GetBool("is_secret"))
		if err := app.SaveWithContext(ctx, rec); err != nil {
			return err
		}
	}
	return nil
}

func truncateSource(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "user_content"
	}
	if len(value) > 100 {
		return value[:100]
	}
	return value
}

func nextVersionNo(ctx context.Context, app pbcore.App, instanceID string) (int, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(instanceVersionsCollection).
		AndWhere(dbx.HashExp{"instance_versions.instance": instanceID}).
		OrderBy("instance_versions.version_no DESC").
		OrderBy("instance_versions.created DESC").
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return 0, err
	}
	if len(rows) == 0 || rows[0] == nil {
		return 1, nil
	}
	current := rows[0].GetInt("version_no")
	if current < 1 {
		current = 1
	}
	return current + 1, nil
}

func findLatestVersionByStatus(
	ctx context.Context,
	app pbcore.App,
	instanceID string,
	status string,
) (*pbcore.Record, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(instanceVersionsCollection).
		AndWhere(dbx.HashExp{"instance_versions.instance": instanceID}).
		AndWhere(dbx.HashExp{"instance_versions.status": status}).
		OrderBy("instance_versions.version_no DESC").
		OrderBy("instance_versions.created DESC").
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0] == nil {
		return nil, nil
	}
	return rows[0], nil
}

func createArtifactRecord(
	ctx context.Context,
	app pbcore.App,
	instanceID string,
	kind string,
	targetPath string,
	content []byte,
	sha string,
	size int64,
) (*pbcore.Record, error) {
	col, err := app.FindCollectionByNameOrId(artifactsCollection)
	if err != nil {
		return nil, err
	}
	upload, err := filesystem.NewFileFromBytes(content, path.Base(targetPath))
	if err != nil {
		return nil, err
	}
	record := pbcore.NewRecord(col)
	record.Set("instance", instanceID)
	record.Set("kind", kind)
	record.Set("path", targetPath)
	record.Set("file", upload)
	record.Set("sha256", sha)
	record.Set("size", size)
	record.Set("is_deleted", false)
	if err := app.SaveWithContext(ctx, record); err != nil {
		return nil, err
	}
	return record, nil
}

func findVersionArtifactByPath(ctx context.Context, app pbcore.App, versionID string, targetPath string) (*pbcore.Record, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(versionArtifactsCollection).
		AndWhere(dbx.HashExp{"version_artifacts.version": versionID}).
		AndWhere(dbx.HashExp{"version_artifacts.target_path": targetPath}).
		OrderBy("version_artifacts.created DESC").
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0] == nil {
		return nil, nil
	}
	return rows[0], nil
}

func upsertVersionArtifactPath(
	ctx context.Context,
	app pbcore.App,
	versionID string,
	artifactID string,
	targetPath string,
) (bool, error) {
	existing, err := findVersionArtifactByPath(ctx, app, versionID, targetPath)
	if err != nil {
		return false, err
	}
	if existing != nil {
		existing.Set("artifact", artifactID)
		if err := app.SaveWithContext(ctx, existing); err != nil {
			return false, err
		}
		return true, nil
	}

	col, err := app.FindCollectionByNameOrId(versionArtifactsCollection)
	if err != nil {
		return false, err
	}
	record := pbcore.NewRecord(col)
	record.Set("version", versionID)
	record.Set("artifact", artifactID)
	record.Set("target_path", targetPath)
	if err := app.SaveWithContext(ctx, record); err != nil {
		return false, err
	}
	return false, nil
}

func resolveViewVersions(ctx context.Context, app pbcore.App, instance *domain.Instance) (*pbcore.Record, *pbcore.Record, error) {
	draft, err := findLatestVersionByStatus(ctx, app, instance.ID, "draft")
	if err != nil {
		return nil, nil, err
	}

	var current *pbcore.Record
	if strings.TrimSpace(instance.CurrentVersionID) != "" {
		rec, err := app.FindRecordById(instanceVersionsCollection, instance.CurrentVersionID)
		if err == nil && rec != nil && rec.GetString("instance") == instance.ID {
			current = rec
		}
	}
	if current == nil {
		current, err = findLatestVersionByStatus(ctx, app, instance.ID, "active")
		if err != nil {
			return nil, nil, err
		}
	}
	return draft, current, nil
}

func buildVersionView(ctx context.Context, app pbcore.App, version *pbcore.Record) (versionView, error) {
	files, err := listVersionFiles(ctx, app, version.Id)
	if err != nil {
		return versionView{}, err
	}
	envs, err := listVersionEnvs(ctx, app, version.Id)
	if err != nil {
		return versionView{}, err
	}
	return versionView{
		ID:            version.Id,
		VersionNo:     version.GetInt("version_no"),
		Status:        strings.TrimSpace(version.GetString("status")),
		Image:         version.GetString("image"),
		ImageName:     version.GetString("image_name"),
		ImageVersion:  version.GetString("image_version"),
		ImageDigest:   version.GetString("image_digest"),
		RecoveryReady: version.GetBool("recovery_ready"),
		Files:         files,
		Envs:          maskEnvValues(envs),
	}, nil
}

func listVersionFiles(ctx context.Context, app pbcore.App, versionID string) ([]versionFileItem, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(versionArtifactsCollection).
		AndWhere(dbx.HashExp{"version_artifacts.version": versionID}).
		OrderBy("version_artifacts.target_path ASC").
		Limit(2000)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return nil, err
	}

	items := make([]versionFileItem, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		targetPath := strings.TrimSpace(row.GetString("target_path"))
		artifactID := strings.TrimSpace(row.GetString("artifact"))
		if artifactID == "" || targetPath == "" {
			continue
		}
		artifact, err := app.FindRecordById(artifactsCollection, artifactID)
		if err != nil || artifact == nil {
			continue
		}
		if artifact.GetBool("is_deleted") {
			continue
		}
		items = append(items, versionFileItem{
			ArtifactID: artifact.Id,
			Kind:       strings.TrimSpace(artifact.GetString("kind")),
			Path:       strings.TrimSpace(artifact.GetString("path")),
			TargetPath: targetPath,
			SHA256:     strings.ToLower(strings.TrimSpace(artifact.GetString("sha256"))),
			Size:       int64(artifact.GetInt("size")),
		})
	}
	return items, nil
}

func findVersionEnvByKey(ctx context.Context, app pbcore.App, versionID string, key string) (*pbcore.Record, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(versionEnvsCollection).
		AndWhere(dbx.HashExp{"version_envs.version": versionID}).
		AndWhere(dbx.HashExp{"version_envs.env_key": key}).
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0] == nil {
		return nil, nil
	}
	return rows[0], nil
}

func listVersionEnvs(ctx context.Context, app pbcore.App, versionID string) ([]versionEnvItem, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(versionEnvsCollection).
		AndWhere(dbx.HashExp{"version_envs.version": versionID}).
		OrderBy("version_envs.env_key ASC").
		Limit(2000)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return nil, err
	}
	items := make([]versionEnvItem, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		items = append(items, versionEnvItem{
			Key:      strings.TrimSpace(row.GetString("env_key")),
			Value:    row.GetString("env_value"),
			IsSecret: row.GetBool("is_secret"),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Key < items[j].Key
	})
	return items, nil
}

// findLatestDbGenerationByStatus returns the most recent db_generations row
// for the instance matching the given status, or nil if none.
func findLatestDbGenerationByStatus(
	ctx context.Context,
	app pbcore.App,
	instanceID string,
	status string,
) (*pbcore.Record, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(dbGenerationsCollection).
		AndWhere(dbx.HashExp{"db_generations.instance": instanceID}).
		AndWhere(dbx.HashExp{"db_generations.status": status}).
		OrderBy("db_generations.generation_no DESC").
		OrderBy("db_generations.created DESC").
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0] == nil {
		return nil, nil
	}
	return rows[0], nil
}

// nextDbGenerationNo returns the next monotonically-increasing generation_no
// for the instance (starting at 1).
func nextDbGenerationNo(ctx context.Context, app pbcore.App, instanceID string) (int, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(dbGenerationsCollection).
		AndWhere(dbx.HashExp{"db_generations.instance": instanceID}).
		OrderBy("db_generations.generation_no DESC").
		OrderBy("db_generations.created DESC").
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return 0, err
	}
	if len(rows) == 0 || rows[0] == nil {
		return 1, nil
	}
	current := rows[0].GetInt("generation_no")
	if current < 1 {
		current = 1
	}
	return current + 1, nil
}

// upsertDraftDbGeneration creates or updates the single draft db_generation
// for the instance, pointing source_artifact at the provided artifactID.
// Returns (record, created, error).
func upsertDraftDbGeneration(
	ctx context.Context,
	app pbcore.App,
	instanceID string,
	artifactID string,
) (*pbcore.Record, bool, error) {
	existing, err := findLatestDbGenerationByStatus(ctx, app, instanceID, "draft")
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		existing.Set("source", "upload")
		existing.Set("source_artifact", artifactID)
		if err := app.SaveWithContext(ctx, existing); err != nil {
			return nil, false, err
		}
		return existing, false, nil
	}

	nextNo, err := nextDbGenerationNo(ctx, app, instanceID)
	if err != nil {
		return nil, false, err
	}
	col, err := app.FindCollectionByNameOrId(dbGenerationsCollection)
	if err != nil {
		return nil, false, err
	}
	record := pbcore.NewRecord(col)
	record.Set("instance", instanceID)
	record.Set("generation_no", nextNo)
	record.Set("status", "draft")
	record.Set("source", "upload")
	record.Set("source_artifact", artifactID)
	if err := app.SaveWithContext(ctx, record); err != nil {
		return nil, false, err
	}
	return record, true, nil
}

// findLatestStorageSnapshotByStatus mirrors findLatestDbGenerationByStatus for
// the storage_snapshots collection.
func findLatestStorageSnapshotByStatus(
	ctx context.Context,
	app pbcore.App,
	instanceID string,
	status string,
) (*pbcore.Record, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(storageSnapshotsCollection).
		AndWhere(dbx.HashExp{"storage_snapshots.instance": instanceID}).
		AndWhere(dbx.HashExp{"storage_snapshots.status": status}).
		OrderBy("storage_snapshots.snapshot_no DESC").
		OrderBy("storage_snapshots.created DESC").
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0] == nil {
		return nil, nil
	}
	return rows[0], nil
}

// nextStorageSnapshotNo returns the next monotonically-increasing snapshot_no
// for the instance (starting at 1).
func nextStorageSnapshotNo(ctx context.Context, app pbcore.App, instanceID string) (int, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(storageSnapshotsCollection).
		AndWhere(dbx.HashExp{"storage_snapshots.instance": instanceID}).
		OrderBy("storage_snapshots.snapshot_no DESC").
		OrderBy("storage_snapshots.created DESC").
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return 0, err
	}
	if len(rows) == 0 || rows[0] == nil {
		return 1, nil
	}
	current := rows[0].GetInt("snapshot_no")
	if current < 1 {
		current = 1
	}
	return current + 1, nil
}

// upsertDraftStorageSnapshot creates or updates the single draft
// storage_snapshot for the instance, pointing source_artifact at artifactID.
// Returns (record, created, error). bucket/object_prefix are required by the
// schema but irrelevant for upload-sourced snapshots; we fill them with stable
// placeholders so the draft can be saved.
func upsertDraftStorageSnapshot(
	ctx context.Context,
	app pbcore.App,
	instanceID string,
	artifactID string,
) (*pbcore.Record, bool, error) {
	existing, err := findLatestStorageSnapshotByStatus(ctx, app, instanceID, "draft")
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		existing.Set("source", "upload")
		existing.Set("source_artifact", artifactID)
		if err := app.SaveWithContext(ctx, existing); err != nil {
			return nil, false, err
		}
		return existing, false, nil
	}

	nextNo, err := nextStorageSnapshotNo(ctx, app, instanceID)
	if err != nil {
		return nil, false, err
	}
	col, err := app.FindCollectionByNameOrId(storageSnapshotsCollection)
	if err != nil {
		return nil, false, err
	}
	record := pbcore.NewRecord(col)
	record.Set("instance", instanceID)
	record.Set("snapshot_no", nextNo)
	record.Set("status", "draft")
	record.Set("source", "upload")
	record.Set("source_artifact", artifactID)
	record.Set("bucket", "local")
	record.Set("object_prefix", "instances/"+instanceID)
	if err := app.SaveWithContext(ctx, record); err != nil {
		return nil, false, err
	}
	return record, true, nil
}

// promoteDraftDbGeneration flips an existing draft → active and supersedes the
// previous active row. Returns the promoted record (nil if no draft existed).
func promoteDraftDbGeneration(ctx context.Context, app pbcore.App, instanceID string) (*pbcore.Record, error) {
	draft, err := findLatestDbGenerationByStatus(ctx, app, instanceID, "draft")
	if err != nil {
		return nil, err
	}
	if draft == nil {
		return nil, nil
	}
	if active, err := findLatestDbGenerationByStatus(ctx, app, instanceID, "active"); err != nil {
		return nil, err
	} else if active != nil && active.Id != draft.Id {
		active.Set("status", "superseded")
		if err := app.SaveWithContext(ctx, active); err != nil {
			return nil, err
		}
	}
	draft.Set("status", "active")
	if err := app.SaveWithContext(ctx, draft); err != nil {
		return nil, err
	}
	return draft, nil
}

// promoteDraftStorageSnapshot mirrors promoteDraftDbGeneration for snapshots.
func promoteDraftStorageSnapshot(ctx context.Context, app pbcore.App, instanceID string) (*pbcore.Record, error) {
	draft, err := findLatestStorageSnapshotByStatus(ctx, app, instanceID, "draft")
	if err != nil {
		return nil, err
	}
	if draft == nil {
		return nil, nil
	}
	if active, err := findLatestStorageSnapshotByStatus(ctx, app, instanceID, "active"); err != nil {
		return nil, err
	} else if active != nil && active.Id != draft.Id {
		active.Set("status", "superseded")
		if err := app.SaveWithContext(ctx, active); err != nil {
			return nil, err
		}
	}
	draft.Set("status", "active")
	if err := app.SaveWithContext(ctx, draft); err != nil {
		return nil, err
	}
	return draft, nil
}

func maskEnvValues(items []versionEnvItem) []versionEnvItem {
	if len(items) == 0 {
		return []versionEnvItem{}
	}
	out := make([]versionEnvItem, 0, len(items))
	for _, item := range items {
		next := item
		if next.IsSecret && strings.TrimSpace(next.Value) != "" {
			next.Value = "********"
		}
		out = append(out, next)
	}
	return out
}
