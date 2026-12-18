package settingsapi

import (
	"errors"
	"net/http"

	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/settings"
)

const path = "/api/settings/config"

func Register(builder *appkit.Builder, resolve func() pbcore.App) {
	builder.HandleRouteWithAuth("", path, "users", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app := resolve()
		if app == nil {
			common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "app is not ready"})
			return
		}
		switch r.Method {
		case http.MethodGet:
			items, err := settings.List(app)
			if err != nil {
				common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "unable to load settings"})
				return
			}
			common.WriteJSON(w, http.StatusOK, response(items))
		case http.MethodPut, http.MethodPatch:
			var input settings.UpdateInput
			if err := common.DecodeJSON(r, &input); err != nil {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			items, err := settings.Update(app, input)
			if err != nil {
				writeError(w, err)
				return
			}
			common.WriteJSON(w, http.StatusOK, response(items))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
}

func response(items []settings.Field) map[string]any {
	return map[string]any{
		"groups": settings.Groups(),
		"items":  items,
	}
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, settings.ErrUnknownSetting), errors.Is(err, settings.ErrInvalidValue):
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "unable to update settings"})
	}
}
