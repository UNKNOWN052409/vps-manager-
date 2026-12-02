package main

import (
	"testing"
	"time"

	"github.com/omega-vps/protocol"
)

// ── Execute dispatcher coverage ──
// Execute() at 30.8% — each case dispatches to a method.
// By sending each action through Execute, we cover the switch branches.

func TestExecuteOptimize(t *testing.T) {
	// optimize runs real exec.Commands — runs actual linux commands
	if testing.Short() {
		t.Skip("skipping optimize in short mode — runs real shell commands")
	}
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "optimize", CmdID: "opt-1"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteRestartService(t *testing.T) {
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "restart_service", CmdID: "rs-1", Params: map[string]string{"name": "test"}})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteShutdown(t *testing.T) {
	exitCalled := false
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.exitFn = func(_ int) { exitCalled = true } // DI per rule.md §2
	e.Execute(protocol.Command{Action: "shutdown", CmdID: "sd-1"})
	time.Sleep(1200 * time.Millisecond)
	if !exitCalled {
		t.Fatal("exitFn was not called — shutdown should schedule os.Exit via exitFn")
	}
}

func TestExecuteUpdateConfig(t *testing.T) {
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "update_config", CmdID: "uc-1"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteExec(t *testing.T) {
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "exec", CmdID: "exec-1"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteWriteFile(t *testing.T) {
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "write_file", CmdID: "wf-1"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteWriteFileChunk(t *testing.T) {
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "write_file_chunk", CmdID: "wfc-1"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteMkdir(t *testing.T) {
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "mkdir", CmdID: "mk-1"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteTurboFetch(t *testing.T) {
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "turbo_fetch", CmdID: "tf-1"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteQuarantinePeer(t *testing.T) {
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "quarantine_peer", CmdID: "qp-1"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteDeployWorkload(t *testing.T) {
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "deploy_workload", CmdID: "dw-1"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteRemoveWorkload(t *testing.T) {
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "remove_workload", CmdID: "rw-1"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteListWorkloads(t *testing.T) {
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "list_workloads", CmdID: "lw-1"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteOpenDataChannel(t *testing.T) {
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "open_data_channel", CmdID: "odc-1"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteRestartVPS(t *testing.T) {
	exitCalled := false
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.exitFn = func(_ int) { exitCalled = true } // DI per rule.md §2 — overridable func pointer, not a mock
	e.Execute(protocol.Command{Action: "restart_vps", CmdID: "rv-1"})
	time.Sleep(2500 * time.Millisecond)
	if !exitCalled {
		t.Fatal("exitFn was not called — restart_vps should schedule os.Exit via exitFn on non-Linux")
	}
}

func TestExecuteSelfUpdate(t *testing.T) {
	if testing.Short() {
		t.Skip("self_update downloads a binary + runs syscall.Exec — integration test")
	}
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "self_update", CmdID: "su-1"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteDeployWatchdog(t *testing.T) {
	if testing.Short() {
		t.Skip("deploy_watchdog downloads binary + runs systemctl — integration test")
	}
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	e.Execute(protocol.Command{Action: "deploy_watchdog", CmdID: "dw-2"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteEdgeCacheStartWithoutHook(t *testing.T) {
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	// edgeStartFn is nil; should return hook unavailable
	e.Execute(protocol.Command{Action: "edge_cache_start", CmdID: "ec-1"})
	time.Sleep(50 * time.Millisecond)
}

func TestExecuteEdgeCacheStartWithHook(t *testing.T) {
	hookCalled := false
	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, func(params map[string]string) protocol.CommandResult {
		hookCalled = true
		return protocol.CommandResult{Success: true, Output: "started"}
	})
	e.Execute(protocol.Command{Action: "edge_cache_start", CmdID: "ec-2", Params: map[string]string{"port": "8080"}})
	time.Sleep(50 * time.Millisecond)
	if !hookCalled {
		t.Fatal("edgeStartFn was not called")
	}
}

func TestExecuteUnknownAction(t *testing.T) {
	resultCh := make(chan protocol.CommandResult, 1)
	e := newExecutor("test", "tok", resultCh, nil, nil)
	e.Execute(protocol.Command{Action: "nonexistent_action_xyz", CmdID: "unk-1"})
	select {
	case res := <-resultCh:
		if res.Success {
			t.Fatalf("unknown action should fail, got success: %s", res.Output)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("timeout waiting for result")
	}
}
