// Package adapter — VPS Bridge adapter (#11)
//
// Connects to VPS instances through APK/VPN tunnel or fabric-bridge binary.
// Uses real tunnel connections — no mocks.

package adapter

import (
	"context"
	"fmt"

	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/protocol"
)

type vpsBridgeAdapter struct {
	executor *deca.Executor
}

func NewVPSBridgeAdapter(executor *deca.Executor) RuntimeAdapter {
	return &vpsBridgeAdapter{executor: executor}
}

func (a *vpsBridgeAdapter) Type() protocol.WorkloadType { return protocol.WorkloadVPSBridge }
func (a *vpsBridgeAdapter) Name() string                 { return "VPS Bridge" }

func (a *vpsBridgeAdapter) Validate(creds map[string]string, resources map[string]string) error {
	if creds["tunnel_url"] == "" {
		return fmt.Errorf("tunnel_url required for VPS Bridge")
	}
	return nil
}

func (a *vpsBridgeAdapter) Deploy(ctx context.Context, creds deca.Credentials) (*deca.NodeInfo, error) {
	eng, err := a.executor.GetEngine(deca.EngineVPSBridge)
	if err != nil {
		return nil, fmt.Errorf("vps_bridge engine: %w", err)
	}
	node, err := eng.Connect(ctx, creds)
	if err != nil {
		return nil, fmt.Errorf("vps_bridge connect: %w", err)
	}
	return node, nil
}

func (a *vpsBridgeAdapter) Status(ctx context.Context, nodeID string) (deca.EngineStatus, error) {
	eng, _ := a.executor.GetEngine(deca.EngineVPSBridge)
	return eng.Status(ctx, nodeID)
}

func (a *vpsBridgeAdapter) Stop(ctx context.Context, nodeID string) error {
	eng, _ := a.executor.GetEngine(deca.EngineVPSBridge)
	return eng.Disconnect(ctx, nodeID)
}

func (a *vpsBridgeAdapter) Cleanup(ctx context.Context, nodeID string, provider string) error {
	eng, _ := a.executor.GetEngine(deca.EngineVPSBridge)
	if err := eng.Disconnect(ctx, nodeID); err != nil {
		return err
	}
	a.executor.SlotManager().Release(deca.EngineVPSBridge, provider)
	return nil
}
