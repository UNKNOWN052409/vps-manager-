// Package turbo implements Fabric's passive, multi-Cell ranged downloader.
//
// It is intentionally deterministic: candidate selection comes from local Cell
// state plus passive EWMA observations. No ML model or hidden service is used.
package turbo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/optimizer"
	"github.com/omega-vps/protocol"
)

// Scorer is the passive runtime surface used by Turbo. passive.Engine satisfies it.
type Scorer interface {
	ScoreBandwidth(nodeID string, fallbackMbps float64) (float64, []string)
	ObserveBandwidth(nodeID string, bytes int64, dur time.Duration, success bool, errText string)
}

type Downloader struct {
	Manager  *fleet.Manager
	Registry *fleet.ConnRegistry
	Scorer   Scorer
}

type Options struct {
	MaxMB        int64
	Chunks       int
	Parallelism  int
	Retries      int
	ChunkTimeout time.Duration
}

type candidate struct {
	Node    *fleet.Node
	Score   float64
	Reasons []string
}

type chunkResult struct {
	Index    int
	Start    int64
	End      int64
	Node     string
	Attempts int
	Bytes    int
	Duration time.Duration
	Data     []byte
	Err      string
	Trace    []string
}

// ServeHTTP streams a URL through multiple Cells using HTTP byte ranges.
// Production download clients and game launchers depend on HEAD + Range; this
// handler preserves those semantics instead of forcing full-file buffering.
func (d *Downloader) ServeHTTP(w http.ResponseWriter, r *http.Request, target string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	opts := optionsFromRequest(r)
	meta, err := probeOrigin(r.Context(), target)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}

	ctype := meta.ContentType
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("X-Fabric-Turbo", "v2")

	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
		w.WriteHeader(http.StatusOK)
		return
	}

	requested := byteRange{Start: 0, End: meta.Size - 1}
	status := http.StatusOK
	if rawRange := strings.TrimSpace(r.Header.Get("Range")); rawRange != "" {
		parsed, err := parseSingleHTTPRange(rawRange, meta.Size)
		if err != nil {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", meta.Size))
			http.Error(w, err.Error(), http.StatusRequestedRangeNotSatisfiable)
			return
		}
		requested = parsed
		status = http.StatusPartialContent
	}

	requestedBytes := requested.End - requested.Start + 1
	if requestedBytes > opts.MaxMB*1024*1024 {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "requested response exceeds FABRIC_TURBO_MAX_MB; use HTTP Range/download manager chunks", map[string]interface{}{"max_mb": opts.MaxMB, "requested_bytes": requestedBytes, "size": meta.Size})
		return
	}

	candidates := d.rankCandidates()
	if len(candidates) == 0 {
		writeJSONError(w, http.StatusServiceUnavailable, "no alive Cells available for Turbo download", nil)
		return
	}

	chunks := planChunksForRange(requested.Start, requested.End, opts.Chunks, opts.Parallelism, len(candidates))
	results, failed, err := d.fetchChunks(r.Context(), target, chunks, candidates, opts)
	if err != nil {
		writeJSONError(w, 499, err.Error(), nil)
		return
	}
	if failed != nil {
		writeJSONError(w, http.StatusBadGateway, "Turbo chunk failed after retries", map[string]interface{}{
			"chunk": failed.Index,
			"range": fmt.Sprintf("%d-%d", failed.Start, failed.End),
			"error": failed.Err,
			"trace": failed.Trace,
		})
		return
	}

	traceParts, usedNodes := summarizeResults(results)
	w.Header().Set("Content-Length", strconv.FormatInt(requestedBytes, 10))
	w.Header().Set("X-Fabric-Turbo-Chunks", strconv.Itoa(len(results)))
	w.Header().Set("X-Fabric-Turbo-Nodes", strconv.Itoa(len(usedNodes)))
	w.Header().Set("X-Fabric-Turbo-Trace", strings.Join(traceParts, ";"))
	if status == http.StatusPartialContent {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", requested.Start, requested.End, meta.Size))
	}
	w.WriteHeader(status)
	for _, res := range results {
		if _, err := w.Write(res.Data); err != nil {
			return
		}
	}
}

