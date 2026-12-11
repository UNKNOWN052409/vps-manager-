// Package sdk provides the SDK implementation for Fabric Runtime.
package sdk

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// ClientImpl implements the Client interface.
type ClientImpl struct {
	mu        sync.Mutex
	addr      string
	token     string
	conn      *websocket.Conn
	httpCli   *http.Client
	insecure  bool
	closed    bool
	eventCh   chan Event
	listeners []func(Event)
	wg        sync.WaitGroup
}

// NewClient creates an SDK client.
func NewClient(token string) *ClientImpl {
	return &ClientImpl{
		token:   token,
		httpCli: &http.Client{Timeout: 30 * time.Second},
		eventCh: make(chan Event, 64),
	}
}

// Connect establishes a connection to the agent.
func (c *ClientImpl) Connect(ctx context.Context, addr string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.addr = addr

	scheme := "wss" // TLS is the default; ws only when insecure was opted in
	if c.insecure {
		scheme = "ws"
	}
	url := fmt.Sprintf("%s://%s/agent", scheme, addr)

	// Send token via Authorization header, not URL query string
	header := http.Header{
		"User-Agent":    []string{"Fabric-SDK/1.0"},
		"Authorization": []string{"Bearer " + c.token},
	}

	conn, _, err := websocket.DefaultDialer.DialContext(ctx, url, header)
	if err != nil {
		return fmt.Errorf("sdk: connect: %w", err)
	}

	c.conn = conn

	// Start event listener goroutine
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[SDK] Panic in eventLoop", "panic", r)
			}
		}()
		c.eventLoop()
	}()

	return nil
}

// Close disconnects from the agent.
func (c *ClientImpl) Close() error {
	c.mu.Lock()
	c.closed = true
	var err error
	if c.conn != nil {
		err = c.conn.Close()
	}
	c.mu.Unlock()
	c.wg.Wait()
	return err
}

// Exec executes a command on the agent.
func (c *ClientImpl) Exec(ctx context.Context, command string, timeout time.Duration) (*ExecResult, error) {
	msg := map[string]interface{}{
		"action": "exec",
		"params": map[string]string{"command": command},
	}

	var result struct {
		Success  bool   `json:"success"`
		Output   string `json:"output"`
		ExitCode int    `json:"exit_code"`
	}

	if err := c.sendAndWait(ctx, msg, &result, timeout); err != nil {
		return nil, err
	}

	return &ExecResult{
		Success:  result.Success,
		Output:   result.Output,
		ExitCode: result.ExitCode,
		Duration: timeout,
	}, nil
}

// ReadFile reads a file from the agent's filesystem.
func (c *ClientImpl) ReadFile(ctx context.Context, path string) (*FileContent, error) {
	msg := map[string]interface{}{
		"action": "read_file",
		"params": map[string]string{"path": path},
	}

	var result struct {
		Success bool   `json:"success"`
		Content []byte `json:"content"`
		Size    int64  `json:"size"`
	}

	if err := c.sendAndWait(ctx, msg, &result, 30*time.Second); err != nil {
		return nil, err
	}

	return &FileContent{Path: path, Data: result.Content, Size: result.Size}, nil
}

// WriteFile writes content to a file on the agent.
func (c *ClientImpl) WriteFile(ctx context.Context, path string, data []byte) error {
	msg := map[string]interface{}{
		"action": "write_file",
		"params": map[string]interface{}{
			"path":    path,
			"content": string(data),
		},
	}

	var result struct {
		Success bool `json:"success"`
	}

	return c.sendAndWait(ctx, msg, &result, 30*time.Second)
}

// DeleteFile deletes a file on the agent.
func (c *ClientImpl) DeleteFile(ctx context.Context, path string) error {
	msg := map[string]interface{}{
		"action": "delete_file",
		"params": map[string]string{"path": path},
	}

	var result struct {
		Success bool `json:"success"`
	}

	return c.sendAndWait(ctx, msg, &result, 30*time.Second)
}

