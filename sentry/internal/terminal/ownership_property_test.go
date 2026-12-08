package terminal

import (
	"bytes"
	"context"
	"io"
	"math/rand"
	"testing"
	"time"
)

// Queue a generated batch before attaching a consumer, reusing and overwriting
// one caller-owned buffer after every successful Write. Delivery must preserve
// each chunk's bytes, length, order, and nil/empty distinction.
func TestSessionWriteOwnsOutputProperty(t *testing.T) {
	chunks := ownershipPropertyChunks()
	m, s, ctx := ownershipPropertySession(t, len(chunks))
	reusable := make([]byte, 4096+16)
	for i, want := range chunks {
		var p []byte
		if want != nil {
			offset := i % 17
			p = reusable[offset : offset+len(want)]
			copy(p, want)
		}
		if n, err := s.Write(p); err != nil || n != len(want) {
			t.Fatalf("Write chunk %d: got (%d, %v), want (%d, nil)", i, n, err, len(want))
		}
		for j := range reusable {
			reusable[j] ^= 0xff
		}
	}

	delivered := make(chan []byte, len(chunks))
	if err := m.Attach(ctx, s.ID(), bytes.NewReader(nil), ownershipCaptureWriter{chunks: delivered}); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	for i, want := range chunks {
		select {
		case got := <-delivered:
			if !bytes.Equal(got, want) || (got == nil) != (want == nil) {
				t.Fatalf("output chunk %d changed after caller buffer reuse: got length %d (nil=%t), want length %d (nil=%t)", i, len(got), got == nil, len(want), want == nil)
			}
		case <-ctx.Done():
			t.Fatalf("waiting for output chunk %d: %v", i, ctx.Err())
		}
	}
}

// Attach has the same ownership boundary on input. Let its reader reuse its
// buffer for the whole batch, then consume through Read only after EOF signals
// that every input chunk has been queued and the reader has overwritten it.
func TestAttachOwnsInputProperty(t *testing.T) {
	// A Reader exposes a byte stream: zero-byte reads carry no chunk.
	// Empty-read progress is covered by TestAttachInputSkipsEmptyReads.
	var chunks [][]byte
	for _, chunk := range ownershipPropertyChunks() {
		if len(chunk) > 0 {
			chunks = append(chunks, chunk)
		}
	}
	m, s, ctx := ownershipPropertySession(t, len(chunks))
	reader := &ownershipChunkReader{chunks: chunks, completed: make(chan struct{})}
	if err := m.Attach(ctx, s.ID(), reader, io.Discard); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	select {
	case <-reader.completed:
	case <-ctx.Done():
		t.Fatalf("waiting for input batch: %v", ctx.Err())
	}
	if got := len(s.input); got != len(chunks) {
		t.Fatalf("queued input chunks: got %d, want %d", got, len(chunks))
	}

	buf := make([]byte, 4096)
	for i, want := range chunks {
		n, err := s.Read(buf)
		if err != nil || n != len(want) {
			t.Fatalf("Read chunk %d: got (%d, %v), want (%d, nil)", i, n, err, len(want))
		}
		if !bytes.Equal(buf[:n], want) {
			t.Fatalf("input chunk %d (length %d) changed after reader buffer reuse", i, len(want))
		}
	}
}

// A fixed seed and explicit boundary lengths make failures reproducible. The
// 256 chunks fit the production queue; the last chunk always fills the buffer
// so the final overwrite deterministically corrupts it without an owned copy.
func ownershipPropertyChunks() [][]byte {
	rng := rand.New(rand.NewSource(0x51e7))
	lengths := []int{
		0, 1, 2, 3, 7, 8, 15, 16, 17, 31, 32, 33, 63, 64, 65,
		127, 128, 129, 255, 256, 257, 511, 512, 513,
		1023, 1024, 1025, 2047, 2048, 2049, 4095, 4096,
	}
	for len(lengths) < 254 {
		lengths = append(lengths, rng.Intn(4097))
	}
	lengths = append(lengths, 4096)
	chunks := make([][]byte, 1, 256) // First chunk is nil; the next is non-nil empty.
	for _, length := range lengths {
		chunk := make([]byte, length)
		for i := range chunk {
			chunk[i] = byte(rng.Intn(256))
		}
		chunks = append(chunks, chunk)
	}
	return chunks
}

// Use the real channel consumers without starting a shell or touching a PTY.
// Channels establish all sequencing; the deadline only guards against hangs.
func ownershipPropertySession(t *testing.T, capacity int) (*ManagerImpl, *sessionImpl, context.Context) {
	t.Helper()
	m := NewManager()
	s := &sessionImpl{
		id:     "ownership-property",
		input:  make(chan []byte, capacity),
		output: make(chan []byte, capacity),
		done:   make(chan struct{}),
	}
	m.sessions[s.id] = s
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(func() {
		cancel()
		_ = s.Close()
		m.wg.Wait()
	})
	return m, s, ctx
}

type ownershipCaptureWriter struct {
	chunks chan<- []byte
}

func (w ownershipCaptureWriter) Write(p []byte) (int, error) {
	w.chunks <- bytes.Clone(p)
	return len(p), nil
}

type ownershipChunkReader struct {
	chunks    [][]byte
	next      int
	completed chan struct{}
}

func (r *ownershipChunkReader) Read(p []byte) (int, error) {
	if r.next == len(r.chunks) {
		// An io.Reader may use all of p as scratch space even when n is zero.
		for i := range p {
			p[i] ^= 0xff
		}
		close(r.completed)
		return 0, io.EOF
	}
	chunk := r.chunks[r.next]
	r.next++
	return copy(p, chunk), nil
}
