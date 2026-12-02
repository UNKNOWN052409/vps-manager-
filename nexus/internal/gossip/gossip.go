// Package gossip implements a lightweight SWIM-style gossip protocol for
// cluster membership and failure detection.
//
// Instead of every node heartbeating to a central Nexus, nodes gossip their
// state to a small random subset of peers each cycle. This achieves:
//   - O(log N) scalability — each node sends O(log N) messages per cycle
//   - ~1s failure detection with low bandwidth
//   - No single point of failure for membership
//   - Automatically converges on a consistent cluster view
//
// Protocol (simplified SWIM):
//
//  1. Each node maintains a member list with status: Alive / Suspect / Dead
//  2. Every cycle (default 1s), ping a random member
//  3. If ping fails (timeout), mark as Suspect and gossip a suspect message
//  4. If a Suspect timeout expires, mark as Dead and gossip
//  5. Members periodically gossip their full state to a random peer
//  6. Dead members are removed after a TTL
//
// This implementation is self-contained (no external deps beyond standard library).
package gossip

import (
	"fmt"
	"log/slog"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"
)

// ── Node Status ──

type NodeStatus int

const (
	StatusAlive   NodeStatus = 0
	StatusSuspect NodeStatus = 1
	StatusDead    NodeStatus = 2
)

func (s NodeStatus) String() string {
	switch s {
	case StatusAlive:
		return "alive"
	case StatusSuspect:
		return "suspect"
	case StatusDead:
		return "dead"
	default:
		return "unknown"
	}
}

// ── Configuration ──

type Config struct {
	NodeID          string        // unique node identifier
	BindAddr        string        // address to listen on (e.g. "0.0.0.0:7946")
	SeedPeers       []string      // initial peers to join (e.g. ["10.0.0.1:7946"])
	ProbeInterval   time.Duration // how often to ping a random node (default: 1s)
	ProbeTimeout    time.Duration // ping timeout (default: 500ms)
	SuspectTimeout  time.Duration // time before suspect → dead (default: 5s)
	CleanupInterval time.Duration // how often to remove dead nodes (default: 30s)
	GossipInterval  time.Duration // how often to gossip full state (default: 3s)
	GossipFanout    int           // nodes to gossip to each cycle (default: 3)
}

// DefaultConfig returns sensible defaults for the gossip protocol.
func DefaultConfig() Config {
	return Config{
		ProbeInterval:   1 * time.Second,
		ProbeTimeout:    500 * time.Millisecond,
		SuspectTimeout:  5 * time.Second,
		CleanupInterval: 30 * time.Second,
		GossipInterval:  3 * time.Second,
		GossipFanout:    3,
	}
}

// ── Member ──

// Member represents a known node in the cluster.
type Member struct {
	ID          string     `json:"id"`
	Addr        string     `json:"addr"`
	Status      NodeStatus `json:"status"`
	Incarnation uint64     `json:"incarnation"` // bump on every status change (anti-entropy)
	LastSeen    time.Time  `json:"last_seen"`
	Meta        []byte     `json:"meta,omitempty"` // arbitrary metadata (e.g. {"nexus_port": "9090"})
}

// Clone returns a deep copy of the member.
func (m *Member) Clone() *Member {
	meta := make([]byte, len(m.Meta))
	copy(meta, m.Meta)
	return &Member{
		ID:          m.ID,
		Addr:        m.Addr,
		Status:      m.Status,
		Incarnation: m.Incarnation,
		LastSeen:    m.LastSeen,
		Meta:        meta,
	}
}

// ── Change Handler ──

// ChangeHandler is called when a node's status changes.
type ChangeHandler func(memberID string, status NodeStatus)

// ── Node ──

// Node is a gossip protocol participant.
type Node struct {
	cfg     Config
	self    *Member
	mu      sync.RWMutex
	members map[string]*Member // id → member
	stopCh  chan struct{}
	stopped atomic.Bool

	handlers []ChangeHandler

	// Transport (simplified — uses UDP for pings, TCP for gossip sync)
	// In production, this would use a real transport layer.
	transport Transport

	// Metrics
	MessagesSent   atomic.Int64
	MessagesRecv   atomic.Int64
	ProbesSent     atomic.Int64
	ProbesFailed   atomic.Int64
	ProbesRecv     atomic.Int64
	MembersAlive   atomic.Int64
	MembersSuspect atomic.Int64
	MembersDead    atomic.Int64
}

