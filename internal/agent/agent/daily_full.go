package agent

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	awsv2 "github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/pocketcargo/pocketcargo/internal/agent/admin"
	"github.com/pocketcargo/pocketcargo/internal/agent/config"
)

func (a *Agent) runDailyFullLoop(ctx context.Context, instance config.InstanceConfig) {

	interval := dailyFullInterval(instance)
	runtimeCfg, _, _ := a.snapshot()
	schedule := filepath.Join(runtimeCfg.StateDir, "daily-full", instance.InstanceID, "next.json")
	next, err := loadDailyDeadline(schedule, time.Now().Add(interval))
	if err != nil {
		a.logger.Printf("daily backup schedule unavailable instance=%s", instance.InstanceID)
		return
	}
	for {
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		err = a.performDailyFullBackup(ctx, instance)
		if ctx.Err() != nil {
			return
		}
		delay := interval
		if err != nil {
			a.logger.Printf("daily_full backup failed instance=%s error=%v", instance.InstanceID, err)
			if delay > 5*time.Minute {
				delay = 5 * time.Minute
			}
		}
		next = time.Now().Add(delay)
		if err = saveDailyDeadline(schedule, next); err != nil {
			a.logger.Printf("daily backup schedule save failed instance=%s", instance.InstanceID)
		}
	}
}

func loadDailyDeadline(file string, initial time.Time) (time.Time, error) {
	raw, err := os.ReadFile(file)
	if err == nil {
		var next time.Time
		if json.Unmarshal(raw, &next) != nil || next.IsZero() {
			return time.Time{}, errors.New("invalid daily backup deadline")
		}
		return next, nil
	}
	if !os.IsNotExist(err) {
		return time.Time{}, err
	}
	return initial, saveDailyDeadline(file, initial)
}
func saveDailyDeadline(file string, next time.Time) error {
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	raw, _ := json.Marshal(next)
	return writePrivateConfig(file, raw)
}

func dailyFullInterval(instance config.InstanceConfig) time.Duration {
	raw := strings.TrimSpace(instance.FullBackupCron)
	if raw == "" || raw == "@daily" {
		return 24 * time.Hour
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	return 24 * time.Hour
}

func (a *Agent) performDailyFullBackup(ctx context.Context, instance config.InstanceConfig) error {
	return a.performFullBackup(ctx, instance, config.BackupRequest{})
}

func (a *Agent) performFullBackup(ctx context.Context, instance config.InstanceConfig, request config.BackupRequest) error {
	var err error
	request, err = request.Normalize()
	if err != nil {
		return err
	}

	runtimeCfg, _, client := a.snapshot()
	if client == nil {
		return fmt.Errorf("admin client is not ready")
	}
	storage := resolveEffectiveStorage(runtimeCfg, instance)
	if strings.TrimSpace(instance.DBPath) == "" {
		return fmt.Errorf("db_path is required")
	}
	if strings.TrimSpace(storage.Bucket) == "" {
		return fmt.Errorf("storage bucket is required")
	}

	backupDir := filepath.Join(runtimeCfg.StateDir, "daily-full", instance.InstanceID)
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return fmt.Errorf("create backup dir: %w", err)
	}

	ts := time.Now().UTC().Format("20060102T150405.000000000Z")
	rawDBPath := filepath.Join(backupDir, ts+".data.db")
	gzipPath := rawDBPath + ".gz"
	objectKey := buildDailyFullObjectKey(storage.ObjectPrefix, ts+".data.db.gz")
	if request.BackupID != "" {
		objectKey = strings.Trim(storage.ObjectPrefix, "/") + "/backups/" + request.Type + "/" + request.BackupID + "/" + ts + ".data.db.gz"
		objectKey = strings.TrimPrefix(objectKey, "/")
	}
	s3Path := "s3://" + storage.Bucket + "/" + objectKey
	defer os.Remove(rawDBPath)
	defer os.Remove(gzipPath)

	runErr := a.backupAndUpload(ctx, storage, instance, rawDBPath, gzipPath, objectKey)
	if runErr != nil {
		_ = client.ReportBackup(ctx, instance.InstanceID, admin.BackupReportRequest{
			Type:            request.Type,
			BackupID:        request.BackupID,
			TaskID:          request.TaskID,
			Status:          "failed",
			DBGeneration:    instance.DBGenerationID,
			StorageProvider: storage.Provider,
			Bucket:          storage.Bucket,
			ObjectPrefix:    storage.ObjectPrefix,
			S3Path:          s3Path,
			Meta: map[string]any{
				"error":            runErr.Error(),
				"endpoint":         storage.Endpoint,
				"region":           storage.Region,
				"force_path_style": storage.ForcePathStyle,
			},
		})
		return runErr
	}

	info, err := os.Stat(gzipPath)
	if err != nil {
		return fmt.Errorf("stat backup file: %w", err)
	}
	if err := client.ReportBackup(ctx, instance.InstanceID, admin.BackupReportRequest{
		Type:            request.Type,
		BackupID:        request.BackupID,
		TaskID:          request.TaskID,
		Status:          "completed",
		DBGeneration:    instance.DBGenerationID,
		StorageProvider: storage.Provider,
		Bucket:          storage.Bucket,
		ObjectPrefix:    storage.ObjectPrefix,
		S3Path:          s3Path,
		FileSize:        info.Size(),
		Meta: map[string]any{
			"filename":         filepath.Base(gzipPath),
			"endpoint":         storage.Endpoint,
			"region":           storage.Region,
			"force_path_style": storage.ForcePathStyle,
		},
	}); err != nil {
		return fmt.Errorf("report backup: %w", err)
	}

	a.logger.Printf(
		"daily_full backup completed instance=%s object=%s size=%d",
		instance.InstanceID,
		s3Path,
		info.Size(),
	)
	if request.BackupID == "" {
		if err := a.pruneDailyFullRetention(ctx, runtimeCfg, instance); err != nil {
			return fmt.Errorf("prune daily_full retention: %w", err)
		}
	}
	return nil
}

