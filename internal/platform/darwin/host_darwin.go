//go:build darwin

package darwin

/*
#cgo darwin CFLAGS: -fobjc-arc
#cgo darwin CXXFLAGS: -x objective-c++ -std=c++17 -fobjc-arc
#cgo darwin LDFLAGS: -framework Cocoa -framework AppKit -framework AVFoundation -framework QuartzCore -framework CoreMedia -framework CoreVideo -framework VideoToolbox -framework CoreGraphics

#include "darwin_host.h"
#include <stdlib.h>

#ifdef __cplusplus
extern "C" {
#endif
void goDarwinOnTap(uintptr_t ctx, double nx, double ny);
void goDarwinOnDrag(uintptr_t ctx, double sx, double sy, double ex, double ey, int durMs);
void goDarwinOnScroll(uintptr_t ctx, double nx, double ny, double dx, double dy);
void goDarwinOnKey(uintptr_t ctx, char* text, char* key);
void goDarwinOnAXPress(uintptr_t ctx, char* nodeID, double nx, double ny);
void goDarwinOnAXSetValue(uintptr_t ctx, char* nodeID, char* value);
void goDarwinOnClose(uintptr_t ctx);
void goDemoEncoderFrame(uintptr_t ctx, void* data, int len, bool isHEVC, bool isIDR, uint32_t ptsUs);
#ifdef __cplusplus
}
#endif

static void bridgeOnTap(void* ctx, double nx, double ny) {
    goDarwinOnTap((uintptr_t)ctx, nx, ny);
}
static void bridgeOnDrag(void* ctx, double sx, double sy, double ex, double ey, int durMs) {
    goDarwinOnDrag((uintptr_t)ctx, sx, sy, ex, ey, durMs);
}
static void bridgeOnScroll(void* ctx, double nx, double ny, double dx, double dy) {
    goDarwinOnScroll((uintptr_t)ctx, nx, ny, dx, dy);
}
static void bridgeOnKey(void* ctx, const char* text, const char* key) {
    goDarwinOnKey((uintptr_t)ctx, (char*)text, (char*)key);
}
static void bridgeOnAXPress(void* ctx, const char* nodeID, double nx, double ny) {
    goDarwinOnAXPress((uintptr_t)ctx, (char*)nodeID, nx, ny);
}
static void bridgeOnAXSetValue(void* ctx, const char* nodeID, const char* value) {
    goDarwinOnAXSetValue((uintptr_t)ctx, (char*)nodeID, (char*)value);
}
static void bridgeOnClose(void* ctx) {
    goDarwinOnClose((uintptr_t)ctx);
}
static void bridgeDemoFrame(void* ctx, const uint8_t* data, int len, bool isHEVC, bool isIDR, uint32_t ptsUs) {
    goDemoEncoderFrame((uintptr_t)ctx, (void*)data, len, isHEVC, isIDR, ptsUs);
}

static GMCallbacksC makeGoDarwinCallbacks(uintptr_t ctx) {
    GMCallbacksC c;
    c.ctx = (void*)ctx;
    c.on_tap = bridgeOnTap;
    c.on_drag = bridgeOnDrag;
    c.on_scroll = bridgeOnScroll;
    c.on_key = bridgeOnKey;
    c.on_ax_press = bridgeOnAXPress;
    c.on_ax_set_value = bridgeOnAXSetValue;
    c.on_close = bridgeOnClose;
    return c;
}

static void* createDemoEncoderBridge(int w, int h, int fps, bool hevc, uintptr_t ctx) {
    return gm_demo_encoder_create(w, h, fps, hevc, (void*)ctx, bridgeDemoFrame);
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

// Host implements platform.Host on macOS using VideoToolbox + AVSampleBufferDisplayLayer + NSAccessibilityElement.
type Host struct {
	mu     sync.Mutex
	ptr    unsafe.Pointer
	handle cgo.Handle
	cbs    platform.Callbacks
}

// NewHost initializes the Cocoa window and accessibility host.
func NewHost(cfg platform.HostConfig, cbs platform.Callbacks) *Host {
	h := &Host{cbs: cbs}
	h.handle = cgo.NewHandle(h)
	cTitle := C.CString(cfg.Title)
	defer C.free(unsafe.Pointer(cTitle))

	cbStruct := C.makeGoDarwinCallbacks(C.uintptr_t(h.handle))
	h.ptr = C.gm_darwin_create(cTitle, C.int(cfg.Width), C.int(cfg.Height), C.bool(cfg.ActivateOnRun), cbStruct)
	return h
}

func (h *Host) Run() error {
	C.gm_darwin_run(h.ptr)
	return nil
}

func (h *Host) SubmitVideoFrame(payload []byte, isHEVC, isIDR bool, ptsUs uint32) {
	if len(payload) == 0 || h.ptr == nil {
		return
	}
	C.gm_darwin_submit_frame(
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
		C.gm_darwin_update_ax(h.ptr, nil, 0, C.double(snap.ScreenW), C.double(snap.ScreenH))
		return
	}
	cNodes := make([]C.GMAXNodeC, n)
	cStrings := make([]unsafe.Pointer, 0, n*5)
	allocStr := func(s string) *C.char {
		cs := C.CString(s)
		cStrings = append(cStrings, unsafe.Pointer(cs))
		return cs
	}
	for i, node := range snap.Nodes {
		cNodes[i] = C.GMAXNodeC{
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
	C.gm_darwin_update_ax(
		h.ptr,
		(*C.GMAXNodeC)(unsafe.Pointer(&cNodes[0])),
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
	C.gm_darwin_update_telemetry(h.ptr, cs)
}

func (h *Host) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ptr != nil {
		C.gm_darwin_close(h.ptr)
	}
}

func (h *Host) Destroy() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ptr != nil {
		C.gm_darwin_destroy(h.ptr)
		h.ptr = nil
		h.handle.Delete()
	}
}

//export goDarwinOnTap
func goDarwinOnTap(ctx C.uintptr_t, nx, ny C.double) {
	h := cgo.Handle(ctx).Value().(*Host)
	if h.cbs.OnTap != nil {
		go h.cbs.OnTap(float64(nx), float64(ny))
	}
}

//export goDarwinOnDrag
func goDarwinOnDrag(ctx C.uintptr_t, sx, sy, ex, ey C.double, durMs C.int) {
	h := cgo.Handle(ctx).Value().(*Host)
	if h.cbs.OnDrag != nil {
		go h.cbs.OnDrag(float64(sx), float64(sy), float64(ex), float64(ey), int(durMs))
	}
}

//export goDarwinOnScroll
func goDarwinOnScroll(ctx C.uintptr_t, nx, ny, dx, dy C.double) {
	h := cgo.Handle(ctx).Value().(*Host)
	if h.cbs.OnScroll != nil {
		go h.cbs.OnScroll(float64(nx), float64(ny), float64(dx), float64(dy))
	}
}

//export goDarwinOnKey
func goDarwinOnKey(ctx C.uintptr_t, text, key *C.char) {
	h := cgo.Handle(ctx).Value().(*Host)
	if h.cbs.OnKey != nil {
		go h.cbs.OnKey(C.GoString(text), C.GoString(key))
	}
}

//export goDarwinOnAXPress
func goDarwinOnAXPress(ctx C.uintptr_t, nodeID *C.char, nx, ny C.double) {
	h := cgo.Handle(ctx).Value().(*Host)
	if h.cbs.OnAXPress != nil {
		go h.cbs.OnAXPress(C.GoString(nodeID), float64(nx), float64(ny))
	}
}

//export goDarwinOnAXSetValue
func goDarwinOnAXSetValue(ctx C.uintptr_t, nodeID, value *C.char) {
	h := cgo.Handle(ctx).Value().(*Host)
	if h.cbs.OnAXSetValue != nil {
		go h.cbs.OnAXSetValue(C.GoString(nodeID), C.GoString(value))
	}
}

//export goDarwinOnClose
func goDarwinOnClose(ctx C.uintptr_t) {
	h := cgo.Handle(ctx).Value().(*Host)
	if h.cbs.OnClose != nil {
		go h.cbs.OnClose()
	}
}

// DemoEncoder wraps hardware VideoToolbox compression on macOS for realistic loopback testing.
type DemoEncoder struct {
	ptr    unsafe.Pointer
	handle cgo.Handle
	onNALU func(data []byte, isHEVC, isIDR bool, ptsUs uint32)
}

func NewDemoEncoder(w, h, fps int, useHEVC bool, onNALU func([]byte, bool, bool, uint32)) *DemoEncoder {
	de := &DemoEncoder{onNALU: onNALU}
	de.handle = cgo.NewHandle(de)
	de.ptr = C.createDemoEncoderBridge(C.int(w), C.int(h), C.int(fps), C.bool(useHEVC), C.uintptr_t(de.handle))
	return de
}

func (d *DemoEncoder) EncodeFrame(frameNum uint32, wifiOn bool, like1, like2 int, msg string, forceIDR bool) {
	if d == nil || d.ptr == nil {
		return
	}
	wOn := 0
	if wifiOn {
		wOn = 1
	}
	cs := C.CString(msg)
	defer C.free(unsafe.Pointer(cs))
	C.gm_demo_encoder_encode_frame(d.ptr, C.uint32_t(frameNum), C.int(wOn), C.int(like1), C.int(like2), cs, C.bool(forceIDR))
}

func (d *DemoEncoder) Close() {
	if d != nil && d.ptr != nil {
		C.gm_demo_encoder_destroy(d.ptr)
		d.ptr = nil
		d.handle.Delete()
	}
}

//export goDemoEncoderFrame
func goDemoEncoderFrame(ctx C.uintptr_t, data unsafe.Pointer, length C.int, isHEVC, isIDR C.bool, ptsUs C.uint32_t) {
	de := cgo.Handle(ctx).Value().(*DemoEncoder)
	if de.onNALU != nil && length > 0 {
		buf := C.GoBytes(data, length)
		de.onNALU(buf, bool(isHEVC), bool(isIDR), uint32(ptsUs))
	}
}