func (d *Downloader) fetchChunks(ctx context.Context, target string, chunks []byteRange, candidates []candidate, opts Options) ([]chunkResult, *chunkResult, error) {
	results := make([]chunkResult, len(chunks))
	jobs := make(chan int)
	var wg sync.WaitGroup
	workerCount := minInt(opts.Parallelism, len(chunks))
	if workerCount < 1 {
		workerCount = 1
	}
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for idx := range jobs {
				results[idx] = d.fetchChunk(ctx, target, chunks[idx], idx, candidates, opts)
			}
		}(i)
	}
	for i := range chunks {
		select {
		case jobs <- i:
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			return nil, nil, ctx.Err()
		}
	}
	close(jobs)
	wg.Wait()
	for i := range results {
		if results[i].Err != "" {
			return results, &results[i], nil
		}
	}
	return results, nil, nil
}

func summarizeResults(results []chunkResult) ([]string, map[string]bool) {
	traceParts := make([]string, 0, len(results))
	usedNodes := map[string]bool{}
	for _, res := range results {
		usedNodes[res.Node] = true
		traceParts = append(traceParts, fmt.Sprintf("%d:%s:%dB:%s", res.Index, res.Node, res.Bytes, res.Duration.Round(time.Millisecond)))
	}
	return traceParts, usedNodes
}

type originMeta struct {
	Size        int64
	ContentType string
}

func probeOrigin(ctx context.Context, target string) (originMeta, error) {
	if target == "" {
		return originMeta{}, fmt.Errorf("url required")
	}
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return originMeta{}, fmt.Errorf("url must be http or https")
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodHead, target, nil)
	resp, err := http.DefaultClient.Do(req)
	if err == nil && resp != nil && resp.StatusCode < 400 && resp.ContentLength > 0 {
		defer resp.Body.Close()
		return originMeta{Size: resp.ContentLength, ContentType: resp.Header.Get("Content-Type")}, nil
	}
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}

	// Some real origins (notably test/download endpoints) implement byte ranges
	// but return 404/405/empty metadata for HEAD. Fall back to a one-byte Range
	// GET and parse Content-Range: bytes 0-0/<size>.
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	req.Header.Set("Range", "bytes=0-0")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		return originMeta{}, fmt.Errorf("origin probe failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		if err != nil {
			return originMeta{}, fmt.Errorf("origin HEAD failed and range probe failed: %w", err)
		}
		return originMeta{}, fmt.Errorf("origin does not support HTTP Range probe; got %s", resp.Status)
	}
	cr := resp.Header.Get("Content-Range")
	slash := strings.LastIndex(cr, "/")
	if slash < 0 || slash == len(cr)-1 {
		return originMeta{}, fmt.Errorf("origin returned invalid Content-Range %q", cr)
	}
	size, err := strconv.ParseInt(cr[slash+1:], 10, 64)
	if err != nil || size <= 0 {
		return originMeta{}, fmt.Errorf("origin returned invalid Content-Range size %q", cr)
	}
	return originMeta{Size: size, ContentType: resp.Header.Get("Content-Type")}, nil
}

type byteRange struct{ Start, End int64 }

