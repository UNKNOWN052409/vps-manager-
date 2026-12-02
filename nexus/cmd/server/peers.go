// Package main — see main.go for server entry point.
package main

import (
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	dash "github.com/omega-vps/nexus/internal/dashboard"
	"github.com/omega-vps/nexus/internal/controller"
)

// peerStatsData aggregates node data polled from peer Nexus instances.
type peerStatsData struct {
	Total        int     `json:"total"`
	Alive        int     `json:"alive"`
	Crashed      int     `json:"crashed"`
	Overloaded   int     `json:"overloaded"`
	UserShutdown int     `json:"user_shutdown"`
	Unknown      int     `json:"unknown"`
	CPUAvg       float64 `json:"cpu_avg"`
	TrafficTotal uint64  `json:"traffic_total"`
}

func isHTTPProxyRequest(r *http.Request) bool {
	if r.Method == http.MethodConnect {
		return true
	}
	return r.URL != nil && r.URL.IsAbs() && (r.URL.Scheme == "http" || r.URL.Scheme == "https")
}

func proxyAuthToken(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Proxy-Authorization"))
	if h == "" {
		h = strings.TrimSpace(r.Header.Get("Authorization"))
	}
	if strings.HasPrefix(strings.ToLower(h), "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	if strings.HasPrefix(strings.ToLower(h), "basic ") {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(h[6:]))
		if err == nil {
			user, _, _ := strings.Cut(string(raw), ":")
			return strings.TrimSpace(user)
		}
	}
	return ""
}

type controllerStatsProvider struct {
	reconciler *controller.Reconciler
	autoscaler *controller.AutoScaler
}

func (c controllerStatsProvider) TotalReconciliations() int64 {
	if c.reconciler == nil {
		return 0
	}
	return c.reconciler.TotalReconciliations
}

func (c controllerStatsProvider) TotalRevives() int64 {
	if c.reconciler == nil {
		return 0
	}
	return c.reconciler.TotalRevives
}

func (c controllerStatsProvider) TotalShutdowns() int64 {
	if c.reconciler == nil {
		return 0
	}
	return c.reconciler.TotalShutdowns
}

func parsePeers(raw string) []string {
	if raw == "" {
		return nil
	}
	var peers []string
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		if s != "" {
			peers = append(peers, strings.TrimRight(s, "/"))
		}
	}
	return peers
}

var (
	peerNodesMu   sync.RWMutex
	peerNodesList []dash.PeerNodeData
)

func pollPeers(peerURLs []string, nexusID string) {
	client := &http.Client{Timeout: 10 * time.Second}
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	primaryFailures := 0
	amPrimary := os.Getenv("NEXUS_IS_PRIMARY") == "true"
	failThreshold := 3

	for range ticker.C {
		if !amPrimary && len(peerURLs) > 0 {
			primaryAlive := false
			for _, base := range peerURLs {
				resp, err := client.Get(base + "/internal/health")
				if err == nil {
					resp.Body.Close()
					primaryAlive = true
					primaryFailures = 0
					break
				}
			}
			if !primaryAlive {
				primaryFailures++
				if primaryFailures >= failThreshold {
					slog.Warn("Primary Nexus unreachable, promoting self", "failures", primaryFailures)
					amPrimary = true
					os.Setenv("NEXUS_IS_PRIMARY", "true")
				}
			}
			continue
		}

		var merged []dash.PeerNodeData
		var agg peerStatsData

		for _, base := range peerURLs {
			resp, err := client.Get(base + "/internal/nodes")
			if err != nil {
				slog.Warn("Peer nodes fetch failed", "peer", base, "err", err)
				continue
			}
			var nodes []dash.PeerNodeData
			if err := json.NewDecoder(resp.Body).Decode(&nodes); err == nil {
				for i := range nodes {
					nodes[i].PeerID = base
				}
				merged = append(merged, nodes...)
			}
			resp.Body.Close()

			resp2, err := client.Get(base + "/internal/stats")
			if err != nil {
				continue
			}
			var ps peerStatsData
			if err := json.NewDecoder(resp2.Body).Decode(&ps); err == nil {
				agg.Total += ps.Total
				agg.Alive += ps.Alive
				agg.Crashed += ps.Crashed
				agg.Overloaded += ps.Overloaded
				agg.UserShutdown += ps.UserShutdown
				agg.Unknown += ps.Unknown
				agg.CPUAvg += ps.CPUAvg * float64(ps.Total)
				agg.TrafficTotal += ps.TrafficTotal
			}
			resp2.Body.Close()
		}

		if agg.Total > 0 {
			agg.CPUAvg /= float64(agg.Total)
		}

		peerNodesMu.Lock()
		peerNodesList = merged
		peerNodesMu.Unlock()

		slog.Info("Aggregated peer nodes", "count", len(merged), "peers", len(peerURLs))
	}
}
