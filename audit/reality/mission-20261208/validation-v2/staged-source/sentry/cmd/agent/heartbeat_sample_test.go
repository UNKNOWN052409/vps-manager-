package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/platform"
	"github.com/omega-vps/sentry/internal/resource"
)

func TestAgentHeartbeatSampleEnvelope(t *testing.T) {
	type received struct {
		heartbeat protocol.Heartbeat
		err       error
	}
	messages := make(chan received, 1)
	joined := make(chan struct{})
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(joined)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			messages <- received{err: err}
			return
		}
		defer conn.Close()
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			messages <- received{err: err}
			return
		}
		_, data, err := conn.ReadMessage()
		if err != nil {
			messages <- received{err: err}
			return
		}
		var env protocol.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			messages <- received{err: err}
			return
		}
		if env.Type != protocol.TypeHeartbeat {
			messages <- received{err: fmt.Errorf("envelope type %q", env.Type)}
			return
		}
		var hb protocol.Heartbeat
		err = json.Unmarshal(env.Data, &hb)
		messages <- received{heartbeat: hb, err: err}
	}))
	var client *websocket.Conn
	t.Cleanup(func() {
		if client != nil {
			_ = client.Close()
		}
		server.CloseClientConnections()
		select {
		case <-joined:
		case <-time.After(6 * time.Second):
			t.Error("heartbeat receiver did not join")
		}
		server.Close()
	})
	var err error
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	client, _, err = dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	a := &agent{id: "sample-wire-node", conn: client, statsCol: platform.NewCollector(), capacityInventory: &heartbeatCapacityInventory{inv: heartbeatCapacityFixture()}}
	a.sendHeartbeat()
	var got received
	select {
	case got = <-messages:
	case <-time.After(6 * time.Second):
		t.Fatal("heartbeat envelope not received")
	}
	if got.err != nil {
		t.Fatal(got.err)
	}
	hb := got.heartbeat
	if hb.NodeID != "sample-wire-node" || hb.Sample == nil || hb.Sample.Source != protocol.HeartbeatSourceHostOS || hb.Sample.AtUnixMS <= 0 {
		t.Fatalf("reachable agent producer omitted measured sample metadata: %+v", hb)
	}
	if hb.Offering == nil || hb.Offering.Capacity == nil || hb.Offering.Capacity.AtUnixMS != 1700000000123 || hb.Offering.CPUCores != 4 || hb.Offering.RAMGB != 8 {
		t.Fatal("actual heartbeat omitted inventory capacity or replaced its original observation time")
	}
	if len(hb.Sample.Valid) != 6 {
		t.Fatalf("validity keys = %v", hb.Sample.Valid)
	}
	for _, key := range []string{"cpu", "ram", "disk", "network", "load", "uptime"} {
		valid, known := hb.Sample.Valid[key]
		if !known {
			t.Fatalf("attempted %s probe is unknown", key)
		}
		if valid && hb.Sample.Errors[key] != "" {
			t.Fatalf("valid %s still carries a failure", key)
		}
	}
	if hb.Sample.Valid["network"] && hb.Sample.NetworkWindowMS <= 0 {
		t.Fatal("usable network bytes lack their measured duration")
	}
	if !hb.Sample.Valid["network"] && (hb.NetSent != 0 || hb.NetRecv != 0) {
		t.Fatal("invalid network probe emitted bytes")
	}
}

type heartbeatCapacityInventory struct {
	inv   *resource.Inventory
	err   error
	calls int
}

func (i *heartbeatCapacityInventory) Discover(context.Context) (*resource.Inventory, error) {
	i.calls++
	return i.inv, i.err
}

func heartbeatCapacityFixture() *resource.Inventory {
	bound := func(value int64) resource.CapacitySample {
		return resource.CapacitySample{State: resource.CapacityMeasured, Value: &value, Sources: []string{"fixture/observed"}}
	}
	return &resource.Inventory{AtUnixMS: 1700000000123, CPUCount: 4, MemTotalBytes: 8 << 30,
		Effective: resource.EffectiveResources{CPUMillicores: bound(4000), MemoryTotalBytes: bound(8 << 30), MemoryAvailableBytes: bound(3 << 30)}}
}