// Transport defines the interface for sending/receiving gossip messages.
// Simplifies testing and allows swapping UDP/TCP/QUIC as needed.
type Transport interface {
	// SendTo sends a message to a specific address.
	SendTo(addr string, msg []byte) error
	// Receive blocks until a message arrives or timeout.
	Receive(timeout time.Duration) (msg []byte, from string, err error)
	// Addr returns the local address we're listening on.
	Addr() string
	// Close shuts down the transport.
	Close() error
}

// ── Message Types ──

type messageType byte

const (
	msgPing     messageType = 0
	msgPingResp messageType = 1
	msgSuspect  messageType = 2
	msgAlive    messageType = 3
	msgDead     messageType = 4
	msgSync     messageType = 5 // full state sync
	msgSyncResp messageType = 6
)

// Message is the wire format for gossip protocol messages.
type Message struct {
	Type    messageType `json:"t"`
	From    string      `json:"from"`
	Members []Member    `json:"members,omitempty"`
}

// encode serializes a message to bytes.
func (m *Message) encode() []byte {
	// Simple binary encoding:
	// [type:1][fromLen:2][from:fromLen][memberCount:2][members...]
	from := []byte(m.From)
	buf := make([]byte, 1+2+len(from)+2)
	buf[0] = byte(m.Type)
	buf[1] = byte(len(from) >> 8)
	buf[2] = byte(len(from))
	copy(buf[3:], from)
	offset := 3 + len(from)
	buf[offset] = byte(len(m.Members) >> 8)
	buf[offset+1] = byte(len(m.Members))

	for _, mem := range m.Members {
		mid := []byte(mem.ID)
		maddr := []byte(mem.Addr)
		meta := mem.Meta
		// member: [idLen:2][id: idLen][addrLen:2][addr:addrLen][status:1][inc:8][lastSeen:8][metaLen:2][meta:metaLen]
		mbuf := make([]byte, 2+len(mid)+2+len(maddr)+1+8+8+2+len(meta))
		mbuf[0] = byte(len(mid) >> 8)
		mbuf[1] = byte(len(mid))
		copy(mbuf[2:], mid)
		off := 2 + len(mid)
		mbuf[off] = byte(len(maddr) >> 8)
		mbuf[off+1] = byte(len(maddr))
		copy(mbuf[off+2:], maddr)
		off += 2 + len(maddr)
		mbuf[off] = byte(mem.Status)
		off++
		mbuf[off] = byte(mem.Incarnation >> 56)
		mbuf[off+1] = byte(mem.Incarnation >> 48)
		mbuf[off+2] = byte(mem.Incarnation >> 40)
		mbuf[off+3] = byte(mem.Incarnation >> 32)
		mbuf[off+4] = byte(mem.Incarnation >> 24)
		mbuf[off+5] = byte(mem.Incarnation >> 16)
		mbuf[off+6] = byte(mem.Incarnation >> 8)
		mbuf[off+7] = byte(mem.Incarnation)
		off += 8
		lastSeen := mem.LastSeen.UnixNano()
		mbuf[off] = byte(lastSeen >> 56)
		mbuf[off+1] = byte(lastSeen >> 48)
		mbuf[off+2] = byte(lastSeen >> 40)
		mbuf[off+3] = byte(lastSeen >> 32)
		mbuf[off+4] = byte(lastSeen >> 24)
		mbuf[off+5] = byte(lastSeen >> 16)
		mbuf[off+6] = byte(lastSeen >> 8)
		mbuf[off+7] = byte(lastSeen)
		off += 8
		mbuf[off] = byte(len(meta) >> 8)
		mbuf[off+1] = byte(len(meta))
		copy(mbuf[off+2:], meta)
		buf = append(buf, mbuf...)
	}

	return buf
}

