package executor

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestProcessRuntimeStopAllowsConcurrentMetadataProperty(t *testing.T) {
	const (
		waves       = 8
		groupCount  = 128
		writerCount = 8
		rounds      = 128
	)
	for wave := 0; wave < waves; wave++ {
		pr := NewProcessRuntime(nil)
		for group := 0; group < groupCount; group++ {
			pr.CreateGroup(fmt.Sprintf("wave-%d-group-%d", wave, group))
		}

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		// Stop can deadlock before reaching its own context select. Keep the
		// assertion deadline outside Stop, with time for its caller to expire.
		watchdog := time.NewTimer(2 * time.Second)
		defer watchdog.Stop()
		ready := make(chan struct{}, writerCount)
		writersDone := make(chan error, writerCount)
		stopDone := make(chan error, 1)

		// Gate the initial lock acquisitions until Stop has closed stopCh
		// and all metadata writers are ready. No timing delay is needed.
		pr.mu.Lock()
		for writer := 0; writer < writerCount; writer++ {
			go func(writer int) {
				<-pr.stopCh
				ready <- struct{}{}
				id := writer + 1
				owner := fmt.Sprintf("wave-%d-writer-%d", wave, writer)
				for round := 0; round < rounds; round++ {
					// Each writer owns its slot and publishes a fresh immutable
					// value, so the old metadata pointer API is valid here too.
					pr.SetMeta(id, &ProcessMeta{ID: id, Owner: owner, RetryCount: round})
					meta, ok := pr.GetMeta(id)
					if !ok || meta == nil || meta.ID != id || meta.Owner != owner || meta.RetryCount != round {
						writersDone <- fmt.Errorf("writer %d round %d: metadata = %#v, found = %v", writer, round, meta, ok)
						return
					}
				}
				writersDone <- nil
			}(writer)
		}
		go func() { stopDone <- pr.Stop(ctx) }()
		for writer := 0; writer < writerCount; writer++ {
			select {
			case <-ready:
			case <-watchdog.C:
				pr.mu.Unlock()
				t.Fatalf("wave %d: metadata writers did not reach the stopCh barrier", wave)
			}
		}
		pr.mu.Unlock()

		select {
		case err := <-stopDone:
			if err != nil {
				t.Fatalf("wave %d: Stop returned %v for empty groups", wave, err)
			}
		case <-watchdog.C:
			t.Fatalf("wave %d: Stop blocked past its caller deadline (%v); possible nested runtime read lock", wave, ctx.Err())
		}
		for writer := 0; writer < writerCount; writer++ {
			select {
			case err := <-writersDone:
				if err != nil {
					t.Fatalf("wave %d: %v", wave, err)
				}
			case <-watchdog.C:
				t.Fatalf("wave %d: metadata writers blocked after Stop returned", wave)
			}
		}
		watchdog.Stop()
		cancel()
	}
}
