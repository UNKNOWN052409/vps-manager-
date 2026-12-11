package main

import (
	"context"
	"os/exec"
	"sync"
	"time"
)

const execProcessOutputLimit = 1 << 20
const execProcessTruncationMarker = "\n[output truncated after 1048576 bytes]\n"

// One budget covers stdout and stderr. Writes always consume their complete
// input so reaching the cap never stops pipe drainage or changes the exit code.
type execProcessOutput struct {
	mu        sync.Mutex
	data      []byte
	truncated bool
}

func (b *execProcessOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	remaining := execProcessOutputLimit - len(b.data)
	if n > remaining {
		b.truncated = true
	}
	if count := min(n, remaining); count > 0 {
		if b.data == nil {
			b.data = make([]byte, 0, execProcessOutputLimit)
		}
		b.data = append(b.data, p[:count]...)
	}
	return n, nil
}

func (b *execProcessOutput) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	size := len(b.data)
	if b.truncated {
		size += len(execProcessTruncationMarker)
	}
	result := make([]byte, len(b.data), size)
	copy(result, b.data)
	if b.truncated {
		result = append(result, execProcessTruncationMarker...)
	}
	return result
}

func runExecProcess(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	var output execProcessOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	// Detached descendants can escape a Unix process group. Bound capture-pipe
	// drainage as well as cancelling the owned root/group; do not claim a sandbox.
	cmd.WaitDelay = time.Second
	err := runOwnedExecProcess(ctx, cmd)
	return output.Bytes(), err
}
