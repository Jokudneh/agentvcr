package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"agentvcr/cassette"
	"agentvcr/chaos"
	"agentvcr/sse"
)

// Mode selects how the proxy handles incoming LLM API requests.
type Mode string

const (
	ModeRecord      Mode = "record"
	ModeReplay      Mode = "replay"
	ModePassthrough Mode = "passthrough"
)

const defaultMaxBodyBytes = 16 * 1024 * 1024

var hopByHopHeaders = map[string]struct{}{
	"connection":          {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"te":                  {},
	"trailers":            {},
	"transfer-encoding":   {},
	"upgrade":             {},
}

// Event describes a completed proxy interaction for terminal telemetry or logging hooks.
type Event struct {
	Mode        Mode
	Method      string
	Path        string
	Model       string
	StatusCode  int
	IsSSE       bool
	Chunks      int
	LatencyMs   int64
	Fingerprint string
	ChaosAction chaos.Action
	CacheMiss   bool
	Usage       *cassette.UsageStats
}

// Options configures a Handler instance.
type Options struct {
	Mode         Mode
	UpstreamURL  string
	Writer       *cassette.Writer
	ReplayIndex  *cassette.ReplayIndex
	ReplaySpeed  float64 // 0 = instant, 1.0 = real-time, 2.0 = 2x faster
	Chaos        *chaos.Engine
	IgnoreFields []string
	MaxBodyBytes int64
	HTTPClient   *http.Client
	OnEvent      func(Event)
}

// Handler implements http.Handler as a transparent HTTP/SSE recorder, replayer, and chaos proxy.
type Handler struct {
	opts     Options
	upstream *url.URL
	client   *http.Client
}

// NewHandler validates opts and returns a ready-to-serve HTTP/SSE proxy Handler.
func NewHandler(opts Options) (*Handler, error) {
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = defaultMaxBodyBytes
	}
	if opts.ReplaySpeed < 0 {
		return nil, errors.New("replay speed must be >= 0")
	}

	var parsedUpstream *url.URL
	if opts.Mode == ModeRecord || opts.Mode == ModePassthrough {
		if strings.TrimSpace(opts.UpstreamURL) == "" {
			return nil, fmt.Errorf("upstream URL is required in %s mode", opts.Mode)
		}
		u, err := url.Parse(opts.UpstreamURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("invalid upstream URL %q", opts.UpstreamURL)
		}
		parsedUpstream = u
	}

	if opts.Mode == ModeRecord && opts.Writer == nil {
		return nil, errors.New("cassette writer is required in record mode")
	}
	if opts.Mode == ModeReplay && opts.ReplayIndex == nil {
		return nil, errors.New("replay index is required in replay mode")
	}

	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{
			// Do not impose a short overall timeout so long SSE token streams complete cleanly.
			Transport: &http.Transport{
				MaxIdleConns:          64,
				IdleConnTimeout:       90 * time.Second,
				ResponseHeaderTimeout: 120 * time.Second,
			},
		}
	}

	return &Handler{
		opts:     opts,
		upstream: parsedUpstream,
		client:   client,
	}, nil
}

// ServeHTTP processes an incoming HTTP/SSE request according to the configured Mode and chaos engine.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	reqBody, err := readLimitedBody(r.Body, h.opts.MaxBodyBytes)
	_ = r.Body.Close()
	if err != nil {
		http.Error(w, fmt.Sprintf("agentvcr: failed to read request body: %v", err), http.StatusRequestEntityTooLarge)
		return
	}

	fp := cassette.Fingerprint(r.Method, r.URL.Path, r.URL.RawQuery, reqBody, h.opts.IgnoreFields)
	model := cassette.ExtractModel(reqBody)

	w.Header().Set("X-AgentVCR-Mode", string(h.opts.Mode))
	w.Header().Set("X-AgentVCR-Fingerprint", fp)

	if err := h.opts.Chaos.ApplyLatency(r.Context()); err != nil {
		return
	}

	if action := h.opts.Chaos.DecidePreRequest(); action != chaos.ActionNone {
		chaos.WriteFaultResponse(w, action)
		status := http.StatusTooManyRequests
		if action == chaos.ActionServerError {
			status = http.StatusServiceUnavailable
		}
		h.emit(Event{
			Mode:        h.opts.Mode,
			Method:      r.Method,
			Path:        r.URL.Path,
			Model:       model,
			StatusCode:  status,
			LatencyMs:   time.Since(start).Milliseconds(),
			Fingerprint: fp,
			ChaosAction: action,
		})
		return
	}

	switch h.opts.Mode {
	case ModeReplay:
		h.serveReplay(w, r, fp, model, start)
	case ModeRecord, ModePassthrough:
		h.serveUpstream(w, r, reqBody, fp, model, start)
	default:
		http.Error(w, "agentvcr: unsupported proxy mode", http.StatusInternalServerError)
	}
}

