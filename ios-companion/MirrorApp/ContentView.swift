import SwiftUI
import ReplayKit

struct ContentView: View {
    private let cfg = SharedConfig()

    @State private var hostIP: String = ""
    @State private var videoPort: String = "5000"
    @State private var controlPort: String = "5001"
    @State private var secret: String = "gomirror-dev-key"
    @State private var bitrateKbps: Double = 12000
    @State private var maxFPS: Int = 60
    @State private var useHEVC: Bool = true
    @State private var savedBanner: Bool = false

    var body: some View {
        NavigationView {
            Form {
                Section(header: Text("Desktop Receiver (Wi-Fi / Tailscale)")) {
                    TextField("Desktop Host IP (e.g. 192.168.1.50)", text: $hostIP)
                        .keyboardType(.decimalPad)
                        .autocapitalization(.none)
                    TextField("UDP Video Port", text: $videoPort)
                        .keyboardType(.numberPad)
                    TextField("Control Runner Port", text: $controlPort)
                        .keyboardType(.numberPad)
                    SecureField("Pairing Secret", text: $secret)
                }

                Section(header: Text("Low-Latency Video Profile")) {
                    Toggle("Use HEVC (H.265) Hardware Encode", isOn: $useHEVC)
                    Picker("Target FPS", selection: $maxFPS) {
                        Text("60 FPS").tag(60)
                        Text("120 FPS (ProMotion)").tag(120)
                    }
                    VStack(alignment: .leading) {
                        Text("Target Bitrate: \(Int(bitrateKbps / 1000)) Mbps")
                        Slider(value: $bitrateKbps, in: 4000...24000, step: 1000)
                    }
                }

                Section {
                    Button("Save Wireless Configuration") {
                        saveConfig()
                    }
                    if savedBanner {
                        Text("Saved to App Group (\(SharedConfig.appGroupID))")
                            .font(.footnote)
                            .foregroundColor(.green)
                    }
                }

                Section(header: Text("Start Wireless Mirroring")) {
                    HStack {
                        Spacer()
                        BroadcastPickerRepresentable(preferredExtension: "com.gomirror.MirrorApp.Broadcast")
                            .frame(width: 64, height: 64)
                        Spacer()
                    }
                    Text("Tap the broadcast icon above to stream the system screen over low-latency UDP + FEC.")
                        .font(.footnote)
                        .foregroundColor(.secondary)
                }
            }
            .navigationTitle("GoMirror Wireless")
            .onAppear(perform: loadConfig)
        }
    }

    private func loadConfig() {
        hostIP = cfg.hostIP
        videoPort = String(cfg.videoPort)
        controlPort = String(cfg.controlPort)
        secret = cfg.secret
        bitrateKbps = Double(cfg.bitrateKbps)
        maxFPS = cfg.maxFPS
        useHEVC = cfg.useHEVC
    }

    private func saveConfig() {
        cfg.hostIP = hostIP.trimmingCharacters(in: .whitespacesAndNewlines)
        cfg.videoPort = Int(videoPort) ?? 5000
        cfg.controlPort = Int(controlPort) ?? 5001
        cfg.secret = secret
        cfg.bitrateKbps = Int(bitrateKbps)
        cfg.maxFPS = maxFPS
        cfg.useHEVC = useHEVC
        savedBanner = true
    }
}

private struct BroadcastPickerRepresentable: UIViewRepresentable {
    let preferredExtension: String

    func makeUIView(context: Context) -> RPSystemBroadcastPickerView {
        let picker = RPSystemBroadcastPickerView(frame: CGRect(x: 0, y: 0, width: 64, height: 64))
        picker.preferredExtension = preferredExtension
        picker.showsMicrophoneButton = false
        return picker
    }

    func updateUIView(_ uiView: RPSystemBroadcastPickerView, context: Context) {
        uiView.preferredExtension = preferredExtension
    }
}
