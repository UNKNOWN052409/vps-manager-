package adapter

import (
	"context"
	"fmt"

	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/protocol"
)

type wsagentAdapter struct {
	executor *deca.Executor
}

func NewWSAgentAdapter(executor *deca.Executor) RuntimeAdapter {
	return &wsagentAdapter{executor: executor}
}

func (a *wsagentAdapter) Type() protocol.WorkloadType { return protocol.WorkloadWSAgent }
func (a *wsagentAdapter) Name() string                 { return "WS Agent (Sentry)" }

func (a *wsagentAdapter) Validate(creds map[string]string, resources map[string]string) error {
	if creds["nexus_addr"] == "" {
		return fmt.Errorf("nexus_addr required for WS Agent")
	}
	return nil
}

func (a *wsagentAdapter) Deploy(ctx context.Context, creds deca.Credentials) (*deca.NodeInfo, error) {
	eng, err := a.executor.GetEngine(deca.EngineWSAgent)
	if err != nil {
		return nil, fmt.Errorf("wsagent engine: %w", err)
	}
	node, err := eng.Connect(ctx, creds)
	if err != nil {
		return nil, fmt.Errorf("wsagent connect: %w", err)
	}
	return node, nil
}

func (a *wsagentAdapter) Status(ctx context.Context, nodeID string) (deca.EngineStatus, error) {
	eng, _ := a.executor.GetEngine(deca.EngineWSAgent)
	return eng.Status(ctx, nodeID)
}

func (a *wsagentAdapter) Stop(ctx context.Context, nodeID string) error {
	eng, _ := a.executor.GetEngine(deca.EngineWSAgent)
	return eng.Disconnect(ctx, nodeID)
}

func (a *wsagentAdapter) Cleanup(ctx context.Context, nodeID string, provider string) error {
	eng, _ := a.executor.GetEngine(deca.EngineWSAgent)
	if err := eng.Disconnect(ctx, nodeID); err != nil {
		return err
	}
	a.executor.SlotManager().Release(deca.EngineWSAgent, provider)
	return nil
}
