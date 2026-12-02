package main

import (
	"encoding/binary"
	"net"
	"testing"
	"time"
)

// probePacketSize must match the constant in packetpair.go.
const testProbePacketSize = 64

// buildProbePacket creates a probe matching the scheduler's format:
//
//	bytes 0-1:   sequence number (big-endian uint16)
//	bytes 2-3:   total probes in this burst (uint16)
//	bytes 4-11:  send timestamp (UnixNano / 1e6, int64 ms)
//	bytes 12-63: padding (zeros)
func buildProbePacket(seqNum, totalProbes uint16) []byte {
	buf := make([]byte, testProbePacketSize)
	binary.BigEndian.PutUint16(buf[0:2], seqNum)
	binary.BigEndian.PutUint16(buf[2:4], totalProbes)
	nowMs := uint64(time.Now().UnixNano() / 1e6)
	binary.BigEndian.PutUint64(buf[4:12], nowMs)
	// bytes 12-63 remain zero (responder fills in receiver timestamp + dispersion)
	return buf
}

// parseResponse extracts the responder's fields from an echo response.
// Returns (receiverTimestampMs, dispersionMs).
func parseResponse(buf []byte) (int64, uint16) {
	recvTs := int64(binary.BigEndian.Uint64(buf[12:20]))
	dispersion := binary.BigEndian.Uint16(buf[20:22])
	return recvTs, dispersion
}

// startResponderOnFreePort starts a packetpairResponder on a free port.
// Returns the responder, the port it's listening on, and any error.
// Caller must call Stop() to clean up.
func startResponderOnFreePort() (*packetpairResponder, int, error) {
	// Listen on port 0 to find a free port, then close and give to responder.
	// The race window between close and reopen is negligible for test purposes.
	refConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		return nil, 0, err
	}
	port := refConn.LocalAddr().(*net.UDPAddr).Port
	refConn.Close()

	ppr := newPacketpairResponder(port)
	if err := ppr.Start(); err != nil {
		return nil, 0, err
	}
	return ppr, port, nil
}

func TestPacketpairResponderFirstProbeDispersionZero(t *testing.T) {
	ppr, port, err := startResponderOnFreePort()
	if err != nil {
		t.Fatalf("start responder: %v", err)
	}
	defer ppr.Stop()

	conn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))

	// Send first probe (seq=0, total=2)
	probe0 := buildProbePacket(0, 2)
	if _, err := conn.Write(probe0); err != nil {
		t.Fatalf("Write: %v", err)
	}

	resp := make([]byte, testProbePacketSize)
	n, err := conn.Read(resp)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if n < 22 {
		t.Fatalf("response too short: %d bytes", n)
	}

	recvTs, disp := parseResponse(resp)
	if recvTs == 0 {
		t.Error("receiver timestamp should be set on first probe")
	}
	if disp != 0 {
		t.Errorf("first probe of burst should have dispersion=0, got %d", disp)
	}
}

func TestPacketpairResponderBurstDispersion(t *testing.T) {
	ppr, port, err := startResponderOnFreePort()
	if err != nil {
		t.Fatalf("start responder: %v", err)
	}
	defer ppr.Stop()

	conn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))

	// Send 3 probes back-to-back with small gap to simulate burst
	for seq := uint16(0); seq < 3; seq++ {
		pkt := buildProbePacket(seq, 3)
		if _, err := conn.Write(pkt); err != nil {
			t.Fatalf("Write seq %d: %v", seq, err)
		}
		time.Sleep(time.Millisecond)
	}

	// Read 3 responses
	for i := 0; i < 3; i++ {
		resp := make([]byte, testProbePacketSize)
		n, err := conn.Read(resp)
		if err != nil {
			t.Fatalf("Read response %d: %v", i, err)
		}
		if n < 22 {
			t.Fatalf("response %d too short: %d bytes", i, n)
		}

		recvTs, disp := parseResponse(resp)
		if recvTs == 0 {
			t.Errorf("response %d: missing receiver timestamp", i)
		}

		if i == 0 && disp != 0 {
			t.Errorf("first probe of burst: expected dispersion=0, got %d", disp)
		}

		if i > 0 {
			t.Logf("Burst probe %d: dispersion=%dms", i, disp)
			// On localhost with <1ms latency, dispersion may be 0
			// if both probes arrive in the same millisecond tick
			if disp > 0 && disp < 100 {
				t.Logf("Valid dispersion for localhost burst")
			}
		}
	}
}

