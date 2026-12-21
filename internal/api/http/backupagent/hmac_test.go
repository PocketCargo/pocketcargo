package backupagentapi

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestRequireHMACSecret verifies startup fails when the env var is missing.
func TestRequireHMACSecret_Missing(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "")
	if err := RequireHMACSecret(); err == nil {
		t.Fatal("expected error when env var is not set")
	}
}

func TestRequireHMACSecret_Present(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "some-secret")
	if err := RequireHMACSecret(); err != nil {
		t.Fatalf("expected no error when env var is set: %v", err)
	}
}

// TestVerifyWorkerRequest_Valid builds a correctly signed request and verifies it passes.
func TestVerifyWorkerRequest_Valid(t *testing.T) {
	const secret = "test-secret"
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", secret)

	body := []byte(`{"instance_id":"abc123"}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := fmt.Sprintf("nonce-%d", time.Now().UnixNano())
	workerID := "worker-1"
	method := http.MethodPost
	path := "/api/pocketcargo/backup-agent/backups"

	key, err := workerDerivedSecret(secret, workerID)
	if err != nil {
		t.Fatalf("derive key: %v", err)
	}
	sig := computeWorkerSignature(method, path, ts, nonce, workerID, key, body)

	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("X-PC-Worker-Id", workerID)
	req.Header.Set("X-PC-Timestamp", ts)
	req.Header.Set("X-PC-Nonce", nonce)
	req.Header.Set("X-PC-Signature", sig)

	w := httptest.NewRecorder()
	gotWorkerID, gotBody, ok := verifyWorkerRequest(w, req)
	if !ok {
		t.Fatalf("expected valid request to pass, status=%d body=%s", w.Code, w.Body.String())
	}
	if gotWorkerID != workerID {
		t.Errorf("worker id mismatch: got %q want %q", gotWorkerID, workerID)
	}
	if !bytes.Equal(gotBody, body) {
		t.Errorf("body mismatch: got %q want %q", gotBody, body)
	}
}

func TestVerifyWorkerRequest_MissingHeaders(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "secret")

	req := httptest.NewRequest(http.MethodPost, "/api/test", strings.NewReader("{}"))
	w := httptest.NewRecorder()
	_, _, ok := verifyWorkerRequest(w, req)
	if ok {
		t.Fatal("expected rejection when HMAC headers are missing")
	}
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestVerifyWorkerRequest_InvalidSignature(t *testing.T) {
	const secret = "correct-secret"
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", secret)

	body := []byte(`{}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := fmt.Sprintf("nonce-invalid-%d", time.Now().UnixNano())

	req := httptest.NewRequest(http.MethodPost, "/api/test", bytes.NewReader(body))
	req.Header.Set("X-PC-Worker-Id", "worker-1")
	req.Header.Set("X-PC-Timestamp", ts)
	req.Header.Set("X-PC-Nonce", nonce)
	req.Header.Set("X-PC-Signature", "deadbeefdeadbeef")

	w := httptest.NewRecorder()
	_, _, ok := verifyWorkerRequest(w, req)
	if ok {
		t.Fatal("expected rejection on bad signature")
	}
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestVerifyWorkerRequest_ExpiredTimestamp(t *testing.T) {
	const secret = "secret"
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", secret)

	body := []byte(`{}`)
	oldTS := strconv.FormatInt(time.Now().Unix()-120, 10)
	nonce := fmt.Sprintf("nonce-exp-%d", time.Now().UnixNano())
	key, err := workerDerivedSecret(secret, "w1")
	if err != nil {
		t.Fatalf("derive key: %v", err)
	}
	sig := computeWorkerSignature(http.MethodPost, "/api/test", oldTS, nonce, "w1", key, body)

	req := httptest.NewRequest(http.MethodPost, "/api/test", bytes.NewReader(body))
	req.Header.Set("X-PC-Worker-Id", "w1")
	req.Header.Set("X-PC-Timestamp", oldTS)
	req.Header.Set("X-PC-Nonce", nonce)
	req.Header.Set("X-PC-Signature", sig)

	w := httptest.NewRecorder()
	_, _, ok := verifyWorkerRequest(w, req)
	if ok {
		t.Fatal("expected rejection on expired timestamp")
	}
}

func TestVerifyWorkerRequest_NonceReplay(t *testing.T) {
	const secret = "secret"
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", secret)

	body := []byte(`{}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := fmt.Sprintf("replay-nonce-%d", time.Now().UnixNano())
	key, err := workerDerivedSecret(secret, "w1")
	if err != nil {
		t.Fatalf("derive key: %v", err)
	}
	sig := computeWorkerSignature(http.MethodPost, "/api/test", ts, nonce, "w1", key, body)

	newReq := func() *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/test", bytes.NewReader(body))
		r.Header.Set("X-PC-Worker-Id", "w1")
		r.Header.Set("X-PC-Timestamp", ts)
		r.Header.Set("X-PC-Nonce", nonce)
		r.Header.Set("X-PC-Signature", sig)
		return r
	}

	w := httptest.NewRecorder()
	_, _, ok := verifyWorkerRequest(w, newReq())
	if !ok {
		t.Fatalf("first request should pass")
	}

	w2 := httptest.NewRecorder()
	_, _, ok2 := verifyWorkerRequest(w2, newReq())
	if ok2 {
		t.Fatal("replay should be rejected")
	}
	if w2.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for replay, got %d", w2.Code)
	}
}

func TestCanonicalPathWithQuery_Sorting(t *testing.T) {
	u, _ := url.Parse("/api/test?b=2&a=1")
	got := canonicalPathWithQuery(u)
	want := "/api/test?a=1&b=2"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestCanonicalPathWithQuery_NoQuery(t *testing.T) {
	u, _ := url.Parse("/api/test")
	if got := canonicalPathWithQuery(u); got != "/api/test" {
		t.Errorf("got %q want /api/test", got)
	}
}

func TestCanonicalPathWithQuery_Nil(t *testing.T) {
	if got := canonicalPathWithQuery(nil); got != "/" {
		t.Errorf("got %q want /", got)
	}
}

func TestVerifyWorkerRequest_AcceptsPreviousSecretDuringRotation(t *testing.T) {
	const current = "new-secret"
	const previous = "old-secret"
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", current)
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET_PREVIOUS", previous)

	body := []byte(`{"instance_id":"rotation"}`)
	workerID := "worker-rotation"
	for _, tc := range []struct {
		name   string
		secret string
	}{
		{name: "current", secret: current},
		{name: "previous", secret: previous},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := strconv.FormatInt(time.Now().Unix(), 10)
			nonce := fmt.Sprintf("rotation-%s-%d", tc.name, time.Now().UnixNano())
			key, err := workerDerivedSecret(tc.secret, workerID)
			if err != nil {
				t.Fatalf("derive key: %v", err)
			}
			sig := computeWorkerSignature(http.MethodPost, "/api/pocketcargo/backup-agent/heartbeat", ts, nonce, workerID, key, body)
			req := httptest.NewRequest(http.MethodPost, "/api/pocketcargo/backup-agent/heartbeat", bytes.NewReader(body))
			req.Header.Set("X-PC-Worker-Id", workerID)
			req.Header.Set("X-PC-Timestamp", ts)
			req.Header.Set("X-PC-Nonce", nonce)
			req.Header.Set("X-PC-Signature", sig)
			w := httptest.NewRecorder()
			if _, _, ok := verifyWorkerRequest(w, req); !ok {
				t.Fatalf("expected %s signed request to pass, status=%d body=%s", tc.name, w.Code, w.Body.String())
			}
		})
	}

	t.Run("unrelated secret rejected", func(t *testing.T) {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		nonce := fmt.Sprintf("rotation-bad-%d", time.Now().UnixNano())
		key, err := workerDerivedSecret("other-secret", workerID)
		if err != nil {
			t.Fatalf("derive key: %v", err)
		}
		sig := computeWorkerSignature(http.MethodPost, "/api/pocketcargo/backup-agent/heartbeat", ts, nonce, workerID, key, body)
		req := httptest.NewRequest(http.MethodPost, "/api/pocketcargo/backup-agent/heartbeat", bytes.NewReader(body))
		req.Header.Set("X-PC-Worker-Id", workerID)
		req.Header.Set("X-PC-Timestamp", ts)
		req.Header.Set("X-PC-Nonce", nonce)
		req.Header.Set("X-PC-Signature", sig)
		w := httptest.NewRecorder()
		if _, _, ok := verifyWorkerRequest(w, req); ok {
			t.Fatal("expected unrelated secret to be rejected")
		}
	})
}

func TestVerifyWorkerRequest_RejectsOldSecretAfterPreviousCleared(t *testing.T) {
	const current = "new-secret"
	const previous = "old-secret"
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", current)
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET_PREVIOUS", "")

	body := []byte(`{}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := fmt.Sprintf("rotation-cleared-%d", time.Now().UnixNano())
	key, err := workerDerivedSecret(previous, "worker-cleared")
	if err != nil {
		t.Fatalf("derive key: %v", err)
	}
	sig := computeWorkerSignature(http.MethodPost, "/api/test", ts, nonce, "worker-cleared", key, body)
	req := httptest.NewRequest(http.MethodPost, "/api/test", bytes.NewReader(body))
	req.Header.Set("X-PC-Worker-Id", "worker-cleared")
	req.Header.Set("X-PC-Timestamp", ts)
	req.Header.Set("X-PC-Nonce", nonce)
	req.Header.Set("X-PC-Signature", sig)
	w := httptest.NewRecorder()
	if _, _, ok := verifyWorkerRequest(w, req); ok {
		t.Fatal("expected cleared previous secret to be rejected")
	}
}

func TestRequireHMACSecret_PreviousAloneDoesNotSatisfyCurrent(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "")
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET_PREVIOUS", "old-secret")
	if err := RequireHMACSecret(); err == nil {
		t.Fatal("expected current HMAC secret to remain required")
	}
}
