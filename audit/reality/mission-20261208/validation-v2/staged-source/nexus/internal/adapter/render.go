package adapter

import (
	"context"
	"fmt"

	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/protocol"
)

type renderAdapter struct {
	executor *deca.Executor
}

func NewRenderAdapter(executor *deca.Executor) RuntimeAdapter {
	return &renderAdapter{executor: executor}
}

func (a *renderAdapter) Type() protocol.WorkloadType { return protocol.WorkloadRender }
func (a *renderAdapter) Name() string                 { return "Render Farm" }

func (a *renderAdapter) Validate(creds map[string]string, resources map[string]string) error {
	if creds["render_url"] == "" {
		return fmt.Errorf("render_url required")
	}
	return nil
}

func (a *renderAdapter) Deploy(ctx context.Context, creds deca.Credentials) (*deca.NodeInfo, error) {
	eng, err := a.executor.GetEngine(deca.EngineRender)
	if err != nil {
		return nil, fmt.Errorf("render engine: %w", err)
	}
	node, err := eng.Connect(ctx, creds)
	if err != nil {
		return nil, fmt.Errorf("render connect: %w", err)
	}
	return node, nil
}

func (a *renderAdapter) Status(ctx context.Context, nodeID string) (deca.EngineStatus, error) {
	eng, _ := a.executor.GetEngine(deca.EngineRender)
	return eng.Status(ctx, nodeID)
}

func (a *renderAdapter) Stop(ctx context.Context, nodeID string) error {
	eng, _ := a.executor.GetEngine(deca.EngineRender)
	return eng.Disconnect(ctx, nodeID)
}

func (a *renderAdapter) Cleanup(ctx context.Context, nodeID string, provider string) error {
	eng, _ := a.executor.GetEngine(deca.EngineRender)
	if err := eng.Disconnect(ctx, nodeID); err != nil {
		return err
	}
	a.executor.SlotManager().Release(deca.EngineRender, provider)
	return nil
}
