package main

import (
	"encoding/binary"
	"fmt"
	"log/slog"
	"net"
	"os"
	"time"
)

const (
	PROBE_MAGIC = 0x4641425249444745 // "FABRIDGE"
	PORT        = 37893
)

type ProbePacket struct {
	Magic    uint64
	Seq      uint64
	SentNano int64
	Payload  [1024]byte
}

func main() {
	addr := &net.UDPAddr{Port: PORT}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		slog.Error("listen failed", "error", err)
		os.Exit(1)
	}
	defer conn.Close()
	slog.Info("Bandwidth Test Server listening", "port", PORT)
	slog.Info("Connect via", "cmd", fmt.Sprintf("fabric bandwidth connect %s:%d", getOutboundIP(), PORT))

	buf := make([]byte, 2048)
	totalPackets := 0
	totalBytes := int64(0)
	startTime := time.Now()

	for {
		conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		n, remote, err := conn.ReadFromUDP(buf)
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				break
			}
			continue
		}
		if n < 16 {
			continue
		}
		magic := binary.LittleEndian.Uint64(buf[:8])
		if magic != PROBE_MAGIC {
			sendResponse(conn, remote, "BAD_MAGIC")
			continue
		}
		seq := binary.LittleEndian.Uint64(buf[8:16])
		_ = seq
		totalPackets++
		totalBytes += int64(n)
		elapsed := time.Since(startTime)
		rate := float64(totalBytes) / elapsed.Seconds()

		// Echo back with server timestamp
		response := make([]byte, 32)
		binary.LittleEndian.PutUint64(response[:8], PROBE_MAGIC)
		binary.LittleEndian.PutUint64(response[8:16], seq)
		binary.LittleEndian.PutUint64(response[16:24], uint64(time.Now().UnixNano()))
		binary.LittleEndian.PutUint64(response[24:32], uint64(totalPackets))
		conn.WriteToUDP(response, remote)

		if totalPackets <= 5 || totalPackets%100 == 0 {
			slog.Info("Packet received", "seq", totalPackets, "from", remote.String(), "bytes", n, "rate_mbps", rate/1e6)
		}
	}
	slog.Info("Session done", "packets", totalPackets, "data_mb", float64(totalBytes)/1e6, "rate_mbps", float64(totalBytes)/1e6/time.Since(startTime).Seconds(), "elapsed", time.Since(startTime))
}

func sendResponse(conn *net.UDPConn, addr *net.UDPAddr, msg string) {
	conn.WriteToUDP([]byte(msg), addr)
}

func getOutboundIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return "localhost"
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}
