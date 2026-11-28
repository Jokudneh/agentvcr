<p align="center">
  <img src="./assets/banner.svg" alt="agentvcr — SSE Flight Recorder, Offline Replay Proxy & Chaos Injector for LLM APIs" width="100%" />
</p>

<p align="center">
  <a href="https://github.com/Jokudneh/agentvcr/actions/workflows/ci.yml"><img src="https://github.com/Jokudneh/agentvcr/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/Jokudneh/agentvcr/actions/workflows/codeql.yml"><img src="https://github.com/Jokudneh/agentvcr/actions/workflows/codeql.yml/badge.svg" alt="CodeQL" /></a>
  <img src="https://img.shields.io/badge/Go-1.24%2B-00ADD8?style=flat&logo=go&logoColor=white" alt="Go 1.24+" />
  <img src="https://img.shields.io/badge/external_deps-0-38BDF8?style=flat" alt="Zero External Dependencies" />
  <a href="./LICENSE"><img src="https://img.shields.io/badge/license-MIT-64748B?style=flat" alt="MIT License" /></a>
</p>

<p align="center">
  <strong>Deterministic Server-Sent Events (SSE) flight recorder, offline replay proxy, and chaos fault injector for LLM &amp; AI agent HTTP APIs.</strong><br />
  Record live OpenAI, Anthropic, Gemini, or Ollama sessions into commit-safe JSONL cassettes, replay streaming responses offline in <strong>~5 µs</strong> (\$0 cost), inject <code>429</code>/torn-SSE faults on demand, and diff runs in CI.
</p>

<p align="center">
  <a href="#quick-start">Quick Start</a> ·
  <a href="#architecture">Architecture</a> ·
  <a href="#cli-reference">CLI Reference</a> ·
  <a href="#chaos-fault-injection">Chaos Engine</a> ·
  <a href="#ci-regression-diffing">CI Diffing</a> ·
  <a href="#programmatic-go-sdk">Go SDK</a> ·
  <a href="#benchmarks">Benchmarks</a> ·
  <a href="./ARCHITECTURE.md">Internals</a> ·
  <a href="./CONTRIBUTING.md">Contributing</a>
</p>

---

## Why agentvcr?

Testing AI agents against live LLM endpoints is slow, flaky, and burns real money on every CI run — and almost nobody tests whether their agent survives an HTTP `429 Rate Limit`, a `503` spike, or an SSE stream severed mid-JSON.

**agentvcr** solves this transparently at the HTTP/SSE transport layer. Point `OPENAI_BASE_URL`, `ANTHROPIC_BASE_URL`, or any custom HTTP client at `http://127.0.0.1:8787` — **zero SDK modifications, zero external dependencies, single static Go binary.**

```text
[agentvcr] RECORD     200 POST /v1/chat/completions (412ms sse=4 model=gpt-5) fp=7f3a9d20c4
[agentvcr] REPLAY     200 POST /v1/chat/completions (0ms sse=4 model=gpt-5) fp=7f3a9d20c4
[agentvcr] CHAOS:rate_limit_429 429 POST /v1/chat/completions (0ms model=gpt-5) fp=7f3a9d20c4
```

---

## Architecture

```mermaid
flowchart LR
    Agent["AI Agent / SDK (OpenAI, Anthropic, Gemini, Ollama)"] -->|"HTTP / SSE"| Proxy["agentvcr Proxy (:8787)"]
    Proxy -->|"record mode"| Upstream["Live LLM API"]
    Proxy -.->|"redacted JSONL + delta_ms"| Cassette["cassette.jsonl"]
    Cassette -.->|"FIFO ReplayIndex (~5us)"| Proxy
    Chaos["Seeded Chaos Engine (429 / 503 / Torn SSE / Corrupt JSON)"] -.-> Proxy
    Cassette -.-> Inspect["inspect / diff / cost estimator"]
```

### Engineering Guarantees