// decodeMessage parses a binary message.
func decodeMessage(data []byte) (*Message, error) {
	if len(data) < 4 {
		return nil, fmt.Errorf("message too short: %d bytes", len(data))
	}

	msg := &Message{
		Type: messageType(data[0]),
	}
	fromLen := int(data[1])<<8 | int(data[2])
	if 3+fromLen > len(data) {
		return nil, fmt.Errorf("truncated from field")
	}
	msg.From = string(data[3 : 3+fromLen])

	offset := 3 + fromLen
	if offset+2 > len(data) {
		return msg, nil
	}
	memberCount := int(data[offset])<<8 | int(data[offset+1])
	offset += 2

	for i := 0; i < memberCount; i++ {
		if offset+2 > len(data) {
			break
		}
		idLen := int(data[offset])<<8 | int(data[offset+1])
		offset += 2
		if offset+idLen > len(data) {
			break
		}
		id := string(data[offset : offset+idLen])
		offset += idLen

		if offset+2 > len(data) {
			break
		}
		addrLen := int(data[offset])<<8 | int(data[offset+1])
		offset += 2
		if offset+addrLen > len(data) {
			break
		}
		addr := string(data[offset : offset+addrLen])
		offset += addrLen

		if offset+1 > len(data) {
			break
		}
		status := NodeStatus(data[offset])
		offset++

		inc := uint64(0)
		if offset+8 <= len(data) {
			for j := 0; j < 8; j++ {
				inc = inc<<8 | uint64(data[offset+j])
			}
		}
		offset += 8

		nano := int64(0)
		if offset+8 <= len(data) {
			for j := 0; j < 8; j++ {
				nano = nano<<8 | int64(data[offset+j])
			}
		}
		offset += 8

		metaLen := 0
		if offset+2 <= len(data) {
			metaLen = int(data[offset])<<8 | int(data[offset+1])
			offset += 2
		}

		var meta []byte
		if metaLen > 0 && offset+metaLen <= len(data) {
			meta = make([]byte, metaLen)
			copy(meta, data[offset:offset+metaLen])
			offset += metaLen
		}

		msg.Members = append(msg.Members, Member{
			ID:          id,
			Addr:        addr,
			Status:      status,
			Incarnation: inc,
			LastSeen:    time.Unix(0, nano),
			Meta:        meta,
		})
	}

	return msg, nil
}

// NewNode creates a gossip protocol participant.
func NewNode(cfg Config, transport Transport) *Node {
	self := &Member{
		ID:          cfg.NodeID,
		Addr:        transport.Addr(),
		Status:      StatusAlive,
		Incarnation: uint64(time.Now().UnixNano()),
		LastSeen:    time.Now(),
	}

	n := &Node{
		cfg:       cfg,
		self:      self,
		members:   make(map[string]*Member),
		stopCh:    make(chan struct{}),
		transport: transport,
	}

	// Add self
	n.members[cfg.NodeID] = self.Clone()

	if cfg.ProbeInterval <= 0 {
		cfg.ProbeInterval = 1 * time.Second
	}
	if cfg.SuspectTimeout <= 0 {
		cfg.SuspectTimeout = 5 * time.Second
	}
	if cfg.GossipFanout <= 0 {
		cfg.GossipFanout = 3
	}

	return n
}

// OnChange registers a handler for membership changes.
func (n *Node) OnChange(h ChangeHandler) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.handlers = append(n.handlers, h)
}

// Start begins the gossip protocol loops.
func (n *Node) Start() {
	if n.stopped.Load() {
		return
	}

	// Join seed peers
	for _, addr := range n.cfg.SeedPeers {
		n.sendPing(addr)
		time.Sleep(50 * time.Millisecond) // stagger joins
	}
	slog.Info("Gossip node started",
		"node", n.cfg.NodeID,
		"addr", n.transport.Addr(),
		"seed_peers", len(n.cfg.SeedPeers))

	go n.receiveLoop()
	go n.probeLoop()
	go n.gossipLoop()
	go n.cleanupLoop()
}

// Stop gracefully shuts down the gossip node.
func (n *Node) Stop() {
	if n.stopped.Swap(true) {
		return
	}
	close(n.stopCh)
	n.transport.Close()
}

// Members returns a snapshot of all known members.
func (n *Node) Members() []Member {
	n.mu.RLock()
	defer n.mu.RUnlock()

	result := make([]Member, 0, len(n.members))
	for _, m := range n.members {
		if m.ID == n.self.ID {
			continue // skip self
		}
		result = append(result, *m)
	}
	return result
}

// AliveMembers returns only alive members (excluding self).
func (n *Node) AliveMembers() []Member {
	n.mu.RLock()
	defer n.mu.RUnlock()

	var result []Member
	for _, m := range n.members {
		if m.ID == n.self.ID {
			continue
		}
		if m.Status == StatusAlive {
			result = append(result, *m)
		}
	}
	return result
}

