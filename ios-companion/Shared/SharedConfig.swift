import Foundation

public final class SharedConfig {
    public static let appGroupID = "group.com.gomirror.companion"

    private let defaults: UserDefaults

    public init() {
        self.defaults = UserDefaults(suiteName: Self.appGroupID) ?? .standard
    }

    public var hostIP: String {
        get { defaults.string(forKey: "gm_host_ip") ?? "" }
        set { defaults.set(newValue, forKey: "gm_host_ip") }
    }

    public var videoPort: Int {
        get {
            let v = defaults.integer(forKey: "gm_video_port")
            return v > 0 ? v : 5000
        }
        set { defaults.set(newValue, forKey: "gm_video_port") }
    }

    public var controlPort: Int {
        get {
            let v = defaults.integer(forKey: "gm_control_port")
            return v > 0 ? v : 5001
        }
        set { defaults.set(newValue, forKey: "gm_control_port") }
    }

    public var secret: String {
        get { defaults.string(forKey: "gm_secret") ?? "gomirror-dev-key" }
        set { defaults.set(newValue, forKey: "gm_secret") }
    }

    public var bitrateKbps: Int {
        get {
            let v = defaults.integer(forKey: "gm_bitrate_kbps")
            return v > 0 ? v : 12000
        }
        set { defaults.set(newValue, forKey: "gm_bitrate_kbps") }
    }

    public var maxFPS: Int {
        get {
            let v = defaults.integer(forKey: "gm_max_fps")
            return v > 0 ? v : 60
        }
        set { defaults.set(newValue, forKey: "gm_max_fps") }
    }

    public var useHEVC: Bool {
        get {
            if defaults.object(forKey: "gm_use_hevc") == nil { return true }
            return defaults.bool(forKey: "gm_use_hevc")
        }
        set { defaults.set(newValue, forKey: "gm_use_hevc") }
    }
}
