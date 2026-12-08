package executor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

const snapshotTestTimeout = 10 * time.Second

// A negative size retains nil collections; zero exercises non-nil empty ones.
// Spare slice capacity also catches copies that retain a caller's backing array.
func snapshotMetadataFixture(size int) *ProcessMeta {
	meta := &ProcessMeta{
		ID: 41, Command: "worker", WorkDir: "work", Owner: "owner",
		Group: "workers", Restart: DefaultRestartStrategy(), RetryCount: 2,
		Deadline: time.Unix(1700000000, 0).UTC(), ProcessGroup: 7, CreatedBy: "test",
	}
	if size < 0 {
		return meta
	}
	meta.Args = make([]string, size, size+2)
	meta.Env = make(map[string]string, size)
	meta.Labels = make(map[string]string, size)
	meta.ExitHistory = make([]ExitRecord, size, size+2)
	for i := 0; i < size; i++ {
		key := fmt.Sprintf("key-%d", i)
		meta.Args[i] = key
		meta.Env[key] = "environment"
		meta.Labels[key] = "label"
		meta.ExitHistory[i] = ExitRecord{ExitedAt: meta.Deadline, ExitCode: i, Reason: key}
	}
	return meta
}

func mutateSnapshotMetadata(meta *ProcessMeta) {
	meta.ID++
	meta.Command = "changed"
	meta.RetryCount++
	meta.Restart.Policy = RestartPolicyAlways
	for i := range meta.Args {
		meta.Args[i] = "changed"
	}
	meta.Args = append(meta.Args, "appended")
	if meta.Env == nil {
		meta.Env = make(map[string]string)
	}
	for key := range meta.Env {
		meta.Env[key] = "changed"
	}
	meta.Env["added"] = "environment"
	if meta.Labels == nil {
		meta.Labels = make(map[string]string)
	}
	for key := range meta.Labels {
		meta.Labels[key] = "changed"
	}
	meta.Labels["added"] = "label"
	for i := range meta.ExitHistory {
		meta.ExitHistory[i].ExitCode = -1
		meta.ExitHistory[i].Reason = "changed"
	}
	meta.ExitHistory = append(meta.ExitHistory, ExitRecord{ExitCode: -2})
}

func waitSnapshotDone(t *testing.T, done <-chan struct{}, description string) {
	t.Helper()
	timer := time.NewTimer(snapshotTestTimeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", description)
	}
}

func waitSnapshotGroup(t *testing.T, group *sync.WaitGroup, description string) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		group.Wait()
		close(done)
	}()
	waitSnapshotDone(t, done, description)
}

func stopSnapshotRuntime(t *testing.T, runtime *ProcessRuntime) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), snapshotTestTimeout)
	defer cancel()
	if err := runtime.Stop(ctx); err != nil {
		t.Errorf("stop runtime: %v", err)
	}
}

func TestProcessRuntimeMetadataSnapshotsDoNotAlias(t *testing.T) {
	for size := -1; size <= 8; size++ {
		t.Run(fmt.Sprintf("size=%d", size), func(t *testing.T) {
			runtime := NewProcessRuntime(nil)
			input := snapshotMetadataFixture(size)
			want := snapshotMetadataFixture(size)
			runtime.SetMeta(want.ID, input)
			mutateSnapshotMetadata(input)
			first, ok := runtime.GetMeta(want.ID)
			if !ok || !reflect.DeepEqual(first, want) {
				t.Fatalf("SetMeta retained caller-owned data: got %#v, want %#v", first, want)
			}
			second, ok := runtime.GetMeta(want.ID)
			if !ok || !reflect.DeepEqual(second, want) {
				t.Fatalf("second snapshot: got %#v, want %#v", second, want)
			}
			mutateSnapshotMetadata(first)
			fresh, ok := runtime.GetMeta(want.ID)
			if !ok || !reflect.DeepEqual(fresh, want) || !reflect.DeepEqual(second, want) {
				t.Fatalf("GetMeta snapshots share data: fresh=%#v, held=%#v, want=%#v", fresh, second, want)
			}
		})
	}
	runtime := NewProcessRuntime(nil)
	if meta, ok := runtime.GetMeta(99); ok || meta != nil {
		t.Fatalf("missing metadata: got (%#v, %v)", meta, ok)
	}
	runtime.SetMeta(99, nil)
	if meta, ok := runtime.GetMeta(99); !ok || meta != nil {
		t.Fatalf("stored nil metadata: got (%#v, %v)", meta, ok)
	}
}

