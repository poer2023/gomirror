#import <Cocoa/Cocoa.h>
#import <AVFoundation/AVFoundation.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreVideo/CoreVideo.h>
#import <QuartzCore/QuartzCore.h>
#import <VideoToolbox/VideoToolbox.h>

#include "darwin_host.h"
#include <algorithm>
#include <cstring>
#include <string>
#include <vector>

namespace {

static const uint8_t kStartCode4[4] = {0x00, 0x00, 0x00, 0x01};

struct NALUView {
    const uint8_t* data;
    size_t len;
    uint8_t headerByte0;
};

// Parses Annex-B byte stream (3-byte or 4-byte start codes) into NALU slices without copying.
static void parseAnnexB(const uint8_t* buf, size_t len, std::vector<NALUView>& out) {
    out.clear();
    size_t i = 0;
    auto findStart = [&](size_t pos, size_t& scLen) -> size_t {
        for (size_t k = pos; k + 3 <= len; ++k) {
            if (buf[k] == 0x00 && buf[k + 1] == 0x00) {
                if (k + 3 < len && buf[k + 2] == 0x00 && buf[k + 3] == 0x01) {
                    scLen = 4;
                    return k;
                }
                if (buf[k + 2] == 0x01) {
                    scLen = 3;
                    return k;
                }
            }
        }
        scLen = 0;
        return len;
    };

    size_t scLen = 0;
    size_t start = findStart(0, scLen);
    while (start < len) {
        size_t naluStart = start + scLen;
        size_t nextScLen = 0;
        size_t next = findStart(naluStart, nextScLen);
        if (next > naluStart) {
            out.push_back(NALUView{buf + naluStart, next - naluStart, buf[naluStart]});
        }
        start = next;
        scLen = nextScLen;
    }
}

static NSAccessibilityRole mapAXRole(const char* role) {
    if (!role) return NSAccessibilityGroupRole;
    if (strcmp(role, "button") == 0) return NSAccessibilityButtonRole;
    if (strcmp(role, "textfield") == 0) return NSAccessibilityTextFieldRole;
    if (strcmp(role, "statictext") == 0) return NSAccessibilityStaticTextRole;
    if (strcmp(role, "checkbox") == 0) return NSAccessibilityCheckBoxRole;
    if (strcmp(role, "slider") == 0) return NSAccessibilitySliderRole;
    if (strcmp(role, "tab") == 0) return NSAccessibilityRadioButtonRole;
    if (strcmp(role, "listitem") == 0) return NSAccessibilityRowRole;
    if (strcmp(role, "scrollarea") == 0) return NSAccessibilityScrollAreaRole;
    if (strcmp(role, "image") == 0) return NSAccessibilityImageRole;
    if (strcmp(role, "link") == 0) return NSAccessibilityLinkRole;
    return NSAccessibilityGroupRole;
}

} // namespace

@class GMMirrorView;

@interface GMAccessibilityElement : NSAccessibilityElement
@property (nonatomic, weak) GMMirrorView* hostView;
@property (nonatomic, copy) NSString* nodeID;
@property (nonatomic, copy) NSString* autoID;
@property (nonatomic, copy) NSString* canonicalRole;
@property (nonatomic, copy) NSString* labelStr;
@property (nonatomic, copy) NSString* valueStr;
@property (nonatomic, assign) double normX;
@property (nonatomic, assign) double normY;
@property (nonatomic, assign) double normW;
@property (nonatomic, assign) double normH;
@property (nonatomic, assign) BOOL nodeEnabled;
@property (nonatomic, assign) BOOL nodeSelected;
@property (nonatomic, assign) GMCallbacksC callbacks;
@end

@interface GMMirrorView : NSView <NSWindowDelegate>
@property (nonatomic, strong) AVSampleBufferDisplayLayer* displayLayer;
@property (nonatomic, strong) NSTextField* statusLabel;
@property (nonatomic, strong) NSArray<GMAccessibilityElement*>* axChildren;
@property (nonatomic, strong) NSMutableDictionary<NSString*, GMAccessibilityElement*>* axCache;
@property (nonatomic, assign) double aspectW;
@property (nonatomic, assign) double aspectH;
@property (nonatomic, assign) GMCallbacksC callbacks;
@property (nonatomic, assign) NSPoint dragStartPoint;
@property (nonatomic, assign) NSTimeInterval dragStartTime;
@property (nonatomic, assign) BOOL dragging;
- (NSRect)computeVideoRect;
- (NSPoint)normalizedPointFromViewPoint:(NSPoint)pt;
@end

