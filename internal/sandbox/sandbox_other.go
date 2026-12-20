//go:build !windows

package sandbox

import (
	"errors"
	"image"

	"gemini-mcp-hub/internal/logger"
)

type WindowInfo struct {
	HWND    uintptr `json:"hwnd"`
	Title   string  `json:"title"`
	Process string  `json:"process"`
	PID     uint32  `json:"pid"`
	X       int32   `json:"x"`
	Y       int32   `json:"y"`
	Width   int32   `json:"width"`
	Height  int32   `json:"height"`
	ZOrder  int     `json:"z_order"`
}

type ControlInfo struct {
	ChildHWND uintptr `json:"child_hwnd"`
	Class     string  `json:"class"`
	Role      string  `json:"role"`
	Text      string  `json:"text"`
	X         int32   `json:"x"`
	Y         int32   `json:"y"`
	Width     int32   `json:"width"`
	Height    int32   `json:"height"`
	CX        int32   `json:"cx"`
	CY        int32   `json:"cy"`
	Enabled   bool    `json:"enabled"`
}

type Manager struct{}

func New(_ *logger.Logger) *Manager { return &Manager{} }
func (m *Manager) Close()           {}
func (m *Manager) EnsureStarted() error {
	return errors.New("sandbox desktop is only supported on Windows")
}
func (m *Manager) Status() map[string]any {
	return map[string]any{"active": false, "supported": false}
}
func (m *Manager) Launch(_ string, _ []string, _ string, _ int) (uint32, []WindowInfo, error) {
	return 0, nil, errors.New("unsupported platform")
}
func (m *Manager) LaunchChrome(_ string, _ string, _ int, _ string) (uint32, error) {
	return 0, errors.New("unsupported platform")
}
func (m *Manager) ListWindows(_ string) ([]WindowInfo, error) {
	return nil, errors.New("unsupported platform")
}
func (m *Manager) InspectControls(_ uintptr) ([]ControlInfo, error) {
	return nil, errors.New("unsupported platform")
}
func DownscaleRGBA(src *image.RGBA, _ int) *image.RGBA { return src }

func (m *Manager) CaptureCanvasRGBA(_ uintptr) (*image.RGBA, int, int, uint64, error) {
	return nil, 0, 0, 0, errors.New("unsupported platform")
}
func (m *Manager) CaptureCanvas(_ uintptr, _ bool, _ int) ([]byte, int, int, error) {
	return nil, 0, 0, errors.New("unsupported platform")
}
func (m *Manager) Interact(_ uintptr, _ string, _ map[string]any) (map[string]any, error) {
	return nil, errors.New("unsupported platform")
}
func (m *Manager) KillPID(_ uint32) error { return errors.New("unsupported platform") }
func (m *Manager) CloseAll() int          { return 0 }
