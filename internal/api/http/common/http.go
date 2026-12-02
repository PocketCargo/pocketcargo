package common

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/pocketcargo/pocketcargo/authctx"
)

func WriteJSON(w http.ResponseWriter, status int, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func DecodeJSON(r *http.Request, out any) error {
	if r == nil {
		return errors.New("request is nil")
	}

	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}

	return nil
}

func PathID(path string, prefix string) (string, bool) {
	if !strings.HasPrefix(path, prefix) {
		return "", false
	}

	id := strings.TrimPrefix(path, prefix)
	if id == "" || strings.Contains(id, "/") {
		return "", false
	}

	return id, true
}

func RequireAuthUserID(w http.ResponseWriter, r *http.Request) (string, bool) {
	if r == nil {
		WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return "", false
	}

	userID, ok := authctx.UserID(r.Context())
	if !ok {
		WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return "", false
	}

	return userID, true
}
