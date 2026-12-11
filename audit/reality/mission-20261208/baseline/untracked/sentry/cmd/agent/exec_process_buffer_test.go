package main

import (
	"bytes"
	"fmt"
	"sync"
	"testing"
)

func TestExecProcessCapturePartitionAndConcurrencyProperty(t *testing.T) {
	const limit = 1 << 20
	marker := []byte("\n[output truncated after 1048576 bytes]\n")
	for _, chunk := range []int{1, 7, 4093, limit + 17} {
		t.Run(fmt.Sprintf("partition_%d", chunk), func(t *testing.T) {
			var capture execProcessOutput
			prefix := bytes.Repeat([]byte{'a'}, limit-8)
			if n, err := capture.Write(prefix); n != len(prefix) || err != nil {
				t.Fatalf("prefix write: %d, %v", n, err)
			}
			tail := []byte("0123456789abcdefghijklmnopqrstuv")
			for offset := 0; offset < len(tail); {
				end := min(len(tail), offset+chunk)
				if n, err := capture.Write(tail[offset:end]); n != end-offset || err != nil {
					t.Fatalf("partition write: %d, %v", n, err)
				}
				offset = end
			}
			want := append(append(append([]byte(nil), prefix...), tail[:8]...), marker...)
			snapshot := capture.Bytes()
			if !bytes.Equal(snapshot, want) {
				t.Fatalf("partition %d changed cap/prefix/marker: length=%d", chunk, len(snapshot))
			}
			snapshot[0] = 'z'
			if capture.Bytes()[0] != 'a' {
				t.Fatal("capture snapshot aliases mutable storage")
			}
		})
	}
	t.Run("concurrent_stdout_stderr", func(t *testing.T) {
		var capture execProcessOutput
		start := make(chan struct{})
		errors := make(chan string, 16)
		var writers sync.WaitGroup
		for worker := 0; worker < 16; worker++ {
			writers.Add(1)
			go func() {
				defer writers.Done()
				<-start
				block := bytes.Repeat([]byte{'x'}, 4096)
				for i := 0; i < 64; i++ {
					if n, err := capture.Write(block); n != len(block) || err != nil {
						errors <- fmt.Sprintf("concurrent write: %d, %v", n, err)
						return
					}
				}
			}()
		}
		close(start)
		writers.Wait()
		close(errors)
		for err := range errors {
			t.Error(err)
		}
		want := append(bytes.Repeat([]byte{'x'}, limit), marker...)
		if got := capture.Bytes(); !bytes.Equal(got, want) {
			t.Fatalf("concurrent capture escaped cap or lost marker: length=%d", len(got))
		}
	})
}
