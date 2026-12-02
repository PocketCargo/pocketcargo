package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	DefaultAdminURL          = "http://admin:8090"
	DefaultHeartbeatInterval = 30 * time.Second
	DefaultInstanceConfigDir = "/etc/pocketcargo/backup-agent/instances"
)

type GlobalConfig struct {
	RuntimeRevision      string            `json:"runtime_revision,omitempty"`
	LitestreamMode       string            `json:"litestream_mode,omitempty"`
	AdminURL             string            `json:"admin_url"`
	WorkerID             string            `json:"worker_id"`
	HMACSecret           string            `json:"hmac_secret"`
	HeartbeatIntervalRaw string            `json:"heartbeat_interval"`
	InstanceConfigDir    string            `json:"instance_config_dir"`
	StateDir             string            `json:"state_dir"`
	Storage              StorageConfig     `json:"storage"`
	Meta                 map[string]string `json:"meta"`
}

type RuntimeConfig struct {
	RuntimeRevision   string
	LitestreamMode    string
	AdminURL          string
	WorkerID          string
	HMACSecret        string
	HeartbeatInterval time.Duration
	InstanceConfigDir string
	StateDir          string
	Storage           StorageConfig
	Meta              map[string]string
}

type InstanceConfig struct {
	Paused                  bool              `json:"paused,omitempty"`
	InstanceID              string            `json:"instance_id"`
	BackupMode              string            `json:"backup_mode"`
	DBGenerationID          string            `json:"db_generation_id"`
	DBGenerationNo          int               `json:"db_generation_no"`
	RuntimeUser             string            `json:"runtime_user"`
	DBPath                  string            `json:"db_path"`
	FullBackupCron          string            `json:"full_backup_cron"`
	DailyFullRetentionCount int               `json:"daily_full_retention_count"`
	DiskLimitMB             int               `json:"disk_limit_mb"`
	RuntimePaths            RuntimePaths      `json:"runtime_paths"`
	Storage                 StorageConfig     `json:"storage"`
	Litestream              LitestreamConfig  `json:"litestream"`
	Extra                   map[string]string `json:"extra"`
	ConfigSourcePath        string            `json:"-"`
}

type RuntimePaths struct {
	HooksDir      string `json:"hooks_dir"`
	MigrationsDir string `json:"migrations_dir"`
	DataDir       string `json:"data_dir"`
	StorageDir    string `json:"storage_dir"`
}

type StorageConfig struct {
	Provider       string `json:"provider"`
	Bucket         string `json:"bucket"`
	ObjectPrefix   string `json:"object_prefix"`
	Endpoint       string `json:"endpoint"`
	Region         string `json:"region"`
	AccessKey      string `json:"access_key"`
	SecretKey      string `json:"secret_key"`
	ForcePathStyle bool   `json:"force_path_style"`
}

type LitestreamConfig struct {
	Enabled                  bool   `json:"enabled"`
	SyncInterval             string `json:"sync_interval"`
	L0Retention              string `json:"l0_retention"`
	L0RetentionCheckInterval string `json:"l0_retention_check_interval"`
	Level1Interval           string `json:"level_1_interval"`
	Level2Interval           string `json:"level_2_interval"`
	Level3Interval           string `json:"level_3_interval"`
	SnapshotInterval         string `json:"snapshot_interval"`
	SnapshotRetention        string `json:"snapshot_retention"`
}

