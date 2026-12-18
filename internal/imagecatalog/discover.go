package imagecatalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ErrInvalidRepository is returned when a registry repository reference cannot
// be parsed safely.
var ErrInvalidRepository = errors.New("invalid image repository")

var (
	versionTagPattern = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)
	archTagPattern    = regexp.MustCompile(`(?i)(?:^|[-_.])(amd64|arm64|armv7|armv6|arm|386|ppc64le|s390x|riscv64)$`)
)

var defaultRegistryClient = &http.Client{Timeout: 15 * time.Second}

// DiscoveredVersion is a registry tag that can be added to the image catalog.
type DiscoveredVersion struct {
	Tag        string `json:"tag"`
	Version    string `json:"version"`
	Image      string `json:"image"`
	Prerelease bool   `json:"prerelease,omitempty"`
}

// Discovery is the result of querying a public OCI/Docker registry for tags.
type Discovery struct {
	Repository string              `json:"repository"`
	Versions   []DiscoveredVersion `json:"versions"`
	Tags       []string            `json:"tags"`
	FetchedAt  string              `json:"fetched_at"`
}

type repositoryRef struct {
	Display    string
	APIHost    string
	Repository string
}

// ParseRepository accepts a repository or image reference (with tag/digest)
// and returns its normalized registry host and repository path.
func ParseRepository(raw string) (repositoryRef, error) {
	value := strings.TrimSpace(raw)
	if value == "" || len(value) > 512 || strings.Contains(value, "://") || strings.ContainsAny(value, " \t\r\n") {
		return repositoryRef{}, ErrInvalidRepository
	}
	if at := strings.Index(value, "@"); at >= 0 {
		digest := value[at+1:]
		if !imageDigest.MatchString(digest) {
			return repositoryRef{}, ErrInvalidRepository
		}
		value = value[:at]
	}
	if colon := strings.LastIndex(value, ":"); colon > strings.LastIndex(value, "/") {
		tag := value[colon+1:]
		if !imageTag.MatchString(tag) {
			return repositoryRef{}, ErrInvalidRepository
		}
		value = value[:colon]
	}

	segments := strings.Split(value, "/")
	for _, segment := range segments {
		if segment == "" {
			return repositoryRef{}, ErrInvalidRepository
		}
	}
	registry := "docker.io"
	pathSegments := segments
	if len(segments) > 1 {
		first := strings.ToLower(segments[0])
		if strings.ContainsAny(segments[0], ".:") || first == "localhost" {
			if !registryHost.MatchString(segments[0]) {
				return repositoryRef{}, ErrInvalidRepository
			}
			registry = first
			pathSegments = segments[1:]
		}
	}
	if len(pathSegments) == 0 {
		return repositoryRef{}, ErrInvalidRepository
	}
	if registry == "docker.io" || registry == "index.docker.io" || registry == "registry-1.docker.io" {
		if len(pathSegments) == 1 {
			pathSegments = append([]string{"library"}, pathSegments...)
		}
	}
	for _, segment := range pathSegments {
		if !repositoryPart.MatchString(segment) {
			return repositoryRef{}, ErrInvalidRepository
		}
	}

	repository := strings.Join(pathSegments, "/")
	apiHost := registry
	displayRegistry := registry
	if registry == "docker.io" || registry == "index.docker.io" || registry == "registry-1.docker.io" {
		apiHost = "registry-1.docker.io"
		displayRegistry = "docker.io"
	}
	return repositoryRef{
		Display:    displayRegistry + "/" + repository,
		APIHost:    apiHost,
		Repository: repository,
	}, nil
}

// RepositoryForImage strips the tag/digest from an image reference for use as
// a discovery repository.
func RepositoryForImage(image string) (string, error) {
	parsed, err := ParseRepository(image)
	if err != nil {
		return "", err
	}
	return parsed.Display, nil
}

// Discover queries the public registry for the image repository and returns
// version-like tags (semantic versions, excluding per-architecture tags).
func Discover(ctx context.Context, rawRepository string) (Discovery, error) {
	return discoverWithClient(ctx, rawRepository, defaultRegistryClient, "https")
}