func TestHeartbeatOfferingCapacityProperty(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		hidden, zero, failure bool
		capCPU                int
		capRAM                float64
		wantCPU               int
		wantRAM               float64
		wantMilli, wantBytes  int64
	}{
		{"measured", false, false, false, 0, 0, 4, 8, 4000, 8 << 30},
		{"hidden fractional", true, false, false, 0, 0, 0, 0, 1500, 8 << 30},
		{"measured zero", false, true, false, 0, 0, 0, 0, 0, 0},
		{"discovery failed", false, false, true, 64, 256, 0, 0, 0, 0},
		{"downward config", false, false, false, 1, 2, 1, 2, 1000, 2 << 30},
		{"config cannot inflate unknown", true, false, false, 64, 256, 0, 0, 1500, 8 << 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := heartbeatCapacityFixture()
			if tc.hidden {
				inv.CPUCount, inv.MemTotalBytes = 0, 0
				*inv.Effective.CPUMillicores.Value = 1500
				for _, b := range []*resource.CapacitySample{&inv.Effective.CPUMillicores, &inv.Effective.MemoryTotalBytes, &inv.Effective.MemoryAvailableBytes} {
					b.State = resource.CapacityUnknown
					b.Uncertainty = []protocol.CapacityUncertainty{protocol.CapacityHiddenAncestors}
				}
			}
			if tc.zero {
				inv.CPUCount, inv.MemTotalBytes = 0, 0
				*inv.Effective.CPUMillicores.Value, *inv.Effective.MemoryTotalBytes.Value, *inv.Effective.MemoryAvailableBytes.Value = 0, 0, 0
			}
			inventory := &heartbeatCapacityInventory{inv: inv}
			if tc.failure {
				inventory.err = errors.New("fixture discovery failed")
			}
			config := &protocol.Offering{Type: protocol.OfferingFull, CPUCores: tc.capCPU, RAMGB: tc.capRAM, Capacity: &protocol.CapacityEnvelope{AtUnixMS: 42}}
			configBefore, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			a := &agent{offering: config, capacityInventory: inventory}
			// Host-wide telemetry must not become an admission capacity fallback.
			stats := &platform.Stats{RAMTotalMB: 999999, DiskTotalMB: 1024}
			got := a.heartbeatOffering(stats)
			if got == config || got.CPUCores != tc.wantCPU || got.RAMGB != tc.wantRAM {
				t.Fatalf("unsafe/aliased offering: %+v", got)
			}
			if tc.failure {
				if got.Capacity != nil {
					t.Fatal("failed discovery reused stale capacity")
				}
			} else {
				if got.Capacity == nil || got.Capacity.AtUnixMS != inv.AtUnixMS {
					t.Fatal("lost original capacity observation")
				}
				cpu, cpuOK := got.Capacity.BestEffortCPU()
				memory, memoryOK := got.Capacity.BestEffortMemory()
				if !cpuOK || !memoryOK || cpu != tc.wantMilli || memory != tc.wantBytes {
					t.Fatalf("visible bounds lost/inflated: cpu=%d/%v memory=%d/%v", cpu, cpuOK, memory, memoryOK)
				}
				if tc.hidden && got.Capacity.CPUMillicores.State != protocol.CapacityUnknown {
					t.Fatal("visible uncertainty was promoted to measured")
				}
				*got.Capacity.CPUMillicores.UpperBound = 999999
				got.Capacity.MemoryTotalBytes.Sources[0] = "mutated outgoing snapshot"
			}
			configAfter, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			if string(configBefore) != string(configAfter) {
				t.Fatal("heartbeat mutated configured offering")
			}
			later := a.heartbeatOffering(stats)
			if inventory.calls != 2 || a.capacityInventory != inventory {
				t.Fatal("inventory was replaced or not consulted on each heartbeat")
			}
			if !tc.failure && (*later.Capacity.CPUMillicores.UpperBound != tc.wantMilli || later.Capacity.MemoryTotalBytes.Sources[0] != "fixture/observed") {
				t.Fatal("outgoing offering aliases inventory or later heartbeat")
			}
		})
	}
}

func TestHeartbeatOfferingDiscoveryFailureClearsCapacity(t *testing.T) {
	inventory := &heartbeatCapacityInventory{inv: heartbeatCapacityFixture()}
	a := &agent{capacityInventory: inventory}
	stats := &platform.Stats{RAMTotalMB: 999999}
	first := a.heartbeatOffering(stats)
	inventory.err = errors.New("fixture next discovery failed")
	second := a.heartbeatOffering(stats)
	if first.CPUCores != 4 || first.RAMGB != 8 || first.Capacity == nil {
		t.Fatal("initial measured capacity missing")
	}
	if second.CPUCores != 0 || second.RAMGB != 0 || second.Capacity != nil {
		t.Fatal("failed next discovery advertises stale or host capacity")
	}
	if first.Capacity.AtUnixMS != 1700000000123 {
		t.Fatal("later failure mutated earlier snapshot")
	}
}
