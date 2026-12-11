package main

import (
	"context"
	"fmt"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/intent"
)

// Deployment intentionally broadcasts to every currently eligible fleet target.
// This is separate from single-target planning and the explicit admin exec route.
type deploymentNodeReader interface {
	ListNodes() []*fleet.Node
	GetNode(string) *fleet.Node
}

// newAdmittedDeploymentHandler is the production deploy lifecycle callback. It
// applies only default CPU/RAM policy floors; goal/payload text cannot imply GPU
// demand. Current fleet snapshots are checked at executor entry, not list time.
func newAdmittedDeploymentHandler(nodes deploymentNodeReader, run func(context.Context, []string, string) (string, error), record func(string, string, string), now func() time.Time) intent.StepHandler {
	return func(ctx context.Context, step *intent.ExecutionStep, it *intent.Intent) error {
		report := func(message string) {
			if record != nil {
				record(it.ID, step.ID, message)
			}
		}
		fail := func(err error) error {
			step.Result = fmt.Sprintf("deploy failed: %v", err)
			report(step.Result)
			return err
		}
		report("Deploying: " + it.Payload)
		if nodes == nil || run == nil || now == nil {
			return fail(fmt.Errorf("deployment admission dependency unavailable"))
		}
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		policy, err := newPlannerAdmissionPolicy("deployment", false, 0)
		if err != nil {
			return fail(err)
		}

		// List snapshots supply candidate identities only. Re-fetch each candidate
		// so stale ALIVE/status/capacity in an earlier list cannot authorize work.
		seen := make(map[string]bool)
		var current []*fleet.Node
		for _, candidate := range nodes.ListNodes() {
			if candidate == nil || candidate.ID == "" || seen[candidate.ID] {
				continue
			}
			seen[candidate.ID] = true
			node := nodes.GetNode(candidate.ID)
			if node != nil && node.ID == candidate.ID {
				current = append(current, node)
			}
		}
		// Read the clock after lookups: lookup delay cannot refresh or hide an
		// expired original capacity timestamp. No receipt time is substituted.
		dispatchAt := now()
		nodeIDs := make([]string, 0, len(current))
		for _, node := range current {
			if policy.checkNode(node, dispatchAt) == nil {
				nodeIDs = append(nodeIDs, node.ID)
			}
		}
		if len(nodeIDs) == 0 {
			return fail(fmt.Errorf("no deployment Cells satisfy fresh ALIVE typed CPU/RAM policy floors"))
		}
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		result, err := run(ctx, nodeIDs, "deploy:"+it.Payload)
		if err != nil {
			return fail(err)
		}
		step.Result = fmt.Sprintf("deployed to %d Cells: %s", len(nodeIDs), result)
		report(step.Result)
		return nil
	}
}
