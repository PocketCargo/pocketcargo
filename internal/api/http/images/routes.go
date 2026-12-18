package imagesapi

import (
	"errors"
	"net/http"
	"strings"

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
		if id == "discover" {
			handleDiscover(w, r)
			return
		}
		switch {
		case r.Method == http.MethodGet && id == "":
			items, err := imagecatalog.List(app, userID)
			if err != nil {
				writeError(w, err)
				return
			}
			defaultRepository, _ := imagecatalog.RepositoryForImage(imagecatalog.DefaultImage())
			common.WriteJSON(w, http.StatusOK, map[string]any{
				"items":              items,
				"default_image":      imagecatalog.DefaultImage(),
				"default_repository": defaultRepository,
			})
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

func handleDiscover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	repository := strings.TrimSpace(r.URL.Query().Get("repository"))
	if repository == "" {
		repository = strings.TrimSpace(r.URL.Query().Get("image"))
	}
	if repository == "" {
		if derived, err := imagecatalog.RepositoryForImage(imagecatalog.DefaultImage()); err == nil {
			repository = derived
		}
	}
	discovery, err := imagecatalog.Discover(r.Context(), repository)
	if err != nil {
		if errors.Is(err, imagecatalog.ErrInvalidRepository) {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		common.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": "unable to fetch registry versions: " + err.Error()})
		return
	}
	common.WriteJSON(w, http.StatusOK, discovery)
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
