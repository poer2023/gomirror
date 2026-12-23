//go:build windows

package windows

/*
#cgo windows CXXFLAGS: -std=c++17
#cgo windows LDFLAGS: -ld3d11 -ldxgi -lmfplat -lmfuuid -lmf -luuid -lole32 -loleaut32 -luiautomationcore -luser32 -lgdi32 -lstdc++

#include "win_host.h"
#include <stdlib.h>

extern void goWinOnTap(uintptr_t ctx, double nx, double ny);
extern void goWinOnDrag(uintptr_t ctx, double sx, double sy, double ex, double ey, int durMs);
extern void goWinOnScroll(uintptr_t ctx, double nx, double ny, double dx, double dy);
extern void goWinOnKey(uintptr_t ctx, char* text, char* key);
extern void goWinOnAXPress(uintptr_t ctx, char* nodeID, double nx, double ny);
extern void goWinOnAXSetValue(uintptr_t ctx, char* nodeID, char* value);
extern void goWinOnClose(uintptr_t ctx);

static void bridgeWinKey(uintptr_t ctx, const char* text, const char* key) {
    goWinOnKey(ctx, (char*)text, (char*)key);
}
static void bridgeWinAXPress(uintptr_t ctx, const char* nodeID, double nx, double ny) {
    goWinOnAXPress(ctx, (char*)nodeID, nx, ny);
}
static void bridgeWinAXSetValue(uintptr_t ctx, const char* nodeID, const char* value) {
    goWinOnAXSetValue(ctx, (char*)nodeID, (char*)value);
}

static GMWinCallbacksC makeGoWinCallbacks(uintptr_t ctx) {
    GMWinCallbacksC c;
    c.ctx = ctx;
    c.on_tap = goWinOnTap;
    c.on_drag = goWinOnDrag;
    c.on_scroll = goWinOnScroll;
    c.on_key = bridgeWinKey;
    c.on_ax_press = bridgeWinAXPress;
    c.on_ax_set_value = bridgeWinAXSetValue;
    c.on_close = goWinOnClose;
    return c;
}
*/
import "C"
import (
	"runtime/cgo"
	"sync"
	"unsafe"

	"gomirror/internal/pipeline"
	"gomirror/internal/platform"
)

// Host implements platform.Host on Windows using D3D11 + DXGI Flip-Model + MediaFoundation + UI Automation.
type Host struct {
	mu     sync.Mutex
	ptr    unsafe.Pointer
	handle cgo.Handle
	cbs    platform.Callbacks
}

func NewHost(cfg platform.HostConfig, cbs platform.Callbacks) *Host {
	h := &Host{cbs: cbs}
	h.handle = cgo.NewHandle(h)
	cTitle := C.CString(cfg.Title)
	defer C.free(unsafe.Pointer(cTitle))
	cbStruct := C.makeGoWinCallbacks(C.uintptr_t(h.handle))
	h.ptr = C.gm_win_create(cTitle, C.int(cfg.Width), C.int(cfg.Height), C.bool(cfg.ActivateOnRun), cbStruct)
	return h
}

func (h *Host) Run() error {
	C.gm_win_run(h.ptr)
	return nil
}

func (h *Host) SubmitVideoFrame(payload []byte, isHEVC, isIDR bool, ptsUs uint32) {
	if len(payload) == 0 || h.ptr == nil {
		return
	}
	C.gm_win_submit_frame(
		h.ptr,
		(*C.uint8_t)(unsafe.Pointer(&payload[0])),
		C.int(len(payload)),
		C.bool(isHEVC),
		C.bool(isIDR),
		C.uint32_t(ptsUs),
	)
}

