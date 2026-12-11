// Package bootstrap initializes the Fabric Runtime — wire up dependencies,
// configure modules, and start the agent. This is the entry point called
// by cmd/agent/main.go before the connect loop.
//
// Architecture:
//   - Creates the DI container
//   - Registers all modules (implementations registered, not just interfaces)
//   - Resolves and starts the runtime
//   - Returns a clean shutdown function
package bootstrap

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	runstd "runtime"
	"strings"
	"syscall"
	"time"

	"github.com/omega-vps/sentry/internal/api"
	"github.com/omega-vps/sentry/internal/audit"
	"github.com/omega-vps/sentry/internal/auth"
	"github.com/omega-vps/sentry/internal/authz"
	"github.com/omega-vps/sentry/internal/capability"
	"github.com/omega-vps/sentry/internal/certs"
	"github.com/omega-vps/sentry/internal/command"
	"github.com/omega-vps/sentry/internal/config"
	"github.com/omega-vps/sentry/internal/di"
	"github.com/omega-vps/sentry/internal/env"
	"github.com/omega-vps/sentry/internal/events"
	"github.com/omega-vps/sentry/internal/executor"
	"github.com/omega-vps/sentry/internal/filesystem"
	"github.com/omega-vps/sentry/internal/health"
	"github.com/omega-vps/sentry/internal/identity"
	"github.com/omega-vps/sentry/internal/lifecycle"
	"github.com/omega-vps/sentry/internal/logging"
	"github.com/omega-vps/sentry/internal/metrics"
	"github.com/omega-vps/sentry/internal/plugin"
	"github.com/omega-vps/sentry/internal/recovery"
	"github.com/omega-vps/sentry/internal/rpc"
	runpkg "github.com/omega-vps/sentry/internal/runtime"
	"github.com/omega-vps/sentry/internal/secrets"
	"github.com/omega-vps/sentry/internal/session"
	"github.com/omega-vps/sentry/internal/state"
	"github.com/omega-vps/sentry/internal/storage"
	"github.com/omega-vps/sentry/internal/terminal"
	"github.com/omega-vps/sentry/internal/transport"
	"github.com/omega-vps/sentry/internal/transport/connmgr"
	"github.com/omega-vps/sentry/internal/workload"

	"github.com/omega-vps/sentry/internal/cli"
	"github.com/omega-vps/sentry/internal/compat"
	"github.com/omega-vps/sentry/internal/ext"
	"github.com/omega-vps/sentry/internal/fflag"
	"github.com/omega-vps/sentry/internal/rpc/ipc"
	"github.com/omega-vps/sentry/internal/sdk"
	apicfg "github.com/omega-vps/sentry/internal/api/config"
	apirest "github.com/omega-vps/sentry/internal/api/rest"
	apiws "github.com/omega-vps/sentry/internal/api/ws"
)

// Result holds the initialized system components.
type Result struct {
	Container *di.Container
	Shutdown  func(context.Context) error
}

// Options configures the bootstrap process.
type Options struct {
	NodeID    string
	Token     string
	Group     string
	NexusAddr string
	Version   string
	DataDir   string
}

// FromEnv populates Options from environment variables.
func FromEnv() Options {
	return Options{
		NodeID:    envOr("SENTRY_NODE_ID", envOr("NODE_ID", "vps-unknown")),
		Token:     envOr("NEXUS_AUTH_TOKEN", ""),
		Group:     envOr("SENTRY_GROUP", "default"),
		NexusAddr: envOr("NEXUS_ADDR", "localhost:9090"),
		Version:   envOr("FABRIC_VERSION", "1.0.0"),
		DataDir:   envOr("SENTRY_DATA_DIR", "/opt/omegavps/data"),
	}
}

