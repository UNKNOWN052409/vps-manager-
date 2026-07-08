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

// ServeHTTP streams a URL through multiple Cells using HTTP ranges.
func (d *Downloader) ServeHTTP(w http.ResponseWriter, r *http.Request, target string) {
	opts := optionsFromRequest(r)
	meta, err := probeOrigin(r.Context(), target)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if meta.Size > opts.MaxMB*1024*1024 {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "file exceeds FABRIC_TURBO_MAX_MB", map[string]interface{}{"max_mb": opts.MaxMB, "size": meta.Size})
		return
	}

	candidates := d.rankCandidates()
	if len(candidates) == 0 {
		writeJSONError(w, http.StatusServiceUnavailable, "no alive Cells available for Turbo download", nil)
		return
	}

	chunks := planChunks(meta.Size, opts.Chunks, opts.Parallelism, len(candidates))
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
				results[idx] = d.fetchChunk(r.Context(), target, chunks[idx], idx, candidates, opts)
			}
		}(i)
	}
	for i := range chunks {
		select {
		case jobs <- i:
		case <-r.Context().Done():
			close(jobs)
			wg.Wait()
			writeJSONError(w, 499, r.Context().Err().Error(), nil)
			return
		}
	}
	close(jobs)
	wg.Wait()

	traceParts := make([]string, 0, len(results))
	usedNodes := map[string]bool{}
	for _, res := range results {
		if res.Err != "" {
			writeJSONError(w, http.StatusBadGateway, "Turbo chunk failed after retries", map[string]interface{}{
				"chunk": res.Index,
				"range": fmt.Sprintf("%d-%d", res.Start, res.End),
				"error": res.Err,
				"trace": res.Trace,
			})
			return
		}
		usedNodes[res.Node] = true
		traceParts = append(traceParts, fmt.Sprintf("%d:%s:%dB:%s", res.Index, res.Node, res.Bytes, res.Duration.Round(time.Millisecond)))
	}

	ctype := meta.ContentType
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
	w.Header().Set("X-Fabric-Turbo", "v2")
	w.Header().Set("X-Fabric-Turbo-Chunks", strconv.Itoa(len(results)))
	w.Header().Set("X-Fabric-Turbo-Nodes", strconv.Itoa(len(usedNodes)))
	w.Header().Set("X-Fabric-Turbo-Trace", strings.Join(traceParts, ";"))
	w.WriteHeader(http.StatusOK)
	for _, res := range results {
		if _, err := w.Write(res.Data); err != nil {
			return
		}
	}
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

	// Rolling-upgrade fallback for older Cells that do not yet support the
	// native turbo_fetch action. New agents avoid shell/curl stdout entirely.
	cmdText := fmt.Sprintf("if ! command -v curl >/dev/null 2>&1; then echo missing curl >&2; exit 127; fi; if ! command -v base64 >/dev/null 2>&1; then echo missing base64 >&2; exit 127; fi; curl -LfsS --connect-timeout 10 --max-time %d --retry 1 --range %d-%d %s | base64 | tr -d '\\n'", int(timeout.Seconds()), br.Start, br.End, shellQuote(target))
	fallback := protocol.Command{
		CmdID:  fmt.Sprintf("turbo-shell-%s-%d-%d", nodeID, br.Start, time.Now().UnixNano()),
		Action: "exec",
		Params: map[string]string{"cmd": cmdText},
	}
	return d.runRangeCommand(ctx, nodeID, fallback, timeout)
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
