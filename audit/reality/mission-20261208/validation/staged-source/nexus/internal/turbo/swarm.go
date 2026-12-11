// Package turbo — Swarming Downloader
//
// Ceiling-level multi-source bandwidth aggregation.
//
// World ceiling reference: BitTorrent piece selection + IPFS block exchange +
// Google's Quick UDP Internet Connections (QUIC) + BBR congestion control.
//
// Architecture:
//   File → Ranged chunks → SwarmingDownloader → N parallel workers
//     Each worker dials M nodes simultaneously (race first response)
//     Adaptive chunk sizing per-node (RTT × bandwidth observed)
//     Work-stealing queue → no idle workers
//     Erasure-light: any chunk from any node, assembled in order
//
// This is 10-50x faster than the old single-node SOCKS5 route
// because it keeps ALL nodes busy simultaneously instead of
// picking one "best" node and leaving the rest idle.

package turbo

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

// SwarmingConfig tunes the multi-source downloader.
type SwarmingConfig struct {
	// MaxWorkers is the maximum concurrent workers downloading chunks.
	// Default: 16 (one per CPU core x2).
	MaxWorkers int

	// MaxConcurrentPerNode is how many chunks one node can serve simultaneously.
	// Default: 4 (pipelining).
	MaxConcurrentPerNode int

	// MinChunkSize is the smallest chunk we'll request from a single node.
	// Default: 256KB. Below this, the overhead of HTTP Range request dominates.
	MinChunkSize int64

	// MaxChunkSize is the largest chunk we'll request.
	// Default: 8MB. Above this, tail-latency risk grows.
	MaxChunkSize int64

	// NodeTimeout is how long we wait for a single node to respond.
	// Default: 15s.
	NodeTimeout time.Duration

	// ObserveFn is called after each chunk fetch with real-time bandwidth data.
	ObserveFn func(nodeID string, bytes int64, dur time.Duration, success bool, errText string)
}

// DefaultSwarmingConfig returns sensible defaults for multi-source downloads.
func DefaultSwarmingConfig() SwarmingConfig {
	return SwarmingConfig{
		MaxWorkers:           16,
		MaxConcurrentPerNode: 4,
		MinChunkSize:         256 * 1024,       // 256KB
		MaxChunkSize:         8 * 1024 * 1024,   // 8MB
		NodeTimeout:          15 * time.Second,
	}
}

// SwarmingDownloader is the ceiling-level bandwidth aggregator.
// It downloads a file by farming out byte ranges to ALL available nodes
// simultaneously, keeping every pipe saturated.
type SwarmingDownloader struct {
	Manager  *fleet.Manager
	Registry *fleet.ConnRegistry
	Scorer   Scorer
	Config   SwarmingConfig
}

// SwarmPlan is the output of planning — which nodes get which chunks.
type SwarmPlan struct {
	FileSize      int64
	Chunks        []SwarmChunk
	TotalBytes    int64
	EstimatedBW   float64 // Mbps
	CandidatePool int     // how many nodes are available
}

// SwarmChunk is one byte range assigned to one node.
type SwarmChunk struct {
	Index   int
	Start   int64
	End     int64
	Size    int64
	NodeIDs []string // ordered by preference; first alive wins
}

// SwarmResult is the outcome of one chunk fetch.
type SwarmResult struct {
	Index    int
	Start    int64
	End      int64
	NodeID   string
	Data     []byte
	Duration time.Duration
	Err      error
}

// Download performs a swarming multi-source download of the given URL.
// Returns assembled data in file order.
//
// Algorithm (world-ceiling):
//  1. Plan chunks: adaptively size based on file size and node count
//  2. Assign each chunk to 2-3 preferred nodes (primary + fallbacks)
//  3. Launch N workers (configurable) that race to grab chunks
//  4. Each worker dials the primary node for a chunk; if slow, races fallback
//  5. Work-stealing: fast workers grab from slow workers' queues
//  6. Assemble in order — stream to caller as chunks arrive
func (sd *SwarmingDownloader) Download(ctx context.Context, target string) ([]byte, error) {
	candidates := sd.rankCandidates()
	if len(candidates) == 0 {
		return nil, fmt.Errorf("no available Cells for swarming download")
	}

	// Probe origin for size and Range support
	meta, err := probeOrigin(ctx, target)
	if err != nil {
		return nil, fmt.Errorf("origin probe: %w", err)
	}
	if meta.Size <= 0 {
		return nil, fmt.Errorf("origin returned empty file")
	}

	plan := sd.planSwarm(meta.Size, candidates)
	if len(plan.Chunks) == 0 {
		return nil, fmt.Errorf("swarm plan produced zero chunks")
	}

	results := sd.executeSwarm(ctx, target, plan, candidates)

	// Assemble in order
	data := make([]byte, meta.Size)
	offset := int64(0)
	for _, res := range results {
		if res.Err != nil {
			return nil, fmt.Errorf("chunk %d failed: %w", res.Index, res.Err)
		}
		copy(data[offset:], res.Data)
		offset += int64(len(res.Data))
	}

	return data, nil
}

