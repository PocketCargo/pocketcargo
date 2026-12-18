package httpapi_test

import (
	"net/http"
	"net/url"
	"testing"
)

func TestImageDiscoveryEndpointAndExistingInstanceSnapshot(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()
	user := registerAndLogin(t, baseURL, "image-discovery")

	// Discovery requires authentication.
	doJSONAuth(t, http.MethodGet, baseURL+"/api/settings/images/discover?repository="+url.QueryEscape("ghcr.io/pocketcargo/pocketbase"), "", nil, http.StatusUnauthorized, nil)

	var catalog map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/settings/images", user.Token, nil, http.StatusOK, &catalog)
	if catalog["default_repository"] != "ghcr.io/pocketcargo/pocketbase" {
		t.Fatalf("unexpected default_repository: %v", catalog["default_repository"])
	}

	doJSONAuth(t, http.MethodGet, baseURL+"/api/settings/images/discover?repository="+url.QueryEscape("https://invalid.example/repo"), user.Token, nil, http.StatusBadRequest, nil)

	_, groupID := createHostAndGroup(t, baseURL, user.Token, "image-lock")
	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "locked-instance",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	originalImage, _ := instance["image"].(string)
	if instanceID == "" || originalImage == "" {
		t.Fatalf("instance missing id/image: %v", instance)
	}

	// Adding a newly discovered version to the catalog must not mutate existing instances.
	var saved map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/settings/images", user.Token, map[string]any{
		"name":    "PocketBase",
		"version": "9.9.9",
		"image":   "ghcr.io/pocketcargo/pocketbase:v9.9.9",
	}, http.StatusCreated, &saved)

	var fetched map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &fetched)
	if fetched["image"] != originalImage {
		t.Fatalf("existing instance image changed from %q to %q", originalImage, fetched["image"])
	}
}
