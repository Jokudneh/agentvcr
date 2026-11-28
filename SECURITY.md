# Security Policy

## Supported Versions

| Version | Supported |
| --- | --- |
| `0.2.x` | ✅ Supported |
| `0.1.x` | ⚠️ Upgrade to `0.2.x` |

---

## Reporting a Vulnerability

If you discover a security issue in **agentvcr** — such as:

- Secret or credential leakage into recorded JSONL cassette files
- Unbounded memory allocation or request smuggling in the HTTP/SSE proxy
- Path traversal or unsafe file-handling issues in cassette I/O

**Please do not open a public GitHub issue.**

Report it privately via **GitHub Security Advisories** (**Security** tab → **Advisories** → **Report a vulnerability**) with a minimal reproduction and affected version. We aim to acknowledge reports within **48 hours**.

---

## Operational Security Notes

- Always inspect recorded cassettes before committing them to public repositories if your prompts contain proprietary business data or non-standard secret formats.
- By default, `agentvcr` binds to loopback (`127.0.0.1:8787`). Avoid binding to `0.0.0.0` on untrusted networks without authentication or TLS termination.
