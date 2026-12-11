package server

import (
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/omega-vps/nexus/cmd/server/config"
	"github.com/omega-vps/nexus/internal/audit"
	"github.com/omega-vps/nexus/internal/auth"
	"github.com/omega-vps/nexus/internal/consensus"
	"github.com/omega-vps/nexus/internal/controller"
	"github.com/omega-vps/nexus/internal/dashboard"
	"github.com/omega-vps/nexus/internal/datalocality"
	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/gossip"
	"github.com/omega-vps/nexus/internal/knowledgefabric"
	"github.com/omega-vps/nexus/internal/lifecycle"
	"github.com/omega-vps/nexus/internal/passive"
	"github.com/omega-vps/nexus/internal/planner"
	"github.com/omega-vps/nexus/internal/provider"
	"github.com/omega-vps/nexus/internal/reverse"
	"github.com/omega-vps/nexus/internal/security"
	"github.com/omega-vps/nexus/internal/storage"
	"github.com/omega-vps/nexus/internal/tunnel"
	"github.com/omega-vps/nexus/internal/workload"
)

// PeerNodes holds the shared peer node state for the dashboard.
type PeerNodes struct {
	mu   sync.RWMutex
	list []dashboard.PeerNodeData
}

// authTokenStore holds the legacy admin token.
type authTokenStore struct {
	v      atomic.Value
	lookup atomic.Value
}

func newAuthTokenStore(token string) *authTokenStore {
	s := &authTokenStore{}
	s.v.Store(token)
	s.lookup.Store(func(string) (string, bool) { return "", false })
	return s
}

func (s *authTokenStore) Current() string {
	if v, ok := s.v.Load().(string); ok { return v }
	return ""
}

func (s *authTokenStore) BindLookup(fn func(string) (string, bool)) {
	if fn == nil { fn = func(string) (string, bool) { return "", false } }
	s.lookup.Store(fn)
}

func (s *authTokenStore) UserFor(bearer string) (string, bool) {
	if bearer == "" { return "", false }
	token := s.Current()
	if token != "" && subtle.ConstantTimeCompare([]byte(bearer), []byte(token)) == 1 {
		return auth.RoleAdmin, true
	}
	if fn, ok := s.lookup.Load().(func(string) (string, bool)); ok {
		return fn(bearer)
	}
	return "", false
}

func (s *authTokenStore) Verify(bearer string) bool {
	_, ok := s.UserFor(bearer)
	return ok
}

func (s *authTokenStore) Rotate(token string) {
	s.v.Store(token)
}

// Dependencies is the dependency injection container.
type Dependencies struct {
	Config             *config.Config
	Listener           net.Listener
	ShutdownCtx        context.Context
	ShutdownCancel     context.CancelFunc
	WaitGroup          sync.WaitGroup
	PassiveSaveShutdown atomic.Bool
	Manager            *fleet.Manager
	ConnRegistry       *fleet.ConnRegistry
	RateLimiter        *fleet.RateLimiter
	Authenticator      *auth.Authenticator
	AuthTokens         *authTokenStore
	PermMgr            *auth.PermissionManager
	CmdEnforcer        *auth.CommandEnforcer
	InviteSlotMgr      *auth.SlotManager
	ReverseHub         *reverse.Hub
	GossipNode         *gossip.Node
	Tunnel             *tunnel.Tunnel
	LBListener         net.Listener
	Reconciler         *controller.Reconciler
	AutoScaler         *controller.AutoScaler
	RolloutCtrl        *controller.RolloutController
	StorageCtrl        *storage.StorageController
	QuarantineCtrl     *security.QuarantineController
	Migrator           *controller.DataMigrator
	SlotMgr            *deca.SlotManager
	BWPool             *deca.BandwidthPool
	DecaExec           *deca.Executor
	MasterEngine       *deca.MasterEngine
	WlMgr              *workload.Manager
	LifecycleMgr       *lifecycle.Manager
	AuditLogger        *audit.Logger
	PassiveEngine      *passive.Engine
	Reviver            *provider.AutoReviver
	ConsensusNode      *consensus.Node
	RaftEnabled        bool
	Handler            *dashboard.Handler
	DecaHandler        *dashboard.DecaHandler
	PeerNodes          *PeerNodes
	UsedInvitesPath    string
	DownloadShares     *downloadShareStore
	BandwidthShares    *bandwidthShareStore
	MicroHub           *microHub
	ConnectCodeHub     *connectCodeHub
	PlannerEngine      *planner.Planner
	DataLocPlanner     *datalocality.Planner
}

