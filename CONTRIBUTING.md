# Contributing to PocketCargo

Thanks for your interest in contributing! This document describes the workflow for proposing changes.

By participating in this project, you agree to follow the [Code of Conduct](./CODE_OF_CONDUCT.md).

## Development setup

Requirements:
- Go 1.25+
- Node 20.19+ or 22.12+ (only needed for frontend dev)
- Docker (for managed instance runtime)

```bash
git clone https://github.com/pocketcargo/pocketcargo
cd pocketcargo
cp .env.example .env
# Generate POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY:
#   openssl rand -hex 32
go run ./cmd/pocketcargo init --dir ./pb_data
go run ./cmd/pocketcargo serve --dir ./pb_data
```

Frontend dev server:

```bash
cd frontend
npm install
npm run dev
```

## Workflow

1. Fork the repo and create a feature branch from `main`.
2. Make focused commits — one logical change per commit.
3. Run `go test ./...` and `go vet ./...` before pushing.
4. Open a pull request describing the change and motivation.
5. Address review feedback by pushing follow-up commits (do not force-push during review unless asked).

## Commit messages

Use Conventional Commits prefixes:

- `feat(area):` new user-facing feature
- `fix(area):` bug fix
- `refactor(area):` no functional change
- `test(area):` test only
- `docs(area):` documentation only
- `chore(area):` tooling, deps, CI

The `area` is a short module name (e.g., `frontend`, `taskexec`, `cliauth`).

## Testing

- Go unit tests: `go test ./...`
- End-to-end tests are not yet part of this repository; public CI runs the Go test suite.
- Add tests for non-trivial changes; the CI gate runs the full test suite.

## Code style

- Go: `gofmt`-clean and pass `go vet`.
- TypeScript / Svelte: 2-space indent, no trailing whitespace.
- No emojis in code or commits unless explicitly requested.
- Comments only when intent is non-obvious — well-named identifiers should explain *what*; comments explain *why*.

## Reporting bugs

Use GitHub issues. Include:
- Steps to reproduce
- Expected vs actual behavior
- Server version (`pocketcargo --version`) and OS

## Security issues

Do **not** open a public issue for security problems. See [SECURITY.md](./SECURITY.md).

## License

By submitting a contribution you agree it will be licensed under the MIT License (see [LICENSE](./LICENSE)).