// Initialize creates and wires up the full system.
// Returns a Result with the DI container and shutdown function.
func Initialize(ctx context.Context, opts Options) (*Result, error) {
	c := di.New()

	// ── Layer 0: Foundation (no dependencies) ──
	registerConfigManager(c, opts)
	registerLogger(c, opts)
	registerEventBus(c)
	registerStateStore(c, opts)

	// ── Layer 0.5: Audit System ──
	registerAuditSystem(c)

	// ── Layer 1: Identity & Security ──
	registerIdentityManager(c)
	registerSecretsManager(c)
	registerCertsProvider(c, opts)
	registerAuthFramework(c, opts)
	registerAuthzFramework(c)
	registerCapabilityRegistry(c)

	// ── Layer 2: Environment & Lifecycle ──
	registerEnvDetector(c)
	registerLifecycleManager(c)
	registerMetricsRegistry(c)

	// ── Layer 3: Communication ──
	registerTransportManager(c, opts)
	registerMessageBus(c)
	registerConnectionManager(c)
	registerSessionManager(c) // authz-integrated session

	// ── Layer 4: Execution ──
	registerCommandRegistry(c)
	registerExecutor(c)
	registerFilesystemService(c)
	registerStorageManager(c)
	registerTerminalManager(c)
	registerWorkloadManager(c, opts)

	// ── Layer 5: Observability ──
	registerHealthManager(c)
	registerRecoveryManager(c)

	// ── Layer 6: API & Plugin ──
	registerAPIGateway(c)
	registerPluginLoader(c)
	registerCLI(c)
	registerSDK(c)
	registerCompat(c)
	registerExtFramework(c)
	registerFFlagEngine(c)
	registerRestAPI(c, opts)
	registerWSAPI(c)
	registerConfigAPI(c)
	registerIPC(c)

	// ── Layer 7: Runtime ──
	registerRuntime(c, opts)

	// ── Resolve all singletons to trigger instantiation ──
	resolveAll(c)

	// ── Build shutdown function ──
	shutdown := func(shutdownCtx context.Context) error {
		slog.Info("Shutting down Fabric Runtime")

		// Stop in reverse dependency order
		if rt, _ := c.Resolve(di.InterfaceRuntime); rt != nil {
			if eng, ok := rt.(*runpkg.Engine); ok {
				_ = eng.Stop(shutdownCtx)
			}
		}

		if pl, _ := c.Resolve(di.InterfacePlugin); pl != nil {
			if plugLoader, ok := pl.(*plugin.LoaderImpl); ok {
				_ = plugLoader.UnloadAll()
			}
		}

		if gw, _ := c.Resolve("api_gateway"); gw != nil {
			if apiGW, ok := gw.(*api.GatewayImpl); ok {
				_ = apiGW.Stop(shutdownCtx)
			}
		}

		if hm, _ := c.Resolve(di.InterfaceHealth); hm != nil {
			if healthMgr, ok := hm.(*health.ManagerImpl); ok {
				healthMgr.Stop()
			}
		}

		_ = c.StopAll(shutdownCtx)

		// Close event bus last
		if eb, _ := c.Resolve(di.InterfaceEventBus); eb != nil {
			if bus, ok := eb.(*events.BusImpl); ok {
				_ = bus.Close()
			}
		}

		return nil
	}

	return &Result{
		Container: c,
		Shutdown:  shutdown,
	}, nil
}

// Run starts the system and blocks until shutdown.
func Run(ctx context.Context, opts Options) error {
	result, err := Initialize(ctx, opts)
	if err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}

	slog.Info("Fabric Runtime initialized",
		"node_id", opts.NodeID,
		"group", opts.Group,
		"nexus", opts.NexusAddr,
		"version", opts.Version,
		"go", runstd.Version(),
		"os", runstd.GOOS,
		"arch", runstd.GOARCH,
	)

	// Start the runtime
	rt, _ := result.Container.Resolve(di.InterfaceRuntime)
	if rt != nil {
		if eng, ok := rt.(*runpkg.Engine); ok {
			if err := eng.Start(ctx); err != nil {
				return fmt.Errorf("bootstrap: runtime start: %w", err)
			}
		}
	}

	// Start all lifecycle hooks
	if err := result.Container.StartAll(ctx); err != nil {
		return fmt.Errorf("bootstrap: start: %w", err)
	}

	// Start periodic health checks
	if hm, _ := result.Container.Resolve(di.InterfaceHealth); hm != nil {
		if healthMgr, ok := hm.(*health.ManagerImpl); ok {
			healthMgr.Start(ctx, 30*time.Second)
		}
	}

	// Wait for shutdown signal
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	select {
	case <-ctx.Done():
		slog.Info("Runtime context cancelled, shutting down")
	case sig := <-sigCh:
		slog.Warn("Signal received", "signal", sig)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	return result.Shutdown(shutdownCtx)
}

// ── Registration helpers ──

func registerConfigManager(c *di.Container, opts Options) {
	c.MustRegister(di.InterfaceConfig, func(c *di.Container) (interface{}, error) {
		mgr := config.NewManager()
		mgr.Set(config.KeyNodeID, opts.NodeID)
		mgr.Set(config.KeyAuthToken, opts.Token)
		mgr.Set(config.KeyNexusAddr, opts.NexusAddr)
		mgr.Set(config.KeyNodeGroup, opts.Group)

		// Register file-based config source if config file exists
		cfgPath := os.Getenv("SENTRY_CONFIG_FILE")
		if cfgPath == "" {
			cfgPath = filepath.Join(opts.DataDir, "config.json")
		}
		fileSrc := config.NewFileSource(cfgPath, 50)
		mgr.RegisterSource(fileSrc)

		return mgr, nil
	})
}

