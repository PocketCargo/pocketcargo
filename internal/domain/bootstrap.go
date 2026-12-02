package domain

// BootstrapArtifact describes a controller-local, checksum-pinned installation
// asset. Paths are installation configuration, never accepted from the host API.
type BootstrapArtifact struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	// URL is optional and only used to recover a digest-named release cache entry.
	URL string `json:"url,omitempty"`
}

// ProviderBootstrapSpec is snapshotted before creating a paid resource. A tools
// archive is useful before registry publication; otherwise ToolsImage must be
// a publicly pullable registry digest.
type ProviderBootstrapSpec struct {
	Version      int                `json:"version"`
	Architecture string             `json:"architecture"`
	Owner        string             `json:"owner"`
	Binary       BootstrapArtifact  `json:"binary"`
	Docker       BootstrapArtifact  `json:"docker"`
	Rootless     BootstrapArtifact  `json:"rootless"`
	ToolsImage   string             `json:"tools_image"`
	ToolsArchive *BootstrapArtifact `json:"tools_archive,omitempty"`
}
