# Contributing to agentvcr

Thank you for contributing to **agentvcr**! This project prioritizes clean, idiomatic, zero-dependency Go engineering.

---

## Local Setup

Requires **Go `>= 1.24`** (or `>= 1.23`).

```bash
git clone https://github.com/Jokudneh/agentvcr.git
cd agentvcr
go vet ./...
go test -v ./...
go test -race ./...
```

---

## Engineering Standards

1. **Zero External Dependencies:** Keep `go.mod` strictly free of third-party `require` dependencies. Use the Go standard library.
2. **Race-Free Concurrency:** All stateful components (`cassette.Writer`, `cassette.ReplayIndex`, `chaos.Engine`) must pass `go test -race ./...`.
3. **Never Persist Secrets:** Any new capture surface (headers, URLs, trailers, WebSockets) must pass through `cassette.RedactHeaders` / `cassette.RedactSecrets` before hitting disk.
4. **Context Cancellation:** Any blocking wait (latency injection, SSE pacing, upstream HTTP calls) must honor `ctx.Done()` to prevent goroutine leaks.
5. **Real Tests for Every Change:** Include unit tests and, for proxy/transport changes, real `httptest.NewServer` integration tests.

---

## Commit Conventions

Use [Conventional Commits](https://www.conventionalcommits.org/):
- `feat:` — new proxy capability, chaos fault, exporter, or CLI command
- `fix:` — bug fix or edge-case correction
- `test:` — unit, integration, or benchmark additions
- `docs:` — documentation and architecture updates
- `ci:` / `chore:` — workflows, build targets, maintenance

---

## Pull Request Checklist

- [ ] `go vet ./...` passes with zero warnings
- [ ] `go test -v ./...` passes (all packages green)
- [ ] `go.mod` still has zero external dependencies
- [ ] Any new cassette or redaction logic includes regression tests
- [ ] `README.md` / `CHANGELOG.md` updated for user-facing flags or schema changes
