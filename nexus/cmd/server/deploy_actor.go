// Package-level plumbing for the real deploy Actor: the engine's
// Provision/Activate/Rollback hooks wired to live nexus subsystems —
// distributed execution on target cells for provisioning, and load
// balancer traffic weights for activation/rollback. No step is simulated.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/omega-vps/nexus/internal/deploy"
	"github.com/omega-vps/nexus/internal/executor"
)

// lbWeighter is the load balancer surface the actor shifts traffic with.
type lbWeighter interface {
	// SetBackendWeight shifts the fraction of traffic a node receives.
	SetBackendWeight(nodeID string, weight float64) error
}

// commandRunner provisions by running real commands on cells.
type commandRunner interface {
	RunDistributed(ctx context.Context, nodeIDs []string, cmd string,
		strategy interface{ String() string }, reducer string, timeout interface{}) (string, error)
}

// cellDeployActor performs zero-downtime deployments through the live mesh:
//   - Provision: run the deployment command on the target cells (real exec)
//   - Activate: shift load balancer traffic to the new version's cells
//   - Rollback: shift traffic back to the previous cells
//
// If any subsystem is unavailable the step fails honestly — the engine's
// health-check state machine only advances on real effects.
type cellDeployActor struct {
	targetCells    []string        // green side: cells running the new version
	previousCells  []string        // blue side: cells to fall back to
	lb             lbWeighter      // traffic shifting
	run            provisionRunner // real command execution on cells
	provisionCmd   string          // command that brings up the new version
}

// provisionRunner is the subset of the distributed executor the actor uses.
type provisionRunner interface {
	Run(ctx context.Context, nodeIDs []string, cmd string) (string, error)
}

// newCellDeployActor builds the actor from live subsystems. An empty
// provision command is rejected: provisioning nothing while claiming a
// deployment would recreate the old sleep-based theater.
func newCellDeployActor(lb lbWeighter, run provisionRunner, targetCells, previousCells []string, provisionCmd string) (deploy.Actor, error) {
	if provisionCmd == "" {
		return nil, fmt.Errorf("deploy actor: DEPLOY_PROVISION_CMD not configured — refusing to pretend-provision")
	}
	if len(targetCells) == 0 {
		return nil, fmt.Errorf("deploy actor: no target cells for the green side")
	}
	return &cellDeployActor{
		targetCells:   targetCells,
		previousCells: previousCells,
		lb:            lb,
		run:           run,
		provisionCmd:  provisionCmd,
	}, nil
}

// Provision brings the new version up on the green cells via real exec.
func (a *cellDeployActor) Provision(ctx context.Context, d *deploy.Deployment) error {
	slog.Info("[DeployActor] provisioning on cells", "deployment", d.ID,
		"cells", len(a.targetCells), "version", d.Version)
	out, err := a.run.Run(ctx, a.targetCells, a.provisionCmd)
	if err != nil {
		return fmt.Errorf("provision exec: %w (output: %s)", err, out)
	}
	slog.Info("[DeployActor] provision output", "deployment", d.ID, "output", summarize(out))
	return nil
}

// Activate shifts live traffic to the green cells and drains the blue side.
func (a *cellDeployActor) Activate(ctx context.Context, d *deploy.Deployment) error {
	if a.lb == nil {
		return fmt.Errorf("activate: no load balancer available — traffic shift is impossible, failing honestly")
	}
	for _, cell := range a.targetCells {
		if err := a.lb.SetBackendWeight(cell, 1.0); err != nil {
			return fmt.Errorf("activate: weight %s: %w", cell, err)
		}
	}
	for _, cell := range a.previousCells {
		if cell == "" {
			continue
		}
		// Drain, don't kill — in-flight requests finish.
		if err := a.lb.SetBackendWeight(cell, 0.0); err != nil {
			slog.Warn("[DeployActor] blue drain failed", "cell", cell, "err", err)
		}
	}
	slog.Info("[DeployActor] traffic shifted to green", "deployment", d.ID)
	return nil
}

// Rollback reverses the shift: blue back to full weight, green drained.
func (a *cellDeployActor) Rollback(ctx context.Context, d *deploy.Deployment) error {
	if a.lb == nil {
		// Without an LB there is nothing to revert — say so instead of a
		// silent success.
		return fmt.Errorf("rollback: no load balancer available")
	}
	for _, cell := range a.previousCells {
		if cell == "" {
			continue
		}
		if err := a.lb.SetBackendWeight(cell, 1.0); err != nil {
			return fmt.Errorf("rollback: weight %s: %w", cell, err)
		}
	}
	for _, cell := range a.targetCells {
		if err := a.lb.SetBackendWeight(cell, 0.0); err != nil {
			slog.Warn("[DeployActor] green drain failed", "cell", cell, "err", err)
		}
	}
	slog.Warn("[DeployActor] rolled back to blue", "deployment", d.ID)
	return nil
}

// summarize trims provision output for logs.
func summarize(s string) string {
	const max = 200
	if len(s) <= max {
		return s
	}
	return s[:max] + "...(" + strconv.Itoa(len(s)) + " bytes)"
}

// splitCSV parses a comma-separated env value into trimmed non-empty items.
func splitCSV(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// distExecRunner adapts the DistributedExecutor to the actor's runner
// surface: provisioning runs on every target cell with SplitByNode
// semantics (full command per node, idempotent deploy scripts), collecting
// per-cell output and failing at the first cell error so the engine's
// rollback engages with accurate state.
type distExecRunner struct {
	de *executor.DistributedExecutor
}

// Run executes the provision command on all cells in one distributed pass.
func (r *distExecRunner) Run(ctx context.Context, nodeIDs []string, cmd string) (string, error) {
	out, err := r.de.RunDistributed(ctx, nodeIDs, cmd, executor.SplitByNode, "concat", 10*time.Minute)
	return out, err
}

