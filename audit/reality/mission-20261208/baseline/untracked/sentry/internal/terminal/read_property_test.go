package terminal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"
)

const readPropertyTimeout = 10 * time.Second

func readPropertySession(capacity int) *sessionImpl {
	return &sessionImpl{
		id: "read-property", input: make(chan []byte, capacity),
		output: make(chan []byte, 1), done: make(chan struct{}),
	}
}

func waitReadProperty(t *testing.T, done <-chan struct{}) {
	t.Helper()
	timer := time.NewTimer(readPropertyTimeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		t.Fatal("terminal reader did not finish")
	}
}

func readPropertyPayload(size int) []byte {
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i*73 + i/251)
	}
	return data
}

func TestSessionReadPartitionProperty(t *testing.T) {
	want := readPropertyPayload(8193)
	for _, chunks := range [][]int{{1}, {2, 7, 31}, {4097}, {0, 17, 0, 509}} {
		for _, buffers := range [][]int{{1}, {2, 3, 7}, {4096}, {0, 1, 0, 257}} {
			t.Run(fmt.Sprintf("chunks=%v/buffers=%v", chunks, buffers), func(t *testing.T) {
				var queued [][]byte
				for offset, step := 0, 0; offset < len(want); step++ {
					size := chunks[step%len(chunks)]
					if size > len(want)-offset {
						size = len(want) - offset
					}
					queued = append(queued, bytes.Clone(want[offset:offset+size]))
					offset += size
				}
				s := readPropertySession(len(queued) + 2)
				defer s.Close()
				s.input <- nil
				for _, chunk := range queued {
					s.input <- chunk
				}
				s.input <- []byte{}
				close(s.input)
				var got []byte
				for step := 0; step < 4*len(want)+16; step++ {
					buf := make([]byte, buffers[step%len(buffers)])
					n, err := s.Read(buf)
					if n < 0 || n > len(buf) {
						t.Fatalf("invalid read count %d for buffer %d", n, len(buf))
					}
					got = append(got, buf[:n]...)
					if len(buf) == 0 {
						if n != 0 || err != nil {
							t.Fatalf("zero-length Read: got (%d, %v)", n, err)
						}
						continue
					}
					if err == io.EOF {
						if !bytes.Equal(got, want) {
							t.Fatalf("partition changed stream: got %d bytes, want %d", len(got), len(want))
						}
						if n, err := s.Read(buf); n != 0 || err != io.EOF {
							t.Fatalf("repeated EOF: got (%d, %v)", n, err)
						}
						return
					}
					if err != nil || n == 0 {
						t.Fatalf("nonempty Read made no progress: got (%d, %v)", n, err)
					}
				}
				t.Fatal("Read did not reach EOF within the bounded number of calls")
			})
		}
	}
}

func TestSessionReadZeroLengthDoesNotWaitOrConsume(t *testing.T) {
	t.Run("empty open input", func(t *testing.T) {
		s := readPropertySession(0)
		done := make(chan struct{})
		t.Cleanup(func() {
			_ = s.Close()
			waitReadProperty(t, done)
		})
		go func() {
			defer close(done)
			if n, err := s.Read(nil); n != 0 || err != nil {
				t.Errorf("zero-length Read: got (%d, %v)", n, err)
			}
		}()
		waitReadProperty(t, done)
	})
	t.Run("queued and pending bytes", func(t *testing.T) {
		s := readPropertySession(1)
		defer s.Close()
		want := []byte("preserve this entire chunk")
		s.input <- bytes.Clone(want)
		close(s.input)
		if n, err := s.Read([]byte{}); n != 0 || err != nil {
			t.Fatalf("zero-length queued Read: got (%d, %v)", n, err)
		}
		first := make([]byte, 1)
		if n, err := s.Read(first); n != 1 || err != nil || first[0] != want[0] {
			t.Fatalf("first byte was consumed: got (%d, %v, %q)", n, err, first)
		}
		if n, err := s.Read(nil); n != 0 || err != nil {
			t.Fatalf("zero-length pending Read: got (%d, %v)", n, err)
		}
		rest, err := io.ReadAll(s)
		if err != nil || !bytes.Equal(append(first, rest...), want) {
			t.Fatalf("zero-length Read consumed pending bytes: rest=%q, err=%v", rest, err)
		}
	})
}

