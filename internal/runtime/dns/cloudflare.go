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
	"strings"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/settings"
)

const cloudflareBaseURL = "https://api.cloudflare.com/client/v4"

// ErrZoneNotAccessible indicates the configured Cloudflare token cannot see or
// manage the zone that owns a requested hostname.
var ErrZoneNotAccessible = errors.New("cloudflare zone is not accessible with the configured token")

type CloudflareUpserter struct {
	httpClient *http.Client
	baseURL    string
	token      string
	zoneID     string
	zoneName   string
	ttl        int
	proxied    bool
}

// CurrentMode returns the configured DNS mode, defaulting to none.
func CurrentMode() string {
	mode := strings.ToLower(strings.TrimSpace(settings.Get(settings.KeyDNSMode)))
	if mode == "" {
		return "none"
	}
	return mode
}

// NewCloudflareFromSettings builds a Cloudflare upserter from the current
// settings snapshot (or legacy environment values when no app is bound).
func NewCloudflareFromSettings() *CloudflareUpserter {
	ttl := settings.Int(settings.KeyDNSTTL)
	if ttl <= 0 {
		ttl = 120
	}

	zoneName := strings.TrimSpace(settings.Get(settings.KeyDNSZoneName))
	zoneID := strings.TrimSpace(settings.Get(settings.KeyDNSZoneID))
	if zoneName == "" && zoneID == "" {
		zoneName = "pocketcargo.app"
	}

	return &CloudflareUpserter{
		httpClient: &http.Client{Timeout: 20 * time.Second},
		baseURL:    cloudflareBaseURL,
		token:      strings.TrimSpace(settings.Get(settings.KeyDNSCloudflareToken)),
		zoneID:     zoneID,
		zoneName:   zoneName,
		ttl:        ttl,
		proxied:    settings.Bool(settings.KeyDNSProxied),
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

	zoneID, _, err := u.resolveZoneForDomain(ctx, domain)
	if err != nil {
		return err
	}

	recordID, err := u.findARecordID(ctx, zoneID, domain)
	if err != nil {
		return classifyZoneAccessError(err)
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
		return classifyZoneAccessError(err)
	}

	path := "/zones/" + url.PathEscape(zoneID) + "/dns_records"
	_, err = u.sendJSON(ctx, http.MethodPost, path, nil, body)
	return classifyZoneAccessError(err)
}

// ZoneForDomain verifies that the configured token can manage the zone that
// owns domain. It does not create or modify any record.
func (u *CloudflareUpserter) ZoneForDomain(ctx context.Context, domain string) error {
	if !u.Enabled() {
		return errors.New("cloudflare dns is not configured")
	}
	_, _, err := u.resolveZoneForDomain(ctx, strings.ToLower(strings.TrimSpace(domain)))
	return err
}

// DeleteARecord removes A records for fqdn in a zone accessible to the token.
// It is used to clean up records created by the control plane.
func (u *CloudflareUpserter) DeleteARecord(ctx context.Context, fqdn string) error {
	if !u.Enabled() {
		return errors.New("cloudflare dns is not configured")
	}
	domain := strings.ToLower(strings.TrimSpace(fqdn))
	if domain == "" {
		return errors.New("dns domain is required")
	}
	zoneID, _, err := u.resolveZoneForDomain(ctx, domain)
	if err != nil {
		return err
	}
	params := map[string]string{"type": "A", "name": domain, "per_page": "100"}
	path := "/zones/" + url.PathEscape(zoneID) + "/dns_records"
	payload, err := u.sendJSON(ctx, http.MethodGet, path, params, nil)
	if err != nil {
		return classifyZoneAccessError(err)
	}
	result, _ := payload["result"].([]any)
	for _, raw := range result {
		record, _ := raw.(map[string]any)
		id, _ := record["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, err := u.sendJSON(ctx, http.MethodDelete, path+"/"+url.PathEscape(id), nil, nil); err != nil {
			return classifyZoneAccessError(err)
		}
	}
	return nil
}

type cloudflareZone struct {
	ID   string
	Name string
}

func (u *CloudflareUpserter) resolveZoneForDomain(ctx context.Context, domain string) (string, string, error) {
	configuredName := strings.ToLower(strings.TrimSpace(u.zoneName))
	configuredID := strings.TrimSpace(u.zoneID)
	if configuredName != "" && (domain == configuredName || strings.HasSuffix(domain, "."+configuredName)) {
		zoneID := configuredID
		if zoneID == "" {
			resolved, err := u.resolveZoneID(ctx)
			if err != nil {
				return "", "", err
			}
			zoneID = resolved
		}
		if err := u.verifyZoneAccess(ctx, zoneID); err != nil {
			return "", "", err
		}
		return zoneID, configuredName, nil
	}
	if configuredName == "" && configuredID != "" {
		if err := u.verifyZoneAccess(ctx, configuredID); err != nil {
			return "", "", err
		}
		return configuredID, "", nil
	}

	zones, err := u.listZones(ctx)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrZoneNotAccessible, err)
	}
	bestID, bestName := "", ""
	for _, zone := range zones {
		name := strings.ToLower(strings.TrimSpace(zone.Name))
		if name == "" {
			continue
		}
		if domain == name || strings.HasSuffix(domain, "."+name) {
			if len(name) > len(bestName) {
				bestID, bestName = strings.TrimSpace(zone.ID), name
			}
		}
	}
	if bestID == "" {
		return "", "", ErrZoneNotAccessible
	}
	if err := u.verifyZoneAccess(ctx, bestID); err != nil {
		return "", "", err
	}
	return bestID, bestName, nil
}

