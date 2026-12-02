package admin

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/hkdf"
)

type Client struct {
	baseURL    string
	workerID   string
	hmacSecret string
	httpClient *http.Client
}

type HeartbeatRequest struct {
	Version string         `json:"version"`
	Meta    map[string]any `json:"meta"`
}

type RuntimeSyncStatusRequest struct {
	Status            string         `json:"status"`
	LastRuntimeSyncAt string         `json:"last_runtime_sync_at,omitempty"`
	Details           map[string]any `json:"details,omitempty"`
}

type HostDiskStatusRequest struct {
	Status         string         `json:"status"`
	CheckedAt      string         `json:"checked_at,omitempty"`
	UsedBytes      int64          `json:"used_bytes,omitempty"`
	TotalBytes     int64          `json:"total_bytes,omitempty"`
	AvailableBytes int64          `json:"available_bytes,omitempty"`
	Details        map[string]any `json:"details,omitempty"`
}

type InstanceDiskStatusRequest struct {
	Status     string         `json:"status"`
	CheckedAt  string         `json:"checked_at,omitempty"`
	UsedBytes  int64          `json:"used_bytes,omitempty"`
	LimitBytes int64          `json:"limit_bytes,omitempty"`
	Details    map[string]any `json:"details,omitempty"`
}

type BackupReportRequest struct {
	BackupID             string         `json:"backup_id,omitempty"`
	TaskID               string         `json:"task_id,omitempty"`
	Type                 string         `json:"type"`
	Status               string         `json:"status"`
	DBGeneration         string         `json:"db_generation,omitempty"`
	StorageProvider      string         `json:"storage_provider,omitempty"`
	Bucket               string         `json:"bucket,omitempty"`
	ObjectPrefix         string         `json:"object_prefix,omitempty"`
	S3Path               string         `json:"s3_path"`
	FileSize             int64          `json:"file_size,omitempty"`
	LitestreamGeneration string         `json:"litestream_generation,omitempty"`
	RestoreTimestamp     string         `json:"restore_timestamp,omitempty"`
	Meta                 map[string]any `json:"meta,omitempty"`
}

type BackupPatchRequest struct {
	MetaMerge map[string]any `json:"meta_merge,omitempty"`
}

type BackupListResponse struct {
	Items []BackupListItem `json:"items"`
}

type BackupListItem struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	Status       string `json:"status"`
	S3Path       string `json:"s3_path"`
	Bucket       string `json:"bucket"`
	ObjectPrefix string `json:"object_prefix"`
	Created      string `json:"created"`
	RetainUntil  string `json:"retain_until"`
}

type MigrationImportRequest struct {
	Path            string `json:"path"`
	Content         string `json:"content"`
	Size            int64  `json:"size"`
	SHA256          string `json:"sha256"`
	Source          string `json:"source,omitempty"`
	TargetVersionID string `json:"target_version_id,omitempty"`
}

type MigrationManifestResponse struct {
	Items []MigrationManifestItem `json:"items"`
}

type MigrationManifestItem struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type StorageSnapshotCreateRequest struct {
	BackupID        string         `json:"backup_id,omitempty"`
	Status          string         `json:"status"`
	Source          string         `json:"source"`
	StorageProvider string         `json:"storage_provider,omitempty"`
	Bucket          string         `json:"bucket"`
	ObjectPrefix    string         `json:"object_prefix"`
	WatermarkTS     string         `json:"watermark_ts,omitempty"`
	SourceSnapshot  string         `json:"source_snapshot,omitempty"`
	Notes           string         `json:"notes,omitempty"`
	Meta            map[string]any `json:"meta,omitempty"`
}

func New(baseURL, workerID, hmacSecret string) *Client {
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		workerID:   workerID,
		hmacSecret: hmacSecret,
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *Client) Heartbeat(ctx context.Context, payload HeartbeatRequest) error {
	return c.postJSON(ctx, "/api/pocketcargo/backup-agent/heartbeat", payload, nil)
}

