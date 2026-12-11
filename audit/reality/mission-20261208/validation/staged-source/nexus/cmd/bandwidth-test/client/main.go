package main

import (
	"encoding/binary"
	"fmt"
	"log/slog"
	"net"
	"os"
	"time"
)

const PROBE_MAGIC = 0x4641425249444745

func main() {
	if len(os.Args) < 2 {
		slog.Error("Usage: bandwidth-test-client <server:port> [packets=500]")
		os.Exit(1)
	}
	serverAddr := os.Args[1]
	packetCount := 500
	if len(os.Args) > 2 {
		fmt.Sscanf(os.Args[2], "%d", &packetCount)
	}

	raddr, err := net.ResolveUDPAddr("udp", serverAddr)
	if err != nil {
		slog.Error("resolve failed", "error", err)
		os.Exit(1)
	}

	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		slog.Error("dial failed", "error", err)
		os.Exit(1)
	}
	defer conn.Close()

	localAddr := conn.LocalAddr().(*net.UDPAddr)
	slog.Info("Connected", "server", serverAddr, "local", localAddr)
	slog.Info("Sending probe packets", "count", packetCount)

	sentBuf := make([]byte, 1040) // 16 header + 1024 payload
	recvBuf := make([]byte, 256)
	totalSent := 0
	totalRecv := 0
	startTime := time.Now()

	for i := 0; i < packetCount; i++ {
		binary.LittleEndian.PutUint64(sentBuf[:8], PROBE_MAGIC)
		binary.LittleEndian.PutUint64(sentBuf[8:16], uint64(i+1))
		binary.LittleEndian.PutUint64(sentBuf[16:24], uint64(time.Now().UnixNano()))
		// Fill payload
		for j := 24; j < len(sentBuf); j++ {
			sentBuf[j] = byte(i + j)
		}

		conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		n, err := conn.Write(sentBuf)
		if err != nil {
			slog.Error("Write error", "seq", i+1, "error", err)
			continue
		}
		totalSent += n

		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, err = conn.Read(recvBuf)
		if err != nil {
			continue
		}
		if n >= 32 {
			recvSeq := binary.LittleEndian.Uint64(recvBuf[8:16])
			serverNano := binary.LittleEndian.Uint64(recvBuf[16:24])
			serverCount := binary.LittleEndian.Uint64(recvBuf[24:32])
			_ = serverNano
			_ = serverCount
			if recvSeq == uint64(i+1) {
				totalRecv++
			}
		}
	}

	elapsed := time.Since(startTime)
	throughput := float64(totalSent) / elapsed.Seconds()

	fmt.Println("=== BANDWIDTH TEST RESULTS ===")
	fmt.Printf("Server:        %s\n", serverAddr)
	fmt.Printf("Packets sent:  %d\n", totalSent/len(sentBuf))
	fmt.Printf("Packets recv:  %d\n", totalRecv)
	fmt.Printf("Data sent:     %.2f KB\n", float64(totalSent)/1024)
	fmt.Printf("Duration:      %v\n", elapsed)
	fmt.Printf("Throughput:    %.2f KB/s (%.2f Mbps)\n", throughput/1024, throughput*8/1e6)
	fmt.Printf("Packet loss:   %.1f%%\n", float64(totalSent/len(sentBuf)-totalRecv)/float64(totalSent/len(sentBuf))*100)
	fmt.Println("===============================")
}
