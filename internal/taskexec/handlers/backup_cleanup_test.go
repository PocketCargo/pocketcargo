package handlers

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func TestBackupS3PrefixFromRecordLocatesAttempts(t *testing.T) {
	storage := config.BackupStorageConfig{Bucket: "bucket", ObjectPrefix: "env"}
	prefix := "s3://bucket/env/instances/i1/g1/backups/manual/b1/"

	t.Run("recorded prefix", func(t *testing.T) {
		backup := &domain.Backup{ID: "b1", TaskID: "t1", Type: domain.BackupTypeManual, Meta: map[string]any{"backup_s3_prefix": prefix}}
		if got := backupS3PrefixFromRecord(backup, storage); got != prefix {
			t.Fatalf("got %q, want %q", got, prefix)
		}
	})

	t.Run("legacy storage path", func(t *testing.T) {
		backup := &domain.Backup{ID: "b1", Type: domain.BackupTypeManual, StoragePath: prefix + "attempt.db.gz"}
		if got := backupS3PrefixFromRecord(backup, storage); got != prefix {
			t.Fatalf("got %q, want %q", got, prefix)
		}
	})

	t.Run("failed attempt without recorded path", func(t *testing.T) {
		backup := &domain.Backup{ID: "b1", TaskID: "t1", InstanceID: "i1", DBGeneration: "g1", Type: domain.BackupTypeManual}
		if got := backupS3PrefixFromRecord(backup, storage); got != prefix {
			t.Fatalf("got %q, want %q", got, prefix)
		}
	})

	t.Run("cron backup is not treated as a requested backup", func(t *testing.T) {
		backup := &domain.Backup{ID: "b2", InstanceID: "i1", DBGeneration: "g1", Type: domain.BackupTypeDailyFull, StoragePath: "s3://bucket/env/instances/i1/g1/daily-full/attempt.db.gz"}
		if got := backupS3PrefixFromRecord(backup, storage); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})

	t.Run("unrelated prefix is rejected", func(t *testing.T) {
		backup := &domain.Backup{ID: "b1", StoragePath: "s3://bucket/env/other/b1/attempt.db.gz"}
		if got := backupS3PrefixFromRecord(backup, storage); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})
}

func TestCleanupBackupRemovesUnconfirmedAttempts(t *testing.T) {
	var mu sync.Mutex
	objects := map[string]bool{
		"env/instances/i1/g1/backups/manual/b1/attempt-1.db.gz": true,
		"env/instances/i1/g1/backups/manual/b1/attempt-2.db.gz": true,
		"env/instances/i1/g1/backups/manual/b2/keep.db.gz":      true,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
			prefix := r.URL.Query().Get("prefix")
			var contents strings.Builder
			count := 0
			for key := range objects {
				if strings.HasPrefix(key, prefix) {
					count++
					fmt.Fprintf(&contents, "<Contents><Key>%s</Key><Size>1</Size></Contents>", key)
				}
			}
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprintf(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>bucket</Name><Prefix>%s</Prefix><KeyCount>%d</KeyCount><MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated>%s</ListBucketResult>`, prefix, count, contents.String())
		case r.Method == http.MethodPost && r.URL.Query().Has("delete"):
			var request struct {
				Objects []struct {
					Key string `xml:"Key"`
				} `xml:"Object"`
			}
			if err := xml.NewDecoder(r.Body).Decode(&request); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			for _, object := range request.Objects {
				delete(objects, object.Key)
			}
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprint(w, `<DeleteResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></DeleteResult>`)
		case r.Method == http.MethodDelete:
			key := strings.TrimPrefix(r.URL.Path, "/bucket/")
			delete(objects, key)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	t.Setenv("POCKETCARGO_BACKUP_STORAGE_BUCKET", "bucket")
	t.Setenv("POCKETCARGO_BACKUP_STORAGE_ENDPOINT", server.URL)
	t.Setenv("POCKETCARGO_BACKUP_STORAGE_REGION", "us-east-1")
	t.Setenv("POCKETCARGO_BACKUP_STORAGE_ACCESS_KEY", "test-access")
	t.Setenv("POCKETCARGO_BACKUP_STORAGE_SECRET_KEY", "test-secret")
	t.Setenv("POCKETCARGO_BACKUP_STORAGE_FORCE_PATH_STYLE", "true")

	prefix := "s3://bucket/env/instances/i1/g1/backups/manual/b1/"
	backup := &domain.Backup{
		ID:           "b1",
		InstanceID:   "i1",
		TaskID:       "t1",
		Type:         domain.BackupTypeManual,
		Status:       domain.BackupStatusCompleted,
		DBGeneration: "g1",
		StoragePath:  prefix + "attempt-2.db.gz",
		Meta:         map[string]any{"backup_s3_prefix": prefix},
	}
	if err := cleanupBackup(context.Background(), nil, backup); err != nil {
		t.Fatalf("cleanup backup: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if objects["env/instances/i1/g1/backups/manual/b1/attempt-1.db.gz"] || objects["env/instances/i1/g1/backups/manual/b1/attempt-2.db.gz"] {
		t.Fatalf("cleanup left an upload attempt behind")
	}
	if !objects["env/instances/i1/g1/backups/manual/b2/keep.db.gz"] {
		t.Fatalf("cleanup removed another backup")
	}
}
