package ios

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"sync"
	"time"
)

// BootstrapConfig controls optional go-ios wireless RSD tunnel + XCTest runner launch.
type BootstrapConfig struct {
	Enabled        bool
	BundleID       string // e.g. com.gomirror.ControlRunner.xctrunner
	RunnerBundleID string // optional separate test host bundle
	UDID           string // optional target device UDID
	Userspace      bool   // use `ios tunnel start --userspace` (no root/driver required)
}

// Bootstrapper manages background `go-ios` Wi-Fi RSD tunnel and XCTest runner lifecycle.
type Bootstrapper struct {
	cfg        BootstrapConfig
	mu         sync.Mutex
	tunnelCmd  *exec.Cmd
	runnerCmd  *exec.Cmd
	cancelFunc context.CancelFunc
}

func NewBootstrapper(cfg BootstrapConfig) *Bootstrapper {
	return &Bootstrapper{cfg: cfg}
}

// Start attempts to launch wireless `ios tunnel start` and `ios runwda`/`runxctest` if the `ios`
// CLI (from go-ios) is installed. If not installed, it returns a clear diagnostic without failing
// direct LAN connections when the ControlRunner is already started manually or via Xcode.
func (b *Bootstrapper) Start(ctx context.Context) error {
	if !b.cfg.Enabled {
		return nil
	}
	iosBin, err := exec.LookPath("ios")
	if err != nil {
		return fmt.Errorf("go-ios binary `ios` not found on PATH (install via `npm i -g go-ios` or start ControlRunner from Xcode): %w", err)
	}
	if b.cfg.BundleID == "" {
		return errors.New("bootstrap enabled but --bundle-id is empty")
	}

	bCtx, cancel := context.WithCancel(ctx)
	b.mu.Lock()
	b.cancelFunc = cancel
	b.mu.Unlock()

	tunnelArgs := []string{"tunnel", "start"}
	if b.cfg.Userspace {
		tunnelArgs = append(tunnelArgs, "--userspace")
	}
	tunnelCmd := exec.CommandContext(bCtx, iosBin, tunnelArgs...)
	if err := tunnelCmd.Start(); err != nil {
		cancel()
		return fmt.Errorf("start go-ios tunnel: %w", err)
	}

	b.mu.Lock()
	b.tunnelCmd = tunnelCmd
	b.mu.Unlock()

	// Give the RSD tunnel a brief window to discover paired Wi-Fi devices.
	select {
	case <-bCtx.Done():
		return bCtx.Err()
	case <-time.After(1500 * time.Millisecond):
	}

	runArgs := []string{"runwda", "--bundleid=" + b.cfg.BundleID}
	if b.cfg.RunnerBundleID != "" {
		runArgs = append(runArgs, "--testrunnerbundleid="+b.cfg.RunnerBundleID)
	}
	if b.cfg.UDID != "" {
		runArgs = append(runArgs, "--udid="+b.cfg.UDID)
	}
	runnerCmd := exec.CommandContext(bCtx, iosBin, runArgs...)
	if err := runnerCmd.Start(); err != nil {
		log.Printf("[bootstrap] warning: `ios %v` failed to start: %v", runArgs, err)
		return err
	}

	b.mu.Lock()
	b.runnerCmd = runnerCmd
	b.mu.Unlock()

	go func() {
		if err := runnerCmd.Wait(); err != nil && bCtx.Err() == nil {
			log.Printf("[bootstrap] ControlRunner exited: %v", err)
		}
	}()
	go func() {
		if err := tunnelCmd.Wait(); err != nil && bCtx.Err() == nil {
			log.Printf("[bootstrap] go-ios tunnel exited: %v", err)
		}
	}()

	log.Printf("[bootstrap] go-ios wireless tunnel & ControlRunner (%s) started", b.cfg.BundleID)
	return nil
}

// Stop terminates managed go-ios subprocesses.
func (b *Bootstrapper) Stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cancelFunc != nil {
		b.cancelFunc()
		b.cancelFunc = nil
	}
	if b.runnerCmd != nil && b.runnerCmd.Process != nil {
		_ = b.runnerCmd.Process.Kill()
	}
	if b.tunnelCmd != nil && b.tunnelCmd.Process != nil {
		_ = b.tunnelCmd.Process.Kill()
	}
}