func TestProcessRuntimeMetadataSnapshotStableDuringReaping(t *testing.T) {
	runtime := NewProcessRuntime(nil)
	t.Cleanup(func() { stopSnapshotRuntime(t, runtime) })
	input := snapshotMetadataFixture(1)
	input.Restart = RestartStrategy{Policy: RestartPolicyAlways, MaxRetries: 3, Delay: time.Hour}
	want := snapshotMetadataFixture(1)
	want.Restart = input.Restart
	runtime.SetMeta(want.ID, input)
	runtime.base.mu.Lock()
	runtime.base.processes[want.ID] = &Process{ID: want.ID, State: ProcessExited, ExitCode: 7}
	runtime.base.mu.Unlock()
	held, ok := runtime.GetMeta(want.ID)
	if !ok || !reflect.DeepEqual(held, want) {
		t.Fatalf("initial snapshot: got %#v, want %#v", held, want)
	}
	const rounds = 64
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < rounds; i++ {
			runtime.reapZombies()
		}
	}()
	// Join the writer before runtime cleanup, including on an assertion failure.
	t.Cleanup(func() { waitSnapshotDone(t, done, "reaper writer") })
	for i := 0; i < rounds; i++ {
		if !reflect.DeepEqual(held, want) {
			t.Errorf("held metadata changed while reaping: got %#v, want %#v", held, want)
			break
		}
		_, _ = runtime.GetMeta(want.ID)
	}
	waitSnapshotDone(t, done, "reaper writer")
	latest, ok := runtime.GetMeta(want.ID)
	if !ok || latest == nil || latest.RetryCount != 3 || len(latest.ExitHistory) != len(want.ExitHistory)+rounds {
		t.Fatalf("reaper updates were lost: got %#v", latest)
	}
	if !reflect.DeepEqual(held, want) {
		t.Fatalf("held metadata changed after reaping: got %#v, want %#v", held, want)
	}
}

func TestManagerProcessSnapshotsDoNotAlias(t *testing.T) {
	manager := NewManager(nil)
	want := Process{ID: 41, Command: "worker", PID: 1234, StartedAt: time.Unix(1700000000, 0).UTC(), State: ProcessRunning}
	stored := want
	manager.processes[want.ID] = &stored
	first, ok := manager.GetProcess(want.ID)
	listed := manager.List()
	if !ok || first == nil || *first != want || len(listed) != 1 || listed[0] == nil || *listed[0] != want {
		t.Fatalf("initial process snapshots: got %#v, list=%#v", first, listed)
	}
	first.Command = "changed"
	if *listed[0] != want {
		t.Fatal("GetProcess and List share a process")
	}
	listed[0].ExitCode = -1
	held, ok := manager.GetProcess(want.ID)
	if !ok || held == nil || *held != want {
		t.Fatalf("caller mutations reached the manager: got %#v, want %#v", held, want)
	}
	listed = manager.List()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for exitCode := 1; exitCode <= 64; exitCode++ {
			manager.mu.Lock()
			manager.processes[want.ID].State = ProcessExited
			manager.processes[want.ID].ExitCode = exitCode
			manager.mu.Unlock()
		}
	}()
	t.Cleanup(func() { waitSnapshotDone(t, done, "process writer") })
	for i := 0; i < 64; i++ {
		if *held != want || *listed[0] != want {
			t.Error("held process snapshots changed during monitor updates")
			break
		}
		_, _ = manager.GetProcess(want.ID)
		_ = manager.List()
	}
	waitSnapshotDone(t, done, "process writer")
	latest, ok := manager.GetProcess(want.ID)
	if !ok || latest == nil || latest.State != ProcessExited || latest.ExitCode != 64 {
		t.Fatalf("process updates were lost: got %#v", latest)
	}
	if *held != want || *listed[0] != want {
		t.Fatal("held process snapshots changed after monitor updates")
	}
	if process, ok := manager.GetProcess(99); ok || process != nil {
		t.Fatalf("missing process: got (%#v, %v)", process, ok)
	}
}

