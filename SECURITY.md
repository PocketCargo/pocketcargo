# Security Policy

## Supported versions

The latest minor release line receives security fixes. Older lines may receive critical fixes at the maintainers' discretion.

## Reporting a vulnerability

Please report security issues privately. Do **not** open public GitHub issues.

- Email: `security@pocketcargo.app`
- Or use GitHub's [private vulnerability reporting](https://docs.github.com/en/code-security/security-advisories/guidance-on-reporting-and-writing-information-about-vulnerabilities/privately-reporting-a-security-vulnerability) on this repository.

Please include:
- A description of the issue and its impact
- Steps to reproduce
- Affected version(s)
- Suggested fix or mitigation if known

## Response timeline

- Initial acknowledgement: within 3 business days
- Triage and severity assessment: within 7 business days
- Fix release for critical issues: within 30 days where feasible

We will coordinate disclosure timing with the reporter and credit the reporter in the release notes unless anonymity is requested.

## Hardening guidance

Operators are strongly encouraged to:
- Set `POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY` to a 32-byte hex value (`openssl rand -hex 32`)
- Set `POCKETCARGO_BACKUP_AGENT_HMAC_SECRET` when enabling the backup-agent runtime; the server refuses to start the backup-agent routes without it
- Restrict `pb_data/` and `.env` to the service user (mode 0600)
- Run the server behind a reverse proxy with TLS termination
- Enable SSH-key-only auth on managed hosts; password bootstrap should be a one-time path
