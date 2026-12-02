package buildinfo

// Set by release builds. Development binaries require an explicit release or
// local bootstrap manifest instead of silently installing a moving latest tag.
var (
	Version = "dev"
	Commit  = "unknown"
	Date    = "unknown"
)
