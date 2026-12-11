package thermal

import (
	"sync"
	"testing"
	"time"
)

func TestPropertyStartStopOwnsWorkerGeneration(t *testing.T) {
	e := New()
	defer e.Stop()
	var previous chan struct{}
	for cycle := 0; cycle < 256; cycle++ {
		e.Start()
		e.mu.Lock()
		done, stop := e.doneCh, e.stopCh
		e.mu.Unlock()
		if done == previous {
			t.Fatalf("cycle %d reused a finished worker", cycle)
		}
		e.Start()
		e.mu.Lock()
		same := e.doneCh == done && e.stopCh == stop
		e.mu.Unlock()
		if !same {
			t.Fatalf("cycle %d double start created another worker", cycle)
		}
		e.Stop()
		select {
		case <-done:
		default:
			t.Fatalf("cycle %d Stop returned before worker exit", cycle)
		}
		select {
		case <-stop:
		default:
			t.Fatalf("cycle %d did not close its stop signal", cycle)
		}
		e.Stop()
		previous = done
	}
}

func TestPropertyConcurrentStartStopTerminates(t *testing.T) {
	e := New()
	const workers = 16
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for cycle := 0; cycle < 64; cycle++ {
				e.Start()
				e.Stop()
			}
		}()
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); e.Stop(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("concurrent lifecycle operations did not terminate")
	}
}
