# Changelog

All notable changes to PocketCargo are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

No public release has been published yet. The first merged release is in
preparation.

### Added

- Single-user control plane for managing Linux hosts and PocketBase instances.
- Ordinary-user Rootless host preparation and attachment, including local and
  SSH workflows.
- DigitalOcean host provisioning with a Rootless first-boot bootstrap.
- Custom PocketBase application image catalog and release-time image pinning.
- Instance lifecycle, deployment versioning, rollback, and retention.
- Manual, daily, final, and streaming backup and restore workflows.
- Standalone static UI distribution with runtime API configuration.

### Fixed

- Completed `manual` and `final_on_stop` backups can be restored through the
  API and UI, not only `daily_full` backups.
- `final_on_stop` restores require their storage snapshot and archive.
- Backup cleanup removes every upload attempt for a requested backup, including
  attempts whose completion report was lost before a retry succeeded.
- Instance preflight warning messages are emitted in English.