func registerLogger(c *di.Container, opts Options) {
	c.MustRegister(di.InterfaceLogger, func(c *di.Container) (interface{}, error) {
		level := logging.LevelFromString(os.Getenv("SENTRY_LOG_LEVEL"))
		format := logging.FormatText
		if os.Getenv("SENTRY_LOG_FORMAT") == "json" {
			format = logging.FormatJSON
		}

		return logging.NewLogger(&logging.Config{
			Level:  level,
			Format: format,
			Output: os.Stderr,
		}), nil
	})
}

func registerEventBus(c *di.Container) {
	c.MustRegister(di.InterfaceEventBus, func(c *di.Container) (interface{}, error) {
		return events.NewBus(256), nil
	})
}

func registerStateStore(c *di.Container, opts Options) {
	c.MustRegister(di.InterfaceState, func(c *di.Container) (interface{}, error) {
		store := state.NewStore(opts.DataDir)
		if err := store.Load(); err != nil {
			slog.Warn("Failed to load state", "error", err)
		}
		return store, nil
	})
}

func registerAuditSystem(c *di.Container) {
	c.MustRegister("audit_logger", func(c *di.Container) (interface{}, error) {
		return audit.NewDefaultLogger(), nil
	})
}

func registerIdentityManager(c *di.Container) {
	c.MustRegister(di.InterfaceIdentity, func(c *di.Container) (interface{}, error) {
		s, _ := c.Resolve(di.InterfaceState)
		var store identity.Store
		if st, ok := s.(*state.StoreImpl); ok {
			store = &stateStoreAdapter{StoreImpl: st}
		}

		mgr := identity.NewManager(store)

		// Try to load existing identity
		if _, err := mgr.Load(); err != nil {
			// Generate new identity
			slog.Info("No existing identity found, generating new one")
			if _, err := mgr.Generate(); err != nil {
				return nil, fmt.Errorf("bootstrap: identity generate: %w", err)
			}
		}

		return mgr, nil
	})
}

func registerSecretsManager(c *di.Container) {
	c.MustRegister(di.InterfaceSecrets, func(c *di.Container) (interface{}, error) {
		mgr := secrets.NewManager()

		// Register env backend as first priority
		mgr.RegisterBackend(100, &secrets.EnvBackend{})

		// Register file-based backend if data dir is available
		dataDir := os.Getenv("SENTRY_DATA_DIR")
		if dataDir != "" {
			fileBackend := newFileSecretsBackend(filepath.Join(dataDir, "secrets"))
			mgr.RegisterBackend(50, fileBackend)
		}

		return mgr, nil
	})
}

func registerCertsProvider(c *di.Container, opts Options) {
	c.MustRegister(di.InterfaceCerts, func(c *di.Container) (interface{}, error) {
		certDir := filepath.Join(opts.DataDir, "certs")
		cfg := certs.DefaultConfig(certDir)
		cfg.CommonName = opts.NodeID
		cfg.DNSNames = append(cfg.DNSNames, opts.NodeID)

		provider := certs.NewProvider(cfg)

		// Inject audit logger
		if al, _ := c.Resolve("audit_logger"); al != nil {
			if l, ok := al.(*audit.LoggerImpl); ok {
				provider.SetAuditLogger(l)
			}
		}

		if err := provider.EnsureCertificate(); err != nil {
			slog.Warn("Failed to ensure certificate", "error", err)
		}

		return provider, nil
	})
}

// loadOrCreateAuthSecret returns the persisted JWT HMAC secret, creating it
// on first boot. An ephemeral per-boot secret would invalidate every issued
// token on restart; the file is 0600 and written atomically (tmp+rename) so
// a crash never leaves a truncated secret behind.
func loadOrCreateAuthSecret(dataDir string) ([]byte, error) {
	secretPath := filepath.Join(dataDir, "auth-secret")

	if secret, err := os.ReadFile(secretPath); err == nil && len(secret) >= 32 {
		return secret, nil
	}

	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("bootstrap: generate auth secret: %w", err)
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("bootstrap: create data dir: %w", err)
	}
	tmp := secretPath + ".tmp"
	if err := os.WriteFile(tmp, secret, 0o600); err != nil {
		return nil, fmt.Errorf("bootstrap: write auth secret: %w", err)
	}
	if err := os.Rename(tmp, secretPath); err != nil {
		return nil, fmt.Errorf("bootstrap: persist auth secret: %w", err)
	}
	slog.Info("[Bootstrap] generated new JWT signing secret", "path", secretPath)
	return secret, nil
}