// New initialises all subsystems in dependency order.
func New(cfg *config.Config) (*Dependencies, error) {
	ctx, cancel := context.WithCancel(context.Background())
	d := &Dependencies{
		Config:         cfg,
		ShutdownCtx:    ctx,
		ShutdownCancel: cancel,
		PeerNodes:      &PeerNodes{},
	}

	port, listener := findPort(strconv.Itoa(cfg.Port), 9090, cfg.BindHost)
	cfg.Port = port
	d.Listener = listener
	if cfg.NexusID == "" {
		cfg.NexusID = fmt.Sprintf("nexus-%d", port)
	}
	d.AuthTokens = newAuthTokenStore(cfg.AuthToken)
	if cfg.MemoryOnly {
		slog.Info("Core memory only mode")
	}

	var err error
	d.Manager, err = fleet.NewManager(cfg.DBPath("fleet"))
	if err != nil {
		return nil, fmt.Errorf("fleet: %w", err)
	}
	d.ConnRegistry = fleet.NewConnRegistry(int(cfg.MaxConns))
	d.ReverseHub = reverse.NewHub(d.ConnRegistry)
	d.PassiveEngine = passive.NewEngine()
	if ps := cfg.PassiveStatePath(); ps != "" {
		if err := d.PassiveEngine.Load(ps); err != nil {
			slog.Warn("Passive engine load failed", "err", err)
		}
	}
	d.RateLimiter = fleet.NewRateLimiter(10.0, 20)
	d.Reviver = provider.NewAutoReviver()

	// Raft
	if cfg.RaftEnabled {
		raftCfg := consensus.DefaultConfig()
		raftCfg.NodeID = cfg.NexusID
		raftCfg.BindAddress = cfg.RaftBind
		raftCfg.RaftDir = cfg.RaftDir
		raftCfg.SingleNode = cfg.RaftSingleNode || len(cfg.RaftPeers) == 0
		raftCfg.Peers = cfg.RaftPeers
		d.ConsensusNode, err = consensus.New(raftCfg)
		if err != nil {
			slog.Error("Consensus/Raft init failed", "err", err)
			d.RaftEnabled = false
		} else {
			d.RaftEnabled = true
		}
	}

	// Controllers
	d.Reconciler = controller.NewReconciler(d.Manager, d.ConnRegistry, d.Reviver)
	d.AutoScaler = controller.NewAutoScaler(d.Manager, d.Reconciler)
	d.RolloutCtrl = controller.NewRolloutController(d.Manager, d.ConnRegistry)
	d.StorageCtrl = storage.NewStorageController(d.Manager)
	d.QuarantineCtrl = security.NewQuarantineController(d.Manager, d.ConnRegistry)
	d.Migrator = controller.NewDataMigrator(d.Manager, d.StorageCtrl)

	// Deca
	d.SlotMgr = deca.NewSlotManager()
	d.BWPool = deca.NewBandwidthPool(1081)
	d.DecaExec = deca.NewExecutor(d.SlotMgr, d.BWPool)
	d.MasterEngine = deca.NewMasterEngine()
	for _, e := range []deca.Engine{
		deca.NewSSHEngine(),
		deca.NewWSAgentEngine(),
		deca.NewLightningEngine(),
		deca.NewColabEngine(),
		deca.NewRenderEngine(),
		deca.NewCustomEngine(),
		deca.NewAPIEngine(),
		deca.NewDockerEngine(),
		deca.NewSandboxEngine(),
		deca.NewTunnelEngine(),
	} {
		d.DecaExec.RegisterEngine(e)
	}

	// Workload
	d.WlMgr, err = workload.NewManager(cfg.DBPath("workloads"), d.ConnRegistry, d.Manager)
	if err != nil {
		return nil, fmt.Errorf("workload: %w", err)
	}
	d.LifecycleMgr = lifecycle.NewManager(d.Manager, d.ConnRegistry, d.WlMgr)

	// Audit
	d.AuditLogger, err = audit.NewLogger(cfg.DBPath("audit"))
	if err != nil {
		return nil, fmt.Errorf("audit: %w", err)
	}
	d.AuditLogger.Info("server", "startup", "system", "", "Nexus starting",
		map[string]interface{}{"nexus_id": cfg.NexusID, "port": port})

	dataDir := fmt.Sprintf("data_%s", cfg.NexusID)
	_ = os.MkdirAll(dataDir, 0755)
	d.UsedInvitesPath = filepath.Join(dataDir, "used_invites.json")
	d.DownloadShares = newDownloadShareStore()
	d.BandwidthShares = newBandwidthShareStore()
	d.MicroHub = newMicroHub()
	d.ConnectCodeHub = newConnectCodeHub()

	// Auth
	d.DownloadShares.SetPath(filepath.Join(dataDir, "download_shares.json"))
	d.BandwidthShares.SetPath(filepath.Join(dataDir, "bandwidth_shares.json"))
	d.Authenticator, err = auth.NewAuthenticator(cfg.DBPath("auth"), "OmegaVPS")
	if err != nil {
		return nil, fmt.Errorf("auth: %w", err)
	}
	d.AuthTokens.BindLookup(func(token string) (string, bool) {
		s, err := d.Authenticator.ValidateSession(token)
		if err != nil || s == nil || s.UserLabel == "" { return "", false }
		return s.UserLabel, true
	})
	d.PermMgr, err = auth.NewPermissionManager(d.Authenticator.DB())
	if err != nil { return nil, fmt.Errorf("perms: %w", err) }
	if d.PermMgr.GetUserByLabel("admin") == nil {
		d.PermMgr.CreateUser("admin", auth.RoleAdmin)
	}
	d.CmdEnforcer, err = auth.NewPersistentCommandEnforcer(d.Authenticator.DB())
	if err != nil { return nil, fmt.Errorf("cmd: %w", err) }
	d.InviteSlotMgr, err = auth.NewSlotManager(d.Authenticator.DB())
	if err != nil { return nil, fmt.Errorf("slot: %w", err) }

	// Tunnel
	tunType := tunnel.TunnelNone
	switch cfg.TunnelProvider {
	case "cloudflare", "cf":
		tunType = tunnel.TunnelCloudflare
	case "ngrok":
		tunType = tunnel.TunnelNgrok
	case "serveo":
		tunType = tunnel.TunnelServeo
	case "nginx":
		tunType = tunnel.TunnelNginx
	case "tailscale":
		tunType = tunnel.TunnelTailscale
	}
	d.Tunnel = tunnel.New(tunType, port, cfg.TunnelDomain, cfg.TunnelToken)

	// Planner
	d.DataLocPlanner = datalocality.NewPlanner()
	kfabStore := knowledgefabric.NewEngine(cfg.NexusID).Store()
	d.PlannerEngine = planner.New(&relSrc{kfabStore}, d.DataLocPlanner)

	// Dashboard
	d.Handler = dashboard.NewHandler(d.Manager, cfg.NexusID, cfg.IsPrimary(),
		&d.PeerNodes.mu, &d.PeerNodes.list)
	d.DecaHandler = dashboard.NewDecaHandler(d.DecaExec)
	d.DecaHandler.MasterEngine = d.MasterEngine

	return d, nil
}

