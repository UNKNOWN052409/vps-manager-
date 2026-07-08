package main

import (
	"net"
	"testing"
)

func TestEdgeParseSingleRange(t *testing.T) {
	cases := []struct {
		header string
		size   int64
		want   edgeByteRange
	}{
		{"bytes=0-9", 100, edgeByteRange{0, 9}},
		{"bytes=10-", 100, edgeByteRange{10, 99}},
		{"bytes=-10", 100, edgeByteRange{90, 99}},
		{"bytes=0-999", 100, edgeByteRange{0, 99}},
	}
	for _, tc := range cases {
		got, err := edgeParseSingleRange(tc.header, tc.size)
		if err != nil {
			t.Fatalf("%s returned error: %v", tc.header, err)
		}
		if got != tc.want {
			t.Fatalf("%s = %+v, want %+v", tc.header, got, tc.want)
		}
	}
}

func TestEdgeParseSingleRangeRejectsInvalid(t *testing.T) {
	for _, header := range []string{"items=0-1", "bytes=", "bytes=0-1,2-3", "bytes=20-10", "bytes=100-101", "bytes=-0"} {
		if _, err := edgeParseSingleRange(header, 100); err == nil {
			t.Fatalf("%s unexpectedly accepted", header)
		}
	}
}

func TestEdgePrivateIPPolicy(t *testing.T) {
	privateIPs := []string{"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.1.1", "::1"}
	for _, raw := range privateIPs {
		ip := net.ParseIP(raw)
		if !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()) {
			t.Fatalf("%s should be classified private/local", raw)
		}
	}
}

func TestParseBytes(t *testing.T) {
	if got := parseBytes("2mb", 1); got != 2*1024*1024 {
		t.Fatalf("2mb = %d", got)
	}
	if got := parseBytes("1.5gb", 1); got != int64(1.5*1024*1024*1024) {
		t.Fatalf("1.5gb = %d", got)
	}
	if got := parseBytes("bad", 42); got != 42 {
		t.Fatalf("bad fallback = %d", got)
	}
}
