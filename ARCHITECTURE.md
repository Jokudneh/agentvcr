# agentvcr Architecture & Internals

This document outlines the internal design, concurrency model, and wire-protocol choices behind **agentvcr**.

---

## 1. Canonical Request Fingerprinting (`cassette/canonical.go`)

LLM SDKs frequently serialize JSON object keys in non-deterministic map order or append API keys to query strings (e.g. `?key=AIza...`). To guarantee reliable cache hits during offline replay:

1. HTTP method is uppercased and path is preserved verbatim.
2. Query strings are parsed, sensitive credential parameters (`key`, `api_key`, `apikey`, `token`) are stripped, and remaining parameters are encoded in sorted order.
3. JSON request bodies are decoded with `json.Decoder.UseNumber()` (preserving exact numeric representations without float precision loss), optional volatile keys (`--ignore-fields`) are recursively stripped, and object keys are re-serialized in deterministic lexicographic order before hashing with **SHA-256** (truncated to 24 hex chars / 96 bits).

---

## 2. FIFO Multi-Turn Replay Index (`cassette/store.go`)

AI agents often send identical requests multiple times in a single session (for example, retrying after a `429` or polling). Rather than overwriting prior recordings:

- `ReplayIndex` maps each `fingerprint -> []Entry` in chronological append order.
- A mutex-guarded cursor advances on every `Lookup(fingerprint)`, returning turn 1, then turn 2, etc.
- Passing `--loop` repeats the final entry once exhausted; default strict mode returns HTTP `404` (`X-AgentVCR-Miss: true`) so unexpected extra calls surface immediately in CI.

---

## 3. Zero-Buffering Live SSE Capture (`sse/stream.go`)

When upstream returns `Content-Type: text/event-stream`:

- `proxy.Handler` strips `Accept-Encoding` on upstream requests so recorded cassettes store readable, uncompressed UTF-8 payloads.
- `sse.TeeAndCapture` reads line-by-line until an SSE frame boundary (`\n\n` or `\r\n\r\n`), immediately writes the frame to the downstream `http.ResponseWriter`, flushes via `http.Flusher`, and records `DeltaMs` since the previous frame.
- During `replay`, `sse.Replay` either streams instantaneously (`--speed 0`) or sleeps `DeltaMs / speed` in a `select` block honoring `ctx.Done()`.

---

## 4. Redaction-Before-Disk Guarantee (`cassette/redact.go`)

Before `Writer.Append` serializes any `Entry` to JSONL:

- Sensitive headers (`Authorization`, `X-Api-Key`, `Cookie`, `Set-Cookie`, `X-Goog-Api-Key`, etc.) are replaced with `[REDACTED]`.
- Sensitive query params are replaced with `REDACTED`.
- Request bodies, response bodies, and SSE chunks are scanned with Go's linear-time RE2 regex engine to scrub embedded provider tokens (`sk-ant-...`, `sk-proj-...`, `AIza...`, `ghp_...`, `AKIA...`).

---

## 5. Thread Safety & Shutdown (`proxy/proxy.go`, `chaos/engine.go`)

- `cassette.Writer`, `cassette.ReplayIndex`, and `chaos.Engine` each guard mutable state with dedicated `sync.Mutex` locks and are verified under `go test -race`.
- `proxy.ListenAndServe` listens for `SIGINT`/`SIGTERM` via `signal.NotifyContext` and performs a bounded 5-second graceful `http.Server.Shutdown`.