// verifyZoneAccess issues a read-only DNS query so a configured zone ID/name
// is only treated as usable when the token can actually manage its records.
func (u *CloudflareUpserter) verifyZoneAccess(ctx context.Context, zoneID string) error {
	path := "/zones/" + url.PathEscape(zoneID) + "/dns_records"
	if _, err := u.sendJSON(ctx, http.MethodGet, path, map[string]string{"per_page": "1"}, nil); err != nil {
		return classifyZoneAccessError(err)
	}
	return nil
}

func (u *CloudflareUpserter) listZones(ctx context.Context) ([]cloudflareZone, error) {
	var zones []cloudflareZone
	for page := 1; page <= 10; page++ {
		payload, err := u.sendJSON(ctx, http.MethodGet, "/zones", map[string]string{
			"per_page": "50",
			"page":     fmt.Sprintf("%d", page),
		}, nil)
		if err != nil {
			return nil, err
		}
		result, _ := payload["result"].([]any)
		if len(result) == 0 {
			break
		}
		for _, raw := range result {
			entry, _ := raw.(map[string]any)
			zones = append(zones, cloudflareZone{
				ID:   stringValue(entry["id"]),
				Name: stringValue(entry["name"]),
			})
		}
		info, _ := payload["result_info"].(map[string]any)
		totalPages := intValue(info["total_pages"])
		if totalPages <= page {
			break
		}
	}
	return zones, nil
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
		return "", classifyZoneAccessError(err)
	}

	result, _ := payload["result"].([]any)
	if len(result) == 0 {
		return "", fmt.Errorf("%w: zone not found: %s", ErrZoneNotAccessible, u.zoneName)
	}

	first, _ := result[0].(map[string]any)
	zoneID := strings.TrimSpace(stringValue(first["id"]))
	if zoneID == "" {
		return "", fmt.Errorf("%w: zone id is empty: %s", ErrZoneNotAccessible, u.zoneName)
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
	recordID := strings.TrimSpace(stringValue(first["id"]))
	return recordID, nil
}

func stringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	default:
		return ""
	}
}

func intValue(value any) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case json.Number:
		parsed, _ := typed.Int64()
		return int(parsed)
	default:
		return 0
	}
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
		message := cloudflareErrorMessage(decoded)
		if message == "" {
			message = fmt.Sprintf("status %d", resp.StatusCode)
		}
		return nil, &cloudflareAPIError{Status: resp.StatusCode, Message: message, Method: method, Path: path}
	}

	return decoded, nil
}

type cloudflareAPIError struct {
	Status  int
	Message string
	Method  string
	Path    string
}

func (e *cloudflareAPIError) Error() string {
	return fmt.Sprintf("cloudflare request failed (%s %s): %s", e.Method, e.Path, e.Message)
}

func classifyZoneAccessError(err error) error {
	if err == nil {
		return nil
	}
	var apiErr *cloudflareAPIError
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusForbidden || apiErr.Status == http.StatusNotFound) {
		return fmt.Errorf("%w: %v", ErrZoneNotAccessible, err)
	}
	return err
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