// Self returns the local member info.
func (n *Node) Self() Member {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return *n.self
}

// ── Internal: Receive Loop ──

func (n *Node) receiveLoop() {
	for {
		msg, from, err := n.transport.Receive(1 * time.Second)
		if err != nil {
			if n.stopped.Load() {
				return
			}
			continue
		}

		n.MessagesRecv.Add(1)
		n.handleMessage(msg, from)
	}
}

func (n *Node) handleMessage(data []byte, from string) {
	msg, err := decodeMessage(data)
	if err != nil {
		return
	}

	switch msg.Type {
	case msgPing:
		n.ProbesRecv.Add(1)
		// Respond with ping response and our state
		resp := &Message{
			Type:    msgPingResp,
			From:    n.self.ID,
			Members: n.getMemberSnapshot(),
		}
		n.transport.SendTo(from, resp.encode())

	case msgPingResp:
		n.handleSync(msg.Members)

	case msgAlive:
		for _, m := range msg.Members {
			n.handleAliveMsg(m)
		}

	case msgSuspect:
		for _, m := range msg.Members {
			n.handleSuspectMsg(m)
		}

	case msgDead:
		for _, m := range msg.Members {
			n.handleDeadMsg(m)
		}

	case msgSync:
		// Full state sync request — respond with all members
		resp := &Message{
			Type:    msgSyncResp,
			From:    n.self.ID,
			Members: n.getMemberSnapshot(),
		}
		n.transport.SendTo(from, resp.encode())

	case msgSyncResp:
		n.handleSync(msg.Members)
	}
}

// ── Internal: Probe Loop ──

func (n *Node) probeLoop() {
	ticker := time.NewTicker(n.cfg.ProbeInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			n.doProbe()
		case <-n.stopCh:
			return
		}
	}
}

func (n *Node) doProbe() {
	// Pick a random alive member to ping
	alive := n.AliveMembers()
	if len(alive) == 0 {
		return
	}

	target := alive[rand.Intn(len(alive))]
	n.ProbesSent.Add(1)

	pingMsg := &Message{
		Type: msgPing,
		From: n.self.ID,
	}
	if err := n.transport.SendTo(target.Addr, pingMsg.encode()); err != nil {
		n.ProbesFailed.Add(1)
		n.suspectNode(target.ID)
	}
}

// ── Internal: Gossip Loop ──

func (n *Node) gossipLoop() {
	ticker := time.NewTicker(n.cfg.GossipInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			n.doGossip()
		case <-n.stopCh:
			return
		}
	}
}

func (n *Node) doGossip() {
	// Pick random members to gossip to
	alive := n.AliveMembers()
	if len(alive) == 0 {
		return
	}

	// Gossip to min(fanout, alive count) members
	fanout := n.cfg.GossipFanout
	if fanout > len(alive) {
		fanout = len(alive)
	}

	// Shuffle and pick first N
	rand.Shuffle(len(alive), func(i, j int) { alive[i], alive[j] = alive[j], alive[i] })

	members := n.getMemberSnapshot()
	msg := &Message{
		Type:    msgAlive,
		From:    n.self.ID,
		Members: members,
	}
	data := msg.encode()

	for i := 0; i < fanout; i++ {
		n.MessagesSent.Add(1)
		n.transport.SendTo(alive[i].Addr, data)
	}
}

// ── Internal: Cleanup Loop ──

func (n *Node) cleanupLoop() {
	ticker := time.NewTicker(n.cfg.CleanupInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			n.cleanup()
		case <-n.stopCh:
			return
		}
	}
}

func (n *Node) cleanup() {
	n.mu.Lock()
	defer n.mu.Unlock()

	now := time.Now()
	for id, m := range n.members {
		if id == n.self.ID {
			continue
		}
		if m.Status == StatusDead && now.Sub(m.LastSeen) > n.cfg.CleanupInterval*3 {
			delete(n.members, id)
		}
	}

	n.updateMemberCounts()
}

// ── Status Change Handlers ──

func (n *Node) suspectNode(id string) {
	n.mu.Lock()
	m, ok := n.members[id]
	if !ok || m.Status != StatusAlive {
		n.mu.Unlock()
		return
	}

	m.Status = StatusSuspect
	m.Incarnation++
	m.LastSeen = time.Now()
	n.mu.Unlock()

	n.fireChange(id, StatusSuspect)
	n.gossipSuspect(id)
}



