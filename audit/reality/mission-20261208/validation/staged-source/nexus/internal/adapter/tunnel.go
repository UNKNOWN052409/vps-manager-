package adapter

import (
	"context"
	"fmt"

	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/protocol"
)

type tunnelAdapter struct {
	executor *deca.Executor
}

func NewTunnelAdapter(executor *deca.Executor) RuntimeAdapter {
	return &tunnelAdapter{executor: executor}
}

func (a *tunnelAdapter) Type() protocol.WorkloadType { return protocol.WorkloadTunnel }
func (a *tunnelAdapter) Name() string                 { return "Proxy/Tunnel" }

func (a *tunnelAdapter) Validate(creds map[string]string, resources map[string]string) error {
	if creds["tunnel_type"] == "" {
		return fmt.Errorf("tunnel_type required")
	}
	return nil
}

func (a *tunnelAdapter) Deploy(ctx context.Context, creds deca.Credentials) (*deca.NodeInfo, error) {
	eng, err := a.executor.GetEngine(deca.EngineTunnel)
	if err != nil {
		return nil, fmt.Errorf("tunnel engine: %w", err)
	}
	node, err := eng.Connect(ctx, creds)
	if err != nil {
		return nil, fmt.Errorf("tunnel connect: %w", err)
	}
	return node, nil
}

func (a *tunnelAdapter) Status(ctx context.Context, nodeID string) (deca.EngineStatus, error) {
	eng, _ := a.executor.GetEngine(deca.EngineTunnel)
	return eng.Status(ctx, nodeID)
}

func (a *tunnelAdapter) Stop(ctx context.Context, nodeID string) error {
	eng, _ := a.executor.GetEngine(deca.EngineTunnel)
	return eng.Disconnect(ctx, nodeID)
}

func (a *tunnelAdapter) Cleanup(ctx context.Context, nodeID string, provider string) error {
	eng, _ := a.executor.GetEngine(deca.EngineTunnel)
	if err := eng.Disconnect(ctx, nodeID); err != nil {
		return err
	}
	a.executor.SlotManager().Release(deca.EngineTunnel, provider)
	return nil
}