func (h *Host) UpdateAXTree(snap pipeline.AXSnapshotView) {
	if h.ptr == nil {
		return
	}
	n := len(snap.Nodes)
	if n == 0 {
		C.gm_win_update_ax(h.ptr, nil, 0, C.double(snap.ScreenW), C.double(snap.ScreenH))
		return
	}
	cNodes := make([]C.GMWinAXNodeC, n)
	cStrings := make([]unsafe.Pointer, 0, n*5)
	allocStr := func(s string) *C.char {
		cs := C.CString(s)
		cStrings = append(cStrings, unsafe.Pointer(cs))
		return cs
	}
	for i, node := range snap.Nodes {
		cNodes[i] = C.GMWinAXNodeC{
			id:            allocStr(node.ID),
			automation_id: allocStr(node.AutomationID),
			role:          allocStr(node.Role),
			label:         allocStr(node.Label),
			value:         allocStr(node.Value),
			norm_x:        C.double(node.NormX),
			norm_y:        C.double(node.NormY),
			norm_w:        C.double(node.NormW),
			norm_h:        C.double(node.NormH),
			enabled:       C.bool(node.Enabled),
			selected:      C.bool(node.Selected),
		}
	}
	C.gm_win_update_ax(
		h.ptr,
		(*C.GMWinAXNodeC)(unsafe.Pointer(&cNodes[0])),
		C.int(n),
		C.double(snap.ScreenW),
		C.double(snap.ScreenH),
	)
	for _, p := range cStrings {
		C.free(p)
	}
}

func (h *Host) UpdateTelemetry(text string) {
	if h.ptr == nil {
		return
	}
	cs := C.CString(text)
	defer C.free(unsafe.Pointer(cs))
	C.gm_win_update_telemetry(h.ptr, cs)
}

func (h *Host) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ptr != nil {
		C.gm_win_close(h.ptr)
	}
}

func (h *Host) Destroy() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ptr != nil {
		C.gm_win_destroy(h.ptr)
		h.ptr = nil
		h.handle.Delete()
	}
}

//export goWinOnTap
func goWinOnTap(ctx C.uintptr_t, nx, ny C.double) {
	h := cgo.Handle(ctx).Value().(*Host)
	if h.cbs.OnTap != nil {
		go h.cbs.OnTap(float64(nx), float64(ny))
	}
}

//export goWinOnDrag
func goWinOnDrag(ctx C.uintptr_t, sx, sy, ex, ey C.double, durMs C.int) {
	h := cgo.Handle(ctx).Value().(*Host)
	if h.cbs.OnDrag != nil {
		go h.cbs.OnDrag(float64(sx), float64(sy), float64(ex), float64(ey), int(durMs))
	}
}

//export goWinOnScroll
func goWinOnScroll(ctx C.uintptr_t, nx, ny, dx, dy C.double) {
	h := cgo.Handle(ctx).Value().(*Host)
	if h.cbs.OnScroll != nil {
		go h.cbs.OnScroll(float64(nx), float64(ny), float64(dx), float64(dy))
	}
}

//export goWinOnKey
func goWinOnKey(ctx C.uintptr_t, text, key *C.char) {
	h := cgo.Handle(ctx).Value().(*Host)
	if h.cbs.OnKey != nil {
		go h.cbs.OnKey(C.GoString(text), C.GoString(key))
	}
}

//export goWinOnAXPress
func goWinOnAXPress(ctx C.uintptr_t, nodeID *C.char, nx, ny C.double) {
	h := cgo.Handle(ctx).Value().(*Host)
	if h.cbs.OnAXPress != nil {
		go h.cbs.OnAXPress(C.GoString(nodeID), float64(nx), float64(ny))
	}
}

//export goWinOnAXSetValue
func goWinOnAXSetValue(ctx C.uintptr_t, nodeID, value *C.char) {
	h := cgo.Handle(ctx).Value().(*Host)
	if h.cbs.OnAXSetValue != nil {
		go h.cbs.OnAXSetValue(C.GoString(nodeID), C.GoString(value))
	}
}

//export goWinOnClose
func goWinOnClose(ctx C.uintptr_t) {
	h := cgo.Handle(ctx).Value().(*Host)
	if h.cbs.OnClose != nil {
		go h.cbs.OnClose()
	}
}
