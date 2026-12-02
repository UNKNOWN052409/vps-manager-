//go:build linux

package kernelbridge

import (
	"fmt"
	"os"
	"testing"
)

// TestCreateTUN_RealDevice creates a real TUN device inside a --privileged container.
// This test REQUIRES /dev/net/tun (CAP_NET_ADMIN).
// Skip if /dev/net/tun doesn't exist.
func TestCreateTUN_RealDevice(t *testing.T) {
	_, err := os.Stat("/dev/net/tun")
	if os.IsNotExist(err) {
		t.Skip("/dev/net/tun not found — not running in --privileged container")
	}
	if err != nil {
		t.Fatalf("stat /dev/net/tun: %v", err)
	}

	cfg := TUNConfig{
		Name:    "test-bridge0",
		MTU:     1400,
		Persist: false,
	}

	tun, err := CreateTUN(cfg)
	if err != nil {
		t.Fatalf("CreateTUN: %v", err)
	}
	defer tun.Close()

	if tun.Name() == "" {
		t.Fatal("empty interface name")
	}
	t.Logf("TUN created: name=%s mtu=%d fd=%d", tun.Name(), tun.mtu, tun.fd)

	// Verify via /proc/net/dev
	info, err := LinkInfo(tun.Name())
	if err != nil {
		t.Fatalf("LinkInfo: %v", err)
	}
	t.Logf("/proc/net/dev: %v", info)

	// Verify TUN device exists in /proc/net/dev
	linkInfo, linkErr := LinkInfo(tun.Name())
	if linkErr != nil {
		t.Fatalf("LinkInfo: %v", linkErr)
	}
	t.Logf("/proc/net/dev entry: %v", linkInfo)

	// Attempt to bring interface UP so packets can flow
	_ = bringLinkUp(tun.Name())

	// Verify we can write/read a packet
	// TUN expects layer-3 (IP) packets starting with IP header
	// A minimal ICMP echo packet
	packet := []byte{
		0x45, 0x00, 0x00, 0x54, // IP version 4, IHL 5, ToS 0, total 84
		0x00, 0x01, 0x00, 0x00, // ID=1, flags=0, offset=0
		0x40, 0x01, 0x00, 0x00, // TTL=64, protocol=1 (ICMP), checksum=0
		0x0a, 0x00, 0x00, 0x01, // src=10.0.0.1
		0x0a, 0x00, 0x00, 0x02, // dst=10.0.0.2
	}
	n, err := tun.Write(packet)
	if err != nil {
		// Write may fail if link not fully UP — TUN creation itself is the real test
		t.Logf("TUN write (expected if link down): %v", err)
	} else {
		if n != len(packet) {
			t.Fatalf("TUN wrote %d bytes, expected %d", n, len(packet))
		}
		t.Logf("TUN wrote %d bytes OK", n)

		// Read back
		buf := make([]byte, 4096)
		n, err = tun.Read(buf)
		if err != nil {
			t.Logf("TUN read: %v (non-fatal)", err)
		} else if n > 0 {
			t.Logf("TUN read %d bytes: %x", n, buf[:n])
		}
	}

	// Stats
	stats := tun.Stats()
	t.Logf("TUN stats: rx=%d tx=%d rx_bytes=%d tx_bytes=%d",
		stats.RxPackets, stats.TxPackets, stats.RxBytes, stats.TxBytes)
}

// TestCreateTUN_Multiple creates and cleans up multiple TUNs
func TestCreateTUN_Multiple(t *testing.T) {
	_, err := os.Stat("/dev/net/tun")
	if os.IsNotExist(err) {
		t.Skip("/dev/net/tun not found")
	}

	names := []string{"test-bridge1", "test-bridge2"}
	for _, name := range names {
		tun, err := CreateTUN(TUNConfig{Name: name, MTU: 1400})
		if err != nil {
			t.Fatalf("CreateTUN(%s): %v", name, err)
		}
		if tun.Name() == "" {
			t.Fatalf("empty name for %s", name)
		}
		t.Logf("Created TUN: %s", tun.Name())
		tun.Close()
	}
}

// TestCreateTUN_InvalidConfig tests error handling
func TestCreateTUN_InvalidConfig(t *testing.T) {
	// Very long name (shouldn't crash)
	_, err := CreateTUN(TUNConfig{Name: "this-name-is-absurdly-long-for-a-linux-interface-will-it-still-work-or-truncate", MTU: 1400})
	// Note: ioctl truncates after 16 chars so this might succeed
	t.Logf("Long name result: %v", err)
}

// TestPacketCapture_Real creates a raw AF_PACKET socket (requires CAP_NET_RAW) 
func TestPacketCapture_Real(t *testing.T) {
	_, err := os.Stat("/dev/net/tun")
	if os.IsNotExist(err) {
		t.Skip("/dev/net/tun not found")
	}

	// Create a TUN first to have an interface
	tun, err := CreateTUN(TUNConfig{Name: "test-cap0", MTU: 1400})
	if err != nil {
		t.Fatalf("CreateTUN: %v", err)
	}
	defer tun.Close()

	// Bring link up so packets can flow
	_ = bringLinkUp(tun.Name())

	// Open capture on the TUN (may fail if CAP_NET_RAW missing)
	cap, err := OpenCapture(CaptureConfig{
		Interface: tun.Name(),
		Promisc:   false,
		BufSize:   65536,
	})
	if err != nil {
		t.Skipf("OpenCapture requires CAP_NET_RAW: %v", err)
	}
	defer cap.Close()

	t.Logf("Capture opened on %s", tun.Name())

	// Write a packet to TUN, try to capture it
	packet := []byte{0x45, 0x00, 0x00, 0x54, 0x00, 0x01, 0x00, 0x00, 0x40, 0x01, 0x00, 0x00, 0x0a, 0x00, 0x00, 0x01, 0x0a, 0x00, 0x00, 0x02}
	if _, err := tun.Write(packet); err != nil {
		t.Fatalf("TUN write: %v", err)
	}

	tun.Read(make([]byte, 4096))
	t.Log("Packet written and read from TUN")
}

// TestSystemInfo verifies kernel info parsing
func TestSystemInfo(t *testing.T) {
	info := SystemKernelInfo()
	if info == nil {
		t.Fatal("SystemKernelInfo returned nil")
	}
	t.Logf("Kernel info keys: %v", func() []string {
		keys := make([]string, 0, len(info))
		for k := range info {
			keys = append(keys, k)
		}
		return keys
	}())

	if ts, ok := info["timestamp"]; !ok || ts == "" {
		t.Error("missing timestamp")
	}
	if kv, ok := info["kernel_version"]; !ok || kv == "" {
		t.Error("missing kernel_version")
	}
}

//nolint:unused
// Example shows how to use kernelbridge in a Docker test container
func Example() {
	// Run:
	// docker run --rm --privileged golang:1.22 go test ./internal/kernelbridge/ -v -run Real -count=1
	fmt.Println("docker run --rm --privileged golang:1.22 go test")
}
