//go:build !linux

package linux

import (
	"os"
	"testing"
)

func TestKernelDetector_IsLinux_NonLinux(t *testing.T) {
	d := Detector()
	if d.IsLinux() {
		t.Error("expected IsLinux()=false on non-Linux platform")
	}
}

func TestKernelDetector_Version_NonLinux(t *testing.T) {
	d := Detector()
	v := d.Version()
	if v == "" {
		t.Error("expected non-empty version string")
	}
}

func TestKernelDetector_HasFeature_NonLinux(t *testing.T) {
	d := Detector()
	has, _ := d.HasFeature("cgroups_v2")
	if has {
		t.Error("expected HasFeature(cgroups_v2)=false on non-Linux")
	}
}

func TestKernelDetector_AllFeatures_NonLinux(t *testing.T) {
	d := Detector()
	features := d.AllFeatures()
	if len(features) != 0 {
		t.Errorf("expected empty feature list on non-Linux, got %d", len(features))
	}
}

func TestCgroupManager_Stub_NonLinux(t *testing.T) {
	cm := NewCgroupManager()
	if cm.Available() {
		t.Error("expected Available()=false on non-Linux")
	}
	if err := cm.Create("/test"); err == nil {
		t.Error("expected error from stub Create")
	}
	if err := cm.Remove("/test"); err == nil {
		t.Error("expected error from stub Remove")
	}
	if err := cm.AddPID("/test", 42); err == nil {
		t.Error("expected error from stub AddPID")
	}
	if _, err := cm.CPU("/test"); err == nil {
		t.Error("expected error from stub CPU")
	}
	if _, err := cm.Memory("/test"); err == nil {
		t.Error("expected error from stub Memory")
	}
	if _, err := cm.IO("/test"); err == nil {
		t.Error("expected error from stub IO")
	}
	if _, err := cm.PID("/test"); err == nil {
		t.Error("expected error from stub PID")
	}
}

func TestNamespaceManager_Stub_NonLinux(t *testing.T) {
	// No direct access to unexported namespacesManager; test via factory
	// The package does not export NewNamespaceManager, so we test
	// through the stubs that are available.
	nm := &namespacesManager{}
	if nm.Available() {
		t.Error("expected Available()=false on non-Linux")
	}
	if err := nm.Unshare(nil); err == nil {
		t.Error("expected error from stub Unshare")
	}
	if sup := nm.Supported(); len(sup) != 0 {
		t.Errorf("expected empty Supported(), got %d", len(sup))
	}
}

func TestProcFS_Basic_NonLinux(t *testing.T) {
	pfs := NewProcFS()
	// LoadAvg may return an error on non-Linux
	_, err := pfs.LoadAvg()
	if err != nil {
		t.Logf("LoadAvg expected to fail on non-Linux: %v", err)
	}
	// ProcessStat may fail
	_, err = pfs.ProcessStat(1)
	if err != nil {
		t.Logf("ProcessStat expected to fail on non-Linux: %v", err)
	}
}

func TestCapabilitiesManager_NonLinux(t *testing.T) {
	cm := NewCapabilitiesManager()
	caps, err := cm.SelfCapabilities()
	if err != nil {
		t.Logf("SelfCapabilities expected on non-Linux: %v", err)
	}
	_ = caps
}

func TestCapabilitiesManager_Process(t *testing.T) {
	cm := NewCapabilitiesManager()
	caps, err := cm.ProcessCapabilities(os.Getpid())
	if err == nil && caps == nil {
		t.Error("ProcessCapabilities returned nil without error")
	}
	_ = caps
}

func TestProcFS_Processes(t *testing.T) {
	pfs := NewProcFS()
	procs, err := pfs.Processes()
	if err == nil && len(procs) > 0 {
		t.Logf("got %d processes", len(procs))
	}
	_ = procs
}

func TestSysFS_NUMA(t *testing.T) {
	sf := NewSysFS()
	nodes, err := sf.NUMAInfo()
	if err != nil {
		t.Logf("NUMAInfo expected to fail on non-Linux: %v", err)
	}
	_ = nodes
}

func BenchmarkHasFeature_NonLinux(b *testing.B) {
	d := Detector()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		d.HasFeature("cgroups_v2")
	}
}

func BenchmarkCapabilityParsing(b *testing.B) {
	cm := NewCapabilitiesManager()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cm.SelfCapabilities()
	}
}