func (c *Client) UpdateRuntimeSyncStatus(ctx context.Context, instanceID string, payload RuntimeSyncStatusRequest) error {
	return c.postJSON(ctx, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/runtime-sync-status", payload, nil)
}

func (c *Client) UpdateHostDiskStatus(ctx context.Context, hostID string, payload HostDiskStatusRequest) error {
	return c.postJSON(ctx, "/api/pocketcargo/backup-agent/hosts/"+hostID+"/disk-status", payload, nil)
}

func (c *Client) UpdateInstanceDiskStatus(ctx context.Context, instanceID string, payload InstanceDiskStatusRequest) error {
	return c.postJSON(ctx, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/disk-status", payload, nil)
}

func (c *Client) ReportBackup(ctx context.Context, instanceID string, payload BackupReportRequest) error {
	return c.postJSON(ctx, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/backups", payload, nil)
}

func (c *Client) ListBackups(ctx context.Context, instanceID string, query map[string]string) (BackupListResponse, error) {
	var out BackupListResponse
	err := c.getJSON(ctx, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/backups", query, &out)
	return out, err
}

func (c *Client) DeleteBackup(ctx context.Context, instanceID string, backupID string) error {
	return c.delete(ctx, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/backups/"+backupID, nil)
}

func (c *Client) PatchBackup(ctx context.Context, instanceID string, backupID string, payload BackupPatchRequest) error {
	return c.patchJSON(ctx, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/backups/"+backupID, payload, nil)
}

func (c *Client) CreateStorageSnapshot(ctx context.Context, instanceID string, payload StorageSnapshotCreateRequest) error {
	return c.postJSON(ctx, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/storage-snapshots", payload, nil)
}

func (c *Client) ImportMigration(ctx context.Context, instanceID string, payload MigrationImportRequest) error {
	return c.postJSON(ctx, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/migrations/import", payload, nil)
}

func (c *Client) GetMigrationManifest(ctx context.Context, instanceID string) (MigrationManifestResponse, error) {
	var out MigrationManifestResponse
	err := c.getJSON(ctx, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/migrations/manifest", nil, &out)
	return out, err
}

func (c *Client) postJSON(ctx context.Context, path string, payload any, query map[string]string) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal body: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+c.buildPathWithQuery(path, query), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("new request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	pathWithQuery := c.buildPathWithQuery(path, query)
	headers, err := c.buildHMACHeaders(http.MethodPost, pathWithQuery, body)
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("unexpected status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

func (c *Client) getJSON(ctx context.Context, path string, query map[string]string, out any) error {
	pathWithQuery := c.buildPathWithQuery(path, query)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+pathWithQuery, nil)
	if err != nil {
		return fmt.Errorf("new request: %w", err)
	}
	headers, err := c.buildHMACHeaders(http.MethodGet, pathWithQuery, nil)
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("send request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("unexpected status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func (c *Client) patchJSON(ctx context.Context, path string, payload any, query map[string]string) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal body: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, c.baseURL+c.buildPathWithQuery(path, query), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("new request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	pathWithQuery := c.buildPathWithQuery(path, query)
	headers, err := c.buildHMACHeaders(http.MethodPatch, pathWithQuery, body)
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("unexpected status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

func (c *Client) delete(ctx context.Context, path string, query map[string]string) error {
	pathWithQuery := c.buildPathWithQuery(path, query)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.baseURL+pathWithQuery, nil)
	if err != nil {
		return fmt.Errorf("new request: %w", err)
	}
	headers, err := c.buildHMACHeaders(http.MethodDelete, pathWithQuery, nil)
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("send request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("unexpected status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

func (c *Client) buildHMACHeaders(method, pathWithQuery string, body []byte) (map[string]string, error) {
	nonce, err := randomNonce(16)
	if err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	bodyHash := ""
	if len(body) > 0 {
		sum := sha256.Sum256(body)
		bodyHash = hex.EncodeToString(sum[:])
	}

	canonical := strings.Join([]string{
		method,
		pathWithQuery,
		timestamp,
		nonce,
		c.workerID,
		bodyHash,
	}, "\n")

	info := []byte("pocketcargo-worker:" + c.workerID)
	r := hkdf.New(func() hash.Hash { return sha256.New() }, []byte(c.hmacSecret), nil, info)
	derivedKey := make([]byte, 32)
	if _, err = io.ReadFull(r, derivedKey); err != nil {
		return nil, fmt.Errorf("derive worker key: %w", err)
	}

	mac := hmac.New(sha256.New, derivedKey)
	mac.Write([]byte(canonical))
	signature := hex.EncodeToString(mac.Sum(nil))

	return map[string]string{
		"X-PC-Worker-Id": c.workerID,
		"X-PC-Timestamp": timestamp,
		"X-PC-Nonce":     nonce,
		"X-PC-Signature": signature,
	}, nil
}

func (c *Client) buildPathWithQuery(path string, query map[string]string) string {
	if len(query) == 0 {
		return path
	}
	keys := make([]string, 0, len(query))
	for key := range query {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+query[key])
	}
	return path + "?" + strings.Join(parts, "&")
}

func randomNonce(hexChars int) (string, error) {
	if hexChars <= 0 {
		return "", fmt.Errorf("hexChars must be > 0")
	}
	buf := make([]byte, (hexChars+1)/2)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := hex.EncodeToString(buf)
	if len(out) > hexChars {
		out = out[:hexChars]
	}
	return out, nil
}
