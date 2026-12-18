package dnsruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestCloudflareZoneResolutionAndRecordCleanup(t *testing.T) {
	var mu sync.Mutex
	records := map[string]map[string]any{}
	requests := []string{}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		writeResult := func(result any) {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones":
			if r.URL.Query().Get("name") != "" {
				writeResult([]map[string]any{})
				return
			}
			writeResult([]map[string]any{{"id": "zone-1", "name": "example.com"}})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/dns_records"):
			list := []map[string]any{}
			for id, record := range records {
				if r.URL.Query().Get("name") != "" && record["name"] != r.URL.Query().Get("name") {
					continue
				}
				copy := map[string]any{"id": id}
				for k, v := range record {
					copy[k] = v
				}
				list = append(list, copy)
			}
			writeResult(list)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/dns_records"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			records["rec-1"] = body
			writeResult(map[string]any{"id": "rec-1"})
		case r.Method == http.MethodDelete:
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			delete(records, id)
			writeResult(map[string]any{})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "errors": []map[string]any{{"message": "not found"}}})
		}
	}))
	defer server.Close()

	upserter := &CloudflareUpserter{
		httpClient: server.Client(),
		baseURL:    server.URL,
		token:      "token",
		zoneName:   "other.example",
		ttl:        120,
		proxied:    true,
	}

	ctx := context.Background()
	if err := upserter.ZoneForDomain(ctx, "app.example.com"); err != nil {
		t.Fatalf("ZoneForDomain() error = %v", err)
	}
	if err := upserter.ZoneForDomain(ctx, "app.unrelated.org"); !errors.Is(err, ErrZoneNotAccessible) {
		t.Fatalf("expected ErrZoneNotAccessible, got %v", err)
	}
	if err := upserter.UpsertARecord(ctx, "app.example.com", "203.0.113.5"); err != nil {
		t.Fatalf("UpsertARecord() error = %v", err)
	}
	if records["rec-1"]["content"] != "203.0.113.5" || records["rec-1"]["proxied"] != true {
		t.Fatalf("unexpected record body: %#v", records["rec-1"])
	}
	if err := upserter.DeleteARecord(ctx, "app.example.com"); err != nil {
		t.Fatalf("DeleteARecord() error = %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("expected records to be removed, got %#v", records)
	}
	foundZoneScopedCreate := false
	for _, request := range requests {
		if request == "POST /zones/zone-1/dns_records" {
			foundZoneScopedCreate = true
		}
	}
	if !foundZoneScopedCreate {
		t.Fatalf("expected record creation in resolved zone, requests=%v", requests)
	}
}

func TestCloudflareZoneAccessPermissionFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": false,
			"errors":  []map[string]any{{"message": "Authentication error"}},
		})
	}))
	defer server.Close()

	upserter := &CloudflareUpserter{
		httpClient: server.Client(),
		baseURL:    server.URL,
		token:      "token",
		zoneID:     "zone-1",
		zoneName:   "example.com",
	}
	ctx := context.Background()
	if err := upserter.ZoneForDomain(ctx, "app.example.com"); !errors.Is(err, ErrZoneNotAccessible) {
		t.Fatalf("ZoneForDomain() error = %v, want ErrZoneNotAccessible", err)
	}
	if err := upserter.UpsertARecord(ctx, "app.example.com", "203.0.113.5"); !errors.Is(err, ErrZoneNotAccessible) {
		t.Fatalf("UpsertARecord() error = %v, want ErrZoneNotAccessible", err)
	}
	if err := upserter.DeleteARecord(ctx, "app.example.com"); !errors.Is(err, ErrZoneNotAccessible) {
		t.Fatalf("DeleteARecord() error = %v, want ErrZoneNotAccessible", err)
	}
}
