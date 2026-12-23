import Foundation
import Network

/// Low-overhead UDP packetizer with Interleaved XOR FEC, ChaChaPoly encryption, and PLI feedback receiver.
final class UDPVideoSender {
    private let connection: NWConnection
    private let cipher: GoMirrorCipher
    private let queue = DispatchQueue(label: "com.gomirror.udp.tx", qos: .userInteractive)
    private var frameCounter: UInt32 = 0
    private var packetCounter: UInt32 = 0

    var onPLIRequested: (() -> Void)?
    var onTargetBitrateChanged: ((Int) -> Void)?

    init(host: String, port: Int, secret: String) {
        let nwHost = NWEndpoint.Host(host)
        let nwPort = NWEndpoint.Port(integerLiteral: UInt16(port))
        self.connection = NWConnection(host: nwHost, port: nwPort, using: .udp)
        self.cipher = GoMirrorCipher(secret: secret)
    }

    func start() {
        connection.start(queue: queue)
        receiveFeedbackLoop()
    }

    func stop() {
        connection.cancel()
    }

    func sendFrame(annexB: Data, isHEVC: Bool, isIDR: Bool, ptsUs: UInt32) {
        queue.async { [weak self] in
            self?.sendFrameLocked(annexB: annexB, isHEVC: isHEVC, isIDR: isIDR, ptsUs: ptsUs)
        }
    }

    private func sendFrameLocked(annexB: Data, isHEVC: Bool, isIDR: Bool, ptsUs: UInt32) {
        guard !annexB.isEmpty else { return }
        frameCounter &+= 1
        let fid = frameCounter
        let maxShard = GMConstants.maxPayloadBytes

        var chunks: [Data] = []
        chunks.reserveCapacity((annexB.count + maxShard - 1) / maxShard)
        var offset = 0
        while offset < annexB.count {
            let end = min(offset + maxShard, annexB.count)
            chunks.append(annexB.subdata(in: offset..<end))
            offset = end
        }
        let dCount = chunks.count
        let parity = InterleavedXORFEC.encodeParity(chunks: chunks, shardWidth: 2 + maxShard)
        let pCount = parity.count

        var flags: UInt8 = GMConstants.flagFEC
        if isHEVC { flags |= GMConstants.flagHEVC }
        if isIDR { flags |= GMConstants.flagIDR | GMConstants.flagConfig }

        for i in 0..<(dCount + pCount) {
            let payload = i < dCount ? chunks[i] : parity[i - dCount]
            packetCounter &+= 1
            let pseq = packetCounter

            let hdr = VideoPacketHeader(
                flags: flags,
                frameID: fid,
                packetSeq: pseq,
                fragIdx: UInt16(i),
                dataShards: UInt16(dCount),
                parityShards: UInt16(pCount),
                payloadLen: UInt16(payload.count),
                ptsUs: ptsUs
            ).marshal()

            var datagram = Data()
            datagram.append(hdr)
            if cipher.isEnabled, let sealed = try? cipher.seal(channelID: GMConstants.channelVideo, seq: UInt64(pseq), plaintext: payload, aad: hdr) {
                datagram.append(sealed)
            } else {
                datagram.append(payload)
            }
            connection.send(content: datagram, completion: .idempotent)
        }
    }

    private func receiveFeedbackLoop() {
        connection.receiveMessage { [weak self] content, _, _, error in
            guard let self else { return }
            if let content, !content.isEmpty {
                self.handleFeedbackPacket(content)
            }
            if error == nil {
                self.receiveFeedbackLoop()
            }
        }
    }

    private func handleFeedbackPacket(_ data: Data) {
        let plain: Data
        if cipher.isEnabled {
            guard data.count >= 8 + GMConstants.feedbackPacketSize + 16 else { return }
            let seqData = data.prefix(8)
            let seq = seqData.withUnsafeBytes { UInt64(bigEndian: $0.load(as: UInt64.self)) }
            guard let opened = try? cipher.open(channelID: GMConstants.channelFeedback, seq: seq, ciphertextAndTag: data.dropFirst(8), aad: seqData) else {
                return
            }
            plain = opened
        } else {
            plain = data
        }
        guard let fb = FeedbackPacket.parse(plain) else { return }
        if fb.type == GMConstants.feedbackPLI {
            onPLIRequested?()
        } else if fb.type == GMConstants.feedbackStats && fb.targetBitrateKbps > 0 {
            onTargetBitrateChanged?(Int(fb.targetBitrateKbps))
        }
    }
}
