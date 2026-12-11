package dashboard

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

// Bind this composition test to the production main route contract rather than
// silently maintaining a second, drifting path list. The protected probe below
// checks ownership/registration; main's actual security and startup need their own
// isolated source-bound smoke test.
func TestRegisterAPIWithMainReservoirContract(t *testing.T) {
	_, here, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate source")
	}
	mainPath := filepath.Join(filepath.Dir(here), "..", "..", "cmd", "server", "main.go")
	file, err := parser.ParseFile(token.NewFileSet(), mainPath, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	registrations, dashboardCalls := 0, 0
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		receiver, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		if receiver.Name == "hdl" && sel.Sel.Name == "RegisterAPI" && len(call.Args) == 1 {
			if arg, ok := call.Args[0].(*ast.Ident); ok && arg.Name == "mux" {
				dashboardCalls++
			}
		}
		if receiver.Name != "mux" || sel.Sel.Name != "HandleFunc" || len(call.Args) != 2 {
			return true
		}
		literal, ok := call.Args[0].(*ast.BasicLit)
		if !ok {
			return true
		}
		route, err := strconv.Unquote(literal.Value)
		if err != nil || route != "/api/reservoir" {
			return true
		}
		registrations++
		factory, ok := call.Args[1].(*ast.CallExpr)
		if !ok {
			t.Error("main reservoir handler is no longer a factory call; review security contract")
			return true
		}
		name, ok := factory.Fun.(*ast.Ident)
		if !ok || name.Name != "handleReservoir" || len(factory.Args) != 2 {
			t.Error("main must retain handleReservoir(manager, authTokens)")
			return true
		}
		for i, expected := range []string{"manager", "authTokens"} {
			arg, ok := factory.Args[i].(*ast.Ident)
			if !ok || arg.Name != expected {
				t.Errorf("main reservoir argument %d must remain %s", i, expected)
			}
		}
		return true
	})
	if registrations != 1 || dashboardCalls != 1 {
		t.Fatalf("main route contract changed: reservoir=%d dashboard=%d", registrations, dashboardCalls)
	}
	for _, first := range []bool{true, false} {
		t.Run(strconv.FormatBool(first), func(t *testing.T) {
			mgr := newTestManager(t)
			t.Cleanup(mgr.Stop)
			h := NewHandler(mgr, "local", true, nil, nil)
			mux := http.NewServeMux()
			ownerCalls := 0
			registerMain := func() {
				mux.HandleFunc("/api/reservoir", func(w http.ResponseWriter, r *http.Request) {
					ownerCalls++
					if r.Header.Get("Authorization") != "Bearer unit-test-only" {
						http.Error(w, "unauthorized", http.StatusUnauthorized)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode(map[string]string{"owner": "main"})
				})
			}
			if first {
				h.RegisterAPI(mux)
				registerMain()
			} else {
				registerMain()
				h.RegisterAPI(mux)
			}
			for _, authorized := range []bool{false, true} {
				r := httptest.NewRequest(http.MethodGet, "/api/reservoir", nil)
				want := http.StatusUnauthorized
				if authorized {
					r.Header.Set("Authorization", "Bearer unit-test-only")
					want = http.StatusOK
				}
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, r)
				if w.Code != want {
					t.Fatalf("reservoir status=%d want=%d", w.Code, want)
				}
				if authorized && w.Body.String() != "{\"owner\":\"main\"}\n" {
					t.Fatalf("wrong route owner: %s", w.Body.String())
				}
			}
			if ownerCalls != 2 {
				t.Fatalf("main owner calls=%d", ownerCalls)
			}
			for route, want := range map[string]int{
				"/api/nodes": 200, "/api/stats": 200, "/api/groups": 200,
				"/api/mesh": 200, "/api/node/missing": 404, "/dashboard/api-client.js": 200,
			} {
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, route, nil))
				if w.Code != want {
					t.Errorf("preserved route %s status=%d want=%d", route, w.Code, want)
				}
			}
		})
	}
}

func TestRegisterAPIReservesReservoirForServer(t *testing.T) {
	h := NewHandler(nil, "local", false, nil, nil)
	mux := http.NewServeMux()
	h.RegisterAPI(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/reservoir", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("dashboard must leave reservoir unclaimed, got %d", w.Code)
	}
}
