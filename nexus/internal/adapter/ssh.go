package adapter

import (
	"context"
	"fmt"

	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/protocol"
)

type sshAdapter struct {
	executor *deca.Executor
}

func NewSSHAdapter(executor *deca.Executor) RuntimeAdapter {
	return &sshAdapter{executor: executor}
}

func (a *sshAdapter) Type() protocol.WorkloadType { return protocol.WorkloadSSH }
func (a *sshAdapter) Name() string                 { return "SSH Direct" }

func (a *sshAdapter) Validate(creds map[string]string, resources map[string]string) error {
	if creds["ssh_host"] == "" {
		return fmt.Errorf("ssh_host required")
	}
	return nil
}

func (a *sshAdapter) Deploy(ctx context.Context, creds deca.Credentials) (*deca.NodeInfo, error) {
	eng, err := a.executor.GetEngine(deca.EngineSSH)
	if err != nil {
		return nil, fmt.Errorf("ssh engine: %w", err)
	}
	node, err := eng.Connect(ctx, creds)
	if err != nil {
		return nil, fmt.Errorf("ssh connect: %w", err)
	}
	return node, nil
}

func (a *sshAdapter) Status(ctx context.Context, nodeID string) (deca.EngineStatus, error) {
	eng, _ := a.executor.GetEngine(deca.EngineSSH)
	return eng.Status(ctx, nodeID)
}

func (a *sshAdapter) Stop(ctx context.Context, nodeID string) error {
	eng, _ := a.executor.GetEngine(deca.EngineSSH)
	return eng.Disconnect(ctx, nodeID)
}

func (a *sshAdapter) Cleanup(ctx context.Context, nodeID string, provider string) error {
	eng, _ := a.executor.GetEngine(deca.EngineSSH)
	if err := eng.Disconnect(ctx, nodeID); err != nil {
		return err
	}
	a.executor.SlotManager().Release(deca.EngineSSH, provider)
	return nil
}
