#include "darwin_host.h"

#import <CoreFoundation/CoreFoundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreVideo/CoreVideo.h>
#import <VideoToolbox/VideoToolbox.h>

#include <cstdio>
#include <cstring>
#include <vector>

struct DemoEncoderState {
    VTCompressionSessionRef session = nullptr;
    int width = 390;
    int height = 844;
    int fps = 60;
    bool useHEVC = false;
    void* ctx = nullptr;
    GMDemoEncodedCB cb = nullptr;
};

static void demoOutputCallback(
    void* outputCallbackRefCon,
    void* sourceFrameRefCon,
    OSStatus status,
    VTEncodeInfoFlags infoFlags,
    CMSampleBufferRef sampleBuffer) {
    (void)sourceFrameRefCon;
    (void)infoFlags;
    if (status != noErr || !sampleBuffer) return;

    auto* st = static_cast<DemoEncoderState*>(outputCallbackRefCon);
    if (!st || !st->cb) return;

    bool isIDR = false;
    CFArrayRef attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, false);
    if (attachments && CFArrayGetCount(attachments) > 0) {
        CFDictionaryRef dict = (CFDictionaryRef)CFArrayGetValueAtIndex(attachments, 0);
        isIDR = !CFDictionaryContainsKey(dict, kCMSampleAttachmentKey_NotSync);
    }

    std::vector<uint8_t> annexB;
    annexB.reserve(64 * 1024);
    static const uint8_t sc[4] = {0x00, 0x00, 0x00, 0x01};

    if (isIDR) {
        CMFormatDescriptionRef fmt = CMSampleBufferGetFormatDescription(sampleBuffer);
        if (fmt) {
            if (st->useHEVC) {
                size_t count = 0;
                CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(fmt, 0, nullptr, nullptr, &count, nullptr);
                for (size_t i = 0; i < count; ++i) {
                    const uint8_t* ps = nullptr;
                    size_t psLen = 0;
                    if (CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(fmt, i, &ps, &psLen, nullptr, nullptr) == noErr && ps) {
                        annexB.insert(annexB.end(), sc, sc + 4);
                        annexB.insert(annexB.end(), ps, ps + psLen);
                    }
                }
            } else {
                size_t count = 0;
                CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, 0, nullptr, nullptr, &count, nullptr);
                for (size_t i = 0; i < count; ++i) {
                    const uint8_t* ps = nullptr;
                    size_t psLen = 0;
                    if (CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, i, &ps, &psLen, nullptr, nullptr) == noErr && ps) {
                        annexB.insert(annexB.end(), sc, sc + 4);
                        annexB.insert(annexB.end(), ps, ps + psLen);
                    }
                }
            }
        }
    }

    CMBlockBufferRef dataBuf = CMSampleBufferGetDataBuffer(sampleBuffer);
    if (!dataBuf) return;

    size_t totalLen = 0;
    char* dataPtr = nullptr;
    if (CMBlockBufferGetDataPointer(dataBuf, 0, nullptr, &totalLen, &dataPtr) != noErr || !dataPtr) {
        return;
    }

    size_t offset = 0;
    while (offset + 4 <= totalLen) {
        uint32_t naluLen = ((uint8_t)dataPtr[offset] << 24) |
                           ((uint8_t)dataPtr[offset + 1] << 16) |
                           ((uint8_t)dataPtr[offset + 2] << 8) |
                           ((uint8_t)dataPtr[offset + 3]);
        offset += 4;
        if (offset + naluLen > totalLen) break;
        annexB.insert(annexB.end(), sc, sc + 4);
        annexB.insert(annexB.end(), (const uint8_t*)dataPtr + offset, (const uint8_t*)dataPtr + offset + naluLen);
        offset += naluLen;
    }

    CMTime pts = CMSampleBufferGetPresentationTimeStamp(sampleBuffer);
    uint32_t ptsUs = (uint32_t)(CMTimeGetSeconds(pts) * 1000000.0);
    st->cb(st->ctx, annexB.data(), (int)annexB.size(), st->useHEVC, isIDR, ptsUs);
}

void* gm_demo_encoder_create(int width, int height, int fps, bool use_hevc, void* ctx, GMDemoEncodedCB cb) {
    auto* st = new DemoEncoderState();
    st->width = width > 0 ? width : 390;
    st->height = height > 0 ? height : 844;
    st->fps = fps > 0 ? fps : 60;
    st->useHEVC = use_hevc;
    st->ctx = ctx;
    st->cb = cb;

    CMVideoCodecType codec = use_hevc ? kCMVideoCodecType_HEVC : kCMVideoCodecType_H264;
    OSStatus err = VTCompressionSessionCreate(
        kCFAllocatorDefault,
        st->width,
        st->height,
        codec,
        nullptr,
        nullptr,
        nullptr,
        demoOutputCallback,
        st,
        &st->session);
    if (err != noErr || !st->session) {
        delete st;
        return nullptr;
    }

    VTSessionSetProperty(st->session, kVTCompressionPropertyKey_RealTime, kCFBooleanTrue);
    VTSessionSetProperty(st->session, kVTCompressionPropertyKey_AllowFrameReordering, kCFBooleanFalse);
    int maxInterval = st->fps;
    CFNumberRef maxIntervalRef = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &maxInterval);
    VTSessionSetProperty(st->session, kVTCompressionPropertyKey_MaxKeyFrameInterval, maxIntervalRef);
    CFRelease(maxIntervalRef);

    int bitrate = 6000000;
    CFNumberRef brRef = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &bitrate);
    VTSessionSetProperty(st->session, kVTCompressionPropertyKey_AverageBitRate, brRef);
    CFRelease(brRef);

    VTCompressionSessionPrepareToEncodeFrames(st->session);
    return st;
}

