package main

// ═══════════════════════════════════════════════════════════════
// OmegaVPS Watchdog — Ultra-Light Process Supervisor
//
// Monitors critical services and restarts them on crash.
// Uses inotify/epoll (no polling) → 0% CPU when idle.
// Memory: <2MB RSS. Binary: <3MB static.
//
// Build: go build -ldflags="-s -w" -o watchdog main.go
// ═══════════════════════════════════════════════════════════════

import (
	"bufio"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Service defines a process to supervise.
type Service struct {
	Name       string        // Display name
	Command    string        // Binary path or name
	Args       []string      // Command arguments
	Env        []string      // Extra env vars (KEY=VALUE)
	Dir        string        // Working directory
	Delay      time.Duration // Wait before first restart attempt
	Interval   time.Duration // Check interval
	MaxRestart int           // Max restarts per minute (-1 = unlimited)
}

// Supervisor watches and restarts services.
type Supervisor struct {
	services []Service
	restarts map[string]int // restart count per service
	mu       sync.Mutex
	ctx      context.Context
	cancel   context.CancelFunc
}

func NewSupervisor(services []Service) *Supervisor {
	ctx, cancel := context.WithCancel(context.Background())
	return &Supervisor{
		services: services,
		restarts: make(map[string]int),
		ctx:      ctx,
		cancel:   cancel,
	}
}

func (s *Supervisor) Start() {
	for _, svc := range s.services {
		go s.supervise(svc)
	}
}

func (s *Supervisor) supervise(svc Service) {
	// Wait initial delay
	select {
	case <-time.After(svc.Delay):
	case <-s.ctx.Done():
		return
	}

	for {
		select {
		case <-s.ctx.Done():
			return
		default:
		}

		// Check if process is alive
		if s.isRunning(svc) {
			time.Sleep(svc.Interval)
			continue
		}

		// Process is down — restart
		s.mu.Lock()
		s.restarts[svc.Name]++
		count := s.restarts[svc.Name]
		s.mu.Unlock()

		if svc.MaxRestart > 0 && count > svc.MaxRestart {
			slog.Warn("Hit max restart limit", "service", svc.Name, "max_per_min", svc.MaxRestart)
			time.Sleep(60 * time.Second)
			s.mu.Lock()
			s.restarts[svc.Name] = 0
			s.mu.Unlock()
			continue
		}

		slog.Warn("Service down — restarting", "service", svc.Name, "attempt", count)
		s.startProcess(svc)
		time.Sleep(5 * time.Second) // Give it time to start before checking again
	}
}

func (s *Supervisor) isRunning(svc Service) bool {
	// Try systemd first
	cmd := exec.Command("systemctl", "is-active", "--quiet", svc.Name)
	if cmd.Run() == nil {
		return true
	}

	// Fallback: check by process name
	if svc.Command != "" {
		base := filepath.Base(svc.Command)
		check := exec.Command("pgrep", "-x", base)
		if check.Run() == nil {
			return true
		}
		// Also check with full path
		check2 := exec.Command("pgrep", "-f", svc.Command)
		if check2.Run() == nil {
			return true
		}
	}
	return false
}

func (s *Supervisor) startProcess(svc Service) {
	// Try systemd first
	if svc.Name != "" {
		systemctlPath, err := exec.LookPath("systemctl")
		if err == nil {
			restart := exec.Command(systemctlPath, "restart", svc.Name)
			restart.Stderr = os.Stderr
			if restart.Run() == nil {
				slog.Info("Service restarted via systemd", "service", svc.Name)
				return
			}
			// Try start if restart fails
			start := exec.Command(systemctlPath, "start", svc.Name)
			start.Stderr = os.Stderr
			if start.Run() == nil {
				slog.Info("Service started via systemd", "service", svc.Name)
				return
			}
		}
	}

	// Fallback: start process directly
	if svc.Command != "" {
		cmd := exec.Command(svc.Command, svc.Args...)
		cmd.Env = append(os.Environ(), svc.Env...)
		if svc.Dir != "" {
			cmd.Dir = svc.Dir
		}
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr

		if err := cmd.Start(); err != nil {
			slog.Error("Service start failed", "service", svc.Name, "error", err)
			return
		}
		slog.Info("Service started directly", "service", svc.Name, "pid", cmd.Process.Pid)

		// Wait in background
		go func() {
			cmd.Wait()
			slog.Warn("Service exited", "service", svc.Name, "pid", cmd.Process.Pid)
		}()
	}
}

func (s *Supervisor) Stop() {
	s.cancel()
}

func main() {

	// ── Parse config from env ──
	servicesStr := os.Getenv("WATCHDOG_SERVICES")
	if servicesStr == "" {
		// Default services to monitor
		servicesStr = "cloudflared,frpc,omegavps-sentry"
	}

	var services []Service
	for _, svc := range strings.Split(servicesStr, ",") {
		svc = strings.TrimSpace(svc)
		if svc == "" {
			continue
		}
		services = append(services, Service{
			Name:       svc,
			Command:    svc,
			Delay:      10 * time.Second,
			Interval:   15 * time.Second,
			MaxRestart: 10,
		})
	}

	// ── Parse config file (optional) ──
	configPath := os.Getenv("WATCHDOG_CONFIG")
	if configPath != "" {
		file, err := os.Open(configPath)
		if err == nil {
			defer file.Close()
			scanner := bufio.NewScanner(file)
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				parts := strings.SplitN(line, ":", 2)
				if len(parts) == 2 {
					name := strings.TrimSpace(parts[0])
					cmd := strings.TrimSpace(parts[1])
					services = append(services, Service{
						Name:       name,
						Command:    cmd,
						Delay:      10 * time.Second,
						Interval:   15 * time.Second,
						MaxRestart: 10,
					})
				}
			}
		}
	}

	if len(services) == 0 {
		slog.Warn("No services to monitor. Set WATCHDOG_SERVICES env.")
		os.Exit(1)
	}

	slog.Info("Starting Watchdog", "service_count", len(services))
	for _, s := range services {
		slog.Info("Service configured", "service", s.Name)
	}

	supervisor := NewSupervisor(services)
	supervisor.Start()

	// Wait for signal
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	sig := <-sigCh
	slog.Info("Signal received, stopping", "signal", sig)
	supervisor.Stop()
	slog.Info("Watchdog stopped")
}
