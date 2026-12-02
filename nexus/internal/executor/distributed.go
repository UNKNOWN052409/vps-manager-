// Package executor provides distributed execution across mesh nodes.
// A single workload is split into chunks, dispatched to multiple nodes in parallel,
// and results are merged. This is how N VPS act as ONE distributed computer.
//
// Architecture:
//
//	Splitter  →  Dispatches chunks to N nodes via multiplexed commands
//	Collector →  Waits for all chunks, merges results
//	Reducer   →  Optional: combine results (sum, grep, sort, etc.)
//
// Chunk strategies:
//
//	SplitByCount:  divides work into N equal chunks (e.g., "process files 1-100, 101-200...")
//	SplitByNode:   each node gets the full workload (for idempotent tasks)
//	SplitByInput:  workload contains N sub-tasks (e.g., array of URLs to fetch)
//
// It ships tasks to Cells and collects real results.
package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

// ChunkStrategy defines how a workload is split across nodes.
type ChunkStrategy string

const (
	SplitByCount ChunkStrategy = "count" // split into N equal chunks
	SplitByInput ChunkStrategy = "input" // workload has N sub-tasks
	SplitByNode  ChunkStrategy = "node"  // each node gets full workload
)

// DistributedTask describes one chunk of work for one node.
type DistributedTask struct {
	NodeID      string            `json:"node_id"`
	ChunkIndex  int               `json:"chunk_index"`
	TotalChunks int               `json:"total_chunks"`
	Command     string            `json:"command"` // shell command to run
	Params      map[string]string `json:"params"`  // named parameters
	InputFile   string            `json:"input_file,omitempty"`
	OutputFile  string            `json:"output_file,omitempty"`
}

// ChunkResult is the result of one task chunk from one node.
type ChunkResult struct {
	NodeID     string `json:"node_id"`
	Index      int    `json:"index"`
	Success    bool   `json:"success"`
	Output     string `json:"output"`
	Error      string `json:"error,omitempty"`
	DurationMs int64  `json:"duration_ms"`
}

// MergeFunc combines chunk results into a single output.
type MergeFunc func(results []ChunkResult) string

// DistributedExecutor distributes work across mesh nodes.
type DistributedExecutor struct {
	manager  *fleet.Manager
	registry *fleet.ConnRegistry
	mergeFns map[string]MergeFunc
}

// New creates a distributed executor.
func New(manager *fleet.Manager, registry *fleet.ConnRegistry) *DistributedExecutor {
	return &DistributedExecutor{
		manager:  manager,
		registry: registry,
		mergeFns: map[string]MergeFunc{
			"concat":   mergeConcat,
			"first":    mergeFirst,
			"jsonlist": mergeJSONList,
		},
	}
}

// RegisterMergeFunc adds a custom merge function for a reducer type.
func (de *DistributedExecutor) RegisterMergeFunc(name string, fn MergeFunc) {
	de.mergeFns[name] = fn
}

// ── High-Level API ──

// RunDistributed splits a workload across N nodes and collects results.
// Returns merged output (all chunks combined).
//
// Example:
//
//	result, _ := executor.RunDistributed(ctx, nodes, "grep ERROR *.log", SplitByCount, "concat", timeout)
func (de *DistributedExecutor) RunDistributed(
	ctx context.Context,
	nodeIDs []string,
	command string,
	strategy ChunkStrategy,
	reducer string,
	timeout time.Duration,
) (string, error) {

	if len(nodeIDs) == 0 {
		return "", fmt.Errorf("no nodes available")
	}

	// Generate tasks based on strategy
	tasks := de.generateTasks(nodeIDs, command, strategy)
	slog.Info("Running distributed execution", "chunks", len(tasks), "nodes", len(nodeIDs), "strategy", strategy, "reducer", reducer)

	// Dispatch all tasks in parallel
	results := de.dispatchAll(ctx, tasks, timeout)

	// Merge results
	mergeFn, ok := de.mergeFns[reducer]
	if !ok {
		mergeFn = mergeConcat
	}

	merged := mergeFn(results)

	// Log summary
	successCount := 0
	for _, r := range results {
		if r.Success {
			successCount++
		}
	}
	slog.Info("Distributed execution completed", "success", successCount, "total", len(results), "bytes", len(merged))

	return merged, nil
}

// RunDistributedWithInput runs the same command with different input data on each node.
// inputs is a map of nodeID → input data (passed as PARAM_INPUT env or stdin).
func (de *DistributedExecutor) RunDistributedWithInput(
	ctx context.Context,
	inputs map[string]string,
	command string,
	reducer string,
	timeout time.Duration,
) (string, error) {

	if len(inputs) == 0 {
		return "", fmt.Errorf("no inputs provided")
	}

	var tasks []DistributedTask
	idx := 0
	for nodeID, input := range inputs {
		tasks = append(tasks, DistributedTask{
			NodeID:      nodeID,
			ChunkIndex:  idx,
			TotalChunks: len(inputs),
			Command:     command,
			Params:      map[string]string{"input": input},
		})
		idx++
	}

	slog.Info("Running custom-input tasks", "tasks", len(tasks), "nodes", len(inputs))
	results := de.dispatchAll(ctx, tasks, timeout)

	mergeFn, ok := de.mergeFns[reducer]
	if !ok {
		mergeFn = mergeConcat
	}
	return mergeFn(results), nil
}