* **Zero External Dependencies:** Built strictly on the Go 1.24 standard library (`net/http`, `bufio`, `crypto/sha256`, `encoding/json`, `math/rand/v2`, `sync`).
* **Real-Time SSE Frame Capture (`sse/`):** Tees every `\n\n`-delimited SSE frame live to the caller via `http.Flusher` while recording exact per-frame `delta_ms` offsets.
* **Canonical Request Fingerprinting (`cassette/`):** Computes deterministic SHA-256 keys over recursively sorted JSON keys and normalized query strings (`?key=` stripped), with optional `--ignore-fields`. Repeated identical prompts replay in exact FIFO sequence order.
* **Commit-Safe Automatic Redaction:** Scrubs `Authorization`, `X-Api-Key`, `Cookie`, `?key=...`, and embedded provider tokens (`sk-ant-...`, `sk-proj-...`, `AIza...`, `ghp_...`, `AKIA...`) before writing to disk.
* **Multi-Provider Token & Cost Accounting (`cost/`):** Extracts token usage from OpenAI, Anthropic, and Gemini JSON/SSE streams and estimates USD cost deltas across runs.

---

## Quick Start

### Build & Verify

```bash
git clone https://github.com/Jokudneh/agentvcr.git
cd agentvcr
go vet ./...
go test -v ./...
go build -o bin/agentvcr ./cmd/agentvcr
```

### Try Immediately With the Bundled Example Cassette

```bash
./bin/agentvcr inspect examples/sample_run.jsonl
./bin/agentvcr replay --cassette examples/sample_run.jsonl --listen 127.0.0.1:8787
```

---

## CLI Reference

### `agentvcr record`
Proxy live HTTP/SSE requests to an upstream LLM provider and record commit-safe JSONL cassettes.

```bash
./bin/agentvcr record \
  --upstream https://api.openai.com \
  --listen 127.0.0.1:8787 \
  --cassette run_baseline.jsonl \
  --overwrite
```

Point any SDK at the proxy without touching application code:

```bash
# OpenAI SDK
OPENAI_BASE_URL=http://127.0.0.1:8787/v1 ./my-agent

# Anthropic SDK
ANTHROPIC_BASE_URL=http://127.0.0.1:8787 ./my-agent
```

### `agentvcr replay`
Serve recorded JSON and SSE responses completely offline with optional timing control and chaos injection.

```bash
# Instant CI replay (~5us per SSE response, $0 cost)
./bin/agentvcr replay --cassette run_baseline.jsonl --speed 0

# Real-time 1x recorded token pacing
./bin/agentvcr replay --cassette run_baseline.jsonl --speed 1.0

# 5x fast-forward streaming with looping on repeated prompts
./bin/agentvcr replay --cassette run_baseline.jsonl --speed 5.0 --loop
```

### `agentvcr inspect`
Print a tabular or JSON summary of calls, models, SSE chunk counts, latencies, token usage, and estimated USD cost.

```bash
./bin/agentvcr inspect examples/sample_run.jsonl
./bin/agentvcr inspect examples/sample_run.jsonl --json
```

### `agentvcr diff`
Compare a baseline run against a candidate run to detect prompt drift, model changes, HTTP status regressions, response/stream divergence, latency deltas, token deltas, and cost deltas.

```bash
./bin/agentvcr diff baseline.jsonl candidate.jsonl --fail-on-drift
./bin/agentvcr diff baseline.jsonl candidate.jsonl --json
```

---

## Chaos Fault Injection

Chaos flags work in **both `replay` and `record` modes** and support deterministic seeds (`--chaos-seed`) so failure tests are 100% reproducible in CI:

```bash
./bin/agentvcr replay \
  --cassette run_baseline.jsonl \
  --chaos-seed 42 \
  --chaos-429 0.20 \
  --chaos-503 0.05 \
  --chaos-truncate-sse 0.15 \
  --chaos-corrupt-json 0.05 \
  --chaos-latency 250ms
```

| Flag | Effect | Response Header |
| --- | --- | --- |
| `--chaos-429 <0..1>` | Injects HTTP `429 Too Many Requests` + `Retry-After: 1` | `X-AgentVCR-Chaos: rate_limit_429` |
| `--chaos-503 <0..1>` | Injects HTTP `503 Service Unavailable` | `X-AgentVCR-Chaos: server_error_503` |
| `--chaos-truncate-sse <0..1>` | Aborts SSE stream mid-frame right inside JSON payload | `X-AgentVCR-Chaos: truncate_sse` |
| `--chaos-corrupt-json <0..1>` | Returns truncated/invalid JSON body | `X-AgentVCR-Chaos: corrupt_json` |
| `--chaos-latency <duration>` | Adds context-cancellable latency to every request | — |
| `--chaos-seed <uint64>` | Fixes PRNG seed for deterministic CI fault sequences | — |

---

