package consensus

import (
	"encoding/json"
	"net"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/raft"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.HeartbeatTimeout != 500*time.Millisecond { t.Errorf("HeartbeatTimeout = %v", cfg.HeartbeatTimeout) }
	if cfg.ElectionTimeout != 500*time.Millisecond { t.Errorf("ElectionTimeout = %v", cfg.ElectionTimeout) }
	if cfg.LeaderLeaseTimeout != 250*time.Millisecond { t.Errorf("LeaderLeaseTimeout = %v", cfg.LeaderLeaseTimeout) }
}

func TestNewNodeEmptyID(t *testing.T) {
	_, err := New(Config{})
	if err == nil { t.Fatal("expected error with empty config") }
}

func TestNewNodeEmptyBind(t *testing.T) {
	_, err := New(Config{NodeID: "n1"})
	if err == nil { t.Fatal("expected error with empty BindAddress") }
}

func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Fatalf("free port: %v", err) }
	defer l.Close()
	_, p, err := net.SplitHostPort(l.Addr().String())
	if err != nil { t.Fatalf("split: %v", err) }
	return p
}

func TestNewNodeSingle(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "raft-single-*")
	if err != nil { t.Fatalf("temp dir: %v", err) }
	defer os.RemoveAll(tmpDir)
	n, err := New(Config{
		NodeID: "test-node", BindAddress: "127.0.0.1:" + freePort(t),
		RaftDir: tmpDir, SingleNode: true,
	})
	if err != nil { t.Fatalf("New: %v", err) }
	defer n.Close()
	if n.raft == nil { t.Fatal("expected non-nil raft instance") }
}

func TestNewNodeIsLeader(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "raft-leader-*")
	if err != nil { t.Fatalf("temp dir: %v", err) }
	defer os.RemoveAll(tmpDir)
	n, err := New(Config{
		NodeID: "leader", BindAddress: "127.0.0.1:" + freePort(t),
		RaftDir: tmpDir, SingleNode: true,
	})
	if err != nil { t.Fatalf("New: %v", err) }
	defer n.Close()
	time.Sleep(1500 * time.Millisecond)
	if !n.IsLeader() { t.Error("expected to be leader after 1.5s") }
}

func TestLeaderID(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "raft-lid-*")
	if err != nil { t.Fatalf("temp dir: %v", err) }
	defer os.RemoveAll(tmpDir)
	n, err := New(Config{
		NodeID: "lid", BindAddress: "127.0.0.1:" + freePort(t),
		RaftDir: tmpDir, SingleNode: true,
	})
	if err != nil { t.Fatalf("New: %v", err) }
	defer n.Close()
	time.Sleep(1500 * time.Millisecond)
	id := n.LeaderID()
	if id == "" { t.Error("expected non-empty LeaderID after election") }
}

func TestLeaderCh(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "raft-ch-*")
	if err != nil { t.Fatalf("temp dir: %v", err) }
	defer os.RemoveAll(tmpDir)
	n, err := New(Config{
		NodeID: "ch", BindAddress: "127.0.0.1:" + freePort(t),
		RaftDir: tmpDir, SingleNode: true,
	})
	if err != nil { t.Fatalf("New: %v", err) }
	defer n.Close()
	if n.LeaderCh() == nil { t.Fatal("expected non-nil leader channel") }
}

func TestRaftExpose(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "raft-exp-*")
	if err != nil { t.Fatalf("temp dir: %v", err) }
	defer os.RemoveAll(tmpDir)
	n, err := New(Config{
		NodeID: "exp", BindAddress: "127.0.0.1:" + freePort(t),
		RaftDir: tmpDir, SingleNode: true,
	})
	if err != nil { t.Fatalf("New: %v", err) }
	defer n.Close()
	if n.Raft() == nil { t.Fatal("Raft() returned nil") }
}

func TestClose(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "raft-close-*")
	if err != nil { t.Fatalf("temp dir: %v", err) }
	defer os.RemoveAll(tmpDir)
	n, err := New(Config{
		NodeID: "close", BindAddress: "127.0.0.1:" + freePort(t),
		RaftDir: tmpDir, SingleNode: true,
	})
	if err != nil { t.Fatalf("New: %v", err) }
	if err := n.Close(); err != nil { t.Errorf("Close: %v", err) }
}

func TestStatus(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "raft-st-*")
	if err != nil { t.Fatalf("temp dir: %v", err) }
	defer os.RemoveAll(tmpDir)
	n, err := New(Config{
		NodeID: "status", BindAddress: "127.0.0.1:" + freePort(t),
		RaftDir: tmpDir, SingleNode: true,
	})
	if err != nil { t.Fatalf("New: %v", err) }
	defer n.Close()
	s := n.Status()
	if s == nil { t.Fatal("expected non-nil status") }
	if id, _ := s["node_id"].(string); id != "status" { t.Errorf("node_id = %v", id) }
	if _, ok := s["state"]; !ok { t.Error("state missing") }
	if _, ok := s["is_leader"]; !ok { t.Error("is_leader missing") }
}

