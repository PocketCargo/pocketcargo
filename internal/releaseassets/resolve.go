package releaseassets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/settings"
)

type Options struct {
	Version        string
	ManifestSource string
	ManifestSHA256 string
	CacheDir       string
	Client         *http.Client
}

type Resolved struct {
	Manifest     Manifest
	Binary       string
	Docker       string
	Rootless     string
	ToolsArchive *domain.BootstrapArtifact
}

func FromEnvironment(defaultVersion string) Options {
	version := strings.TrimSpace(settings.Get(settings.KeyReleaseBootstrapRelease))
	if version == "" {
		version = defaultVersion
	}
	return Options{
		Version:        version,
		ManifestSource: strings.TrimSpace(settings.Get(settings.KeyReleaseManifest)),
		ManifestSHA256: strings.TrimSpace(settings.Get(settings.KeyReleaseManifestSHA256)),
		CacheDir:       strings.TrimSpace(settings.Get(settings.KeyReleaseCacheDir)),
	}
}

func (o Options) client() *http.Client {
	client := http.Client{Timeout: 15 * time.Minute}
	if o.Client != nil {
		client = *o.Client
		if client.Timeout == 0 {
			client.Timeout = 15 * time.Minute
		}
	}
	previous := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 6 {
			return errors.New("too many asset redirects")
		}
		if err := ValidateURL(req.URL.String()); err != nil {
			return err
		}
		if previous != nil {
			return previous(req, via)
		}
		return nil
	}
	return &client
}

func (o Options) Read(ctx context.Context) (Manifest, error) {
	var m Manifest
	if err := ctx.Err(); err != nil {
		return m, err
	}
	expected := ""
	if o.Version != "" && o.Version != "dev" {
		var err error
		expected, err = CanonicalVersion(o.Version)
		if err != nil {
			return m, err
		}
	}
	source := o.ManifestSource
	if source == "" {
		if expected == "" {
			return m, errors.New("development builds require --release, a release manifest, or POCKETCARGO_PROVIDER_BOOTSTRAP_MANIFEST")
		}
		var err error
		source, err = ManifestURL(DefaultReleaseBase, expected)
		if err != nil {
			return m, err
		}
	}
	var payload []byte
	var err error
	if strings.HasPrefix(source, "https://") {
		var body io.ReadCloser
		body, err = o.fetch(ctx, source)
		if err != nil {
			return m, fmt.Errorf("fetch installation manifest: %w", err)
		}
		defer body.Close()
		payload, err = io.ReadAll(io.LimitReader(body, 65537))
	} else {
		if strings.Contains(source, "://") {
			return m, errors.New("manifest source must be a local file or HTTPS URL")
		}
		var file *os.File
		file, err = os.Open(source)
		if err == nil {
			defer file.Close()
			payload, err = io.ReadAll(io.LimitReader(file, 65537))
		}
	}
	if err != nil {
		return m, errors.New("cannot read installation manifest")
	}
	if len(payload) > 65536 {
		return m, errors.New("installation manifest exceeds 64 KiB")
	}
	if o.ManifestSHA256 != "" {
		if !digestPattern.MatchString(o.ManifestSHA256) {
			return m, errors.New("invalid manifest SHA256")
		}
		digest := sha256.Sum256(payload)
		if hex.EncodeToString(digest[:]) != o.ManifestSHA256 {
			return m, errors.New("installation manifest SHA256 mismatch")
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&m); err != nil {
		return m, errors.New("invalid installation manifest JSON")
	}
	if err = decoder.Decode(new(any)); err != io.EOF {
		return m, errors.New("installation manifest must contain one JSON object")
	}
	return m, m.Validate(expected)
}

func (o Options) fetch(ctx context.Context, raw string) (io.ReadCloser, error) {
	if err := ValidateURL(raw); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, errors.New("invalid release download request")
	}
	req.Header.Set("User-Agent", "PocketCargo-release-installer")
	response, err := o.client().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("release HTTPS request failed")
	}
	if response.StatusCode != 200 {
		response.Body.Close()
		return nil, fmt.Errorf("HTTP %d; release assets must be anonymously accessible (or use verified local bootstrap files)", response.StatusCode)
	}
	return response.Body, nil
}

func (o Options) root() (string, error) {
	root := o.CacheDir
	if root == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(base, "pocketcargo", "releases")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	for p := root; p != "/" && p != "."; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("release cache must not contain symlink parents")
		}
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	return root, nil
}

const maxAssetSize int64 = 2 << 30

func (o Options) Download(ctx context.Context, asset Download) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := ValidateDownload(asset); err != nil {
		return "", err
	}
	root, err := o.root()
	if err != nil {
		return "", err
	}
	target := filepath.Join(root, asset.SHA256)
	if info, err := os.Lstat(target); err == nil {
		if !info.Mode().IsRegular() {
			return "", errors.New("cached release asset must be a regular file")
		}
		file, err := os.Open(target)
		if err != nil {
			return "", err
		}
		hash := sha256.New()
		n, readErr := io.Copy(hash, io.LimitReader(file, maxAssetSize+1))
		file.Close()
		if readErr == nil && n > 0 && n <= maxAssetSize && hex.EncodeToString(hash.Sum(nil)) == asset.SHA256 {
			return target, nil
		}
		// A corrupt cache entry is never used. Replace it only with verified bytes.
	}
	body, err := o.fetch(ctx, asset.URL)
	if err != nil {
		return "", err
	}
	defer body.Close()
	file, err := os.CreateTemp(root, ".download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	digest := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(file, digest), io.LimitReader(body, maxAssetSize+1))
	closeErr := file.Close()
	if copyErr != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("release asset download failed")
	}
	if closeErr != nil {
		return "", closeErr
	}
	if n < 1 || n > maxAssetSize {
		return "", errors.New("release asset exceeds size limit or is empty")
	}
	if hex.EncodeToString(digest.Sum(nil)) != asset.SHA256 {
		return "", errors.New("release asset SHA256 mismatch")
	}
	if err = os.Rename(file.Name(), target); err != nil {
		return "", err
	}
	return target, nil
}

// Resolve materializes the immutable manifest into the local-file contract used
// by provider bootstrap. Local host init does not need another control binary.
func (o Options) Resolve(ctx context.Context, includeBinary bool) (Resolved, error) {
	var result Resolved
	manifest, err := o.Read(ctx)
	if err != nil {
		return result, err
	}
	result.Manifest = manifest
	if includeBinary {
		result.Binary, err = o.Download(ctx, manifest.Binary)
		if err != nil {
			return result, fmt.Errorf("bootstrap binary: %w", err)
		}
	}
	result.Docker, err = o.Download(ctx, manifest.Docker)
	if err != nil {
		return result, fmt.Errorf("Docker bundle: %w", err)
	}
	result.Rootless, err = o.Download(ctx, manifest.Rootless)
	if err != nil {
		return result, fmt.Errorf("rootless bundle: %w", err)
	}
	if manifest.ToolsArchive != nil {
		file, err := o.Download(ctx, *manifest.ToolsArchive)
		if err != nil {
			return result, fmt.Errorf("tools archive: %w", err)
		}
		result.ToolsArchive = &domain.BootstrapArtifact{Path: file, SHA256: manifest.ToolsArchive.SHA256, URL: manifest.ToolsArchive.URL}
	}
	return result, nil
}
