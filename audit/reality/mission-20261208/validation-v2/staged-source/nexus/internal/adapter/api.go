package adapter

import (
	"context"
	"fmt"

	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/protocol"
)

type apiAdapter struct {
	executor *deca.Executor
}

func NewAPIAdapter(executor *deca.Executor) RuntimeAdapter {
	return &apiAdapter{executor: executor}
}

func (a *apiAdapter) Type() protocol.WorkloadType { return protocol.WorkloadAPI }
func (a *apiAdapter) Name() string                 { return "Cloud GPU API" }

func (a *apiAdapter) Validate(creds map[string]string, resources map[string]string) error {
	if creds["api_key"] == "" {
		return fmt.Errorf("api_key required")
	}
	return nil
}

func (a *apiAdapter) Deploy(ctx context.Context, creds deca.Credentials) (*deca.NodeInfo, error) {
	eng, err := a.executor.GetEngine(deca.EngineAPI)
	if err != nil {
		return nil, fmt.Errorf("api engine: %w", err)
	}
	node, err := eng.Connect(ctx, creds)
	if err != nil {
		return nil, fmt.Errorf("api connect: %w", err)
	}
	return node, nil
}

func (a *apiAdapter) Status(ctx context.Context, nodeID string) (deca.EngineStatus, error) {
	eng, _ := a.executor.GetEngine(deca.EngineAPI)
	return eng.Status(ctx, nodeID)
}

func (a *apiAdapter) Stop(ctx context.Context, nodeID string) error {
	eng, _ := a.executor.GetEngine(deca.EngineAPI)
	return eng.Disconnect(ctx, nodeID)
}

func (a *apiAdapter) Cleanup(ctx context.Context, nodeID string, provider string) error {
	eng, _ := a.executor.GetEngine(deca.EngineAPI)
	if err := eng.Disconnect(ctx, nodeID); err != nil {
		return err
	}
	a.executor.SlotManager().Release(deca.EngineAPI, provider)
	return nil
}