func (h *Handler) serveReplay(w http.ResponseWriter, r *http.Request, fp, model string, start time.Time) {
	entry, err := h.opts.ReplayIndex.Lookup(fp)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-AgentVCR-Miss", "true")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{
				"type":        "cassette_miss",
				"message":     err.Error(),
				"method":      r.Method,
				"path":        r.URL.Path,
				"fingerprint": fp,
			},
		})
		h.emit(Event{
			Mode:        h.opts.Mode,
			Method:      r.Method,
			Path:        r.URL.Path,
			Model:       model,
			StatusCode:  http.StatusNotFound,
			LatencyMs:   time.Since(start).Milliseconds(),
			Fingerprint: fp,
			CacheMiss:   true,
		})
		return
	}

	respFault := h.opts.Chaos.DecideResponseFault(entry.Response.IsSSE)
	if respFault == chaos.ActionCorruptJSON {
		chaos.WriteFaultResponse(w, respFault)
		h.emit(Event{
			Mode:        h.opts.Mode,
			Method:      r.Method,
			Path:        r.URL.Path,
			Model:       firstNonEmpty(model, entry.Request.Model),
			StatusCode:  http.StatusOK,
			LatencyMs:   time.Since(start).Milliseconds(),
			Fingerprint: fp,
			ChaosAction: respFault,
		})
		return
	}

	copyResponseHeaders(w.Header(), entry.Response.Headers)
	if respFault != chaos.ActionNone {
		w.Header().Set("X-AgentVCR-Chaos", string(respFault))
	}
	if entry.Response.IsSSE {
		w.Header().Del("Content-Length")
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		w.WriteHeader(entry.Response.StatusCode)

		truncateAt := 0
		if respFault == chaos.ActionTruncateSSE && len(entry.Response.Chunks) > 0 {
			truncateAt = (len(entry.Response.Chunks) + 1) / 2
		}
		_ = sse.Replay(r.Context(), w, entry.Response.Chunks, h.opts.ReplaySpeed, truncateAt)
	} else {
		w.Header().Del("Content-Length")
		w.WriteHeader(entry.Response.StatusCode)
		_, _ = io.WriteString(w, entry.Response.Body)
	}

	h.emit(Event{
		Mode:        h.opts.Mode,
		Method:      r.Method,
		Path:        r.URL.Path,
		Model:       firstNonEmpty(model, entry.Request.Model),
		StatusCode:  entry.Response.StatusCode,
		IsSSE:       entry.Response.IsSSE,
		Chunks:      len(entry.Response.Chunks),
		LatencyMs:   time.Since(start).Milliseconds(),
		Fingerprint: fp,
		ChaosAction: respFault,
		Usage:       entry.Usage,
	})
}