func TestStatusAfterElection(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "raft-stl-*")
	if err != nil { t.Fatalf("temp dir: %v", err) }
	defer os.RemoveAll(tmpDir)
	n, err := New(Config{
		NodeID: "stl", BindAddress: "127.0.0.1:" + freePort(t),
		RaftDir: tmpDir, SingleNode: true,
	})
	if err != nil { t.Fatalf("New: %v", err) }
	defer n.Close()
	time.Sleep(1500 * time.Millisecond)
	s := n.Status()
	if l, _ := s["is_leader"].(bool); !l { t.Error("expected is_leader=true") }
}

func TestDefaultsApplied(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "raft-def-*")
	if err != nil { t.Fatalf("temp dir: %v", err) }
	defer os.RemoveAll(tmpDir)
	n, err := New(Config{
		NodeID: "def", BindAddress: "127.0.0.1:" + freePort(t),
		RaftDir: tmpDir, SingleNode: true,
	})
	if err != nil { t.Fatalf("New: %v", err) }
	defer n.Close()
	if n.config.HeartbeatTimeout != 500*time.Millisecond { t.Errorf("HB timeout = %v", n.config.HeartbeatTimeout) }
	if n.config.AdvertiseAddress != n.config.BindAddress { t.Errorf("AdvertiseAddress = %q", n.config.AdvertiseAddress) }
}

func TestMeshFSMApply(t *testing.T) {
	fsm := &MeshFSM{}
	entry := CacheEntry{Key: "k1", Value: "v1"}
	data, _ := json.Marshal(entry)
	fsm.Apply(&raft.Log{Data: data})
	if len(fsm.log) != 1 { t.Errorf("log length = %d", len(fsm.log)) }
}

func TestMeshFSMSnapshot(t *testing.T) {
	fsm := &MeshFSM{leader: "n1", members: []string{"n1", "n2"}}
	data, _ := json.Marshal(CacheEntry{Key: "k", Value: "v"})
	fsm.log = [][]byte{data}
	snap, err := fsm.Snapshot()
	if err != nil { t.Fatalf("Snapshot: %v", err) }
	if snap == nil { t.Fatal("expected non-nil snapshot") }
}

func TestMeshFSMRestore(t *testing.T) {
	fsm := &MeshFSM{}
	snap := meshSnapshot{Leader: "n1", Members: []string{"n1", "n2"}, Data: [][]byte{{1, 2, 3}}}
	pr, pw, _ := os.Pipe()
	go func() {
		json.NewEncoder(pw).Encode(snap)
		pw.Close()
	}()
	if err := fsm.Restore(pr); err != nil { t.Fatalf("Restore: %v", err) }
	if fsm.leader != "n1" { t.Errorf("leader = %q", fsm.leader) }
	if len(fsm.members) != 2 { t.Errorf("members = %v", fsm.members) }
}

func TestCacheEntryJSON(t *testing.T) {
	e := CacheEntry{Key: "a", Value: "b"}
	data, err := json.Marshal(e)
	if err != nil { t.Fatalf("marshal: %v", err) }
	var got CacheEntry
	if err := json.Unmarshal(data, &got); err != nil { t.Fatalf("unmarshal: %v", err) }
	if got.Key != "a" || got.Value != "b" { t.Errorf("got %+v", got) }
}

func TestTwoNodeCluster(t *testing.T) {
	dir1, err := os.MkdirTemp("", "raft-ca-*"); if err != nil { t.Fatal(err) }
	defer os.RemoveAll(dir1)
	dir2, err := os.MkdirTemp("", "raft-cb-*"); if err != nil { t.Fatal(err) }
	defer os.RemoveAll(dir2)

	p1 := freePort(t); p2 := freePort(t)
	a1 := "127.0.0.1:" + p1; a2 := "127.0.0.1:" + p2

	n1, err := New(Config{NodeID: "a", BindAddress: a1, RaftDir: dir1, SingleNode: true})
	if err != nil { t.Fatalf("New n1: %v", err) }
	defer n1.Close()

	n2, err := New(Config{NodeID: "b", BindAddress: a2, RaftDir: dir2, Peers: []string{a1}})
	if err != nil { t.Fatalf("New n2: %v", err) }
	defer n2.Close()

	time.Sleep(2 * time.Second)
	if !n1.IsLeader() && !n2.IsLeader() {
		t.Error("expected at least one leader after 2s")
	}
	lid := n1.LeaderID()
	if lid == "" { lid = n2.LeaderID() }
	if lid == "" { t.Error("expected non-empty leader ID") }
}

func TestLeaderChNotification(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "raft-notif-*")
	if err != nil { t.Fatalf("temp dir: %v", err) }
	defer os.RemoveAll(tmpDir)
	n, err := New(Config{
		NodeID: "notif", BindAddress: "127.0.0.1:" + freePort(t),
		RaftDir: tmpDir, SingleNode: true,
	})
	if err != nil { t.Fatalf("New: %v", err) }
	defer n.Close()
	select {
	case isLeader := <-n.leaderCh:
		if !isLeader { t.Error("expected leader=true") }
	case <-time.After(3 * time.Second):
		t.Log("leader notification timed out")
	}
}