@implementation GMAccessibilityElement

- (id)accessibilityParent {
    return self.hostView;
}

- (BOOL)isAccessibilityElement {
    return YES;
}

- (NSAccessibilityRole)accessibilityRole {
    return mapAXRole(self.canonicalRole.UTF8String);
}

- (NSString*)accessibilityIdentifier {
    return self.autoID;
}

- (NSString*)accessibilityTitle {
    return self.labelStr;
}

- (NSString*)accessibilityLabel {
    return self.labelStr;
}

- (id)accessibilityValue {
    if ([self.canonicalRole isEqualToString:@"checkbox"]) {
        BOOL checked = ([self.valueStr isEqualToString:@"1"] || [self.valueStr isEqualToString:@"true"]);
        return @(checked ? 1 : 0);
    }
    if ([self.canonicalRole isEqualToString:@"textfield"] || [self.canonicalRole isEqualToString:@"statictext"]) {
        return self.valueStr.length > 0 ? self.valueStr : self.labelStr;
    }
    return self.valueStr.length > 0 ? self.valueStr : nil;
}

- (BOOL)isAccessibilityEnabled {
    return self.nodeEnabled;
}

- (BOOL)isAccessibilitySelected {
    return self.nodeSelected;
}

- (BOOL)isAccessibilitySelectorAllowed:(SEL)selector {
    if (selector == @selector(setAccessibilityValue:)) {
        return [self.canonicalRole isEqualToString:@"textfield"];
    }
    return [super isAccessibilitySelectorAllowed:selector];
}

- (void)setAccessibilityValue:(id)accessibilityValue {
    if (![self.canonicalRole isEqualToString:@"textfield"]) {
        return;
    }
    NSString* str = @"";
    if ([accessibilityValue isKindOfClass:[NSString class]]) {
        str = (NSString*)accessibilityValue;
    } else if (accessibilityValue != nil) {
        str = [accessibilityValue description];
    }
    self.valueStr = str;
    if (self.callbacks.on_ax_set_value) {
        self.callbacks.on_ax_set_value(self.callbacks.ctx, self.nodeID.UTF8String, str.UTF8String);
    }
}

- (BOOL)accessibilityPerformPress {
    if (self.callbacks.on_ax_press) {
        double cx = self.normX + self.normW * 0.5;
        double cy = self.normY + self.normH * 0.5;
        self.callbacks.on_ax_press(self.callbacks.ctx, self.nodeID.UTF8String, cx, cy);
        return YES;
    }
    return NO;
}

- (NSRect)accessibilityFrame {
    GMMirrorView* v = self.hostView;
    if (!v || !v.window) {
        return NSZeroRect;
    }
    NSRect vr = [v computeVideoRect];
    if (vr.size.width <= 1 || vr.size.height <= 1) {
        vr = v.bounds;
    }
    CGFloat w = std::max<CGFloat>(self.normW * vr.size.width, 4.0);
    CGFloat h = std::max<CGFloat>(self.normH * vr.size.height, 4.0);
    CGFloat x = vr.origin.x + self.normX * vr.size.width;
    // Flip from top-left normalized iOS coordinates to bottom-left Cocoa coordinates.
    CGFloat y = vr.origin.y + (1.0 - (self.normY + self.normH)) * vr.size.height;
    NSRect inView = NSMakeRect(x, y, w, h);
    NSRect inWin = [v convertRect:inView toView:nil];
    return [v.window convertRectToScreen:inWin];
}

@end

@implementation GMMirrorView

- (instancetype)initWithFrame:(NSRect)frameRect {
    self = [super initWithFrame:frameRect];
    if (self) {
        self.wantsLayer = YES;
        self.layer.backgroundColor = [[NSColor colorWithRed:0.06 green:0.07 blue:0.09 alpha:1.0] CGColor];
        self.aspectW = 393.0;
        self.aspectH = 852.0;

        _displayLayer = [[AVSampleBufferDisplayLayer alloc] init];
        _displayLayer.videoGravity = AVLayerVideoGravityResizeAspect;
        _displayLayer.backgroundColor = [[NSColor blackColor] CGColor];
        [self.layer addSublayer:_displayLayer];

        _statusLabel = [[NSTextField alloc] initWithFrame:NSMakeRect(10, 8, frameRect.size.width - 20, 20)];
        _statusLabel.bezeled = NO;
        _statusLabel.drawsBackground = YES;
        _statusLabel.backgroundColor = [NSColor colorWithWhite:0.0 alpha:0.65];
        _statusLabel.textColor = [NSColor colorWithRed:0.45 green:0.95 blue:0.65 alpha:1.0];
        _statusLabel.font = [NSFont monospacedSystemFontOfSize:11 weight:NSFontWeightMedium];
        _statusLabel.editable = NO;
        _statusLabel.selectable = NO;
        _statusLabel.stringValue = @"GoMirror Wireless • Waiting for stream...";
        _statusLabel.autoresizingMask = NSViewWidthSizable | NSViewMaxYMargin;
        [self addSubview:_statusLabel];

        _axChildren = @[];
        _axCache = [NSMutableDictionary dictionary];
    }
    return self;
}