func (a *Agent) backupAndUpload(ctx context.Context, storage config.StorageConfig, instance config.InstanceConfig, rawDBPath, gzipPath, objectKey string) error {
	if err := runSQLiteBackup(ctx, instance.DBPath, rawDBPath); err != nil {
		return err
	}
	if err := gzipFile(rawDBPath, gzipPath); err != nil {
		return err
	}
	if err := uploadFileToS3(ctx, storage, gzipPath, objectKey); err != nil {
		return err
	}
	return nil
}

func runSQLiteBackup(ctx context.Context, sourceDBPath, backupDBPath string) error {
	info, err := os.Stat(sourceDBPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("backup source database is not ready")
	}
	escaped := strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(backupDBPath)
	cmd := exec.CommandContext(ctx, "sqlite3", sourceDBPath, ".timeout 10000", ".backup \""+escaped+"\"")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("sqlite3 backup failed: %w (%s)", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func gzipFile(sourcePath, targetPath string) error {
	src, err := os.Open(sourcePath)
	if err != nil {
		return fmt.Errorf("open source db: %w", err)
	}
	defer src.Close()

	dst, err := os.Create(targetPath)
	if err != nil {
		return fmt.Errorf("create gzip file: %w", err)
	}
	defer dst.Close()

	zw := gzip.NewWriter(dst)
	if _, err := io.Copy(zw, src); err != nil {
		_ = zw.Close()
		return fmt.Errorf("gzip copy: %w", err)
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("close gzip writer: %w", err)
	}
	return nil
}

func buildS3Client(ctx context.Context, storage config.StorageConfig) (*s3.Client, error) {
	region := storage.Region
	if region == "" {
		region = "auto"
	}
	options := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithRegion(region),
	}
	if strings.TrimSpace(storage.AccessKey) != "" || strings.TrimSpace(storage.SecretKey) != "" {
		options = append(options, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(storage.AccessKey, storage.SecretKey, ""),
		))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("load aws config: %w", err)
	}

	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		if strings.TrimSpace(storage.Endpoint) != "" {
			o.BaseEndpoint = awsv2.String(strings.TrimSpace(storage.Endpoint))
		}
		o.UsePathStyle = storage.ForcePathStyle
	})
	return client, nil
}

