package platform

import "gomirror/internal/pipeline"

// HostConfig configures the native desktop window and rendering host.
type HostConfig struct {
	Title         string
	Width         int
	Height        int
	ActivateOnRun bool // Default false: headless/background-safe (never steal focus unless requested)
}

// Callbacks connects desktop UI/AX interactions back to the Go wireless session.
type Callbacks struct {
	OnTap        func(normX, normY float64)
	OnDrag       func(startX, startY, endX, endY float64, durationMs int)
	OnScroll     func(normX, normY, deltaX, deltaY float64)
	OnKey        func(text string, key string)
	OnAXPress    func(nodeID string, normX, normY float64)
	OnAXSetValue func(nodeID string, value string)
	OnClose      func()
}

// Host abstracts the OS-native video decoder/renderer window and accessibility tree proxy.
type Host interface {
	Run() error
	SubmitVideoFrame(payload []byte, isHEVC, isIDR bool, ptsUs uint32)
	UpdateAXTree(snap pipeline.AXSnapshotView)
	UpdateTelemetry(text string)
	Close()
}
