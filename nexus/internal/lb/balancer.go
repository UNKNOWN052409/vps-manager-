// Package lb provides a built-in load balancer that distributes incoming
// traffic across VPS backends based on real-time health scores.
//
// The Nexus tracks every Sentry's CPU, RAM, and load via heartbeats.
// This balancer uses that data to route each request to the healthiest backend,
// ensuring no single VPS gets overloaded while others sit idle.
package lb

import (
	"context"
	"log"
	"math"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"time"
)

// Context key for storing the selected backend in the request context.
type lbContextKey string

const (
	lbBackendKey        lbContextKey = "lb_backend"
	lbDecrementSentinel lbContextKey = "lb_decrement"
)

// Backend represents a VPS node running real services.
type Backend struct {
	NodeID  string
	Address string // "vps-01.internal:8080"
	Service string // "web", "api", etc.

	CPUUsage        float64 // 0-100
	RAMUsagePercent float64 // 0-100
	Load1           float64
	ActiveConns     int64
	LastSeen        time.Time
	Healthy         bool
	OfferingType    string // "full", "cpu", "gpu", "bandwidth", "storage"
	GPUCapable      bool   // has GPU offering
	BandwidthGB     uint64 // BW offering in GB/mo

	mu sync.RWMutex
}

// Score computes a load score for this backend. Lower = better (less loaded).
// Weights: CPU 40%, RAM 30%, active connections 20%, load avg 10%.
func (b *Backend) Score() float64 {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if !b.Healthy {
		return math.MaxFloat64
	}

	cpu := b.CPUUsage                               // 0-100
	ram := b.RAMUsagePercent                        // 0-100
	conn := math.Min(float64(b.ActiveConns)*2, 100) // each conn = 2%, cap at 100
	load := math.Min(b.Load1*20, 100)               // each load point = 20%, cap at 100

	return cpu*0.40 + ram*0.30 + conn*0.20 + load*0.10
}

// ── Balancer ──

// Balancer routes incoming HTTP requests to the healthiest VPS backend.
type Balancer struct {
	backends map[string]*Backend // key: "nodeID:service"
	mu       sync.RWMutex
	proxy    *httputil.ReverseProxy
}

// New creates a load balancer. The proxy listens on a user-configured port.
func New() *Balancer {
	b := &Balancer{
		backends: make(map[string]*Backend),
	}
	b.proxy = &httputil.ReverseProxy{
		Director: b.director,
		Transport: &http.Transport{
			MaxIdleConns:        100,
			MaxIdleConnsPerHost: 10,
			IdleConnTimeout:     90 * time.Second,
		},
		ModifyResponse: b.modifyResponse,
		ErrorHandler:   b.errorHandler,
	}
	return b
}

// UpdateBackend registers or updates a VPS backend with live metrics.
func (b *Balancer) UpdateBackend(nodeID, address, service string, cpu, ram, load1 float64, offeringType string, gpuCapable bool, bw uint64) {
	key := nodeID + ":" + service

	b.mu.Lock()
	be, exists := b.backends[key]
	if !exists {
		be = &Backend{NodeID: nodeID, Address: address, Service: service}
		b.backends[key] = be
		log.Printf("[LB] New backend: %s = %s (%s)", nodeID, address, service)
	}
	be.mu.Lock()
	be.CPUUsage = cpu
	be.RAMUsagePercent = ram
	be.Load1 = load1
	be.LastSeen = time.Now()
	be.Healthy = true
	be.OfferingType = offeringType
	be.GPUCapable = gpuCapable
	be.BandwidthGB = bw
	be.mu.Unlock()
	b.mu.Unlock()
}

// RemoveBackend removes a backend (e.g., on node shutdown or crash).
func (b *Balancer) RemoveBackend(nodeID string) {
	b.mu.Lock()
	for key, be := range b.backends {
		if be.NodeID == nodeID {
			delete(b.backends, key)
			log.Printf("[LB] Removed backend: %s (%s)", nodeID, be.Service)
		}
	}
	b.mu.Unlock()
}

// MarkUnhealthy marks all backends for a node as unhealthy (but keeps them).
func (b *Balancer) MarkUnhealthy(nodeID string) {
	b.mu.Lock()
	for _, be := range b.backends {
		if be.NodeID == nodeID {
			be.mu.Lock()
			be.Healthy = false
			be.mu.Unlock()
		}
	}
	b.mu.Unlock()
}

// BestBackend returns the healthiest backend for a given service.
func (b *Balancer) BestBackend(service string) *Backend {
	return b.BestBackendWithOffering(service, "")
}

