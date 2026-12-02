package gossip

import (
	"fmt"
	"net"
	"time"
)

// ── UDP Transport ──

// UDPTransport implements the Transport interface using plain UDP.
// Suitable for local development and LAN gossip.
// For production, replace with TLS-encrypted TCP or QUIC transport.
type UDPTransport struct {
	addr    string
	conn    *net.UDPConn
	bufPool chan []byte
}

// NewUDPTransport creates a UDP-based gossip transport.
func NewUDPTransport(addr string) *UDPTransport {
	return &UDPTransport{
		addr:    addr,
		bufPool: make(chan []byte, 64),
	}
}

// Addr returns the local address.
func (t *UDPTransport) Addr() string {
	return t.addr
}

// SendTo sends a message to a remote address via UDP.
func (t *UDPTransport) SendTo(addr string, msg []byte) error {
	if t.conn == nil {
		return fmt.Errorf("transport not listening")
	}

	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", addr, err)
	}

	// Message format: [4-byte length][payload]
	packet := make([]byte, 4+len(msg))
	packet[0] = byte(len(msg) >> 24)
	packet[1] = byte(len(msg) >> 16)
	packet[2] = byte(len(msg) >> 8)
	packet[3] = byte(len(msg))
	copy(packet[4:], msg)

	_, err = t.conn.WriteToUDP(packet, udpAddr)
	return err
}

// Receive blocks until a message arrives or the timeout expires.
func (t *UDPTransport) Receive(timeout time.Duration) ([]byte, string, error) {
	if t.conn == nil {
		// Lazy-init the UDP listener
		udpAddr, err := net.ResolveUDPAddr("udp", t.addr)
		if err != nil {
			return nil, "", fmt.Errorf("resolve %s: %w", t.addr, err)
		}
		conn, err := net.ListenUDP("udp", udpAddr)
		if err != nil {
			return nil, "", fmt.Errorf("listen %s: %w", t.addr, err)
		}
		t.conn = conn
	}

	t.conn.SetReadDeadline(time.Now().Add(timeout))

	buf := make([]byte, 65535)
	n, remote, err := t.conn.ReadFromUDP(buf)
	if err != nil {
		if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
			return nil, "", fmt.Errorf("timeout")
		}
		return nil, "", err
	}

	if n < 4 {
		return nil, "", fmt.Errorf("packet too short: %d bytes", n)
	}

	msgLen := int(buf[0])<<24 | int(buf[1])<<16 | int(buf[2])<<8 | int(buf[3])
	if msgLen > n-4 || msgLen <= 0 {
		return nil, "", fmt.Errorf("invalid message length: %d (packet=%d)", msgLen, n)
	}

	msg := make([]byte, msgLen)
	copy(msg, buf[4:4+msgLen])

	return msg, remote.String(), nil
}

// Close shuts down the UDP listener.
func (t *UDPTransport) Close() error {
	if t.conn != nil {
		return t.conn.Close()
	}
	return nil
}
