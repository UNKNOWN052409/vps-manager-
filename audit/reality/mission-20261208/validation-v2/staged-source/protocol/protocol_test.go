package protocol

import (
	"encoding/json"
	"testing"
)

func TestEnvelopeRoundTrip(t *testing.T) {
	hb := Heartbeat{
		NodeID: "node-1",
		CPU:    42.5,
		RAM:    8192,
		Uptime: 3600,
	}
	data, _ := json.Marshal(hb)
	env := Envelope{Type: "heartbeat", Data: data}
	out, _ := json.Marshal(env)

	var got Envelope
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if got.Type != "heartbeat" {
		t.Errorf("type = %q", got.Type)
	}
	var hb2 Heartbeat
	if err := json.Unmarshal(got.Data, &hb2); err != nil {
		t.Fatalf("unmarshal heartbeat: %v", err)
	}
	if hb2.NodeID != "node-1" || hb2.CPU != 42.5 {
		t.Error("heartbeat fields not preserved")
	}
}

func TestHeartbeatFullRoundTrip(t *testing.T) {
	hb := Heartbeat{
		NodeID: "test-node", CPU: 50.0, RAM: 4096, RAMTotal: 16384,
		Disk: 500000, DiskTotal: 1000000, NetSent: 1024, NetRecv: 2048,
		Uptime: 7200, Load1: 0.5, Load5: 0.3, Token: "abc",
		NodeGroup: "group-a", Platform: "linux", Distro: "ubuntu 24.04", Arch: "amd64",
		Services: []ServiceAdvert{{Name: "web", Port: 8080}},
		Offering: &Offering{Type: OfferingFull, CPUCores: 8, RAMGB: 16, DiskGB: 500, BWGB: 1000},
	}
	data, _ := json.Marshal(hb)
	var got Heartbeat
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.CPU != 50.0 {
		t.Errorf("CPU = %f", got.CPU)
	}
	if got.Offering == nil || got.Offering.Type != OfferingFull {
		t.Error("Offering not preserved")
	}
	if len(got.Services) != 1 {
		t.Errorf("Services count = %d", len(got.Services))
	}
}

func TestShutdownMessage(t *testing.T) {
	sd := Shutdown{NodeID: "node-1", Token: "abc"}
	data, _ := json.Marshal(sd)
	var got Shutdown
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.NodeID != "node-1" {
		t.Errorf("NodeID = %q", got.NodeID)
	}
}

func TestCommandRoundTrip(t *testing.T) {
	cmd := Command{CmdID: "cmd-1", Action: "exec", Params: map[string]string{"cmd": "uptime"}}
	data, _ := json.Marshal(cmd)
	var got Command
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.CmdID != "cmd-1" || got.Action != "exec" {
		t.Error("Command fields not preserved")
	}
	if got.Params["cmd"] != "uptime" {
		t.Error("Params not preserved")
	}
}

func TestCommandResultRoundTrip(t *testing.T) {
	cr := CommandResult{CmdID: "cmd-1", Success: true, Output: "total 42"}
	data, _ := json.Marshal(cr)
	var got CommandResult
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !got.Success || got.CmdID != "cmd-1" || got.Output != "total 42" {
		t.Error("CommandResult fields not preserved")
	}
}

func TestVPSLifespanRoundTrip(t *testing.T) {
	ls := VPSLifespan{
		MaxDuration:  3600,
		Elapsed:      120,
		PlatformHint: "lightning_ai",
	}
	data, _ := json.Marshal(ls)
	var got VPSLifespan
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.PlatformHint != "lightning_ai" {
		t.Errorf("PlatformHint = %q", got.PlatformHint)
	}
}

func TestStateEventRoundTrip(t *testing.T) {
	evt := StateEvent{
		Type:    StateCPUHigh,
		NodeID:  "node-1",
		Message: "CPU > 90%",
	}
	data, _ := json.Marshal(evt)
	var got StateEvent
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Type != StateCPUHigh || got.NodeID != "node-1" {
		t.Error("StateEvent fields not preserved")
	}
}

