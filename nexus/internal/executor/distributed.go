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
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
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
	cause      error
}

// MergeFunc combines chunk results into a single output.
type MergeFunc func(results []ChunkResult) string

type commandRegistry interface {
	SendCommandMultiplexed(string, protocol.Command) <-chan protocol.CommandResult
}

// DistributedExecutor distributes work across mesh nodes.
type DistributedExecutor struct {
	manager  *fleet.Manager
	registry commandRegistry
	mergeFns map[string]MergeFunc
}

// New creates a distributed executor.
func New(manager *fleet.Manager, registry *fleet.ConnRegistry) *DistributedExecutor {
	var dispatcher commandRegistry
	if registry != nil {
		dispatcher = registry
	}
	return &DistributedExecutor{
		manager:  manager,
		registry: dispatcher,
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
// Returns merged output and an error if any chunk fails or the context is canceled.
// Partial output remains available to callers even when execution fails.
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

	if err := ctx.Err(); err != nil {
		return "", err
	}
	if timeout <= 0 {
		return "", fmt.Errorf("timeout must be positive")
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

	successCount := 0
	for _, result := range results {
		if result.Success {
			successCount++
		}
	}
	// Capture execution failure before a custom reducer can mutate its input.
	executionErr := distributedResultError(ctx, results)
	merged := mergeFn(results)
	if executionErr == nil {
		executionErr = ctx.Err()
	}

	slog.Info("Distributed execution completed", "success", successCount, "total", len(results), "bytes", len(merged))

	return merged, executionErr
}

// RunDistributedWithInput runs the same command with different input data on each node.
// inputs is a map of nodeID → input data (passed as PARAM_INPUT env and stdin).
// Node IDs are sorted so chunk indices and merged output are deterministic.
// As with RunDistributed, partial output is returned with any execution error.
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

	if err := ctx.Err(); err != nil {
		return "", err
	}
	if timeout <= 0 {
		return "", fmt.Errorf("timeout must be positive")
	}

	nodeIDs := make([]string, 0, len(inputs))
	for nodeID := range inputs {
		nodeIDs = append(nodeIDs, nodeID)
	}
	sort.Strings(nodeIDs)
	tasks := make([]DistributedTask, 0, len(inputs))
	for idx, nodeID := range nodeIDs {
		input := inputs[nodeID]
		tasks = append(tasks, DistributedTask{
			NodeID:      nodeID,
			ChunkIndex:  idx,
			TotalChunks: len(inputs),
			Command:     command,
			Params:      map[string]string{"input": input},
		})
	}

	slog.Info("Running custom-input tasks", "tasks", len(tasks), "nodes", len(inputs))
	results := de.dispatchAll(ctx, tasks, timeout)

	mergeFn, ok := de.mergeFns[reducer]
	if !ok {
		mergeFn = mergeConcat
	}
	executionErr := distributedResultError(ctx, results)
	merged := mergeFn(results)
	if executionErr == nil {
		executionErr = ctx.Err()
	}
	return merged, executionErr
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
	failed := func(err error) ChunkResult {
		return ChunkResult{
			NodeID: task.NodeID, Index: task.ChunkIndex, Error: err.Error(),
			DurationMs: time.Since(start).Milliseconds(), cause: err,
		}
	}
	if err := ctx.Err(); err != nil {
		return failed(err)
	}
	if timeout <= 0 {
		return failed(fmt.Errorf("timeout must be positive"))
	}
	if de.registry == nil {
		return failed(fmt.Errorf("command registry unavailable"))
	}
	taskCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	params := make(map[string]string, len(task.Params)+4)
	for k, v := range task.Params {
		params[k] = v
	}
	params["cmd"] = task.Command
	params["chunk_index"] = fmt.Sprintf("%d", task.ChunkIndex)
	params["total_chunks"] = fmt.Sprintf("%d", task.TotalChunks)
	deadline, _ := taskCtx.Deadline()
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return failed(context.DeadlineExceeded)
	}
	// Existing command parameters carry a relative remote execution limit without
	// changing the wire schema. Legacy agents may ignore it; cancellation of the
	// caller still only guarantees that this collector stops waiting.
	limitMS := remaining / time.Millisecond
	if remaining%time.Millisecond != 0 {
		limitMS++
	}
	params["timeout_ms"] = fmt.Sprintf("%d", limitMS)
	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("dist-%s-%d-%d", task.NodeID, task.ChunkIndex, time.Now().UnixNano()),
		Action: "exec", Params: params,
	}
	if err := taskCtx.Err(); err != nil {
		return failed(err)
	}
	var resultCh <-chan protocol.CommandResult
	if registry, ok := de.registry.(interface {
		SendCommandMultiplexedContext(context.Context, string, protocol.Command) <-chan protocol.CommandResult
	}); ok {
		resultCh = registry.SendCommandMultiplexedContext(taskCtx, task.NodeID, cmd)
	} else {
		// Preserve commandRegistry implementations without context support.
		resultCh = de.registry.SendCommandMultiplexed(task.NodeID, cmd)
	}
	select {
	case result, ok := <-resultCh:
		if err := taskCtx.Err(); err != nil {
			return failed(err)
		}
		if !ok {
			return failed(fmt.Errorf("command result channel closed without a result"))
		}
		out := ChunkResult{
			NodeID: task.NodeID, Index: task.ChunkIndex, Success: result.Success,
			Output: result.Output, DurationMs: time.Since(start).Milliseconds(),
		}
		if !result.Success {
			out.Error = result.Output
		}
		return out
	case <-taskCtx.Done():
		return failed(taskCtx.Err())
	}
}

func chunkFailureDetail(result ChunkResult) string {
	if result.Error != "" {
		return result.Error
	}
	if result.Output != "" {
		return result.Output
	}
	return "execution failed without diagnostics"
}

func distributedResultError(ctx context.Context, results []ChunkResult) error {
	var failures []error
	failed := 0
	for _, result := range results {
		if result.Success {
			continue
		}
		failed++
		cause := result.cause
		if cause == nil {
			cause = errors.New(chunkFailureDetail(result))
		}
		failures = append(failures, fmt.Errorf("node %s chunk %d: %w", result.NodeID, result.Index, cause))
	}
	if err := ctx.Err(); err != nil {
		failures = append(failures, err)
	}
	if len(failures) == 0 {
		return nil
	}
	return fmt.Errorf("distributed execution failed (%d/%d chunks): %w", failed, len(results), errors.Join(failures...))
}

// ── Merge Functions ──

func mergeConcat(results []ChunkResult) string {
	var entries []string
	for _, result := range results {
		if result.Success {
			if result.Output != "" {
				entries = append(entries, fmt.Sprintf("[%s] %s", result.NodeID, result.Output))
			}
			continue
		}
		detail := chunkFailureDetail(result)
		entry := fmt.Sprintf("[%s] FAILED: %s", result.NodeID, detail)
		if result.Output != "" && result.Output != detail {
			entry += "\n" + result.Output
		}
		entries = append(entries, entry)
	}
	return strings.Join(entries, "\n")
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
		Error   string `json:"error,omitempty"`
	}
	entries := make([]entry, 0, len(results))
	for _, r := range results {
		entries = append(entries, entry{
			NodeID:  r.NodeID,
			Output:  r.Output,
			Success: r.Success,
			Error:   r.Error,
		})
	}
	b, _ := json.Marshal(entries)
	return string(b)
}
