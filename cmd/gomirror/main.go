package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	"gomirror/internal/demo"
	"gomirror/internal/ios"
	"gomirror/internal/pipeline"
	"gomirror/internal/platform"
	"gomirror/internal/protocol"
)

func main() {
	// Cocoa/Win32 UI event loops must run on the initial OS thread.
	runtime.LockOSThread()

	var (
		hostIP        = flag.String("host", "", "iPhone LAN/Tailscale IP (optional if mDNS discovers _gomirror._tcp)")
		videoPort     = flag.Int("video-port", 5000, "Local UDP port for incoming HEVC/H.264 stream")
		controlPort   = flag.Int("control-port", 5001, "iPhone TCP control/AX server port")
		secret        = flag.String("secret", "gomirror-dev-key", "Shared ChaCha20-Poly1305 pairing secret (empty disables encryption)")
		demoMode      = flag.Bool("demo", false, "Run local wireless loopback simulator (60 FPS VideoToolbox + interactive AX tree)")
		headless      = flag.Bool("headless", false, "Run as background service without GUI window")
		httpAddr      = flag.String("http-addr", "127.0.0.1:17788", "Headless/debug HTTP JSON API address (empty disables)")
		activateOnRun = flag.Bool("activate", false, "Bring window to foreground on launch (default false for headless safety)")
		bootstrap     = flag.Bool("bootstrap", false, "Auto-start go-ios Wi-Fi RSD tunnel and XCTest ControlRunner")
		bundleID      = flag.String("bundle-id", "com.gomirror.ControlRunner.xctrunner", "XCTest runner bundle ID for --bootstrap")
		udid          = flag.String("udid", "", "Optional target iPhone UDID for --bootstrap")
		statsInterval = flag.Duration("stats-interval", 2*time.Second, "Telemetry logging interval")
	)
	flag.Parse()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	if *demoMode && *hostIP == "" {
		*hostIP = "127.0.0.1"
	}

	if *bootstrap {
		bs := ios.NewBootstrapper(ios.BootstrapConfig{
			Enabled:   true,
			BundleID:  *bundleID,
			UDID:      *udid,
			Userspace: true,
		})
		if err := bs.Start(ctx); err != nil {
			log.Printf("[bootstrap] non-fatal notice: %v", err)
		} else {
			defer bs.Stop()
		}
	}

	if *demoMode {
		sim, err := demo.NewSimulator(*videoPort, *controlPort, *secret)
		if err != nil {
			log.Fatalf("init demo simulator: %v", err)
		}
		if err := sim.Start(ctx); err != nil {
			log.Fatalf("start demo simulator: %v", err)
		}
	}

	axStore := pipeline.NewAXStore()

	var session *ios.Session
	var host platform.Host

	cbs := platform.Callbacks{
		OnTap: func(nx, ny float64) {
			if session != nil {
				_ = session.SendInput(protocol.InputCmd{Type: "tap", NormX: nx, NormY: ny})
			}
		},
		OnDrag: func(sx, sy, ex, ey float64, durMs int) {
			if session != nil {
				_ = session.SendInput(protocol.InputCmd{Type: "drag", NormX: sx, NormY: sy, EndNormX: ex, EndNormY: ey, DurationMs: durMs})
			}
		},
		OnScroll: func(nx, ny, dx, dy float64) {
			if session != nil {
				_ = session.SendInput(protocol.InputCmd{Type: "scroll", NormX: nx, NormY: ny, DeltaX: dx, DeltaY: dy})
			}
		},
		OnKey: func(text, key string) {
			if session != nil {
				if text != "" {
					_ = session.SendInput(protocol.InputCmd{Type: "text", Text: text})
				} else if key != "" {
					_ = session.SendInput(protocol.InputCmd{Type: "key", Key: key})
				}
			}
		},
		OnAXPress: func(nodeID string, nx, ny float64) {
			if session != nil {
				log.Printf("[ax] press node=%s (%.3f, %.3f)", nodeID, nx, ny)
				_ = session.SendInput(protocol.InputCmd{Type: "ax_press", NodeID: nodeID, NormX: nx, NormY: ny})
			}
		},
		OnAXSetValue: func(nodeID, value string) {
			if session != nil {
				log.Printf("[ax] set_value node=%s len=%d", nodeID, len(value))
				_ = session.SendInput(protocol.InputCmd{Type: "set_value", NodeID: nodeID, Text: value})
			}
		},
		OnClose: func() {
			cancel()
		},
	}

	if *headless {
		host = platform.NewHeadlessHost(cancel)
	} else {
		host = newNativeHost(platform.HostConfig{
			Title:         "GoMirror",
			Width:         420,
			Height:        880,
			ActivateOnRun: *activateOnRun,
		}, cbs)
	}

	axStore.Subscribe(func(snap pipeline.AXSnapshotView) {
		host.UpdateAXTree(snap)
	})

	var windowBytes atomic.Uint64
	var windowFrames atomic.Uint64

	var err error
	session, err = ios.NewSession(
		ios.SessionConfig{
			Host:        *hostIP,
			VideoPort:   *videoPort,
			ControlPort: *controlPort,
			Secret:      *secret,
		},
		axStore,
		func(cf *pipeline.CompletedFrame) {
			windowFrames.Add(1)
			windowBytes.Add(uint64(len(cf.Payload)))
			host.SubmitVideoFrame(cf.Payload, cf.IsHEVC, cf.IsIDR, cf.PTSUs)
		},
		func(h protocol.HelloMsg) {
			log.Printf("[session] connected to %s (%s, %.0fx%.0f @ %d FPS, codec=%s)",
				h.DeviceName, h.OSVersion, h.ScreenW, h.ScreenH, h.FPS, h.Codec)
		},
	)
	if err != nil {
		log.Fatalf("create session: %v", err)
	}
	if err := session.Start(ctx); err != nil {
		log.Fatalf("start session: %v", err)
	}

	if *httpAddr != "" {
		go startDebugHTTP(ctx, *httpAddr, session, axStore)
	}

	go func() {
		if *statsInterval <= 0 {
			return
		}
		ticker := time.NewTicker(*statsInterval)
		defer ticker.Stop()
		lastTick := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				elapsed := now.Sub(lastTick).Seconds()
				lastTick = now
				if elapsed <= 0 {
					elapsed = 1
				}
				frames := windowFrames.Swap(0)
				bytes := windowBytes.Swap(0)
				fps := float64(frames) / elapsed
				kbps := (float64(bytes) * 8.0 / 1000.0) / elapsed
				st := session.SnapshotStats(fps, kbps)
				line := fmt.Sprintf("%s | %.1f FPS | %.0f kbps | RTT %.2f ms | FEC:%d Drop:%d PLI:%d",
					st.DeviceName, st.FPS, st.BitrateKbps, float64(st.ControlRTTUs)/1000.0,
					st.FECRecovered, st.FramesDropped, st.PLISent)
				host.UpdateTelemetry(line)
				log.Printf("[stats] %s", line)
			}
		}
	}()

	go func() {
		<-ctx.Done()
		host.Close()
	}()

	if err := host.Run(); err != nil {
		log.Fatalf("host run: %v", err)
	}
}

func startDebugHTTP(ctx context.Context, addr string, session *ios.Session, axStore *pipeline.AXStore) {
	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(session.SnapshotStats(0, 0))
	})
	mux.HandleFunc("/ax", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(axStore.Snapshot())
	})
	mux.HandleFunc("/input", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		var cmd protocol.InputCmd
		if err := json.NewDecoder(r.Body).Decode(&cmd); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := session.SendInput(cmd); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	srv := &http.Server{Addr: addr, Handler: mux}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Printf("[http] %v", err)
	}
}
