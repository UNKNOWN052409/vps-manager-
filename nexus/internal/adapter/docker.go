package adapter

import (
	"context"
	"fmt"

	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/protocol"
)

type dockerAdapter struct {
	executor *deca.Executor
}

func NewDockerAdapter(executor *deca.Executor) RuntimeAdapter {
	return &dockerAdapter{executor: executor}
}

func (a *dockerAdapter) Type() protocol.WorkloadType { return protocol.WorkloadDocker }
func (a *dockerAdapter) Name() string                 { return "Docker Remote" }

func (a *dockerAdapter) Validate(creds map[string]string, resources map[string]string) error {
	if creds["docker_host"] == "" {
		return fmt.Errorf("docker_host required")
	}
	return nil
}

func (a *dockerAdapter) Deploy(ctx context.Context, creds deca.Credentials) (*deca.NodeInfo, error) {
	eng, err := a.executor.GetEngine(deca.EngineDocker)
	if err != nil {
		return nil, fmt.Errorf("docker engine: %w", err)
	}
	node, err := eng.Connect(ctx, creds)
	if err != nil {
		return nil, fmt.Errorf("docker connect: %w", err)
	}
	return node, nil
}

func (a *dockerAdapter) Status(ctx context.Context, nodeID string) (deca.EngineStatus, error) {
	eng, _ := a.executor.GetEngine(deca.EngineDocker)
	return eng.Status(ctx, nodeID)
}

func (a *dockerAdapter) Stop(ctx context.Context, nodeID string) error {
	eng, _ := a.executor.GetEngine(deca.EngineDocker)
	return eng.Disconnect(ctx, nodeID)
}

func (a *dockerAdapter) Cleanup(ctx context.Context, nodeID string, provider string) error {
	eng, _ := a.executor.GetEngine(deca.EngineDocker)
	if err := eng.Disconnect(ctx, nodeID); err != nil {
		return err
	}
	a.executor.SlotManager().Release(deca.EngineDocker, provider)
	return nil
}
