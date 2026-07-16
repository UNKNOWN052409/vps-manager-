package adapter

import (
	"context"
	"fmt"

	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/protocol"
)

type colabAdapter struct {
	executor *deca.Executor
}

func NewColabAdapter(executor *deca.Executor) RuntimeAdapter {
	return &colabAdapter{executor: executor}
}

func (a *colabAdapter) Type() protocol.WorkloadType { return protocol.WorkloadColab }
func (a *colabAdapter) Name() string                 { return "Google Colab" }

func (a *colabAdapter) Validate(creds map[string]string, resources map[string]string) error {
	if creds["colab_cookie"] == "" {
		return fmt.Errorf("colab_cookie required")
	}
	return nil
}

func (a *colabAdapter) Deploy(ctx context.Context, creds deca.Credentials) (*deca.NodeInfo, error) {
	eng, err := a.executor.GetEngine(deca.EngineColab)
	if err != nil {
		return nil, fmt.Errorf("colab engine: %w", err)
	}
	node, err := eng.Connect(ctx, creds)
	if err != nil {
		return nil, fmt.Errorf("colab connect: %w", err)
	}
	return node, nil
}

func (a *colabAdapter) Status(ctx context.Context, nodeID string) (deca.EngineStatus, error) {
	eng, _ := a.executor.GetEngine(deca.EngineColab)
	return eng.Status(ctx, nodeID)
}

func (a *colabAdapter) Stop(ctx context.Context, nodeID string) error {
	eng, _ := a.executor.GetEngine(deca.EngineColab)
	return eng.Disconnect(ctx, nodeID)
}

func (a *colabAdapter) Cleanup(ctx context.Context, nodeID string, provider string) error {
	eng, _ := a.executor.GetEngine(deca.EngineColab)
	if err := eng.Disconnect(ctx, nodeID); err != nil {
		return err
	}
	a.executor.SlotManager().Release(deca.EngineColab, provider)
	return nil
}
