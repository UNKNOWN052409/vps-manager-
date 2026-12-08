package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestHeartbeatSampleEnvelopeRoundTripProperty(t *testing.T) {
	for _, tc := range []struct {
		name   string
		sample *HeartbeatSample
	}{
		{"legacy", nil},
		{"partial valid zero", &HeartbeatSample{AtUnixMS: 1700000000123, Source: HeartbeatSourceHostOS, Valid: map[string]bool{"cpu": true, "ram": false}, Errors: map[string]string{"ram": "probe_failed"}}},
		{"measured interval", &HeartbeatSample{AtUnixMS: 1700000000123, NetworkWindowMS: 2500, Source: HeartbeatSourceHostOS, Valid: map[string]bool{"cpu": true, "ram": true, "disk": true, "network": true, "load": true, "uptime": true}}},
		{"counter reset", &HeartbeatSample{AtUnixMS: 1700000000123, Source: HeartbeatSourceHostOS, Valid: map[string]bool{"network": false}, Errors: map[string]string{"network": "counter_reset"}}},
		// Decode/clone must preserve the sender timestamp, even if a consumer will
		// subsequently decide it is stale or skewed. Receipt time is not a sample.
		{"future clock", &HeartbeatSample{AtUnixMS: 4102444800000, Source: HeartbeatSourceHostOS, Valid: map[string]bool{"uptime": true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := Heartbeat{NodeID: "sample-node", NetSent: 1234, NetRecv: 5678, Sample: tc.sample}
			env := MarshalHeartbeat(want)
			if tc.sample == nil && bytes.Contains(env.Data, []byte(`"sample"`)) {
				t.Fatal("legacy heartbeat acquired a sample")
			}
			for _, binary := range []bool{false, true} {
				var gotEnv Envelope
				if binary {
					var err error
					gotEnv, err = UnmarshalEnvBinary(MarshalEnvBinary(env))
					if err != nil {
						t.Fatal(err)
					}
				} else if err := json.Unmarshal(MarshalEnv(env), &gotEnv); err != nil {
					t.Fatal(err)
				}
				var got Heartbeat
				if err := json.Unmarshal(gotEnv.Data, &got); err != nil {
					t.Fatal(err)
				}
				if gotEnv.Type != TypeHeartbeat || !reflect.DeepEqual(got, want) {
					t.Fatalf("binary=%v: heartbeat changed: got %+v want %+v", binary, got, want)
				}
				// An older peer can still read all original fields from either frame.
				var old struct {
					NodeID  string `json:"node_id"`
					NetSent uint64 `json:"net_sent"`
					NetRecv uint64 `json:"net_recv"`
				}
				if err := json.Unmarshal(gotEnv.Data, &old); err != nil {
					t.Fatal(err)
				}
				if old.NodeID != want.NodeID || old.NetSent != want.NetSent || old.NetRecv != want.NetRecv {
					t.Fatal("additive metadata changed legacy fields")
				}
			}
		})
	}
}

func TestHeartbeatSampleValidityPresenceProperty(t *testing.T) {
	keys := []string{"cpu", "ram", "disk", "network", "load", "uptime"}
	// Every combination of unknown/invalid/valid, including valid zeros.
	for code := 0; code < 729; code++ {
		sample := &HeartbeatSample{AtUnixMS: 1700000000123, NetworkWindowMS: 1250, Source: HeartbeatSourceHostOS, Valid: make(map[string]bool)}
		n := code
		for _, key := range keys {
			switch n % 3 {
			case 1:
				sample.Valid[key] = false
			case 2:
				sample.Valid[key] = true
			}
			n /= 3
		}
		var got Heartbeat
		if err := json.Unmarshal(MarshalHeartbeat(Heartbeat{Sample: sample}).Data, &got); err != nil {
			t.Fatal(err)
		}
		if got.Sample == nil {
			t.Fatal("present sample was lost")
		}
		for _, key := range keys {
			wantValid, wantKnown := sample.Valid[key]
			valid, known := got.Sample.Valid[key]
			if valid != wantValid || known != wantKnown {
				t.Fatalf("code=%d key=%s: got %v/%v want %v/%v", code, key, valid, known, wantValid, wantKnown)
			}
		}
		if got.CPU != 0 || got.RAM != 0 || got.Disk != 0 || got.NetSent != 0 || got.NetRecv != 0 || got.Load1 != 0 || got.Uptime != 0 {
			t.Fatal("zero measurements were replaced")
		}
	}
}

func TestHeartbeatSampleCloneBoundsAndOwnership(t *testing.T) {
	if CloneHeartbeatSample(nil) != nil {
		t.Fatal("nil legacy sample became known")
	}
	fixtureText := strings.Repeat("private fixture diagnostic ", 64)
	sample := &HeartbeatSample{AtUnixMS: 1700000000123, Source: HeartbeatSourceHostOS,
		Valid:  map[string]bool{"cpu": true, "ram": false, "network": true, "uptime": true},
		Errors: map[string]string{"cpu": fixtureText, "ram": "empty_result", "load": fixtureText}}
	for i := 0; i < 256; i++ {
		key := fmt.Sprintf("unknown-%d", i)
		sample.Valid[key] = true
		sample.Errors[key] = fixtureText
	}
	before, err := json.Marshal(sample)
	if err != nil {
		t.Fatal(err)
	}
	clone := CloneHeartbeatSample(sample)
	after, err := json.Marshal(sample)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("cloning mutated the input")
	}
	if len(clone.Valid) != 4 || len(clone.Errors) != 3 || clone.Valid["cpu"] || clone.Valid["network"] || !clone.Valid["uptime"] {
		t.Fatalf("unsafe metadata survived: %+v", clone)
	}
	if clone.Errors["cpu"] != "probe_failed" || clone.Errors["ram"] != "empty_result" || clone.Errors["network"] != "invalid_window" {
		t.Fatal("failure categories were not bounded")
	}
	if _, known := clone.Valid["load"]; known {
		t.Fatal("error text manufactured validity for an unknown key")
	}
	encoded, err := json.Marshal(clone)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) > 1024 || bytes.Contains(encoded, []byte("private fixture")) {
		t.Fatal("unbounded/raw metadata was forwarded")
	}
	clone.Valid["uptime"] = false
	clone.Errors["ram"] = "unsupported"
	if !sample.Valid["uptime"] || sample.Errors["ram"] != "empty_result" {
		t.Fatal("clone aliases input maps")
	}
	sample.Valid["ram"] = true
	sample.Errors["network"] = "counter_reset"
	if clone.Valid["ram"] || clone.Errors["network"] != "invalid_window" {
		t.Fatal("input aliases clone maps")
	}
}

func TestHeartbeatSampleInvalidClaimsFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		at, window   int64
		category     string
	}{
		{"unknown source", "unknown", 1700000000123, 1000, "unsupported"},
		{"unbounded source", strings.Repeat("untrusted", 1024), 1700000000123, 1000, "unsupported"},
		{"missing timestamp", HeartbeatSourceHostOS, 0, 1000, "probe_failed"},
		{"negative timestamp", HeartbeatSourceHostOS, -1, 1000, "probe_failed"},
		{"missing interval", HeartbeatSourceHostOS, 1700000000123, 0, "invalid_window"},
		{"negative interval", HeartbeatSourceHostOS, 1700000000123, -1, "invalid_window"},
		{"duration overflow", HeartbeatSourceHostOS, 1700000000123, MaxHeartbeatNetworkWindowMS + 1, "invalid_window"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := CloneHeartbeatSample(&HeartbeatSample{AtUnixMS: tc.at, NetworkWindowMS: tc.window, Source: tc.source, Valid: map[string]bool{"network": true}})
			valid, known := got.Valid["network"]
			if !known || valid || got.NetworkWindowMS != 0 || got.Errors["network"] != tc.category {
				t.Fatalf("invalid claim became usable: %+v", got)
			}
			if _, known := got.Valid["cpu"]; known {
				t.Fatal("unknown CPU became known")
			}
			if tc.at > 0 && got.AtUnixMS != tc.at {
				t.Fatal("original timestamp replaced")
			}
			if tc.at <= 0 && got.AtUnixMS != 0 {
				t.Fatal("missing time fabricated")
			}
		})
	}
}
