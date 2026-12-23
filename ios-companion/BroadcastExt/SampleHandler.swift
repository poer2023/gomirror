import ReplayKit
import CoreMedia

class SampleHandler: RPBroadcastSampleHandler {
    private var encoder: VideoEncoder?
    private var sender: UDPVideoSender?

    override func broadcastStarted(withSetupInfo setupInfo: [String: NSObject]?) {
        let cfg = SharedConfig()
        let host = (setupInfo?["host"] as? String) ?? cfg.hostIP
        guard !host.isEmpty else {
            let err = NSError(domain: "GoMirrorBroadcast", code: -1, userInfo: [NSLocalizedFailureReasonErrorKey: "Configure Desktop Host IP in GoMirror app first."])
            finishBroadcastWithError(err)
            return
        }

        let udpSender = UDPVideoSender(host: host, port: cfg.videoPort, secret: cfg.secret)
        let videoEnc = VideoEncoder(useHEVC: cfg.useHEVC, bitrateKbps: cfg.bitrateKbps, maxFPS: cfg.maxFPS)

        videoEnc.onEncodedFrame = { [weak udpSender] annexB, isHEVC, isIDR, ptsUs in
            udpSender?.sendFrame(annexB: annexB, isHEVC: isHEVC, isIDR: isIDR, ptsUs: ptsUs)
        }
        udpSender.onPLIRequested = { [weak videoEnc] in
            videoEnc?.requestIDR()
        }
        udpSender.onTargetBitrateChanged = { [weak videoEnc] kbps in
            videoEnc?.updateBitrate(kbps: kbps)
        }

        udpSender.start()
        self.sender = udpSender
        self.encoder = videoEnc
    }

    override func broadcastFinished() {
        encoder?.invalidate()
        encoder = nil
        sender?.stop()
        sender = nil
    }

    override func processSampleBuffer(_ sampleBuffer: CMSampleBuffer, with sampleBufferType: RPSampleBufferType) {
        switch sampleBufferType {
        case .video:
            encoder?.encode(sampleBuffer: sampleBuffer)
        default:
            break
        }
    }
}
