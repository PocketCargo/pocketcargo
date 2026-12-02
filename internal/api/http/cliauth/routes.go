package cliauthapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
)

const (
	cliAuthStartPath    = "/api/pocketcargo/cli-auth/start"
	cliAuthStatusPath   = "/api/pocketcargo/cli-auth/status"
	cliAuthApprovePath  = "/api/pocketcargo/cli-auth/approve"
	cliAuthExchangePath = "/api/pocketcargo/cli-auth/exchange"

	cliAuthSessionsCollection = "cli_auth_sessions"
	defaultVerifyURLBase      = "http://127.0.0.1:5173/cli-login"
)

type appResolver func() pbcore.App

type approveRequest struct {
	SessionID string `json:"session_id"`
	UserCode  string `json:"user_code"`
}

type exchangeRequest struct {
	SessionID  string `json:"session_id"`
	DeviceCode string `json:"device_code"`
}

func Register(builder *appkit.Builder, resolveApp appResolver) {
	builder.HandleRouteFunc(http.MethodPost, cliAuthStartPath, func(w http.ResponseWriter, r *http.Request) {
		handleStart(r.Context(), w, r, resolveApp)
	})
	builder.HandleRouteFunc(http.MethodGet, cliAuthStatusPath, func(w http.ResponseWriter, r *http.Request) {
		handleStatus(r.Context(), w, r, resolveApp)
	})
	builder.HandleRouteFunc(http.MethodPost, cliAuthApprovePath, func(w http.ResponseWriter, r *http.Request) {
		handleApprove(r.Context(), w, r, resolveApp)
	})
	builder.HandleRouteFunc(http.MethodPost, cliAuthExchangePath, func(w http.ResponseWriter, r *http.Request) {
		handleExchange(r.Context(), w, r, resolveApp)
	})
}

func handleStart(ctx context.Context, w http.ResponseWriter, r *http.Request, resolveApp appResolver) {
	app := resolveApp()
	if app == nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "pocketbase app is not ready"})
		return
	}

	deviceCode, err := randomString(48, cliDeviceCodeAlphabet)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to generate device code"})
		return
	}
	userCode, err := generateUserCode()
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to generate user code"})
		return
	}

	ttl := envInt("CLI_AUTH_TTL_SECONDS", 600, 60, 3600)
	interval := envInt("CLI_AUTH_POLL_INTERVAL_SECONDS", 3, 1, 30)
	expiresAt := time.Now().UTC().Add(time.Duration(ttl) * time.Second)

	col, err := app.FindCollectionByNameOrId(cliAuthSessionsCollection)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	record := pbcore.NewRecord(col)
	record.Set("device_code_hash", hashValue(deviceCode))
	record.Set("user_code_hash", hashValue(userCode))
	record.Set("status", "pending")
	record.Set("expires_at", expiresAt)
	record.Set("poll_interval_seconds", interval)
	record.Set("requested_user_agent", strings.TrimSpace(r.UserAgent()))
	record.Set("requested_ip", requestIP(r))
	if err := app.Save(record); err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"session_id":       record.Id,
		"device_code":      deviceCode,
		"user_code":        userCode,
		"verification_url": buildVerificationURL(record.Id, userCode),
		"expires_in":       ttl,
		"interval":         interval,
	})
	_ = ctx
}

func handleStatus(ctx context.Context, w http.ResponseWriter, r *http.Request, resolveApp appResolver) {
	app := resolveApp()
	if app == nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "pocketbase app is not ready"})
		return
	}

	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	deviceCode := strings.TrimSpace(r.URL.Query().Get("device_code"))
	if sessionID == "" || deviceCode == "" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "session_id and device_code are required"})
		return
	}

	session, err := ensureSessionAndDeviceCode(ctx, app, sessionID, deviceCode)
	if err != nil {
		writeSessionError(w, err)
		return
	}

	expiresAt := session.GetDateTime("expires_at").Time()
	expiresIn := int(time.Until(expiresAt).Seconds())
	if expiresIn < 0 {
		expiresIn = 0
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"status":     session.GetString("status"),
		"expires_in": expiresIn,
		"interval":   session.GetInt("poll_interval_seconds"),
	})
}

