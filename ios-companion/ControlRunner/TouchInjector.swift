import Foundation
import XCTest

/// Executes low-latency touch, gesture, text, and hardware button events via XCUICoordinate / XCUIDevice.
final class TouchInjector {
    private let springboard = XCUIApplication(bundleIdentifier: "com.apple.springboard")

    func execute(_ cmd: InputCmdMsg) -> AckMsg {
        let start = DispatchTime.now().uptimeNanoseconds
        var ok = true
        var errMsg: String?

        let nx = max(0.0, min(1.0, cmd.normX ?? 0.5))
        let ny = max(0.0, min(1.0, cmd.normY ?? 0.5))
        let originCoord = springboard.coordinate(withNormalizedOffset: CGVector(dx: nx, dy: ny))

        switch cmd.type {
        case "tap", "ax_press":
            originCoord.tap()
        case "double_tap":
            originCoord.doubleTap()
        case "long_press":
            let dur = Double(cmd.durationMs ?? 600) / 1000.0
            originCoord.press(forDuration: max(0.2, dur))
        case "drag", "swipe":
            let ex = max(0.0, min(1.0, cmd.endNormX ?? nx))
            let ey = max(0.0, min(1.0, cmd.endNormY ?? ny))
            let destCoord = springboard.coordinate(withNormalizedOffset: CGVector(dx: ex, dy: ey))
            let hold = Double(cmd.durationMs ?? 200) / 1000.0
            originCoord.press(forDuration: 0.02, thenDragTo: destCoord, withVelocity: hold < 0.25 ? .fast : .default, thenHoldForDuration: 0.0)
        case "scroll":
            let dx = (cmd.deltaX ?? 0) * 0.002
            let dy = (cmd.deltaY ?? 0) * 0.002
            let destCoord = springboard.coordinate(withNormalizedOffset: CGVector(
                dx: max(0.05, min(0.95, nx + dx)),
                dy: max(0.05, min(0.95, ny + dy))
            ))
            originCoord.press(forDuration: 0.01, thenDragTo: destCoord)
        case "text", "set_value":
            if let txt = cmd.text {
                if cmd.type == "set_value", cmd.normX != nil {
                    originCoord.tap()
                }
                springboard.typeText(txt)
            }
        case "key":
            switch cmd.key {
            case "enter":
                springboard.typeText("\n")
            case "backspace":
                springboard.typeText(XCUIKeyboardKey.delete.rawValue)
            case "home":
                XCUIDevice.shared.press(.home)
            default:
                break
            }
        case "home":
            XCUIDevice.shared.press(.home)
        case "volume_up":
            XCUIDevice.shared.press(.volumeUp)
        case "volume_down":
            XCUIDevice.shared.press(.volumeDown)
        default:
            ok = false
            errMsg = "unsupported command: \(cmd.type)"
        }

        let elapsedUs = (DispatchTime.now().uptimeNanoseconds - start) / 1000
        return AckMsg(cmdID: cmd.cmdID, ok: ok, error: errMsg, latencyUs: elapsedUs)
    }
}