- (void)layout {
    [super layout];
    self.displayLayer.frame = self.bounds;
    self.statusLabel.frame = NSMakeRect(8, 8, std::max<CGFloat>(100, self.bounds.size.width - 16), 20);
}

- (NSRect)computeVideoRect {
    NSRect b = self.bounds;
    if (b.size.width <= 0 || b.size.height <= 0 || self.aspectW <= 0 || self.aspectH <= 0) {
        return b;
    }
    double viewRatio = b.size.width / b.size.height;
    double vidRatio = self.aspectW / self.aspectH;
    if (viewRatio > vidRatio) {
        CGFloat h = b.size.height;
        CGFloat w = h * vidRatio;
        return NSMakeRect((b.size.width - w) * 0.5, 0, w, h);
    } else {
        CGFloat w = b.size.width;
        CGFloat h = w / vidRatio;
        return NSMakeRect(0, (b.size.height - h) * 0.5, w, h);
    }
}

- (NSPoint)normalizedPointFromViewPoint:(NSPoint)pt {
    NSRect vr = [self computeVideoRect];
    if (vr.size.width <= 0 || vr.size.height <= 0) {
        return NSMakePoint(0.5, 0.5);
    }
    double nx = (pt.x - vr.origin.x) / vr.size.width;
    double ny = 1.0 - ((pt.y - vr.origin.y) / vr.size.height);
    nx = std::clamp(nx, 0.0, 1.0);
    ny = std::clamp(ny, 0.0, 1.0);
    return NSMakePoint(nx, ny);
}

- (BOOL)acceptsFirstResponder {
    return YES;
}

- (void)mouseDown:(NSEvent*)event {
    NSPoint pt = [self convertPoint:event.locationInWindow fromView:nil];
    self.dragStartPoint = pt;
    self.dragStartTime = event.timestamp;
    self.dragging = YES;
}

- (void)mouseUp:(NSEvent*)event {
    if (!self.dragging) return;
    self.dragging = NO;
    NSPoint endPt = [self convertPoint:event.locationInWindow fromView:nil];
    double dist = hypot(endPt.x - self.dragStartPoint.x, endPt.y - self.dragStartPoint.y);
    NSPoint startN = [self normalizedPointFromViewPoint:self.dragStartPoint];
    NSPoint endN = [self normalizedPointFromViewPoint:endPt];

    if (dist < 6.0) {
        if (self.callbacks.on_tap) {
            self.callbacks.on_tap(self.callbacks.ctx, endN.x, endN.y);
        }
    } else {
        int durMs = std::max(50, (int)((event.timestamp - self.dragStartTime) * 1000.0));
        if (self.callbacks.on_drag) {
            self.callbacks.on_drag(self.callbacks.ctx, startN.x, startN.y, endN.x, endN.y, durMs);
        }
    }
}

- (void)scrollWheel:(NSEvent*)event {
    NSPoint pt = [self convertPoint:event.locationInWindow fromView:nil];
    NSPoint np = [self normalizedPointFromViewPoint:pt];
    if (self.callbacks.on_scroll) {
        self.callbacks.on_scroll(self.callbacks.ctx, np.x, np.y, event.scrollingDeltaX, event.scrollingDeltaY);
    }
}

- (void)keyDown:(NSEvent*)event {
    if (!self.callbacks.on_key) return;
    NSString* chars = event.characters;
    if (event.keyCode == 36) {
        self.callbacks.on_key(self.callbacks.ctx, "", "enter");
    } else if (event.keyCode == 51) {
        self.callbacks.on_key(self.callbacks.ctx, "", "backspace");
    } else if (event.keyCode == 53) {
        self.callbacks.on_key(self.callbacks.ctx, "", "escape");
    } else if (chars.length > 0) {
        self.callbacks.on_key(self.callbacks.ctx, chars.UTF8String, "");
    }
}

