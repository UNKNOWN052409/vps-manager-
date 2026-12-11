package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/omega-vps/nexus/internal/auth"
	"github.com/omega-vps/nexus/internal/blueprint"
	"github.com/omega-vps/nexus/internal/datalocality"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/intent"
	"github.com/omega-vps/nexus/internal/workload"
)

// ── Data Locality Handlers ──

func handleDataLocalityStats(dlp *datalocality.Planner) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(dlp.Stats())
	}
}

func handleDataLocalityRecord(dlp *datalocality.Planner) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			DatasetID string  `json:"dataset_id"`
			CellID    string  `json:"cell_id"`
			SizeGB    float64 `json:"size_gb"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		if req.DatasetID == "" || req.CellID == "" {
			json.NewEncoder(w).Encode(map[string]string{"error": "dataset_id and cell_id are required"})
			return
		}
		dlp.RecordLocation(req.DatasetID, req.CellID, req.SizeGB)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status":     "recorded",
			"dataset_id": req.DatasetID,
			"cell_id":    req.CellID,
			"size_gb":    req.SizeGB,
		})
	}
}

func handleDataLocalityLocate(dlp *datalocality.Planner) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, http.StatusMethodNotAllowed)
			return
		}
		dsID := r.URL.Query().Get("dataset")
		if dsID == "" {
			json.NewEncoder(w).Encode(map[string]string{"error": "dataset query param required"})
			return
		}
		locs := dlp.GetLocations(dsID)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"dataset":   dsID,
			"locations": locs,
			"count":     len(locs),
		})
	}
}

// ── Blueprint Handler ──

func handleBlueprints(bpReg *blueprint.Registry, ie *intent.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		id := strings.TrimPrefix(r.URL.Path, "/api/blueprints/")

		// Support /api/blueprints/{id}/execute
		if strings.HasSuffix(id, "/execute") {
			bpID := strings.TrimSuffix(id, "/execute")
			bp := bpReg.Get(bpID)
			if bp == nil {
				http.Error(w, `{"error":"blueprint not found"}`, http.StatusNotFound)
				return
			}
			newIntent := &intent.Intent{
				ID:      fmt.Sprintf("intent-%s-%d", bpID, time.Now().Unix()),
				Label:   bp.Name,
				Goal:    "run",
				Payload: bp.Entry,
				Status:  intent.StatusPending,
			}
			if bp.Constraints != nil {
				newIntent.Budget = &intent.Budget{MaxCostUSD: bp.Constraints.BudgetUSD}
			}
			ie.SubmitIntent(newIntent)
			go func(id string) {
				if _, err := ie.Compile(id); err != nil {
					slog.Warn("Intent compile failed", "id", id, "err", err)
				}
			}(newIntent.ID)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"intent_id": newIntent.ID,
				"status":    "submitted",
				"blueprint": bpID,
			})
			bpReg.IncrementExecutions(bpID)
			return
		}

		bp := bpReg.Get(id)
		if bp == nil {
			http.Error(w, `{"error":"blueprint not found"}`, http.StatusNotFound)
			return
		}
		if r.Method == "DELETE" {
			bpReg.Delete(id)
			json.NewEncoder(w).Encode(map[string]string{"status": "deleted"})
			return
		}
		json.NewEncoder(w).Encode(bp)
	}
}

// ── Reservoir Handler ──

func handleReservoir(mgr *fleet.Manager, tokens *authTokenStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if tokens == nil || !tokens.Verify(auth.BearerToken(r)) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		json.NewEncoder(w).Encode(reservoirTelemetry(mgr, time.Now()))
	}
}

// ── File Staging Handler ──

func handleStage(fs *workload.FileStager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case "POST":
			var req struct {
				Source string `json:"source"`
				Target string `json:"target"`
				CellID string `json:"cell_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
				return
			}
			t := fs.StageFile(req.Source, req.Target, req.CellID)
			json.NewEncoder(w).Encode(t)
		case "GET":
			id := r.URL.Query().Get("id")
			if id != "" {
				t := fs.GetTransfer(id)
				if t == nil {
					http.Error(w, `{"error":"transfer not found"}`, http.StatusNotFound)
					return
				}
				json.NewEncoder(w).Encode(t)
			} else {
				json.NewEncoder(w).Encode(fs.ListTransfers())
			}
		default:
			http.Error(w, `{"error":"use POST or GET"}`, http.StatusMethodNotAllowed)
		}
	}
}
