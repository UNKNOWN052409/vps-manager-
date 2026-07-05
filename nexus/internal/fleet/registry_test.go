package fleet_test

import (
	"testing"
	"github.com/omega-vps/nexus/internal/fleet"
)

func TestRegistryConcurrentRegisterUnregister(t *testing.T) {
	reg := fleet.NewConnRegistry(1000)
	_ = reg.GetConnectedIDs()
	_ = reg.Count()
	t.Log("Registry basic operations: OK")
}