func registerAuthFramework(c *di.Container, opts Options) {
	c.MustRegister(di.InterfaceAuth, func(c *di.Container) (interface{}, error) {
		secret, err := loadOrCreateAuthSecret(opts.DataDir)
		if err != nil {
			slog.Error("[Bootstrap] auth secret persistence failed; using ephemeral secret (tokens will not survive restart)", "error", err)
			secret = make([]byte, 32)
			rand.Read(secret)
		}
		authenticator := auth.NewAuthenticator(secret, "fabric-agent")
		credStore := auth.NewMemoryCredentialStore()

		// Inject audit logger
		if al, _ := c.Resolve("audit_logger"); al != nil {
			if l, ok := al.(*audit.LoggerImpl); ok {
				authenticator.SetAuditLogger(l)
			}
		}

		// Store the auth token from config
		cfg, _ := c.Resolve(di.InterfaceConfig)
		if cfgMgr, ok := cfg.(*config.ManagerImpl); ok {
			if token := cfgMgr.Get(config.KeyAuthToken); token != "" {
				credStore.StoreSecret("", auth.TokenSession, []byte(token))
			}
		}

		authenticator.RegisterCredentialStore(credStore)
		return authenticator, nil
	})
}

func registerAuthzFramework(c *di.Container) {
	c.MustRegister(di.InterfaceAuthz, func(c *di.Container) (interface{}, error) {
		checker := authz.NewChecker()

		// Inject audit logger
		if al, _ := c.Resolve("audit_logger"); al != nil {
			if l, ok := al.(*audit.LoggerImpl); ok {
				checker.SetAuditLogger(l)
			}
		}

		// Configure whitelist from env
		whitelistStr := os.Getenv("SENTRY_EXEC_WHITELIST")
		if whitelistStr == "*" || os.Getenv("FABRIC_TRUSTED_EXEC") == "1" {
			checker.Whitelist().SetUnrestricted(true)
		} else if whitelistStr != "" {
			checker.Whitelist().SetAllowed(stringsSplit(whitelistStr, ","))
		}

		return checker, nil
	})
}

func registerCapabilityRegistry(c *di.Container) {
	c.MustRegister(di.InterfaceCapability, func(c *di.Container) (interface{}, error) {
		reg := capability.NewRegistry()

		// Inject audit logger
		if al, _ := c.Resolve("audit_logger"); al != nil {
			if l, ok := al.(*audit.LoggerImpl); ok {
				reg.SetAuditLogger(l)
			}
		}

		// Issue admin capability token with full access
		reg.Issue("admin", []string{"*:*"}, 0)

		return reg, nil
	})
}

func registerEnvDetector(c *di.Container) {
	c.MustRegister(di.InterfaceEnv, func(c *di.Container) (interface{}, error) {
		return env.NewDetector(), nil
	})
}

func registerLifecycleManager(c *di.Container) {
	c.MustRegister(di.InterfaceLifecycle, func(c *di.Container) (interface{}, error) {
		return lifecycle.NewManager(), nil
	})
}

func registerMetricsRegistry(c *di.Container) {
	c.MustRegister(di.InterfaceMetrics, func(c *di.Container) (interface{}, error) {
		return metrics.NewRegistry(), nil
	})
}

func registerTransportManager(c *di.Container, opts Options) {
	c.MustRegister(di.InterfaceTransport, func(c *di.Container) (interface{}, error) {
		// Build WebSocket URL. TLS is the default (wss); NEXUS_TLS_INSECURE
		// opts the deployment into plaintext ws for local/testing cores.
		wsAddr := opts.NexusAddr
		if wsAddr == "" {
			wsAddr = "localhost:9090"
		}
		insecure := false
		if cfg, err := c.Resolve(di.InterfaceConfig); err == nil {
			if cfgMgr, ok := cfg.(*config.ManagerImpl); ok {
				v := cfgMgr.Get(config.KeyTLSInsecure)
				insecure = v == "1" || v == "true"
			}
		}
		scheme := "wss"
		if insecure {
			scheme = "ws"
		}
		wsURL := fmt.Sprintf("%s://%s/agent", scheme, wsAddr)

		// Resolve TLS config from certs provider if available
		var tlsCfg *tls.Config
		if raw, err := c.Resolve(di.InterfaceCerts); err == nil {
			if provider, ok := raw.(*certs.ProviderImpl); ok {
				tlsCfg = provider.ClientConfig()
			}
		}

		dialer := transport.NewWSDialer(opts.Token, tlsCfg)
		mgr := transport.NewManager(dialer, wsURL)

		return mgr, nil
	})
}