func discoverWithClient(ctx context.Context, rawRepository string, client *http.Client, scheme string) (Discovery, error) {
	parsed, err := ParseRepository(rawRepository)
	if err != nil {
		return Discovery{}, err
	}
	if client == nil {
		client = defaultRegistryClient
	}
	tags, err := fetchRegistryTags(ctx, parsed, client, scheme)
	if err != nil {
		return Discovery{}, err
	}
	versions, err := buildDiscoveredVersions(parsed.Display, tags)
	if err != nil {
		return Discovery{}, err
	}
	sort.Strings(tags)
	return Discovery{
		Repository: parsed.Display,
		Versions:   versions,
		Tags:       tags,
		FetchedAt:  time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func buildDiscoveredVersions(displayRepository string, tags []string) ([]DiscoveredVersion, error) {
	type parsedVersion struct {
		major, minor, patch int
		prerelease          string
		tag                 string
	}
	items := make([]parsedVersion, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, raw := range tags {
		tag := strings.TrimSpace(raw)
		if tag == "" || seen[tag] || archTagPattern.MatchString(tag) {
			continue
		}
		seen[tag] = true
		matches := versionTagPattern.FindStringSubmatch(tag)
		if matches == nil {
			continue
		}
		major, _ := strconv.Atoi(matches[1])
		minor, _ := strconv.Atoi(matches[2])
		patch, _ := strconv.Atoi(matches[3])
		items = append(items, parsedVersion{major: major, minor: minor, patch: patch, prerelease: matches[4], tag: tag})
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.major != b.major {
			return a.major > b.major
		}
		if a.minor != b.minor {
			return a.minor > b.minor
		}
		if a.patch != b.patch {
			return a.patch > b.patch
		}
		if (a.prerelease == "") != (b.prerelease == "") {
			return a.prerelease == ""
		}
		if a.prerelease != b.prerelease {
			return a.prerelease > b.prerelease
		}
		return a.tag > b.tag
	})

	versions := make([]DiscoveredVersion, 0, len(items))
	seenVersions := make(map[string]bool, len(items))
	for _, item := range items {
		label := strings.TrimPrefix(item.tag, "v")
		if seenVersions[label] {
			continue
		}
		seenVersions[label] = true
		versions = append(versions, DiscoveredVersion{
			Tag:        item.tag,
			Version:    label,
			Image:      displayRepository + ":" + item.tag,
			Prerelease: item.prerelease != "",
		})
	}
	return versions, nil
}

func fetchRegistryTags(ctx context.Context, ref repositoryRef, client *http.Client, scheme string) ([]string, error) {
	if scheme != "http" && scheme != "https" {
		return nil, errors.New("unsupported registry scheme")
	}
	endpoint := fmt.Sprintf("%s://%s/v2/%s/tags/list?n=1000", scheme, ref.APIHost, ref.Repository)
	token := ""
	var all []string
	seen := make(map[string]bool)
	visited := make(map[string]bool)

	for page := 0; endpoint != "" && page < 10; page++ {
		if visited[endpoint] {
			break
		}
		visited[endpoint] = true

		var (
			body     []byte
			response *http.Response
			err      error
		)
		for attempt := 0; attempt < 2; attempt++ {
			req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
			if reqErr != nil {
				return nil, fmt.Errorf("build registry request: %w", reqErr)
			}
			req.Header.Set("Accept", "application/json")
			req.Header.Set("User-Agent", "PocketCargo-registry-discovery")
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			response, err = client.Do(req)
			if err != nil {
				return nil, fmt.Errorf("registry request failed: %w", err)
			}
			body, err = io.ReadAll(io.LimitReader(response.Body, 4<<20))
			response.Body.Close()
			if err != nil {
				return nil, fmt.Errorf("read registry response: %w", err)
			}
			if response.StatusCode == http.StatusUnauthorized && attempt == 0 {
				challenge := parseBearerChallenge(response.Header.Get("WWW-Authenticate"))
				if challenge.realm == "" {
					return nil, errors.New("registry requires authentication")
				}
				token, err = fetchBearerToken(ctx, client, challenge, ref, scheme)
				if err != nil {
					return nil, err
				}
				continue
			}
			break
		}
		if response == nil {
			return nil, errors.New("registry request failed")
		}
		if response.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("registry returned status %d", response.StatusCode)
		}
		var payload struct {
			Tags []string `json:"tags"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, errors.New("invalid registry response")
		}
		for _, tag := range payload.Tags {
			tag = strings.TrimSpace(tag)
			if tag != "" && !seen[tag] {
				seen[tag] = true
				all = append(all, tag)
			}
		}
		endpoint = parseNextLink(response.Header.Get("Link"), endpoint)
	}
	return all, nil
}

type bearerChallenge struct {
	realm   string
	service string
	scope   string
}

func parseBearerChallenge(header string) bearerChallenge {
	value := strings.TrimSpace(header)
	if len(value) < 6 || !strings.EqualFold(value[:6], "Bearer") {
		return bearerChallenge{}
	}
	rest := strings.TrimSpace(value[6:])
	var challenge bearerChallenge
	for rest != "" {
		eq := strings.IndexByte(rest, '=')
		if eq <= 0 {
			break
		}
		key := strings.ToLower(strings.TrimSpace(rest[:eq]))
		rest = strings.TrimSpace(rest[eq+1:])
		var val string
		if strings.HasPrefix(rest, `"`) {
			rest = rest[1:]
			escaped := false
			var b strings.Builder
			i := 0
			for ; i < len(rest); i++ {
				ch := rest[i]
				if escaped {
					b.WriteByte(ch)
					escaped = false
					continue
				}
				if ch == '\\' {
					escaped = true
					continue
				}
				if ch == '"' {
					break
				}
				b.WriteByte(ch)
			}
			val = b.String()
			if i < len(rest) {
				rest = rest[i+1:]
			} else {
				rest = ""
			}
		} else {
			if comma := strings.IndexByte(rest, ','); comma >= 0 {
				val = strings.TrimSpace(rest[:comma])
				rest = rest[comma+1:]
			} else {
				val = strings.TrimSpace(rest)
				rest = ""
			}
		}
		switch key {
		case "realm":
			challenge.realm = val
		case "service":
			challenge.service = val
		case "scope":
			challenge.scope = val
		}
		rest = strings.TrimSpace(strings.TrimPrefix(rest, ","))
	}
	return challenge
}

func fetchBearerToken(ctx context.Context, client *http.Client, challenge bearerChallenge, ref repositoryRef, requestScheme string) (string, error) {
	tokenURL, err := url.Parse(challenge.realm)
	if err != nil || tokenURL.Scheme == "" || tokenURL.Host == "" {
		return "", errors.New("invalid registry auth realm")
	}
	if requestScheme == "https" && tokenURL.Scheme != "https" {
		return "", errors.New("registry auth realm must use HTTPS")
	}
	query := tokenURL.Query()
	if challenge.service != "" {
		query.Set("service", challenge.service)
	}
	scope := challenge.scope
	if scope == "" {
		scope = "repository:" + ref.Repository + ":pull"
	}
	query.Set("scope", scope)
	tokenURL.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tokenURL.String(), nil)
	if err != nil {
		return "", fmt.Errorf("build registry token request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "PocketCargo-registry-discovery")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("registry token request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read registry token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("registry token endpoint returned status %d", resp.StatusCode)
	}
	var payload struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", errors.New("invalid registry token response")
	}
	token := strings.TrimSpace(payload.Token)
	if token == "" {
		token = strings.TrimSpace(payload.AccessToken)
	}
	if token == "" {
		return "", errors.New("registry did not return an access token")
	}
	return token, nil
}

func parseNextLink(header string, current string) string {
	if strings.TrimSpace(header) == "" {
		return ""
	}
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if !strings.Contains(part, `rel="next"`) && !strings.Contains(part, "rel=next") {
			continue
		}
		start := strings.Index(part, "<")
		end := strings.Index(part, ">")
		if start < 0 || end <= start {
			continue
		}
		next := strings.TrimSpace(part[start+1 : end])
		if next == "" {
			return ""
		}
		base, err := url.Parse(current)
		if err != nil {
			return next
		}
		parsed, err := url.Parse(next)
		if err != nil {
			return ""
		}
		return base.ResolveReference(parsed).String()
	}
	return ""
}
