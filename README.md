# GoMirror

**GoMirror** is an open, local-LAN mobile-to-desktop mirroring and automated UI-testing runtime written in **Go, Objective-C++, C++, and Swift** for **macOS** and **Windows**.

Designed for **user-authorized local test devices**, GoMirror pairs a low-latency 60 FPS hardware video pipeline with a native desktop accessibility bridge (`NSAccessibility` on macOS, `UI Automation` on Windows) to support non-disruptive automated UI testing and consenting computer-use agent evaluation.

## Architecture

| Layer | Implementation | Key Capabilities |
| :--- | :--- | :--- |
| **Video Transport** | `internal/protocol`, `internal/fec` (Go) | Encrypted UDP (`ChaCha20-Poly1305`), interleaved stripe XOR Forward Error Correction (FEC), instant Picture Loss Indication (PLI) |
| **Frame Reassembly** | `internal/pipeline/reassembler.go` (Go) | Preallocated, zero-allocation *Latest-Frame-Wins* ring reassembler with out-of-order recovery and eviction-triggered PLI |
| **Accessibility State** | `internal/pipeline/axstate.go` (Go) | Incremental accessibility-tree diffing and deterministic per-window `AutomationID` synthesis for duplicate sibling controls |
| **macOS Host** | `internal/platform/darwin` (Go + ObjC++) | Zero-copy `VideoToolbox` / `AVSampleBufferDisplayLayer` hardware decode-to-present + native `NSAccessibilityElement` proxy |
| **Windows Host** | `internal/platform/windows` (Go + C++) | `MediaFoundation` hardware decode + `D3D11`/`DXGI` Flip-Model Waitable SwapChain + `UI Automation` (`IRawElementProviderFragmentRoot`) |
| **Loopback Harness** | `internal/demo` (Go + ObjC++) | Reproducible local hardware-loopback simulator (60 FPS `VideoToolbox` encode -> UDP + FEC + ChaCha20 -> ring reassembly -> native decode + synthetic UI tree) |
| **iOS Companion** | `ios-companion` (Swift) | ReplayKit `BroadcastExt` video sender + XCTest `ControlRunner` for paired local test devices |

## Quick Start & Verification

### 1. Run Unit & Race-Detector Tests
```bash
make test
```
This runs `go test -race -v ./...`, verifying:
- Interleaved XOR FEC burst-loss recovery (`internal/fec`)
- Out-of-order packet reassembly, burst FEC recovery, eviction-triggered PLI, and unique `AutomationID` synthesis (`internal/pipeline`)
- `ChaCha20-Poly1305` cipher roundtrip/tamper detection and wire framing (`internal/protocol`)

### 2. Cross-Platform Windows Compilation Check
```bash
make windows-check
```

### 3. Build & Run the Local Hardware-Loopback Demo (macOS)
```bash
make macos-app
./build/GoMirror.app/Contents/MacOS/GoMirror --demo --stats-interval 1s
```
This launches a self-contained local loopback running `VideoToolbox` 60 FPS encoding -> encrypted UDP + XOR FEC -> zero-allocation ring reassembly -> `AVSampleBufferDisplayLayer` decoding alongside a synthetic interactive UI tree (including duplicate controls to test disambiguation).

### 4. Windows Native Build
With Go 1.25+ and MinGW-w64 (`g++` on `PATH`):
```powershell
.\scripts\build-windows.ps1
.\build\gomirror.exe --host <Paired_Device_LAN_IP> --secret <Pairing_Secret>
```

### 5. iOS Companion Setup (Paired Local Test Devices)
```bash
cd ios-companion
xcodegen generate
open GoMirrorCompanion.xcodeproj
```
Configure your Apple Development Team for `GoMirrorApp`, `GoMirrorBroadcast`, and `GoMirrorControlRunner`, then pair your own test device over USB for initial installation before running on local 5 GHz / 6 GHz LAN.

## Open Systems Research Directions

1. **Accessibility-Guided Unequal Error Protection (UEP)**: Driving hardware encoder ROI/QP hints and unequal FEC strength from live accessibility-tree diffs so interactive UI controls stay intact during Wi-Fi burst loss while non-interactive regions degrade gracefully.
2. **Visual-vs-Accessibility Reconciliation**: Aligning asynchronous mobile accessibility snapshots with 60 FPS decoded frames across animations and custom-rendered UIs (Flutter, WebView, games) using protocol epoch alignment and multimodal inspection when pixels diverge from metadata.
3. **Cross-Language Concurrency & Memory Safety**: Maintaining zero data races, zero hot-path allocations, and clean threading invariants across Go, CGO pinning boundaries, Objective-C++ AppKit/VideoToolbox main-thread rules, and C++ D3D11/UIA COM threading.

## License

MIT — see [LICENSE](LICENSE).
