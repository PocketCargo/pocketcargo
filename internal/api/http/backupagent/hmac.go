package backupagentapi

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/hkdf"

	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/settings"
)

const (
	hmacTimestampTTLSeconds = int64(30)
)

var workerNonceState = struct {
	mu   sync.Mutex
	seen map[string]int64
}{
	seen: map[string]int64{},
}

func verifyWorkerRequest(w http.ResponseWriter, r *http.Request) (string, []byte, bool) {
	if r == nil {
		common.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid request"})
		return "", nil, false
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return "", nil, false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))

	workerID := strings.TrimSpace(r.Header.Get("X-PC-Worker-Id"))
	timestampRaw := strings.TrimSpace(r.Header.Get("X-PC-Timestamp"))
	nonce := strings.TrimSpace(r.Header.Get("X-PC-Nonce"))
	signature := strings.ToLower(strings.TrimSpace(r.Header.Get("X-PC-Signature")))

	if workerID == "" || timestampRaw == "" || nonce == "" || signature == "" {
		common.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "Missing HMAC headers"})
		return "", nil, false
	}

	timestamp, err := strconv.ParseInt(timestampRaw, 10, 64)
	if err != nil {
		common.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid timestamp"})
		return "", nil, false
	}
	now := time.Now().Unix()
	if abs64(now-timestamp) > hmacTimestampTTLSeconds {
		common.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid timestamp"})
		return "", nil, false
	}

	masterSecrets, err := workerHMACSecrets()
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "backup agent HMAC secret is not configured"})
		return "", nil, false
	}

	canonicalPath := canonicalPathWithQuery(r.URL)
	valid := false
	for _, masterSecret := range masterSecrets {
		derivedKey, err := workerDerivedSecret(masterSecret, workerID)
		if err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to derive worker key"})
			return "", nil, false
		}
		expected := computeWorkerSignature(r.Method, canonicalPath, timestampRaw, nonce, workerID, derivedKey, body)
		if hmac.Equal([]byte(signature), []byte(expected)) {
			valid = true
			break
		}
	}
	if !valid {
		common.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid signature"})
		return "", nil, false
	}

	if err := rememberNonce(nonce, now); err != nil {
		common.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		return "", nil, false
	}

	return workerID, body, true
}

func workerHMACSecret() (string, error) {
	secrets, err := workerHMACSecrets()
	if err != nil {
		return "", err
	}
	return secrets[0], nil
}

func workerHMACSecrets() ([]string, error) {
	current := strings.TrimSpace(settings.Get(settings.KeyBackupHMACSecret))
	if current == "" {
		return nil, errors.New("backup agent HMAC secret is not configured")
	}
	secrets := []string{current}
	previous := strings.TrimSpace(settings.Get(settings.KeyBackupHMACSecretPrevious))
	if previous != "" && previous != current {
		secrets = append(secrets, previous)
	}
	return secrets, nil
}

// workerDerivedSecret derives a per-worker HMAC key via HKDF-SHA256 so that a
// single leaked worker secret cannot be used to forge requests for other workers.
func workerDerivedSecret(masterSecret, workerID string) ([]byte, error) {
	info := []byte("pocketcargo-worker:" + workerID)
	r := hkdf.New(func() hash.Hash { return sha256.New() }, []byte(masterSecret), nil, info)
	key := make([]byte, 32)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, err
	}
	return key, nil
}

// RequireHMACSecret returns an error if POCKETCARGO_BACKUP_AGENT_HMAC_SECRET is not set.
// Called at startup so misconfiguration fails early rather than silently accepting requests.
func RequireHMACSecret() error {
	_, err := workerHMACSecret()
	return err
}

func computeWorkerSignature(
	method string,
	pathWithQuery string,
	timestamp string,
	nonce string,
	workerID string,
	key []byte,
	body []byte,
) string {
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
		workerID,
		bodyHash,
	}, "\n")

	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

func canonicalPathWithQuery(u *url.URL) string {
	if u == nil {
		return "/"
	}

	path := u.Path
	if path == "" {
		path = "/"
	}

	query := u.Query()
	if len(query) == 0 {
		return path
	}

	keys := make([]string, 0, len(query))
	for key := range query {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	pairs := make([]string, 0, len(keys))
	for _, key := range keys {
		values := append([]string(nil), query[key]...)
		sort.Strings(values)
		if len(values) == 0 {
			pairs = append(pairs, key+"=")
			continue
		}
		for _, value := range values {
			pairs = append(pairs, key+"="+value)
		}
	}

	return path + "?" + strings.Join(pairs, "&")
}

func rememberNonce(nonce string, now int64) error {
	workerNonceState.mu.Lock()
	defer workerNonceState.mu.Unlock()

	for key, seenAt := range workerNonceState.seen {
		if now-seenAt > hmacTimestampTTLSeconds {
			delete(workerNonceState.seen, key)
		}
	}
	if _, exists := workerNonceState.seen[nonce]; exists {
		return errors.New("Nonce replay detected")
	}
	workerNonceState.seen[nonce] = now
	return nil
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