void gm_demo_encoder_encode_frame(
    void* enc,
    uint32_t frame_num,
    int wifi_on,
    int like1_count,
    int like2_count,
    const char* message_text,
    bool force_idr) {
    if (!enc) return;
    auto* st = static_cast<DemoEncoderState*>(enc);
    if (!st->session) return;

    CVPixelBufferRef pb = nullptr;
    NSDictionary* attrs = @{
        (id)kCVPixelBufferCGImageCompatibilityKey : @YES,
        (id)kCVPixelBufferCGBitmapContextCompatibilityKey : @YES,
        (id)kCVPixelBufferIOSurfacePropertiesKey : @{}
    };
    if (CVPixelBufferCreate(kCFAllocatorDefault, st->width, st->height, kCVPixelFormatType_32BGRA, (__bridge CFDictionaryRef)attrs, &pb) != kCVReturnSuccess || !pb) {
        return;
    }

    CVPixelBufferLockBaseAddress(pb, 0);
    void* base = CVPixelBufferGetBaseAddress(pb);
    size_t stride = CVPixelBufferGetBytesPerRow(pb);
    CGColorSpaceRef cs = CGColorSpaceCreateDeviceRGB();
    CGContextRef cg = CGBitmapContextCreate(base, st->width, st->height, 8, stride, cs, kCGBitmapByteOrder32Little | kCGImageAlphaPremultipliedFirst);

    if (cg) {
        // Flip CGContext so coordinates match top-left iOS layout.
        CGContextTranslateCTM(cg, 0, st->height);
        CGContextScaleCTM(cg, 1.0, -1.0);

        // Background gradient-like clean dark canvas
        CGContextSetRGBFillColor(cg, 0.08, 0.09, 0.13, 1.0);
        CGContextFillRect(cg, CGRectMake(0, 0, st->width, st->height));

        // Animated progress bar at top showing 60fps smoothness
        double barX = ((frame_num * 6) % (st->width - 80));
        CGContextSetRGBFillColor(cg, 0.20, 0.78, 0.98, 1.0);
        CGContextFillRect(cg, CGRectMake(barX, 44, 80, 6));

        // Wi-Fi card
        CGContextSetRGBFillColor(cg, wifi_on ? 0.15 : 0.22, wifi_on ? 0.55 : 0.22, wifi_on ? 0.30 : 0.28, 1.0);
        CGContextFillRect(cg, CGRectMake(24, 110, 342, 64));

        // Message field box
        CGContextSetRGBFillColor(cg, 0.16, 0.18, 0.24, 1.0);
        CGContextFillRect(cg, CGRectMake(24, 210, 250, 48));

        // Send button
        CGContextSetRGBFillColor(cg, 0.10, 0.48, 0.96, 1.0);
        CGContextFillRect(cg, CGRectMake(284, 210, 82, 48));

        // Twin Like buttons
        CGContextSetRGBFillColor(cg, 0.90, 0.28, 0.42, 1.0);
        CGContextFillRect(cg, CGRectMake(24, 300, 160, 52));
        CGContextFillRect(cg, CGRectMake(206, 300, 160, 52));

        // Subtle live frame pulse indicator
        double pulse = (frame_num % 60) / 60.0;
        CGContextSetRGBFillColor(cg, 0.3, 0.95, 0.5, 0.4 + 0.6 * pulse);
        CGContextFillEllipseInRect(cg, CGRectMake(st->width - 36, 14, 16, 16));

        (void)like1_count;
        (void)like2_count;
        (void)message_text;
        CGContextRelease(cg);
    }
    CGColorSpaceRelease(cs);
    CVPixelBufferUnlockBaseAddress(pb, 0);

    CMTime pts = CMTimeMake((int64_t)frame_num * 1000000 / st->fps, 1000000);
    CMTime dur = CMTimeMake(1, st->fps);
    NSDictionary* frameProps = force_idr ? @{(__bridge NSString*)kVTEncodeFrameOptionKey_ForceKeyFrame : @YES} : nil;

    VTCompressionSessionEncodeFrame(
        st->session,
        pb,
        pts,
        dur,
        (__bridge CFDictionaryRef)frameProps,
        nullptr,
        nullptr);
    CVPixelBufferRelease(pb);
}

void gm_demo_encoder_destroy(void* enc) {
    if (!enc) return;
    auto* st = static_cast<DemoEncoderState*>(enc);
    if (st->session) {
        VTCompressionSessionCompleteFrames(st->session, kCMTimeInvalid);
        VTCompressionSessionInvalidate(st->session);
        CFRelease(st->session);
        st->session = nullptr;
    }
    delete st;
}
