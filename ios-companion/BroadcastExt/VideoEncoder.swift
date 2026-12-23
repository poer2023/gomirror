import Foundation
import CoreMedia
import CoreVideo
import VideoToolbox

/// Hardware VideoToolbox encoder (HEVC default / H.264 fallback) tuned for sub-10ms capture-to-NALU latency
/// inside the 50 MB ReplayKit Broadcast Extension memory limit.
final class VideoEncoder {
    private var session: VTCompressionSession?
    private var width: Int32 = 0
    private var height: Int32 = 0
    private let useHEVC: Bool
    private var bitrateKbps: Int
    private let maxFPS: Int
    private var forceNextIDR = true
    private let queue = DispatchQueue(label: "com.gomirror.encoder", qos: .userInteractive)

    var onEncodedFrame: ((_ annexB: Data, _ isHEVC: Bool, _ isIDR: Bool, _ ptsUs: UInt32) -> Void)?

    init(useHEVC: Bool, bitrateKbps: Int, maxFPS: Int) {
        self.useHEVC = useHEVC
        self.bitrateKbps = bitrateKbps
        self.maxFPS = max(30, maxFPS)
    }

    deinit {
        invalidate()
    }

    func requestIDR() {
        queue.async { [weak self] in
            self?.forceNextIDR = true
        }
    }

    func updateBitrate(kbps: Int) {
        queue.async { [weak self] in
            guard let self, let s = self.session else { return }
            self.bitrateKbps = max(2000, min(30000, kbps))
            let bps = self.bitrateKbps * 1000
            VTSessionSetProperty(s, key: kVTCompressionPropertyKey_AverageBitRate, value: bps as CFNumber)
        }
    }

    func encode(sampleBuffer: CMSampleBuffer) {
        guard let pixelBuffer = CMSampleBufferGetImageBuffer(sampleBuffer) else { return }
        let pts = CMSampleBufferGetPresentationTimeStamp(sampleBuffer)
        let w = Int32(CVPixelBufferGetWidth(pixelBuffer))
        let h = Int32(CVPixelBufferGetHeight(pixelBuffer))

        queue.async { [weak self] in
            guard let self else { return }
            if self.session == nil || self.width != w || self.height != h {
                self.setupSession(width: w, height: h)
            }
            guard let s = self.session else { return }

            var frameProps: CFDictionary?
            if self.forceNextIDR {
                self.forceNextIDR = false
                frameProps = [kVTEncodeFrameOptionKey_ForceKeyFrame: true] as CFDictionary
            }
            let duration = CMTime(value: 1, timescale: CMTimeScale(self.maxFPS))
            VTCompressionSessionEncodeFrame(
                s,
                imageBuffer: pixelBuffer,
                presentationTimeStamp: pts,
                duration: duration,
                frameProperties: frameProps,
                sourceFrameRefcon: nil,
                infoFlagsOut: nil
            )
        }
    }

    func invalidate() {
        queue.sync {
            if let s = session {
                VTCompressionSessionInvalidate(s)
                session = nil
            }
        }
    }