// MARK: - Accessibility Tree Proxy (consumed by agent-desktop)

- (BOOL)isAccessibilityElement {
    return NO;
}

- (NSAccessibilityRole)accessibilityRole {
    return NSAccessibilityGroupRole;
}

- (NSString*)accessibilityLabel {
    return @"iPhone Screen";
}

- (NSArray*)accessibilityChildren {
    return self.axChildren ?: @[];
}

- (NSArray*)accessibilityChildrenInNavigationOrder {
    return self.axChildren ?: @[];
}

- (void)windowWillClose:(NSNotification*)notification {
    if (self.callbacks.on_close) {
        self.callbacks.on_close(self.callbacks.ctx);
    }
    [NSApp stop:nil];
}

@end

struct DarwinHostState {
    NSWindow* window = nil;
    GMMirrorView* view = nil;
    GMCallbacksC callbacks{};
    bool activateOnRun = false;

    // VideoToolbox / AVSampleBufferDisplayLayer format state
    CMVideoFormatDescriptionRef formatDesc = nullptr;
    bool currentIsHEVC = false;
    std::vector<uint8_t> sps;
    std::vector<uint8_t> pps;
    std::vector<uint8_t> vps;
    std::vector<uint8_t> avccScratch;
    std::vector<NALUView> nalusScratch;
};

static void releaseFormatDesc(DarwinHostState* st) {
    if (st->formatDesc) {
        CFRelease(st->formatDesc);
        st->formatDesc = nullptr;
    }
}

static bool rebuildFormatDesc(DarwinHostState* st, bool isHEVC) {
    releaseFormatDesc(st);
    st->currentIsHEVC = isHEVC;
    if (isHEVC) {
        if (st->vps.empty() || st->sps.empty() || st->pps.empty()) return false;
        const uint8_t* ptrs[3] = {st->vps.data(), st->sps.data(), st->pps.data()};
        const size_t sizes[3] = {st->vps.size(), st->sps.size(), st->pps.size()};
        OSStatus err = CMVideoFormatDescriptionCreateFromHEVCParameterSets(
            kCFAllocatorDefault, 3, ptrs, sizes, 4, nullptr, &st->formatDesc);
        return err == noErr && st->formatDesc != nullptr;
    } else {
        if (st->sps.empty() || st->pps.empty()) return false;
        const uint8_t* ptrs[2] = {st->sps.data(), st->pps.data()};
        const size_t sizes[2] = {st->sps.size(), st->pps.size()};
        OSStatus err = CMVideoFormatDescriptionCreateFromH264ParameterSets(
            kCFAllocatorDefault, 2, ptrs, sizes, 4, &st->formatDesc);
        return err == noErr && st->formatDesc != nullptr;
    }
}

void* gm_darwin_create(const char* title, int width, int height, bool activate_on_run, GMCallbacksC cbs) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];

        auto* st = new DarwinHostState();
        st->callbacks = cbs;
        st->activateOnRun = activate_on_run;

        NSRect rect = NSMakeRect(120, 120, width > 0 ? width : 420, height > 0 ? height : 860);
        NSWindowStyleMask style = NSWindowStyleMaskTitled | NSWindowStyleMaskClosable |
                                  NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable;
        NSWindow* win = [[NSWindow alloc] initWithContentRect:rect
                                                  styleMask:style
                                                    backing:NSBackingStoreBuffered
                                                      defer:NO];
        win.title = title ? [NSString stringWithUTF8String:title] : @"GoMirror";
        win.backgroundColor = [NSColor blackColor];
        [win setReleasedWhenClosed:NO];

        GMMirrorView* view = [[GMMirrorView alloc] initWithFrame:win.contentView.bounds];
        view.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
        view.callbacks = cbs;
        win.contentView = view;
        win.delegate = view;

        st->window = win;
        st->view = view;
        return st;
    }
}

void gm_darwin_run(void* handle) {
    if (!handle) return;
    auto* st = static_cast<DarwinHostState*>(handle);
    @autoreleasepool {
        // Headless-safe default: orderFront without stealing foreground focus unless explicitly requested.
        [st->window orderFront:nil];
        if (st->activateOnRun) {
            [NSApp activateIgnoringOtherApps:YES];
        }
        [NSApp run];
    }
}

