package imagesapi

import (
	"errors"
	"net/http"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/imagecatalog"
)

const path = "/api/settings/images"

func Register(builder *appkit.Builder, resolve func() core.App) {
	handle := func(w http.ResponseWriter, r *http.Request, id string) {
		userID, ok := common.RequireAuthUserID(w, r)
		if !ok {
			return
		}
		app := resolve()
		if app == nil {
			common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "app is not ready"})
			return
		}
		switch {
		case r.Method == http.MethodGet && id == "":
			items, err := imagecatalog.List(app, userID)
			if err != nil {
				writeError(w, err)
				return
			}
			common.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "default_image": imagecatalog.DefaultImage()})
		case r.Method == http.MethodPost && id == "", r.Method == http.MethodPut && id != "":
			var input imagecatalog.Input
			if err := common.DecodeJSON(r, &input); err != nil {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			if _, err := imagecatalog.Validate(input); err != nil {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			entry, err := imagecatalog.Save(app, userID, id, input)
			if err != nil {
				writeError(w, err)
				return
			}
			status := http.StatusOK
			if id == "" {
				status = http.StatusCreated
			}
			common.WriteJSON(w, status, entry)
		case r.Method == http.MethodDelete && id != "":
			if err := imagecatalog.Delete(app, userID, id); err != nil {
				writeError(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}
	builder.HandleRouteFunc("", path, func(w http.ResponseWriter, r *http.Request) { handle(w, r, "") })
	builder.HandleRouteFunc("", path+"/", func(w http.ResponseWriter, r *http.Request) {
		id, ok := common.PathID(r.URL.Path, path+"/")
		if !ok {
			http.NotFound(w, r)
			return
		}
		handle(w, r, id)
	})
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, imagecatalog.ErrNotFound):
		common.WriteJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, imagecatalog.ErrDuplicate):
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	default:
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "unable to access image settings"})
	}
}
