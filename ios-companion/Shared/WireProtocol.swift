import Foundation
import CryptoKit

public enum GMConstants {
    public static let videoMagic: UInt16 = 0x474D
    public static let feedbackMagic: UInt16 = 0x4746
    public static let protocolVersion: UInt8 = 1
    public static let videoHeaderSize = 24
    public static let feedbackPacketSize = 16
    public static let maxPayloadBytes = 1350

    public static let flagIDR: UInt8 = 0x01
    public static let flagFEC: UInt8 = 0x02
    public static let flagHEVC: UInt8 = 0x04
    public static let flagConfig: UInt8 = 0x08

    public static let channelVideo: UInt32 = 1
    public static let channelFeedback: UInt32 = 2
    public static let channelControl: UInt32 = 3

    public static let feedbackPLI: UInt8 = 1
    public static let feedbackStats: UInt8 = 2
    public static let feedbackHeartbeat: UInt8 = 3

    public static let msgHello: UInt8 = 0x01
    public static let msgAXFull: UInt8 = 0x02
    public static let msgAXDiff: UInt8 = 0x03
    public static let msgInput: UInt8 = 0x10
    public static let msgAck: UInt8 = 0x11
    public static let msgPing: UInt8 = 0x20
    public static let msgPong: UInt8 = 0x21
}

/// Byte-for-byte compatible with Go `internal/protocol/crypto.go` (`ChaCha20-Poly1305` with SHA256("gomirror-v1:" + secret)).
public final class GoMirrorCipher {
    private let key: SymmetricKey?

    public var isEnabled: Bool { key != nil }

    public init(secret: String) {
        if secret.isEmpty {
            self.key = nil
        } else {
            let material = Data(("gomirror-v1:" + secret).utf8)
            let digest = SHA256.hash(data: material)
            self.key = SymmetricKey(data: digest)
        }
    }

    private func makeNonce(channelID: UInt32, seq: UInt64) throws -> ChaChaPoly.Nonce {
        var bytes = Data(count: 12)
        bytes.withUnsafeMutableBytes { raw in
            guard let base = raw.baseAddress else { return }
            var cBE = channelID.bigEndian
            var sBE = seq.bigEndian
            memcpy(base, &cBE, 4)
            memcpy(base.advanced(by: 4), &sBE, 8)
        }
        return try ChaChaPoly.Nonce(data: bytes)
    }

    public func seal(channelID: UInt32, seq: UInt64, plaintext: Data, aad: Data) throws -> Data {
        guard let key else { return plaintext }
        let nonce = try makeNonce(channelID: channelID, seq: seq)
        let sealed = try ChaChaPoly.seal(plaintext, using: key, nonce: nonce, authenticating: aad)
        var out = Data(capacity: sealed.ciphertext.count + 16)
        out.append(sealed.ciphertext)
        out.append(sealed.tag)
        return out
    }

    public func open(channelID: UInt32, seq: UInt64, ciphertextAndTag: Data, aad: Data) throws -> Data {
        guard let key else { return ciphertextAndTag }
        guard ciphertextAndTag.count >= 16 else {
            throw NSError(domain: "GoMirrorCipher", code: -1, userInfo: [NSLocalizedDescriptionKey: "short ciphertext"])
        }
        let split = ciphertextAndTag.count - 16
        let ct = ciphertextAndTag.prefix(split)
        let tag = ciphertextAndTag.suffix(16)
        let nonce = try makeNonce(channelID: channelID, seq: seq)
        let box = try ChaChaPoly.SealedBox(nonce: nonce, ciphertext: ct, tag: tag)
        return try ChaChaPoly.open(box, using: key, authenticating: aad)
    }
}

public struct VideoPacketHeader {
    public var flags: UInt8
    public var reserved: UInt8 = 0
    public var frameID: UInt32
    public var packetSeq: UInt32
    public var fragIdx: UInt16
    public var dataShards: UInt16
    public var parityShards: UInt16
    public var payloadLen: UInt16
    public var ptsUs: UInt32

    public func marshal() -> Data {
        var data = Data(count: GMConstants.videoHeaderSize)
        data.withUnsafeMutableBytes { raw in
            guard let p = raw.baseAddress else { return }
            var magic = GMConstants.videoMagic.bigEndian
            memcpy(p, &magic, 2)
            p.storeBytes(of: ((GMConstants.protocolVersion & 0x0F) << 4) | (flags & 0x0F), toByteOffset: 2, as: UInt8.self)
            p.storeBytes(of: reserved, toByteOffset: 3, as: UInt8.self)
            var fid = frameID.bigEndian
            var pseq = packetSeq.bigEndian
            var fidx = fragIdx.bigEndian
            var dsh = dataShards.bigEndian
            var psh = parityShards.bigEndian
            var plen = payloadLen.bigEndian
            var pts = ptsUs.bigEndian
            memcpy(p.advanced(by: 4), &fid, 4)
            memcpy(p.advanced(by: 8), &pseq, 4)
            memcpy(p.advanced(by: 12), &fidx, 2)
            memcpy(p.advanced(by: 14), &dsh, 2)
            memcpy(p.advanced(by: 16), &psh, 2)
            memcpy(p.advanced(by: 18), &plen, 2)
            memcpy(p.advanced(by: 20), &pts, 4)
        }
        return data
    }
}

public struct FeedbackPacket {
    public let type: UInt8
    public let lastFrameID: UInt32
    public let lossRateBPS: UInt16
    public let targetBitrateKbps: UInt16
    public let rttUs: UInt32

