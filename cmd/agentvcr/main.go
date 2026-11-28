package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"agentvcr/cassette"
	"agentvcr/chaos"
	"agentvcr/cost"
	"agentvcr/diff"
	"agentvcr/proxy"
)

const version = "0.1.0"

const usageText = `agentvcr v%s
Deterministic SSE flight recorder, offline replay proxy, and chaos injector for LLM APIs.

Usage:
  agentvcr record  --upstream <url> --cassette <file.jsonl> [options]
  agentvcr replay  --cassette <file.jsonl> [options]
  agentvcr inspect <file.jsonl> [--json]
  agentvcr diff    <baseline.jsonl> <candidate.jsonl> [--fail-on-drift] [--json]
  agentvcr version

Commands:
  record    Proxy live HTTP/SSE LLM traffic to upstream and save redacted JSONL cassettes.
  replay    Serve recorded JSON/SSE responses offline with optional timing & chaos faults.
  inspect   Summarize recorded calls, models, SSE chunks, latencies, and token usage.
  diff      Compare two cassette runs to catch prompt drift, regressions, and token deltas.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Printf(usageText, version)
		os.Exit(0)
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	var code int
	switch cmd {
	case "-h", "--help", "help":
		fmt.Printf(usageText, version)
		code = 0
	case "-v", "--version", "version":
		fmt.Println(version)
		code = 0
	case "record":
		code = runRecord(args)
	case "replay":
		code = runReplay(args)
	case "inspect":
		code = runInspect(args)
	case "diff":
		code = runDiff(args)
	default:
		fmt.Fprintf(os.Stderr, "agentvcr: unknown command %q (run 'agentvcr --help')\n", cmd)
		code = 2
	}
	os.Exit(code)
}

func runRecord(args []string) int {
	fs := flag.NewFlagSet("record", flag.ContinueOnError)
	upstream := fs.String("upstream", "", "Upstream LLM API base URL (e.g. https://api.openai.com)")
	listen := fs.String("listen", "127.0.0.1:8787", "Local listen address")
	cassettePath := fs.String("cassette", "agentvcr.jsonl", "Output JSONL cassette file")
	overwrite := fs.Bool("overwrite", false, "Overwrite existing cassette instead of appending")
	ignoreFields := fs.String("ignore-fields", "", "Comma-separated JSON keys ignored during fingerprinting")
	quiet := fs.Bool("quiet", false, "Suppress live request telemetry")
	chaosCfg := bindChaosFlags(fs)

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*upstream) == "" {
		fmt.Fprintln(os.Stderr, "error: --upstream is required (e.g. --upstream https://api.openai.com)")
		return 2
	}

	chaosEngine, err := chaos.New(chaosCfg.toConfig())
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}

	writer, err := cassette.OpenWriter(*cassettePath, *overwrite)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	defer writer.Close()

	handler, err := proxy.NewHandler(proxy.Options{
		Mode:         proxy.ModeRecord,
		UpstreamURL:  *upstream,
		Writer:       writer,
		Chaos:        chaosEngine,
		IgnoreFields: splitCSV(*ignoreFields),
		OnEvent:      eventLogger(*quiet),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}

	fmt.Fprintf(os.Stderr, "[agentvcr] RECORD  http://%s -> %s  (cassette: %s)\n", *listen, *upstream, *cassettePath)
	return serveUntilSignal(*listen, handler)
}

func runReplay(args []string) int {
	fs := flag.NewFlagSet("replay", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:8787", "Local listen address")
	cassettePath := fs.String("cassette", "", "Input JSONL cassette file")
	speed := fs.Float64("speed", 0, "SSE replay speed multiplier (0 = instant, 1.0 = real-time, 2.0 = 2x)")
	loop := fs.Bool("loop", false, "Repeat last entry when a fingerprint is called more times than recorded")
	ignoreFields := fs.String("ignore-fields", "", "Comma-separated JSON keys ignored during fingerprinting")
	quiet := fs.Bool("quiet", false, "Suppress live request telemetry")
	chaosCfg := bindChaosFlags(fs)

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*cassettePath) == "" {
		fmt.Fprintln(os.Stderr, "error: --cassette is required")
		return 2
	}

	entries, err := cassette.LoadAll(*cassettePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	chaosEngine, err := chaos.New(chaosCfg.toConfig())
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}

	idx := cassette.NewReplayIndex(entries, *loop)
	handler, err := proxy.NewHandler(proxy.Options{
		Mode:         proxy.ModeReplay,
		ReplayIndex:  idx,
		ReplaySpeed:  *speed,
		Chaos:        chaosEngine,
		IgnoreFields: splitCSV(*ignoreFields),
		OnEvent:      eventLogger(*quiet),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}

	fmt.Fprintf(os.Stderr, "[agentvcr] REPLAY  http://%s  (%d entries loaded from %s, speed=%.1fx)\n",
		*listen, idx.Total(), *cassettePath, *speed)
	return serveUntilSignal(*listen, handler)
}

func runInspect(args []string) int {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Emit summary as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "error: missing cassette path. Usage: agentvcr inspect <file.jsonl>")
		return 2
	}

	path := fs.Arg(0)
	entries, err := cassette.LoadAll(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	var totalLatency int64
	var totalIn, totalOut, sseCount int
	for _, e := range entries {
		totalLatency += e.LatencyMs
		if e.Response.IsSSE {
			sseCount++
		}
		if e.Usage != nil {
			totalIn += e.Usage.InputTokens
			totalOut += e.Usage.OutputTokens
		}
	}

	totalCostUSD := cost.EstimateTotalUSD(entries)

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"file":               path,
			"total_calls":        len(entries),
			"sse_calls":          sseCount,
			"total_latency_ms":   totalLatency,
			"input_tokens":       totalIn,
			"output_tokens":      totalOut,
			"estimated_cost_usd": totalCostUSD,
			"entries":            entries,
		})
		return 0
	}

	fmt.Printf("AgentVCR Cassette: %s\n", path)
	fmt.Printf("Calls: %d (%d SSE)  |  Total Latency: %dms  |  Tokens: %d in / %d out  |  Est. Cost: $%.6f\n\n",
		len(entries), sseCount, totalLatency, totalIn, totalOut, totalCostUSD)

	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "SEQ\tMETHOD\tPATH\tMODEL\tSTATUS\tSTREAM\tLATENCY\tTOKENS\tFINGERPRINT")
	for _, e := range entries {
		streamCol := "json"
		if e.Response.IsSSE {
			streamCol = fmt.Sprintf("sse(%d)", len(e.Response.Chunks))
		}
		tokensCol := "-"
		if e.Usage != nil {
			tokensCol = fmt.Sprintf("%d/%d", e.Usage.InputTokens, e.Usage.OutputTokens)
		}
		model := e.Request.Model
		if model == "" {
			model = "-"
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%d\t%s\t%dms\t%s\t%s\n",
			e.Sequence, e.Request.Method, e.Request.Path, model, e.Response.StatusCode,
			streamCol, e.LatencyMs, tokensCol, e.Fingerprint[:12])
	}
	_ = tw.Flush()
	return 0
}

func runDiff(args []string) int {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Emit diff report as JSON")
	failOnDrift := fs.Bool("fail-on-drift", false, "Exit with code 1 if any drift is detected")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 2 {
		fmt.Fprintln(os.Stderr, "error: usage: agentvcr diff <baseline.jsonl> <candidate.jsonl>")
		return 2
	}

	baseEntries, err := cassette.LoadAll(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(os.Stderr, "error reading baseline: %v\n", err)
		return 1
	}
	candEntries, err := cassette.LoadAll(fs.Arg(1))
	if err != nil {
		fmt.Fprintf(os.Stderr, "error reading candidate: %v\n", err)
		return 1
	}

	rep := diff.Compare(baseEntries, candEntries)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		fmt.Printf("AgentVCR Diff: %s -> %s\n", fs.Arg(0), fs.Arg(1))
		fmt.Printf("Calls: %d -> %d  |  Identical: %d  |  Drifted: %d  |  Added: %d  |  Removed: %d\n",
			rep.BaselineCount, rep.CandidateCount, rep.Identical, rep.Drifted, rep.Added, rep.Removed)
		fmt.Printf("Latency Delta: %+dms  |  Token Delta: %+d  |  Cost Delta: $%+.6f\n\n",
			rep.LatencyDeltaMs, rep.TokenDelta, rep.CostDeltaUSD)

		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "SEQ\tCHANGE\tMETHOD\tPATH\tSTATUS\tLATENCY_DELTA\tNOTES")
		for _, e := range rep.Entries {
			notes := strings.Join(e.Notes, "; ")
			if notes == "" {
				notes = "-"
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%d->%d\t%+dms\t%s\n",
				e.Sequence, e.Kind, e.Method, e.Path, e.BaselineStatus, e.CandidateStatus, e.LatencyDeltaMs, notes)
		}
		_ = tw.Flush()
	}

	if *failOnDrift && rep.HasDrift {
		return 1
	}
	return 0
}

type chaosFlagSet struct {
	seed        *uint64
	rate429     *float64
	rate503     *float64
	truncateSSE *float64
	corruptJSON *float64
	latency     *time.Duration
}

func bindChaosFlags(fs *flag.FlagSet) chaosFlagSet {
	return chaosFlagSet{
		seed:        fs.Uint64("chaos-seed", 0, "Deterministic seed for chaos injection (0 = random)"),
		rate429:     fs.Float64("chaos-429", 0, "Probability (0.0-1.0) of injecting HTTP 429 Rate Limit"),
		rate503:     fs.Float64("chaos-503", 0, "Probability (0.0-1.0) of injecting HTTP 503 Unavailable"),
		truncateSSE: fs.Float64("chaos-truncate-sse", 0, "Probability (0.0-1.0) of truncating SSE streams mid-frame"),
		corruptJSON: fs.Float64("chaos-corrupt-json", 0, "Probability (0.0-1.0) of returning malformed JSON"),
		latency:     fs.Duration("chaos-latency", 0, "Artificial latency added to every request (e.g. 250ms)"),
	}
}

func (c chaosFlagSet) toConfig() chaos.Config {
	return chaos.Config{
		Seed:            *c.seed,
		RateLimitRate:   *c.rate429,
		ServerErrorRate: *c.rate503,
		TruncateSSERate: *c.truncateSSE,
		CorruptJSONRate: *c.corruptJSON,
		ExtraLatency:    *c.latency,
	}
}

func eventLogger(quiet bool) func(proxy.Event) {
	if quiet {
		return nil
	}
	return func(ev proxy.Event) {
		tag := strings.ToUpper(string(ev.Mode))
		if ev.CacheMiss {
			tag = "MISS"
		} else if ev.ChaosAction != "" && ev.ChaosAction != chaos.ActionNone {
			tag = "CHAOS:" + string(ev.ChaosAction)
		}
		extra := ""
		if ev.IsSSE {
			extra = fmt.Sprintf(" sse=%d", ev.Chunks)
		}
		if ev.Model != "" {
			extra += " model=" + ev.Model
		}
		fmt.Fprintf(os.Stderr, "[agentvcr] %-10s %d %s %s (%dms%s) fp=%s\n",
			tag, ev.StatusCode, ev.Method, ev.Path, ev.LatencyMs, extra, ev.Fingerprint[:10])
	}
}

func serveUntilSignal(addr string, handler *proxy.Handler) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := proxy.ListenAndServe(ctx, addr, handler); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func splitCSV(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