void gm_darwin_submit_frame(void* handle, const uint8_t* data, int len, bool is_hevc, bool is_idr, uint32_t pts_us) {
    if (!handle || !data || len <= 0) return;
    auto* st = static_cast<DarwinHostState*>(handle);

    // Copy frame data only once into a compact vector for main-thread enqueue to AVSampleBufferDisplayLayer.
    std::vector<uint8_t> copyBuf(data, data + len);
    dispatch_async(dispatch_get_main_queue(), [st, copyBuf = std::move(copyBuf), is_hevc, pts_us]() mutable {
        @autoreleasepool {
            parseAnnexB(copyBuf.data(), copyBuf.size(), st->nalusScratch);
            if (st->nalusScratch.empty()) return;

            bool paramsUpdated = false;
            st->avccScratch.clear();

            for (const auto& nalu : st->nalusScratch) {
                if (is_hevc) {
                    uint8_t naluType = (nalu.headerByte0 >> 1) & 0x3F;
                    if (naluType == 32) { // VPS
                        st->vps.assign(nalu.data, nalu.data + nalu.len);
                        paramsUpdated = true;
                        continue;
                    } else if (naluType == 33) { // SPS
                        st->sps.assign(nalu.data, nalu.data + nalu.len);
                        paramsUpdated = true;
                        continue;
                    } else if (naluType == 34) { // PPS
                        st->pps.assign(nalu.data, nalu.data + nalu.len);
                        paramsUpdated = true;
                        continue;
                    }
                } else {
                    uint8_t naluType = nalu.headerByte0 & 0x1F;
                    if (naluType == 7) { // SPS
                        st->sps.assign(nalu.data, nalu.data + nalu.len);
                        paramsUpdated = true;
                        continue;
                    } else if (naluType == 8) { // PPS
                        st->pps.assign(nalu.data, nalu.data + nalu.len);
                        paramsUpdated = true;
                        continue;
                    }
                }
                uint32_t nLen = (uint32_t)nalu.len;
                uint8_t lenBytes[4] = {
                    (uint8_t)(nLen >> 24),
                    (uint8_t)(nLen >> 16),
                    (uint8_t)(nLen >> 8),
                    (uint8_t)(nLen)
                };
                st->avccScratch.insert(st->avccScratch.end(), lenBytes, lenBytes + 4);
                st->avccScratch.insert(st->avccScratch.end(), nalu.data, nalu.data + nalu.len);
            }

            if (paramsUpdated || !st->formatDesc || st->currentIsHEVC != is_hevc) {
                if (!rebuildFormatDesc(st, is_hevc)) {
                    return;
                }
            }
            if (st->avccScratch.empty() || !st->formatDesc) return;

            if (@available(macOS 14.0, *)) {
                if (st->view.displayLayer.sampleBufferRenderer.status == AVQueuedSampleBufferRenderingStatusFailed) {
                    [st->view.displayLayer.sampleBufferRenderer flush];
                }
            } else {
                #pragma clang diagnostic push
                #pragma clang diagnostic ignored "-Wdeprecated-declarations"
                if (st->view.displayLayer.status == AVQueuedSampleBufferRenderingStatusFailed) {
                    [st->view.displayLayer flush];
                }
                #pragma clang diagnostic pop
            }

            CMBlockBufferRef blockBuf = nullptr;
            OSStatus err = CMBlockBufferCreateWithMemoryBlock(
                kCFAllocatorDefault,
                nullptr,
                st->avccScratch.size(),
                kCFAllocatorDefault,
                nullptr,
                0,
                st->avccScratch.size(),
                0,
                &blockBuf);
            if (err != noErr || !blockBuf) return;

            err = CMBlockBufferReplaceDataBytes(
                st->avccScratch.data(),
                blockBuf,
                0,
                st->avccScratch.size());
            if (err != noErr) {
                CFRelease(blockBuf);
                return;
            }

            CMSampleBufferRef sampleBuf = nullptr;
            CMSampleTimingInfo timing{};
            timing.duration = CMTimeMake(1, 60);
            timing.presentationTimeStamp = CMTimeMake((int64_t)pts_us, 1000000);
            timing.decodeTimeStamp = kCMTimeInvalid;

            size_t sampleSize = st->avccScratch.size();
            err = CMSampleBufferCreateReady(
                kCFAllocatorDefault,
                blockBuf,
                st->formatDesc,
                1,
                1,
                &timing,
                1,
                &sampleSize,
                &sampleBuf);
            CFRelease(blockBuf);
            if (err != noErr || !sampleBuf) return;

            CFArrayRef attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuf, true);
            if (attachments && CFArrayGetCount(attachments) > 0) {
                CFMutableDictionaryRef dict = (CFMutableDictionaryRef)CFArrayGetValueAtIndex(attachments, 0);
                CFDictionarySetValue(dict, kCMSampleAttachmentKey_DisplayImmediately, kCFBooleanTrue);
            }

            if (@available(macOS 14.0, *)) {
                [st->view.displayLayer.sampleBufferRenderer enqueueSampleBuffer:sampleBuf];
            } else {
                #pragma clang diagnostic push
                #pragma clang diagnostic ignored "-Wdeprecated-declarations"
                [st->view.displayLayer enqueueSampleBuffer:sampleBuf];
                #pragma clang diagnostic pop
            }
            CFRelease(sampleBuf);
        }
    });
}

