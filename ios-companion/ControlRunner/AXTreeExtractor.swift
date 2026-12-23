import Foundation
import XCTest
import UIKit

/// Walks the active SpringBoard / frontmost app XCUIElement tree into compact AXNodeMsg records
/// compatible with Go `internal/pipeline/axstate.go`.
final class AXTreeExtractor {
    private let springboard = XCUIApplication(bundleIdentifier: "com.apple.springboard")
    private var revision: UInt64 = 0

    func captureFullSnapshot() -> AXFullMsg {
        revision &+= 1
        let screenBounds = UIScreen.main.bounds
        let screenW = Double(screenBounds.width)
        let screenH = Double(screenBounds.height)

        let rootApp = springboard
        var nodes: [AXNodeMsg] = []
        nodes.reserveCapacity(64)

        if let snapshot = try? rootApp.snapshot() {
            var counter = 0
            walk(snapshot: snapshot, parentID: nil, depth: 0, maxDepth: 8, counter: &counter, into: &nodes)
        }

        return AXFullMsg(
            revision: revision,
            screenW: screenW,
            screenH: screenH,
            appName: rootApp.label.isEmpty ? "iOS" : rootApp.label,
            bundleID: "com.apple.springboard",
            nodes: nodes
        )
    }

    private func walk(
        snapshot: XCUIElementSnapshot,
        parentID: String?,
        depth: Int,
        maxDepth: Int,
        counter: inout Int,
        into out: inout [AXNodeMsg]
    ) {
        guard depth <= maxDepth, out.count < 250 else { return }
        let frame = snapshot.frame
        let roleName = roleString(snapshot.elementType)
        let label = snapshot.label
        let valueStr = (snapshot.value as? String) ?? (snapshot.value.map { "\($0)" }) ?? ""
        let ident = snapshot.identifier

        var currentParent = parentID
        let hasSemanticContent = !label.isEmpty || !ident.isEmpty || !valueStr.isEmpty || isInteractive(snapshot.elementType)
        if depth > 0 && hasSemanticContent && frame.width > 1 && frame.height > 1 {
            counter += 1
            let nodeID = "n_\(counter)"
            out.append(AXNodeMsg(
                id: nodeID,
                parentID: parentID,
                role: roleName,
                label: label.isEmpty ? nil : label,
                value: valueStr.isEmpty ? nil : valueStr,
                identifier: ident.isEmpty ? nil : ident,
                x: Double(frame.origin.x),
                y: Double(frame.origin.y),
                w: Double(frame.size.width),
                h: Double(frame.size.height),
                enabled: snapshot.isEnabled,
                selected: snapshot.isSelected,
                actions: actionsFor(snapshot.elementType)
            ))
            currentParent = nodeID
        }

        for child in snapshot.children {
            walk(snapshot: child, parentID: currentParent, depth: depth + 1, maxDepth: maxDepth, counter: &counter, into: &out)
        }
    }

    private func isInteractive(_ t: XCUIElement.ElementType) -> Bool {
        switch t {
        case .button, .textField, .secureTextField, .searchField, .textView, .switch, .checkBox, .slider, .tab, .link, .cell:
            return true
        default:
            return false
        }
    }

    private func actionsFor(_ t: XCUIElement.ElementType) -> [String]? {
        switch t {
        case .textField, .secureTextField, .searchField, .textView:
            return ["set_value", "press"]
        case .button, .switch, .checkBox, .tab, .link, .cell:
            return ["press"]
        default:
            return nil
        }
    }

    private func roleString(_ t: XCUIElement.ElementType) -> String {
        switch t {
        case .button: return "XCUIElementTypeButton"
        case .textField: return "XCUIElementTypeTextField"
        case .secureTextField: return "XCUIElementTypeSecureTextField"
        case .searchField: return "XCUIElementTypeSearchField"
        case .textView: return "XCUIElementTypeTextView"
        case .staticText: return "XCUIElementTypeStaticText"
        case .switch: return "XCUIElementTypeSwitch"
        case .checkBox: return "XCUIElementTypeCheckBox"
        case .slider: return "XCUIElementTypeSlider"
        case .tab: return "XCUIElementTypeTab"
        case .cell: return "XCUIElementTypeCell"
        case .scrollView, .table, .collectionView: return "XCUIElementTypeScrollView"
        case .image: return "XCUIElementTypeImage"
        case .link: return "XCUIElementTypeLink"
        default: return "XCUIElementTypeOther"
        }
    }
}