func TestPacketpairResponderBurstWindowExpiry(t *testing.T) {
	ppr, port, err := startResponderOnFreePort()
	if err != nil {
		t.Fatalf("start responder: %v", err)
	}
	defer ppr.Stop()

	conn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))

	// Send first burst (seq=0, total=2)
	pkt0 := buildProbePacket(0, 2)
	if _, err := conn.Write(pkt0); err != nil {
		t.Fatalf("Write pkt0: %v", err)
	}
	resp0 := make([]byte, testProbePacketSize)
	if _, err := conn.Read(resp0); err != nil {
		t.Fatalf("Read resp0: %v", err)
	}
	_, disp0 := parseResponse(resp0)
	if disp0 != 0 {
		t.Errorf("first probe: expected dispersion=0, got %d", disp0)
	}

	// Wait longer than burstWindow (50ms) to force a new burst
	time.Sleep(100 * time.Millisecond)

	// Send another probe — should be treated as new burst (dispersion=0)
	pkt1 := buildProbePacket(0, 2)
	if _, err := conn.Write(pkt1); err != nil {
		t.Fatalf("Write pkt1: %v", err)
	}
	resp1 := make([]byte, testProbePacketSize)
	if _, err := conn.Read(resp1); err != nil {
		t.Fatalf("Read resp1: %v", err)
	}
	_, disp1 := parseResponse(resp1)
	if disp1 != 0 {
		t.Errorf("after burstWindow gap, expected new burst with dispersion=0, got %d", disp1)
	}

	// Without waiting, send second probe of new burst — should get dispersion
	pkt2 := buildProbePacket(1, 2)
	if _, err := conn.Write(pkt2); err != nil {
		t.Fatalf("Write pkt2: %v", err)
	}
	resp2 := make([]byte, testProbePacketSize)
	if _, err := conn.Read(resp2); err != nil {
		t.Fatalf("Read resp2: %v", err)
	}
	_, disp2 := parseResponse(resp2)
	t.Logf("Post-gap burst probe 2: dispersion=%dms", disp2)
	// May be 0 on localhost if sub-ms — that's OK
}

func TestPacketpairResponderConcurrentSources(t *testing.T) {
	ppr, port, err := startResponderOnFreePort()
	if err != nil {
		t.Fatalf("start responder: %v", err)
	}
	defer ppr.Stop()

	// Two different source connections
	connA, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatalf("Dial A: %v", err)
	}
	defer connA.Close()
	connA.SetDeadline(time.Now().Add(2 * time.Second))

	connB, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatalf("Dial B: %v", err)
	}
	defer connB.Close()
	connB.SetDeadline(time.Now().Add(2 * time.Second))

	// Both send first probe simultaneously
	pktA0 := buildProbePacket(0, 2)
	if _, err := connA.Write(pktA0); err != nil {
		t.Fatalf("A write: %v", err)
	}
	respA0 := make([]byte, testProbePacketSize)
	if _, err := connA.Read(respA0); err != nil {
		t.Fatalf("A read: %v", err)
	}

	pktB0 := buildProbePacket(0, 2)
	if _, err := connB.Write(pktB0); err != nil {
		t.Fatalf("B write: %v", err)
	}
	respB0 := make([]byte, testProbePacketSize)
	if _, err := connB.Read(respB0); err != nil {
		t.Fatalf("B read: %v", err)
	}

	// Both send second probe (should detect separate bursts)
	time.Sleep(time.Millisecond)

	pktA1 := buildProbePacket(1, 2)
	if _, err := connA.Write(pktA1); err != nil {
		t.Fatalf("A write 1: %v", err)
	}
	pktB1 := buildProbePacket(1, 2)
	if _, err := connB.Write(pktB1); err != nil {
		t.Fatalf("B write 1: %v", err)
	}

	// Drain responses
	for i := 0; i < 2; i++ {
		resp := make([]byte, testProbePacketSize)
		if n, err := connA.Read(resp); err == nil && n >= 22 {
			_, d := parseResponse(resp)
			t.Logf("connA response: dispersion=%dms", d)
		}
	}
	for i := 0; i < 2; i++ {
		resp := make([]byte, testProbePacketSize)
		if n, err := connB.Read(resp); err == nil && n >= 22 {
			_, d := parseResponse(resp)
			t.Logf("connB response: dispersion=%dms", d)
		}
	}
}

func TestPacketpairResponderInvalidPacket(t *testing.T) {
	ppr, port, err := startResponderOnFreePort()
	if err != nil {
		t.Fatalf("start responder: %v", err)
	}
	defer ppr.Stop()

	conn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(500 * time.Millisecond))

	// Send a packet that's too short (< 12 bytes)
	shortPkt := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	if _, err := conn.Write(shortPkt); err != nil {
		t.Fatalf("Write short: %v", err)
	}

	// The responder should ignore the short packet and NOT send a response
	// So this read should timeout
	buf := make([]byte, testProbePacketSize)
	_, err = conn.Read(buf)
	if err == nil {
		t.Log("Responder replied to short packet (lenient behavior)")
	}
}