func parseSingleHTTPRange(raw string, size int64) (byteRange, error) {
	if size <= 0 {
		return byteRange{}, fmt.Errorf("empty origin")
	}
	if !strings.HasPrefix(raw, "bytes=") {
		return byteRange{}, fmt.Errorf("only bytes ranges are supported")
	}
	spec := strings.TrimSpace(strings.TrimPrefix(raw, "bytes="))
	if spec == "" || strings.Contains(spec, ",") {
		return byteRange{}, fmt.Errorf("only a single byte range is supported")
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return byteRange{}, fmt.Errorf("invalid byte range")
	}
	startText := strings.TrimSpace(parts[0])
	endText := strings.TrimSpace(parts[1])
	if startText == "" {
		suffix, err := strconv.ParseInt(endText, 10, 64)
		if err != nil || suffix <= 0 {
			return byteRange{}, fmt.Errorf("invalid suffix byte range")
		}
		if suffix > size {
			suffix = size
		}
		return byteRange{Start: size - suffix, End: size - 1}, nil
	}
	start, err := strconv.ParseInt(startText, 10, 64)
	if err != nil || start < 0 {
		return byteRange{}, fmt.Errorf("invalid byte range start")
	}
	end := size - 1
	if endText != "" {
		end, err = strconv.ParseInt(endText, 10, 64)
		if err != nil || end < 0 {
			return byteRange{}, fmt.Errorf("invalid byte range end")
		}
	}
	if start >= size || end < start {
		return byteRange{}, fmt.Errorf("byte range not satisfiable")
	}
	if end >= size {
		end = size - 1
	}
	return byteRange{Start: start, End: end}, nil
}

func planChunksForRange(start, end int64, requested, parallelism, candidateCount int) []byteRange {
	if start < 0 || end < start {
		return nil
	}
	chunks := planChunks(end-start+1, requested, parallelism, candidateCount)
	for i := range chunks {
		chunks[i].Start += start
		chunks[i].End += start
	}
	return chunks
}

func planChunks(size int64, requested, parallelism, candidateCount int) []byteRange {
	if size <= 0 {
		return nil
	}
	if requested <= 0 {
		// Default: enough chunks to keep Cells busy without flooding command stdout.
		bySize := int(math.Ceil(float64(size) / float64(8*1024*1024)))
		requested = maxInt(candidateCount, minInt(bySize, maxInt(1, parallelism*2)))
	}
	requested = minInt(maxInt(1, requested), 64)
	if int64(requested) > size {
		requested = int(size)
	}
	out := make([]byteRange, requested)
	chunkSize := int64(math.Ceil(float64(size) / float64(requested)))
	for i := 0; i < requested; i++ {
		start := int64(i) * chunkSize
		end := start + chunkSize - 1
		if end >= size || i == requested-1 {
			end = size - 1
		}
		out[i] = byteRange{Start: start, End: end}
	}
	return out
}

