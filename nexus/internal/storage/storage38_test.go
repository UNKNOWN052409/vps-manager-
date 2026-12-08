package storage

import (
	"encoding/json"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
	"path/filepath"
	"testing"
)

func storage38Controller(t *testing.T) (*StorageController, *fleet.Manager) {
	t.Helper()
	m, err := fleet.NewManager(filepath.Join(t.TempDir(), "fleet.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	for _, n := range []struct{ id, group string }{{"a", "red"}, {"b", "red"}, {"c", "blue"}} {
		m.UpdateHeartbeat(n.id, n.group, "linux", "", "amd64", 0, 0, 1, 100, 100, 0, 0, 0, 0, 1, "127.0.0.1")
	}
	return NewStorageController(m), m
}
func TestStorage38Registration(t *testing.T) {
	for _, tc := range []struct {
		name    string
		size    uint64
		content []byte
	}{{"missing_content", 1, nil}, {"short_content", 2, []byte("x")}, {"excess_content", 0, []byte("x")}} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := storage38Controller(t)
			if _, err := s.RegisterFile("a", "data", tc.size, tc.content); err == nil {
				t.Error("ACK accepted inconsistent size/content")
			}
			if s.GetNodeFileCount("a") != 0 {
				t.Error("failed registration mutated holder index")
			}
		})
	}
	t.Run("empty_path", func(t *testing.T) {
		s, _ := storage38Controller(t)
		if _, err := s.RegisterFile("a", "", 1, []byte("x")); err == nil {
			t.Error("ACK accepted empty path")
		}
	})
	t.Run("unknown_node", func(t *testing.T) {
		s, _ := storage38Controller(t)
		if _, err := s.RegisterFile("missing", "data", 1, []byte("x")); err == nil {
			t.Error("unknown node accepted")
		}
	})
	t.Run("quarantined_node", func(t *testing.T) {
		s, m := storage38Controller(t)
		m.QuarantineNode("a", "fixture")
		if _, err := s.RegisterFile("a", "data", 1, []byte("x")); err == nil {
			t.Error("quarantined holder accepted")
		}
	})
	t.Run("empty_file", func(t *testing.T) {
		s, _ := storage38Controller(t)
		e, err := s.RegisterFile("a", "empty", 0, nil)
		if err != nil || e == nil || e.Size != 0 {
			t.Fatalf("empty file: %v %v", e, err)
		}
	})
}
func TestStorage38CircuitIsolation(t *testing.T) {
	s, _ := storage38Controller(t)
	for _, id := range []string{"a", "b", "c"} {
		if _, err := s.RegisterFile(id, "data", 1, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		group   string
		holders int
	}{{"red", 2}, {"blue", 1}} {
		t.Run(tc.group, func(t *testing.T) {
			es := s.GetFilesInCircuit(tc.group)
			if len(es) != 1 || len(es[0].Nodes) != tc.holders {
				t.Fatalf("circuit metadata crossed boundary: %#v", es)
			}
			for _, id := range es[0].Nodes {
				if (tc.group == "red" && id == "c") || (tc.group == "blue" && id != "c") {
					t.Fatalf("foreign holder %s", id)
				}
			}
		})
	}
}
func TestStorage38ReplicaAcknowledgment(t *testing.T) {
	t.Run("schedule_is_not_receipt", func(t *testing.T) {
		s, _ := storage38Controller(t)
		s.RegisterFile("a", "data", 1, []byte("x"))
		s.reconcile()
		es := s.GetFilesInCircuit("red")
		if len(es) != 1 || len(es[0].Nodes) != 1 || s.GetNodeFileCount("b") != 0 {
			t.Fatalf("untransferred replica ACK: %#v count=%d", es, s.GetNodeFileCount("b"))
		}
	})
	t.Run("registration_result_is_snapshot", func(t *testing.T) {
		s, _ := storage38Controller(t)
		e, err := s.RegisterFile("a", "data", 1, []byte("x"))
		if err != nil {
			t.Fatal(err)
		}
		e.Nodes[0] = "forged"
		e.Size = 999
		if got := s.GetFilesInCircuit("red"); got[0].Nodes[0] != "a" || got[0].Size != 1 {
			t.Fatal("caller forged internal receipt")
		}
	})
	t.Run("dedup_result_is_snapshot", func(t *testing.T) {
		s, _ := storage38Controller(t)
		s.RegisterFile("a", "data", 1, []byte("x"))
		e, err := s.RegisterFile("b", "data", 1, []byte("x"))
		if err != nil {
			t.Fatal(err)
		}
		e.Nodes[0] = "forged"
		if got := s.GetFilesInCircuit("red"); got[0].Nodes[0] != "a" {
			t.Fatal("dedup ACK exposes mutable holder state")
		}
	})
	t.Run("quarantine_does_not_create_replica", func(t *testing.T) {
		s, m := storage38Controller(t)
		s.RegisterFile("a", "data", 1, []byte("x"))
		m.QuarantineNode("a", "fixture")
		s.reconcile()
		if s.GetNodeFileCount("a") != 0 || s.GetNodeFileCount("b") != 0 {
			t.Fatal("quarantine invented a surviving copy")
		}
	})
	t.Run("summary_unique_holders", func(t *testing.T) {
		s, _ := storage38Controller(t)
		s.RegisterFile("a", "one", 1, []byte("x"))
		s.RegisterFile("b", "two", 1, []byte("y"))
		if got := s.GetCircuitStorageSummary()["red"]; got.Nodes != 2 || got.Files != 2 || got.TotalSize != 2 {
			t.Fatalf("incorrect aggregate %#v", got)
		}
	})
}
func TestStorage38ConnectorAcknowledgment(t *testing.T) {
	t.Run("empty_driver", func(t *testing.T) {
		m := NewConnectorManager()
		st, err := m.Mount(protocol.StorageMount{ID: "x"}, "a")
		if err == nil || st != nil && st.Status == "mounted" || len(m.ListMounts()) != 0 {
			t.Fatal("empty driver acknowledged a mount")
		}
	})
	t.Run("load_propagates_failure", func(t *testing.T) {
		m := NewConnectorManager()
		b, _ := json.Marshal(MountConfig{Mounts: []protocol.StorageMount{{ID: "bad", Driver: "unsupported"}}})
		if err := m.LoadMounts(b); err == nil {
			t.Fatal("LoadMounts hid mount failure")
		}
	})
	t.Run("disabled_s3", func(t *testing.T) {
		m := NewConnectorManager()
		st, err := m.Mount(protocol.StorageMount{ID: "s3", Driver: protocol.StorageS3, Auth: map[string]string{"bucket": "test"}}, "a")
		if err == nil || st != nil && st.Status == "mounted" {
			t.Fatal("disabled driver acknowledged mount")
		}
	})
}
func TestStorage38StopIdempotent(t *testing.T) {
	s := NewStorageController(nil)
	s.Stop()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("second cancellation panicked: %v", r)
		}
	}()
	s.Stop()
}

func TestStorage38ExcludedDirectories(t *testing.T) {
 for _, name := range []string{".git/config", "repo/.git/config", "repo/.git/objects/aa", "node_modules/pkg/index.js", "repo/node_modules/pkg/index.js", `repo\node_modules\pkg\index.js`, "debug.log"} {
  t.Run(name,func(t *testing.T){s,_:=storage38Controller(t);e,err:=s.RegisterFile("a",name,1,[]byte("x"));if err!=nil {t.Fatal(err)};if e!=nil||s.GetNodeFileCount("a")!=0{t.Error("excluded path entered the sync manifest")}})
 }
 t.Run("similar_directory_control",func(t *testing.T){s,_:=storage38Controller(t);e,err:=s.RegisterFile("a","repo/.github/config",1,[]byte("x"));if err!=nil||e==nil{t.Fatalf("valid sibling excluded: %v",err)}})
}