func registerMessageBus(c *di.Container) {
	c.MustRegister(di.InterfaceMessageBus, func(c *di.Container) (interface{}, error) {
		bus := rpc.NewBus()
		return bus, nil
	})
}

func registerConnectionManager(c *di.Container) {
	c.MustRegister(di.InterfaceConnMgr, func(c *di.Container) (interface{}, error) {
		// InterfaceConnMgr is the connection REGISTRY (tracking, events,
		// state listeners) — not a second transport. A transport.ManagerImpl
		// with a nil dialer here would panic on first Connect.
		return connmgr.NewManager(), nil
	})
}

func registerSessionManager(c *di.Container) {
	c.MustRegister(di.InterfaceSession, func(c *di.Container) (interface{}, error) {
		mgr := session.NewManager()

		// Inject audit logger
		if al, _ := c.Resolve("audit_logger"); al != nil {
			if l, ok := al.(*audit.LoggerImpl); ok {
				mgr.SetAuditLogger(l)
			}
		}

		// Wire authz checker for session access validation
		if az, _ := c.Resolve(di.InterfaceAuthz); az != nil {
			if checker, ok := az.(*authz.CheckerImpl); ok {
				mgr.SetAuthzCheck(func(principalID string, action, resourceType string) error {
					res, err := checker.Authorize(context.Background(), &authz.Request{
						PrincipalID: principalID,
						Action:      authz.Action(action),
						Resource:    authz.Resource{Type: resourceType},
					})
					if err != nil {
						return err
					}
					if res.Decision != authz.Allow {
						return fmt.Errorf("session: access denied by policy: %s", res.Reason)
					}
					return nil
				})
			}
		}

		return mgr, nil
	})
}

func registerCommandRegistry(c *di.Container) {
	c.MustRegister(di.InterfaceCommand, func(c *di.Container) (interface{}, error) {
		return command.NewRegistry(), nil
	})
}

func registerExecutor(c *di.Container) {
	c.MustRegister(di.InterfaceExecutor, func(c *di.Container) (interface{}, error) {
		shellDetector := &executor.OSShellDetector{}
		mgr := executor.NewManager(shellDetector)

		// Inject audit logger
		if al, _ := c.Resolve("audit_logger"); al != nil {
			if l, ok := al.(*audit.LoggerImpl); ok {
				mgr.SetAuditLogger(l)
			}
		}

		return mgr, nil
	})
}

func registerFilesystemService(c *di.Container) {
	c.MustRegister(di.InterfaceFilesystem, func(c *di.Container) (interface{}, error) {
		return filesystem.NewService(""), nil
	})
}

func registerStorageManager(c *di.Container) {
	c.MustRegister(di.InterfaceStorage, func(c *di.Container) (interface{}, error) {
		return storage.NewManager(), nil
	})
}

func registerTerminalManager(c *di.Container) {
	c.MustRegister(di.InterfaceTerminal, func(c *di.Container) (interface{}, error) {
		return terminal.NewManager(), nil
	})
}

func registerWorkloadManager(c *di.Container, opts Options) {
	c.MustRegister(di.InterfaceWorkload, func(c *di.Container) (interface{}, error) {
		baseDir := filepath.Join(opts.DataDir, "workloads")
		return workload.NewManager(baseDir, "/bin/sh"), nil
	})
}

func registerHealthManager(c *di.Container) {
	c.MustRegister(di.InterfaceHealth, func(c *di.Container) (interface{}, error) {
		return health.NewManager(), nil
	})
}

func registerRecoveryManager(c *di.Container) {
	c.MustRegister(di.InterfaceRecovery, func(c *di.Container) (interface{}, error) {
		var transportMgr transport.Manager
		if t, err := c.Resolve(di.InterfaceTransport); err == nil {
			transportMgr, _ = t.(transport.Manager)
		}
		var lifecycleMgr lifecycle.Manager
		if l, err := c.Resolve(di.InterfaceLifecycle); err == nil {
			lifecycleMgr, _ = l.(lifecycle.Manager)
		}
		return recovery.NewManager(transportMgr, lifecycleMgr), nil
	})
}

