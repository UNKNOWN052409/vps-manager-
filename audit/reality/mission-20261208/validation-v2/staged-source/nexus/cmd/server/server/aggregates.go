package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"github.com/omega-vps/protocol"
	"path"
	"strings"
	"sync"
	"time"
	
)

// downloadShareStore persists time-limited download share tokens to JSON.
type downloadShare struct {
	Token   string    `json:"token"`
	Name    string    `json:"name"`
	URL     string    `json:"url"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
}

type downloadShareStore struct {
	mu sync.Mutex
	path string
	shares map[string]downloadShare
}

func newDownloadShareStore() *downloadShareStore {
	return &downloadShareStore{shares: make(map[string]downloadShare)}
}

func (s *downloadShareStore) SetPath(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.path = path
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &s.shares)
	}
}

func (s *downloadShareStore) saveLocked() {
	if s.path == "" { return }
	data, err := json.MarshalIndent(s.shares, "", "  ")
	if err != nil { return }
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err == nil {
		_ = os.Rename(tmp, s.path)
	}
}

func (s *downloadShareStore) Create(name, origin string, ttl time.Duration) (downloadShare, error) {
	if ttl <= 0 || ttl > 30*24*time.Hour {
		ttl = 24 * time.Hour
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return downloadShare{}, fmt.Errorf("origin url must be http or https")
	}
	if err := validateDownloadOrigin(u); err != nil {
		return downloadShare{}, err
	}
	tok, err := newRandomToken()
	if err != nil { return downloadShare{}, err }
	if name == "" {
		name = path.Base(u.Path)
		if name == "." || name == "/" || name == "" {
			name = "download.bin"
		}
	}
	share := downloadShare{Token: "fdl_" + tok, Name: name, URL: origin, Created: time.Now(), Expires: time.Now().Add(ttl)}
	s.mu.Lock()
	s.shares[share.Token] = share
	s.saveLocked()
	s.mu.Unlock()
	return share, nil
}

func (s *downloadShareStore) Get(token string) (downloadShare, bool) {
	if !strings.HasPrefix(token, "fdl_") {
		return downloadShare{}, false
	}
	now := time.Now()
	s.mu.Lock()
	share, ok := s.shares[token]
	if ok && now.After(share.Expires) {
		delete(s.shares, token)
		s.saveLocked()
		ok = false
	}
	s.mu.Unlock()
	return share, ok
}

// bandwidthShareStore persists time-limited bandwidth share tokens to JSON.
type bandwidthShare struct {
	Token   string    `json:"token"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
}

type bandwidthShareStore struct {
	mu     sync.Mutex
	path   string
	shares map[string]bandwidthShare
}

func newBandwidthShareStore() *bandwidthShareStore {
	return &bandwidthShareStore{shares: make(map[string]bandwidthShare)}
}

func (s *bandwidthShareStore) SetPath(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.path = path
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &s.shares)
	}
}

func (s *bandwidthShareStore) saveLocked() {
	if s.path == "" { return }
	data, err := json.MarshalIndent(s.shares, "", "  ")
	if err != nil { return }
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err == nil {
		_ = os.Rename(tmp, s.path)
	}
}

func (s *bandwidthShareStore) Create(name string, ttl time.Duration) (bandwidthShare, error) {
	if ttl <= 0 || ttl > 30*24*time.Hour {
		ttl = 24 * time.Hour
	}
	tok, err := newRandomToken()
	if err != nil { return bandwidthShare{}, err }
	if name == "" { name = "bandwidth-share" }
	share := bandwidthShare{Token: "fbw_" + tok, Name: name, Created: time.Now(), Expires: time.Now().Add(ttl)}
	s.mu.Lock()
	s.shares[share.Token] = share
	s.saveLocked()
	s.mu.Unlock()
	return share, nil
}

func (s *bandwidthShareStore) Verify(token string) bool {
	if !strings.HasPrefix(token, "fbw_") { return false }
	now := time.Now()
	s.mu.Lock()
	share, ok := s.shares[token]
	if ok && now.After(share.Expires) {
		delete(s.shares, token)
		s.saveLocked()
		ok = false
	}
	s.mu.Unlock()
	return ok
}

// microHub routes micro-commands to cells and collects results.
type microCommand struct {
	CmdID   string
	Command string
	Result  chan protocol.CommandResult
}

type microHub struct {
	mu       sync.Mutex
	pending  map[string][]*microCommand
	inflight map[string]*microCommand
	seen     map[string]time.Time
}