func TestManagerExecuteAsyncReturnsLaunchSnapshot(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	manager := NewManager(nil)
	ctx, cancel := context.WithTimeout(context.Background(), snapshotTestTimeout)
	t.Cleanup(func() {
		cancel()
		waitSnapshotGroup(t, &manager.wg, "process monitor")
	})
	exited := make(chan ProcessEvent, 1)
	observed := make(chan ProcessEvent, 1)
	manager.Watch(func(event ProcessEvent) {
		switch event.State {
		case ProcessExited:
			select {
			case exited <- event:
			case <-ctx.Done():
			}
		case ProcessRunning:
			// ExecuteAsync emits Running synchronously. Delay its return until the
			// real monitor has recorded exit, making a live-pointer return fail.
			select {
			case exit := <-exited:
				observed <- exit
			case <-ctx.Done():
			}
		}
	})
	// Run this test binary with no matching tests; no shell or helper program is needed.
	launch, err := manager.ExecuteAsync(ctx, executable, []string{"-test.run=^$"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-observed:
		if event.PID != launch.PID || event.ExitCode != 0 {
			t.Fatalf("unexpected process exit: %#v, launch=%#v", event, launch)
		}
	case <-ctx.Done():
		t.Fatalf("process did not exit: %v", ctx.Err())
	}
	if launch.ID <= 0 || launch.PID <= 0 || launch.StartedAt.IsZero() || launch.State != ProcessRunning || launch.ExitCode != 0 {
		t.Fatalf("launch snapshot was changed by the monitor: %#v", launch)
	}
	latest, ok := manager.GetProcess(launch.ID)
	if !ok || latest == nil || latest.State != ProcessExited || latest.ExitCode != 0 {
		t.Fatalf("fresh snapshot did not report exit: %#v", latest)
	}
}

func TestProcessRuntimeLaunchMetadataIsCallerOwned(t *testing.T) {
	for _, name := range []string{"ExecuteWithMeta", "ExecuteAsyncWithMeta"} {
		t.Run(name, func(t *testing.T) {
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			workDir, err := filepath.Abs(".")
			if err != nil {
				t.Fatal(err)
			}
			runtime := NewProcessRuntime(nil)
			ctx, cancel := context.WithTimeout(context.Background(), snapshotTestTimeout)
			t.Cleanup(func() {
				cancel()
				stopSnapshotRuntime(t, runtime)
				waitSnapshotGroup(t, &runtime.base.wg, "process monitor")
			})
			meta := snapshotMetadataFixture(1)
			meta.WorkDir = "."
			meta.Deadline = time.Time{}
			meta.ProcessGroup = 0
			args := []string{"-test.run=^$"}
			launch := runtime.ExecuteWithMeta
			if name == "ExecuteAsyncWithMeta" {
				launch = runtime.ExecuteAsyncWithMeta
			}
			managedID, osPID, err := launch(ctx, executable, args, meta)
			if err != nil {
				t.Fatal(err)
			}
			want := snapshotMetadataFixture(1)
			want.ID = managedID
			want.Command = executable
			want.Args = []string{"-test.run=^$"}
			want.WorkDir = workDir
			want.Deadline = time.Time{}
			want.ProcessGroup = 0
			want.ExitHistory = []ExitRecord{}
			if managedID <= 0 || osPID <= 0 || !reflect.DeepEqual(meta, want) {
				t.Fatalf("launch fields were not written back: got %#v, want %#v, OS PID=%d", meta, want, osPID)
			}
			held, ok := runtime.GetMeta(managedID)
			if !ok || !reflect.DeepEqual(held, want) {
				t.Fatalf("recorded launch metadata: got %#v, want %#v", held, want)
			}
			args[0] = "changed argument"
			mutateSnapshotMetadata(meta)
			fresh, ok := runtime.GetMeta(managedID)
			if !ok || !reflect.DeepEqual(fresh, want) {
				t.Fatalf("runtime retained launch arguments or caller metadata: got %#v, want %#v", fresh, want)
			}
			waitSnapshotGroup(t, &runtime.base.wg, "process monitor")
			runtime.reapZombies()
			fresh, ok = runtime.GetMeta(managedID)
			if !ok || fresh == nil || len(fresh.ExitHistory) == 0 || fresh.RetryCount != want.RetryCount {
				t.Fatalf("exit was not recorded: got %#v", fresh)
			}
			if !reflect.DeepEqual(held, want) {
				t.Fatalf("held launch metadata changed after exit: got %#v, want %#v", held, want)
			}
		})
	}
}
