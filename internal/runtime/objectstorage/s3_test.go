package objectstorage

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
)

func TestDeleteByS3PrefixRemovesEveryAttempt(t *testing.T) {
	var mu sync.Mutex
	objects := map[string]bool{
		"env/backups/manual/b1/attempt-1.db.gz":       true,
		"env/backups/manual/b1/attempt-2.db.gz":       true,
		"env/backups/manual/b1/storage/attempt-1.tgz": true,
		"env/backups/manual/b2/completed.db.gz":       true,
		"env/instances/other/storage-archive.tgz":     true,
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
				if !strings.HasPrefix(key, prefix) {
					continue
				}
				count++
				fmt.Fprintf(&contents, "<Contents><Key>%s</Key><Size>1</Size></Contents>", key)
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
				t.Errorf("decode delete request: %v", err)
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			for _, object := range request.Objects {
				delete(objects, object.Key)
			}
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprint(w, `<DeleteResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></DeleteResult>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	storage := config.BackupStorageConfig{
		Bucket:         "bucket",
		Endpoint:       server.URL,
		Region:         "us-east-1",
		AccessKey:      "test-access",
		SecretKey:      "test-secret",
		ForcePathStyle: true,
	}
	if err := DeleteByS3Prefix(context.Background(), storage, "s3://bucket/env/backups/manual/b1/"); err != nil {
		t.Fatalf("delete prefix: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	for key := range objects {
		if strings.HasPrefix(key, "env/backups/manual/b1/") {
			t.Fatalf("attempt object was not deleted: %s", key)
		}
	}
	if !objects["env/backups/manual/b2/completed.db.gz"] || !objects["env/instances/other/storage-archive.tgz"] {
		t.Fatal("delete prefix removed objects outside the selected backup")
	}
}
