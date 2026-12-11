package adapter

import (
	"context"
	"fmt"

	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/protocol"
)

type sandboxAdapter struct {
	executor *deca.Executor
}

func NewSandboxAdapter(executor *deca.Executor) RuntimeAdapter {
	return &sandboxAdapter{executor: executor}
}

func (a *sandboxAdapter) Type() protocol.WorkloadType { return protocol.WorkloadSandbox }
func (a *sandboxAdapter) Name() string                 { return "gVisor Sandbox" }

func (a *sandboxAdapter) Validate(creds map[string]string, resources map[string]string) error {
	if creds["sandbox_image"] == "" {
		return fmt.Errorf("sandbox_image required")
	}
	return nil
}

func (a *sandboxAdapter) Deploy(ctx context.Context, creds deca.Credentials) (*deca.NodeInfo, error) {
	eng, err := a.executor.GetEngine(deca.EngineSandbox)
	if err != nil {
		return nil, fmt.Errorf("sandbox engine: %w", err)
	}
	node, err := eng.Connect(ctx, creds)
	if err != nil {
		return nil, fmt.Errorf("sandbox connect: %w", err)
	}
	return node, nil
}

func (a *sandboxAdapter) Status(ctx context.Context, nodeID string) (deca.EngineStatus, error) {
	eng, _ := a.executor.GetEngine(deca.EngineSandbox)
	return eng.Status(ctx, nodeID)
}

func (a *sandboxAdapter) Stop(ctx context.Context, nodeID string) error {
	eng, _ := a.executor.GetEngine(deca.EngineSandbox)
	return eng.Disconnect(ctx, nodeID)
}

func (a *sandboxAdapter) Cleanup(ctx context.Context, nodeID string, provider string) error {
	eng, _ := a.executor.GetEngine(deca.EngineSandbox)
	if err := eng.Disconnect(ctx, nodeID); err != nil {
		return err
	}
	a.executor.SlotManager().Release(deca.EngineSandbox, provider)
	return nil
}
