package imagecatalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestParseRepository(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"ghcr.io/pocketcargo/pocketbase:v0.40.6", "ghcr.io/pocketcargo/pocketbase"},
		{"ghcr.io/pocketcargo/pocketbase@sha256:" + strings.Repeat("a", 64), "ghcr.io/pocketcargo/pocketbase"},
		{"nginx:1.27", "docker.io/library/nginx"},
		{"docker.io/acme/app:latest", "docker.io/acme/app"},
		{"localhost:5000/acme/app", "localhost:5000/acme/app"},
	}
	for _, tc := range cases {
		got, err := RepositoryForImage(tc.input)
		if err != nil {
			t.Fatalf("RepositoryForImage(%q): %v", tc.input, err)
		}
		if got != tc.want {
			t.Fatalf("RepositoryForImage(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
	for _, invalid := range []string{"", "https://ghcr.io/pocketcargo/pocketbase", "repo:bad tag", "bad//repo:tag"} {
		if _, err := ParseRepository(invalid); err == nil {
			t.Fatalf("expected %q to be rejected", invalid)
		}
	}
}

func TestBuildDiscoveredVersionsFiltersArchAndSorts(t *testing.T) {
	tags := []string{
		"v0.40.6-amd64",
		"v0.40.6-arm64",
		"v0.40.6",
		"v0.41.0-rc1",
		"v0.39.9",
		"latest",
		"0.40.6",
	}
	versions, err := buildDiscoveredVersions("ghcr.io/pocketcargo/pocketbase", tags)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, version := range versions {
		got = append(got, version.Version+"|"+version.Image)
	}
	want := []string{
		"0.41.0-rc1|ghcr.io/pocketcargo/pocketbase:v0.41.0-rc1",
		"0.40.6|ghcr.io/pocketcargo/pocketbase:v0.40.6",
		"0.39.9|ghcr.io/pocketcargo/pocketbase:v0.39.9",
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("versions = %v, want %v", got, want)
	}
}

func TestDiscoverWithBearerAuthAndPagination(t *testing.T) {
	var serverURL string
	var tokenRequests int
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenRequests++
			if r.URL.Query().Get("service") != "test-registry" || r.URL.Query().Get("scope") != "repository:team/app:pull" {
				t.Errorf("unexpected token query: %s", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"test-token"}`))
		case "/v2/team/app/tags/list":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				w.Header().Set("WWW-Authenticate", `Bearer realm="`+serverURL+`/token",service="test-registry",scope="repository:team/app:pull"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("page") == "2" {
				_, _ = w.Write([]byte(`{"name":"team/app","tags":["v1.1.0","v1.1.0-arm64"]}`))
				return
			}
			w.Header().Set("Link", `</v2/team/app/tags/list?page=2>; rel="next"`)
			_, _ = w.Write([]byte(`{"name":"team/app","tags":["v1.0.0","v1.0.0-amd64"]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	serverURL = server.URL

	parsedURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := discoverWithClient(context.Background(), parsedURL.Host+"/team/app", server.Client(), "https")
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if tokenRequests == 0 {
		t.Fatal("expected bearer token request")
	}
	if discovery.Repository != parsedURL.Host+"/team/app" {
		t.Fatalf("repository = %q", discovery.Repository)
	}
	if len(discovery.Versions) != 2 {
		raw, _ := json.Marshal(discovery.Versions)
		t.Fatalf("versions = %s", raw)
	}
	if discovery.Versions[0].Version != "1.1.0" || discovery.Versions[1].Version != "1.0.0" {
		t.Fatalf("unexpected order: %+v", discovery.Versions)
	}
}