## CI Regression Diffing

Use `agentvcr diff --fail-on-drift` in GitHub Actions to fail pull requests when an agent refactor changes its prompts, models, or tool-call sequence unexpectedly:

```yaml
- name: Check for agent prompt or response drift
  run: ./bin/agentvcr diff testdata/baseline.jsonl testdata/pr_run.jsonl --fail-on-drift
```

---

## Programmatic Go SDK

Embed `agentvcr` directly inside `go test` suites via `httptest.NewServer` — no external processes required:

```go
entries, err := cassette.LoadAll("examples/sample_run.jsonl")
if err != nil {
	t.Fatal(err)
}

chaosEngine, _ := chaos.New(chaos.Config{
	Seed:            42,
	TruncateSSERate: 0.10,
})

handler, _ := proxy.NewHandler(proxy.Options{
	Mode:        proxy.ModeReplay,
	ReplayIndex: cassette.NewReplayIndex(entries, false),
	ReplaySpeed: 0,
	Chaos:       chaosEngine,
})

srv := httptest.NewServer(handler)
defer srv.Close()
// Point your LLM client base URL to srv.URL
```

---

## Benchmarks

Reproducible benchmarks (`go test -bench=. -benchmem ./...` on `go1.24.4`, `windows/amd64`, Intel i7-14700K):

| Benchmark | Latency | Memory | Allocs |
| --- | ---: | ---: | ---: |
| `BenchmarkCanonicalFingerprint` | `4.10 µs/op` (~244k req/s) | `4,534 B/op` | `85` |
| `BenchmarkReplaySSE` (3-chunk SSE E2E) | `5.06 µs/op` (~197k streams/s) | `10,316 B/op` | `88` |

---

## Package Layout

```text
agentvcr/
├── .github/
│   ├── ISSUE_TEMPLATE/
│   │   ├── bug_report.md
│   │   └── feature_request.md
│   ├── PULL_REQUEST_TEMPLATE.md
│   ├── CODEOWNERS
│   ├── dependabot.yml
│   ├── release.yml
│   └── workflows/
│       ├── ci.yml              # Go 1.23 & 1.24 matrix (vet, test -race, build)
│       └── codeql.yml          # Go CodeQL security-extended analysis
├── assets/
│   ├── banner.svg              # Native 900x240 vector hero header
│   └── logo.svg                # Matching 128x128 vector cassette emblem
├── cassette/                   # JSONL schema, canonical SHA-256 hashing, redaction, FIFO store
├── sse/                        # Live SSE TeeAndCapture, paced/truncated Replay, usage parser
├── chaos/                      # Seeded 429, 503, torn-SSE, corrupt-JSON & latency injector
├── cost/                       # Offline per-1M-token USD cost estimator across major models
├── proxy/                      # Transparent HTTP/SSE reverse proxy + E2E httptest suite
├── diff/                       # Prompt, status, response, latency, token & cost drift engine
├── cmd/agentvcr/               # CLI (record, replay, inspect, diff, version) + CLI tests
├── examples/
│   └── sample_run.jsonl        # Ready-to-inspect & replay sample cassette
├── ARCHITECTURE.md
├── CHANGELOG.md
├── CODE_OF_CONDUCT.md
├── CONTRIBUTING.md
├── LICENSE
├── Makefile
├── SECURITY.md
└── go.mod
```

---

## Roadmap

- [x] **v0.1** — Zero-dependency HTTP/SSE record & offline replay proxy, canonical SHA-256 fingerprinting, automatic secret redaction, seeded chaos engine, token/cost estimator, and `diff --fail-on-drift` CI gate.
- [ ] **v0.2** — Fuzzy/template request matching rules (regex/JSONPath matchers for dynamic timestamps or tool call IDs).
- [ ] **v0.3** — WebSocket realtime API recording and replay (`wss://` OpenAI Realtime / Gemini Live).
- [ ] **v0.4** — Interactive terminal cassette explorer (`agentvcr tui`).

---

## Contributing & Security

- See [CONTRIBUTING.md](./CONTRIBUTING.md) for local setup, zero-dependency rules, and PR verification steps.
- See [ARCHITECTURE.md](./ARCHITECTURE.md) for wire-protocol, concurrency, and canonicalization internals.
- See [SECURITY.md](./SECURITY.md) to report redaction bypasses or security issues privately.

## License

Released under the [MIT License](./LICENSE).