func (h *Handler) serveUpstream(
	w http.ResponseWriter,
	r *http.Request,
	reqBody []byte,
	fp, model string,
	start time.Time,
) {
	targetURL := *h.upstream
	targetURL.Path = joinPaths(h.upstream.Path, r.URL.Path)
	targetURL.RawQuery = r.URL.RawQuery

	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL.String(), bytes.NewReader(reqBody))
	if err != nil {
		http.Error(w, fmt.Sprintf("agentvcr: build upstream request: %v", err), http.StatusBadGateway)
		return
	}
	copyRequestHeaders(upReq.Header, r.Header)
	// Request uncompressed upstream payloads so recorded cassettes store readable UTF-8 JSON/SSE.
	upReq.Header.Del("Accept-Encoding")
	upReq.Host = h.upstream.Host

	resp, err := h.client.Do(upReq)
	if err != nil {
		http.Error(w, fmt.Sprintf("agentvcr: upstream request failed: %v", err), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	isSSE := sse.IsEventStream(resp.Header.Get("Content-Type"))
	respFault := h.opts.Chaos.DecideResponseFault(isSSE)

	if respFault == chaos.ActionCorruptJSON {
		chaos.WriteFaultResponse(w, respFault)
		h.emit(Event{
			Mode:        h.opts.Mode,
			Method:      r.Method,
			Path:        r.URL.Path,
			Model:       model,
			StatusCode:  http.StatusOK,
			LatencyMs:   time.Since(start).Milliseconds(),
			Fingerprint: fp,
			ChaosAction: respFault,
		})
		return
	}

	copyResponseHeaders(w.Header(), resp.Header)
	if respFault != chaos.ActionNone {
		w.Header().Set("X-AgentVCR-Chaos", string(respFault))
	}

	var (
		capturedBody   string
		capturedChunks []cassette.SSEChunk
		usage          *cassette.UsageStats
	)

	if isSSE {
		w.Header().Del("Content-Length")
		w.WriteHeader(resp.StatusCode)

		if respFault == chaos.ActionTruncateSSE {
			// Capture into buffer first, then emit truncated stream.
			var sink bytes.Buffer
			chunks, _ := sse.TeeAndCapture(r.Context(), resp.Body, &sink)
			capturedChunks = chunks
			truncateAt := (len(chunks) + 1) / 2
			_ = sse.Replay(r.Context(), w, chunks, 0, truncateAt)
		} else {
			chunks, _ := sse.TeeAndCapture(r.Context(), resp.Body, w)
			capturedChunks = chunks
		}
		usage = sse.ExtractUsageFromSSE(capturedChunks)
	} else {
		bodyBytes, readErr := readLimitedBody(resp.Body, h.opts.MaxBodyBytes)
		if readErr != nil {
			http.Error(w, fmt.Sprintf("agentvcr: read upstream body: %v", readErr), http.StatusBadGateway)
			return
		}
		w.Header().Del("Content-Length")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(bodyBytes)

		capturedBody = cassette.RedactSecrets(string(bodyBytes))
		usage = sse.ExtractUsageFromJSON(bodyBytes)
	}

	latencyMs := time.Since(start).Milliseconds()

	if h.opts.Mode == ModeRecord && h.opts.Writer != nil {
		entry := cassette.Entry{
			Timestamp:   time.Now().UTC(),
			Fingerprint: fp,
			LatencyMs:   latencyMs,
			Usage:       usage,
			Request: cassette.RequestRecord{
				Method:  r.Method,
				Path:    r.URL.Path,
				Query:   cassette.RedactQuery(r.URL.RawQuery),
				Headers: cassette.RedactHeaders(r.Header),
				Body:    cassette.RedactSecrets(string(reqBody)),
				Model:   model,
			},
			Response: cassette.ResponseRecord{
				StatusCode: resp.StatusCode,
				Headers:    cassette.RedactHeaders(resp.Header),
				IsSSE:      isSSE,
				Body:       capturedBody,
				Chunks:     capturedChunks,
			},
		}
		_, _ = h.opts.Writer.Append(entry)
	}

	h.emit(Event{
		Mode:        h.opts.Mode,
		Method:      r.Method,
		Path:        r.URL.Path,
		Model:       model,
		StatusCode:  resp.StatusCode,
		IsSSE:       isSSE,
		Chunks:      len(capturedChunks),
		LatencyMs:   latencyMs,
		Fingerprint: fp,
		ChaosAction: respFault,
		Usage:       usage,
	})
}

func (h *Handler) emit(ev Event) {
	if h.opts.OnEvent != nil {
		h.opts.OnEvent(ev)
	}
}

func readLimitedBody(r io.Reader, limit int64) ([]byte, error) {
	if r == nil {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("body exceeded %d byte limit", limit)
	}
	return data, nil
}

func copyRequestHeaders(dst, src http.Header) {
	for k, vals := range src {
		if _, hop := hopByHopHeaders[strings.ToLower(k)]; hop {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func copyResponseHeaders(dst http.Header, src map[string][]string) {
	for k, vals := range src {
		lower := strings.ToLower(k)
		if _, hop := hopByHopHeaders[lower]; hop {
			continue
		}
		if lower == "content-encoding" {
			continue
		}
		for _, v := range vals {
			if v == "[REDACTED]" {
				continue
			}
			dst.Add(k, v)
		}
	}
}

func joinPaths(basePath, reqPath string) string {
	if basePath == "" || basePath == "/" {
		return reqPath
	}
	return strings.TrimRight(basePath, "/") + "/" + strings.TrimLeft(reqPath, "/")
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// ListenAndServe runs an HTTP server with graceful context shutdown.
func ListenAndServe(ctx context.Context, addr string, handler http.Handler) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		return <-errCh
	}
}
