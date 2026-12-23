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
} GMAXNodeC;

typedef void (*GMTapCB)(void* ctx, double nx, double ny);
typedef void (*GMDragCB)(void* ctx, double sx, double sy, double ex, double ey, int duration_ms);
typedef void (*GMScrollCB)(void* ctx, double nx, double ny, double dx, double dy);
typedef void (*GMKeyCB)(void* ctx, const char* text, const char* key);
typedef void (*GMAXPressCB)(void* ctx, const char* node_id, double nx, double ny);
typedef void (*GMAXSetValueCB)(void* ctx, const char* node_id, const char* value);
typedef void (*GMCloseCB)(void* ctx);

typedef struct {
    void* ctx;
    GMTapCB on_tap;
    GMDragCB on_drag;
    GMScrollCB on_scroll;
    GMKeyCB on_key;
    GMAXPressCB on_ax_press;
    GMAXSetValueCB on_ax_set_value;
    GMCloseCB on_close;
} GMCallbacksC;

void* gm_darwin_create(const char* title, int width, int height, bool activate_on_run, GMCallbacksC cbs);
void  gm_darwin_run(void* handle);
void  gm_darwin_submit_frame(void* handle, const uint8_t* data, int len, bool is_hevc, bool is_idr, uint32_t pts_us);
void  gm_darwin_update_ax(void* handle, const GMAXNodeC* nodes, int count, double screen_w, double screen_h);
void  gm_darwin_update_telemetry(void* handle, const char* text);
void  gm_darwin_close(void* handle);
void  gm_darwin_destroy(void* handle);

// Hardware VideoToolbox demo encoder (macOS loopback verification).
typedef void (*GMDemoEncodedCB)(void* ctx, const uint8_t* annexb_data, int len, bool is_hevc, bool is_idr, uint32_t pts_us);
void* gm_demo_encoder_create(int width, int height, int fps, bool use_hevc, void* ctx, GMDemoEncodedCB cb);
void  gm_demo_encoder_encode_frame(void* enc, uint32_t frame_num, int wifi_on, int like1_count, int like2_count, const char* message_text, bool force_idr);
void  gm_demo_encoder_destroy(void* enc);

#ifdef __cplusplus
}
#endif
