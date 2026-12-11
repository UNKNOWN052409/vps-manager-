package reverse

import (
	"context"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/adaptivetransport"
	"github.com/omega-vps/nexus/internal/fleet"
)

// transportAdapter bridges *adaptivetransport.Engine to fleet.TransportObserver.
type transportAdapter struct {
	eng    *adaptivetransport.Engine
	coreID string
}

func (a *transportAdapter) ObserveTransfer(from, to, pathType string, rtt time.Duration, bytes int, ok bool) {
	// normalize pathType string -> adaptivetransport.PathType
	pt := adaptivetransport.PathWebSocket
	if pathType == "direct" || pathType == string(adaptivetransport.PathDirectTCP) {
		pt = adaptivetransport.PathDirectTCP
	}
	a.eng.ObserveTransfer(from, to, pt, rtt, bytes, ok)
}

func TestHub_SetTransport_ObservesOfflineDialFailure(t *testing.T) {
	reg := fleet.NewConnRegistry(4)
	h := NewHub(reg)
	eng := adaptivetransport.New()
	h.SetTransport(&transportAdapter{eng: eng, coreID: "core-rev"}, "core-rev")

	// No registered cell → SendEnvelope fails → Dial fails → ObserveTransfer failure.
	_, err := h.Dial(context.Background(), "cell-missing", "example.com:443")
	if err == nil {
		t.Fatal("expected dial failure for offline cell")
	}
	recs := eng.AllPathsTo("core-rev", "cell-missing")
	if len(recs) == 0 {
		t.Fatal("expected adaptive transport observation on dial failure")
	}
	found := false
	for _, r := range recs {
		if r != nil && r.PathType == adaptivetransport.PathWebSocket && r.PacketLoss > 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected websocket failure sample, got %+v", recs)
	}
}

func TestProxy_Observe_FeedsAdaptiveTransport(t *testing.T) {
	reg := fleet.NewConnRegistry(4)
	h := NewHub(reg)
	eng := adaptivetransport.New()
	h.SetTransport(&transportAdapter{eng: eng, coreID: "core-proxy"}, "core-proxy")
	p := &Proxy{Hub: h}
	p.observe("cell-x", 4096, 25*time.Millisecond, nil)
	plan, err := eng.RecommendDial("core-proxy", "cell-x")
	if err != nil {
		t.Fatalf("RecommendDial: %v", err)
	}
	if !plan.Measured || plan.PathType != adaptivetransport.PathWebSocket {
		t.Fatalf("plan=%+v want measured websocket", plan)
	}
}