// ── Gossip Propagation ──

func (n *Node) gossipSuspect(id string) {
	n.mu.RLock()
	m, ok := n.members[id]
	if !ok {
		n.mu.RUnlock()
		return
	}
	member := m.Clone()
	n.mu.RUnlock()

	msg := &Message{
		Type:    msgSuspect,
		From:    n.self.ID,
		Members: []Member{*member},
	}
	data := msg.encode()

	alive := n.AliveMembers()
	for _, a := range alive {
		n.MessagesSent.Add(1)
		n.transport.SendTo(a.Addr, data)
	}
}


// ── Message Handlers ──

func (n *Node) handleAliveMsg(m Member) {
	n.mu.Lock()
	defer n.mu.Unlock()

	existing, ok := n.members[m.ID]
	if !ok {
		// New node
		clone := m.Clone()
		clone.LastSeen = time.Now()
		n.members[m.ID] = clone
		n.updateMemberCounts()
		n.mu.Unlock()
		n.fireChange(m.ID, StatusAlive)
		n.mu.Lock()
		return
	}

	// Only update if incarnation is higher (anti-entropy)
	if m.Incarnation > existing.Incarnation {
		existing.Status = m.Status
		existing.Incarnation = m.Incarnation
		existing.Addr = m.Addr
		existing.LastSeen = time.Now()
		if m.Meta != nil {
			existing.Meta = m.Meta
		}

		if existing.Status == StatusAlive {
			n.mu.Unlock()
			n.fireChange(m.ID, StatusAlive)
			n.mu.Lock()
		}
	}

	n.updateMemberCounts()
}

func (n *Node) handleSuspectMsg(m Member) {
	n.mu.Lock()
	defer n.mu.Unlock()

	existing, ok := n.members[m.ID]
	if !ok || m.Incarnation < existing.Incarnation {
		return
	}

	existing.Status = StatusSuspect
	existing.Incarnation = m.Incarnation
	existing.LastSeen = time.Now()

	if m.ID == n.self.ID {
		// We've been marked suspect — bump incarnation and re-assert alive
		n.self.Incarnation++
		n.self.LastSeen = time.Now()
		existing.Status = StatusAlive
		existing.Incarnation = n.self.Incarnation
	}

	n.updateMemberCounts()
}

func (n *Node) handleDeadMsg(m Member) {
	n.mu.Lock()
	defer n.mu.Unlock()

	existing, ok := n.members[m.ID]
	if !ok || m.Incarnation < existing.Incarnation {
		return
	}

	existing.Status = StatusDead
	existing.Incarnation = m.Incarnation
	existing.LastSeen = time.Now()
	n.updateMemberCounts()
}

func (n *Node) handleSync(members []Member) {
	n.mu.Lock()
	defer n.mu.Unlock()

	for _, m := range members {
		if m.ID == n.self.ID {
			continue
		}
		existing, ok := n.members[m.ID]
		if !ok || m.Incarnation > existing.Incarnation {
			clone := m.Clone()
			clone.LastSeen = time.Now()
			n.members[m.ID] = clone
		}
	}

	n.updateMemberCounts()
}

// ── Helpers ──

func (n *Node) sendPing(addr string) {
	msg := &Message{
		Type: msgPing,
		From: n.self.ID,
	}
	n.transport.SendTo(addr, msg.encode())
}

func (n *Node) getMemberSnapshot() []Member {
	n.mu.RLock()
	defer n.mu.RUnlock()

	result := make([]Member, 0, len(n.members))
	for _, m := range n.members {
		result = append(result, *m)
	}
	return result
}

func (n *Node) updateMemberCounts() {
	alive, suspect, dead := 0, 0, 0
	for _, m := range n.members {
		switch m.Status {
		case StatusAlive:
			alive++
		case StatusSuspect:
			suspect++
		case StatusDead:
			dead++
		}
	}
	n.MembersAlive.Store(int64(alive))
	n.MembersSuspect.Store(int64(suspect))
	n.MembersDead.Store(int64(dead))
}

func (n *Node) fireChange(id string, status NodeStatus) {
	for _, h := range n.handlers {
		h(id, status)
	}
}