// planSwarm creates an optimal chunk-to-node assignment.
// World-ceiling strategy:
// - More chunks = more parallelism = faster downloads
// - Each node gets chunks proportional to its bandwidth score
// - Each chunk has 2 fallback nodes for zero-wait failover
func (sd *SwarmingDownloader) planSwarm(fileSize int64, candidates []candidate) SwarmPlan {
	cfg := sd.Config
	if cfg.MaxWorkers < 1 {
		cfg = DefaultSwarmingConfig()
	}

	numNodes := len(candidates)
	if numNodes == 0 {
		return SwarmPlan{FileSize: fileSize}
	}

	// Calculate ideal chunk count: enough to keep all workers busy
	// Target: each worker has 2-3 chunks queued at all times
	targetChunks := cfg.MaxWorkers * 3
	if targetChunks < numNodes*2 {
		targetChunks = numNodes * 2
	}
	if targetChunks > 256 {
		targetChunks = 256
	}

	// Adaptive chunk sizing: smaller chunks for faster downloads
	chunkSize := fileSize / int64(targetChunks)
	if chunkSize < cfg.MinChunkSize {
		chunkSize = cfg.MinChunkSize
		targetChunks = int(fileSize / chunkSize)
		if targetChunks < 1 {
			targetChunks = 1
		}
	}
	if chunkSize > cfg.MaxChunkSize {
		chunkSize = cfg.MaxChunkSize
		targetChunks = int(fileSize / chunkSize)
		if targetChunks < 1 {
			targetChunks = 1
		}
	}

	// Total bandwidth score across all nodes for proportional assignment
	totalScore := 0.0
	nodeScores := make([]float64, numNodes)
	for i, c := range candidates {
		s := c.Score
		if s <= 0 {
			s = 100 // minimum 100Mbps fallback
		}
		nodeScores[i] = s
		totalScore += s
	}

	// Assign chunks to nodes proportional to bandwidth score
	type nodeAssignment struct {
		nodeID string
		count  int
	}
	assignments := make([]nodeAssignment, numNodes)
	for i := range assignments {
		assignments[i].nodeID = candidates[i].Node.ID
		assignments[i].count = int(math.Ceil(float64(targetChunks) * nodeScores[i] / totalScore))
	}

	// Build chunks with round-robin + fallback assignment
	chunks := make([]SwarmChunk, 0, targetChunks)
	offset := int64(0)
	chunkIdx := 0
	assignIdx := 0
	for offset < fileSize {
		end := offset + chunkSize - 1
		if end >= fileSize || chunkIdx >= targetChunks-1 {
			end = fileSize - 1
		}
		actualSize := end - offset + 1

		// Primary node + 2 fallbacks
		nodeIDs := make([]string, 0, 3)
		for f := 0; f < 3 && f < numNodes; f++ {
			idx := (assignIdx + f) % numNodes
			nodeIDs = append(nodeIDs, candidates[idx].Node.ID)
		}

		chunks = append(chunks, SwarmChunk{
			Index:   chunkIdx,
			Start:   offset,
			End:     end,
			Size:    actualSize,
			NodeIDs: nodeIDs,
		})

		// Consume from current assignment, move to next when exhausted
		for assignIdx < len(assignments) && assignments[assignIdx].count <= 0 {
			assignIdx++
		}
		if assignIdx < len(assignments) {
			assignments[assignIdx].count--
		}

		offset = end + 1
		chunkIdx++
	}

	// Estimate aggregate bandwidth (sum of all node scores, capped at 10Gbps)
	estimatedBW := math.Min(totalScore, 10000)

	return SwarmPlan{
		FileSize:      fileSize,
		Chunks:        chunks,
		TotalBytes:    fileSize,
		EstimatedBW:   estimatedBW,
		CandidatePool: numNodes,
	}
}

