package adapter

import (
	"context"
	"fmt"

	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/protocol"
)

type lightningAdapter struct {
	executor *deca.Executor
}

func NewLightningAdapter(executor *deca.Executor) RuntimeAdapter {
	return &lightningAdapter{executor: executor}
}

func (a *lightningAdapter) Type() protocol.WorkloadType { return protocol.WorkloadLightningAI }
func (a *lightningAdapter) Name() string                 { return "Lightning AI" }

func (a *lightningAdapter) Validate(creds map[string]string, resources map[string]string) error {
	if creds["lightning_token"] == "" {
		return fmt.Errorf("lightning_token required")
	}
	return nil
}

func (a *lightningAdapter) Deploy(ctx context.Context, creds deca.Credentials) (*deca.NodeInfo, error) {
	eng, err := a.executor.GetEngine(deca.EngineLightning)
	if err != nil {
		return nil, fmt.Errorf("lightning engine: %w", err)
	}
	node, err := eng.Connect(ctx, creds)
	if err != nil {
		return nil, fmt.Errorf("lightning connect: %w", err)
	}
	return node, nil
}

func (a *lightningAdapter) Status(ctx context.Context, nodeID string) (deca.EngineStatus, error) {
	eng, _ := a.executor.GetEngine(deca.EngineLightning)
	return eng.Status(ctx, nodeID)
}

func (a *lightningAdapter) Stop(ctx context.Context, nodeID string) error {
	eng, _ := a.executor.GetEngine(deca.EngineLightning)
	return eng.Disconnect(ctx, nodeID)
}

func (a *lightningAdapter) Cleanup(ctx context.Context, nodeID string, provider string) error {
	eng, _ := a.executor.GetEngine(deca.EngineLightning)
	if err := eng.Disconnect(ctx, nodeID); err != nil {
		return err
	}
	a.executor.SlotManager().Release(deca.EngineLightning, provider)
	return nil
}