func newMicroHub() *microHub {
	return &microHub{
		pending:  make(map[string][]*microCommand),
		inflight: make(map[string]*microCommand),
		seen:     make(map[string]time.Time),
	}
}

func (h *microHub) markSeen(nodeID string) {
	h.mu.Lock()
	h.seen[nodeID] = time.Now()
	h.mu.Unlock()
}

func (h *microHub) isRecent(nodeID string) bool {
	h.mu.Lock()
	seen, ok := h.seen[nodeID]
	h.mu.Unlock()
	return ok && time.Since(seen) < 45*time.Second
}

func (h *microHub) enqueue(nodeID, cmdID, command string) chan protocol.CommandResult {
	ch := make(chan protocol.CommandResult, 1)
	h.mu.Lock()
	h.pending[nodeID] = append(h.pending[nodeID], &microCommand{CmdID: cmdID, Command: command, Result: ch})
	h.mu.Unlock()
	return ch
}

func (h *microHub) poll(nodeID string) *microCommand {
	h.mu.Lock()
	defer h.mu.Unlock()
	q := h.pending[nodeID]
	if len(q) == 0 { return nil }
	cmd := q[0]
	h.pending[nodeID] = q[1:]
	h.inflight[cmd.CmdID] = cmd
	return cmd
}

func (h *microHub) deliver(nodeID string, result protocol.CommandResult) bool {
	h.mu.Lock()
	cmd := h.inflight[result.CmdID]
	if cmd != nil { delete(h.inflight, result.CmdID) }
	h.mu.Unlock()
	if cmd == nil { return false }
	cmd.Result <- result
	return true
}

// connectCodeHub creates and redeems one-time device connect codes.
type connectCode struct {
	Code      string
	Core      string
	Token     string
	Mode      string
	Node      string
	CreatedAt time.Time
	ExpiresAt time.Time
	Used      bool
}

type connectCodeHub struct {
	mu sync.Mutex
	codes map[string]*connectCode
}

func newConnectCodeHub() *connectCodeHub {
	return &connectCodeHub{codes: make(map[string]*connectCode)}
}

func (h *connectCodeHub) create(core, token, mode, node string, ttl time.Duration) (*connectCode, error) {
	if ttl <= 0 { ttl = 10 * time.Minute }
	if ttl > 24*time.Hour { ttl = 24 * time.Hour }
	code, err := randomConnectCode(8)
	if err != nil { return nil, err }
	cc := &connectCode{Code: code, Core: core, Token: token, Mode: mode, Node: node,
		CreatedAt: time.Now(), ExpiresAt: time.Now().Add(ttl)}
	h.mu.Lock()
	h.codes[code] = cc
	h.pruneLocked()
	h.mu.Unlock()
	return cc, nil
}

func (h *connectCodeHub) redeem(code string) (*connectCode, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneLocked()
	cc := h.codes[strings.ToUpper(strings.TrimSpace(code))]
	if cc == nil { return nil, fmt.Errorf("connect code not found") }
	if cc.Used { return nil, fmt.Errorf("connect code already used") }
	if time.Now().After(cc.ExpiresAt) {
		delete(h.codes, cc.Code)
		return nil, fmt.Errorf("connect code expired")
	}
	cc.Used = true
	delete(h.codes, cc.Code)
	return cc, nil
}

func (h *connectCodeHub) pruneLocked() {
	now := time.Now()
	for code, cc := range h.codes {
		if cc.Used || now.After(cc.ExpiresAt) {
			delete(h.codes, code)
		}
	}
}

func randomConnectCode(n int) (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil { return "", err }
	out := make([]byte, n)
	for i := range raw {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil { return "", err }
		out[i] = alphabet[n.Int64()]
	}
	return string(out), nil
}

func newRandomToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func validateDownloadOrigin(u *url.URL) error {
	if strings.EqualFold(os.Getenv("FABRIC_ALLOW_PRIVATE_DOWNLOAD_ORIGINS"), "1") {
		return nil
	}
	host := u.Hostname()
	if host == "" { return fmt.Errorf("origin host required") }
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") || strings.HasSuffix(lower, ".local") {
		return fmt.Errorf("private/local download origins are blocked by default")
	}
	ips, err := net.LookupIP(host)
	if err != nil { return fmt.Errorf("origin DNS lookup failed: %w", err) }
	if len(ips) == 0 { return fmt.Errorf("origin DNS lookup returned no addresses") }
	for _, ip := range ips {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
			return fmt.Errorf("private IP download origins are blocked by default (use FABRIC_ALLOW_PRIVATE_DOWNLOAD_ORIGINS=1 to override)")
		}
	}
	return nil
}
