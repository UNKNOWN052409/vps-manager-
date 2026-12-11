package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/omega-vps/nexus/internal/blueprint"
	"github.com/omega-vps/nexus/internal/datalocality"
	"github.com/omega-vps/nexus/internal/intent"
	"github.com/omega-vps/nexus/internal/workload"
)

func TestHandleDataLocalityRecord(t *testing.T) {
	dlp := datalocality.NewPlanner()
	h := handleDataLocalityRecord(dlp)

	// Valid POST
	body := `{"dataset_id":"ds1","cell_id":"cell-a","size_gb":4.5}`
	req := httptest.NewRequest(http.MethodPost, "/api/datalocality/record", strings.NewReader(body))
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json decode: %v", err)
	}
	if resp["status"] != "recorded" {
		t.Fatalf("expected status=recorded, got %v", resp["status"])
	}
	if resp["dataset_id"] != "ds1" {
		t.Fatalf("expected dataset_id=ds1, got %v", resp["dataset_id"])
	}
	if resp["size_gb"] != 4.5 {
		t.Fatalf("expected size_gb=4.5, got %v", resp["size_gb"])
	}

	// Verify it was stored
	locs := dlp.GetLocations("ds1")
	if len(locs) != 1 {
		t.Fatalf("expected 1 location, got %d", len(locs))
	}
	if locs[0].CellID != "cell-a" {
		t.Fatalf("expected cell-a, got %s", locs[0].CellID)
	}
}

func TestHandleDataLocalityRecord_Validation(t *testing.T) {
	dlp := datalocality.NewPlanner()
	h := handleDataLocalityRecord(dlp)

	// No POST
	req := httptest.NewRequest(http.MethodGet, "/api/datalocality/record", nil)
	w := httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET, got %d", w.Code)
	}

	// Missing required fields
	body := `{"dataset_id":"","cell_id":""}`
	req = httptest.NewRequest(http.MethodPost, "/api/datalocality/record", strings.NewReader(body))
	w = httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 (returns json error), got %d", w.Code)
	}
	var resp map[string]string
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["error"] == "" {
		t.Fatal("expected error for missing fields")
	}

	// Invalid JSON
	req = httptest.NewRequest(http.MethodPost, "/api/datalocality/record", strings.NewReader("{bad"))
	w = httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 (returns json error), got %d", w.Code)
	}
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["error"] == "" {
		t.Fatal("expected error for bad JSON")
	}
}

func TestHandleDataLocalityLocate(t *testing.T) {
	dlp := datalocality.NewPlanner()
	dlp.RecordLocation("ds1", "cell-a", 5)
	dlp.RecordLocation("ds1", "cell-b", 3)

	h := handleDataLocalityLocate(dlp)

	// Valid POST
	req := httptest.NewRequest(http.MethodPost, "/api/datalocality/locate?dataset=ds1", nil)
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["dataset"] != "ds1" {
		t.Fatalf("expected dataset=ds1, got %v", resp["dataset"])
	}
	if resp["count"] != float64(2) {
		t.Fatalf("expected count=2, got %v", resp["count"])
	}

	// GET method not allowed
	req = httptest.NewRequest(http.MethodGet, "/api/datalocality/locate", nil)
	w = httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET, got %d", w.Code)
	}

	// Missing dataset param
	req = httptest.NewRequest(http.MethodPost, "/api/datalocality/locate", nil)
	w = httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 (json error), got %d", w.Code)
	}
	var errResp map[string]string
	json.Unmarshal(w.Body.Bytes(), &errResp)
	if errResp["error"] == "" {
		t.Fatal("expected error for missing dataset param")
	}
}

func TestHandleDataLocalityStats(t *testing.T) {
	dlp := datalocality.NewPlanner()
	dlp.RecordLocation("ds1", "cell-a", 5)

	h := handleDataLocalityStats(dlp)
	req := httptest.NewRequest(http.MethodGet, "/api/datalocality/stats", nil)
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json decode: %v", err)
	}
	// Stats should return a non-nil object
	if resp == nil {
		t.Fatal("expected non-nil response")
	}
}