func handleApprove(ctx context.Context, w http.ResponseWriter, r *http.Request, resolveApp appResolver) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	app := resolveApp()
	if app == nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "pocketbase app is not ready"})
		return
	}

	req := approveRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	session, err := pickSessionForApproval(ctx, app, strings.TrimSpace(req.SessionID), normalizeUserCode(req.UserCode))
	if err != nil {
		writeSessionError(w, err)
		return
	}

	switch session.GetString("status") {
	case "exchanged":
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "Session already exchanged"})
		return
	case "expired":
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "Session expired"})
		return
	case "denied":
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "Session denied"})
		return
	case "approved":
		common.WriteJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"status":     "approved",
			"session_id": session.Id,
		})
		return
	}

	now := time.Now().UTC()
	session.Set("status", "approved")
	session.Set("approved_by", userID)
	session.Set("approved_at", now)
	if err := app.Save(session); err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"status":     "approved",
		"session_id": session.Id,
	})
}

func handleExchange(ctx context.Context, w http.ResponseWriter, r *http.Request, resolveApp appResolver) {
	app := resolveApp()
	if app == nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "pocketbase app is not ready"})
		return
	}

	req := exchangeRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	sessionID := strings.TrimSpace(req.SessionID)
	deviceCode := strings.TrimSpace(req.DeviceCode)
	if sessionID == "" || deviceCode == "" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "session_id and device_code are required"})
		return
	}

	session, err := ensureSessionAndDeviceCode(ctx, app, sessionID, deviceCode)
	if err != nil {
		writeSessionError(w, err)
		return
	}

	switch session.GetString("status") {
	case "exchanged":
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "Session already exchanged"})
		return
	case "expired":
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "Session expired"})
		return
	case "denied":
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "Session denied"})
		return
	case "approved":
	default:
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "Session is not approved"})
		return
	}

	userID := strings.TrimSpace(session.GetString("approved_by"))
	if userID == "" {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "Session approved user is missing"})
		return
	}

	// Atomically claim the session: only one concurrent exchange wins.
	now := time.Now().UTC()
	res, err := app.DB().NewQuery(`
		UPDATE {{` + cliAuthSessionsCollection + `}}
		SET [[status]] = {:exchanged}, [[exchanged_at]] = {:now}
		WHERE [[id]] = {:id} AND [[status]] = {:approved}
	`).Bind(dbx.Params{
		"id":        session.Id,
		"approved":  "approved",
		"exchanged": "exchanged",
		"now":       now.Format(time.RFC3339),
	}).Execute()
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	affected, err := res.RowsAffected()
	if err != nil || affected == 0 {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "Session already exchanged"})
		return
	}

	user, err := app.FindRecordById("users", userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			common.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "Approved user not found"})
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	token, err := user.NewAuthToken()
	if err != nil {
		// Roll back the status so the client can retry.
		_, _ = app.DB().NewQuery(`
			UPDATE {{` + cliAuthSessionsCollection + `}}
			SET [[status]] = {:approved}, [[exchanged_at]] = ''
			WHERE [[id]] = {:id} AND [[status]] = {:exchanged}
		`).Bind(dbx.Params{
			"id":        session.Id,
			"approved":  "approved",
			"exchanged": "exchanged",
		}).Execute()
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	record := user.PublicExport()
	record["email"] = user.GetString("email")
	record["collectionName"] = "users"
	record["collectionId"] = user.Collection().Id

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"token":  token,
		"record": record,
	})
}

var (
	errInvalidDeviceCode = errors.New("invalid device code")
	errInvalidUserCode   = errors.New("invalid user code")
	errMissingSessionRef = errors.New("session_id or user_code is required")
)

const (
	cliCodeAlphabet       = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	cliDeviceCodeAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
)

func ensureSessionAndDeviceCode(ctx context.Context, app pbcore.App, sessionID string, deviceCode string) (*pbcore.Record, error) {
	session, err := app.FindRecordById(cliAuthSessionsCollection, sessionID)
	if err != nil {
		return nil, err
	}
	if session.GetString("device_code_hash") != hashValue(deviceCode) {
		return nil, errInvalidDeviceCode
	}
	if err := updateExpiredStatusIfNeeded(ctx, app, session); err != nil {
		return nil, err
	}
	return session, nil
}