func uploadFileToS3(ctx context.Context, storage config.StorageConfig, filePath, objectKey string) error {
	client, err := buildS3Client(ctx, storage)
	if err != nil {
		return err
	}

	f, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("open backup file: %w", err)
	}
	defer f.Close()

	_, err = client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      awsv2.String(storage.Bucket),
		Key:         awsv2.String(objectKey),
		Body:        f,
		ContentType: awsv2.String("application/gzip"),
	})
	if err != nil {
		return fmt.Errorf("put object: %w", err)
	}
	return nil
}

func deleteObjectFromS3(ctx context.Context, storage config.StorageConfig, s3Path string) error {
	path := strings.TrimSpace(s3Path)
	if path == "" {
		return nil
	}
	if !strings.HasPrefix(path, "s3://") {
		return fmt.Errorf("invalid s3_path: %s", path)
	}
	raw := strings.TrimPrefix(path, "s3://")
	parts := strings.SplitN(raw, "/", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return fmt.Errorf("invalid s3_path: %s", path)
	}
	client, err := buildS3Client(ctx, storage)
	if err != nil {
		return err
	}
	_, err = client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: awsv2.String(parts[0]),
		Key:    awsv2.String(parts[1]),
	})
	if err != nil {
		return fmt.Errorf("delete object: %w", err)
	}
	return nil
}

func (a *Agent) pruneDailyFullRetention(ctx context.Context, runtimeCfg config.RuntimeConfig, instance config.InstanceConfig) error {
	_, _, client := a.snapshot()
	if client == nil {
		return fmt.Errorf("admin client is not ready")
	}
	storage := resolveEffectiveStorage(runtimeCfg, instance)
	retainCount := instance.DailyFullRetentionCount
	if retainCount <= 0 {
		retainCount = 7
	}
	resp, err := client.ListBackups(ctx, instance.InstanceID, map[string]string{
		"type":   "daily_full",
		"status": "completed",
		"limit":  "200",
	})
	if err != nil {
		return err
	}
	if len(resp.Items) <= retainCount {
		return nil
	}
	now := time.Now().UTC()
	for index, item := range resp.Items {
		if index < retainCount {
			continue
		}
		if retainUntilActive(item.RetainUntil, now) {
			continue
		}
		if err := deleteObjectFromS3(ctx, storage, item.S3Path); err != nil {
			var noSuchKey *types.NoSuchKey
			if !strings.Contains(strings.ToLower(err.Error()), "not found") && !strings.Contains(strings.ToLower(err.Error()), "nosuchkey") && !strings.Contains(strings.ToLower(err.Error()), "404") && !errors.As(err, &noSuchKey) {
				return fmt.Errorf("delete retained backup object %s: %w", item.S3Path, err)
			}
		}
		if err := client.DeleteBackup(ctx, instance.InstanceID, item.ID); err != nil {
			return fmt.Errorf("delete retained backup record %s: %w", item.ID, err)
		}
		a.logger.Printf("daily_full retention pruned instance=%s backup_id=%s s3_path=%s", instance.InstanceID, item.ID, item.S3Path)
	}
	return nil
}

func retainUntilActive(raw string, now time.Time) bool {
	value := strings.TrimSpace(raw)
	if value == "" {
		return false
	}
	ts, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return false
	}
	return ts.After(now)
}

func buildDailyFullObjectKey(prefix, filename string) string {
	cleanPrefix := strings.TrimSpace(prefix)
	cleanPrefix = strings.TrimPrefix(cleanPrefix, "/")
	cleanPrefix = strings.TrimSuffix(cleanPrefix, "/")
	if cleanPrefix == "" {
		return "daily-full/" + filename
	}
	return cleanPrefix + "/daily-full/" + filename
}
