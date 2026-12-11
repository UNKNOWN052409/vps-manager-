package main

import (
	"encoding/binary"
	"log/slog"
	"net"
	"sync"
	"time"
)

// ── Packet-Pair Bandwidth Probe Responder ──
//
// Implements the receiver side of RFC 862-style packet-pair dispersion
// measurement. Listens on a configurable UDP port (default 37893) for
// back-to-back probe packets, measures the inter-arrival gap (dispersion),
// and echoes the dispersion back to the sender.
//
// The sender (PathScorer in the Nexus server) uses the dispersion to
// compute bottleneck bandwidth:
//
//	bottleneck_bandwidth = (probe_size_bytes * 8) / (dispersion_seconds)
//
// This is the standard packet-pair technique used by pathchar, nettimer,
// and BGP path monitoring tools. The measurement reflects the bottleneck
// link on the *forward* path from sender to receiver.

const (
	// DefaultProbePort is the UDP port for packet-pair probes.
	// Must match virtual.ProbePort in the Nexus server.
	DefaultProbePort = 37893

	// probePacketSize must match virtual.ProbePayloadSize.
	probePacketSize = 64

	// burstWindow is the maximum gap between two probes for them to be
	// considered part of the same burst. If probes arrive more than
	// this far apart, they're treated as separate bursts.
	burstWindow = 50 * time.Millisecond

	// cleanupInterval is how often we clean up stale source tracking.
	cleanupInterval = 30 * time.Second

	// sourceTTL is how long we keep a source's last arrival before
	// treating the next probe as the start of a new burst.
	sourceTTL = 100 * time.Millisecond
)

// sourceState tracks the last probe arrival from a sender for
// inter-burst dispersion measurement.
type sourceState struct {
	lastArrival time.Time
	lastSeq     uint16
	lastTotal   uint16
}

// packetpairResponder listens for UDP probes and returns dispersion info.
type packetpairResponder struct {
	port    int
	stopped chan struct{}

	mu      sync.Mutex
	sources map[string]*sourceState // "ip:port" → state
	wg      sync.WaitGroup
}

// newPacketpairResponder creates a responder on the given port.
func newPacketpairResponder(port int) *packetpairResponder {
	if port <= 0 {
		port = DefaultProbePort
	}
	return &packetpairResponder{
		port:    port,
		stopped: make(chan struct{}),
		sources: make(map[string]*sourceState),
	}
}

// Start begins listening for probes and responding with dispersion data.
// Blocks until the responder is stopped or fails to bind.
func (ppr *packetpairResponder) Start() error {
	addr := &net.UDPAddr{Port: ppr.port, IP: net.IPv4zero}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return err
	}

	ppr.wg.Add(1)
	go func() {
		defer ppr.wg.Done()
		defer conn.Close()

		slog.Info("PacketPair responder listening", "port", ppr.port)

		// Periodic cleanup goroutine
		go ppr.cleanupLoop()

		buf := make([]byte, probePacketSize)
		for {
			select {
			case <-ppr.stopped:
				return
			default:
			}

			conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			n, remoteAddr, err := conn.ReadFromUDP(buf)
			if err != nil {
				if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
					continue
				}
				return
			}

			if n < 12 {
				continue
			}

			// Parse probe fields
			seqNum := binary.BigEndian.Uint16(buf[0:2])
			totalProbes := binary.BigEndian.Uint16(buf[2:4])

			now := time.Now()
			nowMs := uint64(now.UnixNano() / 1e6)

			// Compute dispersion from previous probe in same burst
			ppr.mu.Lock()
			key := remoteAddr.String()
			prev, exists := ppr.sources[key]
			if !exists || now.Sub(prev.lastArrival) > burstWindow || seqNum == 0 {
				// First probe of a burst or from a new source
				ppr.sources[key] = &sourceState{
					lastArrival: now,
					lastSeq:     seqNum,
					lastTotal:   totalProbes,
				}
				if !exists {
					// New source — set previous to now so next probe
					// within burstWindow gets measured
					prev = &sourceState{lastArrival: now}
				} else {
					// Update existing source's timing
					prev.lastArrival = now
					prev.lastSeq = seqNum
					prev.lastTotal = totalProbes
				}
				ppr.mu.Unlock()

				// Write receiver timestamp (bytes 12-19), dispersion=0
				binary.BigEndian.PutUint64(buf[12:20], nowMs)
				binary.BigEndian.PutUint16(buf[20:22], 0)
			} else {
				// Subsequent probe in the same burst — measure dispersion
				dispersionMs := uint16(now.Sub(prev.lastArrival).Milliseconds())
				if dispersionMs > 0 && dispersionMs < 1000 {
					// Sanity cap: dispersion > 1s is probably not packet-pair
					prev.lastArrival = now
					prev.lastSeq = seqNum
					prev.lastTotal = totalProbes
					ppr.mu.Unlock()

					binary.BigEndian.PutUint64(buf[12:20], nowMs)
					binary.BigEndian.PutUint16(buf[20:22], dispersionMs)
				} else {
					prev.lastArrival = now
					prev.lastSeq = seqNum
					ppr.mu.Unlock()

					binary.BigEndian.PutUint64(buf[12:20], nowMs)
					binary.BigEndian.PutUint16(buf[20:22], 0)
				}
			}

			// Echo back the enhanced probe packet
			if _, err := conn.WriteTo(buf[:n], remoteAddr); err != nil {
				slog.Error("PacketPair write error", "error", err)
			}
		}
	}()

	return nil
}

// Stop terminates the responder and waits for it to finish.
func (ppr *packetpairResponder) Stop() {
	close(ppr.stopped)
	ppr.wg.Wait()
}

// cleanupLoop periodically removes stale source entries.
func (ppr *packetpairResponder) cleanupLoop() {
	ticker := time.NewTicker(cleanupInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			ppr.mu.Lock()
			now := time.Now()
			for key, state := range ppr.sources {
				if now.Sub(state.lastArrival) > sourceTTL*10 {
					delete(ppr.sources, key)
				}
			}
			ppr.mu.Unlock()
		case <-ppr.stopped:
			return
		}
	}
}
