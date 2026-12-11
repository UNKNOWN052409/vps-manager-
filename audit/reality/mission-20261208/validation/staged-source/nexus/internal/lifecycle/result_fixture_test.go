package lifecycle

import (
	"fmt"
	"testing"
	"time"

	"github.com/omega-vps/protocol"
)

func TestLifecycleCellFixtureDeliversValidatedResults(t *testing.T) {
	s := newLifecycleStackFixture(t)
	s.registerCellWS(t, "fixture-cell")

	cases := []struct {
		name    string
		command protocol.Command
		success bool
		output  string
	}{
		{
			name: "valid_deploy",
			command: protocol.Command{
				CmdID:  "fixture-valid-deploy",
				Action: "deploy_workload",
				Params: map[string]string{"workload_id": "fixture-workload", "workload_type": "ssh"},
			},
			success: true,
			output:  "command accepted: deploy_workload",
		},
		{
			name: "invalid_deploy",
			command: protocol.Command{
				CmdID:  "fixture-invalid-deploy",
				Action: "deploy_workload",
				Params: map[string]string{"workload_type": "ssh"},
			},
			output: "missing workload_id",
		},
		{
			name: "valid_remove",
			command: protocol.Command{
				CmdID:  "fixture-valid-remove",
				Action: "remove_workload",
				Params: map[string]string{"workload_id": "fixture-workload"},
			},
			success: true,
			output:  "command accepted: remove_workload",
		},
		{
			name: "invalid_remove",
			command: protocol.Command{
				CmdID:  "fixture-invalid-remove",
				Action: "remove_workload",
				Params: map[string]string{"workload_id": "../invalid"},
			},
			output: "invalid workload_id",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			results := s.Reg.SendCommandMultiplexed("fixture-cell", tc.command)
			select {
			case got := <-results:
				if got.CmdID != tc.command.CmdID || got.Success != tc.success || got.Output != tc.output {
					t.Fatalf("result = %+v; want cmd=%s success=%t output=%q", got, tc.command.CmdID, tc.success, tc.output)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("fixture did not deliver the registered cell's result")
			}
			if pending := s.Reg.PendingCount(); pending != 0 {
				t.Fatalf("completed result left %d pending commands", pending)
			}
		})
	}
}

func TestLifecycleCellFixtureMultiplexesResults(t *testing.T) {
	s := newLifecycleStackFixture(t)
	nodes := []string{"fixture-a", "fixture-b"}
	for _, nodeID := range nodes {
		s.registerCellWS(t, nodeID)
	}

	type pendingResult struct {
		cmdID   string
		results <-chan protocol.CommandResult
		success bool
		output  string
	}
	var pending []pendingResult
	for i := 0; i < 12; i++ {
		cmd := protocol.Command{CmdID: fmt.Sprintf("fixture-multiplex-%d", i), Action: "exec"}
		valid := i%3 != 0
		output := "missing cmd parameter"
		if valid {
			cmd.Params = map[string]string{"cmd": "fixture-validation-only"}
			output = "command accepted: exec"
		}
		pending = append(pending, pendingResult{
			cmdID:   cmd.CmdID,
			results: s.Reg.SendCommandMultiplexed(nodes[i%len(nodes)], cmd),
			success: valid,
			output:  output,
		})
	}

	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for _, want := range pending {
		select {
		case got := <-want.results:
			if got.CmdID != want.cmdID || got.Success != want.success || got.Output != want.output {
				t.Fatalf("result = %+v; want cmd=%s success=%t output=%q", got, want.cmdID, want.success, want.output)
			}
		case <-deadline.C:
			t.Fatalf("missing multiplexed result for %s; pending=%d", want.cmdID, s.Reg.PendingCount())
		}
	}
	if count := s.Reg.PendingCount(); count != 0 {
		t.Fatalf("completed batch left %d pending commands", count)
	}
}
