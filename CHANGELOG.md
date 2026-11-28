# Changelog

All notable changes to **agentvcr** will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.2.0] - 2026-11-29

### Added
- CLI integration test suite (`cmd/agentvcr/main_test.go`) verifying `inspect` and `diff --fail-on-drift` exit codes.
- Native 900x240 vector SVG banner (`assets/banner.svg`) and matching 128x128 emblem (`assets/logo.svg`).
- Full contributor documentation (`ARCHITECTURE.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CODE_OF_CONDUCT.md`) and GitHub Actions CI, CodeQL, and Dependabot automation.

## [0.1.0] - 2026-11-29

### Added
- Zero-dependency Go HTTP/SSE reverse proxy supporting `record`, `replay`, and `passthrough` modes.
- Real-time SSE frame capture (`sse.TeeAndCapture`) preserving exact inter-frame `delta_ms`, plus instant/scaled replay and mid-frame truncation.
- Deterministic canonical SHA-256 request fingerprinting (`cassette.Fingerprint`) with sorted JSON keys, query credential stripping, `--ignore-fields`, and FIFO multi-turn `ReplayIndex`.
- Automatic commit-safe redaction for sensitive headers, query parameters, and embedded provider tokens.
- Seeded chaos fault injector (`chaos.Engine`) supporting HTTP `429` (`Retry-After`), HTTP `503`, torn SSE streams, malformed JSON, and context-cancellable latency injection.
- Multi-provider token usage extraction (OpenAI, Anthropic, Gemini) and offline USD cost estimation (`cost/`).
- Cassette diff engine (`diff.Compare`) with `--fail-on-drift` CI exit code support.
- CLI subcommands (`record`, `replay`, `inspect`, `diff`, `version`), bundled `examples/sample_run.jsonl`, unit + `httptest` E2E tests, and microbenchmarks.