    public static func parse(_ data: Data) -> FeedbackPacket? {
        guard data.count >= GMConstants.feedbackPacketSize else { return nil }
        return data.withUnsafeBytes { raw -> FeedbackPacket? in
            guard let p = raw.baseAddress else { return nil }
            let magic = UInt16(bigEndian: p.load(fromByteOffset: 0, as: UInt16.self))
            guard magic == GMConstants.feedbackMagic else { return nil }
            let type = p.load(fromByteOffset: 2, as: UInt8.self)
            let lastFrameID = UInt32(bigEndian: p.load(fromByteOffset: 4, as: UInt32.self))
            let lossBPS = UInt16(bigEndian: p.load(fromByteOffset: 8, as: UInt16.self))
            let targetKbps = UInt16(bigEndian: p.load(fromByteOffset: 10, as: UInt16.self))
            let rttUs = UInt32(bigEndian: p.load(fromByteOffset: 12, as: UInt32.self))
            return FeedbackPacket(type: type, lastFrameID: lastFrameID, lossRateBPS: lossBPS, targetBitrateKbps: targetKbps, rttUs: rttUs)
        }
    }
}

/// Byte-for-byte compatible with Go `internal/fec/xor.go` Interleaved Striped XOR FEC.
public enum InterleavedXORFEC {
    public static func parityCount(dataShards: Int) -> Int {
        guard dataShards > 0 else { return 0 }
        let p = (dataShards * 15 + 99) / 100
        return min(4, max(1, p))
    }

    public static func encodeParity(chunks: [Data], shardWidth: Int) -> [Data] {
        let d = chunks.count
        let pCount = parityCount(dataShards: d)
        guard d > 0, pCount > 0 else { return [] }

        var parity = (0..<pCount).map { _ in Data(count: shardWidth) }
        var wrapped = Data(count: shardWidth)

        for i in 0..<d {
            let chunk = chunks[i]
            wrapped.resetBytes(in: 0..<shardWidth)
            wrapped.withUnsafeMutableBytes { wRaw in
                guard let wp = wRaw.baseAddress else { return }
                var lenBE = UInt16(chunk.count).bigEndian
                memcpy(wp, &lenBE, 2)
                chunk.withUnsafeBytes { cRaw in
                    if let cp = cRaw.baseAddress, chunk.count > 0 {
                        memcpy(wp.advanced(by: 2), cp, min(chunk.count, shardWidth - 2))
                    }
                }
            }
            let stripe = i % pCount
            parity[stripe].withUnsafeMutableBytes { pRaw in
                wrapped.withUnsafeBytes { wRaw in
                    guard let pp = pRaw.bindMemory(to: UInt8.self).baseAddress,
                          let wp = wRaw.bindMemory(to: UInt8.self).baseAddress else { return }
                    for idx in 0..<shardWidth {
                        pp[idx] ^= wp[idx]
                    }
                }
            }
        }
        return parity
    }
}

// MARK: - Control JSON structs matching Go `internal/protocol/control.go`

public struct HelloMsg: Codable {
    public let deviceName: String
    public let osVersion: String
    public let screenW: Double
    public let screenH: Double
    public let scale: Double
    public let fps: Int
    public let codec: String

    enum CodingKeys: String, CodingKey {
        case deviceName = "device_name"
        case osVersion = "os_version"
        case screenW = "screen_w"
        case screenH = "screen_h"
        case scale
        case fps
        case codec
    }
}

public struct AXNodeMsg: Codable, Equatable {
    public let id: String
    public let parentID: String?
    public let role: String
    public let label: String?
    public let value: String?
    public let identifier: String?
    public let x: Double
    public let y: Double
    public let w: Double
    public let h: Double
    public let enabled: Bool
    public let selected: Bool?
    public let actions: [String]?

    enum CodingKeys: String, CodingKey {
        case id
        case parentID = "parent_id"
        case role, label, value, identifier, x, y, w, h, enabled, selected, actions
    }
}

public struct AXFullMsg: Codable {
    public let revision: UInt64
    public let screenW: Double
    public let screenH: Double
    public let appName: String?
    public let bundleID: String?
    public let nodes: [AXNodeMsg]

    enum CodingKeys: String, CodingKey {
        case revision
        case screenW = "screen_w"
        case screenH = "screen_h"
        case appName = "app_name"
        case bundleID = "bundle_id"
        case nodes
    }
}

public struct InputCmdMsg: Codable {
    public let cmdID: UInt64
    public let type: String
    public let nodeID: String?
    public let normX: Double?
    public let normY: Double?
    public let endNormX: Double?
    public let endNormY: Double?
    public let deltaX: Double?
    public let deltaY: Double?
    public let durationMs: Int?
    public let text: String?
    public let key: String?

    enum CodingKeys: String, CodingKey {
        case cmdID = "cmd_id"
        case type
        case nodeID = "node_id"
        case normX = "norm_x"
        case normY = "norm_y"
        case endNormX = "end_norm_x"
        case endNormY = "end_norm_y"
        case deltaX = "delta_x"
        case deltaY = "delta_y"
        case durationMs = "duration_ms"
        case text, key
    }
}

public struct AckMsg: Codable {
    public let cmdID: UInt64
    public let ok: Bool
    public let error: String?
    public let latencyUs: UInt64?

    enum CodingKeys: String, CodingKey {
        case cmdID = "cmd_id"
        case ok, error
        case latencyUs = "latency_us"
    }
}

public struct PingMsg: Codable {
    public let seq: UInt64
    public let timestampUs: Int64

    enum CodingKeys: String, CodingKey {
        case seq
        case timestampUs = "timestamp_us"
    }
}