// Close cleans up all subsystems.
func (d *Dependencies) Close() {
	d.ShutdownCancel()
	if d.ConsensusNode != nil { d.ConsensusNode.Close() }
	if d.GossipNode != nil { d.GossipNode.Stop() }
	if d.Tunnel != nil { d.Tunnel.Stop() }
	if d.AuditLogger != nil { d.AuditLogger.Close() }
	if d.Authenticator != nil { d.Authenticator.Close() }
	d.WlMgr.Close()
	d.BWPool.StopSOCKS5()
	d.Manager.Stop()
	d.WaitGroup.Wait()
}

// findPort finds an available port and returns an open listener.
func findPort(preferred string, defaultPort int, bindHost string) (int, net.Listener) {
	start := defaultPort
	if preferred != "" {
		if p, err := strconv.Atoi(preferred); err == nil && p > 0 { start = p }
	}
	bind := bindHost
	if bind == "" { bind = "0.0.0.0" }
	for i := 0; i < 100; i++ {
		port := start + i
		ln, err := net.Listen("tcp", net.JoinHostPort(bind, strconv.Itoa(port)))
		if err == nil { return port, ln }
		slog.Warn("Port busy, retrying", "port", port, "next", port+1)
	}
	slog.Error("No available port", "start", start)
	os.Exit(1)
	return 0, nil
}

// relSrc adapts the Knowledge Fabric store as a planner.ReliabilitySource.
type relSrc struct {
	store *knowledgefabric.KnowledgeStore
}

func (s *relSrc) ProviderReliability(provider string) float64 {
	rec := s.store.Query(knowledgefabric.KindProviderBehavior, provider,
		knowledgefabric.KeySuccessRate)
	if rec != nil { return rec.Value }
	return -1
}