    private func setupSession(width: Int32, height: Int32) {
        if let s = session {
            VTCompressionSessionInvalidate(s)
            session = nil
        }
        self.width = width
        self.height = height

        let codec: CMVideoCodecType = useHEVC ? kCMVideoCodecType_HEVC : kCMVideoCodecType_H264
        var encoderSpec: [CFString: Any] = [:]
        if #available(iOS 17.4, *) {
            encoderSpec[kVTVideoEncoderSpecification_EnableHardwareAcceleratedVideoEncoder] = true
        }
        var newSession: VTCompressionSession?
        let status = VTCompressionSessionCreate(
            allocator: kCFAllocatorDefault,
            width: width,
            height: height,
            codecType: codec,
            encoderSpecification: encoderSpec.isEmpty ? nil : (encoderSpec as CFDictionary),
            imageBufferAttributes: nil,
            compressedDataAllocator: nil,
            outputCallback: VideoEncoder.compressionCallback,
            refcon: Unmanaged.passUnretained(self).toOpaque(),
            compressionSessionOut: &newSession
        )
        guard status == noErr, let s = newSession else { return }

        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_AllowFrameReordering, value: kCFBooleanFalse)
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_ExpectedFrameRate, value: maxFPS as CFNumber)
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_MaxKeyFrameInterval, value: (maxFPS * 2) as CFNumber)
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_AverageBitRate, value: (bitrateKbps * 1000) as CFNumber)
        if useHEVC {
            VTSessionSetProperty(s, key: kVTCompressionPropertyKey_ProfileLevel, value: kVTProfileLevel_HEVC_Main_AutoLevel)
        } else {
            VTSessionSetProperty(s, key: kVTCompressionPropertyKey_ProfileLevel, value: kVTProfileLevel_H264_High_AutoLevel)
        }
        VTCompressionSessionPrepareToEncodeFrames(s)
        self.session = s
        self.forceNextIDR = true
    }

    private static let compressionCallback: VTCompressionOutputCallback = { refcon, _, status, _, sampleBuffer in
        guard status == noErr, let refcon, let sampleBuffer else { return }
        let encoder = Unmanaged<VideoEncoder>.fromOpaque(refcon).takeUnretainedValue()
        encoder.handleEncodedSample(sampleBuffer)
    }

    private func handleEncodedSample(_ sampleBuffer: CMSampleBuffer) {
        var isIDR = false
        if let attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, createIfNecessary: false) as? [[CFString: Any]],
           let first = attachments.first {
            let notSync = (first[kCMSampleAttachmentKey_NotSync] as? Bool) ?? false
            isIDR = !notSync
        }

        var annexB = Data()
        let startCode = Data([0x00, 0x00, 0x00, 0x01])

        if isIDR, let fmt = CMSampleBufferGetFormatDescription(sampleBuffer) {
            if useHEVC {
                var count = 0
                CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(fmt, parameterSetIndex: 0, parameterSetPointerOut: nil, parameterSetSizeOut: nil, parameterSetCountOut: &count, nalUnitHeaderLengthOut: nil)
                for idx in 0..<count {
                    var ptr: UnsafePointer<UInt8>?
                    var len = 0
                    if CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(fmt, parameterSetIndex: idx, parameterSetPointerOut: &ptr, parameterSetSizeOut: &len, parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil) == noErr,
                       let ptr, len > 0 {
                        annexB.append(startCode)
                        annexB.append(ptr, count: len)
                    }
                }
            } else {
                var count = 0
                CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, parameterSetIndex: 0, parameterSetPointerOut: nil, parameterSetSizeOut: nil, parameterSetCountOut: &count, nalUnitHeaderLengthOut: nil)
                for idx in 0..<count {
                    var ptr: UnsafePointer<UInt8>?
                    var len = 0
                    if CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, parameterSetIndex: idx, parameterSetPointerOut: &ptr, parameterSetSizeOut: &len, parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil) == noErr,
                       let ptr, len > 0 {
                        annexB.append(startCode)
                        annexB.append(ptr, count: len)
                    }
                }
            }
        }

        guard let blockBuf = CMSampleBufferGetDataBuffer(sampleBuffer) else { return }
        var totalLen = 0
        var dataPtr: UnsafeMutablePointer<Int8>?
        guard CMBlockBufferGetDataPointer(blockBuf, atOffset: 0, lengthAtOffsetOut: nil, totalLengthOut: &totalLen, dataPointerOut: &dataPtr) == noErr,
              let dataPtr else { return }

        var offset = 0
        while offset + 4 <= totalLen {
            let b0 = UInt32(UInt8(bitPattern: dataPtr[offset]))
            let b1 = UInt32(UInt8(bitPattern: dataPtr[offset + 1]))
            let b2 = UInt32(UInt8(bitPattern: dataPtr[offset + 2]))
            let b3 = UInt32(UInt8(bitPattern: dataPtr[offset + 3]))
            let naluLen = Int((b0 << 24) | (b1 << 16) | (b2 << 8) | b3)
            offset += 4
            guard offset + naluLen <= totalLen else { break }
            annexB.append(startCode)
            annexB.append(UnsafeRawPointer(dataPtr.advanced(by: offset)).assumingMemoryBound(to: UInt8.self), count: naluLen)
            offset += naluLen
        }

        let pts = CMSampleBufferGetPresentationTimeStamp(sampleBuffer)
        let ptsUs = UInt32(truncatingIfNeeded: Int64(CMTimeGetSeconds(pts) * 1_000_000.0))
        onEncodedFrame?(annexB, useHEVC, isIDR, ptsUs)
    }
}
