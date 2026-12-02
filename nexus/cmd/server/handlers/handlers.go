package handlers

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"strconv"

	"github.com/omega-vps/nexus/cmd/server/middleware"
	"github.com/omega-vps/nexus/cmd/server/server"
	"github.com/omega-vps/nexus/internal/apipublish"
	"github.com/omega-vps/nexus/internal/auth"
	"github.com/omega-vps/nexus/internal/vnc"
)

// Register creates a ServeMux and registers all HTTP routes.
func Register(d *server.Dependencies, mw *middleware.Middleware) *http.ServeMux {
	mux := http.NewServeMux()

	// API Publisher routes
	apiPublisher := apipublish.NewPublisher(
		"https://"+d.Config.BindHost+":"+strconv.Itoa(d.Config.Port), nil)
	apiPublisher.SetMux(mux)

	// Auth routes
	mux.HandleFunc("/login", d.Authenticator.HandleLogin)
	mux.HandleFunc("/setup", d.Authenticator.HandleSetup)
	mux.HandleFunc("/logout", d.Authenticator.HandleLogout)
	mux.HandleFunc("/qr", d.Authenticator.HandleQR)
	mux.HandleFunc("/auth/status", d.Authenticator.HandleStatus)
	mux.HandleFunc("/invite/", d.Authenticator.HandleInvite)

	// VNC proxy
	vncProxy := vnc.NewProxy(d.Manager, func(userLabel, deviceID, permission string) bool {
		var permKey string
		switch permission {
		case "screen.view":
			permKey = auth.PermissionScreenView
		case "screen.control":
			permKey = auth.PermissionScreenControl
		default:
			return false
		}
		user := d.PermMgr.GetUserByLabel(userLabel)
		if user == nil {
			return false
		}
		return d.PermMgr.Can(user.ID, deviceID, permKey)
	})
	vncProxy.SetDialer(func(ctx context.Context, nodeID, address string) (net.Conn, error) {
		return d.ReverseHub.Dial(ctx, nodeID, address)
	})
	mux.HandleFunc("/vnc", d.Authenticator.AuthMiddleware(vncProxy.HandleNoVNC))
	mux.HandleFunc("/vnc/ws", d.Authenticator.AuthMiddleware(vncProxy.HandleWebSocket))

	slog.Info("Routes registered", "routes", "/login /setup /invite/ /auth/status /vnc")

	return mux
}
