// Package kernelbridge — stub for non-Linux platforms
//go:build !linux

package kernelbridge

import "errors"

type TUNDevice struct{}
type PacketCapture struct{}
type TUNConfig struct {
	Name    string
	MTU     int
	Persist bool
}
type CaptureConfig struct {
	Interface string
	Promisc   bool
	BufSize   int
}
type TUNStats struct {
	Uptime int64
}

func CreateTUN(cfg TUNConfig) (*TUNDevice, error) {
	return nil, errors.New("kernelbridge: TUN/TAP requires Linux")
}
func OpenCapture(cfg CaptureConfig) (*PacketCapture, error) {
	return nil, errors.New("kernelbridge: raw capture requires Linux")
}
func LinkInfo(name string) (map[string]string, error) {
	return nil, errors.New("kernelbridge: LinkInfo requires Linux")
}
func SystemKernelInfo() map[string]interface{} {
	return map[string]interface{}{
		"error": "kernelbridge: SystemKernelInfo requires Linux",
	}
}
func (t *TUNDevice) Read(buf []byte) (int, error) { return 0, errors.New("not supported") }
func (t *TUNDevice) Write(buf []byte) (int, error) { return 0, errors.New("not supported") }
func (t *TUNDevice) Close() error { return nil }
func (t *TUNDevice) Name() string { return "" }
func (t *TUNDevice) Stats() TUNStats { return TUNStats{} }
func (pc *PacketCapture) ReadPacket(buf []byte) (int, error) { return 0, errors.New("not supported") }
func (pc *PacketCapture) Close() {}
func (pc *PacketCapture) Stats() map[string]interface{} { return nil }