func TestSessionConcurrentReadsPreserveAllBytes(t *testing.T) {
	want := readPropertyPayload(4097)
	s := readPropertySession(1)
	s.input <- bytes.Clone(want)
	close(s.input)
	ctx, cancel := context.WithTimeout(context.Background(), readPropertyTimeout)
	type result struct {
		data []byte
		err  error
	}
	results := make(chan result, 4)
	var workers sync.WaitGroup
	for _, size := range []int{1, 3, 7, 64} {
		workers.Add(1)
		go func(size int) {
			defer workers.Done()
			buf := make([]byte, size)
			for {
				n, err := s.Read(buf)
				if n == 0 && err == nil {
					err = io.ErrNoProgress
				}
				select {
				case results <- result{data: bytes.Clone(buf[:n]), err: err}:
				case <-ctx.Done():
					return
				}
				if err != nil {
					return
				}
			}
		}(size)
	}
	done := make(chan struct{})
	go func() {
		workers.Wait()
		close(results)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		_ = s.Close()
		waitReadProperty(t, done)
	})
	var gotCounts, wantCounts [256]int
	for _, b := range want {
		wantCounts[b]++
	}
	for {
		select {
		case result, ok := <-results:
			if !ok {
				if gotCounts != wantCounts {
					t.Fatal("concurrent reads lost or duplicated bytes")
				}
				return
			}
			if result.err != nil && result.err != io.EOF {
				t.Fatalf("Read: %v", result.err)
			}
			for _, b := range result.data {
				gotCounts[b]++
			}
		case <-ctx.Done():
			t.Fatal("concurrent readers did not finish")
		}
	}
}

type readPropertyFunc func([]byte) (int, error)

func (f readPropertyFunc) Read(p []byte) (int, error) { return f(p) }

// Use Attach itself so the same test file also compiles against the old manager.
// Scripted readers always terminate; shutdown joins the tracked output pump.
func startReadPropertyAttach(t *testing.T, s *sessionImpl, ctx context.Context, cancel context.CancelFunc, reader io.Reader) {
	t.Helper()
	manager := NewManager()
	manager.sessions[s.id] = s
	t.Cleanup(func() {
		cancel()
		_ = s.Close()
		done := make(chan struct{})
		go func() {
			manager.wg.Wait()
			close(done)
		}()
		waitReadProperty(t, done)
	})
	if err := manager.Attach(ctx, s.ID(), reader, io.Discard); err != nil {
		t.Fatalf("Attach: %v", err)
	}
}

func TestAttachInputFinalBytesBeforeErrorProperty(t *testing.T) {
	// Fail at the first counterexample so red replay has only one bounded wait.
	for _, terminalErr := range []error{io.EOF, errors.New("reader ended")} {
		for _, size := range []int{1, 4095, 4096, 4097, 8193} {
			want := readPropertyPayload(size)
			s := readPropertySession(size + 1)
			ctx, cancel := context.WithTimeout(context.Background(), readPropertyTimeout)
			offset, step := 0, 0
			reader := readPropertyFunc(func(p []byte) (int, error) {
				if offset == len(want) {
					return 0, io.EOF
				}
				sizes := []int{0, 1, 31, 0, 4096, 5}
				n := sizes[step%len(sizes)]
				step++
				if n > len(p) {
					n = len(p)
				}
				if n > len(want)-offset {
					n = len(want) - offset
				}
				copy(p, want[offset:offset+n])
				offset += n
				if offset == len(want) {
					return n, terminalErr
				}
				return n, nil
			})
			startReadPropertyAttach(t, s, ctx, cancel, reader)
			var got []byte
			for len(got) < len(want) {
				select {
				case chunk := <-s.input:
					if len(chunk) == 0 {
						continue // Empty-read filtering is checked independently.
					}
					got = append(got, chunk...)
				case <-ctx.Done():
					t.Fatalf("size=%d, error=%v: final bytes discarded; got %d bytes, want %d", size, terminalErr, len(got), len(want))
				}
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("size=%d, error=%v: Attach changed bytes", size, terminalErr)
			}
			cancel()
		}
	}
}

func TestAttachInputSkipsEmptyReads(t *testing.T) {
	s := readPropertySession(8)
	ctx, cancel := context.WithTimeout(context.Background(), readPropertyTimeout)
	finished := make(chan struct{})
	step := 0
	reader := readPropertyFunc(func(p []byte) (int, error) {
		step++
		switch step {
		case 1, 2, 4:
			return 0, nil
		case 3:
			return copy(p, "keystrokes"), nil
		default:
			// Every earlier enqueue precedes this final Read. Neither manager
			// should enqueue anything for the zero-byte EOF result itself.
			close(finished)
			return 0, io.EOF
		}
	})
	startReadPropertyAttach(t, s, ctx, cancel, reader)
	waitReadProperty(t, finished)
	if got := len(s.input); got != 1 {
		t.Fatalf("Attach queued empty reads: got %d chunks, want 1", got)
	}
	if got := <-s.input; !bytes.Equal(got, []byte("keystrokes")) {
		t.Fatalf("nonempty input changed: got %q", got)
	}
}