func pickSessionForApproval(ctx context.Context, app pbcore.App, sessionID string, userCode string) (*pbcore.Record, error) {
	if sessionID == "" && userCode == "" {
		return nil, errMissingSessionRef
	}

	var (
		session *pbcore.Record
		err     error
	)

	if sessionID != "" {
		session, err = app.FindRecordById(cliAuthSessionsCollection, sessionID)
	} else {
		session, err = findSessionByUserCode(ctx, app, userCode)
	}
	if err != nil {
		return nil, err
	}

	if userCode != "" && session.GetString("user_code_hash") != hashValue(userCode) {
		return nil, errInvalidUserCode
	}
	if err := updateExpiredStatusIfNeeded(ctx, app, session); err != nil {
		return nil, err
	}
	return session, nil
}

func findSessionByUserCode(ctx context.Context, app pbcore.App, userCode string) (*pbcore.Record, error) {
	records := []*pbcore.Record{}
	query := app.RecordQuery(cliAuthSessionsCollection).
		AndWhere(dbx.HashExp{"cli_auth_sessions.user_code_hash": hashValue(userCode)}).
		OrderBy("cli_auth_sessions.created DESC").
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&records); err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, sql.ErrNoRows
	}
	return records[0], nil
}

func updateExpiredStatusIfNeeded(ctx context.Context, app pbcore.App, session *pbcore.Record) error {
	if session == nil {
		return nil
	}

	status := session.GetString("status")
	if status != "pending" && status != "approved" {
		return nil
	}
	expiresAt := session.GetDateTime("expires_at").Time()
	if expiresAt.After(time.Now().UTC()) {
		return nil
	}

	session.Set("status", "expired")
	if ctx != nil {
		return app.SaveWithContext(ctx, session)
	}
	return app.Save(session)
}

func writeSessionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		common.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "Session not found"})
	case errors.Is(err, errInvalidDeviceCode):
		common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "Invalid device code"})
	case errors.Is(err, errInvalidUserCode):
		common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "Invalid user code"})
	case errors.Is(err, errMissingSessionRef):
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
}

func buildVerificationURL(sessionID string, userCode string) string {
	base := verificationURLBase()
	parsed, err := url.Parse(base)
	if err != nil {
		return base
	}
	query := parsed.Query()
	query.Set("session_id", sessionID)
	query.Set("user_code", userCode)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func verificationURLBase() string {
	if explicit := strings.TrimSpace(os.Getenv("CLI_AUTH_VERIFY_URL_BASE")); explicit != "" {
		return trimTrailingSlash(explicit)
	}
	if appURL := strings.TrimSpace(os.Getenv("APP_URL")); appURL != "" {
		return trimTrailingSlash(appURL) + "/cli-login"
	}
	return defaultVerifyURLBase
}

func trimTrailingSlash(value string) string {
	return strings.TrimRight(strings.TrimSpace(value), "/")
}

func normalizeUserCode(value string) string {
	return strings.ToUpper(strings.TrimSpace(value))
}

func generateUserCode() (string, error) {
	left, err := randomString(4, cliCodeAlphabet)
	if err != nil {
		return "", err
	}
	right, err := randomString(4, cliCodeAlphabet)
	if err != nil {
		return "", err
	}
	return left + "-" + right, nil
}

func randomString(length int, alphabet string) (string, error) {
	if length <= 0 {
		return "", nil
	}
	if alphabet == "" {
		return "", errors.New("alphabet is required")
	}

	buf := make([]byte, length)
	random := make([]byte, length)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	for i := range buf {
		buf[i] = alphabet[int(random[i])%len(alphabet)]
	}
	return string(buf), nil
}

func hashValue(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func envInt(name string, fallback int, min int, max int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		value = fallback
	}
	if value < min {
		value = min
	}
	if value > max {
		value = max
	}
	return value
}

func requestIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); forwarded != "" {
		parts := strings.Split(forwarded, ",")
		return strings.TrimSpace(parts[0])
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}
