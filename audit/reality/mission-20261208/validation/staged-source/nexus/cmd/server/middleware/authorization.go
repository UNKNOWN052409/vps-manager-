package middleware

import (
	"net/http"
	"strings"
)

// Administrative mutations and credential/permission management are not granted
// merely by possessing a browser session. Node exec has its own role policy.
func requiresAdministrator(r *http.Request) bool {
	for _, prefix := range []string{"/api/users", "/api/permissions", "/api/security/", "/api/connect/", "/api/invites/", "/api/policies"} {
		if r.URL.Path == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(r.URL.Path, strings.TrimSuffix(prefix, "/")+"/") {
			return true
		}
	}
	if r.URL.Path == "/api/cluster/exec" {
		return true
	}
	return r.Method != http.MethodGet && r.Method != http.MethodHead && r.URL.Path != "/api/nodes/exec"
}