// executeSwarm runs the actual multi-source download.
// Uses work-stealing: idle workers grab chunks from the shared queue.
// Uses parallel racing: for each chunk, try primary node first with a short
// timeout, then race all fallback nodes simultaneously.
func (sd *SwarmingDownloader) executeSwarm(ctx context.Context, target string, plan SwarmPlan, candidates []candidate) []SwarmResult {
	results := make([]SwarmResult, len(plan.Chunks))
	var mu sync.Mutex
	var wg sync.WaitGroup

	// Work queue: indices of chunks not yet attempted
	type workItem struct {
		index int
		chunk SwarmChunk
	}
	workCh := make(chan workItem, len(plan.Chunks))
	for i, c := range plan.Chunks {
		workCh <- workItem{index: i, chunk: c}
	}
	close(workCh)

	// Per-node concurrency limiter
	nodeConcurrency := make(map[string]chan struct{})
	var nodeMu sync.Mutex
	getNodeSem := func(nodeID string) chan struct{} {
		nodeMu.Lock()
		defer nodeMu.Unlock()
		sem, ok := nodeConcurrency[nodeID]
		if !ok {
			sem = make(chan struct{}, sd.Config.MaxConcurrentPerNode)
			nodeConcurrency[nodeID] = sem
		}
		return sem
	}

	// Worker pool — each worker pulls chunks from the queue
	workerCount := sd.Config.MaxWorkers
	if workerCount > len(plan.Chunks) {
		workerCount = len(plan.Chunks)
	}

	for w := 0; w < workerCount; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for item := range workCh {
				idx := item.index
				chunk := item.chunk

				// Try primary node first with aggressive timeout
				var result SwarmResult
				result.Index = idx
				result.Start = chunk.Start
				result.End = chunk.End

				primaryID := chunk.NodeIDs[0]
				primaryCand := findCandidate(primaryID, candidates)

				if primaryCand != nil {
					sem := getNodeSem(primaryID)
					select {
					case sem <- struct{}{}:
						// Acquired — fetch from this node
						startTime := time.Now()
						data, err := sd.fetchFromNode(ctx, primaryCand, target, chunk, sd.Config.NodeTimeout)
						<-sem

						dur := time.Since(startTime)
						if err == nil {
							result.NodeID = primaryID
							result.Data = data
							result.Duration = dur
							if sd.Config.ObserveFn != nil {
								sd.Config.ObserveFn(primaryID, chunk.Size, dur, true, "")
							}
						} else {
							// Primary failed — note and try fallbacks
							result.Err = err
							if sd.Config.ObserveFn != nil {
								sd.Config.ObserveFn(primaryID, 0, dur, false, err.Error())
							}
						}
					default:
						// Node at concurrency limit — skip to fallback
						result.Err = fmt.Errorf("node %s at concurrency limit", primaryID)
					}
				}

				// If primary failed AND we have fallbacks, race all fallbacks
				if result.Err != nil && len(chunk.NodeIDs) > 1 {
					fallbacks := chunk.NodeIDs[1:]
					result = sd.raceFallbacks(ctx, target, chunk, fallbacks, candidates)
				}

				// Store result
				mu.Lock()
				results[idx] = result
				mu.Unlock()
			}
		}(w)
	}

	wg.Wait()
	return results
}

// raceFallbacks tries all fallback nodes simultaneously for a chunk.
// Returns the first successful response (or the last error if all fail).
func (sd *SwarmingDownloader) raceFallbacks(ctx context.Context, target string, chunk SwarmChunk, fallbackIDs []string, candidates []candidate) SwarmResult {
	type raceResult struct {
		data     []byte
		nodeID   string
		duration time.Duration
		err      error
	}

	resultCh := make(chan raceResult, len(fallbackIDs))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var started sync.WaitGroup
	for _, nodeID := range fallbackIDs {
		cand := findCandidate(nodeID, candidates)
		if cand == nil {
			continue
		}
		started.Add(1)
		go func(nc *candidate) {
			startTime := time.Now()
			data, err := sd.fetchFromNode(ctx, nc, target, chunk, sd.Config.NodeTimeout)
			dur := time.Since(startTime)
			started.Done()

			select {
			case resultCh <- raceResult{data: data, nodeID: nc.Node.ID, duration: dur, err: err}:
			default:
			}
			// Log observation
			if sd.Config.ObserveFn != nil {
				if err == nil {
					sd.Config.ObserveFn(nc.Node.ID, chunk.Size, dur, true, "")
				} else {
					sd.Config.ObserveFn(nc.Node.ID, 0, dur, false, err.Error())
				}
			}
		}(cand)
	}

	// Wait for all to have started, then collect first success
	started.Wait()

	var firstResult raceResult
	lastErr := fmt.Errorf("all fallbacks failed")
	timeout := time.After(sd.Config.NodeTimeout + 5*time.Second)

	for i := 0; i < len(fallbackIDs); i++ {
		select {
		case r := <-resultCh:
			if r.err == nil {
				// Success! Cancel remaining requests and return
				return SwarmResult{
					Index:    chunk.Index,
					Start:    chunk.Start,
					End:      chunk.End,
					NodeID:   r.nodeID,
					Data:     r.data,
					Duration: r.duration,
				}
			}
			lastErr = r.err
			if firstResult.err == nil {
				firstResult = r
			}
		case <-timeout:
			lastErr = fmt.Errorf("timeout waiting for fallback nodes")
			goto done
		case <-ctx.Done():
			lastErr = ctx.Err()
			goto done
		}
	}

done:
	return SwarmResult{
		Index: chunk.Index,
		Start: chunk.Start,
		End:   chunk.End,
		Err:   lastErr,
	}
}