func TestStreamFrameRoundTrip(t *testing.T) {
	f := StreamFrame{StreamID: "s1", Op: "open", Network: "tcp", Address: "10.0.0.1:8080"}
	data, _ := json.Marshal(f)
	var got StreamFrame
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.StreamID != "s1" || got.Op != "open" {
		t.Error("StreamFrame fields not preserved")
	}
}

func TestDataChannelOfferRoundTrip(t *testing.T) {
	offer := DataChannelOffer{
		ChannelID: "ch-1", PeerIP: "10.0.0.2", PeerPort: 9000,
		Token: "tok", Direction: "send", Size: 4096,
	}
	data, _ := json.Marshal(offer)
	var got DataChannelOffer
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.ChannelID != "ch-1" || got.Direction != "send" {
		t.Error("DataChannelOffer fields not preserved")
	}
}

func TestWorkloadSpecRoundTrip(t *testing.T) {
	ws := WorkloadSpec{
		ID: "wl-1", NodeID: "node-1", Type: WorkloadLightningAI,
		Account: "user-1", GPUIndex: 0, Status: WorkloadRunning,
		Creds: map[string]string{"api_key": "abc"},
	}
	data, _ := json.Marshal(ws)
	var got WorkloadSpec
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.ID != "wl-1" || got.Type != WorkloadLightningAI || got.Status != WorkloadRunning {
		t.Error("WorkloadSpec fields not preserved")
	}
}

func TestTLSConfigSecure(t *testing.T) {
	cfg := TLSConfig("example.com")
	if cfg == nil {
		t.Fatal("TLSConfig returned nil")
	}
	if cfg.InsecureSkipVerify {
		t.Error("default InsecureSkipVerify should be false")
	}
	if cfg.ServerName != "example.com" {
		t.Errorf("ServerName = %q", cfg.ServerName)
	}
}

func TestTLSInsecureDefault(t *testing.T) {
	t.Setenv("FABRIC_TLS_INSECURE", "")
	t.Setenv("OMEGAVPS_TLS_INSECURE", "")
	if TLSInsecure() {
		t.Error("TLSInsecure should be false by default")
	}
}

func TestOfferingTypeConstants(t *testing.T) {
	tests := []struct {
		ot  OfferingType
		str string
	}{
		{OfferingFull, "full"}, {OfferingCPU, "cpu"}, {OfferingGPU, "gpu"},
		{OfferingBandwidth, "bandwidth"}, {OfferingStorage, "storage"},
	}
	for _, tt := range tests {
		if string(tt.ot) != tt.str {
			t.Errorf("OfferingType(%s) = %q, want %q", tt.str, string(tt.ot), tt.str)
		}
	}
}

func TestWorkloadTypeConstants(t *testing.T) {
	if string(WorkloadLightningAI) != "lightning_ai" {
		t.Error("WorkloadLightningAI wrong")
	}
	if string(WorkloadColab) != "colab" {
		t.Error("WorkloadColab wrong")
	}
	if string(WorkloadCustom) != "custom" {
		t.Error("WorkloadCustom wrong")
	}
}

func TestWorkloadStatusConstants(t *testing.T) {
	if string(WorkloadRunning) != "running" {
		t.Error("WorkloadRunning wrong")
	}
	if string(WorkloadError) != "error" {
		t.Error("WorkloadError wrong")
	}
}

func TestStateEventTypeConstants(t *testing.T) {
	if string(StateCPUHigh) != "cpu_high" {
		t.Error("StateCPUHigh wrong")
	}
	if string(StateOOM) != "oom" {
		t.Error("StateOOM wrong")
	}
}

func TestLifecycleConfigDefaults(t *testing.T) {
	lc := DefaultLifecycleConfig()
	if lc.Policy != LifecycleAutoRestart {
		t.Errorf("default policy = %q", lc.Policy)
	}
	if lc.Strategy != RestartSequential {
		t.Errorf("default strategy = %q", lc.Strategy)
	}
}
