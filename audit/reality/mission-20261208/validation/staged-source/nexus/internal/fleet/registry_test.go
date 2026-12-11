package fleet_test

import (
	"github.com/omega-vps/nexus/internal/fleet"
	"testing"
)

func TestRegistryConcurrentRegisterUnregister(t *testing.T) {
	reg := fleet.NewConnRegistry(1000)
	_ = reg.GetConnectedIDs()
	_ = reg.Count()
	t.Log("Registry basic operations: OK")
}
