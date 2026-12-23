#pragma once

#include <stdint.h>
#include <stdbool.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct {
    const char* id;
    const char* automation_id;
    const char* role;
    const char* label;
    const char* value;
    double norm_x;
    double norm_y;
    double norm_w;
    double norm_h;
    bool enabled;
    bool selected;
} GMWinAXNodeC;

typedef void (*GMWinTapCB)(uintptr_t ctx, double nx, double ny);
typedef void (*GMWinDragCB)(uintptr_t ctx, double sx, double sy, double ex, double ey, int dur_ms);
typedef void (*GMWinScrollCB)(uintptr_t ctx, double nx, double ny, double dx, double dy);
typedef void (*GMWinKeyCB)(uintptr_t ctx, const char* text, const char* key);
typedef void (*GMWinAXPressCB)(uintptr_t ctx, const char* node_id, double nx, double ny);
typedef void (*GMWinAXSetValueCB)(uintptr_t ctx, const char* node_id, const char* value);
typedef void (*GMWinCloseCB)(uintptr_t ctx);

typedef struct {
    uintptr_t ctx;
    GMWinTapCB on_tap;
    GMWinDragCB on_drag;
    GMWinScrollCB on_scroll;
    GMWinKeyCB on_key;
    GMWinAXPressCB on_ax_press;
    GMWinAXSetValueCB on_ax_set_value;
    GMWinCloseCB on_close;
} GMWinCallbacksC;

void* gm_win_create(const char* title, int width, int height, bool activate_on_run, GMWinCallbacksC cbs);
void  gm_win_run(void* handle);
void  gm_win_submit_frame(void* handle, const uint8_t* data, int len, bool is_hevc, bool is_idr, uint32_t pts_us);
void  gm_win_update_ax(void* handle, const GMWinAXNodeC* nodes, int count, double screen_w, double screen_h);
void  gm_win_update_telemetry(void* handle, const char* text);
void  gm_win_close(void* handle);
void  gm_win_destroy(void* handle);

#ifdef __cplusplus
}
#endif