func TestHandleBlueprints_Execute(t *testing.T) {
	bpReg := blueprint.NewRegistry()
	ie := intent.NewEngine()

	// Register a test blueprint
	created, err := bpReg.CreateFromStruct("tester", &blueprint.Blueprint{
		Name:  "test-blueprint",
		Entry: "echo hello",
	})
	if err != nil {
		t.Fatal(err)
	}

	h := handleBlueprints(bpReg, ie)
	req := httptest.NewRequest(http.MethodGet, "/api/blueprints/"+created.ID+"/execute", nil)
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json decode: %v", err)
	}
	if resp["status"] != "submitted" {
		t.Fatalf("expected status=submitted, got %v", resp["status"])
	}
	if resp["blueprint"] != created.ID {
		t.Fatalf("expected blueprint=%s, got %v", created.ID, resp["blueprint"])
	}
	intentID, ok := resp["intent_id"].(string)
	if !ok || intentID == "" {
		t.Fatal("expected non-empty intent_id")
	}

	// Executions should be incremented
	bp := bpReg.Get(created.ID)
	if bp == nil {
		t.Fatal("expected blueprint to exist")
	}
	if bp.Executions != 1 {
		t.Fatalf("expected 1 execution, got %d", bp.Executions)
	}
}

func TestHandleBlueprints_Get(t *testing.T) {
	bpReg := blueprint.NewRegistry()
	ie := intent.NewEngine()

	created, err := bpReg.CreateFromStruct("tester", &blueprint.Blueprint{
		Name:  "my-bp",
		Entry: "run app",
	})
	if err != nil {
		t.Fatal(err)
	}

	h := handleBlueprints(bpReg, ie)
	req := httptest.NewRequest(http.MethodGet, "/api/blueprints/"+created.ID, nil)
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["name"] != "my-bp" {
		t.Fatalf("expected name=my-bp, got %v", resp["name"])
	}
}

func TestHandleBlueprints_NotFound(t *testing.T) {
	bpReg := blueprint.NewRegistry()
	ie := intent.NewEngine()

	h := handleBlueprints(bpReg, ie)
	req := httptest.NewRequest(http.MethodGet, "/api/blueprints/nonexistent", nil)
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleBlueprints_Delete(t *testing.T) {
	bpReg := blueprint.NewRegistry()
	ie := intent.NewEngine()

	created, err := bpReg.CreateFromStruct("tester", &blueprint.Blueprint{
		Name:  "delete-me",
		Entry: "echo bye",
	})
	if err != nil {
		t.Fatal(err)
	}

	h := handleBlueprints(bpReg, ie)
	req := httptest.NewRequest(http.MethodDelete, "/api/blueprints/"+created.ID, nil)
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// Should be gone
	if bpReg.Get("del-bp") != nil {
		t.Fatal("expected blueprint to be deleted")
	}
}

func TestHandleStage_Post(t *testing.T) {
	fs := workload.NewFileStagerWithRegistry(t.TempDir(), nil)
	h := handleStage(fs)

	body := `{"source":"http://example.com/file","target":"/local/path","cell_id":"cell-1"}`
	req := httptest.NewRequest(http.MethodPost, "/api/stage", strings.NewReader(body))
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json decode: %v", err)
	}
	if resp["source"] != "http://example.com/file" {
		t.Fatalf("expected source, got %v", resp["source"])
	}
}

func TestHandleStage_Get(t *testing.T) {
	fs := workload.NewFileStagerWithRegistry(t.TempDir(), nil)
	h := handleStage(fs)

	// First create a transfer via POST
	body := `{"source":"http://example.com/f2","target":"/local/f2","cell_id":"cell-2"}`
	req := httptest.NewRequest(http.MethodPost, "/api/stage", strings.NewReader(body))
	w := httptest.NewRecorder()
	h(w, req)
	var created map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &created)
	id := created["id"].(string)

	// Now GET it
	req = httptest.NewRequest(http.MethodGet, "/api/stage?id="+id, nil)
	w = httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var got map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &got)
	if got["id"] != id {
		t.Fatalf("expected id=%s, got %v", id, got["id"])
	}

	// GET all transfers
	req = httptest.NewRequest(http.MethodGet, "/api/stage", nil)
	w = httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var list []interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("expected array, got %s", w.Body.String())
	}
	if len(list) == 0 {
		t.Fatal("expected at least 1 transfer")
	}
}

func TestHandleStage_NotFound(t *testing.T) {
	fs := workload.NewFileStagerWithRegistry(t.TempDir(), nil)
	h := handleStage(fs)

	req := httptest.NewRequest(http.MethodGet, "/api/stage?id=doesnotexist", nil)
	w := httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleStage_InvalidJSON(t *testing.T) {
	fs := workload.NewFileStagerWithRegistry(t.TempDir(), nil)
	h := handleStage(fs)

	req := httptest.NewRequest(http.MethodPost, "/api/stage", strings.NewReader("{bad"))
	w := httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}
