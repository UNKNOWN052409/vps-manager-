package bootstrap

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/platform"
	"github.com/omega-vps/sentry/internal/transport"
)

type heartbeatPropertySampler struct {
	stats *platform.Stats
	calls int
}

func (s *heartbeatPropertySampler) Sample() *platform.Stats { s.calls++; return s.stats }

type heartbeatPropertyManager struct {
	transport.Manager
	conn transport.Connection
}

func (m heartbeatPropertyManager) Connection() transport.Connection { return m.conn }

type heartbeatPropertyConnection struct {
	transport.Connection
	payloads [][]byte
	bounded  bool
}

func (c *heartbeatPropertyConnection) Send(ctx context.Context, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, c.bounded = ctx.Deadline()
	c.payloads = append(c.payloads, append([]byte(nil), data...))
	return nil
}

func TestBootstrapHeartbeatSampleProducerProperty(t *testing.T) {
	const measuredAt = int64(1700000000123)
	for _, category := range []string{"", "probe_failed", "counter_reset"} {
		t.Run("network_"+category, func(t *testing.T) {
			meta := &protocol.HeartbeatSample{AtUnixMS: measuredAt, Source: protocol.HeartbeatSourceHostOS,
				Valid:  map[string]bool{"cpu": false, "ram": true, "disk": true, "network": category == "", "load": false, "uptime": true},
				Errors: map[string]string{"cpu": "probe_failed", "load": "unsupported"}}
			if category == "" {
				meta.NetworkWindowMS = 2750
			} else {
				meta.Errors["network"] = category
			}
			sampler := &heartbeatPropertySampler{stats: &platform.Stats{Platform: "fixture-os", Arch: "fixture-arch", Distro: "fixture-distro", RAMTotalMB: 16, DiskTotalMB: 32, Uptime: 123456, Sample: meta}}
			conn := &heartbeatPropertyConnection{}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			sendHeartbeat(ctx, heartbeatPropertyManager{conn: conn}, "fixture-node", "fixture-group", sampler)
			if sampler.calls != 1 || len(conn.payloads) != 1 || !conn.bounded {
				t.Fatal("producer did not send exactly one bounded measured snapshot")
			}
			var env protocol.Envelope
			if err := json.Unmarshal(conn.payloads[0], &env); err != nil {
				t.Fatal(err)
			}
			var hb protocol.Heartbeat
			if err := json.Unmarshal(env.Data, &hb); err != nil {
				t.Fatal(err)
			}
			if env.Type != protocol.TypeHeartbeat || hb.NodeID != "fixture-node" || hb.NodeGroup != "fixture-group" || hb.Platform != "fixture-os" || hb.RAMTotal != 16 || hb.DiskTotal != 32 || hb.Uptime != 123456 {
				t.Fatalf("producer lost actual host snapshot: %+v", hb)
			}
			if hb.Sample == nil || hb.Sample.AtUnixMS != measuredAt || hb.Sample.Source != protocol.HeartbeatSourceHostOS || len(hb.Sample.Valid) != 6 || hb.Sample.Valid["cpu"] || !hb.Sample.Valid["ram"] || !hb.Sample.Valid["uptime"] {
				t.Fatalf("producer replaced or omitted original validity/time: %+v", hb.Sample)
			}
			if hb.Sample.Valid["network"] != (category == "") || hb.Sample.Errors["network"] != category || hb.Sample.NetworkWindowMS != meta.NetworkWindowMS || hb.NetSent != 0 || hb.NetRecv != 0 {
				t.Fatal("producer confused invalid network with a measured zero interval")
			}
			meta.Valid["uptime"] = false
			meta.Errors["cpu"] = "unsupported"
			if !hb.Sample.Valid["uptime"] || hb.Sample.Errors["cpu"] != "probe_failed" {
				t.Fatal("sent snapshot aliases sampler metadata")
			}
		})
	}
	// An older/unknown sampler remains unknown; the producer cannot invent metadata.
	conn := &heartbeatPropertyConnection{}
	sendHeartbeat(context.Background(), heartbeatPropertyManager{conn: conn}, "legacy", "", &heartbeatPropertySampler{stats: &platform.Stats{}})
	var env protocol.Envelope
	if err := json.Unmarshal(conn.payloads[0], &env); err != nil {
		t.Fatal(err)
	}
	var hb protocol.Heartbeat
	if err := json.Unmarshal(env.Data, &hb); err != nil {
		t.Fatal(err)
	}
	if hb.Sample != nil {
		t.Fatal("unknown sampler became a measured zero")
	}
	// Cancellation/disconnection should avoid even starting another OS sample.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sampler := &heartbeatPropertySampler{}
	sendHeartbeat(ctx, heartbeatPropertyManager{conn: conn}, "cancelled", "", sampler)
	sendHeartbeat(context.Background(), heartbeatPropertyManager{}, "offline", "", sampler)
	if sampler.calls != 0 || len(conn.payloads) != 1 {
		t.Fatal("cancelled/offline producer still sampled or sent")
	}
}