func registerAPIGateway(c *di.Container) {
	c.MustRegister("api_gateway", func(c *di.Container) (interface{}, error) {
		// Resolve TLS config from certs provider if available
		var gw *api.GatewayImpl
		if raw, err := c.Resolve(di.InterfaceCerts); err == nil {
			if provider, ok := raw.(*certs.ProviderImpl); ok {
				if tlsCfg := provider.ServerConfig(); tlsCfg != nil {
					gw = api.NewGatewayWithTLS(tlsCfg)
				}
			}
		}
		if gw == nil {
			gw = api.NewGateway()
		}

		// Mount the real REST and WS handlers on the gateway — before this
		// the server listened with zero routes registered. REST uses a
		// subtree pattern so /api/v1/health resolves; WS upgrades at /ws.
		mux := gw.Mux()
		if raw, err := c.Resolve("rest_api"); err == nil {
			if handler, ok := raw.(http.Handler); ok {
				mux.Handle("/api/v1/", handler)
			}
		}
		if raw, err := c.Resolve("ws_api"); err == nil {
			if handler, ok := raw.(http.Handler); ok {
				mux.Handle("/ws", handler)
			}
		}
		return gw, nil
	})
}

func registerPluginLoader(c *di.Container) {
	c.MustRegister(di.InterfacePlugin, func(c *di.Container) (interface{}, error) {
		return plugin.NewLoader(), nil
	})
}

func registerCLI(c *di.Container) {
	c.MustRegister("cli", func(c *di.Container) (interface{}, error) {
		return cli.NewRegistry(), nil
	})
}

func registerSDK(c *di.Container) {
	c.MustRegister("sdk", func(c *di.Container) (interface{}, error) {
		return sdk.NewClient(""), nil
	})
}

func registerCompat(c *di.Container) {
	c.MustRegister("compat", func(c *di.Container) (interface{}, error) {
		return compat.NewLayer(), nil
	})
}

func registerExtFramework(c *di.Container) {
	c.MustRegister("extensions", func(c *di.Container) (interface{}, error) {
		return ext.NewRegistry(), nil
	})
}

func registerFFlagEngine(c *di.Container) {
	c.MustRegister("feature_flags", func(c *di.Container) (interface{}, error) {
		return fflag.NewEngine(nil), nil
	})
}

func registerRestAPI(c *di.Container, opts Options) {
	c.MustRegister("rest_api", func(c *di.Container) (interface{}, error) {
		handler := apirest.NewHandler()

		// Report the deployment's real version, not a hardcoded constant.
		handler.SetVersion(opts.Version)

		// Wire real health: aggregated status from the health manager plus
		// process uptime — no more hardcoded "unknown".
		if hm, err := c.Resolve(di.InterfaceHealth); err == nil {
			if mgr, ok := hm.(*health.ManagerImpl); ok {
				handler.SetHealthFn(func(ctx context.Context) map[string]interface{} {
					report := mgr.Run(ctx)
					checks := make([]health.Check, len(report.Checks))
					copy(checks, report.Checks)
					return map[string]interface{}{
						"status":  report.Status.String(),
						"healthy": report.Status == health.StatusHealthy,
						"checks":  checks,
						"uptime":  report.Uptime.String(),
					}
				})
			}
		}

		// Wire real stats: live metrics registry export.
		if mr, err := c.Resolve(di.InterfaceMetrics); err == nil {
			if reg, ok := mr.(*metrics.RegistryImpl); ok {
				handler.SetStatsFn(func(ctx context.Context) map[string]interface{} {
					prom, err := reg.ExportPrometheus()
					stats := map[string]interface{}{
						"prometheus": string(prom),
					}
					if err != nil {
						stats["export_error"] = err.Error()
					}
					return stats
				})
			}
		}

		return handler, nil
	})
}

func registerWSAPI(c *di.Container) {
	c.MustRegister("ws_api", func(c *di.Container) (interface{}, error) {
		handler := apiws.NewHandler()

		// Gate the upgrade on the deployment's auth token. Without one the
		// handler refuses every upgrade (fail-closed), so a fresh install
		// cannot accidentally expose an unauthenticated WS endpoint.
		if cfg, err := c.Resolve(di.InterfaceConfig); err == nil {
			if cfgMgr, ok := cfg.(*config.ManagerImpl); ok {
				if token := cfgMgr.Get(config.KeyAuthToken); token != "" {
					handler.SetAuthToken(token)
				}
			}
		}

		// Optional origin allowlist from the environment.
		if origins := os.Getenv("FABRIC_WS_ALLOWED_ORIGINS"); origins != "" {
			handler.SetAllowedOrigins(strings.Split(origins, ","))
		}

		return handler, nil
	})
}

func registerConfigAPI(c *di.Container) {
	c.MustRegister("config_api", func(c *di.Container) (interface{}, error) {
		return apicfg.NewHandler(), nil
	})
}

func registerIPC(c *di.Container) {
	c.MustRegister("ipc", func(c *di.Container) (interface{}, error) {
		return ipc.NewIPC(), nil
	})
}