func (d *Downloader) rankCandidates() []candidate {
	out := []candidate{}
	if d.Manager == nil {
		return out
	}
	for _, n := range d.Manager.ListNodes() {
		if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
			continue
		}
		if n.Offering.Type != "" && n.Offering.Type != fleet.OfferingBandwidth && n.Offering.Type != fleet.OfferingFull && n.Offering.Type != fleet.OfferingCPU {
			continue
		}
		fallback := fallbackMbps(n)
		score := fallback
		reasons := []string{"static fallback"}
		if d.Scorer != nil {
			score, reasons = d.Scorer.ScoreBandwidth(n.ID, fallback)
		}
		if n.Status == fleet.StatusOverloaded {
			score *= 0.55
			reasons = append(reasons, "overloaded penalty")
		}
		if n.RAMUsage > 90 || n.CPUUsage > 90 {
			score *= 0.70
			reasons = append(reasons, "resource pressure penalty")
		}
		out = append(out, candidate{Node: n, Score: score, Reasons: reasons})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

func fallbackMbps(n *fleet.Node) float64 {
	if n == nil {
		return 25
	}
	if n.Offering.BWGB > 0 {
		return math.Min(10000, math.Max(50, float64(n.Offering.BWGB)))
	}
	if n.NetRecv > 0 {
		return math.Min(10000, math.Max(10, float64(n.NetRecv*8)/(1024*1024)))
	}
	return 100
}

func (d *Downloader) fetchChunk(ctx context.Context, target string, br byteRange, index int, candidates []candidate, opts Options) chunkResult {
	res := chunkResult{Index: index, Start: br.Start, End: br.End}
	tried := map[string]bool{}
	attempts := opts.Retries + 1
	if attempts < 1 {
		attempts = 1
	}
	if attempts > len(candidates) && len(candidates) > 0 {
		attempts = len(candidates)
	}
	for attempt := 0; attempt < attempts; attempt++ {
		cand := pickCandidate(index, attempt, candidates, tried)
		if cand.Node == nil {
			break
		}
		tried[cand.Node.ID] = true
		res.Attempts++
		res.Node = cand.Node.ID
		start := time.Now()
		data, err := d.fetchRangeFromNode(ctx, cand.Node.ID, target, br, opts.ChunkTimeout)
		dur := time.Since(start)
		if err == nil {
			want := br.End - br.Start + 1
			if int64(len(data)) != want {
				err = fmt.Errorf("range size mismatch: got %d want %d", len(data), want)
			}
		}
		if err != nil {
			errText := err.Error()
			res.Err = errText
			res.Trace = append(res.Trace, fmt.Sprintf("attempt=%d node=%s failed=%s", attempt+1, cand.Node.ID, errText))
			if d.Scorer != nil {
				d.Scorer.ObserveBandwidth(cand.Node.ID, 0, dur, false, errText)
			}
			continue
		}
		res.Data = data
		res.Bytes = len(data)
		res.Duration = dur
		res.Err = ""
		res.Trace = append(res.Trace, fmt.Sprintf("attempt=%d node=%s ok bytes=%d dur=%s", attempt+1, cand.Node.ID, len(data), dur.Round(time.Millisecond)))
		if d.Scorer != nil {
			d.Scorer.ObserveBandwidth(cand.Node.ID, int64(len(data)), dur, true, "")
		}
		return res
	}
	if res.Err == "" {
		res.Err = "no candidate Cell available"
	}
	return res
}

func pickCandidate(index, attempt int, candidates []candidate, tried map[string]bool) candidate {
	if len(candidates) == 0 {
		return candidate{}
	}
	start := (index + attempt) % len(candidates)
	for i := 0; i < len(candidates); i++ {
		cand := candidates[(start+i)%len(candidates)]
		if !tried[cand.Node.ID] {
			return cand
		}
	}
	return candidate{}
}

func (d *Downloader) fetchRangeFromNode(ctx context.Context, nodeID, target string, br byteRange, timeout time.Duration) ([]byte, error) {
	if d.Registry == nil {
		return nil, fmt.Errorf("connection registry unavailable")
	}
	if timeout <= 0 || timeout > 55*time.Second {
		timeout = 55 * time.Second
	}

	// ── DIRECT PROXY PIPELINE (Fast Path) ──
	// If the node has a known IP, fetch via direct HTTP Range request through
	// its forward proxy (port 3128). This bypasses WS command/result round-trip
	// and base64 encoding — 10-50x faster for bandwidth-intensive downloads.
	node := d.Manager.GetNode(nodeID)
	if node != nil && node.IP != "" {
		proxyAddr := net.JoinHostPort(node.IP, "3128")
		data, err := d.fetchViaDirectProxy(ctx, proxyAddr, target, br, timeout)
		if err == nil {
			return data, nil
		}
	}

	native := protocol.Command{
		CmdID:  fmt.Sprintf("turbo-native-%s-%d-%d", nodeID, br.Start, time.Now().UnixNano()),
		Action: "turbo_fetch",
		Params: map[string]string{
			"url":     target,
			"start":   strconv.FormatInt(br.Start, 10),
			"end":     strconv.FormatInt(br.End, 10),
			"timeout": timeout.String(),
		},
	}
	data, err := d.runRangeCommand(ctx, nodeID, native, timeout)
	if err == nil {
		return data, nil
	}
	if !strings.Contains(err.Error(), "unknown action") {
		return nil, err
	}

	cmdText := fmt.Sprintf("if ! command -v curl >/dev/null 2>&1; then echo missing curl >&2; exit 127; fi; if ! command -v base64 >/dev/null 2>&1; then echo missing base64 >&2; exit 127; fi; curl -LfsS --connect-timeout 10 --max-time %d --retry 1 --range %d-%d %s | base64 | tr -d '\\n'", int(timeout.Seconds()), br.Start, br.End, shellQuote(target))
	fallback := protocol.Command{
		CmdID:  fmt.Sprintf("turbo-shell-%s-%d-%d", nodeID, br.Start, time.Now().UnixNano()),
		Action: "exec",
		Params: map[string]string{"cmd": cmdText},
	}
	return d.runRangeCommand(ctx, nodeID, fallback, timeout)
}

// fetchViaDirectProxy fetches a byte range through a node's direct HTTP proxy.
// No WebSocket, no base64 — pure HTTP Range through the cell's proxy.
func (d *Downloader) fetchViaDirectProxy(ctx context.Context, proxyAddr, target string, br byteRange, timeout time.Duration) ([]byte, error) {
	proxyURL, err := url.Parse("http://" + proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy addr: %w", err)
	}
	transport := &http.Transport{
		Proxy:               http.ProxyURL(proxyURL),
		MaxIdleConnsPerHost: 2,
		IdleConnTimeout:     30 * time.Second,
	}
	client := &http.Client{Timeout: timeout + 10*time.Second, Transport: transport}
	defer transport.CloseIdleConnections()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", br.Start, br.End))
	req.Header.Set("X-Fabric-Direct", "1")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("proxy request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("proxy returned %s", resp.Status)
	}

	expected := br.End - br.Start + 1
	data, err := io.ReadAll(io.LimitReader(resp.Body, expected+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if int64(len(data)) != expected {
		return nil, fmt.Errorf("size mismatch: got %d bytes, want %d", len(data), expected)
	}
	return data, nil
}

func (d *Downloader) runRangeCommand(ctx context.Context, nodeID string, cmd protocol.Command, timeout time.Duration) ([]byte, error) {
	select {
	case result := <-d.Registry.SendCommandMultiplexed(nodeID, cmd):
		if !result.Success {
			return nil, fmt.Errorf("%s", trimErr(result.Output))
		}
		out := strings.TrimSpace(result.Output)
		data, err := base64.StdEncoding.DecodeString(out)
		if err != nil {
			return nil, fmt.Errorf("base64 decode: %w", err)
		}
		return data, nil
	case <-time.After(timeout + 5*time.Second):
		return nil, fmt.Errorf("chunk timeout after %s", timeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func optionsFromRequest(r *http.Request) Options {
	maxMB := int64(512)
	if raw := firstNonEmpty(r.URL.Query().Get("max_mb"), getenv("FABRIC_TURBO_MAX_MB")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			maxMB = v
		}
	}
	parallel := 4
	if optParallel := int(optimizer.Get("turbo_parallelism")); optParallel > 0 {
		parallel = optParallel
	}
	if raw := firstNonEmpty(r.URL.Query().Get("parallel"), getenv("FABRIC_TURBO_PARALLELISM")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			parallel = v
		}
	}
	parallel = minInt(parallel, 16)
	retries := 2
	if raw := firstNonEmpty(r.URL.Query().Get("retries"), getenv("FABRIC_TURBO_RETRIES")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			retries = v
		}
	}
	retries = minInt(retries, 8)
	chunks := 0
	if raw := firstNonEmpty(r.URL.Query().Get("chunks"), getenv("FABRIC_TURBO_CHUNKS")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			chunks = v
		}
	}
	chunkTimeout := 55 * time.Second
	if raw := firstNonEmpty(r.URL.Query().Get("chunk_timeout"), getenv("FABRIC_TURBO_CHUNK_TIMEOUT")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			chunkTimeout = d
		}
	}
	if chunkTimeout > 55*time.Second {
		chunkTimeout = 55 * time.Second
	}
	return Options{MaxMB: maxMB, Chunks: chunks, Parallelism: parallel, Retries: retries, ChunkTimeout: chunkTimeout}
}

func writeJSONError(w http.ResponseWriter, status int, msg string, extra map[string]interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	body := map[string]interface{}{"error": msg}
	for k, v := range extra {
		body[k] = v
	}
	_ = json.NewEncoder(w).Encode(body)
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

func trimErr(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 500 {
		return s[:500] + "..."
	}
	if s == "" {
		return "command failed"
	}
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func getenv(k string) string { return strings.TrimSpace(strings.ReplaceAll(os.Getenv(k), "\x00", "")) }

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
