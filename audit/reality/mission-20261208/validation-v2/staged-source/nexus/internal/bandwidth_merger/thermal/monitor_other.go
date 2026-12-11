//go:build !linux

// Non-Linux platforms keep the null monitor: fabricating neutral constants
// would corrupt the thermal governor's decisions, so measurements report 0
// (unknown) and the monitor name makes the situation visible.

package thermal

func newCPUMonitor() CPUMonitor {
	return &nullCPUMonitor{}
}
