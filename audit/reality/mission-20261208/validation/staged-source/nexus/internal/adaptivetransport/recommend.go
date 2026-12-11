package adaptivetransport

import (
	"fmt"
	"time"
)

// DialPlan is the adaptive transport recommendation for reaching a cell.
type DialPlan struct {
	PathType  PathType   `json:"path_type"`
	Measured  bool       `json:"measured"`
	Fallbacks []PathType `json:"fallbacks,omitempty"`
	Score     float64    `json:"score,omitempty"`
}

// implementedDialPaths are backends turbo/stage can actually use today.
var implementedDialPaths = map[PathType]bool{
	PathProxy:     true,
	PathWebSocket: true,
	PathDirectTCP: true, // mapped to proxy at recommendation time
}

// ObserveTransfer records a real transfer outcome into the shared path brain.
// Unimplemented path types are ignored so they cannot poison rankings.
func (e *Engine) ObserveTransfer(from, to string, path PathType, rtt time.Duration, bytes int, ok bool) {
	if e == nil {
		return
	}
	switch path {
	case PathTunnel, PathWireGuard, PathRelay:
		return
	case PathDirectTCP:
		path = PathProxy
	}
	rttMs := float64(rtt.Milliseconds())
	if rttMs < 1 {
		rttMs = 1
	}
	bw := 0.0
	if ok && bytes > 0 && rtt > 0 {
		bw = (float64(bytes) * 8 / 1e6) / rtt.Seconds()
	}
	loss := 0.0
	if !ok {
		loss = 1.0
	}
	e.RecordPath(from, to, path, rttMs, 0, loss, bw)
	if ok {
		e.RecordSuccess(from, to, path)
	} else {
		e.RecordFailure(from, to, path)
	}
}

// RecommendDial chooses the best implemented dial path for from→to.
// Cold start defaults to proxy then websocket. Direct TCP measurements map to proxy.
func (e *Engine) RecommendDial(from, to string) (*DialPlan, error) {
	if e == nil {
		return nil, fmt.Errorf("nil adaptive transport engine")
	}
	if from == "" {
		from = "core"
	}
	if to == "" {
		return nil, fmt.Errorf("empty destination cell")
	}

	paths := filterImplementedPaths(e.AllPathsTo(from, to))
	// AllPathsTo filters reliability>0.1; also consult BestPath for degraded-but-known routes.
	if bp := e.BestPath(from, to); bp != nil {
		paths = filterImplementedPaths(append([]*PathRecord{bp}, paths...))
	}

	// Dedup by path type keeping best score first (filterImplementedPaths preserves order-ish).
	seen := map[PathType]bool{}
	var ordered []PathType
	var bestScore float64
	measured := false
	for _, p := range paths {
		if p == nil {
			continue
		}
		pt := p.PathType
		if pt == PathDirectTCP {
			pt = PathProxy
		}
		if !implementedDialPaths[pt] || pt == PathDirectTCP {
			continue
		}
		if seen[pt] {
			continue
		}
		seen[pt] = true
		ordered = append(ordered, pt)
		if !measured {
			bestScore = p.PathScore()
			measured = p.Samples > 0 || p.Reliability > 0
		}
	}

	if len(ordered) == 0 {
		return &DialPlan{
			PathType:  PathProxy,
			Measured:  false,
			Fallbacks: []PathType{PathWebSocket},
		}, nil
	}

	// Ensure websocket is always available as fallback when proxy is primary and vice versa.
	primary := ordered[0]
	fallbacks := []PathType{}
	for _, pt := range ordered[1:] {
		fallbacks = appendUniqueType(fallbacks, pt)
	}
	if primary == PathProxy {
		fallbacks = appendUniqueType(fallbacks, PathWebSocket)
	} else if primary == PathWebSocket {
		fallbacks = appendUniqueType(fallbacks, PathProxy)
	}

	return &DialPlan{
		PathType:  primary,
		Measured:  measured,
		Fallbacks: fallbacks,
		Score:     bestScore,
	}, nil
}

func filterImplementedPaths(paths []*PathRecord) []*PathRecord {
	out := make([]*PathRecord, 0, len(paths))
	for _, p := range paths {
		if p == nil {
			continue
		}
		switch p.PathType {
		case PathProxy, PathWebSocket:
			out = append(out, p)
		case PathDirectTCP:
			// Map direct_tcp observations onto proxy for dial planning.
			cp := *p
			cp.PathType = PathProxy
			out = append(out, &cp)
		}
	}
	return out
}

func appendUniqueType(in []PathType, pt PathType) []PathType {
	for _, x := range in {
		if x == pt {
			return in
		}
	}
	return append(in, pt)
}
