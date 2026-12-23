import XCTest
import Network
import UIKit

/// Persistent LAN TCP control & AX sync server run inside XCTest (launched wirelessly via go-ios or Xcode).
/// Advertises `_gomirror._tcp` via Bonjour so GoMirror desktop discovers the iPhone automatically.
final class ControlRunnerTests: XCTestCase {
    private var listener: NWListener?
    private let queue = DispatchQueue(label: "com.gomirror.control.server", qos: .userInteractive)

    func testRunGoMirrorControlServer() throws {
        let cfg = SharedConfig()
        let port = NWEndpoint.Port(integerLiteral: UInt16(cfg.controlPort))
        let tcpOpts = NWProtocolTCP.Options()
        tcpOpts.noDelay = true
        let params = NWParameters(tls: nil, tcp: tcpOpts)

        let listener = try NWListener(using: params, on: port)
        listener.service = NWListener.Service(name: UIDevice.current.name, type: "_gomirror._tcp")
        self.listener = listener

        let cipher = GoMirrorCipher(secret: cfg.secret)
        let extractor = AXTreeExtractor()
        let injector = TouchInjector()

        listener.newConnectionHandler = { conn in
            let session = ControlClientConnection(conn: conn, cipher: cipher, extractor: extractor, injector: injector)
            session.start()
        }
        listener.start(queue: queue)

        // Keep the runner alive until cancelled by desktop/Xcode.
        let keepAlive = expectation(description: "GoMirror ControlRunner running")
        wait(for: [keepAlive], timeout: 60 * 60 * 24 * 7)
    }
}

private final class ControlClientConnection {
    private let conn: NWConnection
    private let cipher: GoMirrorCipher
    private let extractor: AXTreeExtractor
    private let injector: TouchInjector
    private let queue = DispatchQueue(label: "com.gomirror.control.conn", qos: .userInteractive)
    private var txSeq: UInt64 = 0
    private var rxSeq: UInt64 = 0
    private var rxBuffer = Data()
    private var axTimer: DispatchSourceTimer?
    private var lastNodes: [AXNodeMsg] = []

    init(conn: NWConnection, cipher: GoMirrorCipher, extractor: AXTreeExtractor, injector: TouchInjector) {
        self.conn = conn
        self.cipher = cipher
        self.extractor = extractor
        self.injector = injector
    }

    func start() {
        conn.stateUpdateHandler = { [weak self] state in
            guard let self else { return }
            switch state {
            case .ready:
                self.sendHelloAndInitialAX()
                self.startAXPolling()
                self.receiveLoop()
            case .failed, .cancelled:
                self.axTimer?.cancel()
            default:
                break
            }
        }
        conn.start(queue: queue)
    }

    private func sendHelloAndInitialAX() {
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            let bounds = UIScreen.main.bounds
            let hello = HelloMsg(
                deviceName: UIDevice.current.name,
                osVersion: "iOS \(UIDevice.current.systemVersion)",
                screenW: Double(bounds.width),
                screenH: Double(bounds.height),
                scale: Double(UIScreen.main.scale),
                fps: SharedConfig().maxFPS,
                codec: SharedConfig().useHEVC ? "hevc" : "h264"
            )
            let snap = self.extractor.captureFullSnapshot()
            self.lastNodes = snap.nodes
            self.queue.async {
                self.sendFrame(msgType: GMConstants.msgHello, payload: hello)
                self.sendFrame(msgType: GMConstants.msgAXFull, payload: snap)
            }
        }
    }

    private func startAXPolling() {
        let timer = DispatchSource.makeTimerSource(queue: DispatchQueue.main)
        timer.schedule(deadline: .now() + .milliseconds(350), repeating: .milliseconds(350))
        timer.setEventHandler { [weak self] in
            guard let self else { return }
            let snap = self.extractor.captureFullSnapshot()
            if snap.nodes != self.lastNodes {
                self.lastNodes = snap.nodes
                self.queue.async {
                    self.sendFrame(msgType: GMConstants.msgAXFull, payload: snap)
                }
            }
        }
        timer.resume()
        axTimer = timer
    }

    private func sendFrame<T: Encodable>(msgType: UInt8, payload: T) {
        guard let rawJSON = try? JSONEncoder().encode(payload) else { return }
        txSeq &+= 1
        let body: Data
        if cipher.isEnabled, let sealed = try? cipher.seal(channelID: GMConstants.channelControl, seq: txSeq, plaintext: rawJSON, aad: Data([msgType])) {
            body = sealed
        } else {
            body = rawJSON
        }
        let frameLen = UInt32(1 + body.count).bigEndian
        var packet = Data(capacity: 4 + 1 + body.count)
        withUnsafeBytes(of: frameLen) { packet.append(contentsOf: $0) }
        packet.append(msgType)
        packet.append(body)
        conn.send(content: packet, completion: .contentProcessed { _ in })
    }

    private func receiveLoop() {
        conn.receive(minimumIncompleteLength: 1, maximumLength: 65536) { [weak self] data, _, isComplete, error in
            guard let self else { return }
            if let data, !data.isEmpty {
                self.rxBuffer.append(data)
                self.drainFrames()
            }
            if isComplete || error != nil {
                self.axTimer?.cancel()
                self.conn.cancel()
                return
            }
            self.receiveLoop()
        }
    }

    private func drainFrames() {
        while rxBuffer.count >= 4 {
            let frameLen = Int(rxBuffer.prefix(4).withUnsafeBytes { UInt32(bigEndian: $0.load(as: UInt32.self)) })
            guard frameLen > 0, frameLen <= 4 * 1024 * 1024 else {
                conn.cancel()
                return
            }
            guard rxBuffer.count >= 4 + frameLen else { return }
            let frameData = rxBuffer.subdata(in: 4..<(4 + frameLen))
            rxBuffer.removeSubrange(0..<(4 + frameLen))

            let msgType = frameData[0]
            let body = frameData.dropFirst()
            rxSeq &+= 1
            let plain: Data
            if cipher.isEnabled {
                guard let opened = try? cipher.open(channelID: GMConstants.channelControl, seq: rxSeq, ciphertextAndTag: Data(body), aad: Data([msgType])) else {
                    conn.cancel()
                    return
                }
                plain = opened
            } else {
                plain = Data(body)
            }
            handleMessage(msgType: msgType, plain: plain)
        }
    }

    private func handleMessage(msgType: UInt8, plain: Data) {
        if msgType == GMConstants.msgPing {
            if let ping = try? JSONDecoder().decode(PingMsg.self, from: plain) {
                sendFrame(msgType: GMConstants.msgPong, payload: ping)
            }
            return
        }
        if msgType == GMConstants.msgInput, let cmd = try? JSONDecoder().decode(InputCmdMsg.self, from: plain) {
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                let ack = self.injector.execute(cmd)
                let snap = self.extractor.captureFullSnapshot()
                let changed = snap.nodes != self.lastNodes
                if changed {
                    self.lastNodes = snap.nodes
                }
                self.queue.async {
                    self.sendFrame(msgType: GMConstants.msgAck, payload: ack)
                    if changed {
                        self.sendFrame(msgType: GMConstants.msgAXFull, payload: snap)
                    }
                }
            }
        }
    }
}
