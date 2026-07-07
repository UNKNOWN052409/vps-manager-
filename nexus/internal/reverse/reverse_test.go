package reverse

import (
	"fmt"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

func testManager(name string) *fleet.Manager {
	m, err := fleet.NewManager(fmt.Sprintf("file:%s-%d?mode=memory&cache=shared", name, time.Now().UnixNano()))
	if err != nil {
		panic(err)
	}
	return m
}

func TestPickEgressDoesNotTreatMicrosoftAsMicroCell(t *testing.T) {
	mgr := testManager("reverse-win")
	mgr.UpdateHeartbeat(
		"win-cell",
		"default",
		"windows",
		"Windows Microsoft Windows [Version 10.0.26200.8737] | windows | winget (amd64)",
		"amd64",
		1, 1024, 4096, 100, 200, 0, 0, 0, 0, 10, "peer-win",
	)
	picked := PickEgressNode(mgr, "")
	if picked != "win-cell" {
		t.Fatalf("expected win-cell to be usable egress, got %q", picked)
	}
}

func TestPickEgressSkipsActualMicroCell(t *testing.T) {
	mgr := testManager("reverse-micro")
	mgr.UpdateHeartbeat(
		"micro-cell",
		"default",
		"linux",
		"fabric micro-cell linux",
		"amd64",
		1, 128, 512, 100, 200, 0, 0, 0, 0, 10, "peer-micro",
	)
	picked := PickEgressNode(mgr, "")
	if picked != "" {
		t.Fatalf("expected actual micro-cell to be skipped, got %q", picked)
	}
}
