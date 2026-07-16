package adapter

import (
	"context"
	"fmt"

	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/protocol"
)

type customAdapter struct {
	executor *deca.Executor
}

func NewCustomAdapter(executor *deca.Executor) RuntimeAdapter {
	return &customAdapter{executor: executor}
}

func (a *customAdapter) Type() protocol.WorkloadType { return protocol.WorkloadCustom }
func (a *customAdapter) Name() string                 { return "Custom Script" }

func (a *customAdapter) Validate(creds map[string]string, resources map[string]string) error {
	if creds["custom_script"] == "" {
		return fmt.Errorf("custom_script required")
	}
	return nil
}

func (a *customAdapter) Deploy(ctx context.Context, creds deca.Credentials) (*deca.NodeInfo, error) {
	eng, err := a.executor.GetEngine(deca.EngineCustom)
	if err != nil {
		return nil, fmt.Errorf("custom engine: %w", err)
	}
	node, err := eng.Connect(ctx, creds)
	if err != nil {
		return nil, fmt.Errorf("custom connect: %w", err)
	}
	return node, nil
}

func (a *customAdapter) Status(ctx context.Context, nodeID string) (deca.EngineStatus, error) {
	eng, _ := a.executor.GetEngine(deca.EngineCustom)
	return eng.Status(ctx, nodeID)
}

func (a *customAdapter) Stop(ctx context.Context, nodeID string) error {
	eng, _ := a.executor.GetEngine(deca.EngineCustom)
	return eng.Disconnect(ctx, nodeID)
}

func (a *customAdapter) Cleanup(ctx context.Context, nodeID string, provider string) error {
	eng, _ := a.executor.GetEngine(deca.EngineCustom)
	if err := eng.Disconnect(ctx, nodeID); err != nil {
		return err
	}
	a.executor.SlotManager().Release(deca.EngineCustom, provider)
	return nil
}