// BestBackendWithOffering returns the healthiest backend matching a required offering.
// offeringType can be "gpu", "bandwidth", "cpu", or "" for any.
func (b *Balancer) BestBackendWithOffering(service, offeringType string) *Backend {
	b.mu.RLock()
	defer b.mu.RUnlock()

	var best *Backend
	bestScore := math.MaxFloat64

	for _, be := range b.backends {
		if be.Service != service {
			continue
		}
		be.mu.RLock()
		// Filter by offering type if specified
		if offeringType != "" {
			switch offeringType {
			case "gpu":
				if !be.GPUCapable {
					be.mu.RUnlock()
					continue
				}
			case "bandwidth", "bw":
				if be.OfferingType != "bandwidth" && be.OfferingType != "full" {
					be.mu.RUnlock()
					continue
				}
			case "cpu":
				if be.OfferingType != "cpu" && be.OfferingType != "full" {
					be.mu.RUnlock()
					continue
				}
			}
		}
		score := be.Score()
		be.mu.RUnlock()
		if score < bestScore {
			bestScore = score
			best = be
		}
	}
	return best
}

// BackendCount returns how many backends are registered for a service.
func (b *Balancer) BackendCount(service string) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	count := 0
	for _, be := range b.backends {
		if be.Service == service && be.Score() < math.MaxFloat64 {
			count++
		}
	}
	return count
}

// ServeHTTP handles an incoming request by proxying to the healthiest backend.
func (b *Balancer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.proxy.ServeHTTP(w, r)
}

// ── Internal ──

func (b *Balancer) director(req *http.Request) {
	// Determine service from Host header or path prefix
	service := detectService(req)

	best := b.BestBackend(service)
	if best == nil {
		log.Printf("[LB] No healthy backend for service %q", service)
		return // will 502 via errorHandler
	}

	best.mu.RLock()
	addr := best.Address
	best.mu.RUnlock()

	// Track active connection
	best.mu.Lock()
	best.ActiveConns++
	best.mu.Unlock()

	// Store selected backend in request context so errorHandler can find it
	ctx := context.WithValue(req.Context(), lbBackendKey, best)
	*req = *req.WithContext(ctx)

	// Rewrite the request URL to the backend
	target, _ := url.Parse("http://" + addr)
	req.URL.Scheme = target.Scheme
	req.URL.Host = target.Host
	req.Host = target.Host

	log.Printf("[LB] %s → %s (score=%.1f, cpu=%.0f%%, ram=%.0f%%)",
		req.URL.Path, addr, best.Score(), best.CPUUsage, best.RAMUsagePercent)
}

func (b *Balancer) modifyResponse(resp *http.Response) error {
	// Decrement active conn after a successful backend response.
	if best, ok := resp.Request.Context().Value(lbBackendKey).(*Backend); ok && best != nil {
		best.mu.Lock()
		if best.ActiveConns > 0 {
			best.ActiveConns--
		}
		best.mu.Unlock()
		// Mark so errorHandler won't double-decrement.
		ctx := context.WithValue(resp.Request.Context(), lbDecrementSentinel, true)
		*resp.Request = *resp.Request.WithContext(ctx)
	}
	return nil
}

func (b *Balancer) errorHandler(w http.ResponseWriter, r *http.Request, err error) {
	// Skip decrement if modifyResponse already handled it.
	if r.Context().Value(lbDecrementSentinel) != nil {
		http.Error(w, "Backend unavailable: "+err.Error(), http.StatusBadGateway)
		return
	}
	if best, ok := r.Context().Value(lbBackendKey).(*Backend); ok && best != nil {
		best.mu.Lock()
		if best.ActiveConns > 0 {
			best.ActiveConns--
		}
		best.mu.Unlock()
	}
	http.Error(w, "Backend unavailable: "+err.Error(), http.StatusBadGateway)
}

// detectService figures out which service the request is for.
// Default: "web". Override with X-Service header or /api/ prefix → "api".
func detectService(r *http.Request) string {
	if s := r.Header.Get("X-Service"); s != "" {
		return s
	}
	return "web"
}

// ── Background Health Check ──

// StartHealthCheck runs a background goroutine that marks backends
// as unhealthy if they haven't sent a heartbeat in the given timeout.
func (b *Balancer) StartHealthCheck(timeout time.Duration, stopCh <-chan struct{}) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			now := time.Now()
			b.mu.Lock()
			for _, be := range b.backends {
				be.mu.Lock()
				if be.Healthy && now.Sub(be.LastSeen) > timeout {
					be.Healthy = false
					log.Printf("[LB] Backend unhealthy: %s (%s) — no heartbeat for %v",
						be.NodeID, be.Service, timeout)
				}
				be.mu.Unlock()
			}
			b.mu.Unlock()
		case <-stopCh:
			return
		}
	}
}