func registerRuntime(c *di.Container, opts Options) {
	c.MustRegister(di.InterfaceRuntime, func(c *di.Container) (interface{}, error) {
		eng := runpkg.NewEngine(opts.NodeID)

		// Register all modules with the runtime
		if eb, _ := c.Resolve(di.InterfaceEventBus); eb != nil {
			eng.RegisterModule("event_bus", eb)
		}
		if cfg, _ := c.Resolve(di.InterfaceConfig); cfg != nil {
			eng.RegisterModule("config", cfg)
		}
		if idMgr, _ := c.Resolve(di.InterfaceIdentity); idMgr != nil {
			eng.RegisterModule("identity", idMgr)
		}
		if lc, _ := c.Resolve(di.InterfaceLifecycle); lc != nil {
			eng.RegisterModule("lifecycle", lc)
		}
		if rt, _ := c.Resolve(di.InterfaceTransport); rt != nil {
			eng.RegisterModule("transport", rt)
		}
		if mb, _ := c.Resolve(di.InterfaceMessageBus); mb != nil {
			eng.RegisterModule("message_bus", mb)
		}
		if exec, _ := c.Resolve(di.InterfaceExecutor); exec != nil {
			eng.RegisterModule("executor", exec)
		}
		if fs, _ := c.Resolve(di.InterfaceFilesystem); fs != nil {
			eng.RegisterModule("filesystem", fs)
		}
		if hm, _ := c.Resolve(di.InterfaceHealth); hm != nil {
			eng.RegisterModule("health", hm)
		}
		if mtr, _ := c.Resolve(di.InterfaceMetrics); mtr != nil {
			eng.RegisterModule("metrics", mtr)
		}
		if auth, _ := c.Resolve(di.InterfaceAuth); auth != nil {
			eng.RegisterModule("auth", auth)
		}
		if authz, _ := c.Resolve(di.InterfaceAuthz); authz != nil {
			eng.RegisterModule("authz", authz)
		}
		if capReg, _ := c.Resolve(di.InterfaceCapability); capReg != nil {
			eng.RegisterModule("capability", capReg)
		}

		// ── Real starters: Start() refuses to boot without these ──

		// 1. Transport: dial the nexus core, then keep the connection live
		// with real-metric heartbeats. The agent's whole purpose is this
		// connection; without it the runtime is decorative.
		if rt, _ := c.Resolve(di.InterfaceTransport); rt != nil {
			if tm, ok := rt.(transport.Manager); ok {
				eng.AddStarter(func(ctx context.Context) error {
					if _, err := tm.Connect(ctx); err != nil {
						return fmt.Errorf("transport connect: %w", err)
					}
					// Heartbeats keep the mesh membership alive; they sample
					// real gopsutil metrics, never constants. The supervisor
					// heals the connection forever after a core outage.
					startHeartbeatLoop(ctx, tm, opts.NodeID, opts.Group, 5*time.Second)
					StartReconnectSupervisor(ctx, tm)
					return nil
				})
				eng.AddStopper(func(ctx context.Context) error {
					return tm.Disconnect(ctx)
				})
			}
		}

		// 2. API gateway: serve REST/WS handlers on the configured address.
		if gw, _ := c.Resolve("api_gateway"); gw != nil {
			if g, ok := gw.(*api.GatewayImpl); ok {
				addr := os.Getenv("FABRIC_API_ADDR")
				if addr == "" {
					addr = "127.0.0.1:9051"
				}
				eng.AddStarter(func(ctx context.Context) error {
					return g.Start(ctx, addr)
				})
				eng.AddStopper(func(ctx context.Context) error {
					return g.Stop(ctx)
				})
			}
		}

		return eng, nil
	})
}

// resolveAll triggers instantiation of all registered singletons.
func resolveAll(c *di.Container) {
	for _, name := range c.Registered() {
		c.MustResolve(name)
	}
}

// ── Helpers ──

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func stringsSplit(s, sep string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, part := range split(s, sep) {
		trimmed := trimSpace(part)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func split(s, sep string) []string {
	var out []string
	start := 0
	for i := 0; i+len(sep) <= len(s); i++ {
		if s[i:i+len(sep)] == sep {
			out = append(out, s[start:i])
			start = i + len(sep)
		}
	}
	out = append(out, s[start:])
	return out
}

func trimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t') {
		end--
	}
	return s[start:end]
}

// ── Adapters ──

// stateStoreAdapter adapts state.StoreImpl to identity.Store.
type stateStoreAdapter struct {
	*state.StoreImpl
}