// ListFiles lists files in a directory.
func (c *ClientImpl) ListFiles(ctx context.Context, dir string) ([]FileInfo, error) {
	msg := map[string]interface{}{
		"action": "read_file",
		"params": map[string]string{"path": dir},
	}

	var result struct {
		Success bool     `json:"success"`
		Files   []FileInfo `json:"files"`
	}

	if err := c.sendAndWait(ctx, msg, &result, 30*time.Second); err != nil {
		return nil, err
	}

	return result.Files, nil
}

// Health returns the agent's health status.
func (c *ClientImpl) Health(ctx context.Context) (*HealthStatus, error) {
	msg := map[string]interface{}{
		"action": "health",
	}

	var result HealthStatus
	if err := c.sendAndWait(ctx, msg, &result, 10*time.Second); err != nil {
		return nil, err
	}

	return &result, nil
}

// Stats returns the agent's performance stats.
func (c *ClientImpl) Stats(ctx context.Context) (*Stats, error) {
	msg := map[string]interface{}{
		"action": "stats",
	}

	var result Stats
	if err := c.sendAndWait(ctx, msg, &result, 10*time.Second); err != nil {
		return nil, err
	}

	return &result, nil
}

// WatchEvents subscribes to agent events.
func (c *ClientImpl) WatchEvents(ctx context.Context) (<-chan Event, error) {
	return c.eventCh, nil
}

// OpenStream opens a bidirectional stream.
func (c *ClientImpl) OpenStream(ctx context.Context, streamType string) (Stream, error) {
	// Stream implementation returns a channel-based stream
	streamID := "stream-" + sdkGenerateID()
	if streamID == "stream-" {
		streamID = fmt.Sprintf("stream-%d", time.Now().UnixNano())
	}

	msg := map[string]interface{}{
		"action": "open_data_channel",
		"params": map[string]string{
			"type": streamType,
			"id":   streamID,
		},
	}

	var result struct {
		Success bool `json:"success"`
	}

	if err := c.sendAndWait(ctx, msg, &result, 30*time.Second); err != nil {
		return nil, err
	}

	return &sdkStream{
		id:     streamID,
		sendCh: make(chan []byte, 32),
		recvCh: make(chan []byte, 32),
	}, nil
}

func (c *ClientImpl) sendAndWait(ctx context.Context, msg interface{}, result interface{}, timeout time.Duration) error {
	c.mu.Lock()
	if c.closed || c.conn == nil {
		c.mu.Unlock()
		return fmt.Errorf("sdk: not connected")
	}

	data, err := json.Marshal(msg)
	if err != nil {
		c.mu.Unlock()
		return fmt.Errorf("sdk: marshal: %w", err)
	}

	if err := c.conn.WriteMessage(websocket.TextMessage, data); err != nil {
		c.mu.Unlock()
		return fmt.Errorf("sdk: send: %w", err)
	}
	c.mu.Unlock()

	// Read response with timeout
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	done := make(chan error, 1)
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[SDK] Panic in read response", "panic", r)
			}
		}()
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			done <- err
			return
		}
		done <- json.Unmarshal(data, result)
	}()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *ClientImpl) eventLoop() {
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return
		}

		var evt Event
		if err := json.Unmarshal(data, &evt); err != nil {
			continue
		}

		select {
		case c.eventCh <- evt:
		default:
		}
	}
}

// sdkStream implements Stream using channels.
type sdkStream struct {
	id     string
	sendCh chan []byte
	recvCh chan []byte
}

func (s *sdkStream) ID() string           { return s.id }
func (s *sdkStream) Send(data []byte) error {
	select {
	case s.sendCh <- data:
		return nil
	default:
		return fmt.Errorf("sdk: stream buffer full")
	}
}
func (s *sdkStream) Receive() <-chan []byte { return s.recvCh }
func (s *sdkStream) Close() error {
	close(s.sendCh)
	close(s.recvCh)
	return nil
}

// sdkGenerateID returns a cryptographically random hex string for stream IDs.
func sdkGenerateID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}
