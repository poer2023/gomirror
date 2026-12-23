package platform

import (
	"sync"

	"gomirror/internal/pipeline"
)

// HeadlessHost implements Host for --headless service mode without a desktop GUI window.
type HeadlessHost struct {
	mu      sync.Mutex
	done    chan struct{}
	closed  bool
	onClose func()
}

func NewHeadlessHost(onClose func()) *HeadlessHost {
	return &HeadlessHost{
		done:    make(chan struct{}),
		onClose: onClose,
	}
}

func (h *HeadlessHost) Run() error {
	<-h.done
	return nil
}

func (h *HeadlessHost) SubmitVideoFrame(_ []byte, _, _ bool, _ uint32) {}

func (h *HeadlessHost) UpdateAXTree(_ pipeline.AXSnapshotView) {}

func (h *HeadlessHost) UpdateTelemetry(_ string) {}

func (h *HeadlessHost) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed {
		h.closed = true
		close(h.done)
		if h.onClose != nil {
			go h.onClose()
		}
	}
}