// ── Internal ──

func (de *DistributedExecutor) generateTasks(nodeIDs []string, command string, strategy ChunkStrategy) []DistributedTask {
	tasks := make([]DistributedTask, len(nodeIDs))

	for i, nodeID := range nodeIDs {
		cmd := command
		params := map[string]string{}

		switch strategy {
		case SplitByCount:
			// Wrap command with chunk awareness
			// PARAM_TOTAL_CHUNKS and PARAM_CHUNK_INDEX are injected
			params["total_chunks"] = fmt.Sprintf("%d", len(nodeIDs))
			params["chunk_index"] = fmt.Sprintf("%d", i)
		case SplitByInput:
			// Each node gets full command, PARAM_NODE_ID identifies it
			params["node_id"] = nodeID
		case SplitByNode:
			// Each node runs the full workload (idempotent tasks)
			params["chunk_index"] = fmt.Sprintf("%d", i)
			params["total_chunks"] = fmt.Sprintf("%d", len(nodeIDs))
		}

		tasks[i] = DistributedTask{
			NodeID:      nodeID,
			ChunkIndex:  i,
			TotalChunks: len(nodeIDs),
			Command:     cmd,
			Params:      params,
		}
	}
	return tasks
}

func (de *DistributedExecutor) dispatchAll(ctx context.Context, tasks []DistributedTask, timeout time.Duration) []ChunkResult {
	results := make([]ChunkResult, len(tasks))
	var wg sync.WaitGroup

	for i, task := range tasks {
		wg.Add(1)
		go func(idx int, t DistributedTask) {
			defer wg.Done()
			results[idx] = de.dispatchOne(ctx, t, timeout)
		}(i, task)
	}

	wg.Wait()
	return results
}

func (de *DistributedExecutor) dispatchOne(ctx context.Context, task DistributedTask, timeout time.Duration) ChunkResult {
	start := time.Now()

	// Build the command with chunk parameters
	params := make(map[string]string)
	for k, v := range task.Params {
		params[k] = v
	}
	params["cmd"] = task.Command
	params["chunk_index"] = fmt.Sprintf("%d", task.ChunkIndex)
	params["total_chunks"] = fmt.Sprintf("%d", task.TotalChunks)

	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("dist-%s-%d-%d", task.NodeID, task.ChunkIndex, time.Now().UnixNano()),
		Action: "exec",
		Params: params,
	}

	// Dispatch via multiplexed command and wait for the actual execution result.
	// The old path used SendCommand, which only confirmed the WebSocket write.
	// That made cluster execution report "dispatched" without returning stdout.
	resultCh := de.registry.SendCommandMultiplexed(task.NodeID, cmd)

	select {
	case result := <-resultCh:
		out := ChunkResult{
			NodeID:     task.NodeID,
			Index:      task.ChunkIndex,
			Success:    result.Success,
			Output:     result.Output,
			DurationMs: time.Since(start).Milliseconds(),
		}
		if !result.Success {
			out.Error = result.Output
		}
		return out
	case <-time.After(timeout):
		return ChunkResult{
			NodeID:     task.NodeID,
			Index:      task.ChunkIndex,
			Success:    false,
			Error:      "timeout",
			DurationMs: time.Since(start).Milliseconds(),
		}
	case <-ctx.Done():
		return ChunkResult{
			NodeID:     task.NodeID,
			Index:      task.ChunkIndex,
			Success:    false,
			Error:      ctx.Err().Error(),
			DurationMs: time.Since(start).Milliseconds(),
		}
	}
}

// ── Merge Functions ──

func mergeConcat(results []ChunkResult) string {
	var out string
	for _, r := range results {
		if r.Success && r.Output != "" {
			if out != "" {
				out += "\n"
			}
			out += fmt.Sprintf("[%s] %s", r.NodeID, r.Output)
		}
	}
	return out
}

func mergeFirst(results []ChunkResult) string {
	for _, r := range results {
		if r.Success && r.Output != "" {
			return r.Output
		}
	}
	return ""
}

func mergeJSONList(results []ChunkResult) string {
	type entry struct {
		NodeID  string `json:"node_id"`
		Output  string `json:"output"`
		Success bool   `json:"success"`
	}
	entries := make([]entry, 0, len(results))
	for _, r := range results {
		entries = append(entries, entry{
			NodeID:  r.NodeID,
			Output:  r.Output,
			Success: r.Success,
		})
	}
	b, _ := json.Marshal(entries)
	return string(b)
}