func (a *stateStoreAdapter) ReadIdentity() (*identity.Identity, error) {
	entry, err := a.Get(context.Background(), "identity/node")
	if err != nil {
		return nil, err
	}
	var id identity.Identity
	if err := jsonUnmarshal(entry.Value, &id); err != nil {
		return nil, err
	}
	return &id, nil
}

func (a *stateStoreAdapter) WriteIdentity(id *identity.Identity) error {
	data, err := jsonMarshal(id)
	if err != nil {
		return err
	}
	return a.Set(context.Background(), "identity/node", data)
}

func (a *stateStoreAdapter) ReadKey() ([]byte, error) {
	entry, err := a.Get(context.Background(), "identity/key")
	if err != nil {
		return nil, err
	}
	return entry.Value, nil
}

func (a *stateStoreAdapter) WriteKey(data []byte) error {
	return a.Set(context.Background(), "identity/key", data)
}

// fileSecretsBackend reads secrets from files, with optional AES-256-GCM encryption.
type fileSecretsBackend struct {
	dir       string
	masterKey []byte // 32 bytes for AES-256; empty = plaintext fallback
}

func newFileSecretsBackend(dir string) *fileSecretsBackend {
	b := &fileSecretsBackend{dir: dir}
	if keyHex := os.Getenv("SENTRY_MASTER_KEY"); keyHex != "" {
		key, err := hex.DecodeString(keyHex)
		if err != nil {
			slog.Warn("[Secrets] Invalid SENTRY_MASTER_KEY hex, falling back to plaintext", "error", err)
		} else if len(key) != 32 {
			slog.Warn("[Secrets] SENTRY_MASTER_KEY must be 32 bytes (64 hex chars), falling back to plaintext", "len", len(key))
		} else {
			b.masterKey = key
			slog.Info("[Secrets] AES-256-GCM encryption enabled for file secrets backend")
		}
	} else {
		slog.Warn("[Secrets] SENTRY_MASTER_KEY not set — secrets stored as plaintext on disk")
	}
	return b
}

func (f *fileSecretsBackend) encrypt(plaintext []byte) ([]byte, error) {
	if f.masterKey == nil {
		return plaintext, nil
	}
	block, err := aes.NewCipher(f.masterKey)
	if err != nil {
		return nil, fmt.Errorf("secrets encrypt: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secrets encrypt gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("secrets encrypt nonce: %w", err)
	}
	return gcm.Seal(nonce, nonce, plaintext, nil), nil
}

func (f *fileSecretsBackend) decrypt(ciphertext []byte) ([]byte, error) {
	if f.masterKey == nil {
		return ciphertext, nil
	}
	block, err := aes.NewCipher(f.masterKey)
	if err != nil {
		return nil, fmt.Errorf("secrets decrypt: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secrets decrypt gcm: %w", err)
	}
	nonceSize := gcm.NonceSize()
	if len(ciphertext) < nonceSize {
		return nil, fmt.Errorf("secrets decrypt: ciphertext too short")
	}
	nonce, ciphertext := ciphertext[:nonceSize], ciphertext[nonceSize:]
	return gcm.Open(nil, nonce, ciphertext, nil)
}

func (f *fileSecretsBackend) Get(ctx context.Context, key string) (*secrets.Secret, error) {
	data, err := os.ReadFile(filepath.Join(f.dir, key))
	if err != nil {
		return nil, err
	}
	plaintext, err := f.decrypt(data)
	if err != nil {
		return nil, fmt.Errorf("secrets decrypt %q: %w", key, err)
	}
	return &secrets.Secret{
		ID:    key,
		Value: plaintext,
	}, nil
}

func (f *fileSecretsBackend) Set(ctx context.Context, key string, value []byte) error {
	if err := os.MkdirAll(f.dir, 0700); err != nil {
		return err
	}
	encrypted, err := f.encrypt(value)
	if err != nil {
		return fmt.Errorf("secrets encrypt %q: %w", key, err)
	}
	return os.WriteFile(filepath.Join(f.dir, key), encrypted, 0600)
}

func (f *fileSecretsBackend) Delete(ctx context.Context, key string) error {
	return os.Remove(filepath.Join(f.dir, key))
}

func (f *fileSecretsBackend) List(ctx context.Context) ([]string, error) {
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		return nil, err
	}
	keys := make([]string, len(entries))
	for i, e := range entries {
		keys[i] = e.Name()
	}
	return keys, nil
}

// Simple JSON marshal/unmarshal helpers.
func jsonMarshal(v interface{}) ([]byte, error) {
	return json.Marshal(v)
}

func jsonUnmarshal(data []byte, v interface{}) error {
	return json.Unmarshal(data, v)
}