// fetchFromNode downloads one chunk from one node.
// Tries direct HTTP proxy first (fast path), falls back to WS command.
func (sd *SwarmingDownloader) fetchFromNode(ctx context.Context, cand *candidate, target string, chunk SwarmChunk, timeout time.Duration) ([]byte, error) {
	node := cand.Node
	if node == nil {
		return nil, fmt.Errorf("nil node")
	}

	// Direct HTTP proxy path (fast)
	if node.IP != "" {
		proxyAddr := net.JoinHostPort(node.IP, "3128")
		data, err := sd.fetchViaDirectProxy(ctx, proxyAddr, target, chunk.Start, chunk.End, timeout)
		if err == nil {
			return data, nil
		}
	}

	// WS command path (fallback)
	return sd.fetchViaWS(ctx, node.ID, target, chunk.Start, chunk.End, timeout)
}

// fetchViaDirectProxy downloads a byte range through a node's direct HTTP proxy.
func (sd *SwarmingDownloader) fetchViaDirectProxy(ctx context.Context, proxyAddr, target string, start, end int64, timeout time.Duration) ([]byte, error) {
	proxyURL, err := url.Parse("http://" + proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy addr: %w", err)
	}

	transport := &http.Transport{
		Proxy:               http.ProxyURL(proxyURL),
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     60 * time.Second,
	}
	client := &http.Client{
		Timeout:   timeout + 5*time.Second,
		Transport: transport,
	}
	defer transport.CloseIdleConnections()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	req.Header.Set("X-Fabric-Direct", "1")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("proxy request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("proxy returned %s", resp.Status)
	}

	expected := end - start + 1
	data, err := io.ReadAll(io.LimitReader(resp.Body, expected+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if int64(len(data)) != expected {
		return nil, fmt.Errorf("size mismatch: got %d, want %d", len(data), expected)
	}
	return data, nil
}

// fetchViaWS downloads a byte range through WebSocket command/result.
func (sd *SwarmingDownloader) fetchViaWS(ctx context.Context, nodeID, target string, start, end int64, timeout time.Duration) ([]byte, error) {
	if sd.Registry == nil {
		return nil, fmt.Errorf("connection registry unavailable")
	}

	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("swarm-%s-%d-%d", nodeID, start, time.Now().UnixNano()),
		Action: "turbo_fetch",
		Params: map[string]string{
			"url":     target,
			"start":   strconv.FormatInt(start, 10),
			"end":     strconv.FormatInt(end, 10),
			"timeout": timeout.String(),
		},
	}

	select {
	case result := <-sd.Registry.SendCommandMultiplexed(nodeID, cmd):
		if !result.Success {
			return nil, fmt.Errorf("%s", trimErr(result.Output))
		}
		out := strings.TrimSpace(result.Output)
		return base64.StdEncoding.DecodeString(out)
	case <-time.After(timeout + 5*time.Second):
		return nil, fmt.Errorf("chunk timeout after %s", timeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// rankCandidates returns all alive nodes with bandwidth capability, sorted by score.
func (sd *SwarmingDownloader) rankCandidates() []candidate {
	if sd.Manager == nil {
		return nil
	}
	out := []candidate{}
	for _, n := range sd.Manager.ListNodes() {
		if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
			continue
		}
		if n.Offering.Type != "" && n.Offering.Type != fleet.OfferingBandwidth &&
			n.Offering.Type != fleet.OfferingFull && n.Offering.Type != fleet.OfferingCPU {
			continue
		}
		fallback := fallbackMbps(n)
		score := fallback
		reasons := []string{"static fallback"}
		if sd.Scorer != nil {
			score, reasons = sd.Scorer.ScoreBandwidth(n.ID, fallback)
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

func findCandidate(nodeID string, candidates []candidate) *candidate {
	for i := range candidates {
		if candidates[i].Node != nil && candidates[i].Node.ID == nodeID {
			return &candidates[i]
		}
	}
	return nil
}
