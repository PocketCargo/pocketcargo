package dnsruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const cloudflareBaseURL = "https://api.cloudflare.com/client/v4"

type CloudflareUpserter struct {
	httpClient *http.Client
	baseURL    string
	token      string
	zoneID     string
	zoneName   string
	ttl        int
	proxied    bool
}

func NewCloudflareFromEnv() *CloudflareUpserter {
	token := strings.TrimSpace(os.Getenv("CF_API_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("CLOUDFLARE_API_TOKEN"))
	}

	ttl := 120
	if raw := strings.TrimSpace(os.Getenv("CF_DNS_TTL")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			ttl = parsed
		}
	}

	proxied := true
	if strings.EqualFold(strings.TrimSpace(os.Getenv("CF_DNS_PROXIED")), "false") {
		proxied = false
	}

	zoneName := strings.TrimSpace(os.Getenv("CF_ZONE_NAME"))
	if zoneName == "" {
		zoneName = "pocketcargo.app"
	}

	return &CloudflareUpserter{
		httpClient: &http.Client{Timeout: 20 * time.Second},
		baseURL:    cloudflareBaseURL,
		token:      token,
		zoneID:     strings.TrimSpace(os.Getenv("CF_ZONE_ID")),
		zoneName:   zoneName,
		ttl:        ttl,
		proxied:    proxied,
	}
}

func (u *CloudflareUpserter) Enabled() bool {
	if u == nil {
		return false
	}
	return strings.TrimSpace(u.token) != ""
}

func (u *CloudflareUpserter) UpsertARecord(ctx context.Context, fqdn string, ipv4 string) error {
	if !u.Enabled() {
		return errors.New("cloudflare dns is not configured")
	}

	domain := strings.ToLower(strings.TrimSpace(fqdn))
	ip := strings.TrimSpace(ipv4)
	if domain == "" {
		return errors.New("dns domain is required")
	}
	if ip == "" {
		return errors.New("dns target ip is required")
	}

	zoneID, err := u.resolveZoneID(ctx)
	if err != nil {
		return err
	}

	recordID, err := u.findARecordID(ctx, zoneID, domain)
	if err != nil {
		return err
	}

	body := map[string]any{
		"type":    "A",
		"name":    domain,
		"content": ip,
		"ttl":     u.ttl,
		"proxied": u.proxied,
	}

	if recordID != "" {
		path := "/zones/" + url.PathEscape(zoneID) + "/dns_records/" + url.PathEscape(recordID)
		_, err := u.sendJSON(ctx, http.MethodPut, path, nil, body)
		return err
	}

	path := "/zones/" + url.PathEscape(zoneID) + "/dns_records"
	_, err = u.sendJSON(ctx, http.MethodPost, path, nil, body)
	return err
}

func (u *CloudflareUpserter) resolveZoneID(ctx context.Context) (string, error) {
	if strings.TrimSpace(u.zoneID) != "" {
		return strings.TrimSpace(u.zoneID), nil
	}
	if strings.TrimSpace(u.zoneName) == "" {
		return "", errors.New("cloudflare zone is not configured")
	}

	params := map[string]string{
		"name":     u.zoneName,
		"status":   "active",
		"per_page": "1",
	}
	payload, err := u.sendJSON(ctx, http.MethodGet, "/zones", params, nil)
	if err != nil {
		return "", err
	}

	result, _ := payload["result"].([]any)
	if len(result) == 0 {
		return "", fmt.Errorf("cloudflare zone not found: %s", u.zoneName)
	}

	first, _ := result[0].(map[string]any)
	zoneID, _ := first["id"].(string)
	zoneID = strings.TrimSpace(zoneID)
	if zoneID == "" {
		return "", fmt.Errorf("cloudflare zone id is empty: %s", u.zoneName)
	}
	return zoneID, nil
}

func (u *CloudflareUpserter) findARecordID(ctx context.Context, zoneID string, fqdn string) (string, error) {
	params := map[string]string{
		"type":     "A",
		"name":     fqdn,
		"per_page": "1",
	}
	path := "/zones/" + url.PathEscape(zoneID) + "/dns_records"
	payload, err := u.sendJSON(ctx, http.MethodGet, path, params, nil)
	if err != nil {
		return "", err
	}

	result, _ := payload["result"].([]any)
	if len(result) == 0 {
		return "", nil
	}

	first, _ := result[0].(map[string]any)
	recordID, _ := first["id"].(string)
	return strings.TrimSpace(recordID), nil
}

func (u *CloudflareUpserter) sendJSON(
	ctx context.Context,
	method string,
	path string,
	query map[string]string,
	body map[string]any,
) (map[string]any, error) {
	if u.httpClient == nil {
		u.httpClient = &http.Client{Timeout: 20 * time.Second}
	}

	base := strings.TrimRight(u.baseURL, "/")
	if base == "" {
		base = cloudflareBaseURL
	}

	target := base + path
	if len(query) > 0 {
		values := url.Values{}
		for key, value := range query {
			if strings.TrimSpace(value) == "" {
				continue
			}
			values.Set(key, value)
		}
		if encoded := values.Encode(); encoded != "" {
			target += "?" + encoded
		}
	}

	var payloadReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payloadReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, target, payloadReader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+u.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := u.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyRaw, _ := io.ReadAll(resp.Body)
	decoded := map[string]any{}
	_ = json.Unmarshal(bodyRaw, &decoded)

	success, _ := decoded["success"].(bool)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !success {
		if message := cloudflareErrorMessage(decoded); message != "" {
			return nil, fmt.Errorf("cloudflare request failed (%s %s): %s", method, path, message)
		}
		return nil, fmt.Errorf("cloudflare request failed (%s %s): status %d", method, path, resp.StatusCode)
	}

	return decoded, nil
}

func cloudflareErrorMessage(decoded map[string]any) string {
	errorsAny, _ := decoded["errors"].([]any)
	if len(errorsAny) == 0 {
		return ""
	}

	first, _ := errorsAny[0].(map[string]any)
	msg, _ := first["message"].(string)
	if strings.TrimSpace(msg) == "" {
		return ""
	}
	return strings.TrimSpace(msg)
}