func LoadGlobalConfig(path string) (RuntimeConfig, error) {
	var raw GlobalConfig
	if err := loadJSONFile(path, &raw); err != nil {
		return RuntimeConfig{}, err
	}

	cfg := RuntimeConfig{
		RuntimeRevision:   raw.RuntimeRevision,
		LitestreamMode:    strings.TrimSpace(raw.LitestreamMode),
		AdminURL:          strings.TrimRight(strings.TrimSpace(raw.AdminURL), "/"),
		WorkerID:          strings.TrimSpace(raw.WorkerID),
		HMACSecret:        strings.TrimSpace(raw.HMACSecret),
		HeartbeatInterval: DefaultHeartbeatInterval,
		InstanceConfigDir: strings.TrimSpace(raw.InstanceConfigDir),
		StateDir:          strings.TrimSpace(raw.StateDir),
		Storage:           normalizeStorageConfig(raw.Storage),
		Meta:              raw.Meta,
	}

	if cfg.AdminURL == "" {
		cfg.AdminURL = DefaultAdminURL
	}
	if cfg.LitestreamMode == "" {
		cfg.LitestreamMode = "systemd"
	}
	if cfg.LitestreamMode != "systemd" && cfg.LitestreamMode != "process" {
		return RuntimeConfig{}, errors.New("litestream_mode must be systemd or process")
	}
	if cfg.InstanceConfigDir == "" {
		cfg.InstanceConfigDir = DefaultInstanceConfigDir
	}
	if cfg.StateDir == "" {
		cfg.StateDir = "/var/lib/pocketcargo/backup-agent"
	}
	if cfg.WorkerID == "" {
		return RuntimeConfig{}, errors.New("worker_id is required")
	}
	if cfg.HMACSecret == "" {
		return RuntimeConfig{}, errors.New("hmac_secret is required")
	}
	if raw.HeartbeatIntervalRaw != "" {
		d, err := time.ParseDuration(strings.TrimSpace(raw.HeartbeatIntervalRaw))
		if err != nil {
			return RuntimeConfig{}, fmt.Errorf("invalid heartbeat_interval: %w", err)
		}
		if d <= 0 {
			return RuntimeConfig{}, errors.New("heartbeat_interval must be > 0")
		}
		cfg.HeartbeatInterval = d
	}
	if cfg.Meta == nil {
		cfg.Meta = map[string]string{}
	}

	return cfg, nil
}

func normalizeStorageConfig(storage StorageConfig) StorageConfig {
	storage.Provider = strings.TrimSpace(storage.Provider)
	storage.Bucket = strings.TrimSpace(storage.Bucket)
	storage.ObjectPrefix = strings.TrimSpace(storage.ObjectPrefix)
	storage.Endpoint = strings.TrimSpace(storage.Endpoint)
	storage.Region = strings.TrimSpace(storage.Region)
	storage.AccessKey = strings.TrimSpace(storage.AccessKey)
	storage.SecretKey = strings.TrimSpace(storage.SecretKey)
	return storage
}

func LoadInstanceConfigs(dir string) ([]InstanceConfig, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []InstanceConfig{}, nil
		}
		return nil, err
	}

	var paths []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		paths = append(paths, filepath.Join(dir, name))
	}
	sort.Strings(paths)

	out := make([]InstanceConfig, 0, len(paths))
	for _, path := range paths {
		var cfg InstanceConfig
		if err := loadJSONFile(path, &cfg); err != nil {
			return nil, fmt.Errorf("load instance config %s: %w", path, err)
		}
		cfg.InstanceID = strings.TrimSpace(cfg.InstanceID)
		cfg.BackupMode = strings.TrimSpace(cfg.BackupMode)
		cfg.BackupMode = strings.ToLower(cfg.BackupMode)
		cfg.DBGenerationID = strings.TrimSpace(cfg.DBGenerationID)
		cfg.DBPath = strings.TrimSpace(cfg.DBPath)
		cfg.Storage = normalizeStorageConfig(cfg.Storage)
		if cfg.DailyFullRetentionCount <= 0 {
			cfg.DailyFullRetentionCount = 7
		}
		if cfg.DiskLimitMB < 0 {
			cfg.DiskLimitMB = 0
		}
		cfg.ConfigSourcePath = path
		if cfg.InstanceID == "" {
			return nil, fmt.Errorf("instance config %s: instance_id is required", path)
		}
		if cfg.InstanceID == "." || cfg.InstanceID == ".." || strings.ContainsAny(cfg.InstanceID, "/\\\x00\r\n") {
			return nil, fmt.Errorf("instance config %s: invalid instance_id", path)
		}
		if cfg.BackupMode == "" {
			return nil, fmt.Errorf("instance config %s: backup_mode is required", path)
		}
		switch cfg.BackupMode {
		case "daily_full", "streaming":
		default:
			return nil, fmt.Errorf("instance config %s: backup_mode must be daily_full or streaming", path)
		}
		if cfg.BackupMode == "streaming" && !cfg.Litestream.Enabled {
			return nil, fmt.Errorf("instance config %s: litestream.enabled must be true when backup_mode=streaming", path)
		}
		if cfg.DBPath == "" {
			return nil, fmt.Errorf("instance config %s: db_path is required", path)
		}
		out = append(out, cfg)
	}

	return out, nil
}

func loadJSONFile(path string, target any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("parse json: %w", err)
	}
	return nil
}