void gm_darwin_update_ax(void* handle, const GMAXNodeC* nodes, int count, double screen_w, double screen_h) {
    if (!handle) return;
    auto* st = static_cast<DarwinHostState*>(handle);

    struct OwnedNode {
        std::string id;
        std::string auto_id;
        std::string role;
        std::string label;
        std::string value;
        double nx, ny, nw, nh;
        bool enabled, selected;
    };
    std::vector<OwnedNode> owned;
    owned.reserve(count > 0 ? count : 0);
    for (int i = 0; i < count; ++i) {
        const auto& n = nodes[i];
        owned.push_back(OwnedNode{
            n.id ? n.id : "",
            n.automation_id ? n.automation_id : "",
            n.role ? n.role : "group",
            n.label ? n.label : "",
            n.value ? n.value : "",
            n.norm_x, n.norm_y, n.norm_w, n.norm_h,
            n.enabled, n.selected
        });
    }

    dispatch_async(dispatch_get_main_queue(), [st, owned = std::move(owned), screen_w, screen_h]() {
        @autoreleasepool {
            if (screen_w > 0 && screen_h > 0) {
                st->view.aspectW = screen_w;
                st->view.aspectH = screen_h;
            }
            NSMutableArray<GMAccessibilityElement*>* arr = [NSMutableArray arrayWithCapacity:owned.size()];
            NSMutableDictionary<NSString*, GMAccessibilityElement*>* nextCache = [NSMutableDictionary dictionaryWithCapacity:owned.size()];
            for (const auto& on : owned) {
                NSString* key = [NSString stringWithUTF8String:on.id.c_str()];
                GMAccessibilityElement* el = st->view.axCache[key];
                if (!el) {
                    el = [[GMAccessibilityElement alloc] init];
                }
                el.hostView = st->view;
                el.nodeID = key;
                el.autoID = [NSString stringWithUTF8String:on.auto_id.c_str()];
                el.canonicalRole = [NSString stringWithUTF8String:on.role.c_str()];
                el.labelStr = [NSString stringWithUTF8String:on.label.c_str()];
                el.valueStr = [NSString stringWithUTF8String:on.value.c_str()];
                el.normX = on.nx;
                el.normY = on.ny;
                el.normW = on.nw;
                el.normH = on.nh;
                el.nodeEnabled = on.enabled;
                el.nodeSelected = on.selected;
                el.callbacks = st->callbacks;
                [arr addObject:el];
                if (key.length > 0) {
                    nextCache[key] = el;
                }
            }
            st->view.axCache = nextCache;
            st->view.axChildren = arr;
            NSAccessibilityPostNotification(st->view, NSAccessibilityLayoutChangedNotification);
        }
    });
}

void gm_darwin_update_telemetry(void* handle, const char* text) {
    if (!handle || !text) return;
    auto* st = static_cast<DarwinHostState*>(handle);
    std::string msg(text);
    dispatch_async(dispatch_get_main_queue(), [st, msg = std::move(msg)]() {
        @autoreleasepool {
            st->view.statusLabel.stringValue = [NSString stringWithUTF8String:msg.c_str()];
        }
    });
}

void gm_darwin_close(void* handle) {
    if (!handle) return;
    auto* st = static_cast<DarwinHostState*>(handle);
    dispatch_async(dispatch_get_main_queue(), [st]() {
        @autoreleasepool {
            [st->window close];
            [NSApp stop:nil];
        }
    });
}

void gm_darwin_destroy(void* handle) {
    if (!handle) return;
    auto* st = static_cast<DarwinHostState*>(handle);
    releaseFormatDesc(st);
    delete st;
}
